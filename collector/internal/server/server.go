package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dlbewley/ovn-recon/collector/internal/mcpserver"
	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

const snapshotsPrefix = "/api/v1/snapshots/"
const snapshotsAggregatePath = "/api/v1/snapshots"

// statusPath serves the aggregate's envelope without its databases
// (ovn-recon-1zx): what a status line needs, for a few hundred bytes.
const statusPath = "/api/v1/status"

// attachmentsPath serves per-node counts of the pods on each user-defined OVN
// network (ovn-recon-nfs.4), so the network page needs no pod watch for them.
const attachmentsPath = "/api/v1/attachments"

// sectionsPrefix roots the path spelling of the include parameter:
// /api/v1/sections/<section>[,<section>]/snapshots[/<node>].
const sectionsPrefix = "/api/v1/sections/"

// includeParam selects the optional sections a snapshot response carries.
const includeParam = "include"

const sectionsPathUsage = "expected /api/v1/sections/<section>[,<section>]/snapshots[/<node>]"

// lookupPrefix roots the address and name lookup:
// /api/v1/lookup/<kind>/<value>. Like the sections route, every argument is
// in the path, because the console drops query strings (ovn-recon-e2b.12).
const lookupPrefix = "/api/v1/lookup/"

const lookupPathUsage = "expected /api/v1/lookup/<ip|mac|cidr|name>/<value>"

// aggregateConcurrency bounds parallel zone collection so an aggregate
// request cannot fan out unbounded pod execs.
const aggregateConcurrency = 4
const (
	headerSnapshotGeneratedAt  = "X-OVN-Recon-Snapshot-Generated-At"
	headerSnapshotSourceHealth = "X-OVN-Recon-Snapshot-Source-Health"
	headerSnapshotNodeName     = "X-OVN-Recon-Snapshot-Node-Name"
)

// LiveCollector builds node-scoped snapshots by interrogating OVN at request time.
type LiveCollector interface {
	Collect(ctx context.Context, nodeName string) (snapshot.LogicalTopologySnapshot, error)
}

// NodeLister names the nodes the aggregate endpoint should collect zones for.
type NodeLister interface {
	ListNodes(ctx context.Context) ([]string, error)
}

// SnapshotCache stores zone snapshots between requests. Get returns only
// entries written by the running collector build; GetAnyBuild also returns
// entries left by another build, which may lack data this build collects.
type SnapshotCache interface {
	Get(nodeName string) (snapshot.LogicalTopologySnapshot, bool)
	GetAnyBuild(nodeName string) (snapshot.LogicalTopologySnapshot, bool)
	Put(nodeName string, payload snapshot.LogicalTopologySnapshot) error
}

// Server wraps HTTP handlers for the OVN collector.
type Server struct {
	store         snapshot.Store
	liveCollector LiveCollector
	nodeLister    NodeLister
	// networkConfig reads the cluster network configuration for the MCP tool
	// get_network_config; nil when there is nothing to read it from.
	networkConfig NetworkConfigReader
	cache         SnapshotCache
	cacheTTL      time.Duration
	now           func() time.Time
	logger        *slog.Logger

	// refreshMu guards single-flight background revalidation per node.
	refreshMu       sync.Mutex
	refreshInFlight map[string]bool

	// warming is set while the start-up cache sweep runs (WarmCache). Zone
	// snapshots served meanwhile carry warningCollectorWarming, so a client
	// can tell a probe that failed during start-up (an upgrade rolling the
	// collector and ovnkube-node together) from a lasting failure.
	warming atomic.Bool
	// warmNodes and warmDone count the sweep's progress for GET /api/v1/status:
	// zones it set out to collect, and how many of those have finished.
	warmNodes atomic.Int64
	warmDone  atomic.Int64

	// OVS bond runtime state (ovn-recon-1tw.7): read live per request,
	// with a few seconds' memo and the fixtures as the fallback.
	ovsBondCollector OVSBondCollector
	ovsBondFixtures  OVSBondFixtures
	ovsBonds         ovsBondsMemo

	// BGP runtime and kernel routes per node (ovn-recon-az0.4): read live
	// per request like the bonds (node_reads.go).
	frrBGPCollector     FRRBGPCollector
	frrBGPFixtures      FRRBGPFixtures
	frrBGPMemo          nodeMemo[snapshot.FRRBGPResponse]
	hostRoutesCollector HostRoutesCollector
	hostRoutesFixtures  HostRoutesFixtures
	hostRoutesMemo      nodeMemo[snapshot.HostRoutesResponse]

	// mcp, when set, mounts the MCP server at /mcp (ovn-recon-khy.1).
	mcp *mcpserver.Options
	// mcpGuard, when set, is direct-access mode's check in front of /mcp
	// (ovn-recon-khy.6).
	mcpGuard MCPGuard
	// restGuard, when set, is the check in front of every /api/v1 route
	// (ovn-recon-49x).
	restGuard RESTGuard
}

