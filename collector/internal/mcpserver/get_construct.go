package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

const (
	constructDefaultLimit = 25
	constructMaxLimit     = 100
	// constructAddressesShown caps the logical addresses a folded NAT group
	// lists in the concise format.
	constructAddressesShown = 5
)

// Sections of get_construct's answer.
const (
	constructSectionAll    = "all"
	constructSectionPorts  = "ports"
	constructSectionNAT    = "nat"
	constructSectionRoutes = "routes"
)

// GetConstructInput is get_construct's arguments.
type GetConstructInput struct {
	Node           string `json:"node" jsonschema:"The node whose zone to read the construct from, exactly as list_nodes names it"`
	Kind           string `json:"kind" jsonschema:"switch or router"`
	Name           string `json:"name" jsonschema:"The logical switch's or router's exact OVN name, as get_logical_summary and find report it (for example GR_worker-1, ovn_cluster_router, join)"`
	Section        string `json:"section,omitempty" jsonschema:"all (default), ports, nat or routes. Name one section to page through it with limit and offset; nat and routes exist on routers only"`
	ResponseFormat string `json:"response_format,omitempty" jsonschema:"concise (default): ports with addresses and state, NAT folded by intent, static routes. detailed: adds port options and security, each NAT group's every address, route options, the construct's own options and external IDs"`
	Limit          int    `json:"limit,omitempty" jsonschema:"Most entries per section. Default 25, at most 100"`
	Offset         int    `json:"offset,omitempty" jsonschema:"Entries to skip in the named section, for the next page. Needs section"`
}

// GetConstructOutput is get_construct's answer.
type GetConstructOutput struct {
	Node               string            `json:"node"`
	Kind               string            `json:"kind"`
	Name               string            `json:"name"`
	Network            string            `json:"network" jsonschema:"default, or the user-defined network's OVN name"`
	Topology           string            `json:"topology,omitempty" jsonschema:"layer2, layer3 or localnet, for a user-defined network"`
	Role               string            `json:"role,omitempty" jsonschema:"primary or secondary, for a user-defined network"`
	SourceHealth       string            `json:"sourceHealth" jsonschema:"healthy (read live) or degraded (a cache entry or placeholder stands in; see warnings)"`
	SnapshotAgeSeconds int64             `json:"snapshotAgeSeconds"`
	Warnings           []Warning         `json:"warnings,omitempty"`
	Subnet             string            `json:"subnet,omitempty" jsonschema:"The switch's subnet, when OVN allocates addresses on it"`
	Counts             ConstructCounts   `json:"counts" jsonschema:"Everything the construct holds, whatever was paged or left out"`
	Ports              []ConstructPort   `json:"ports,omitempty"`
	NAT                []ConstructNAT    `json:"nat,omitempty" jsonschema:"The router's NAT rules grouped by intent: SNAT rules that translate many addresses of one subnet to one external address are folded into one entry; every other rule stands alone"`
	StaticRoutes       []ConstructRoute  `json:"staticRoutes,omitempty"`
	RouterPolicies     string            `json:"routerPolicies,omitempty" jsonschema:"On a router: how many logical router policies it has. The collector does not collect their rows yet, so only the count is known"`
	More               []string          `json:"more,omitempty" jsonschema:"Present when entries were left out: how to get them, per section"`
	Options            map[string]string `json:"options,omitempty" jsonschema:"The row's options, or a switch's other_config (detailed only)"`
	ExternalIDs        map[string]string `json:"externalIds,omitempty" jsonschema:"The row's external_ids (detailed only)"`
	ConsoleLink        string            `json:"consoleLink" jsonschema:"This construct's page in OVN Recon"`
	NotCovered         string            `json:"notCovered" jsonschema:"What this answer cannot see, and where to look instead"`
}

