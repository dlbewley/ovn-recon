package mcpserver

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

const (
	hostRoutesDefaultLimit = 25
	hostRoutesMaxLimit     = 200

	routeTypeAll = "all"
)

// GetHostRoutesInput is get_host_routes's arguments.
type GetHostRoutesInput struct {
	Node           string `json:"node" jsonschema:"The node whose kernel routes to read, exactly as list_nodes names it"`
	VRF            string `json:"vrf,omitempty" jsonschema:"Only the routing table of this VRF, by the VRF device's name (as get_bgp_state names it). default or main is the main table"`
	Table          int    `json:"table,omitempty" jsonschema:"Only this routing table, by id (254 is main). An alternative to vrf, for a table no VRF owns"`
	Protocol       string `json:"protocol,omitempty" jsonschema:"Only routes this protocol installed: bgp, kernel, boot, static, dhcp, ra, ... (the tables list in the answer counts each)"`
	Family         string `json:"family,omitempty" jsonschema:"ipv4 or ipv6"`
	Type           string `json:"type,omitempty" jsonschema:"Route type. Default unicast, the routes that forward traffic. all, or one of local, broadcast, anycast, multicast, unreachable, blackhole, prohibit, throw"`
	ResponseFormat string `json:"response_format,omitempty" jsonschema:"concise (default): destination, gateway, device, table, VRF, protocol, metric. detailed: adds family, preferred source and scope"`
	Limit          int    `json:"limit,omitempty" jsonschema:"Most routes to return. Default 25, at most 200"`
	Offset         int    `json:"offset,omitempty" jsonschema:"Routes to skip, for the next page"`
}

// GetHostRoutesOutput is get_host_routes's answer.
type GetHostRoutesOutput struct {
	Node         string           `json:"node"`
	Live         bool             `json:"live" jsonschema:"true only when this was read from the node just now. false means fixture or placeholder data that says nothing about the node's present state"`
	Provenance   string           `json:"provenance" jsonschema:"Where the answer came from, in a sentence. Repeat it when you report routes"`
	SourceHealth string           `json:"sourceHealth" jsonschema:"healthy, or degraded when the live read failed"`
	GeneratedAt  string           `json:"generatedAt,omitempty" jsonschema:"When the answer was produced (RFC 3339)"`
	Warnings     []Warning        `json:"warnings,omitempty" jsonschema:"LIVE_PROBE_FAILED carries the reason a live read failed. VRF_TABLES_UNAVAILABLE: no route names its VRF; filter with table instead"`
	Total        int              `json:"total" jsonschema:"Routes on the node in every table, of every type, before filtering"`
	Matched      int              `json:"matched" jsonschema:"Routes that pass the filters, before paging"`
	Summary      string           `json:"summary" jsonschema:"The result in a sentence"`
	Tables       []HostRouteTable `json:"tables" jsonschema:"Every routing table on the node with its route counts per protocol, whatever the filters: use it to choose vrf, table and protocol"`
	Routes       []HostRouteEntry `json:"routes" jsonschema:"The routes that pass the filters, main table first, then by table, in the kernel's order"`
	More         string           `json:"more,omitempty" jsonschema:"Present when routes were left out: how to get them"`
	ConsoleLink  string           `json:"consoleLink" jsonschema:"The node in OVN Recon; its Routes tab lists the routes NodeNetworkState reports"`
	NotCovered   string           `json:"notCovered" jsonschema:"What this answer cannot see, and where to look instead"`
}

// HostRouteTable is one routing table's size.
type HostRouteTable struct {
	TableID    int            `json:"tableId"`
	VRF        string         `json:"vrf,omitempty" jsonschema:"The VRF device that owns the table"`
	Name       string         `json:"name,omitempty" jsonschema:"main for table 254"`
	Routes     int            `json:"routes" jsonschema:"Routes of every type in the table"`
	Unicast    int            `json:"unicast" jsonschema:"Of those, the unicast routes"`
	ByProtocol map[string]int `json:"byProtocol" jsonschema:"Routes of every type per installing protocol"`
}