// warningCollectorWarming marks a zone snapshot served while the start-up
// cache sweep runs. Clients hold back degraded-collection alerts meanwhile.
const warningCollectorWarming = "COLLECTOR_WARMING"

// New creates a collector HTTP server.
func New(store snapshot.Store) *Server {
	return &Server{
		store:  store,
		now:    time.Now,
		logger: slog.Default(),
	}
}

// NewWithLiveCollector creates a collector HTTP server with live probing enabled.
func NewWithLiveCollector(store snapshot.Store, collector LiveCollector) *Server {
	s := New(store)
	s.liveCollector = collector
	return s
}

// WithNodeLister enables the aggregate endpoint with the given node source.
func (s *Server) WithNodeLister(lister NodeLister) *Server {
	s.nodeLister = lister
	return s
}

// WithCache serves cached zone snapshots while they are within ttl of their
// own generatedAt, recollecting on expiry. The runtime TTL floor applies.
func (s *Server) WithCache(cache SnapshotCache, ttl time.Duration) *Server {
	s.cache = cache
	s.cacheTTL = snapshot.ClampCacheTTL(ttl)
	return s
}

// Handler returns the collector HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.handleHealth)
	mux.HandleFunc("/readyz", s.handleReady)
	// Every REST route goes on api, never on mux, so that a new one cannot be
	// served without the guard.
	api := http.NewServeMux()
	api.Handle(snapshotsAggregatePath, withGzip(http.HandlerFunc(s.handleSnapshotsAggregate)))
	api.Handle(statusPath, withGzip(http.HandlerFunc(s.handleStatus)))
	api.Handle(attachmentsPath, withGzip(http.HandlerFunc(s.handleAttachments)))
	api.Handle(snapshotsPrefix, withGzip(http.HandlerFunc(s.handleSnapshotByNode)))
	api.Handle(sectionsPrefix, withGzip(http.HandlerFunc(s.handleSectionsPath)))
	api.Handle(lookupPrefix, withGzip(http.HandlerFunc(s.handleLookup)))
	api.Handle(ovsPrefix, withGzip(http.HandlerFunc(s.handleOVSBonds)))
	api.Handle(frrPrefix, withGzip(http.HandlerFunc(s.handleFRRBGP)))
	api.Handle(hostPrefix, withGzip(http.HandlerFunc(s.handleHostRoutes)))
	mux.Handle(apiPrefix, s.guardREST(api))
	if s.mcp != nil {
		s.mountMCP(mux, mcpserver.Path, mcpserver.NewHandler(s, *s.mcp))
	}
	return mux
}

