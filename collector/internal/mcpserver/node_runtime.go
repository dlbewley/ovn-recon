package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

// What the tools over the collector's per-node runtime reads share
// (ovn-recon-khy.12: get_bgp_state, get_host_routes, match_route). Each read
// is an exec on the node, so the node name is checked against the collector's
// own list before anything is read, and no other argument reaches a command:
// every filter is applied here, to the answer.

// knownNode checks a node argument against the collector's node list and
// returns the trimmed name with that list (nil when the collector has none
// to check against).
func knownNode(ctx context.Context, d deps, raw string) (node string, known []string, err error) {
	node = strings.TrimSpace(raw)
	if node == "" {
		return "", nil, errors.New("node is required. Call list_nodes for the node names")
	}
	known, err = d.source.Nodes(ctx)
	switch {
	case errors.Is(err, ErrNodesUnknown):
		return node, nil, nil
	case err != nil:
		return "", nil, fmt.Errorf("the collector could not list the cluster's nodes (%v), so node %q was not read. This is usually brief; retry, and if it lasts call list_nodes to see the collector's health", err, node)
	case !slices.Contains(known, node):
		return "", nil, errUnknownNode(node, known)
	}
	return node, known, nil
}

// probeFailed says whether the collector marked the answer as standing in
// for a live read that failed.
func probeFailed(warnings []snapshot.Warning) bool {
	return slices.ContainsFunc(warnings, func(warning snapshot.Warning) bool { return warning.Code == "LIVE_PROBE_FAILED" })
}

// runtimeProvenance is the provenance sentence of a per-node runtime read.
// how names the command the collector ran ("vtysh in the node's frr-k8s
// pod").
func runtimeProvenance(live bool, warnings []snapshot.Warning, how, generatedAt string) string {
	switch {
	case live:
		return "Live: read from the node with " + how + " at " + generatedAt + "."
	case probeFailed(warnings):
		return "NOT LIVE: the read of the node failed (see warnings), and what is shown is fixture or placeholder data, not this node's present state."
	default:
		return "NOT LIVE: this collector runs without a cluster connection and serves fixture data. It says nothing about a real node's present state."
	}
}

// readHostRoutes is the kernel routes of a checked node, with errors written
// for the caller to act on.
func readHostRoutes(ctx context.Context, d deps, rawNode string) (node string, payload snapshot.HostRoutesResponse, live bool, err error) {
	node, known, err := knownNode(ctx, d, rawNode)
	if err != nil {
		return "", snapshot.HostRoutesResponse{}, false, err
	}
	payload, live, err = d.source.HostRoutes(ctx, node)
	if errors.Is(err, snapshot.ErrNotFound) {
		return "", snapshot.HostRoutesResponse{}, false, errUnknownNode(node, known)
	}
	if err != nil {
		return "", snapshot.HostRoutesResponse{}, false, fmt.Errorf("the collector could not read the kernel routes of node %q (%v). Retry shortly; list_nodes shows whether the collector reaches that node", node, err)
	}
	return node, payload, live, nil
}

// mainTableNames are the names a caller may give the main routing table
// where a VRF is asked for: FRR calls it the default VRF, iproute2 main.
var mainTableNames = []string{"default", "main"}

// routeTable names one kernel routing table.
type routeTable struct {
	id  int
	vrf string
}

func (t routeTable) String() string {
	switch {
	case t.vrf != "":
		return fmt.Sprintf("table %d (VRF %s)", t.id, t.vrf)
	case t.id == snapshot.RouteTableMain:
		return fmt.Sprintf("table %d (main)", t.id)
	default:
		return fmt.Sprintf("table %d", t.id)
	}
}

// routeTables lists the tables the routes are in, main first, then by id.
func routeTables(routes []snapshot.HostRoute) []routeTable {
	seen := map[int]int{}
	tables := []routeTable{}
	for _, route := range routes {
		index, ok := seen[route.TableID]
		if !ok {
			seen[route.TableID] = len(tables)
			tables = append(tables, routeTable{id: route.TableID, vrf: route.VRF})
			continue
		}
		if tables[index].vrf == "" {
			tables[index].vrf = route.VRF
		}
	}
	slices.SortStableFunc(tables, func(a, b routeTable) int {
		if (a.id == snapshot.RouteTableMain) != (b.id == snapshot.RouteTableMain) {
			if a.id == snapshot.RouteTableMain {
				return -1
			}
			return 1
		}
		return a.id - b.id
	})
	return tables
}