const getHostRoutesDescription = `Read one node's kernel routing tables, the main table and every VRF's, with the protocol that installed each route. Use it for "which routes did BGP install on this node?", "what is in this network's VRF table?" or "what is the node's default route?". To find the one route that carries a destination, call match_route instead.

This is a superset of the routes NodeNetworkState (and the console's Routes tab) reports: nmstate leaves out the routes a routing daemon installs (protocol bgp) and the connected routes the kernel adds itself (protocol kernel). On a node running BGP this is the correct route source.

The collector runs "ip route show table all" on the node at the moment of the call.

Reading the answer:
- Check live first. live false means the collector could not read the node, or runs without a cluster, and what is shown is fixture or placeholder data: say so whenever you report it, and never present it as the node's present state. provenance says which.
- A node holds a hundred routes or more, so filter. tables counts every table's routes per protocol whatever the filters: read it, then narrow with vrf (or table), protocol and family. Without filters you get the first page of unicast routes, main table first.
- Only unicast routes are returned unless type says otherwise; a VRF's table also holds local and broadcast entries and usually an unreachable default that stops traffic falling through to the main table.
- protocol bgp is a route learned over BGP and installed by FRR. kernel is a connected subnet. boot and static are configured routes, ovn-kubernetes's own included.
- tableId equals NodeNetworkState's table-id; vrf is the VRF device, the name get_bgp_state uses. A user-defined network's VRF is named for the network or its management port (mp<N>-udn-vrf).

It does not read ip rules (which table a packet is looked up in), the kernel's own local table (255), or neighbours. Read-only; same data as the collector's GET /api/v1/host/routes/{node}.`

func registerGetHostRoutes(server *sdk.Server, d deps) {
	addTool(server, &sdk.Tool{
		Name:        "get_host_routes",
		Title:       "Read a node's kernel routing tables",
		Description: getHostRoutesDescription,
	}, func(ctx context.Context, _ *sdk.CallToolRequest, input GetHostRoutesInput) (*sdk.CallToolResult, GetHostRoutesOutput, error) {
		output, err := getHostRoutes(ctx, d, input)
		return nil, output, err
	})
}

var routeTypes = []string{routeTypeUnicast, "local", "broadcast", "anycast", "multicast", "unreachable", "blackhole", "prohibit", "throw"}