// handleSectionsPath serves the path spelling of ?include=:
//
//	/api/v1/sections/<a>[,<b>]/snapshots           the aggregate
//	/api/v1/sections/<a>[,<b>]/snapshots/<node>    one node
//
// It exists because the OpenShift console's plugin asset handler, the only
// route from the plugin to this service on a default install, forwards a
// request's path and drops its query string, so ?include= never arrives
// there (ovn-recon-e2b.12). The path is rewritten onto the query form and
// served by the same handlers, so the two spellings cannot drift apart; a
// request that uses both gets the union.
func (s *Server) handleSectionsPath(w http.ResponseWriter, r *http.Request) {
	list, rest, found := strings.Cut(strings.TrimPrefix(r.URL.Path, sectionsPrefix), "/")
	if !found || strings.TrimSpace(list) == "" {
		http.Error(w, sectionsPathUsage, http.StatusNotFound)
		return
	}

	target := *r.URL
	query := target.Query()
	query.Add(includeParam, list)
	target.RawQuery = query.Encode()
	target.Path = "/api/v1/" + rest
	target.RawPath = ""
	rewritten := r.Clone(r.Context())
	rewritten.URL = &target

	switch {
	case target.Path == snapshotsAggregatePath:
		s.handleSnapshotsAggregate(w, rewritten)
	case strings.HasPrefix(target.Path, snapshotsPrefix):
		s.handleSnapshotByNode(w, rewritten)
	default:
		http.Error(w, sectionsPathUsage, http.StatusNotFound)
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

func (s *Server) handleReady(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

func (s *Server) handleSnapshotByNode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	nodeName := strings.TrimPrefix(r.URL.Path, snapshotsPrefix)
	nodeName = strings.TrimSpace(nodeName)
	if nodeName == "" || strings.Contains(nodeName, "/") {
		http.Error(w, "missing or invalid node name", http.StatusBadRequest)
		return
	}
	sections, ok := requestedSections(w, r)
	if !ok {
		return
	}

	payload, err := s.collectZoneMarked(r.Context(), nodeName)
	if err != nil {
		s.writeStoreError(w, nodeName, err)
		return
	}
	s.writeSnapshot(w, snapshot.Project(payload, sections), nodeName)
}

// requestedSections reads ?include= (which handleSectionsPath also fills
// from the path spelling) and answers 400 itself, naming the valid
// sections, when a name is unknown. collectZone always resolves the full
// snapshot (one collect, one cache entry per node); the sections only decide
// what a response carries, so asking for more never triggers a recollect.
func requestedSections(w http.ResponseWriter, r *http.Request) (snapshot.SectionSet, bool) {
	sections, err := snapshot.ParseSections(r.URL.Query()[includeParam])
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return nil, false
	}
	return sections, true
}

// collectZoneMarked is collectZone for a response: while the start-up
// sweep runs, the payload also carries COLLECTOR_WARMING. The mark is
// never cached; collectZone's payload is copied before it is added.
func (s *Server) collectZoneMarked(ctx context.Context, nodeName string) (snapshot.LogicalTopologySnapshot, error) {
	payload, err := s.collectZone(ctx, nodeName)
	if err != nil || !s.warming.Load() {
		return payload, err
	}
	warnings := make([]snapshot.Warning, 0, len(payload.Warnings)+1)
	warnings = append(warnings, payload.Warnings...)
	payload.Warnings = append(warnings, snapshot.Warning{
		Code:    warningCollectorWarming,
		Message: "The collector is warming its snapshot cache after start-up",
	})
	return payload, nil
}

// collectZone resolves one node's zone snapshot: fresh cache first; a stale
// entry is served immediately while a single-flight background refresh
// revalidates it (staleness stays bounded near the TTL while anyone is
// watching, and nothing runs when nobody is); a missing entry falls through
// to a synchronous live probe (cached on success), then stale cache, then
// file store — each fallback annotated so degraded provenance stays visible.
//
// An entry written by another collector build counts as missing however
// young it is: it may lack tables this build collects, so it is recollected
// synchronously rather than served, and only used if that collection fails.
func (s *Server) collectZone(ctx context.Context, nodeName string) (snapshot.LogicalTopologySnapshot, error) {
	logger := s.logger.With("node", nodeName)

	if s.cache != nil {
		if cached, ok := s.cache.Get(nodeName); ok {
			if snapshot.IsFresh(cached, s.cacheTTL, s.now()) {
				logger.Debug("serving fresh cached snapshot", "generatedAt", cached.Metadata.GeneratedAt)
				return cached, nil
			}
			if s.liveCollector != nil {
				logger.Debug("serving stale cached snapshot; revalidating in background", "generatedAt", cached.Metadata.GeneratedAt)
				s.refreshZoneAsync(nodeName)
				return cached, nil
			}
		}
	}

	if s.liveCollector != nil {
		logger.Info("logical topology snapshot requested")
		payload, probeErr := s.liveCollector.Collect(ctx, nodeName)
		if probeErr == nil {
			if s.cache != nil {
				if err := s.cache.Put(nodeName, payload); err != nil {
					logger.Warn("failed to write snapshot cache entry", "error", err)
				}
			}
			return payload, nil
		}

		// A stale cache entry is still real observed data — prefer it over
		// the synthetic fixture fallback, even one another build wrote.
		if s.cache != nil {
			if cached, ok := s.cache.GetAnyBuild(nodeName); ok {
				logger.Warn("live OVN probe failed; serving stale cached snapshot", "error", probeErr, "generatedAt", cached.Metadata.GeneratedAt)
				cached = appendFallbackWarning(cached, nodeName, probeErr)
				cached = appendWarning(cached, "SNAPSHOT_STALE", fmt.Sprintf(
					"Serving cached snapshot generated at %s; refresh failed", cached.Metadata.GeneratedAt.UTC().Format(time.RFC3339)))
				if cached.Metadata.SourceHealth == "" || cached.Metadata.SourceHealth == snapshot.SourceHealthy {
					cached.Metadata.SourceHealth = snapshot.SourceDegraded
				}
				return cached, nil
			}
		}

		logger.Warn("live OVN probe failed; falling back to file snapshot", "error", probeErr)
		payload, err := s.store.GetByNode(ctx, nodeName)
		if err != nil {
			return snapshot.LogicalTopologySnapshot{}, err
		}
		payload = appendFallbackWarning(payload, nodeName, probeErr)
		if payload.Metadata.SourceHealth == "" || payload.Metadata.SourceHealth == snapshot.SourceHealthy {
			payload.Metadata.SourceHealth = snapshot.SourceDegraded
		}
		return payload, nil
	}

	return s.store.GetByNode(ctx, nodeName)
}

// refreshZoneAsync revalidates one node's cache entry in the background,
// deduplicating concurrent triggers. Runs detached from the request context.
func (s *Server) refreshZoneAsync(nodeName string) {
	s.refreshMu.Lock()
	if s.refreshInFlight == nil {
		s.refreshInFlight = map[string]bool{}
	}
	if s.refreshInFlight[nodeName] {
		s.refreshMu.Unlock()
		return
	}
	s.refreshInFlight[nodeName] = true
	s.refreshMu.Unlock()

	go func() {
		defer func() {
			s.refreshMu.Lock()
			delete(s.refreshInFlight, nodeName)
			s.refreshMu.Unlock()
		}()

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()

		payload, err := s.liveCollector.Collect(ctx, nodeName)
		if err != nil {
			s.logger.Warn("background cache revalidation failed", "node", nodeName, "error", err)
			return
		}
		if err := s.cache.Put(nodeName, payload); err != nil {
			s.logger.Warn("failed to write revalidated cache entry", "node", nodeName, "error", err)
		}
	}()
}

// WarmCache collects zones whose cache entries are missing, stale, or
// written by another collector build, so the first request after startup
// serves warm. A PVC-backed cache with fresh entries from this build makes
// this a no-op; there is no recurring refresh cycle — after startup,
// revalidation only happens on request (stale-while-revalidate).
func (s *Server) WarmCache(ctx context.Context) {
	if s.cache == nil || s.liveCollector == nil || s.nodeLister == nil {
		return
	}

	s.warmNodes.Store(0)
	s.warmDone.Store(0)
	s.warming.Store(true)
	defer s.warming.Store(false)

	nodes, err := s.nodeLister.ListNodes(ctx)
	if err != nil {
		s.logger.Warn("cache warm-up skipped; node discovery failed", "error", err)
		return
	}

	toWarm := make([]string, 0, len(nodes))
	for _, nodeName := range nodes {
		if cached, ok := s.cache.Get(nodeName); ok && snapshot.IsFresh(cached, s.cacheTTL, s.now()) {
			continue
		}
		toWarm = append(toWarm, nodeName)
	}
	s.warmNodes.Store(int64(len(toWarm)))

	semaphore := make(chan struct{}, aggregateConcurrency)
	var wg sync.WaitGroup
	for _, nodeName := range toWarm {
		wg.Add(1)
		go func(nodeName string) {
			defer wg.Done()
			defer s.warmDone.Add(1)
			semaphore <- struct{}{}
			defer func() { <-semaphore }()
			payload, err := s.liveCollector.Collect(ctx, nodeName)
			if err != nil {
				s.logger.Warn("cache warm-up collection failed", "node", nodeName, "error", err)
				return
			}
			if err := s.cache.Put(nodeName, payload); err != nil {
				s.logger.Warn("cache warm-up write failed", "node", nodeName, "error", err)
			}
		}(nodeName)
	}
	wg.Wait()
	s.logger.Info("cache warm-up complete", "nodes", len(nodes), "collected", len(toWarm))
}

// collectedZones is one aggregate collection: every listed node's zone, the
// aggregate's own warnings (one per zone that failed), and the health of the
// whole. The aggregate and the status are both built from it, so they agree.
type collectedZones struct {
	zones        []snapshot.LogicalTopologySnapshot
	warnings     []snapshot.Warning
	sourceHealth string
}

func (s *Server) collectZones(ctx context.Context) (collectedZones, error) {
	nodes, err := s.nodeLister.ListNodes(ctx)
	if err != nil {
		return collectedZones{}, err
	}

	type zoneResult struct {
		payload snapshot.LogicalTopologySnapshot
		err     error
	}

	results := make([]zoneResult, len(nodes))
	semaphore := make(chan struct{}, aggregateConcurrency)
	var wg sync.WaitGroup
	for index, nodeName := range nodes {
		wg.Add(1)
		go func(index int, nodeName string) {
			defer wg.Done()
			semaphore <- struct{}{}
			defer func() { <-semaphore }()
			payload, zoneErr := s.collectZoneMarked(ctx, nodeName)
			if payload.Metadata.NodeName == "" {
				payload.Metadata.NodeName = nodeName
			}
			results[index] = zoneResult{payload: payload, err: zoneErr}
		}(index, nodeName)
	}
	wg.Wait()

	collected := collectedZones{
		zones:        []snapshot.LogicalTopologySnapshot{},
		warnings:     []snapshot.Warning{},
		sourceHealth: snapshot.SourceHealthy,
	}
	for index, result := range results {
		if result.err != nil {
			collected.warnings = append(collected.warnings, snapshot.Warning{
				Code:    "ZONE_COLLECTION_FAILED",
				Message: fmt.Sprintf("zone collection failed for node %s: %v", nodes[index], result.err),
			})
			collected.sourceHealth = snapshot.SourceDegraded
			continue
		}
		if result.payload.Metadata.SourceHealth != "" && result.payload.Metadata.SourceHealth != snapshot.SourceHealthy {
			collected.sourceHealth = snapshot.SourceDegraded
		}
		collected.zones = append(collected.zones, result.payload)
	}
	return collected, nil
}

func (s *Server) handleSnapshotsAggregate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.nodeLister == nil {
		http.Error(w, "aggregate endpoint is not enabled", http.StatusNotFound)
		return
	}
	sections, ok := requestedSections(w, r)
	if !ok {
		return
	}

	collected, err := s.collectZones(r.Context())
	if err != nil {
		s.logger.Error("failed to list nodes for aggregate snapshot", "error", err)
		http.Error(w, fmt.Sprintf("failed to list nodes: %v", err), http.StatusInternalServerError)
		return
	}

	aggregate := snapshot.ClusterLogicalTopology{
		Metadata: snapshot.ClusterMetadata{
			SchemaVersion: snapshot.SchemaVersionV2,
			GeneratedAt:   time.Now().UTC(),
			SourceHealth:  collected.sourceHealth,
		},
		Snapshots: make([]snapshot.LogicalTopologySnapshot, 0, len(collected.zones)),
		Warnings:  collected.warnings,
	}
	for _, zone := range collected.zones {
		aggregate.Snapshots = append(aggregate.Snapshots, snapshot.Project(zone, sections))
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set(headerSnapshotSourceHealth, aggregate.Metadata.SourceHealth)
	if err := json.NewEncoder(w).Encode(aggregate); err != nil {
		s.logger.Error("failed to encode aggregate payload", "error", err)
		http.Error(w, fmt.Sprintf("failed to encode payload: %v", err), http.StatusInternalServerError)
	}
}

// handleStatus serves GET /api/v1/status (ovn-recon-1zx): the aggregate
// without its databases. Zones resolve exactly as for the aggregate (fresh
// cache, else stale cache revalidated in the background, else a live probe),
// so a status line polled in an open tab keeps the cache warm as the
// aggregate poll it replaces did, and reports the same numbers.
func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.nodeLister == nil {
		http.Error(w, "status endpoint is not enabled", http.StatusNotFound)
		return
	}

	status, _, err := s.Status(r.Context())
	if err != nil {
		s.logger.Error("failed to list nodes for collector status", "error", err)
		http.Error(w, fmt.Sprintf("failed to list nodes: %v", err), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set(headerSnapshotSourceHealth, status.Metadata.SourceHealth)
	if err := json.NewEncoder(w).Encode(status); err != nil {
		s.logger.Error("failed to encode collector status", "error", err)
		http.Error(w, fmt.Sprintf("failed to encode payload: %v", err), http.StatusInternalServerError)
	}
}

// handleAttachments serves GET /api/v1/attachments (ovn-recon-nfs.4): how many
// pods each user-defined OVN network has on each node. Zones resolve exactly as
// for the aggregate, so this reads the same cached snapshots.
func (s *Server) handleAttachments(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.nodeLister == nil {
		http.Error(w, "attachments endpoint is not enabled", http.StatusNotFound)
		return
	}

	collected, err := s.collectZones(r.Context())
	if err != nil {
		s.logger.Error("failed to list nodes for network attachments", "error", err)
		http.Error(w, fmt.Sprintf("failed to list nodes: %v", err), http.StatusInternalServerError)
		return
	}

	zones, networks := snapshot.CountAttachments(collected.zones)
	attachments := snapshot.NetworkAttachments{
		Metadata: snapshot.ClusterMetadata{
			SchemaVersion: snapshot.AttachmentsSchemaVersion,
			GeneratedAt:   time.Now().UTC(),
			SourceHealth:  collected.sourceHealth,
		},
		Zones:    zones,
		Networks: networks,
		Warnings: collected.warnings,
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set(headerSnapshotSourceHealth, attachments.Metadata.SourceHealth)
	if err := json.NewEncoder(w).Encode(attachments); err != nil {
		s.logger.Error("failed to encode network attachments", "error", err)
		http.Error(w, fmt.Sprintf("failed to encode payload: %v", err), http.StatusInternalServerError)
	}
}

func appendFallbackWarning(payload snapshot.LogicalTopologySnapshot, nodeName string, probeErr error) snapshot.LogicalTopologySnapshot {
	return appendWarning(payload, "LIVE_PROBE_FAILED", fmt.Sprintf("Live probe collection failed for node %s: %v", nodeName, probeErr))
}

func appendWarning(payload snapshot.LogicalTopologySnapshot, code, message string) snapshot.LogicalTopologySnapshot {
	for _, existing := range payload.Warnings {
		if existing.Code == code && existing.Message == message {
			return payload
		}
	}
	payload.Warnings = append(payload.Warnings, snapshot.Warning{Code: code, Message: message})
	return payload
}

func (s *Server) writeStoreError(w http.ResponseWriter, nodeName string, err error) {
	if errors.Is(err, snapshot.ErrNotFound) {
		http.Error(w, "snapshot not found", http.StatusNotFound)
		return
	}
	slog.Error("failed to read snapshot", "node", nodeName, "error", err)
	http.Error(w, fmt.Sprintf("failed to load snapshot: %v", err), http.StatusInternalServerError)
}

func (s *Server) writeSnapshot(w http.ResponseWriter, payload snapshot.LogicalTopologySnapshot, nodeName string) {
	if payload.Metadata.NodeName == "" {
		payload.Metadata.NodeName = nodeName
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if !payload.Metadata.GeneratedAt.IsZero() {
		w.Header().Set(headerSnapshotGeneratedAt, payload.Metadata.GeneratedAt.UTC().Format("2006-01-02T15:04:05Z07:00"))
	}
	if payload.Metadata.SourceHealth != "" {
		w.Header().Set(headerSnapshotSourceHealth, payload.Metadata.SourceHealth)
	}
	if payload.Metadata.NodeName != "" {
		w.Header().Set(headerSnapshotNodeName, payload.Metadata.NodeName)
	}
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		slog.Error("failed to encode snapshot payload", "node", nodeName, "error", err)
		http.Error(w, fmt.Sprintf("failed to encode payload: %v", err), http.StatusInternalServerError)
		return
	}
}
