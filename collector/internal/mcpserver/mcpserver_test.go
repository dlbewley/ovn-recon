package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

// fixturesDir is the corpus `make run` serves.
const fixturesDir = "../../fixtures/snapshots"

// testNow is after every fixture's generatedAt, so ages are positive.
var testNow = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

// fixtureSource is a Source over snapshot files, as the collector is in
// fixture mode, with knobs for the states the fixtures do not hold.
type fixtureSource struct {
	store    *snapshot.FileStore
	nodes    []string // overrides the store's list when set
	warnings []snapshot.Warning
	warmUp   *snapshot.WarmUp
	nodesErr error
}

func newFixtureSource() *fixtureSource {
	return &fixtureSource{store: snapshot.NewFileStore(fixturesDir, "default.json")}
}

func (s *fixtureSource) Nodes(ctx context.Context) ([]string, error) {
	if s.nodesErr != nil {
		return nil, s.nodesErr
	}
	if s.nodes != nil {
		return s.nodes, nil
	}
	return s.store.ListNodes(ctx)
}

func (s *fixtureSource) Snapshot(ctx context.Context, nodeName string) (snapshot.LogicalTopologySnapshot, error) {
	return s.store.GetByNode(ctx, nodeName)
}

func (s *fixtureSource) Status(ctx context.Context) (snapshot.CollectorStatus, []snapshot.LogicalTopologySnapshot, error) {
	nodes, err := s.Nodes(ctx)
	if err != nil {
		return snapshot.CollectorStatus{}, nil, err
	}
	status := snapshot.CollectorStatus{
		Metadata: snapshot.ClusterMetadata{SchemaVersion: snapshot.StatusSchemaVersion, GeneratedAt: testNow, SourceHealth: snapshot.SourceHealthy},
		Zones:    []snapshot.ZoneStatus{},
		Warnings: s.warnings,
		WarmUp:   s.warmUp,
	}
	zones := []snapshot.LogicalTopologySnapshot{}
	for _, node := range nodes {
		zone, err := s.store.GetByNode(ctx, node)
		if err != nil {
			return snapshot.CollectorStatus{}, nil, err
		}
		if zone.Metadata.SourceHealth != snapshot.SourceHealthy {
			status.Metadata.SourceHealth = snapshot.SourceDegraded
		}
		zones = append(zones, zone)
		status.Zones = append(status.Zones, snapshot.ZoneStatusOf(zone))
	}
	return status, zones, nil
}

// connect serves source over an in-memory transport and returns a client
// session, so every test goes through the protocol: schema validation,
// structured output and error packing included.
func connect(t *testing.T, source Source, options Options) *sdk.ClientSession {
	t.Helper()
	if options.Now == nil {
		options.Now = func() time.Time { return testNow }
	}
	ctx := context.Background()
	serverTransport, clientTransport := sdk.NewInMemoryTransports()
	serverSession, err := New(source, options).Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("connect server: %v", err)
	}
	t.Cleanup(func() { _ = serverSession.Close() })
	session, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("connect client: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// call runs a tool and decodes its structured content into out.
func call(t *testing.T, session *sdk.ClientSession, tool string, arguments map[string]any, out any) *sdk.CallToolResult {
	t.Helper()
	result, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: tool, Arguments: arguments})
	if err != nil {
		t.Fatalf("%s: protocol error: %v", tool, err)
	}
	if result.IsError {
		t.Fatalf("%s: tool error: %s", tool, textOf(result))
	}
	data, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatalf("%s: encode structured content: %v", tool, err)
	}
	if err := json.Unmarshal(data, out); err != nil {
		t.Fatalf("%s: decode structured content: %v", tool, err)
	}
	return result
}

// callError runs a tool that must answer with a tool error (isError, not a
// protocol error, so the model reads it) and returns the message.
func callError(t *testing.T, session *sdk.ClientSession, tool string, arguments map[string]any) string {
	t.Helper()
	result, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: tool, Arguments: arguments})
	if err != nil {
		t.Fatalf("%s: want a tool error, got protocol error: %v", tool, err)
	}
	if !result.IsError {
		t.Fatalf("%s: want a tool error, got: %s", tool, textOf(result))
	}
	return textOf(result)
}

