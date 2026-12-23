package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dlbewley/ovn-recon/collector/internal/probe"
	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

// The per-node runtime reads added with ovn-recon-az0.4, both served the
// way the OVS bonds are (ovs_bonds.go): live on every request with a memo
// of a few seconds, the node's fixture or an empty answer marked
// LIVE_PROBE_FAILED when the probe fails, and the collector's own 404 for
// a node it does not know. All arguments are in the path.
//
//	GET /api/v1/frr/bgp/<node>     BGP runtime from the node's FRR
//	GET /api/v1/host/routes/<node> the node's kernel routing tables
const (
	frrPrefix  = "/api/v1/frr/"
	hostPrefix = "/api/v1/host/"

	frrBGPPathUsage     = "expected /api/v1/frr/bgp/<node>"
	hostRoutesPathUsage = "expected /api/v1/host/routes/<node>"
)

// nodeReadProbeTimeout caps one read's execs. The request context still
// applies.
const nodeReadProbeTimeout = 20 * time.Second

// nodeReadMemoTTL absorbs the double request a cold console load makes.
// Runtime state: nothing is kept longer, and only a live answer is kept.
const nodeReadMemoTTL = 3 * time.Second

// FRRBGPCollector reads one node's BGP runtime state live.
type FRRBGPCollector interface {
	CollectFRRBGP(ctx context.Context, nodeName string) (probe.FRRBGP, error)
}

// FRRBGPFixtures holds per-node BGP runtime responses for the fallback.
type FRRBGPFixtures interface {
	GetByNode(nodeName string) (snapshot.FRRBGPResponse, error)
}

// HostRoutesCollector reads one node's kernel routes live.
type HostRoutesCollector interface {
	CollectHostRoutes(ctx context.Context, nodeName string) (probe.HostRoutes, error)
}

// HostRoutesFixtures holds per-node host routes responses for the fallback.
type HostRoutesFixtures interface {
	GetByNode(nodeName string) (snapshot.HostRoutesResponse, error)
}

// WithFRRBGP enables GET /api/v1/frr/bgp/<node>. A nil collector serves the
// fixtures only.
func (s *Server) WithFRRBGP(collector FRRBGPCollector, fixtures FRRBGPFixtures) *Server {
	s.frrBGPCollector = collector
	s.frrBGPFixtures = fixtures
	return s
}

// WithHostRoutes enables GET /api/v1/host/routes/<node>. A nil collector
// serves the fixtures only.
func (s *Server) WithHostRoutes(collector HostRoutesCollector, fixtures HostRoutesFixtures) *Server {
	s.hostRoutesCollector = collector
	s.hostRoutesFixtures = fixtures
	return s
}

// nodeMemo keeps each node's last live answer for nodeReadMemoTTL.
type nodeMemo[T any] struct {
	mu      sync.Mutex
	entries map[string]nodeMemoEntry[T]
}

type nodeMemoEntry[T any] struct {
	at      time.Time
	payload T
}

func (m *nodeMemo[T]) get(nodeName string, now time.Time) (T, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.entries[nodeName]
	if !ok || now.Sub(entry.at) >= nodeReadMemoTTL {
		delete(m.entries, nodeName)
		var zero T
		return zero, false
	}
	return entry.payload, true
}

func (m *nodeMemo[T]) put(nodeName string, now time.Time, payload T) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.entries == nil {
		m.entries = map[string]nodeMemoEntry[T]{}
	}
	m.entries[nodeName] = nodeMemoEntry[T]{at: now, payload: payload}
}

// nodeRead describes one per-node runtime route to resolveNodeRead.
type nodeRead[T any] struct {
	what string
	memo *nodeMemo[T]
	// fixture returns the node's fixture or snapshot.ErrNotFound.
	fixture func(nodeName string) (T, error)
	// live reads the node; nil without live probing.
	live func(ctx context.Context, nodeName string) (T, error)
	// empty is the answer for a node with nothing to report.
	empty func(nodeName string) T
	// envelope reaches the payload's metadata and warnings.
	envelope func(payload *T) (*snapshot.Metadata, *[]snapshot.Warning)
}