// ConstructCounts counts what a construct holds.
type ConstructCounts struct {
	Ports              int            `json:"ports"`
	PortsByType        map[string]int `json:"portsByType,omitempty" jsonschema:"Switch ports by OVN type: vif is a pod or VM interface, router a link to a logical router, localnet a link to a physical network, remote a port whose workload is on another node"`
	PortsDown          int            `json:"portsDown" jsonschema:"Switch ports OVN reports as not up, or ports administratively disabled. Localnet and localport ports are never counted: OVN reports no up state for them"`
	NATRules           int            `json:"natRules"`
	StaticRoutes       int            `json:"staticRoutes"`
	RouterPolicies     int            `json:"routerPolicies"`
	ACLs               int            `json:"acls" jsonschema:"ACLs set on the switch itself; most ACLs reach ports through port groups instead (see explain_policy)"`
	LoadBalancers      int            `json:"loadBalancers" jsonschema:"Load balancers attached directly"`
	LoadBalancerGroups int            `json:"loadBalancerGroups"`
}

// ConstructPort is one port of a switch or router.
type ConstructPort struct {
	Name      string   `json:"name"`
	Type      string   `json:"type,omitempty" jsonschema:"Switch port type: vif (a pod or VM interface), router, localnet, remote, and others"`
	Addresses []string `json:"addresses,omitempty" jsonschema:"A switch port's 'MAC IP' entries, or a router port's networks (address/length)"`
	MAC       string   `json:"mac,omitempty" jsonschema:"A router port's MAC"`
	State     string   `json:"state" jsonschema:"up, down, disabled, unknown when OVN does not report it (router ports report no up state), or not-applicable for a localnet or localport port, which no chassis binds: that is not a fault"`
	Pod       string   `json:"pod,omitempty" jsonschema:"namespace/name of the pod behind a switch port; pass it to explain_policy"`
	Peer      string   `json:"peer,omitempty" jsonschema:"The port on the other side: a switch port's router port, or a router port's peer"`
	Detail    string   `json:"detail,omitempty" jsonschema:"What else matters about the port: a localnet port's physical network and VLAN, the chassis hosting a gateway port, the node a remote port stands for"`
	// Detailed only.
	PortSecurity []string          `json:"portSecurity,omitempty" jsonschema:"Source addresses the port may use (detailed only)"`
	Options      map[string]string `json:"options,omitempty" jsonschema:"The row's options (detailed only)"`
}

// ConstructNAT is one NAT rule, or a folded group of SNAT rules.
type ConstructNAT struct {
	Type            string   `json:"type" jsonschema:"snat (source translation, traffic leaving), dnat (destination translation, traffic arriving) or dnat_and_snat (one-to-one, both ways: an EgressIP or a floating address)"`
	Rules           int      `json:"rules" jsonschema:"1 for a single rule; more for a folded group of SNAT rules sharing an external address"`
	ExternalIP      string   `json:"externalIp,omitempty" jsonschema:"The address seen outside"`
	LogicalIP       string   `json:"logicalIp,omitempty" jsonschema:"A single rule's inside address or subnet"`
	CoveringSubnet  string   `json:"coveringSubnet,omitempty" jsonschema:"A group's subnet: the narrowest router port network in this zone holding every inside address"`
	LogicalIPs      []string `json:"logicalIps,omitempty" jsonschema:"A group's inside addresses (up to 5 in concise)"`
	LogicalPort     string   `json:"logicalPort,omitempty"`
	Match           string   `json:"match,omitempty" jsonschema:"Narrows the rule to matching packets"`
	GatewayPort     string   `json:"gatewayPort,omitempty" jsonschema:"The router port the rule applies on, when set"`
	ExternalPortRng string   `json:"externalPortRange,omitempty"`
}

// ConstructRoute is one static route of a router.
type ConstructRoute struct {
	Prefix     string            `json:"prefix"`
	Nexthop    string            `json:"nexthop,omitempty"`
	OutputPort string            `json:"outputPort,omitempty"`
	Policy     string            `json:"policy,omitempty" jsonschema:"src-ip when the route matches on the source address; otherwise it matches the destination"`
	RouteTable string            `json:"routeTable,omitempty" jsonschema:"Set when the route is in a named table rather than the main one"`
	Options    map[string]string `json:"options,omitempty" jsonschema:"The row's options (detailed only)"`
}

