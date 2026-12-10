package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dlbewley/ovn-recon/collector/internal/mcpserver"
	"github.com/dlbewley/ovn-recon/collector/internal/probe"
	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

// mcpSession serves srv over HTTP and connects the SDK's Streamable HTTP
// client to /mcp, as a gateway or desktop client would.
func mcpSession(t *testing.T, srv *Server) *sdk.ClientSession {
	t.Helper()
	httpServer := httptest.NewServer(srv.Handler())
	t.Cleanup(httpServer.Close)
	client := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, nil)
	session, err := client.Connect(context.Background(), &sdk.StreamableClientTransport{Endpoint: httpServer.URL + mcpserver.Path}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func callTool(t *testing.T, session *sdk.ClientSession, name string, arguments map[string]any, out any) {
	t.Helper()
	result, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: arguments})
	if err != nil || result.IsError {
		t.Fatalf("%s: err=%v result=%+v", name, err, result)
	}
	data, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, out); err != nil {
		t.Fatalf("decode %s: %v", name, err)
	}
}

// TestMCPFindAgreesWithTheLookupRoute: find and GET /api/v1/lookup/ are one
// search, so they report the same rows in the same order.
func TestMCPFindAgreesWithTheLookupRoute(t *testing.T) {
	srv := fixtureServer().WithMCP(mcpserver.Options{})
	session := mcpSession(t, srv)

	var lookup snapshot.LookupResponse
	if rr := getJSON(t, srv, "/api/v1/lookup/ip/10.131.0.17", &lookup); rr.Code != 200 || lookup.Total == 0 {
		t.Fatalf("lookup route: %d with %d hits", rr.Code, lookup.Total)
	}
	var found mcpserver.FindOutput
	callTool(t, session, "find", map[string]any{"value": "10.131.0.17", "response_format": "detailed", "limit": 100}, &found)
	if found.Total != lookup.Total || len(found.Hits) != len(lookup.Hits) || found.ZonesSearched != len(lookup.Zones) {
		t.Fatalf("find has %d of %d hits over %d zones; the route %d of %d over %d", len(found.Hits), found.Total, found.ZonesSearched, len(lookup.Hits), lookup.Total, len(lookup.Zones))
	}
	for index, hit := range lookup.Hits {
		got := found.Hits[index]
		if got.Node != hit.Node || got.RowUUID != hit.RowUUID || got.Table != string(hit.Table) || got.MatchType != string(hit.MatchType) || got.Network != hit.Network {
			t.Errorf("hit %d: find %+v, route %+v", index, got, hit)
		}
	}
}

// TestMCPToolsOverHTTPInFixtureMode calls the other tools of ovn-recon-khy.4
// through the HTTP transport on the collector as `make run` starts it.
func TestMCPToolsOverHTTPInFixtureMode(t *testing.T) {
	store := snapshot.NewFileStore("../../fixtures/snapshots", "default.json")
	srv := New(store).WithNodeLister(store).WithOVSBonds(nil, snapshot.NewOVSBondFixtures(ovsBondsFixtureDir)).WithMCP(mcpserver.Options{})
	session := mcpSession(t, srv)

	var policy mcpserver.ExplainPolicyOutput
	callTool(t, session, "explain_policy", map[string]any{"pod": "openshift-dns/dns-default-bp9pw"}, &policy)
	if policy.Node != "cnv-1" || len(policy.Ports) != 1 || policy.Ports[0].ACLCount != 9 {
		t.Errorf("explain_policy: node %q, %d ports", policy.Node, len(policy.Ports))
	}

	var service mcpserver.GetServiceOutput
	callTool(t, session, "get_service", map[string]any{"service": "openshift-dns/dns-default"}, &service)
	if len(service.ZonesCarrying) != 3 || service.Total == 0 {
		t.Errorf("get_service: %d load balancers in %v", service.Total, service.ZonesCarrying)
	}

	var construct mcpserver.GetConstructOutput
	callTool(t, session, "get_construct", map[string]any{"node": "cnv-2", "kind": "router", "name": "GR_cnv-2"}, &construct)
	if construct.Counts.Ports != 2 || len(construct.NAT) == 0 {
		t.Errorf("get_construct: %+v", construct.Counts)
	}

	// Without a cluster the bonds are a fixture, and the answer says so.
	var bonds mcpserver.GetBondStateOutput
	callTool(t, session, "get_bond_state", map[string]any{"node": "cnv-1"}, &bonds)
	if bonds.Live || len(bonds.Bonds) != 1 || !strings.HasPrefix(bonds.Provenance, "NOT LIVE") {
		t.Errorf("get_bond_state in fixture mode: live=%v provenance=%q", bonds.Live, bonds.Provenance)
	}
}

