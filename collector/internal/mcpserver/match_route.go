package mcpserver

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

// matchRouteAlsoShown caps the runners-up and the other tables' matches.
const matchRouteAlsoShown = 8

// match_route outcomes.
const (
	matchOutcomeMatched  = "matched"
	matchOutcomeRejected = "rejected"
	matchOutcomeNoRoute  = "no-route"
)

// MatchRouteInput is match_route's arguments.
type MatchRouteInput struct {
	Node           string `json:"node" jsonschema:"The node whose kernel routes to match against, exactly as list_nodes names it"`
	Destination    string `json:"destination" jsonschema:"Where the traffic is going: an IP address, or a CIDR (matched by the routes that cover all of it)"`
	VRF            string `json:"vrf,omitempty" jsonschema:"Look the destination up in this VRF's routing table, by the VRF device's name (as get_bgp_state and get_host_routes name it). Omit it, or pass default or main, for the main table"`
	Table          int    `json:"table,omitempty" jsonschema:"Look it up in this routing table, by id. An alternative to vrf, for a table no VRF owns"`
	ResponseFormat string `json:"response_format,omitempty" jsonschema:"concise (default) or detailed, which adds family, preferred source and scope to each route"`
}

// MatchRouteOutput is match_route's answer.
type MatchRouteOutput struct {
	Node         string           `json:"node"`
	Live         bool             `json:"live" jsonschema:"true only when the routes were read from the node just now. false means fixture or placeholder data that says nothing about the node's present state"`
	Provenance   string           `json:"provenance" jsonschema:"Where the routes came from, in a sentence. Repeat it when you report the match"`
	SourceHealth string           `json:"sourceHealth" jsonschema:"healthy, or degraded when the live read failed"`
	GeneratedAt  string           `json:"generatedAt,omitempty" jsonschema:"When the routes were read (RFC 3339)"`
	Warnings     []Warning        `json:"warnings,omitempty" jsonschema:"LIVE_PROBE_FAILED carries the reason a live read failed"`
	Destination  string           `json:"destination" jsonschema:"The destination as it was matched: an address as its /32 or /128"`
	TableID      int              `json:"tableId" jsonschema:"The routing table the lookup was made in"`
	VRF          string           `json:"vrf,omitempty" jsonschema:"The VRF that owns that table"`
	Outcome      string           `json:"outcome" jsonschema:"matched: route carries the destination. rejected: the winning route is unreachable, blackhole or prohibit, so the kernel refuses the traffic. no-route: nothing in the table covers the destination"`
	Summary      string           `json:"summary" jsonschema:"The result in a sentence: the winning route, who installed it and the table it is in"`
	Route        *HostRouteEntry  `json:"route,omitempty" jsonschema:"The winning route: the longest prefix that covers the destination, the lowest metric among equals. Absent for no-route"`
	AlsoCovering []HostRouteEntry `json:"alsoCovering,omitempty" jsonschema:"The other routes in the same table that cover the destination, best first: what would carry the traffic if the winner were withdrawn"`
	OtherTables  []HostRouteEntry `json:"otherTables,omitempty" jsonschema:"The best match in each other routing table. Not used for this lookup: shown because the destination may be routed there for traffic that belongs to that VRF or that an ip rule sends to that table"`
	More         string           `json:"more,omitempty" jsonschema:"Present when routes were left out of alsoCovering or otherTables"`
	ConsoleLink  string           `json:"consoleLink" jsonschema:"The node in OVN Recon"`
	NotCovered   string           `json:"notCovered" jsonschema:"What this lookup assumes and cannot see"`
}

const matchRouteDescription = `Find the kernel route on one node that carries a destination: a longest-prefix match over the node's kernel routing table, returning the winning route (gateway, interface, the protocol that installed it) and the table it came from. Use it for "how does this node reach 10.0.0.5?", "does this VRF have a route back to that client?" or "is the route to that subnet learned over BGP?".

It matches against the same kernel tables get_host_routes lists, which include the routes BGP installed and the connected routes that NodeNetworkState leaves out, so it is correct on a node running BGP. The collector runs "ip route show table all" on the node at the moment of the call.

Reading the answer:
- Check live first. live false means the collector could not read the node, or runs without a cluster, and the routes matched are fixture or placeholder data: say so whenever you report it, and never present it as the node's present state. provenance says which.
- The lookup is made in one table: the VRF's when vrf is given, else the main table. Traffic of a user-defined network is routed in that network's VRF, so pass vrf for it; get_host_routes lists the tables. otherTables shows what the other tables would answer.
- outcome rejected means the best match is an unreachable, blackhole or prohibit route: a VRF's table usually ends in an unreachable default, so in a VRF this means "no real route".
- protocol on the winning route says who installed it: bgp is learned from a BGP peer (get_bgp_state shows the session), kernel is a connected subnet, boot or static is configured.

It is a reading of the routing table, not a packet trace: ip rules, which choose the table (ovn-kubernetes adds some), are not read, nor the kernel's local table, so a destination that is one of the node's own addresses in the main table is not recognised as local. This is the host's kernel routing only: OVN's logical routers are a separate routing layer, which trace_path walks. Read-only.`

func registerMatchRoute(server *sdk.Server, d deps) {
	addTool(server, &sdk.Tool{
		Name:        "match_route",
		Title:       "Find the kernel route that carries a destination",
		Description: matchRouteDescription,
	}, func(ctx context.Context, _ *sdk.CallToolRequest, input MatchRouteInput) (*sdk.CallToolResult, MatchRouteOutput, error) {
		output, err := matchRoute(ctx, d, input)
		return nil, output, err
	})
}