const getConstructDescription = `Show one logical switch or logical router from one node's OVN zone in full: its ports with addresses and state, and for a router its NAT rules grouped by intent and its static routes. Use it after get_logical_summary or find has named a construct and you need what is on it.

Arguments: node, kind (switch or router) and name are required. section narrows the answer to ports, nat or routes and lets you page through that section with limit and offset.

Reading the answer:
- counts covers the whole construct even when lists are cut; more says how to get the rest.
- A switch port of type vif is a pod or VM (pod gives its namespace/name); router links to a logical router (peer names the router port); localnet links to a physical network; remote stands for a workload on another node.
- state down on a vif port means OVN has not seen the interface bound on the node.
- state not-applicable on a localnet (or localport) port is not a fault and not worth remarking on: no chassis binds such a port, so OVN has no up state for it. Whether a localnet network works on a node depends on the physical network in detail being in that node's bridge mappings, which is on the physical view.
- NAT: a folded snat entry is the usual one rule per pod translating to the node's address. dnat_and_snat is a one-to-one address such as an EgressIP.
- Router policies are counted only: the collector does not collect their rows.

Per-node constructs are named after their node (the node's switch is its name, its gateway router GR_<node>); names are exact. This is logical state: the interfaces, bridges and bonds under a localnet or external switch are on the node's physical view. Read-only; reads the node's zone snapshot.`

func registerGetConstruct(server *sdk.Server, d deps) {
	addTool(server, &sdk.Tool{
		Name:        "get_construct",
		Title:       "Show one logical switch or router",
		Description: getConstructDescription,
	}, func(ctx context.Context, _ *sdk.CallToolRequest, input GetConstructInput) (*sdk.CallToolResult, GetConstructOutput, error) {
		output, err := getConstruct(ctx, d, input)
		return nil, output, err
	})
}