// resolveNodeRead answers for one node. With live probing: a recent live
// answer, else one read; when that fails, the node's fixture or an empty
// answer, marked LIVE_PROBE_FAILED and degraded. Without live probing: the
// fixture, or an empty answer for a node the collector knows.
func resolveNodeRead[T any](ctx context.Context, s *Server, nodeName string, read nodeRead[T]) (T, error) {
	var zero T
	if memo, ok := read.memo.get(nodeName, s.now()); ok {
		return memo, nil
	}

	fixture, fixtureErr := read.fixture(nodeName)
	if fixtureErr != nil && !errors.Is(fixtureErr, snapshot.ErrNotFound) {
		return zero, fixtureErr
	}
	hasFixture := fixtureErr == nil
	if !hasFixture && !s.nodeMayExist(ctx, nodeName) {
		return zero, errUnknownNode
	}

	if read.live == nil {
		if hasFixture {
			return fixture, nil
		}
		return read.empty(nodeName), nil
	}

	probeCtx, cancel := context.WithTimeout(ctx, nodeReadProbeTimeout)
	defer cancel()
	payload, probeErr := read.live(probeCtx, nodeName)
	if probeErr == nil {
		read.memo.put(nodeName, s.now(), payload)
		return payload, nil
	}

	s.logger.Warn("live probe failed; falling back", "what", read.what, "node", nodeName, "fixture", hasFixture, "error", probeErr)
	payload = read.empty(nodeName)
	if hasFixture {
		payload = fixture
	}
	metadata, warnings := read.envelope(&payload)
	*warnings = append(slices.Clone(*warnings), snapshot.Warning{
		Code:    "LIVE_PROBE_FAILED",
		Message: fmt.Sprintf("Live probe collection failed for node %s: %v", nodeName, probeErr),
	})
	metadata.SourceHealth = snapshot.SourceDegraded
	return payload, nil
}

// serveNodeRead is the HTTP side shared by both routes: the path is
// <prefix><resource>/<node> and nothing else.
func serveNodeRead[T any](s *Server, w http.ResponseWriter, r *http.Request, prefix, resource, usage string, read nodeRead[T]) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	got, nodeName, found := strings.Cut(strings.TrimPrefix(r.URL.Path, prefix), "/")
	nodeName = strings.TrimSpace(nodeName)
	if !found || got != resource || nodeName == "" || strings.Contains(nodeName, "/") {
		http.Error(w, usage, http.StatusNotFound)
		return
	}

	payload, err := resolveNodeRead(r.Context(), s, nodeName, read)
	if err != nil {
		if errors.Is(err, errUnknownNode) {
			http.Error(w, fmt.Sprintf("node %q not found; %s", nodeName, usage), http.StatusNotFound)
			return
		}
		s.logger.Error("failed to resolve a node read", "what", read.what, "node", nodeName, "error", err)
		http.Error(w, fmt.Sprintf("failed to load %s: %v", read.what, err), http.StatusInternalServerError)
		return
	}

	metadata, _ := read.envelope(&payload)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set(headerSnapshotSourceHealth, metadata.SourceHealth)
	w.Header().Set(headerSnapshotNodeName, metadata.NodeName)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		s.logger.Error("failed to encode a node read", "what", read.what, "node", nodeName, "error", err)
	}
}

func (s *Server) nodeMetadata(schemaVersion, nodeName string) snapshot.Metadata {
	return snapshot.Metadata{
		SchemaVersion: schemaVersion,
		GeneratedAt:   s.now().UTC(),
		SourceHealth:  snapshot.SourceHealthy,
		NodeName:      nodeName,
	}
}

// fixtureMetadata fills what a fixture file may leave out.
func fixtureMetadata(metadata *snapshot.Metadata, schemaVersion, nodeName string) {
	metadata.NodeName = nodeName
	if metadata.SchemaVersion == "" {
		metadata.SchemaVersion = schemaVersion
	}
	if metadata.SourceHealth == "" {
		metadata.SourceHealth = snapshot.SourceHealthy
	}
}

// handleFRRBGP serves GET /api/v1/frr/bgp/<node>: what the node's FRR is
// doing, read with vtysh in the frr container of its frr-k8s pod. A node
// without an frr-k8s pod answers 200 with available false and no VRFs:
// there is no FRR to ask, which is not a failed probe.
func (s *Server) handleFRRBGP(w http.ResponseWriter, r *http.Request) {
	serveNodeRead(s, w, r, frrPrefix, "bgp", frrBGPPathUsage, s.frrBGPRead())
}

