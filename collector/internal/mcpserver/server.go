// Package mcpserver is the collector's read-only Model Context Protocol server
// (epic ovn-recon-khy, docs/tasks/MCP_SERVER_PLAN.md): a stateless Streamable
// HTTP handler the collector mounts at /mcp.
//
// Design rules it keeps:
//
//   - Stateless. Each request stands alone; anything that spans calls (a page
//     offset) is an argument.
//   - It never knows which gateway is in front of it: it reads no gateway
//     header and returns bare tool names (the gateway adds the prefix).
//   - No command execution chosen by a caller. Tools read what the collector
//     already holds. The live reads (get_bond_state, get_bgp_state,
//     get_host_routes and match_route) run the collector's own fixed
//     commands on a node whose name was first checked against the
//     collector's node list; no tool input becomes part of a command.
//     get_network_config reads nine fixed objects by name; its arguments
//     only filter the answer.
//   - Bounded output. Lists are capped and say how to get the rest; the raw
//     snapshot is a resource, not a tool result.
//
// To add a tool: write its file beside list_nodes.go with a
// register<Name>(server, deps) function that calls addTool, and add that
// function to the registrations list below. Resources go in resources.go,
// prompts in prompts.go.
package mcpserver

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dlbewley/ovn-recon/collector/internal/models"
	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

// Path is where the collector mounts the handler.
const Path = "/mcp"

// ErrNodesUnknown is what Source.Nodes returns when the collector has no node
// source, so a tool cannot tell an unknown node from a known one.
var ErrNodesUnknown = errors.New("the collector has no node source")

// Source is what the tools read: the collector's own resolution of zone
// snapshots (cache, live probe, fixtures), so a tool and the REST route it
// stands on report the same thing.
type Source interface {
	// Status is GET /api/v1/status, with the zone snapshots it was reduced
	// from, in the same order as its Zones.
	Status(ctx context.Context) (snapshot.CollectorStatus, []snapshot.LogicalTopologySnapshot, error)
	// Snapshot is GET /api/v1/snapshots/{node} before any section is
	// projected away. It reports snapshot.ErrNotFound for a node with none.
	Snapshot(ctx context.Context, nodeName string) (snapshot.LogicalTopologySnapshot, error)
	// Nodes names the nodes the collector serves a zone for, or
	// ErrNodesUnknown.
	Nodes(ctx context.Context) ([]string, error)
	// Lookup is GET /api/v1/lookup/{kind}/{value} cut to limit hits: a search
	// of the zone snapshots the collector has stored. It never collects.
	Lookup(ctx context.Context, query snapshot.LookupQuery, limit int) (snapshot.LookupResponse, error)
	// OVSBonds is GET /api/v1/ovs/bonds/{node}. live is false when a fixture
	// answered instead of the node. It reports snapshot.ErrNotFound for a
	// node the collector does not know.
	OVSBonds(ctx context.Context, nodeName string) (payload snapshot.OVSBondsResponse, live bool, err error)
	// FRRBGP is GET /api/v1/frr/bgp/{node}, with live and the unknown node
	// error as OVSBonds has them.
	FRRBGP(ctx context.Context, nodeName string) (payload snapshot.FRRBGPResponse, live bool, err error)
	// HostRoutes is GET /api/v1/host/routes/{node}, likewise.
	HostRoutes(ctx context.Context, nodeName string) (payload snapshot.HostRoutesResponse, live bool, err error)
	// NetworkConfig reads the nine objects the cluster network configuration
	// model is built from, each with how its read went. live is false when a
	// fixture answered instead of the cluster. It reports
	// ErrNoNetworkConfig for a collector with nothing to read them from.
	NetworkConfig(ctx context.Context) (inputs models.NetworkConfigRequest, live bool, err error)
}

// ErrNoNetworkConfig is what Source.NetworkConfig returns when the collector
// has neither a cluster nor a fixture to read the network configuration from.
var ErrNoNetworkConfig = errors.New("the collector has no source for the cluster network configuration")

// ModelRunner is the derived-model sidecar (ovn-recon-khy.10.1): the plugin's
// own models, computed outside this process. models.Client implements it.
type ModelRunner interface {
	// NetworkConfig is the Network config tab's model for what was read. It
	// reports models.ErrNotConfigured or wraps models.ErrUnavailable when
	// there is no answer.
	NetworkConfig(ctx context.Context, inputs models.NetworkConfigRequest) (models.NetworkConfigModel, error)
}

// Options configures the server.
type Options struct {
	// ConsoleURL is the OpenShift console's base URL
	// (https://console-openshift-console.apps.example.com). With it, console
	// links are absolute; without it they are paths under the console.
	ConsoleURL string
	// Logger receives the SDK's server and transport logs. Nil: none.
	Logger *slog.Logger
	// Now is the clock snapshot ages are measured against. Nil: time.Now.
	Now func() time.Time
	// Models is the derived-model sidecar. Nil: the tools that need it say
	// the collector has none, and every other tool is unaffected.
	Models ModelRunner
}

// deps is what every tool and resource handler is given.
type deps struct {
	source Source
	links  linker
	now    func() time.Time
	models ModelRunner
}

