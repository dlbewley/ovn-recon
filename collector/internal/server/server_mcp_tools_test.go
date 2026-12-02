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