func matchRoute(ctx context.Context, d deps, input MatchRouteInput) (MatchRouteOutput, error) {
	detailed, err := parseFormat(input.ResponseFormat)
	if err != nil {
		return MatchRouteOutput{}, err
	}
	if strings.TrimSpace(input.Destination) == "" {
		return MatchRouteOutput{}, fmt.Errorf("destination is required: an IP address or a CIDR, such as 10.0.0.5 or 10.0.0.0/24")
	}
	destination, err := parseDestination(input.Destination)
	if err != nil {
		return MatchRouteOutput{}, fmt.Errorf("destination %q is not an IP address or CIDR. Give one such as 10.0.0.5 or 10.0.0.0/24; to look a pod or name up first, call find", strings.TrimSpace(input.Destination))
	}

	node, payload, live, err := readHostRoutes(ctx, d, input.Node)
	if err != nil {
		return MatchRouteOutput{}, err
	}
	tables := routeTables(payload.Routes)
	chosen, err := selectRouteTable(node, tables, input.VRF, input.Table, payload.Warnings)
	if err != nil {
		return MatchRouteOutput{}, err
	}
	if chosen == nil {
		chosen = &routeTable{id: snapshot.RouteTableMain}
	}

	output := MatchRouteOutput{
		Node:         node,
		Live:         live,
		SourceHealth: payload.Metadata.SourceHealth,
		GeneratedAt:  timestamp(payload.Metadata.GeneratedAt),
		Warnings:     warningsOf(payload.Warnings),
		Destination:  destination.String(),
		TableID:      chosen.id,
		VRF:          chosen.vrf,
		ConsoleLink:  d.links.nodePhysical(node),
		NotCovered:   "A reading of one kernel routing table, not a packet trace. Not read: the ip rules that choose the table, the kernel's local table (the node's own addresses), neighbour (ARP) state, and anything past the next hop. OVN's logical routing is separate: trace_path walks it. The node's physical view in the console (" + d.links.nodePhysical(node) + ") draws the interfaces and VRFs.",
	}
	output.Provenance = runtimeProvenance(live, payload.Warnings, "ip route show table all", output.GeneratedAt)

	covering := map[int][]snapshot.HostRoute{}
	for _, route := range payload.Routes {
		// A throw route ends the lookup in its table without an answer.
		if route.Type == "throw" {
			continue
		}
		prefix, err := netip.ParsePrefix(route.Destination)
		if err != nil || !prefixCovers(netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()).Masked(), destination) {
			continue
		}
		covering[route.TableID] = append(covering[route.TableID], route)
	}
	for id := range covering {
		slices.SortStableFunc(covering[id], betterRoute)
	}

	left := 0
	matches := covering[chosen.id]
	switch {
	case len(matches) == 0:
		output.Outcome = matchOutcomeNoRoute
		output.Summary = fmt.Sprintf("No route in %s covers %s.", chosen, destination)
		if chosen.id != snapshot.RouteTableMain {
			output.Summary += " The kernel then goes on to the next ip rule, which is usually the main table: see otherTables."
		}
	default:
		winner := matches[0]
		entry := hostRouteEntry(winner, detailed)
		output.Route = &entry
		prefix, _ := netip.ParsePrefix(winner.Destination)
		switch winner.Type {
		case "unreachable", "blackhole", "prohibit":
			output.Outcome = matchOutcomeRejected
			output.Summary = fmt.Sprintf("%s has no usable route in %s: the longest match is the %s route %s, which makes the kernel refuse the traffic.", destination, chosen, winner.Type, winner.Destination)
		default:
			output.Outcome = matchOutcomeMatched
			output.Summary = fmt.Sprintf("%s is carried by %s in %s: the longest match (/%d), installed by %s.", destination, describeRoute(winner), chosen, prefix.Bits(), winner.Protocol)
		}
		for _, route := range matches[1:] {
			if len(output.AlsoCovering) >= matchRouteAlsoShown {
				left++
				continue
			}
			output.AlsoCovering = append(output.AlsoCovering, hostRouteEntry(route, detailed))
		}
	}
	for _, table := range tables {
		if table.id == chosen.id || len(covering[table.id]) == 0 {
			continue
		}
		if len(output.OtherTables) >= matchRouteAlsoShown {
			left++
			continue
		}
		output.OtherTables = append(output.OtherTables, hostRouteEntry(covering[table.id][0], detailed))
	}
	if left > 0 {
		output.More = fmt.Sprintf("%d more covering routes were left out. Call get_host_routes with vrf or table to list a table.", left)
	}
	if len(payload.Routes) == 0 {
		output.Summary = "No kernel routes were reported for this node, so nothing could be matched."
	}
	if !live {
		output.Summary = "Not live data. " + output.Summary
	}
	return output, nil
}

// betterRoute orders the routes that cover a destination as the kernel
// prefers them: the longest prefix, then the lowest metric.
func betterRoute(a, b snapshot.HostRoute) int {
	prefixA, _ := netip.ParsePrefix(a.Destination)
	prefixB, _ := netip.ParsePrefix(b.Destination)
	if prefixA.Bits() != prefixB.Bits() {
		return prefixB.Bits() - prefixA.Bits()
	}
	switch {
	case a.Metric < b.Metric:
		return -1
	case a.Metric > b.Metric:
		return 1
	}
	return 0
}