func getConstruct(ctx context.Context, d deps, input GetConstructInput) (GetConstructOutput, error) {
	detailed, err := parseFormat(input.ResponseFormat)
	if err != nil {
		return GetConstructOutput{}, err
	}
	kind := strings.ToLower(strings.TrimSpace(input.Kind))
	switch kind {
	case constructKindSwitch, "logical_switch", "ls":
		kind = constructKindSwitch
	case constructKindRouter, "logical_router", "lr":
		kind = constructKindRouter
	default:
		return GetConstructOutput{}, fmt.Errorf("kind %q is not valid. Use switch or router; get_logical_summary lists a node's switches and routers", input.Kind)
	}
	section := strings.ToLower(strings.TrimSpace(input.Section))
	switch section {
	case "", constructSectionAll:
		section = constructSectionAll
		if input.Offset != 0 {
			return GetConstructOutput{}, errors.New("offset needs section: name the section to page through (ports, nat or routes), since each has its own length")
		}
	case constructSectionPorts:
	case constructSectionNAT, constructSectionRoutes:
		if kind == constructKindSwitch {
			return GetConstructOutput{}, fmt.Errorf("section %q exists on routers only: a switch has ports. Use section=ports, or omit section", section)
		}
	default:
		return GetConstructOutput{}, fmt.Errorf("section %q is not valid. Use all (the default), ports, nat or routes", input.Section)
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return GetConstructOutput{}, errors.New("name is required: the switch's or router's exact OVN name. get_logical_summary lists a node's switches and routers")
	}

	payload, err := resolveSnapshot(ctx, d.source, input.Node)
	if err != nil {
		return GetConstructOutput{}, err
	}
	node, db := payload.Metadata.NodeName, payload.Database
	if db == nil {
		return GetConstructOutput{}, fmt.Errorf("the collector has no northbound data for node %q, so %s %q cannot be shown. Call list_nodes to see that zone's health and warnings", node, kind, name)
	}

	output := GetConstructOutput{
		Node:               node,
		Kind:               kind,
		Name:               name,
		SourceHealth:       payload.Metadata.SourceHealth,
		SnapshotAgeSeconds: ageSeconds(d.now(), payload.Metadata.GeneratedAt),
		Warnings:           warningsOf(payload.Warnings),
		ConsoleLink:        d.links.construct(node, kind, name),
		NotCovered:         "Logical (OVN northbound) state only. The host interfaces, OVS bridges, bonds and VLANs under this construct are on the node's physical view in the console (" + d.links.nodePhysical(node) + "); get_bond_state reads the node's OVS bonds.",
	}
	shows := func(part string) bool { return section == constructSectionAll || section == part }
	window := func(total int, part string) (page, error) {
		offset := 0
		if section == part {
			offset = input.Offset
		}
		p, err := paginate(total, input.Limit, offset, constructDefaultLimit, constructMaxLimit)
		if err != nil {
			return page{}, err
		}
		if more := p.more(constructSectionLabel[part], ""); more != "" {
			output.More = append(output.More, strings.Replace(more, "Call again with offset=", "Call again with section="+part+" and offset=", 1))
		}
		return p, nil
	}

	if kind == constructKindSwitch {
		var row *snapshot.LogicalSwitchRow
		names := make([]string, 0, len(db.LogicalSwitches))
		for i := range db.LogicalSwitches {
			names = append(names, db.LogicalSwitches[i].Name)
			if db.LogicalSwitches[i].Name == name {
				row = &db.LogicalSwitches[i]
			}
		}
		if row == nil {
			return GetConstructOutput{}, errNoConstruct(db, node, kind, name, names)
		}
		output.Network = snapshot.NetworkOf(row.ExternalIDs)
		output.Topology, output.Role = row.ExternalIDs[externalIDTopology], row.ExternalIDs[externalIDRole]
		output.Subnet = row.OtherConfig["subnet"]
		output.Counts = ConstructCounts{
			Ports:              len(row.PortUUIDs),
			ACLs:               len(row.ACLUUIDs),
			LoadBalancers:      len(row.LoadBalancerUUIDs),
			LoadBalancerGroups: len(row.LoadBalancerGroupUUIDs),
		}
		if detailed {
			output.Options, output.ExternalIDs = row.OtherConfig, row.ExternalIDs
		}

		byUUID := make(map[string]*snapshot.LogicalSwitchPortRow, len(db.LogicalSwitchPorts))
		for i := range db.LogicalSwitchPorts {
			byUUID[db.LogicalSwitchPorts[i].UUID] = &db.LogicalSwitchPorts[i]
		}
		ports := make([]*snapshot.LogicalSwitchPortRow, 0, len(row.PortUUIDs))
		for _, uuid := range row.PortUUIDs {
			if port := byUUID[uuid]; port != nil {
				ports = append(ports, port)
			}
		}
		// Infrastructure ports first (router, localnet, remote), then workloads, each by name.
		sort.Slice(ports, func(a, b int) bool {
			if infra := ports[a].Type != ""; infra != (ports[b].Type != "") {
				return infra
			}
			if ports[a].Type != ports[b].Type {
				return ports[a].Type < ports[b].Type
			}
			return ports[a].Name < ports[b].Name
		})
		if len(ports) > 0 {
			output.Counts.PortsByType = map[string]int{}
		}
		for _, port := range ports {
			output.Counts.PortsByType[labelOr(port.Type, "vif")]++
			if state := switchPortState(*port); state == portStateDown || state == portStateDisabled {
				output.Counts.PortsDown++
			}
		}
		p, err := window(len(ports), constructSectionPorts)
		if err != nil {
			return GetConstructOutput{}, err
		}
		for _, port := range ports[p.start:p.end] {
			output.Ports = append(output.Ports, switchPortOf(*port, detailed))
		}
		return output, nil
	}

	var row *snapshot.LogicalRouterRow
	names := make([]string, 0, len(db.LogicalRouters))
	for i := range db.LogicalRouters {
		names = append(names, db.LogicalRouters[i].Name)
		if db.LogicalRouters[i].Name == name {
			row = &db.LogicalRouters[i]
		}
	}
	if row == nil {
		return GetConstructOutput{}, errNoConstruct(db, node, kind, name, names)
	}
	output.Network = snapshot.NetworkOf(row.ExternalIDs)
	output.Topology, output.Role = row.ExternalIDs[externalIDTopology], row.ExternalIDs[externalIDRole]
	output.Counts = ConstructCounts{
		Ports:              len(row.PortUUIDs),
		NATRules:           len(row.NATUUIDs),
		StaticRoutes:       len(row.StaticRouteUUIDs),
		RouterPolicies:     len(row.PolicyUUIDs),
		LoadBalancers:      len(row.LoadBalancerUUIDs),
		LoadBalancerGroups: len(row.LoadBalancerGroupUUIDs),
	}
	output.RouterPolicies = fmt.Sprintf("%d logical router policies. Their rows (priority, match, action, nexthop) are not collected yet, so they cannot be listed.", len(row.PolicyUUIDs))
	if detailed {
		output.Options, output.ExternalIDs = row.Options, row.ExternalIDs
	}

	for _, port := range db.LogicalRouterPorts {
		if slices.Contains(row.PortUUIDs, port.UUID) && port.Enabled != nil && !*port.Enabled {
			output.Counts.PortsDown++
		}
	}
	if shows(constructSectionPorts) {
		byUUID := make(map[string]*snapshot.LogicalRouterPortRow, len(db.LogicalRouterPorts))
		for i := range db.LogicalRouterPorts {
			byUUID[db.LogicalRouterPorts[i].UUID] = &db.LogicalRouterPorts[i]
		}
		// A router port's other side is the switch port whose router-port option names it.
		switchSide := map[string]string{}
		for _, port := range db.LogicalSwitchPorts {
			if routerPort := port.Options["router-port"]; routerPort != "" {
				switchSide[routerPort] = port.Name
			}
		}
		ports := make([]*snapshot.LogicalRouterPortRow, 0, len(row.PortUUIDs))
		for _, uuid := range row.PortUUIDs {
			if port := byUUID[uuid]; port != nil {
				ports = append(ports, port)
			}
		}
		sort.Slice(ports, func(a, b int) bool { return ports[a].Name < ports[b].Name })
		p, err := window(len(ports), constructSectionPorts)
		if err != nil {
			return GetConstructOutput{}, err
		}
		for _, port := range ports[p.start:p.end] {
			output.Ports = append(output.Ports, routerPortOf(*port, switchSide[port.Name], detailed))
		}
	}

	if shows(constructSectionNAT) {
		byUUID := make(map[string]snapshot.NATRow, len(db.NATs))
		for _, nat := range db.NATs {
			byUUID[nat.UUID] = nat
		}
		rules := make([]snapshot.NATRow, 0, len(row.NATUUIDs))
		for _, uuid := range row.NATUUIDs {
			if nat, ok := byUUID[uuid]; ok {
				rules = append(rules, nat)
			}
		}
		gatewayPortName := map[string]string{}
		subnets := []netip.Prefix{}
		for _, port := range db.LogicalRouterPorts {
			gatewayPortName[port.UUID] = port.Name
			for _, network := range port.Networks {
				if prefix, err := netip.ParsePrefix(network); err == nil {
					subnets = append(subnets, prefix.Masked())
				}
			}
		}
		grouped := groupNAT(rules, subnets, gatewayPortName, detailed)
		p, err := window(len(grouped), constructSectionNAT)
		if err != nil {
			return GetConstructOutput{}, err
		}
		output.NAT = grouped[p.start:p.end]
	}

	if shows(constructSectionRoutes) {
		byUUID := make(map[string]snapshot.StaticRouteRow, len(db.StaticRoutes))
		for _, route := range db.StaticRoutes {
			byUUID[route.UUID] = route
		}
		routes := make([]snapshot.StaticRouteRow, 0, len(row.StaticRouteUUIDs))
		for _, uuid := range row.StaticRouteUUIDs {
			if route, ok := byUUID[uuid]; ok {
				routes = append(routes, route)
			}
		}
		// Main table first, then most specific prefix first: the order a lookup prefers.
		sort.SliceStable(routes, func(a, b int) bool {
			if routes[a].RouteTable != routes[b].RouteTable {
				return routes[a].RouteTable < routes[b].RouteTable
			}
			if x, y := prefixBits(routes[a].IPPrefix), prefixBits(routes[b].IPPrefix); x != y {
				return x > y
			}
			return routes[a].IPPrefix < routes[b].IPPrefix
		})
		p, err := window(len(routes), constructSectionRoutes)
		if err != nil {
			return GetConstructOutput{}, err
		}
		for _, route := range routes[p.start:p.end] {
			entry := ConstructRoute{Prefix: route.IPPrefix, Nexthop: route.Nexthop, OutputPort: route.OutputPort, Policy: route.Policy, RouteTable: route.RouteTable}
			if detailed {
				entry.Options = route.Options
			}
			output.StaticRoutes = append(output.StaticRoutes, entry)
		}
	}
	return output, nil
}

