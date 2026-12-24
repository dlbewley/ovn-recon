package mcpserver

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dlbewley/ovn-recon/collector/api"
	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

// Resource URIs. A resource is a document the client attaches by URI; the
// model does not fetch one on its own, which is why the megabyte-sized raw
// snapshot is a resource and not a tool result.
const (
	schemaResourceURI       = "ovnrecon://schema/logical-topology-snapshot"
	eventReasonsResourceURI = "ovnrecon://docs/event-reasons"
	nodeSnapshotURIPrefix   = "ovnrecon://nodes/"
	nodeSnapshotURISuffix   = "/snapshot"
	nodeSnapshotURITemplate = nodeSnapshotURIPrefix + "{name}" + nodeSnapshotURISuffix
)

// Resources reach only a client connected to the collector's own /mcp. The
// Kuadrant MCP gateway federates ui:// resources and nothing else: it lists
// these, answers resources/read with "Resource not found" without asking the
// collector, and does not serve resource templates (ovn-recon-khy.14). The
// collector cannot tell whether a gateway is in front of it, so every place
// that hands out a resource URI says so, and names the tools that do pass.
const (
	// resourceAccessNote ends each resource's description, which a gateway
	// client sees in resources/list.
	resourceAccessNote = " Readable only from the collector's /mcp directly: an MCP gateway may list this resource and still not pass resources/read."

	// snapshotResourceNote goes beside a snapshot resource URI in a tool
	// answer.
	snapshotResourceNote = "snapshotResource is read with resources/read from the collector's /mcp directly. An MCP gateway may not pass resource reads (tool names carrying a prefix such as ovnrecon_ mean a gateway): do not retry there. No tool returns the whole snapshot; get_construct returns one switch's or router's rows and find locates a row by IP, MAC, CIDR or name."
)

// eventReasonCatalog is a copy of docs/EVENT_REASON_CATALOG.md: go:embed
// cannot reach outside the module, and the image build sees only collector/.
// resources_test.go fails when the copy and the original differ.
//
//go:generate cp ../../../docs/EVENT_REASON_CATALOG.md docs/EVENT_REASON_CATALOG.md
//go:embed docs/EVENT_REASON_CATALOG.md
var eventReasonCatalog string

// nodeSnapshotURI is the raw snapshot resource of one node.
func nodeSnapshotURI(node string) string {
	return nodeSnapshotURIPrefix + encodeURIComponent(node) + nodeSnapshotURISuffix
}

// nodeOfSnapshotURI reads the node out of a node snapshot URI.
func nodeOfSnapshotURI(uri string) (string, bool) {
	name, found := strings.CutPrefix(uri, nodeSnapshotURIPrefix)
	if !found {
		return "", false
	}
	name, found = strings.CutSuffix(name, nodeSnapshotURISuffix)
	if !found || name == "" || strings.Contains(name, "/") {
		return "", false
	}
	return decodeURIComponent(name), true
}

func registerResources(server *sdk.Server, d deps) {
	server.AddResource(&sdk.Resource{
		URI:         schemaResourceURI,
		Name:        "logical-topology-snapshot-schema",
		Title:       "Logical topology snapshot schema",
		Description: "JSON Schema of a node zone's snapshot (" + nodeSnapshotURITemplate + "): the OVN northbound tables the collector transcribes, with what each column means." + resourceAccessNote,
		MIMEType:    "application/schema+json",
		Size:        int64(len(api.LogicalTopologySnapshotSchema)),
	}, func(_ context.Context, request *sdk.ReadResourceRequest) (*sdk.ReadResourceResult, error) {
		return textResource(request.Params.URI, "application/schema+json", string(api.LogicalTopologySnapshotSchema)), nil
	})

	server.AddResource(&sdk.Resource{
		URI:         eventReasonsResourceURI,
		Name:        "event-reasons",
		Title:       "OVN Recon operator event reasons",
		Description: "The Kubernetes Event reasons the OVN Recon operator emits and what each means, for explaining events on an OvnRecon resource. No tool returns it." + resourceAccessNote,
		MIMEType:    "text/markdown",
		Size:        int64(len(eventReasonCatalog)),
	}, func(_ context.Context, request *sdk.ReadResourceRequest) (*sdk.ReadResourceResult, error) {
		return textResource(request.Params.URI, "text/markdown", eventReasonCatalog), nil
	})

	server.AddResourceTemplate(&sdk.ResourceTemplate{
		URITemplate: nodeSnapshotURITemplate,
		Name:        "node-snapshot",
		Title:       "Node zone snapshot",
		Description: "The raw snapshot of one node's OVN northbound database, as GET /api/v1/snapshots/{name} serves it: routers, switches, ports, NAT rules, static routes, bridge mappings. Hundreds of kilobytes on a real cluster; prefer the summary tools, and read this only for a row they do not show. {name} is a node name from list_nodes. Its schema is " + schemaResourceURI + "." + resourceAccessNote + " Through a gateway use get_construct and find instead.",
		MIMEType:    "application/json",
	}, func(ctx context.Context, request *sdk.ReadResourceRequest) (*sdk.ReadResourceResult, error) {
		uri := request.Params.URI
		node, ok := nodeOfSnapshotURI(uri)
		if !ok {
			return nil, sdk.ResourceNotFoundError(uri)
		}
		payload, err := resolveSnapshot(ctx, d.source, node)
		if err != nil {
			return nil, err
		}
		// The optional sections (policy, services) stay out, as on the REST
		// route without ?include=: they multiply the size.
		data, err := json.Marshal(snapshot.Project(payload, nil))
		if err != nil {
			return nil, fmt.Errorf("encode the snapshot of node %q: %w", node, err)
		}
		return textResource(uri, "application/json", string(data)), nil
	})
}

func textResource(uri, mimeType, text string) *sdk.ReadResourceResult {
	return &sdk.ReadResourceResult{
		Contents: []*sdk.ResourceContents{{URI: uri, MIMEType: mimeType, Text: text}},
	}
}

// decodeURIComponent undoes encodeURIComponent; a malformed escape is kept as
// written, so the node lookup that follows reports the name it was given.
func decodeURIComponent(value string) string {
	decoded, err := url.PathUnescape(value)
	if err != nil {
		return value
	}
	return decoded
}
