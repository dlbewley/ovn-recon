package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dlbewley/ovn-recon/collector/internal/mcpserver"
	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

// fixtureServer is the collector as `make run` starts it: the fixture corpus,
// no live probing.
func fixtureServer() *Server {
	store := snapshot.NewFileStore("../../fixtures/snapshots", "default.json")
	return New(store).WithNodeLister(store)
}

// TestMCPIsServedOnlyWhenEnabled: /mcp is opt-in, and turning it on leaves
// the REST routes as they were.
func TestMCPIsServedOnlyWhenEnabled(t *testing.T) {
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	post := func(srv *Server) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, mcpserver.Path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, req)
		return rr
	}

	if rr := post(fixtureServer()); rr.Code != http.StatusNotFound {
		t.Errorf("without WithMCP: POST /mcp = %d, want 404", rr.Code)
	}

	enabled := fixtureServer().WithMCP(mcpserver.Options{})
	var status snapshot.CollectorStatus
	if rr := getJSON(t, enabled, "/api/v1/status", &status); rr.Code != http.StatusOK || len(status.Zones) != 3 {
		t.Errorf("with WithMCP: GET /api/v1/status = %d with %d zones, want 200 with 3", rr.Code, len(status.Zones))
	}
	// Stateless: a session is neither issued nor opened.
	req := httptest.NewRequest(http.MethodGet, mcpserver.Path, nil)
	req.Header.Set("Accept", "text/event-stream")
	rr := httptest.NewRecorder()
	enabled.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET /mcp = %d, want 405 (stateless)", rr.Code)
	}
}

// TestMCPOverHTTPAgreesWithTheStatusRoute drives /mcp with the SDK's
// Streamable HTTP client, as a gateway or desktop client would, and checks
// list_nodes against the REST route it stands on.
func TestMCPOverHTTPAgreesWithTheStatusRoute(t *testing.T) {
	srv := fixtureServer().WithMCP(mcpserver.Options{})
	httpServer := httptest.NewServer(srv.Handler())
	defer httpServer.Close()

	ctx := context.Background()
	client := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, nil)
	session, err := client.Connect(ctx, &sdk.StreamableClientTransport{Endpoint: httpServer.URL + mcpserver.Path}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer session.Close()
	if id := session.ID(); id != "" {
		t.Errorf("session id = %q, want none from a stateless server", id)
	}

	var status snapshot.CollectorStatus
	if rr := getJSON(t, srv, "/api/v1/status", &status); rr.Code != http.StatusOK {
		t.Fatalf("status: %d", rr.Code)
	}

	result, err := session.CallTool(ctx, &sdk.CallToolParams{Name: "list_nodes", Arguments: map[string]any{"response_format": "detailed"}})
	if err != nil || result.IsError {
		t.Fatalf("list_nodes: err=%v result=%+v", err, result)
	}
	data, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var output mcpserver.ListNodesOutput
	if err := json.Unmarshal(data, &output); err != nil {
		t.Fatalf("decode list_nodes: %v", err)
	}
	if len(output.Zones) != len(status.Zones) || output.SourceHealth != status.Metadata.SourceHealth {
		t.Fatalf("list_nodes has %d zones (%s), status has %d (%s)", len(output.Zones), output.SourceHealth, len(status.Zones), status.Metadata.SourceHealth)
	}
	for index, zone := range status.Zones {
		got := output.Zones[index]
		if got.Node != zone.NodeName || got.SourceHealth != zone.SourceHealth || got.OVNVersion != zone.OVNVersion ||
			got.GeneratedAt != zone.GeneratedAt.UTC().Format("2006-01-02T15:04:05Z07:00") || len(got.Warnings) != len(zone.Warnings) {
			t.Errorf("zone %d: list_nodes %+v, status %+v", index, got, zone)
		}
	}

	summary, err := session.CallTool(ctx, &sdk.CallToolParams{Name: "get_logical_summary", Arguments: map[string]any{"node": "cnv-2"}})
	if err != nil || summary.IsError {
		t.Fatalf("get_logical_summary: err=%v result=%+v", err, summary)
	}
	resource, err := session.ReadResource(ctx, &sdk.ReadResourceParams{URI: "ovnrecon://nodes/cnv-2/snapshot"})
	if err != nil || len(resource.Contents) != 1 || !strings.Contains(resource.Contents[0].Text, `"nodeName":"cnv-2"`) {
		t.Fatalf("read node snapshot: err=%v", err)
	}
}