// registrations is every tool the server offers. Add a tool's register
// function here (khy.4: find, explain_policy, get_service, get_construct,
// get_bond_state; khy.5: trace_path and get_findings; khy.12: get_bgp_state,
// get_host_routes and match_route; khy.10.1: get_network_config, the first
// tool computed by the derived-model sidecar).
var registrations = []func(*sdk.Server, deps){
	registerListNodes,
	registerGetLogicalSummary,
	registerFind,
	registerExplainPolicy,
	registerGetService,
	registerGetConstruct,
	registerGetBondState,
	registerTracePath,
	registerGetFindings,
	registerGetBGPState,
	registerGetHostRoutes,
	registerMatchRoute,
	registerGetNetworkConfig,
}

const instructions = `OVN Recon answers questions about the OVN-Kubernetes logical network of one OpenShift cluster, read from each node's OVN northbound database (one zone per node). Everything here is read-only.

list_nodes names the nodes, which other tools take, and says how fresh and how healthy each zone's snapshot is: call it when you need either, and before relying on an answer that spans zones. Then get_logical_summary for one node's routers and switches per network. To diagnose: get_findings reports what looks broken under the rule ids the console uses, and trace_path walks the logical path between two endpoints and says where it stops.

To locate something, call find with an IP, MAC, CIDR or name: it searches every zone and returns every row that holds the value. To look closer: get_construct for one switch or router, explain_policy for the ACLs on a pod's port, get_service for a Service's load balancers. get_bond_state reads a node's OVS bonds live.

Three more tools read a node live, for traffic that leaves OVN: get_bgp_state for the node's BGP sessions and what it advertises to each peer, get_host_routes for its kernel routing tables with the protocol behind each route, and match_route for the kernel route that carries one destination.

get_network_config reads the cluster-wide settings behind all of it: the Cluster Network Operator's configuration (MTU, gateway mode, IPsec, routing), each setting marked as set or left at the platform default, and whether the cluster meets the prerequisites of route advertisements, EVPN and the other advanced features.

Apart from those reads (OVS bonds, BGP runtime, kernel routes, the network operator's configuration) these tools see OVN's logical (northbound) state only. Physical interfaces, bridges and NodeNetworkState are not here; each answer links to the console page that shows them. An answer with live false is fixture or placeholder data, never the node's present state.

The resources (a node's raw snapshot, its schema, the operator's event reasons) are read from this server directly. An MCP gateway in front of it may list them and still not pass resources/read; the tools pass through a gateway and answer nearly every question without them.`

// New builds the MCP server over a source.
func New(source Source, options Options) *sdk.Server {
	now := options.Now
	if now == nil {
		now = time.Now
	}
	d := deps{source: source, links: newLinker(options.ConsoleURL), now: now, models: options.Models}

	server := sdk.NewServer(&sdk.Implementation{
		Name:    "ovn-recon",
		Title:   "OVN Recon",
		Version: buildVersion(),
	}, &sdk.ServerOptions{
		Instructions: instructions,
		Logger:       options.Logger,
		// Nothing is added or removed after start-up and a stateless server
		// cannot notify anyone, so no list-changed capability is claimed.
		Capabilities: &sdk.ServerCapabilities{
			Tools:     &sdk.ToolCapabilities{},
			Resources: &sdk.ResourceCapabilities{},
			Prompts:   &sdk.PromptCapabilities{},
		},
	})
	for _, register := range registrations {
		register(server, d)
	}
	registerResources(server, d)
	registerPrompts(server, d)
	return server
}

// NewHandler is the stateless Streamable HTTP handler for New's server. One
// server is shared by every request: it holds no per-client state.
func NewHandler(source Source, options Options) http.Handler {
	server := New(source, options)
	return sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, &sdk.StreamableHTTPOptions{
		// Required for protocol 2026-07-28, and the only mode the gateways
		// planned for support (see the plan's design rules).
		Stateless: true,
		// A tool call is one request and one response, with no notifications
		// in between, so answer in plain JSON rather than an event stream.
		JSONResponse: true,
		Logger:       options.Logger,
	})
}

// addTool registers a typed tool. It is sdk.AddTool with the two things every
// tool here shares: the read-only annotations, and the response_format
// argument's allowed values written into the input schema so a client sees
// them (the SDK infers types and descriptions from struct tags, not enums).
func addTool[In, Out any](server *sdk.Server, tool *sdk.Tool, handler sdk.ToolHandlerFor[In, Out]) {
	closedWorld := false
	title := ""
	if tool.Annotations != nil {
		title = tool.Annotations.Title
	}
	tool.Annotations = &sdk.ToolAnnotations{
		Title:          title,
		ReadOnlyHint:   true,
		IdempotentHint: true,
		OpenWorldHint:  &closedWorld,
	}
	if tool.InputSchema == nil {
		schema, err := jsonschema.For[In](nil)
		if err != nil {
			panic("mcpserver: input schema of tool " + tool.Name + ": " + err.Error())
		}
		if property := schema.Properties[responseFormatArgument]; property != nil {
			property.Enum = []any{formatConcise, formatDetailed}
			property.Default = []byte(`"` + formatConcise + `"`)
		}
		tool.InputSchema = schema
	}
	sdk.AddTool(server, tool, handler)
}

// buildVersion is the collector module's version when the binary was built
// from a tagged module, else "dev".
func buildVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "dev"
	}
	version := strings.TrimSpace(info.Main.Version)
	if version == "" || version == "(devel)" {
		return "dev"
	}
	return version
}