// selectRouteTable resolves the vrf and table arguments to one table, or nil
// when neither was given. A VRF is matched by its device name; "default" and
// "main" are the main table.
func selectRouteTable(node string, tables []routeTable, vrf string, table int, warnings []snapshot.Warning) (*routeTable, error) {
	vrf = strings.TrimSpace(vrf)
	if table < 0 {
		return nil, fmt.Errorf("table %d is not a routing table id. Tables on node %q: %s", table, node, describeTables(tables))
	}
	if vrf == "" && table == 0 {
		return nil, nil
	}
	var chosen *routeTable
	if vrf != "" {
		switch {
		case slices.Contains(mainTableNames, strings.ToLower(vrf)):
			chosen = &routeTable{id: snapshot.RouteTableMain}
		default:
			for _, candidate := range tables {
				if candidate.vrf == vrf {
					chosen = &candidate
					break
				}
			}
		}
		if chosen == nil {
			if slices.ContainsFunc(warnings, func(warning snapshot.Warning) bool { return warning.Code == snapshot.WarningVRFTablesUnavailable }) {
				return nil, fmt.Errorf("node %q's VRF devices could not be read (VRF_TABLES_UNAVAILABLE), so no route names its VRF. Pass table=ID instead. Tables: %s", node, describeTables(tables))
			}
			return nil, fmt.Errorf("node %q has no routes in a VRF named %q. VRF names are exact (the VRF device, as get_bgp_state names it); use %q for the main table. Tables: %s", node, vrf, mainTableNames[0], describeTables(tables))
		}
		if table != 0 && table != chosen.id {
			return nil, fmt.Errorf("vrf %q is %s on node %q, not table %d. Pass one of vrf and table", vrf, chosen, node, table)
		}
		return chosen, nil
	}
	for _, candidate := range tables {
		if candidate.id == table {
			return &candidate, nil
		}
	}
	return nil, fmt.Errorf("node %q has no routes in table %d. Tables: %s", node, table, describeTables(tables))
}

func describeTables(tables []routeTable) string {
	if len(tables) == 0 {
		return "none reported"
	}
	names := make([]string, 0, len(tables))
	for _, table := range tables {
		names = append(names, table.String())
	}
	if len(names) > namesInAnError {
		return fmt.Sprintf("%s, and %d more", strings.Join(names[:namesInAnError], ", "), len(names)-namesInAnError)
	}
	return strings.Join(names, ", ")
}

// HostRouteEntry is one kernel route as a tool reports it.
type HostRouteEntry struct {
	Destination string         `json:"destination" jsonschema:"Always a prefix: 0.0.0.0/0 or ::/0 is the default route, a host route carries /32 or /128"`
	Gateway     string         `json:"gateway,omitempty" jsonschema:"The next hop. Absent for a directly connected (on-link) route"`
	Device      string         `json:"device,omitempty" jsonschema:"The interface the route leaves by"`
	TableID     int            `json:"tableId" jsonschema:"The routing table: 254 is main. Equal to NodeNetworkState's table-id"`
	VRF         string         `json:"vrf,omitempty" jsonschema:"The VRF device that owns the table. Absent for main and for a table no VRF owns"`
	Protocol    string         `json:"protocol" jsonschema:"Who installed the route: kernel (connected), boot or static (configured, ovn-kubernetes included), dhcp, ra, bgp (FRR installed a route learned over BGP), zebra, ..."`
	Type        string         `json:"type,omitempty" jsonschema:"Present when not unicast: local, broadcast, anycast, multicast, unreachable, blackhole, prohibit or throw. unreachable, blackhole and prohibit reject the traffic"`
	Metric      int64          `json:"metric" jsonschema:"Lower wins between routes to the same prefix"`
	NextHops    []RouteNextHop `json:"nextHops,omitempty" jsonschema:"The legs of a multipath (ECMP) route, which then has no gateway or device of its own"`
	// Detailed only.
	Family string `json:"family,omitempty" jsonschema:"ipv4 or ipv6 (detailed only)"`
	Source string `json:"source,omitempty" jsonschema:"The preferred source address (detailed only)"`
	Scope  string `json:"scope,omitempty" jsonschema:"link for an on-link route (detailed only)"`
}

// RouteNextHop is one leg of a multipath route.
type RouteNextHop struct {
	Gateway string `json:"gateway,omitempty"`
	Device  string `json:"device,omitempty"`
	Weight  int    `json:"weight,omitempty"`
}

const routeTypeUnicast = "unicast"

func hostRouteEntry(route snapshot.HostRoute, detailed bool) HostRouteEntry {
	entry := HostRouteEntry{
		Destination: route.Destination,
		Gateway:     route.Gateway,
		Device:      route.Device,
		TableID:     route.TableID,
		VRF:         route.VRF,
		Protocol:    route.Protocol,
		Metric:      route.Metric,
	}
	if route.Type != routeTypeUnicast {
		entry.Type = route.Type
	}
	for _, hop := range route.NextHops {
		entry.NextHops = append(entry.NextHops, RouteNextHop{Gateway: hop.Gateway, Device: hop.Device, Weight: hop.Weight})
	}
	if detailed {
		entry.Family, entry.Source, entry.Scope = route.Family, route.Source, route.Scope
	}
	return entry
}

// describeRoute is a route in a phrase: "10.0.0.0/24 via 192.0.2.1 dev br-ex
// (bgp)".
func describeRoute(route snapshot.HostRoute) string {
	var b strings.Builder
	if route.Type != "" && route.Type != routeTypeUnicast {
		b.WriteString(route.Type + " ")
	}
	b.WriteString(route.Destination)
	if route.Gateway != "" {
		b.WriteString(" via " + route.Gateway)
	}
	if route.Device != "" {
		b.WriteString(" dev " + route.Device)
	}
	if len(route.NextHops) > 0 {
		legs := make([]string, 0, len(route.NextHops))
		for _, hop := range route.NextHops {
			legs = append(legs, strings.TrimSpace(hop.Gateway+" dev "+hop.Device))
		}
		b.WriteString(" via " + strings.Join(legs, " or "))
	}
	b.WriteString(" (" + route.Protocol + ")")
	return b.String()
}