func textOf(result *sdk.CallToolResult) string {
	var b strings.Builder
	for _, content := range result.Content {
		if text, ok := content.(*sdk.TextContent); ok {
			b.WriteString(text.Text)
		}
	}
	return b.String()
}

func wantContains(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("want %q in:\n%s", part, text)
		}
	}
}

// TestToolsAreBareNamedReadOnlyAndTakeAResponseFormat: the contract every
// tool keeps, checked over whatever is registered so a new tool is held to it.
func TestToolsAreBareNamedReadOnlyAndTakeAResponseFormat(t *testing.T) {
	session := connect(t, newFixtureSource(), Options{})
	result, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}

	names := []string{}
	for _, tool := range result.Tools {
		names = append(names, tool.Name)
		if strings.Contains(tool.Name, "ovnrecon") || strings.Contains(tool.Name, "ovn_recon") {
			t.Errorf("%s: tool names are bare; the gateway adds the prefix", tool.Name)
		}
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("%s: want readOnlyHint true", tool.Name)
		}
		if tool.Annotations == nil || tool.Annotations.OpenWorldHint == nil || *tool.Annotations.OpenWorldHint {
			t.Errorf("%s: want openWorldHint false", tool.Name)
		}
		if tool.Description == "" || tool.OutputSchema == nil {
			t.Errorf("%s: want a description and an output schema", tool.Name)
		}

		schema, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatalf("%s: encode input schema: %v", tool.Name, err)
		}
		var input struct {
			Properties map[string]struct {
				Enum []string `json:"enum"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(schema, &input); err != nil {
			t.Fatalf("%s: decode input schema: %v", tool.Name, err)
		}
		if got := input.Properties[responseFormatArgument].Enum; len(got) != 2 || got[0] != formatConcise || got[1] != formatDetailed {
			t.Errorf("%s: response_format enum = %v, want [concise detailed]", tool.Name, got)
		}
	}
	if got, want := strings.Join(names, ","), "explain_policy,find,get_bgp_state,get_bond_state,get_construct,get_findings,get_host_routes,get_logical_summary,get_network_config,get_service,list_nodes,match_route,trace_path"; got != want {
		t.Errorf("tools = %s, want %s", got, want)
	}
}

func TestListNodesOverTheFixtures(t *testing.T) {
	session := connect(t, newFixtureSource(), Options{})

	var concise ListNodesOutput
	result := call(t, session, "list_nodes", nil, &concise)
	if concise.Total != 3 || len(concise.Zones) != 3 || concise.More != "" {
		t.Fatalf("total=%d zones=%d more=%q, want 3 zones and nothing left out", concise.Total, len(concise.Zones), concise.More)
	}
	if concise.SourceHealth != snapshot.SourceHealthy || concise.WarmUp != nil || len(concise.Warnings) != 0 {
		t.Errorf("want a healthy status with no warm-up or warnings, got %+v", concise)
	}
	wantContains(t, concise.NotCovered, "Physical", "/ovn-recon/node-network-state/{node}")

	zone := concise.Zones[0]
	if zone.Node != "cnv-1" || zone.SourceHealth != snapshot.SourceHealthy {
		t.Fatalf("first zone = %+v, want healthy cnv-1", zone)
	}
	if want := (ZoneCounts{Switches: 10, Routers: 5, SwitchPorts: 106, RouterPorts: 20}); zone.Counts != want {
		t.Errorf("cnv-1 counts = %+v, want %+v", zone.Counts, want)
	}
	if zone.OVNVersion != "26.03.4-57.el9fdp-21.8.0-82.14" {
		t.Errorf("cnv-1 ovnVersion = %q", zone.OVNVersion)
	}
	if zone.SnapshotAgeSeconds <= 0 {
		t.Errorf("cnv-1 age = %d, want positive", zone.SnapshotAgeSeconds)
	}
	if zone.ConsoleLink != "/ovn-recon/ovn/cnv-1" {
		t.Errorf("cnv-1 consoleLink = %q", zone.ConsoleLink)
	}
	if zone.GeneratedAt != "" || zone.PhysicalLink != "" || zone.SnapshotResource != "" || zone.Counts.NATs != nil || concise.ResourceNote != "" {
		t.Errorf("concise carries detailed fields: %+v note=%q", zone, concise.ResourceNote)
	}

	var detailed ListNodesOutput
	detailedResult := call(t, session, "list_nodes", map[string]any{"response_format": "detailed"}, &detailed)
	zone = detailed.Zones[0]
	if zone.GeneratedAt != "2026-08-29T15:30:40Z" || zone.PhysicalLink != "/ovn-recon/node-network-state/cnv-1" || zone.SnapshotResource != "ovnrecon://nodes/cnv-1/snapshot" {
		t.Errorf("detailed cnv-1 = %+v", zone)
	}
	// A gateway client cannot read the URI, so the answer says who can (ovn-recon-khy.14).
	wantContains(t, detailed.ResourceNote, "gateway")
	wantContains(t, detailed.ResourceNote, "get_construct")
	if zone.Counts.NATs == nil || *zone.Counts.NATs != 77 || zone.Counts.StaticRoutes == nil || *zone.Counts.StaticRoutes != 49 {
		t.Errorf("detailed cnv-1 counts = %+v, want 77 NATs and 49 static routes", zone.Counts)
	}
	if len(textOf(result)) >= len(textOf(detailedResult)) {
		t.Errorf("concise (%d bytes) should be smaller than detailed (%d bytes)", len(textOf(result)), len(textOf(detailedResult)))
	}
}

func TestListNodesPagesAndSaysHowToGetMore(t *testing.T) {
	session := connect(t, newFixtureSource(), Options{})

	var first ListNodesOutput
	call(t, session, "list_nodes", map[string]any{"limit": 2}, &first)
	if first.Total != 3 || len(first.Zones) != 2 {
		t.Fatalf("total=%d zones=%d, want 2 of 3", first.Total, len(first.Zones))
	}
	wantContains(t, first.More, "1 to 2 of 3", "offset=2")

	var second ListNodesOutput
	call(t, session, "list_nodes", map[string]any{"limit": 2, "offset": 2}, &second)
	if len(second.Zones) != 1 || second.Zones[0].Node != "ctrl-1" || second.More != "" {
		t.Errorf("second page = %+v, want ctrl-1 alone and nothing more", second)
	}

	wantContains(t, callError(t, session, "list_nodes", map[string]any{"offset": 9}), "past the end", "there are 3")
}

// TestListNodesReportsWarmUpWarningsAndDegradedZones: the states the fixture
// corpus does not hold.
func TestListNodesReportsWarmUpWarningsAndDegradedZones(t *testing.T) {
	source := newFixtureSource()
	// "elsewhere" has no file, so the store answers with its degraded default.
	source.nodes = []string{"cnv-1", "elsewhere"}
	source.warnings = []snapshot.Warning{{Code: "ZONE_COLLECTION_FAILED", Message: "zone collection failed for node gone-1: boom"}}
	source.warmUp = &snapshot.WarmUp{Nodes: 3, Done: 1}
	session := connect(t, source, Options{ConsoleURL: "https://console.example.com/"})

	var output ListNodesOutput
	call(t, session, "list_nodes", nil, &output)
	if output.SourceHealth != snapshot.SourceDegraded {
		t.Errorf("sourceHealth = %q, want degraded", output.SourceHealth)
	}
	if output.WarmUp == nil || output.WarmUp.Nodes != 3 || output.WarmUp.Done != 1 {
		t.Errorf("warmUp = %+v, want 1 of 3", output.WarmUp)
	}
	if len(output.Warnings) != 1 || output.Warnings[0].Code != "ZONE_COLLECTION_FAILED" || !strings.Contains(output.Warnings[0].Message, "gone-1") {
		t.Errorf("warnings = %+v", output.Warnings)
	}
	degraded := output.Zones[1]
	if degraded.SourceHealth != snapshot.SourceDegraded || len(degraded.WarningCodes) != 1 || degraded.WarningCodes[0] != "SNAPSHOT_DEFAULT" {
		t.Errorf("degraded zone = %+v", degraded)
	}
	// Concise carries the warning's message too: an agent given only the
	// code calls again for it (ovn-recon-khy.7).
	if len(degraded.Warnings) != 1 || degraded.Warnings[0].Message == "" {
		t.Errorf("degraded zone warnings = %+v, want the message in the concise format", degraded.Warnings)
	}
	if healthy := output.Zones[0]; len(healthy.Warnings) != 0 {
		t.Errorf("healthy zone warnings = %+v, want none", healthy.Warnings)
	}
	if degraded.ConsoleLink != "https://console.example.com/ovn-recon/ovn/elsewhere" {
		t.Errorf("consoleLink = %q, want an absolute URL under the console", degraded.ConsoleLink)
	}
}

func TestListNodesErrorsSayWhatToDo(t *testing.T) {
	source := newFixtureSource()
	session := connect(t, source, Options{})
	wantContains(t, callError(t, session, "list_nodes", map[string]any{"response_format": "verbose"}), "concise", "detailed")

	source.nodesErr = errors.New("apiserver unreachable")
	wantContains(t, callError(t, session, "list_nodes", nil), "apiserver unreachable", "retry")
}

func TestLogicalSummaryGroupsAZonePerNetwork(t *testing.T) {
	session := connect(t, newFixtureSource(), Options{})

	var concise LogicalSummaryOutput
	call(t, session, "get_logical_summary", map[string]any{"node": "cnv-1"}, &concise)
	if concise.Node != "cnv-1" || concise.SourceHealth != snapshot.SourceHealthy || concise.ConsoleLink != "/ovn-recon/ovn/cnv-1" {
		t.Fatalf("header = %+v", concise)
	}
	if want := (SummaryCounts{Routers: 5, Switches: 10, SwitchPorts: 106, RouterPorts: 20, NATs: 77, StaticRoutes: 49}); concise.Totals != want {
		t.Errorf("totals = %+v, want %+v", concise.Totals, want)
	}

	names := []string{}
	var sum SummaryCounts
	for _, network := range concise.Networks {
		names = append(names, network.Network)
		if network.Counts.Routers != len(network.Routers) || network.Counts.Switches != len(network.Switches) {
			t.Errorf("%s: counts %+v disagree with its lists", network.Network, network.Counts)
		}
		sum.Routers += network.Counts.Routers
		sum.Switches += network.Counts.Switches
		sum.SwitchPorts += network.Counts.SwitchPorts
		sum.RouterPorts += network.Counts.RouterPorts
		sum.NATs += network.Counts.NATs
		sum.StaticRoutes += network.Counts.StaticRoutes
	}
	if got, want := strings.Join(names, " "), "default cluster_udn_example-p-cudn cluster_udn_machinenet cluster_udn_vlan-1924 demo-mirror_example-l3-udn"; got != want {
		t.Errorf("networks = %s\nwant       %s", got, want)
	}
	if concise.NetworkCount != 5 || concise.More != "" {
		t.Errorf("networkCount=%d more=%q, want 5 and nothing left out", concise.NetworkCount, concise.More)
	}
	// Every row of the fixture hangs off a switch or router, so the networks
	// add up to the zone.
	if sum != concise.Totals {
		t.Errorf("networks sum to %+v, zone totals are %+v", sum, concise.Totals)
	}

	defaultNetwork := concise.Networks[0]
	routers := []string{}
	for _, router := range defaultNetwork.Routers {
		routers = append(routers, router.Name)
		if router.ConsoleLink != "" || router.NATsByType != nil {
			t.Errorf("concise router carries detailed fields: %+v", router)
		}
	}
	if got := strings.Join(routers, " "); got != "GR_cnv-1 ovn_cluster_router" {
		t.Errorf("default network routers = %s", got)
	}
	if len(defaultNetwork.Switches) != 4 || defaultNetwork.Topology != "" {
		t.Errorf("default network = %+v, want 4 switches and no topology", defaultNetwork)
	}
	if primary := concise.Networks[1]; primary.Topology != "layer2" || primary.Role != "primary" {
		t.Errorf("%s: topology=%q role=%q, want layer2 primary", primary.Network, primary.Topology, primary.Role)
	}
	if len(concise.BridgeMappings) != 0 || concise.SnapshotResource != "" || concise.ResourceNote != "" {
		t.Errorf("concise carries detailed fields: %+v %q %q", concise.BridgeMappings, concise.SnapshotResource, concise.ResourceNote)
	}
	wantContains(t, concise.NotCovered, "/ovn-recon/node-network-state/cnv-1")
}

func TestLogicalSummaryDetailedAndNetworkFilter(t *testing.T) {
	session := connect(t, newFixtureSource(), Options{})

	var output LogicalSummaryOutput
	call(t, session, "get_logical_summary", map[string]any{
		"node": "cnv-1", "network": "cluster_udn_example-p-cudn", "response_format": "detailed",
	}, &output)
	if len(output.Networks) != 1 || output.NetworkCount != 5 {
		t.Fatalf("networks=%d networkCount=%d, want the one network of 5", len(output.Networks), output.NetworkCount)
	}
	network := output.Networks[0]

	var layer2 *SwitchSummary
	for index := range network.Switches {
		if network.Switches[index].Name == "cluster_udn_example.p.cudn_ovn_layer2_switch" {
			layer2 = &network.Switches[index]
		}
	}
	if layer2 == nil {
		t.Fatalf("no layer2 switch in %+v", network.Switches)
	}
	if layer2.Subnet != "10.1.2.0/24" {
		t.Errorf("subnet = %q, want 10.1.2.0/24", layer2.Subnet)
	}
	if layer2.ConsoleLink != "/ovn-recon/ovn/cnv-1/switch/cluster_udn_example.p.cudn_ovn_layer2_switch" {
		t.Errorf("switch link = %q", layer2.ConsoleLink)
	}
	ports := 0
	for _, count := range layer2.PortsByType {
		ports += count
	}
	if ports != layer2.Ports || ports == 0 {
		t.Errorf("portsByType %v sums to %d, ports is %d", layer2.PortsByType, ports, layer2.Ports)
	}

	var gateway *RouterSummary
	for index := range network.Routers {
		if network.Routers[index].Name == "GR_cluster_udn_example.p.cudn_cnv-1" {
			gateway = &network.Routers[index]
		}
	}
	if gateway == nil {
		t.Fatalf("no gateway router in %+v", network.Routers)
	}
	if gateway.ConsoleLink != "/ovn-recon/ovn/cnv-1/router/GR_cluster_udn_example.p.cudn_cnv-1" {
		t.Errorf("router link = %q", gateway.ConsoleLink)
	}
	nats := 0
	for _, count := range gateway.NATsByType {
		nats += count
	}
	if nats != gateway.NATs {
		t.Errorf("natsByType %v sums to %d, nats is %d", gateway.NATsByType, nats, gateway.NATs)
	}

	if len(output.BridgeMappings) != 2 || output.BridgeMappings[1] != (BridgeMapping{Localnet: "physnet-vmdata", Bridge: "br-vmdata"}) {
		t.Errorf("bridgeMappings = %+v", output.BridgeMappings)
	}
	if output.SnapshotResource != "ovnrecon://nodes/cnv-1/snapshot" || output.OVNVersion == "" {
		t.Errorf("snapshotResource=%q ovnVersion=%q", output.SnapshotResource, output.OVNVersion)
	}
	wantContains(t, output.ResourceNote, "gateway")
}

func TestLogicalSummaryPagesNetworks(t *testing.T) {
	session := connect(t, newFixtureSource(), Options{})
	var output LogicalSummaryOutput
	call(t, session, "get_logical_summary", map[string]any{"node": "ctrl-1", "limit": 2, "offset": 1}, &output)
	if len(output.Networks) != 2 || output.Networks[0].Network != "cluster_udn_example-p-cudn" {
		t.Fatalf("networks = %+v", output.Networks)
	}
	wantContains(t, output.More, "2 to 3 of 5", "offset=3", "network=<name>")
}

func TestLogicalSummaryErrorsSayWhatToDo(t *testing.T) {
	source := newFixtureSource()
	session := connect(t, source, Options{})

	// The file store answers any name with its default payload; the tool
	// must not pass that off as a node.
	wantContains(t, callError(t, session, "get_logical_summary", map[string]any{"node": "cnv-9"}),
		`"cnv-9"`, "cnv-1, cnv-2, ctrl-1", "list_nodes")
	wantContains(t, callError(t, session, "get_logical_summary", map[string]any{"node": "  "}), "node is required", "list_nodes")
	wantContains(t, callError(t, session, "get_logical_summary", map[string]any{"node": "cnv-1", "network": "nope"}),
		`no network "nope"`, "cluster_udn_machinenet", "another node")
	wantContains(t, callError(t, session, "get_logical_summary", map[string]any{"node": "cnv-1", "response_format": "full"}), "concise", "detailed")
	// A missing required argument is refused by the schema, still as a tool error.
	wantContains(t, callError(t, session, "get_logical_summary", map[string]any{}), "node")

	// A zone with no database is reported with its warnings, not as an error.
	source.nodes = []string{"elsewhere"}
	var placeholder LogicalSummaryOutput
	call(t, session, "get_logical_summary", map[string]any{"node": "elsewhere"}, &placeholder)
	if placeholder.SourceHealth != snapshot.SourceDegraded || len(placeholder.Warnings) != 1 || len(placeholder.Networks) != 0 {
		t.Errorf("placeholder zone = %+v", placeholder)
	}
}

func TestResources(t *testing.T) {
	session := connect(t, newFixtureSource(), Options{})
	ctx := context.Background()

	listed, err := session.ListResources(ctx, nil)
	if err != nil {
		t.Fatalf("list resources: %v", err)
	}
	uris := []string{}
	for _, resource := range listed.Resources {
		uris = append(uris, resource.URI)
	}
	if got, want := strings.Join(uris, " "), eventReasonsResourceURI+" "+schemaResourceURI; got != want {
		t.Errorf("resources = %s, want %s", got, want)
	}
	templates, err := session.ListResourceTemplates(ctx, nil)
	if err != nil {
		t.Fatalf("list resource templates: %v", err)
	}
	if len(templates.ResourceTemplates) != 1 || templates.ResourceTemplates[0].URITemplate != "ovnrecon://nodes/{name}/snapshot" {
		t.Errorf("templates = %+v", templates.ResourceTemplates)
	}
	// A gateway lists resources it cannot read, and the description is what
	// its client sees (ovn-recon-khy.14).
	for _, resource := range listed.Resources {
		wantContains(t, resource.Description, "gateway")
	}
	wantContains(t, templates.ResourceTemplates[0].Description, "gateway")

	read := func(uri string) *sdk.ResourceContents {
		t.Helper()
		result, err := session.ReadResource(ctx, &sdk.ReadResourceParams{URI: uri})
		if err != nil {
			t.Fatalf("read %s: %v", uri, err)
		}
		if len(result.Contents) != 1 || result.Contents[0].URI != uri {
			t.Fatalf("read %s: contents = %+v", uri, result.Contents)
		}
		return result.Contents[0]
	}

	schema := read(schemaResourceURI)
	onDisk, err := os.ReadFile("../../api/logical-topology-snapshot.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	if schema.Text != string(onDisk) || schema.MIMEType != "application/schema+json" {
		t.Errorf("schema resource is not the schema file (%d bytes, %s)", len(schema.Text), schema.MIMEType)
	}

	// The embedded catalog is a copy; this is what keeps it one.
	catalog := read(eventReasonsResourceURI)
	original, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "EVENT_REASON_CATALOG.md"))
	if err != nil {
		t.Fatal(err)
	}
	if catalog.Text != string(original) {
		t.Errorf("internal/mcpserver/docs/EVENT_REASON_CATALOG.md differs from docs/EVENT_REASON_CATALOG.md; run `go generate ./internal/mcpserver` in collector/")
	}

	raw := read("ovnrecon://nodes/cnv-1/snapshot")
	if raw.MIMEType != "application/json" {
		t.Errorf("snapshot mime type = %q", raw.MIMEType)
	}
	var payload snapshot.LogicalTopologySnapshot
	if err := json.Unmarshal([]byte(raw.Text), &payload); err != nil {
		t.Fatalf("decode snapshot resource: %v", err)
	}
	if payload.Metadata.NodeName != "cnv-1" || payload.Database == nil || len(payload.Database.LogicalSwitches) != 10 {
		t.Errorf("snapshot resource = %+v", payload.Metadata)
	}
	// As on the REST route without ?include=, the optional sections stay out.
	if payload.Database.ACLs != nil || strings.Contains(raw.Text, `"acls":[{`) {
		t.Errorf("snapshot resource carries the policy section")
	}

	if _, err := session.ReadResource(ctx, &sdk.ReadResourceParams{URI: "ovnrecon://nodes/cnv-9/snapshot"}); err == nil || !strings.Contains(err.Error(), "list_nodes") {
		t.Errorf("unknown node: err = %v, want one that points at list_nodes", err)
	}
	if _, err := session.ReadResource(ctx, &sdk.ReadResourceParams{URI: "ovnrecon://nodes/a/b/snapshot"}); err == nil {
		t.Errorf("malformed node snapshot URI: want an error")
	}
}