// errNoConstruct says what the zone does hold, and whether the name is the
// other kind.
func errNoConstruct(db *snapshot.LogicalDatabase, node, kind, name string, names []string) error {
	other, otherKind := false, constructKindRouter
	if kind == constructKindRouter {
		otherKind = constructKindSwitch
		for _, row := range db.LogicalSwitches {
			other = other || row.Name == name
		}
	} else {
		for _, row := range db.LogicalRouters {
			other = other || row.Name == name
		}
	}
	if other {
		return fmt.Errorf("node %q's zone has no %s named %q, but it has a %s of that name. Call again with kind=%s", node, kind, name, otherKind, otherKind)
	}
	return fmt.Errorf("node %q's zone has no %s named %q. Its %s names: %s. Names are exact, and per-node constructs are named after their node, so the same construct has another name in another node's zone", node, kind, name, kind, listNames(names))
}

func switchPortOf(port snapshot.LogicalSwitchPortRow, detailed bool) ConstructPort {
	entry := ConstructPort{
		Name:      port.Name,
		Type:      labelOr(port.Type, "vif"),
		Addresses: port.Addresses,
		State:     switchPortState(port),
		Peer:      port.Options["router-port"],
	}
	if port.DynamicAddresses != "" {
		entry.Addresses = append(append([]string{}, port.Addresses...), "allocated: "+port.DynamicAddresses)
	}
	if namespace, name, ok := podOfPort(port); ok {
		entry.Pod = namespace + "/" + name
	}
	details := []string{}
	if network := port.Options["network_name"]; network != "" {
		details = append(details, "physical network "+network+" (must be in the node's bridge mappings)")
	}
	if port.Tag != "" {
		details = append(details, "VLAN "+port.Tag)
	}
	if node := port.ExternalIDs["node"]; node != "" && port.Type == "remote" {
		details = append(details, "stands for node "+node)
	}
	entry.Detail = strings.Join(details, "; ")
	if detailed {
		entry.PortSecurity, entry.Options = port.PortSecurity, port.Options
	}
	return entry
}