// frrBGPRead is the BGP runtime read, shared by the route and the MCP tool
// over it (mcp_tools.go).
func (s *Server) frrBGPRead() nodeRead[snapshot.FRRBGPResponse] {
	empty := func(nodeName string) snapshot.FRRBGPResponse {
		return snapshot.FRRBGPResponse{
			Metadata: s.nodeMetadata(snapshot.FRRBGPSchemaVersion, nodeName),
			Warnings: []snapshot.Warning{},
			VRFs:     []snapshot.BGPVRF{},
		}
	}
	read := nodeRead[snapshot.FRRBGPResponse]{
		what:  "BGP runtime",
		memo:  &s.frrBGPMemo,
		empty: empty,
		fixture: func(nodeName string) (snapshot.FRRBGPResponse, error) {
			if s.frrBGPFixtures == nil {
				return snapshot.FRRBGPResponse{}, snapshot.ErrNotFound
			}
			payload, err := s.frrBGPFixtures.GetByNode(nodeName)
			if err != nil {
				return snapshot.FRRBGPResponse{}, err
			}
			fixtureMetadata(&payload.Metadata, snapshot.FRRBGPSchemaVersion, nodeName)
			return payload, nil
		},
		envelope: func(payload *snapshot.FRRBGPResponse) (*snapshot.Metadata, *[]snapshot.Warning) {
			return &payload.Metadata, &payload.Warnings
		},
	}
	if s.frrBGPCollector != nil {
		read.live = func(ctx context.Context, nodeName string) (snapshot.FRRBGPResponse, error) {
			found, err := s.frrBGPCollector.CollectFRRBGP(ctx, nodeName)
			if err != nil {
				return snapshot.FRRBGPResponse{}, err
			}
			payload := empty(nodeName)
			payload.Available = found.Available
			if found.VRFs != nil {
				payload.VRFs = found.VRFs
			}
			payload.EVPNVNIs = found.EVPNVNIs
			if found.Warnings != nil {
				payload.Warnings = found.Warnings
			}
			return payload, nil
		}
	}
	return read
}

// handleHostRoutes serves GET /api/v1/host/routes/<node>: the node's
// kernel routing tables, read with `ip -j route show table all` in a
// host-networked pod on the node.
func (s *Server) handleHostRoutes(w http.ResponseWriter, r *http.Request) {
	serveNodeRead(s, w, r, hostPrefix, "routes", hostRoutesPathUsage, s.hostRoutesRead())
}

// hostRoutesRead is the kernel routes read, shared by the route and the MCP
// tools over it (mcp_tools.go).
func (s *Server) hostRoutesRead() nodeRead[snapshot.HostRoutesResponse] {
	empty := func(nodeName string) snapshot.HostRoutesResponse {
		return snapshot.HostRoutesResponse{
			Metadata: s.nodeMetadata(snapshot.HostRoutesSchemaVersion, nodeName),
			Warnings: []snapshot.Warning{},
			Routes:   []snapshot.HostRoute{},
		}
	}
	read := nodeRead[snapshot.HostRoutesResponse]{
		what:  "host routes",
		memo:  &s.hostRoutesMemo,
		empty: empty,
		fixture: func(nodeName string) (snapshot.HostRoutesResponse, error) {
			if s.hostRoutesFixtures == nil {
				return snapshot.HostRoutesResponse{}, snapshot.ErrNotFound
			}
			payload, err := s.hostRoutesFixtures.GetByNode(nodeName)
			if err != nil {
				return snapshot.HostRoutesResponse{}, err
			}
			fixtureMetadata(&payload.Metadata, snapshot.HostRoutesSchemaVersion, nodeName)
			return payload, nil
		},
		envelope: func(payload *snapshot.HostRoutesResponse) (*snapshot.Metadata, *[]snapshot.Warning) {
			return &payload.Metadata, &payload.Warnings
		},
	}
	if s.hostRoutesCollector != nil {
		read.live = func(ctx context.Context, nodeName string) (snapshot.HostRoutesResponse, error) {
			found, err := s.hostRoutesCollector.CollectHostRoutes(ctx, nodeName)
			if err != nil {
				return snapshot.HostRoutesResponse{}, err
			}
			payload := empty(nodeName)
			if found.Routes != nil {
				payload.Routes = found.Routes
			}
			if found.Warnings != nil {
				payload.Warnings = found.Warnings
			}
			return payload, nil
		}
	}
	return read
}