// TestMCPBondStateIsLiveOnlyWhenTheNodeAnswered: live follows the probe, not
// the presence of data.
func TestMCPBondStateIsLiveOnlyWhenTheNodeAnswered(t *testing.T) {
	collector := &fakeBondCollector{bonds: []snapshot.OVSBond{liveBond()}}
	srv := newBondsServer(collector, []string{"cnv-1"}).WithMCP(mcpserver.Options{})
	session := mcpSession(t, srv)

	var live mcpserver.GetBondStateOutput
	callTool(t, session, "get_bond_state", map[string]any{"node": "cnv-1"}, &live)
	if !live.Live || live.SourceHealth != snapshot.SourceHealthy || collector.calls != 1 || collector.nodes[0] != "cnv-1" {
		t.Errorf("live read: live=%v health=%s calls=%d", live.Live, live.SourceHealth, collector.calls)
	}

	// An unknown node never reaches the collector's exec.
	result, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: "get_bond_state", Arguments: map[string]any{"node": "cnv-9"}})
	if err != nil || !result.IsError || collector.calls != 1 {
		t.Errorf("unknown node: err=%v isError=%v calls=%d, want a tool error and no probe", err, result != nil && result.IsError, collector.calls)
	}

	failing := &fakeBondCollector{err: errors.New("ovs-vswitchd not reachable")}
	session = mcpSession(t, newBondsServer(failing, []string{"cnv-1"}).WithMCP(mcpserver.Options{}))
	var failed mcpserver.GetBondStateOutput
	callTool(t, session, "get_bond_state", map[string]any{"node": "cnv-1"}, &failed)
	if failed.Live || failed.SourceHealth != snapshot.SourceDegraded || len(failed.Bonds) != 1 || !strings.Contains(failed.Provenance, "read of the node failed") {
		t.Errorf("failed probe: live=%v health=%s provenance=%q", failed.Live, failed.SourceHealth, failed.Provenance)
	}
}