func routerPortOf(port snapshot.LogicalRouterPortRow, switchSide string, detailed bool) ConstructPort {
	entry := ConstructPort{
		Name:      port.Name,
		Addresses: port.Networks,
		MAC:       port.MAC,
		State:     "unknown",
		Peer:      labelOr(port.Peer, switchSide),
	}
	if port.Enabled != nil && !*port.Enabled {
		entry.State = "disabled"
	}
	details := []string{}
	if chassis := port.Status["hosting-chassis"]; chassis != "" {
		details = append(details, "gateway port hosted on chassis "+chassis)
	} else if len(port.GatewayChassisUUIDs) > 0 {
		details = append(details, "gateway port with no hosting chassis reported")
	}
	if node := port.ExternalIDs["k8s.ovn.org/node"]; node != "" {
		details = append(details, "towards node "+node)
	}
	entry.Detail = strings.Join(details, "; ")
	if detailed {
		entry.Options = port.Options
	}
	return entry
}

func prefixBits(stored string) int {
	if prefix, err := netip.ParsePrefix(stored); err == nil {
		return prefix.Bits()
	}
	if addr, err := netip.ParseAddr(stored); err == nil {
		return addr.BitLen()
	}
	return -1
}

var constructSectionLabel = map[string]string{
	constructSectionPorts:  "ports",
	constructSectionNAT:    "NAT entries",
	constructSectionRoutes: "static routes",
}

