package probe

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

// bgpStateCommand prints three JSON documents in one exec: every VRF's
// peers, and every VRF's IPv4 and IPv6 unicast table (ovn-recon-az0.4).
var bgpStateCommand = []string{
	"vtysh",
	"-c", "show bgp vrf all summary json",
	"-c", "show bgp vrf all ipv4 unicast json",
	"-c", "show bgp vrf all ipv6 unicast json",
}

const (
	// maxBGPRoutesPerVRF and maxBGPAdvertisedPerPeer bound the answer on a
	// node that carries a large table; the counts stay whole.
	maxBGPRoutesPerVRF      = 2000
	maxBGPAdvertisedPerPeer = 2000
	// maxBGPAdvertisedQueries bounds the second exec, one vtysh command
	// per Established unicast session.
	maxBGPAdvertisedQueries = 64
)

const bgpStateEstablished = "Established"

// FRRRunnerFactory resolves a runner that executes only in the frr
// container of the named node's frr-k8s pod.
type FRRRunnerFactory interface {
	FRRRunnerForNode(nodeName string) (Runner, error)
}

// FRRBGP is what one read of a node's FRR found. Available is false, with
// nothing else set, on a node that has no frr-k8s pod.
type FRRBGP struct {
	Available bool
	VRFs      []snapshot.BGPVRF
	Warnings  []snapshot.Warning
}

// FRRBGPCollector reads a node's BGP runtime state live.
type FRRBGPCollector struct {
	runnerFactory      FRRRunnerFactory
	logger             *slog.Logger
	includeProbeOutput bool
}

// NewFRRBGPCollector constructs a live BGP runtime collector.
func NewFRRBGPCollector(factory FRRRunnerFactory, logger *slog.Logger, includeProbeOutput bool) *FRRBGPCollector {
	if logger == nil {
		logger = slog.Default()
	}
	return &FRRBGPCollector{runnerFactory: factory, logger: logger, includeProbeOutput: includeProbeOutput}
}

// CollectFRRBGP asks the node's FRR, in two execs: the peers and tables of
// every VRF, then what was advertised to each Established unicast peer. A
// node with no frr-k8s pod is not a failure: it answers Available false.
// Failing to read the advertised routes costs only those lists.
func (c *FRRBGPCollector) CollectFRRBGP(ctx context.Context, nodeName string) (FRRBGP, error) {
	runner, err := c.runnerFactory.FRRRunnerForNode(nodeName)
	if err != nil {
		return FRRBGP{}, fmt.Errorf("resolve probe runner: %w", err)
	}
	logger := c.logger.With("node", nodeName)
	start := time.Now()
	raw, err := runner.Run(ctx, bgpStateCommand)
	if err != nil {
		if errors.Is(err, ErrNoExecTarget) {
			logger.Debug("no frr-k8s pod on the node; BGP runtime is not available")
			return FRRBGP{Available: false, VRFs: []snapshot.BGPVRF{}, Warnings: []snapshot.Warning{}}, nil
		}
		logger.Warn("BGP runtime probe failed", "durationMs", time.Since(start).Milliseconds(), "error", err)
		return FRRBGP{}, fmt.Errorf("vtysh show bgp: %w", err)
	}
	logProbeOutput(logger, c.includeProbeOutput, bgpStateCommand, raw)
	result, err := ParseBGPState(raw)
	if err != nil {
		return FRRBGP{}, err
	}

	queries := advertisedQueries(result.VRFs)
	if len(queries) > maxBGPAdvertisedQueries {
		result.Warnings = append(result.Warnings, snapshot.Warning{
			Code:    snapshot.WarningBGPAdvertisedUnavailable,
			Message: fmt.Sprintf("Advertised routes were read for %d of %d Established sessions.", maxBGPAdvertisedQueries, len(queries)),
		})
		queries = queries[:maxBGPAdvertisedQueries]
	}
	if len(queries) > 0 {
		command := []string{"vtysh"}
		for _, query := range queries {
			command = append(command, "-c", query.command)
		}
		advertisedRaw, advertisedErr := runner.Run(ctx, command)
		if advertisedErr == nil {
			logProbeOutput(logger, c.includeProbeOutput, command, advertisedRaw)
			advertisedErr = applyAdvertised(&result, queries, advertisedRaw)
		}
		if advertisedErr != nil {
			logger.Warn("BGP advertised routes probe failed", "error", advertisedErr)
			result.Warnings = append(result.Warnings, snapshot.Warning{
				Code:    snapshot.WarningBGPAdvertisedUnavailable,
				Message: fmt.Sprintf("Advertised routes could not be read: %v", advertisedErr),
			})
		}
	}
	logger.Debug("BGP runtime collected", "durationMs", time.Since(start).Milliseconds(), "vrfCount", len(result.VRFs))
	return result, nil
}

