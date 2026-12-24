package server

import (
	"context"
	"errors"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dlbewley/ovn-recon/collector/internal/mcpserver"
	"github.com/dlbewley/ovn-recon/collector/internal/models"
	"github.com/dlbewley/ovn-recon/collector/internal/models/modelstest"
	"github.com/dlbewley/ovn-recon/collector/internal/netconfig"
	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

func TestNetworkConfigWithNoReaderSaysThereIsNone(t *testing.T) {
	srv := New(snapshot.NewFileStore("../../fixtures/snapshots", "default.json"))
	if _, _, err := srv.NetworkConfig(context.Background()); !errors.Is(err, mcpserver.ErrNoNetworkConfig) {
		t.Fatalf("err = %v, want ErrNoNetworkConfig", err)
	}
}

type liveReader struct{ *netconfig.FileReader }

func (liveReader) Live() bool { return true }

func TestNetworkConfigReportsWhetherTheReaderIsLive(t *testing.T) {
	store := snapshot.NewFileStore("../../fixtures/snapshots", "default.json")
	fixture := netconfig.NewFileReader("../../fixtures/network-config")
	for name, c := range map[string]struct {
		reader NetworkConfigReader
		live   bool
	}{"a fixture": {fixture, false}, "the cluster": {liveReader{fixture}, true}} {
		request, live, err := New(store).WithNetworkConfig(c.reader).NetworkConfig(context.Background())
		if err != nil || live != c.live || request.OperatorNetwork.Object == nil {
			t.Errorf("%s: live = %v, err = %v, operator network read = %v", name, live, err, request.OperatorNetwork.Error)
		}
	}
}

// The whole path a client takes, as the collector runs in fixture mode with
// the sidecar beside it: HTTP to /mcp, the fixture reader, the Unix socket,
// the real bundle.
func TestMCPNetworkConfigOverHTTPWithTheRealSidecar(t *testing.T) {
	store := snapshot.NewFileStore("../../fixtures/snapshots", "default.json")
	srv := New(store).WithNodeLister(store).
		WithNetworkConfig(netconfig.NewFileReader("../../fixtures/network-config")).
		WithMCP(mcpserver.Options{Models: models.NewClient(modelstest.Start(t))})
	session := mcpSession(t, srv)

	var output mcpserver.GetNetworkConfigOutput
	callTool(t, session, "get_network_config", nil, &output)
	if output.Live || output.SettingsTotal < 30 || len(output.Capabilities) < 5 || len(output.Overview) == 0 {
		t.Errorf("answer = live %v, %d settings, %d capabilities, %d headlines", output.Live, output.SettingsTotal, len(output.Capabilities), len(output.Overview))
	}

	// The same server with no sidecar: the tool says so, as a tool error a
	// model reads, and the rest of the server answers.
	bare := mcpSession(t, New(store).WithNodeLister(store).
		WithNetworkConfig(netconfig.NewFileReader("../../fixtures/network-config")).
		WithMCP(mcpserver.Options{}))
	result, err := bare.CallTool(context.Background(), &sdk.CallToolParams{Name: "get_network_config"})
	if err != nil || !result.IsError {
		t.Fatalf("want a tool error, got err=%v result=%+v", err, result)
	}
	text := ""
	for _, content := range result.Content {
		if part, ok := content.(*sdk.TextContent); ok {
			text += part.Text
		}
	}
	if !strings.Contains(text, "derived-model sidecar") || !strings.Contains(text, "every other tool works without it") {
		t.Errorf("tool error = %q", text)
	}
	var nodes mcpserver.ListNodesOutput
	callTool(t, bare, "list_nodes", nil, &nodes)
	if nodes.Total == 0 {
		t.Error("list_nodes answers nothing without the sidecar")
	}
}