var natTypeOrder = map[string]int{"dnat_and_snat": 0, "dnat": 1, "snat": 2}

// groupNAT folds a router's NAT rules the way the construct page does
// (src/components/routerRules.ts groupNatRules): plain SNAT rules of single
// addresses that share an external address, gateway port and the narrowest
// router port network holding them become one entry when there are at least
// two; every other rule stands alone. Groups come first, largest first,
// then single rules: dnat_and_snat, dnat, snat.
func groupNAT(rules []snapshot.NATRow, subnets []netip.Prefix, gatewayPortName map[string]string, detailed bool) []ConstructNAT {
	narrowest := func(address netip.Addr) string {
		best := netip.Prefix{}
		for _, subnet := range subnets {
			if subnet.Contains(address) && (!best.IsValid() || subnet.Bits() > best.Bits()) {
				best = subnet
			}
		}
		if !best.IsValid() {
			return ""
		}
		return best.String()
	}

	type bucket struct {
		subnet string
		rules  []snapshot.NATRow
		addrs  []netip.Addr
	}
	buckets := map[string]*bucket{}
	order := []string{}
	singles := []snapshot.NATRow{}
	for _, rule := range rules {
		address, err := netip.ParseAddr(rule.LogicalIP)
		foldable := rule.Type == "snat" && rule.Match == "" && rule.Priority == 0 && rule.LogicalPort == "" && rule.ExternalIP != "" && err == nil
		if !foldable {
			singles = append(singles, rule)
			continue
		}
		subnet := narrowest(address)
		key := rule.ExternalIP + "|" + rule.GatewayPort + "|" + subnet
		if buckets[key] == nil {
			buckets[key] = &bucket{subnet: subnet}
			order = append(order, key)
		}
		buckets[key].rules = append(buckets[key].rules, rule)
		buckets[key].addrs = append(buckets[key].addrs, address)
	}

	groups := []ConstructNAT{}
	for _, key := range order {
		group := buckets[key]
		if len(group.rules) < 2 {
			singles = append(singles, group.rules...)
			continue
		}
		sort.Slice(group.addrs, func(a, b int) bool { return group.addrs[a].Less(group.addrs[b]) })
		addresses := make([]string, 0, len(group.addrs))
		for _, address := range group.addrs {
			addresses = append(addresses, address.String())
		}
		if !detailed && len(addresses) > constructAddressesShown {
			addresses = addresses[:constructAddressesShown]
		}
		groups = append(groups, ConstructNAT{
			Type:           "snat",
			Rules:          len(group.rules),
			ExternalIP:     group.rules[0].ExternalIP,
			CoveringSubnet: group.subnet,
			LogicalIPs:     addresses,
			GatewayPort:    gatewayPortName[group.rules[0].GatewayPort],
		})
	}
	sort.SliceStable(groups, func(a, b int) bool {
		if groups[a].Rules != groups[b].Rules {
			return groups[a].Rules > groups[b].Rules
		}
		return groups[a].ExternalIP < groups[b].ExternalIP
	})

	sort.SliceStable(singles, func(a, b int) bool {
		x, y := singles[a], singles[b]
		if natTypeOrder[x.Type] != natTypeOrder[y.Type] {
			return natTypeOrder[x.Type] < natTypeOrder[y.Type]
		}
		if x.ExternalIP != y.ExternalIP {
			return x.ExternalIP < y.ExternalIP
		}
		if x.LogicalIP != y.LogicalIP {
			return x.LogicalIP < y.LogicalIP
		}
		return x.UUID < y.UUID
	})
	for _, rule := range singles {
		groups = append(groups, ConstructNAT{
			Type:            rule.Type,
			Rules:           1,
			ExternalIP:      rule.ExternalIP,
			LogicalIP:       rule.LogicalIP,
			LogicalPort:     rule.LogicalPort,
			Match:           rule.Match,
			GatewayPort:     gatewayPortName[rule.GatewayPort],
			ExternalPortRng: rule.ExternalPortRange,
		})
	}
	return groups
}