// TestMCPBGPAndRouteToolsFollowTheProbe: the tools of ovn-recon-khy.12 stand
// on the two per-node routes, so live follows the probe, a failed probe
// serves the fixture marked LIVE_PROBE_FAILED, and fixture mode says it is
// not live.
func TestMCPBGPAndRouteToolsFollowTheProbe(t *testing.T) {
	bgpCollector := &fakeBGPCollector{result: liveBGP()}
	routesCollector := &fakeRoutesCollector{result: probe.HostRoutes{Routes: []snapshot.HostRoute{
		{Destination: "0.0.0.0/0", Family: "ipv4", Gateway: "192.0.2.1", Device: "br-ex", TableID: 254, Protocol: "dhcp", Type: "unicast", Metric: 48},
		{Destination: "10.254.254.0/24", Family: "ipv4", Gateway: "192.0.2.1", Device: "br-ex", TableID: 254, Protocol: "bgp", Type: "unicast", Metric: 20},
	}}}
	srv := newNodeReadsServer(bgpCollector, routesCollector, []string{"cnv-1"}).WithMCP(mcpserver.Options{})
	session := mcpSession(t, srv)

	var bgp mcpserver.GetBGPStateOutput
	callTool(t, session, "get_bgp_state", map[string]any{"node": "cnv-1"}, &bgp)
	if !bgp.Live || !bgp.Available || bgp.SourceHealth != snapshot.SourceHealthy || len(bgp.VRFs) == 0 || bgpCollector.calls != 1 {
		t.Errorf("live BGP: live=%v available=%v vrfs=%d calls=%d", bgp.Live, bgp.Available, len(bgp.VRFs), bgpCollector.calls)
	}
	var routes mcpserver.GetHostRoutesOutput
	callTool(t, session, "get_host_routes", map[string]any{"node": "cnv-1", "protocol": "bgp"}, &routes)
	if !routes.Live || routes.Total != 2 || routes.Matched != 1 {
		t.Errorf("live routes: live=%v total=%d matched=%d", routes.Live, routes.Total, routes.Matched)
	}
	// One read serves the tool and the match after it (the 3 second memo).
	var match mcpserver.MatchRouteOutput
	callTool(t, session, "match_route", map[string]any{"node": "cnv-1", "destination": "10.254.254.9"}, &match)
	if !match.Live || match.Route == nil || match.Route.Protocol != "bgp" || routesCollector.calls != 1 {
		t.Errorf("live match: live=%v route=%+v calls=%d", match.Live, match.Route, routesCollector.calls)
	}

	// An unknown node never reaches an exec.
	for tool, arguments := range map[string]map[string]any{
		"get_bgp_state":   {"node": "cnv-9"},
		"get_host_routes": {"node": "cnv-9"},
		"match_route":     {"node": "cnv-9", "destination": "10.0.0.1"},
	} {
		result, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: tool, Arguments: arguments})
		if err != nil || !result.IsError {
			t.Errorf("%s on an unknown node: err=%v, want a tool error", tool, err)
		}
	}
	if bgpCollector.calls != 1 || routesCollector.calls != 1 {
		t.Errorf("an unknown node was probed: bgp=%d routes=%d", bgpCollector.calls, routesCollector.calls)
	}

	// A node with no frr-k8s pod: available false, and still a live answer.
	session = mcpSession(t, newNodeReadsServer(&fakeBGPCollector{result: probe.FRRBGP{}}, nil, []string{"cnv-1"}).WithMCP(mcpserver.Options{}))
	var noFRR mcpserver.GetBGPStateOutput
	callTool(t, session, "get_bgp_state", map[string]any{"node": "cnv-1"}, &noFRR)
	if !noFRR.Live || noFRR.Available || !strings.Contains(noFRR.Summary, "no frr-k8s pod") {
		t.Errorf("no frr-k8s pod: live=%v available=%v summary=%q", noFRR.Live, noFRR.Available, noFRR.Summary)
	}

	// A failed probe serves the fixture, marked.
	failing := newNodeReadsServer(&fakeBGPCollector{err: errors.New("no frr container")}, &fakeRoutesCollector{err: errors.New("exec refused")}, []string{"cnv-1"})
	session = mcpSession(t, failing.WithMCP(mcpserver.Options{}))
	var failedBGP mcpserver.GetBGPStateOutput
	callTool(t, session, "get_bgp_state", map[string]any{"node": "cnv-1"}, &failedBGP)
	var failedRoutes mcpserver.GetHostRoutesOutput
	callTool(t, session, "get_host_routes", map[string]any{"node": "cnv-1"}, &failedRoutes)
	var failedMatch mcpserver.MatchRouteOutput
	callTool(t, session, "match_route", map[string]any{"node": "cnv-1", "destination": "10.65.0.9", "vrf": "mp5-udn-vrf"}, &failedMatch)
	for tool, got := range map[string]struct {
		live       bool
		health     string
		provenance string
		warnings   []mcpserver.Warning
	}{
		"get_bgp_state":   {failedBGP.Live, failedBGP.SourceHealth, failedBGP.Provenance, failedBGP.Warnings},
		"get_host_routes": {failedRoutes.Live, failedRoutes.SourceHealth, failedRoutes.Provenance, failedRoutes.Warnings},
		"match_route":     {failedMatch.Live, failedMatch.SourceHealth, failedMatch.Provenance, failedMatch.Warnings},
	} {
		if got.live || got.health != snapshot.SourceDegraded || !strings.Contains(got.provenance, "read of the node failed") ||
			len(got.warnings) != 1 || got.warnings[0].Code != "LIVE_PROBE_FAILED" {
			t.Errorf("%s after a failed probe: live=%v health=%s provenance=%q warnings=%+v", tool, got.live, got.health, got.provenance, got.warnings)
		}
	}
	if len(failedBGP.VRFs) != 2 || failedRoutes.Total != 44 || failedMatch.Route == nil || failedMatch.Route.Destination != "10.65.0.0/24" {
		t.Errorf("the fixture did not stand in: vrfs=%d routes=%d match=%+v", len(failedBGP.VRFs), failedRoutes.Total, failedMatch.Route)
	}

	// Without a cluster: the fixture, and the answer says it is not live.
	session = mcpSession(t, newNodeReadsServer(nil, nil, []string{"cnv-1"}).WithMCP(mcpserver.Options{}))
	var fixture mcpserver.GetBGPStateOutput
	callTool(t, session, "get_bgp_state", map[string]any{"node": "cnv-1", "prefix": "10.65.0.0/24"}, &fixture)
	if fixture.Live || !strings.HasPrefix(fixture.Provenance, "NOT LIVE: this collector runs without a cluster") || !strings.Contains(fixture.Summary, "10.65.0.0/24 is advertised to 192.0.2.1") {
		t.Errorf("fixture mode: live=%v provenance=%q summary=%q", fixture.Live, fixture.Provenance, fixture.Summary)
	}
}