type frrSummaryFamily struct {
	RouterID string                    `json:"routerId"`
	AS       int64                     `json:"as"`
	Peers    map[string]frrSummaryPeer `json:"peers"`
}

type frrSummaryPeer struct {
	Hostname               string `json:"hostname"`
	RemoteAS               int64  `json:"remoteAs"`
	LocalAS                int64  `json:"localAs"`
	State                  string `json:"state"`
	PeerState              string `json:"peerState"`
	PeerUptimeMsec         *int64 `json:"peerUptimeMsec"`
	PfxRcd                 *int64 `json:"pfxRcd"`
	PfxSnt                 *int64 `json:"pfxSnt"`
	ConnectionsEstablished *int64 `json:"connectionsEstablished"`
	ConnectionsDropped     *int64 `json:"connectionsDropped"`
}

type frrTable struct {
	RouterID string               `json:"routerId"`
	LocalAS  int64                `json:"localAS"`
	Routes   map[string][]frrPath `json:"routes"`
}

type frrPath struct {
	Valid     bool   `json:"valid"`
	BestPath  bool   `json:"bestpath"`
	PeerID    string `json:"peerId"`
	Path      string `json:"path"`
	Origin    string `json:"origin"`
	Metric    *int64 `json:"metric"`
	LocPrf    *int64 `json:"locPrf"`
	NHVRFName string `json:"nhVrfName"`
	NextHops  []struct {
		IP string `json:"ip"`
	} `json:"nexthops"`
}

type frrAdvertised struct {
	Warning          string `json:"warning"`
	AdvertisedRoutes map[string]struct {
		NextHop       string `json:"nextHop"`
		NextHopGlobal string `json:"nextHopGlobal"`
		Path          string `json:"path"`
		Origin        string `json:"origin"`
		Metric        *int64 `json:"metric"`
	} `json:"advertisedRoutes"`
}