func getHostRoutes(ctx context.Context, d deps, input GetHostRoutesInput) (GetHostRoutesOutput, error) {
	detailed, err := parseFormat(input.ResponseFormat)
	if err != nil {
		return GetHostRoutesOutput{}, err
	}
	family := strings.ToLower(strings.TrimSpace(input.Family))
	if family != "" && family != "ipv4" && family != "ipv6" {
		return GetHostRoutesOutput{}, fmt.Errorf("family %q is not valid. Use ipv4 or ipv6, or omit it for both", input.Family)
	}
	routeType := strings.ToLower(strings.TrimSpace(input.Type))
	switch {
	case routeType == "":
		routeType = routeTypeUnicast
	case routeType != routeTypeAll && !slices.Contains(routeTypes, routeType):
		return GetHostRoutesOutput{}, fmt.Errorf("type %q is not valid. Use %s, or %s", input.Type, strings.Join(routeTypes, ", "), routeTypeAll)
	}
	protocol := strings.ToLower(strings.TrimSpace(input.Protocol))

	node, payload, live, err := readHostRoutes(ctx, d, input.Node)
	if err != nil {
		return GetHostRoutesOutput{}, err
	}
	tables := routeTables(payload.Routes)
	chosen, err := selectRouteTable(node, tables, input.VRF, input.Table, payload.Warnings)
	if err != nil {
		return GetHostRoutesOutput{}, err
	}

	output := GetHostRoutesOutput{
		Node:         node,
		Live:         live,
		SourceHealth: payload.Metadata.SourceHealth,
		GeneratedAt:  timestamp(payload.Metadata.GeneratedAt),
		Warnings:     warningsOf(payload.Warnings),
		Total:        len(payload.Routes),
		Tables:       hostRouteTables(tables, payload.Routes),
		Routes:       []HostRouteEntry{},
		ConsoleLink:  d.links.nodePhysical(node),
		NotCovered:   "Kernel routes only. The ip rules that choose a table, the kernel's local table (the node's own addresses), neighbours, and the interfaces and bridges the routes leave by are not here: the node's physical view in the console (" + d.links.nodePhysical(node) + ") draws the interfaces and VRFs. What BGP advertises and learns is in get_bgp_state.",
	}
	output.Provenance = runtimeProvenance(live, payload.Warnings, "ip route show table all", output.GeneratedAt)

	protocols := map[string]bool{}
	matched := []snapshot.HostRoute{}
	for _, route := range payload.Routes {
		protocols[route.Protocol] = true
		if chosen != nil && route.TableID != chosen.id {
			continue
		}
		if protocol != "" && strings.ToLower(route.Protocol) != protocol {
			continue
		}
		if family != "" && route.Family != family {
			continue
		}
		if routeType != routeTypeAll && route.Type != routeType {
			continue
		}
		matched = append(matched, route)
	}
	if protocol != "" && !protocols[protocol] && len(payload.Routes) > 0 {
		names := make([]string, 0, len(protocols))
		for name := range protocols {
			names = append(names, name)
		}
		// Not an error: "no bgp routes" is the answer to "did BGP install any?".
		output.Summary = fmt.Sprintf("No route on this node was installed by protocol %q. Protocols present: %s.", protocol, listNames(names))
	}
	// Main first, then by table; the kernel's order within a table.
	order := map[int]int{}
	for index, table := range tables {
		order[table.id] = index
	}
	sort.SliceStable(matched, func(i, j int) bool { return order[matched[i].TableID] < order[matched[j].TableID] })

	window, err := paginate(len(matched), input.Limit, input.Offset, hostRoutesDefaultLimit, hostRoutesMaxLimit)
	if err != nil {
		return GetHostRoutesOutput{}, err
	}
	output.Matched = len(matched)
	output.More = window.more("routes", "narrow with vrf, protocol or family (tables counts each), or call match_route for one destination")
	for _, route := range matched[window.start:window.end] {
		output.Routes = append(output.Routes, hostRouteEntry(route, detailed))
	}

	if output.Summary == "" {
		scope := "every table"
		if chosen != nil {
			scope = chosen.String()
		}
		filters := []string{}
		if protocol != "" {
			filters = append(filters, "protocol "+protocol)
		}
		if family != "" {
			filters = append(filters, family)
		}
		if routeType != routeTypeAll {
			filters = append(filters, "type "+routeType)
		}
		what := ""
		if len(filters) > 0 {
			what = " (" + strings.Join(filters, ", ") + ")"
		}
		switch {
		case len(payload.Routes) == 0:
			output.Summary = "No kernel routes were reported for this node."
		default:
			output.Summary = fmt.Sprintf("%d of the node's %d routes match in %s%s; %d tables.", len(matched), len(payload.Routes), scope, what, len(tables))
		}
	}
	if !live {
		output.Summary = "Not live data. " + output.Summary
	}
	return output, nil
}

func hostRouteTables(tables []routeTable, routes []snapshot.HostRoute) []HostRouteTable {
	out := make([]HostRouteTable, 0, len(tables))
	index := map[int]int{}
	for _, table := range tables {
		entry := HostRouteTable{TableID: table.id, VRF: table.vrf, ByProtocol: map[string]int{}}
		if table.id == snapshot.RouteTableMain {
			entry.Name = "main"
		}
		index[table.id] = len(out)
		out = append(out, entry)
	}
	for _, route := range routes {
		entry := &out[index[route.TableID]]
		entry.Routes++
		entry.ByProtocol[route.Protocol]++
		if route.Type == routeTypeUnicast {
			entry.Unicast++
		}
	}
	return out
}