// ParseBGPState parses bgpStateCommand's output into every VRF FRR runs BGP
// in, with its peers and its table. Advertised lists are left empty.
func ParseBGPState(output string) (FRRBGP, error) {
	documents := decodeJSONDocuments(output)
	if len(documents) != 3 {
		return FRRBGP{}, fmt.Errorf("vtysh show bgp: expected the summary and two tables, got %d JSON documents: %s", len(documents), snippet(output))
	}
	result := FRRBGP{Available: true, VRFs: []snapshot.BGPVRF{}, Warnings: []snapshot.Warning{}}
	vrfs := map[string]*snapshot.BGPVRF{}
	vrf := func(name string) *snapshot.BGPVRF {
		if vrfs[name] == nil {
			vrfs[name] = &snapshot.BGPVRF{Name: name, Peers: []snapshot.BGPPeer{}, Routes: []snapshot.BGPRoute{}}
		}
		return vrfs[name]
	}

	// The summary: VRF -> address family -> peers. A VRF with no neighbours
	// is an empty object.
	var summary map[string]json.RawMessage
	if err := json.Unmarshal(documents[0], &summary); err != nil {
		return FRRBGP{}, fmt.Errorf("decode the BGP summary: %w", err)
	}
	for name, raw := range summary {
		var families map[string]frrSummaryFamily
		if json.Unmarshal(raw, &families) != nil {
			continue // {"warning": "..."} and the like
		}
		entry := vrf(name)
		for family, body := range families {
			if entry.RouterID == "" {
				entry.RouterID = body.RouterID
			}
			if entry.LocalAS == 0 {
				entry.LocalAS = body.AS
			}
			for address, peer := range body.Peers {
				entry.Peers = append(entry.Peers, snapshot.BGPPeer{
					Address:                address,
					AddressFamily:          family,
					Hostname:               peer.Hostname,
					RemoteAS:               peer.RemoteAS,
					LocalAS:                peer.LocalAS,
					State:                  peer.State,
					PeerState:              peer.PeerState,
					UptimeMs:               peer.PeerUptimeMsec,
					PrefixesReceived:       peer.PfxRcd,
					PrefixesSent:           peer.PfxSnt,
					ConnectionsEstablished: peer.ConnectionsEstablished,
					ConnectionsDropped:     peer.ConnectionsDropped,
					Advertised:             []snapshot.BGPAdvertisedRoute{},
				})
			}
		}
	}

	truncated := []string{}
	for index, family := range []string{snapshot.BGPIPv4Unicast, snapshot.BGPIPv6Unicast} {
		var tables map[string]json.RawMessage
		if err := json.Unmarshal(documents[index+1], &tables); err != nil {
			return FRRBGP{}, fmt.Errorf("decode the %s BGP table: %w", family, err)
		}
		for name, raw := range tables {
			var table frrTable
			if json.Unmarshal(raw, &table) != nil {
				continue
			}
			entry := vrf(name)
			if entry.RouterID == "" {
				entry.RouterID = table.RouterID
			}
			if entry.LocalAS == 0 {
				entry.LocalAS = table.LocalAS
			}
			entry.TotalRoutes += len(table.Routes)
			for _, prefix := range sortedPrefixes(table.Routes) {
				if len(entry.Routes) >= maxBGPRoutesPerVRF {
					if !slices.Contains(truncated, name) {
						truncated = append(truncated, name)
					}
					break
				}
				route := snapshot.BGPRoute{Prefix: prefix, AddressFamily: family, Paths: []snapshot.BGPPath{}}
				for _, path := range table.Routes[prefix] {
					hops := []string{}
					for _, hop := range path.NextHops {
						if hop.IP != "" && !slices.Contains(hops, hop.IP) {
							hops = append(hops, hop.IP)
						}
					}
					peer := path.PeerID
					if peer == "(unspec)" {
						peer = ""
					}
					route.Paths = append(route.Paths, snapshot.BGPPath{
						Valid:     path.Valid,
						Best:      path.BestPath,
						Peer:      peer,
						ASPath:    path.Path,
						Origin:    path.Origin,
						NextHops:  hops,
						Metric:    path.Metric,
						LocalPref: path.LocPrf,
						SourceVRF: path.NHVRFName,
					})
				}
				entry.Routes = append(entry.Routes, route)
			}
		}
	}
	if len(truncated) > 0 {
		slices.Sort(truncated)
		result.Warnings = append(result.Warnings, snapshot.Warning{
			Code:    snapshot.WarningBGPRoutesTruncated,
			Message: fmt.Sprintf("The BGP table of %s is cut at %d routes; totalRoutes counts them all.", strings.Join(truncated, ", "), maxBGPRoutesPerVRF),
		})
	}

	for _, entry := range vrfs {
		slices.SortFunc(entry.Peers, func(a, b snapshot.BGPPeer) int {
			return cmp.Or(compareAddresses(a.Address, b.Address), cmp.Compare(a.AddressFamily, b.AddressFamily))
		})
		result.VRFs = append(result.VRFs, *entry)
	}
	slices.SortFunc(result.VRFs, func(a, b snapshot.BGPVRF) int {
		if (a.Name == "default") != (b.Name == "default") {
			if a.Name == "default" {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Name, b.Name)
	})
	return result, nil
}

type advertisedQuery struct {
	vrf, peer, family string
	command           string
}

// advertisedQueries is one vtysh command per Established IPv4 or IPv6
// unicast session, in the order of vrfs. A name FRR would not take as one
// word is skipped.
func advertisedQueries(vrfs []snapshot.BGPVRF) []advertisedQuery {
	queries := []advertisedQuery{}
	for _, vrf := range vrfs {
		for _, peer := range vrf.Peers {
			var afi string
			switch peer.AddressFamily {
			case snapshot.BGPIPv4Unicast:
				afi = "ipv4"
			case snapshot.BGPIPv6Unicast:
				afi = "ipv6"
			default:
				continue
			}
			if peer.State != bgpStateEstablished || !vtyshWord(vrf.Name) || !vtyshWord(peer.Address) {
				continue
			}
			queries = append(queries, advertisedQuery{
				vrf: vrf.Name, peer: peer.Address, family: peer.AddressFamily,
				command: fmt.Sprintf("show bgp vrf %s %s unicast neighbors %s advertised-routes json", vrf.Name, afi, peer.Address),
			})
		}
	}
	return queries
}

// vtyshWord is true for a VRF or neighbour name that is one vtysh token.
func vtyshWord(value string) bool {
	if value == "" {
		return false
	}
	for _, char := range value {
		switch {
		case char >= 'a' && char <= 'z', char >= 'A' && char <= 'Z', char >= '0' && char <= '9':
		case strings.ContainsRune(".:-_%@", char):
		default:
			return false
		}
	}
	return true
}

// applyAdvertised lays the answers of the advertised-routes commands, one
// JSON document each and in order, onto their peers. FRR answers a
// neighbour it does not know with {"warning": ...}, which leaves the list
// empty.
func applyAdvertised(result *FRRBGP, queries []advertisedQuery, output string) error {
	documents := decodeJSONDocuments(output)
	if len(documents) != len(queries) {
		return fmt.Errorf("expected %d JSON documents, got %d: %s", len(queries), len(documents), snippet(output))
	}
	truncated := []string{}
	for index, query := range queries {
		var answer frrAdvertised
		if err := json.Unmarshal(documents[index], &answer); err != nil {
			return fmt.Errorf("decode the routes advertised to %s: %w", query.peer, err)
		}
		routes := []snapshot.BGPAdvertisedRoute{}
		for _, prefix := range sortedPrefixes(answer.AdvertisedRoutes) {
			if len(routes) >= maxBGPAdvertisedPerPeer {
				truncated = append(truncated, query.peer)
				break
			}
			route := answer.AdvertisedRoutes[prefix]
			routes = append(routes, snapshot.BGPAdvertisedRoute{
				Prefix:  prefix,
				NextHop: cmp.Or(route.NextHop, route.NextHopGlobal),
				ASPath:  route.Path,
				Origin:  route.Origin,
				Metric:  route.Metric,
			})
		}
		for v := range result.VRFs {
			if result.VRFs[v].Name != query.vrf {
				continue
			}
			for p := range result.VRFs[v].Peers {
				peer := &result.VRFs[v].Peers[p]
				if peer.Address == query.peer && peer.AddressFamily == query.family {
					peer.Advertised = routes
				}
			}
		}
	}
	if len(truncated) > 0 {
		result.Warnings = append(result.Warnings, snapshot.Warning{
			Code:    snapshot.WarningBGPRoutesTruncated,
			Message: fmt.Sprintf("The routes advertised to %s are cut at %d; prefixesSent counts them all.", strings.Join(truncated, ", "), maxBGPAdvertisedPerPeer),
		})
	}
	return nil
}

// sortedPrefixes orders a table's keys by address then length, with
// anything that is not a prefix last, by name.
func sortedPrefixes[V any](routes map[string]V) []string {
	prefixes := make([]string, 0, len(routes))
	for prefix := range routes {
		prefixes = append(prefixes, prefix)
	}
	slices.SortFunc(prefixes, func(a, b string) int {
		pa, errA := netip.ParsePrefix(a)
		pb, errB := netip.ParsePrefix(b)
		switch {
		case errA != nil && errB != nil:
			return cmp.Compare(a, b)
		case errA != nil:
			return 1
		case errB != nil:
			return -1
		}
		return cmp.Or(pa.Addr().Compare(pb.Addr()), cmp.Compare(pa.Bits(), pb.Bits()))
	})
	return prefixes
}

func compareAddresses(a, b string) int {
	pa, errA := netip.ParseAddr(a)
	pb, errB := netip.ParseAddr(b)
	if errA != nil || errB != nil {
		return cmp.Compare(a, b)
	}
	return pa.Compare(pb)
}
