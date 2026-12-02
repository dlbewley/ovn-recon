package mcpserver

import (
	"cmp"
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strings"

	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

// The walk behind trace_path: a pure function over the zone snapshots the
// collector holds. The model is recorded on bead ovn-recon-khy.5; in short:
//
//   - It reads northbound rows only. A hop is one row a packet would be
//     handed to: switch port, logical switch, router port, logical router.
//   - A switch delivers to the port that holds the next-hop address. A router
//     chooses a route as ovn-northd orders them (longest prefix; at equal
//     length connected, then dst-ip static, then src-ip static).
//   - Under interconnect each zone holds only its own ports. A port that is
//     "remote" here, and a transit router port with a requested-chassis and
//     no peer, are followed by name into the zone of the node that chassis is.
//   - ACLs, load balancers and NAT rows are reported where the walk meets
//     them and never evaluated. Where the next step would be a guess (ECMP, a
//     conditional NAT, a zone with no snapshot) the walk stops and says why.

// Hop kinds.
const (
	hopSwitchPort   = "switch-port"
	hopSwitch       = "switch"
	hopRouterPort   = "router-port"
	hopRouter       = "router"
	hopZoneCrossing = "zone-crossing"
	hopLocalnetPort = "localnet-port"
)

// Outcomes.
const (
	outcomeReached      = "reached"
	outcomeLeftOVN      = "left-ovn"
	outcomeLoadBalancer = "load-balancer"
	outcomeStopped      = "stopped"
	outcomeAmbiguous    = "ambiguous"
)

// Endpoint candidate kinds.
const (
	ownerPort       = "switch-port"
	ownerRemotePort = "remote-switch-port"
	ownerRouterPort = "router-port"
)

const (
	lspTypeRouter   = "router"
	lspTypeRemote   = "remote"
	lspTypeLocalnet = "localnet"

	externalIDNetwork = "k8s.ovn.org/network"
	defaultNetwork    = "default"

	// traceMaxHops bounds a walk; a path this long is a loop the visited set
	// did not catch.
	traceMaxHops = 48
	// Caps on what one hop lists.
	traceMaxACLs          = 10
	traceMaxLoadBalancers = 5
	traceMaxBackends      = 10
	traceMaxNATs          = 3
	traceMaxRouteRivals   = 5
)

// traceZone is one node's snapshot, indexed for the walk.
type traceZone struct {
	node     string
	db       *snapshot.LogicalDatabase
	warnings []snapshot.Warning
	chassis  string

	switchByName  map[string]*snapshot.LogicalSwitchRow
	routerByName  map[string]*snapshot.LogicalRouterRow
	lspByUUID     map[string]*snapshot.LogicalSwitchPortRow
	lspByName     map[string]*snapshot.LogicalSwitchPortRow
	lrpByUUID     map[string]*snapshot.LogicalRouterPortRow
	lrpByName     map[string]*snapshot.LogicalRouterPortRow
	switchOfPort  map[string]*snapshot.LogicalSwitchRow // by LSP uuid
	routerOfPort  map[string]*snapshot.LogicalRouterRow // by LRP uuid
	lspOfLRP      map[string]*snapshot.LogicalSwitchPortRow
	routeByUUID   map[string]*snapshot.StaticRouteRow
	natByUUID     map[string]*snapshot.NATRow
	lbByUUID      map[string]*snapshot.LoadBalancerRow
	lbGroupByUUID map[string]*snapshot.LoadBalancerGroupRow
	aclByUUID     map[string]*snapshot.ACLRow
	groupsOfPort  map[string][]*snapshot.PortGroupRow // by LSP uuid
}

// traceWorld is every zone the collector holds a database for.
type traceWorld struct {
	zones     []*traceZone
	byNode    map[string]*traceZone
	byChassis map[string]*traceZone
}

func newTraceWorld(snapshots []snapshot.LogicalTopologySnapshot) *traceWorld {
	world := &traceWorld{byNode: map[string]*traceZone{}, byChassis: map[string]*traceZone{}}
	for _, payload := range snapshots {
		if payload.Database == nil || payload.Metadata.NodeName == "" {
			continue
		}
		zone := newTraceZone(payload)
		world.zones = append(world.zones, zone)
		world.byNode[zone.node] = zone
		if zone.chassis != "" {
			world.byChassis[zone.chassis] = zone
		}
	}
	return world
}

func newTraceZone(payload snapshot.LogicalTopologySnapshot) *traceZone {
	db := payload.Database
	zone := &traceZone{
		node: payload.Metadata.NodeName, db: db, warnings: payload.Warnings,
		switchByName: map[string]*snapshot.LogicalSwitchRow{}, routerByName: map[string]*snapshot.LogicalRouterRow{},
		lspByUUID: map[string]*snapshot.LogicalSwitchPortRow{}, lspByName: map[string]*snapshot.LogicalSwitchPortRow{},
		lrpByUUID: map[string]*snapshot.LogicalRouterPortRow{}, lrpByName: map[string]*snapshot.LogicalRouterPortRow{},
		switchOfPort: map[string]*snapshot.LogicalSwitchRow{}, routerOfPort: map[string]*snapshot.LogicalRouterRow{},
		lspOfLRP:    map[string]*snapshot.LogicalSwitchPortRow{},
		routeByUUID: map[string]*snapshot.StaticRouteRow{}, natByUUID: map[string]*snapshot.NATRow{},
		lbByUUID: map[string]*snapshot.LoadBalancerRow{}, lbGroupByUUID: map[string]*snapshot.LoadBalancerGroupRow{},
		aclByUUID: map[string]*snapshot.ACLRow{}, groupsOfPort: map[string][]*snapshot.PortGroupRow{},
	}
	for index := range db.LogicalSwitchPorts {
		port := &db.LogicalSwitchPorts[index]
		zone.lspByUUID[port.UUID] = port
		zone.lspByName[port.Name] = port
		if port.Type == lspTypeRouter && port.Options["router-port"] != "" {
			zone.lspOfLRP[port.Options["router-port"]] = port
		}
	}
	for index := range db.LogicalRouterPorts {
		port := &db.LogicalRouterPorts[index]
		zone.lrpByUUID[port.UUID] = port
		zone.lrpByName[port.Name] = port
	}
	for index := range db.LogicalSwitches {
		row := &db.LogicalSwitches[index]
		zone.switchByName[row.Name] = row
		for _, uuid := range row.PortUUIDs {
			zone.switchOfPort[uuid] = row
		}
	}
	for index := range db.LogicalRouters {
		row := &db.LogicalRouters[index]
		zone.routerByName[row.Name] = row
		for _, uuid := range row.PortUUIDs {
			zone.routerOfPort[uuid] = row
		}
		// Every gateway router of a zone is pinned to that node's chassis.
		if chassis := row.Options["chassis"]; chassis != "" && (zone.chassis == "" || row.Name == "GR_"+zone.node) {
			zone.chassis = chassis
		}
	}
	for index := range db.StaticRoutes {
		zone.routeByUUID[db.StaticRoutes[index].UUID] = &db.StaticRoutes[index]
	}
	for index := range db.NATs {
		zone.natByUUID[db.NATs[index].UUID] = &db.NATs[index]
	}
	for index := range db.LoadBalancers {
		zone.lbByUUID[db.LoadBalancers[index].UUID] = &db.LoadBalancers[index]
	}
	for index := range db.LoadBalancerGroups {
		zone.lbGroupByUUID[db.LoadBalancerGroups[index].UUID] = &db.LoadBalancerGroups[index]
	}
	for index := range db.ACLs {
		zone.aclByUUID[db.ACLs[index].UUID] = &db.ACLs[index]
	}
	for index := range db.PortGroups {
		group := &db.PortGroups[index]
		for _, uuid := range group.PortUUIDs {
			zone.groupsOfPort[uuid] = append(zone.groupsOfPort[uuid], group)
		}
	}
	return zone
}

// degradedCodes are the zone's warnings that mean its snapshot is not the
// node's live database.
func (zone *traceZone) degradedCodes() []string {
	codes := []string{}
	for _, warning := range zone.warnings {
		if (warning.Code == warningLiveProbeFailed || warning.Code == warningSnapshotStale) && !slices.Contains(codes, warning.Code) {
			codes = append(codes, warning.Code)
		}
	}
	return codes
}

func networkOfIDs(externalIDs map[string]string) string {
	if network := externalIDs[externalIDNetwork]; network != "" {
		return network
	}
	return defaultNetwork
}

// lspAddresses is the IP addresses a switch port's addresses column holds
// ("MAC IP IP", an IP possibly with a prefix length), plus the one northd
// allocated for a dynamic port.
func lspAddresses(port *snapshot.LogicalSwitchPortRow) []netip.Addr {
	out := []netip.Addr{}
	for _, entry := range append(slices.Clone(port.Addresses), port.DynamicAddresses) {
		for _, token := range strings.Fields(entry) {
			if address, ok := parseAddressToken(token); ok && !slices.Contains(out, address) {
				out = append(out, address)
			}
		}
	}
	return out
}

func parseAddressToken(token string) (netip.Addr, bool) {
	if address, err := netip.ParseAddr(token); err == nil {
		return address.Unmap(), true
	}
	if prefix, err := netip.ParsePrefix(token); err == nil {
		return prefix.Addr().Unmap(), true
	}
	return netip.Addr{}, false
}

// lrpPrefixes is a router port's networks: each its address with the length
// of its subnet.
func lrpPrefixes(port *snapshot.LogicalRouterPortRow) []netip.Prefix {
	out := []netip.Prefix{}
	for _, network := range port.Networks {
		if prefix, err := netip.ParsePrefix(network); err == nil {
			out = append(out, prefix)
		}
	}
	return out
}

func lrpHolds(port *snapshot.LogicalRouterPortRow, address netip.Addr) bool {
	return slices.ContainsFunc(lrpPrefixes(port), func(prefix netip.Prefix) bool { return prefix.Addr().Unmap() == address })
}

// parseRoutePrefix reads ip_prefix or a NAT logical_ip: a CIDR, or a bare
// address that stands for its host route.
func parseRoutePrefix(value string) (netip.Prefix, bool) {
	if prefix, err := netip.ParsePrefix(value); err == nil {
		return prefix.Masked(), true
	}
	if address, err := netip.ParseAddr(value); err == nil {
		return netip.PrefixFrom(address, address.BitLen()), true
	}
	return netip.Prefix{}, false
}

// ---------------------------------------------------------------------------
// Endpoints

// traceOwner is one row that holds an endpoint's address.
type traceOwner struct {
	kind      string
	zone      *traceZone // the zone the row was read in
	zones     []string   // every zone holding a row of this name (router ports)
	network   string
	construct string // switch or router name
	port      string
	addresses []netip.Addr
	lsp       *snapshot.LogicalSwitchPortRow
	chassis   string // remote ports: where the port really is
}

// ownersOfAddress is every row that holds the address, across zones. A port
// that is remote in one zone and local in another is one owner, the local
// one; a router port of the same name in several zones is one owner.
func (world *traceWorld) ownersOfAddress(address netip.Addr) []traceOwner {
	owners := []traceOwner{}
	remotes := []traceOwner{}
	routerPorts := map[string]int{}
	for _, zone := range world.zones {
		for index := range zone.db.LogicalSwitchPorts {
			port := &zone.db.LogicalSwitchPorts[index]
			if port.Type == lspTypeRouter || port.Type == lspTypeLocalnet {
				continue
			}
			addresses := lspAddresses(port)
			if !slices.Contains(addresses, address) {
				continue
			}
			owner := traceOwner{kind: ownerPort, zone: zone, zones: []string{zone.node}, port: port.Name, addresses: addresses, lsp: port}
			if logicalSwitch := zone.switchOfPort[port.UUID]; logicalSwitch != nil {
				owner.construct, owner.network = logicalSwitch.Name, networkOfIDs(logicalSwitch.ExternalIDs)
			}
			if port.Type == lspTypeRemote {
				owner.kind, owner.chassis = ownerRemotePort, port.Options["requested-chassis"]
				remotes = append(remotes, owner)
				continue
			}
			owners = append(owners, owner)
		}
		for index := range zone.db.LogicalRouterPorts {
			port := &zone.db.LogicalRouterPorts[index]
			if !lrpHolds(port, address) {
				continue
			}
			router := zone.routerOfPort[port.UUID]
			if router == nil {
				continue
			}
			key := router.Name + "\x00" + port.Name
			if at, seen := routerPorts[key]; seen {
				owners[at].zones = append(owners[at].zones, zone.node)
				continue
			}
			routerPorts[key] = len(owners)
			owner := traceOwner{kind: ownerRouterPort, zone: zone, zones: []string{zone.node}, network: networkOfIDs(router.ExternalIDs), construct: router.Name, port: port.Name}
			for _, prefix := range lrpPrefixes(port) {
				owner.addresses = append(owner.addresses, prefix.Addr().Unmap())
			}
			owners = append(owners, owner)
		}
	}
	// A remote port is another zone's view of a port. Keep it only when no
	// zone holds the real thing on that network: a local port of that name,
	// or a router port (a transit switch's remote ports stand for the other
	// nodes' router ports).
	for _, remote := range remotes {
		covered := slices.ContainsFunc(owners, func(owner traceOwner) bool {
			if owner.network != remote.network {
				return false
			}
			return owner.kind == ownerRouterPort || owner.port == remote.port
		})
		if !covered {
			owners = append(owners, remote)
		}
	}
	return owners
}

// ownersOfPod is the switch ports ovn-kubernetes wrote for a pod: named
// NAMESPACE_POD on the default network and NETWORK_NAMESPACE_POD on a
// user-defined one, with external_ids pod=true and namespace.
func (world *traceWorld) ownersOfPod(namespace, name string) []traceOwner {
	owners := []traceOwner{}
	plain := namespace + "_" + name
	for _, zone := range world.zones {
		for index := range zone.db.LogicalSwitchPorts {
			port := &zone.db.LogicalSwitchPorts[index]
			if port.Type != "" || port.ExternalIDs["pod"] != "true" || port.ExternalIDs["namespace"] != namespace {
				continue
			}
			if port.Name != plain && !strings.HasSuffix(port.Name, "_"+plain) {
				continue
			}
			owner := traceOwner{kind: ownerPort, zone: zone, zones: []string{zone.node}, port: port.Name, addresses: lspAddresses(port), lsp: port}
			if logicalSwitch := zone.switchOfPort[port.UUID]; logicalSwitch != nil {
				owner.construct, owner.network = logicalSwitch.Name, networkOfIDs(logicalSwitch.ExternalIDs)
			}
			owners = append(owners, owner)
		}
	}
	return owners
}

// vipsOfAddress is the load balancers, across zones, with a VIP on the
// address, each name once.
func (world *traceWorld) vipsOfAddress(address netip.Addr) []string {
	names := []string{}
	for _, zone := range world.zones {
		for index := range zone.db.LoadBalancers {
			lb := &zone.db.LoadBalancers[index]
			if len(vipKeysFor(lb, address)) > 0 && !slices.Contains(names, lb.Name) {
				names = append(names, lb.Name)
			}
		}
	}
	sort.Strings(names)
	return names
}

// vipKeysFor is the VIP keys of a load balancer ("ip:port", "[v6]:port" or a
// bare address) whose address is the one given.
func vipKeysFor(lb *snapshot.LoadBalancerRow, address netip.Addr) []string {
	keys := []string{}
	for key := range lb.VIPs {
		host := key
		if addrPort, err := netip.ParseAddrPort(key); err == nil {
			host = addrPort.Addr().String()
		}
		if parsed, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil && parsed.Unmap() == address {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	return keys
}

// ---------------------------------------------------------------------------
// The walk

// traceHop is one row on the path.
type traceHop struct {
	node      string
	kind      string
	name      string
	network   string
	construct string // for ports: the switch or router that holds them
	detail    string
	route     *traceRoute
	nats      []traceNAT
	moreNATs  int
	acls      *traceACLs
	lbs       []traceLB
	moreLBs   int
	notes     []string
}

type traceRoute struct {
	kind       string // connected or static
	prefix     string
	nexthop    string
	policy     string // dst-ip or src-ip
	outputPort string
	matchedOn  string
	rivals     []string // other routes that matched and lost, best first
	moreRivals int
}

type traceNAT struct {
	uuid, natType, logicalIP, externalIP, match string
	effect                                      string
}

type traceACLs struct {
	collected bool
	direction string
	rows      []*snapshot.ACLRow // in evaluation order
}

type traceLB struct {
	name, protocol, vip, owner string
	backends                   []string
}

// traceStop is where and why a walk ended short of the destination.
type traceStop struct {
	reason  string
	tryNext string
}

type traceResult struct {
	outcome string
	hops    []*traceHop
	stop    *traceStop
	// degraded maps a node the walk read to the warning codes that make its
	// snapshot something other than the node's live database.
	degraded map[string][]string
}

type traceWalk struct {
	world       *traceWorld
	source      netip.Addr
	destination netip.Addr
	// destinationPorts are the switch ports that are the destination
	// endpoint, as node/port (empty when it is a router port or unknown).
	destinationPorts []string
	result           traceResult
	visited          map[string]bool
}

// runTrace walks from a workload port towards the destination address.
func runTrace(world *traceWorld, source traceOwner, sourceAddress, destination netip.Addr, destinationPorts []string) traceResult {
	walk := &traceWalk{
		world: world, source: sourceAddress, destination: destination, destinationPorts: destinationPorts,
		result:  traceResult{degraded: map[string][]string{}},
		visited: map[string]bool{},
	}
	walk.start(source)
	return walk.result
}

func (walk *traceWalk) add(zone *traceZone, hop traceHop) *traceHop {
	hop.node = zone.node
	if codes := zone.degradedCodes(); len(codes) > 0 {
		walk.result.degraded[zone.node] = codes
	}
	walk.result.hops = append(walk.result.hops, &hop)
	return &hop
}

func (walk *traceWalk) end(outcome string) { walk.result.outcome = outcome }

func (walk *traceWalk) stop(reason, tryNext string) {
	walk.result.outcome = outcomeStopped
	walk.result.stop = &traceStop{reason: reason, tryNext: tryNext}
}

// tooLong guards every step that can recur.
func (walk *traceWalk) tooLong() bool {
	if len(walk.result.hops) < traceMaxHops {
		return false
	}
	walk.stop(fmt.Sprintf("The walk passed %d hops without arriving, which a real path does not need: the routes it followed most likely form a loop.", traceMaxHops),
		"Read the route chosen at each router hop above to find where the path turns back.")
	return true
}

func (walk *traceWalk) start(source traceOwner) {
	zone, port := source.zone, source.lsp
	logicalSwitch := zone.switchOfPort[port.UUID]
	hop := walk.add(zone, traceHop{
		kind: hopSwitchPort, name: port.Name, network: source.network, construct: source.construct,
		detail: fmt.Sprintf("Source port, holding %s.", walk.source),
		acls:   zone.aclsOnPort(port, "from-lport"),
	})
	if logicalSwitch == nil {
		walk.stop(fmt.Sprintf("Port %s is on no logical switch in the zone of %s.", port.Name, zone.node), "This is an orphaned port row; check ovnkube-controller's log on that node.")
		return
	}
	if port.Up != nil && !*port.Up {
		hop.notes = append(hop.notes, "ovn-northd reports this port up=false.")
		walk.stop(fmt.Sprintf("Source port %s reports up=false: it is not bound to a chassis, so nothing can leave it.", port.Name),
			"Check that the pod is running on "+zone.node+" and that ovn-controller there has claimed the port.")
		return
	}
	if port.Enabled != nil && !*port.Enabled {
		walk.stop(fmt.Sprintf("Source port %s is administratively disabled (enabled=false).", port.Name), "")
		return
	}
	walk.onSwitch(zone, logicalSwitch, walk.destination, true)
}

// onSwitch delivers towards target on a logical switch: the destination
// itself on the source switch, a router's next hop after that.
func (walk *traceWalk) onSwitch(zone *traceZone, logicalSwitch *snapshot.LogicalSwitchRow, target netip.Addr, first bool) {
	if walk.tooLong() {
		return
	}
	network := networkOfIDs(logicalSwitch.ExternalIDs)
	hop := walk.add(zone, traceHop{kind: hopSwitch, name: logicalSwitch.Name, network: network})
	if zone.db.LoadBalancers == nil {
		hop.notes = append(hop.notes, "This zone's snapshot carries no load balancer rows, so a VIP on this switch would not be seen.")
	}
	if walk.meetsLoadBalancer(zone, hop, logicalSwitch.LoadBalancerUUIDs, logicalSwitch.LoadBalancerGroupUUIDs, "switch "+logicalSwitch.Name) {
		return
	}

	holders := []*snapshot.LogicalSwitchPortRow{}
	routerPorts := []*snapshot.LogicalSwitchPortRow{}
	var localnet *snapshot.LogicalSwitchPortRow
	for _, uuid := range logicalSwitch.PortUUIDs {
		port := zone.lspByUUID[uuid]
		if port == nil {
			continue
		}
		switch port.Type {
		case lspTypeLocalnet:
			localnet = port
		case lspTypeRouter:
			routerPorts = append(routerPorts, port)
			if routerPort := zone.lrpByName[port.Options["router-port"]]; routerPort != nil && lrpHolds(routerPort, target) {
				holders = append(holders, port)
			}
		default:
			if slices.Contains(lspAddresses(port), target) {
				holders = append(holders, port)
			}
		}
	}

	switch {
	case len(holders) > 1:
		names := []string{}
		for _, port := range holders {
			names = append(names, port.Name)
		}
		hop.detail = fmt.Sprintf("%d ports here hold %s.", len(holders), target)
		walk.stop(fmt.Sprintf("%d ports on switch %s hold %s (%s). OVN delivers by MAC address, which the walk does not know, so it does not pick one.", len(holders), logicalSwitch.Name, target, strings.Join(names, ", ")),
			"Two ports with one address on one switch is itself worth investigating.")
	case len(holders) == 1:
		hop.detail = fmt.Sprintf("Port %s holds %s.", holders[0].Name, target)
		walk.deliver(zone, logicalSwitch, holders[0], target)
	case first:
		walk.fromSourceSwitch(zone, logicalSwitch, hop, routerPorts, localnet)
	case localnet != nil:
		hop.detail = fmt.Sprintf("No logical port holds next hop %s; the switch has a localnet port.", target)
		walk.leaveByLocalnet(zone, logicalSwitch, localnet, fmt.Sprintf("Next hop %s is no logical port: the packet leaves OVN here for the physical network.", target))
	default:
		hop.detail = fmt.Sprintf("No port here holds next hop %s.", target)
		walk.stop(fmt.Sprintf("No port on switch %s in the zone of %s holds next hop %s, and the switch has no localnet port to leave by.", logicalSwitch.Name, zone.node, target),
			"The route that chose this next hop is on the router hop above. If the next hop belongs to another node, that node's router port should appear here as a remote port.")
	}
}

// fromSourceSwitch is the source switch with no port holding the
// destination: towards the switch's router, or out of OVN.
func (walk *traceWalk) fromSourceSwitch(zone *traceZone, logicalSwitch *snapshot.LogicalSwitchRow, hop *traceHop, routerPorts []*snapshot.LogicalSwitchPortRow, localnet *snapshot.LogicalSwitchPortRow) {
	destination := walk.destination
	if subnet, inside := switchSubnetHolding(zone, logicalSwitch, routerPorts, destination); inside {
		if localnet != nil {
			hop.detail = fmt.Sprintf("%s is inside this switch's subnet %s and no logical port holds it; the switch has a localnet port.", destination, subnet)
			walk.leaveByLocalnet(zone, logicalSwitch, localnet, fmt.Sprintf("%s is no logical port: on a localnet switch it may be a host on the physical network.", destination))
			return
		}
		hop.detail = fmt.Sprintf("%s is inside this switch's subnet %s, and no port here holds it.", destination, subnet)
		walk.stop(fmt.Sprintf("%s is inside the subnet %s of switch %s, but no port on that switch holds it in the zone of %s.", destination, subnet, logicalSwitch.Name, zone.node),
			"The address is unassigned, or its pod is gone. On a layer2 network a pod on another node appears here as a remote port once its own zone has it.")
		return
	}
	switch {
	case len(routerPorts) == 1:
		hop.detail = fmt.Sprintf("%s is outside this switch; traffic goes to its router port %s.", destination, routerPorts[0].Name)
		walk.deliver(zone, logicalSwitch, routerPorts[0], destination)
	case len(routerPorts) > 1:
		names := []string{}
		for _, port := range routerPorts {
			names = append(names, port.Name)
		}
		hop.detail = fmt.Sprintf("%s is outside this switch, which has %d router ports.", destination, len(routerPorts))
		walk.stop(fmt.Sprintf("Switch %s has %d router ports (%s). Which one a workload uses is its own gateway setting, which the northbound database does not record.", logicalSwitch.Name, len(routerPorts), strings.Join(names, ", ")), "")
	case localnet != nil:
		hop.detail = fmt.Sprintf("No logical port holds %s and the switch has no router; it has a localnet port.", destination)
		walk.leaveByLocalnet(zone, logicalSwitch, localnet, fmt.Sprintf("%s is no logical port: the packet leaves OVN here for the physical network.", destination))
	default:
		hop.detail = fmt.Sprintf("No port here holds %s, and the switch has no router port.", destination)
		walk.stop(fmt.Sprintf("Switch %s has no port holding %s, no router port and no localnet port: nothing on it can carry the packet further.", logicalSwitch.Name, destination), "")
	}
}

// switchSubnetHolding is the subnet of the switch that holds the address:
// its own (other_config subnet, ipv6_prefix), else that of a router port
// attached to it.
func switchSubnetHolding(zone *traceZone, logicalSwitch *snapshot.LogicalSwitchRow, routerPorts []*snapshot.LogicalSwitchPortRow, address netip.Addr) (netip.Prefix, bool) {
	for _, key := range []string{"subnet", "ipv6_prefix"} {
		for _, value := range strings.FieldsFunc(logicalSwitch.OtherConfig[key], func(r rune) bool { return r == ',' || r == ' ' }) {
			if !strings.Contains(value, "/") && key == "ipv6_prefix" {
				value += "/64"
			}
			if prefix, err := netip.ParsePrefix(value); err == nil && prefix.Masked().Contains(address) {
				return prefix.Masked(), true
			}
		}
	}
	for _, port := range routerPorts {
		routerPort := zone.lrpByName[port.Options["router-port"]]
		if routerPort == nil {
			continue
		}
		for _, prefix := range lrpPrefixes(routerPort) {
			if prefix.Masked().Contains(address) {
				return prefix.Masked(), true
			}
		}
	}
	return netip.Prefix{}, false
}

func (walk *traceWalk) leaveByLocalnet(zone *traceZone, logicalSwitch *snapshot.LogicalSwitchRow, localnet *snapshot.LogicalSwitchPortRow, detail string) {
	hop := walk.add(zone, traceHop{kind: hopLocalnetPort, name: localnet.Name, network: networkOfIDs(logicalSwitch.ExternalIDs), construct: logicalSwitch.Name, detail: detail})
	if physnet := localnet.Options["network_name"]; physnet != "" {
		hop.notes = append(hop.notes, fmt.Sprintf("Physical network name %q; the node's bridge mapping says which OVS bridge that is.", physnet))
	}
	if localnet.Tag != "" {
		hop.notes = append(hop.notes, "VLAN tag "+localnet.Tag+".")
	}
	walk.end(outcomeLeftOVN)
}

// deliver hands the packet to one port of a switch.
func (walk *traceWalk) deliver(zone *traceZone, logicalSwitch *snapshot.LogicalSwitchRow, port *snapshot.LogicalSwitchPortRow, target netip.Addr) {
	network := networkOfIDs(logicalSwitch.ExternalIDs)
	switch port.Type {
	case lspTypeRouter:
		routerPort := zone.lrpByName[port.Options["router-port"]]
		var router *snapshot.LogicalRouterRow
		if routerPort != nil {
			router = zone.routerOfPort[routerPort.UUID]
		}
		if router == nil {
			walk.add(zone, traceHop{kind: hopSwitchPort, name: port.Name, network: network, construct: logicalSwitch.Name, detail: "A router-type port."})
			walk.stop(fmt.Sprintf("Switch port %s names router port %q, which no router in the zone of %s holds.", port.Name, port.Options["router-port"], zone.node),
				"A dangling router-port option; check ovnkube-controller's log on that node.")
			return
		}
		walk.add(zone, traceHop{
			kind: hopRouterPort, name: routerPort.Name, network: networkOfIDs(router.ExternalIDs), construct: router.Name,
			detail: fmt.Sprintf("Into router %s, through switch port %s.", router.Name, port.Name),
		})
		walk.onRouter(zone, router)

	case lspTypeRemote:
		walk.add(zone, traceHop{
			kind: hopSwitchPort, name: port.Name, network: network, construct: logicalSwitch.Name,
			detail: fmt.Sprintf("A remote port: %s is on another node, reached over the tunnel to chassis %s.", target, labelOr(port.Options["requested-chassis"], "(not named)")),
		})
		other := walk.crossTo(zone, port.Options["requested-chassis"], "switch port "+port.Name)
		if other == nil {
			return
		}
		otherSwitch, otherPort := other.switchByName[logicalSwitch.Name], other.lspByName[port.Name]
		if otherSwitch == nil || otherPort == nil || other.switchOfPort[otherPort.UUID] != otherSwitch {
			walk.stop(fmt.Sprintf("The zone of %s should hold port %s on switch %s, the other end of the remote port seen from %s, and does not.", other.node, port.Name, logicalSwitch.Name, zone.node),
				"The two zones disagree. Compare their snapshot ages with list_nodes: one may be stale.")
			return
		}
		if otherPort.Type == lspTypeRemote {
			walk.stop(fmt.Sprintf("Port %s is remote in the zone of %s as well as in %s: neither zone holds it as a local port.", port.Name, other.node, zone.node), "")
			return
		}
		walk.add(other, traceHop{kind: hopSwitch, name: otherSwitch.Name, network: network, detail: fmt.Sprintf("The same switch, in the zone of %s.", other.node)})
		walk.deliver(other, otherSwitch, otherPort, target)

	default:
		hop := walk.add(zone, traceHop{kind: hopSwitchPort, name: port.Name, network: network, construct: logicalSwitch.Name})
		if target != walk.destination {
			hop.detail = fmt.Sprintf("Next hop %s is this port, which is not the destination.", target)
			if strings.HasPrefix(port.Name, "k8s-") {
				hop.detail = fmt.Sprintf("Next hop %s is this node's management port: the packet is handed to the host's own network stack.", target)
			}
			hop.notes = append(hop.notes, "What the holder of this port does with the packet is outside the northbound database.")
			walk.end(outcomeLeftOVN)
			return
		}
		hop.acls = zone.aclsOnPort(port, "to-lport")
		if port.Up != nil && !*port.Up {
			hop.detail = "Destination port. ovn-northd reports it up=false."
			walk.stop(fmt.Sprintf("Destination port %s reports up=false: it is not bound to a chassis, so nothing is delivered to it.", port.Name),
				"Check that the pod is running on "+zone.node+" and that ovn-controller there has claimed the port.")
			return
		}
		if port.Enabled != nil && !*port.Enabled {
			hop.detail = "Destination port, administratively disabled."
			walk.stop(fmt.Sprintf("Destination port %s is administratively disabled (enabled=false).", port.Name), "")
			return
		}
		if len(walk.destinationPorts) > 0 && !slices.Contains(walk.destinationPorts, zone.node+"/"+port.Name) {
			hop.detail = fmt.Sprintf("This port holds %s, and is not the destination.", target)
			walk.stop(fmt.Sprintf("On switch %s in the zone of %s, %s is delivered to port %s, not to the destination that was asked for (%s). More than one port holds the address, and from this source the packet reaches this one.", logicalSwitch.Name, zone.node, target, port.Name, strings.Join(walk.destinationPorts, ", ")),
				"Some addresses repeat on every node (a network's management port) and are only reachable on their own node.")
			return
		}
		hop.detail = fmt.Sprintf("Destination port, holding %s.", target)
		walk.end(outcomeReached)
	}
}

// crossTo names the zone of the node a chassis is, adding the crossing hop.
// Nil, with the walk stopped, when the collector holds no such zone.
func (walk *traceWalk) crossTo(from *traceZone, chassis, what string) *traceZone {
	other := walk.world.byChassis[chassis]
	if chassis == "" || other == nil {
		known := make([]string, 0, len(walk.world.zones))
		for _, zone := range walk.world.zones {
			known = append(known, zone.node)
		}
		walk.stop(fmt.Sprintf("The path continues on another node (%s is on chassis %s), and none of the %d zone snapshots the collector holds is that chassis's.", what, labelOr(chassis, "(not named)"), len(known)),
			"Zones held: "+listNames(known)+". Call list_nodes: a node missing there, or named by a ZONE_COLLECTION_FAILED warning, is one the walk cannot enter.")
		return nil
	}
	if other == from {
		walk.stop(fmt.Sprintf("%s is marked as on chassis %s, which is this same node (%s): the row should be local here.", what, chassis, from.node), "")
		return nil
	}
	walk.add(other, traceHop{kind: hopZoneCrossing, name: other.node, detail: fmt.Sprintf("From the zone of %s into the zone of %s (chassis %s), over the tunnel between the nodes.", from.node, other.node, chassis)})
	return other
}

// onRouter is one logical router: reached, or a route out.
func (walk *traceWalk) onRouter(zone *traceZone, router *snapshot.LogicalRouterRow) {
	if walk.tooLong() {
		return
	}
	network := networkOfIDs(router.ExternalIDs)
	hop := walk.add(zone, traceHop{kind: hopRouter, name: router.Name, network: network})
	visit := zone.node + "\x00" + router.Name + "\x00" + walk.destination.String()
	if walk.visited[visit] {
		hop.detail = "Already visited for this destination."
		walk.stop(fmt.Sprintf("The walk came back to router %s in the zone of %s for the same destination: the routes form a loop.", router.Name, zone.node),
			"Read the route chosen at each router hop above to find where the path turns back.")
		return
	}
	walk.visited[visit] = true
	if len(router.PolicyUUIDs) > 0 {
		hop.notes = append(hop.notes, fmt.Sprintf("This router has %d Logical_Router_Policy rows, which the collector does not collect. A reroute policy is applied after the route below is chosen and can override it; ovn-kubernetes uses them for traffic to node addresses, egress IP and egress services.", len(router.PolicyUUIDs)))
	}
	if router.Enabled != nil && !*router.Enabled {
		hop.detail = "Administratively disabled."
		walk.stop(fmt.Sprintf("Router %s is administratively disabled (enabled=false) and forwards nothing.", router.Name), "")
		return
	}

	ports := []*snapshot.LogicalRouterPortRow{}
	for _, uuid := range router.PortUUIDs {
		if port := zone.lrpByUUID[uuid]; port != nil {
			ports = append(ports, port)
		}
	}
	for _, port := range ports {
		if lrpHolds(port, walk.destination) {
			hop.detail = fmt.Sprintf("%s is this router's own address, on port %s.", walk.destination, port.Name)
			walk.end(outcomeReached)
			return
		}
	}
	if walk.meetsLoadBalancer(zone, hop, router.LoadBalancerUUIDs, router.LoadBalancerGroupUUIDs, "router "+router.Name) {
		return
	}
	if !walk.applyNAT(zone, router, hop) {
		return
	}

	route, stop := chooseRoute(zone, router, ports, walk.source, walk.destination)
	hop.route = route
	if stop != nil {
		hop.detail = "No usable route."
		walk.result.outcome, walk.result.stop = outcomeStopped, stop
		return
	}
	nexthop, _ := netip.ParseAddr(route.nexthop)
	hop.detail = fmt.Sprintf("Route %s (%s) via %s, out of port %s.", route.prefix, route.kind, route.nexthop, route.outputPort)
	walk.leaveRouter(zone, router, zone.lrpByName[route.outputPort], nexthop.Unmap())
}

// leaveRouter follows a router's output port to what is on its other side.
func (walk *traceWalk) leaveRouter(zone *traceZone, router *snapshot.LogicalRouterRow, out *snapshot.LogicalRouterPortRow, nexthop netip.Addr) {
	network := networkOfIDs(router.ExternalIDs)
	hop := walk.add(zone, traceHop{kind: hopRouterPort, name: out.Name, network: network, construct: router.Name})
	if out.Enabled != nil && !*out.Enabled {
		hop.detail = "Administratively disabled."
		walk.stop(fmt.Sprintf("Router port %s is administratively disabled (enabled=false).", out.Name), "")
		return
	}
	if out.Peer != "" {
		peer := zone.lrpByName[out.Peer]
		var peerRouter *snapshot.LogicalRouterRow
		if peer != nil {
			peerRouter = zone.routerOfPort[peer.UUID]
		}
		if peerRouter == nil {
			hop.detail = fmt.Sprintf("Peer %s is not in this zone.", out.Peer)
			walk.stop(fmt.Sprintf("Router port %s names peer %s, which no router in the zone of %s holds.", out.Name, out.Peer, zone.node), "")
			return
		}
		hop.detail = fmt.Sprintf("Out of router %s to its peer port %s on router %s.", router.Name, peer.Name, peerRouter.Name)
		walk.onRouter(zone, peerRouter)
		return
	}
	if port := zone.lspOfLRP[out.Name]; port != nil {
		logicalSwitch := zone.switchOfPort[port.UUID]
		if logicalSwitch == nil {
			walk.stop(fmt.Sprintf("Switch port %s, the other side of router port %s, is on no switch in the zone of %s.", port.Name, out.Name, zone.node), "")
			return
		}
		hop.detail = fmt.Sprintf("Out of router %s onto switch %s, towards %s.", router.Name, logicalSwitch.Name, nexthop)
		walk.onSwitch(zone, logicalSwitch, nexthop, false)
		return
	}
	if chassis := out.Options["requested-chassis"]; chassis != "" {
		hop.detail = fmt.Sprintf("This port has no peer here: it is the router's port for another node, on chassis %s.", chassis)
		other := walk.crossTo(zone, chassis, "router port "+out.Name)
		if other == nil {
			return
		}
		otherRouter, otherPort := other.routerByName[router.Name], other.lrpByName[out.Name]
		if otherRouter == nil || otherPort == nil || other.routerOfPort[otherPort.UUID] != otherRouter {
			walk.stop(fmt.Sprintf("The zone of %s should hold port %s on router %s, and does not.", other.node, out.Name, router.Name),
				"The two zones disagree. Compare their snapshot ages with list_nodes: one may be stale.")
			return
		}
		if otherPort.Peer == "" && other.lspOfLRP[otherPort.Name] == nil {
			walk.stop(fmt.Sprintf("Router port %s has nothing on its other side in the zone of %s either.", out.Name, other.node), "")
			return
		}
		walk.leaveRouter(other, otherRouter, otherPort, nexthop)
		return
	}
	hop.detail = "Nothing is attached to this port."
	walk.stop(fmt.Sprintf("Router port %s on %s has no peer router port and no switch port naming it in the zone of %s.", out.Name, router.Name, zone.node), "")
}

// Route kinds, in the order ovn-northd prefers them at one prefix length.
const (
	routeSourceStatic = iota
	routeDestinationStatic
	routeConnected
)

type routeCandidate struct {
	kind    int
	prefix  netip.Prefix
	nexthop string
	output  *snapshot.LogicalRouterPortRow
	row     *snapshot.StaticRouteRow
}

func (candidate routeCandidate) priority() int { return candidate.prefix.Bits()*3 + candidate.kind }

func (candidate routeCandidate) describe() string {
	switch candidate.kind {
	case routeConnected:
		return fmt.Sprintf("%s connected on %s", candidate.prefix, candidate.output.Name)
	case routeSourceStatic:
		return fmt.Sprintf("%s (src-ip) via %s", candidate.prefix, candidate.nexthop)
	}
	return fmt.Sprintf("%s via %s", candidate.prefix, candidate.nexthop)
}

// chooseRoute picks the router's route for the packet, or says why it
// cannot.
func chooseRoute(zone *traceZone, router *snapshot.LogicalRouterRow, ports []*snapshot.LogicalRouterPortRow, source, destination netip.Addr) (*traceRoute, *traceStop) {
	candidates := []routeCandidate{}
	for _, port := range ports {
		for _, prefix := range lrpPrefixes(port) {
			if prefix.Masked().Contains(destination) {
				candidates = append(candidates, routeCandidate{kind: routeConnected, prefix: prefix.Masked(), nexthop: destination.String(), output: port})
			}
		}
	}
	otherTables := 0
	for _, uuid := range router.StaticRouteUUIDs {
		row := zone.routeByUUID[uuid]
		if row == nil {
			continue
		}
		prefix, ok := parseRoutePrefix(row.IPPrefix)
		if !ok {
			continue
		}
		kind, matched := routeDestinationStatic, destination
		if row.Policy == "src-ip" {
			kind, matched = routeSourceStatic, source
		}
		if !prefix.Contains(matched) {
			continue
		}
		if row.RouteTable != "" {
			otherTables++
			continue
		}
		candidates = append(candidates, routeCandidate{kind: kind, prefix: prefix, nexthop: row.Nexthop, row: row})
	}
	if len(candidates) == 0 {
		reason := fmt.Sprintf("Router %s in the zone of %s has no route for %s: no connected network holds it, and no static route matches it or (src-ip) the source %s.", router.Name, zone.node, destination, source)
		if otherTables > 0 {
			reason += fmt.Sprintf(" %d matching routes are in named route tables, which the walk does not follow.", otherTables)
		}
		return nil, &traceStop{reason: reason, tryNext: "If the destination is outside the cluster, a default route on the node's gateway router is what normally carries it."}
	}
	slices.SortStableFunc(candidates, func(a, b routeCandidate) int { return cmp.Compare(b.priority(), a.priority()) })

	best := []routeCandidate{candidates[0]}
	for _, candidate := range candidates[1:] {
		if candidate.priority() != candidates[0].priority() {
			break
		}
		same := slices.ContainsFunc(best, func(kept routeCandidate) bool {
			return kept.nexthop == candidate.nexthop && kept.output == candidate.output && outputPortOf(kept) == outputPortOf(candidate)
		})
		if !same {
			best = append(best, candidate)
		}
	}
	chosen := best[0]
	route := &traceRoute{kind: "static", prefix: chosen.prefix.String(), nexthop: chosen.nexthop, policy: "dst-ip", matchedOn: "destination " + destination.String()}
	switch chosen.kind {
	case routeConnected:
		route.kind, route.policy = "connected", ""
	case routeSourceStatic:
		route.policy, route.matchedOn = "src-ip", "source "+source.String()
	}
	losers := []routeCandidate{}
	for _, candidate := range candidates {
		if candidate.priority() < chosen.priority() {
			losers = append(losers, candidate)
		}
	}
	for index, rival := range losers {
		if index == traceMaxRouteRivals {
			route.moreRivals = len(losers) - index
			break
		}
		route.rivals = append(route.rivals, rival.describe())
	}

	if len(best) > 1 {
		described := []string{}
		for _, candidate := range best {
			described = append(described, candidate.describe())
		}
		route.rivals = append(described[1:], route.rivals...)
		return route, &traceStop{
			reason:  fmt.Sprintf("Router %s has %d equally good routes for this packet (%s). OVN spreads traffic over them by hashing each connection; the walk does not guess which one a packet takes.", router.Name, len(best), strings.Join(described, "; ")),
			tryNext: "Each next hop is a separate path. Check each one's router or gateway on its own.",
		}
	}
	if chosen.kind != routeConnected {
		if chosen.nexthop == "discard" {
			return route, &traceStop{reason: fmt.Sprintf("Router %s drops this packet: its best route, %s, is a discard route.", router.Name, chosen.prefix)}
		}
		nexthop, err := netip.ParseAddr(chosen.nexthop)
		if err != nil {
			return route, &traceStop{reason: fmt.Sprintf("Router %s chose route %s, whose nexthop %q is not an address.", router.Name, chosen.prefix, chosen.nexthop)}
		}
		if chosen.row.OutputPort != "" {
			chosen.output = zone.lrpByName[chosen.row.OutputPort]
			if chosen.output == nil || zone.routerOfPort[chosen.output.UUID] != router {
				return route, &traceStop{reason: fmt.Sprintf("Router %s chose route %s, whose output_port %s is not one of its ports in the zone of %s.", router.Name, chosen.prefix, chosen.row.OutputPort, zone.node)}
			}
		} else {
			for _, port := range ports {
				if slices.ContainsFunc(lrpPrefixes(port), func(prefix netip.Prefix) bool { return prefix.Masked().Contains(nexthop.Unmap()) }) {
					chosen.output = port
					break
				}
			}
			if chosen.output == nil {
				return route, &traceStop{
					reason:  fmt.Sprintf("Router %s chose route %s via %s, but none of its ports is on a network holding %s, so OVN cannot resolve where to send it.", router.Name, chosen.prefix, nexthop, nexthop),
					tryNext: "A route whose nexthop no port can reach is not installed by ovn-northd; look for the port that used to hold that network.",
				}
			}
		}
	}
	route.outputPort = chosen.output.Name
	return route, nil
}

func outputPortOf(candidate routeCandidate) string {
	if candidate.row != nil {
		return candidate.row.OutputPort
	}
	return ""
}

// applyNAT reports the router's NAT rows that cover the packet. An
// unconditional DNAT on the destination is followed; a conditional one stops
// the walk (false).
func (walk *traceWalk) applyNAT(zone *traceZone, router *snapshot.LogicalRouterRow, hop *traceHop) bool {
	record := func(nat *snapshot.NATRow, effect string) {
		if len(hop.nats) == traceMaxNATs {
			hop.moreNATs++
			return
		}
		hop.nats = append(hop.nats, traceNAT{uuid: nat.UUID, natType: nat.Type, logicalIP: nat.LogicalIP, externalIP: nat.ExternalIP, match: nat.Match, effect: effect})
	}
	for _, uuid := range router.NATUUIDs {
		nat := zone.natByUUID[uuid]
		if nat == nil {
			continue
		}
		if nat.Type == "dnat" || nat.Type == "dnat_and_snat" {
			if external, err := netip.ParseAddr(nat.ExternalIP); err == nil && external.Unmap() == walk.destination {
				logical, err := netip.ParseAddr(nat.LogicalIP)
				switch {
				case nat.Match != "":
					record(nat, "Destination NAT with a match the walk does not evaluate.")
					hop.detail = "A conditional destination NAT covers the destination."
					walk.stop(fmt.Sprintf("Router %s has a destination NAT from %s to %s that applies only when its match holds (%s). The walk does not evaluate matches, so it cannot say which address the packet continues to.", router.Name, nat.ExternalIP, nat.LogicalIP, nat.Match),
						"Trace to "+nat.LogicalIP+" for the path when the NAT applies.")
					return false
				case err != nil:
					record(nat, "Destination NAT to something that is not one address.")
					walk.stop(fmt.Sprintf("Router %s has a destination NAT from %s to %q, which is not a single address the walk can follow.", router.Name, nat.ExternalIP, nat.LogicalIP), "")
					return false
				}
				record(nat, fmt.Sprintf("Destination rewritten from %s to %s; the walk continues to %s.", nat.ExternalIP, nat.LogicalIP, nat.LogicalIP))
				walk.destination = logical.Unmap()
			}
		}
		if nat.Type == "snat" || nat.Type == "dnat_and_snat" {
			if logical, ok := parseRoutePrefix(nat.LogicalIP); ok && logical.Contains(walk.source) {
				effect := fmt.Sprintf("Source %s leaves this router as %s.", walk.source, nat.ExternalIP)
				if nat.Match != "" {
					effect = fmt.Sprintf("Source %s leaves this router as %s only when the row's match holds, which the walk does not evaluate.", walk.source, nat.ExternalIP)
				}
				record(nat, effect+" The walk keeps the original source for later route choices.")
			}
		}
	}
	return true
}

// meetsLoadBalancer reports the load balancers attached here whose VIP is
// the destination, and ends the walk when there is one: the datapath picks
// a backend and the walk does not.
func (walk *traceWalk) meetsLoadBalancer(zone *traceZone, hop *traceHop, lbUUIDs, groupUUIDs []string, where string) bool {
	uuids := slices.Clone(lbUUIDs)
	for _, groupUUID := range groupUUIDs {
		if group := zone.lbGroupByUUID[groupUUID]; group != nil {
			uuids = append(uuids, group.LoadBalancerUUIDs...)
		}
	}
	seen := map[string]bool{}
	met := []traceLB{}
	for _, uuid := range uuids {
		lb := zone.lbByUUID[uuid]
		if lb == nil || seen[uuid] {
			continue
		}
		seen[uuid] = true
		for _, key := range vipKeysFor(lb, walk.destination) {
			backends := []string{}
			for _, backend := range strings.Split(lb.VIPs[key], ",") {
				if backend = strings.TrimSpace(backend); backend != "" {
					backends = append(backends, backend)
				}
			}
			met = append(met, traceLB{name: lb.Name, protocol: labelOr(lb.Protocol, "tcp"), vip: key, owner: lb.ExternalIDs["k8s.ovn.org/owner"], backends: backends})
		}
	}
	if len(met) == 0 {
		return false
	}
	sort.Slice(met, func(i, j int) bool {
		return cmp.Or(strings.Compare(met[i].name, met[j].name), strings.Compare(met[i].vip, met[j].vip)) < 0
	})
	hop.lbs = met[:min(len(met), traceMaxLoadBalancers)]
	hop.moreLBs = len(met) - len(hop.lbs)
	hop.detail = fmt.Sprintf("%s is a load balancer VIP here.", walk.destination)
	walk.result.outcome = outcomeLoadBalancer
	walk.result.stop = &traceStop{
		reason:  fmt.Sprintf("%s is a load balancer VIP on %s in the zone of %s. OVN rewrites the destination to one of the backends listed on this hop, chosen per connection; the walk does not pick one.", walk.destination, where, zone.node),
		tryNext: "Call trace_path again with a backend's address as the destination. A VIP with no backends has no endpoints: the Service selects no ready pod.",
	}
	return true
}

// aclsOnPort is the ACLs that apply to a switch port in one direction,
// through its port groups and its switch, in evaluation order. collected is
// false when the zone's snapshot carries no policy section.
func (zone *traceZone) aclsOnPort(port *snapshot.LogicalSwitchPortRow, direction string) *traceACLs {
	out := &traceACLs{direction: direction}
	if zone.db.ACLs == nil || zone.db.PortGroups == nil {
		return out
	}
	out.collected = true
	seen := map[string]bool{}
	add := func(uuids []string) {
		for _, uuid := range uuids {
			if acl := zone.aclByUUID[uuid]; acl != nil && !seen[uuid] && acl.Direction == direction {
				seen[uuid] = true
				out.rows = append(out.rows, acl)
			}
		}
	}
	for _, group := range zone.groupsOfPort[port.UUID] {
		add(group.ACLUUIDs)
	}
	if logicalSwitch := zone.switchOfPort[port.UUID]; logicalSwitch != nil {
		add(logicalSwitch.ACLUUIDs)
	}
	slices.SortFunc(out.rows, func(a, b *snapshot.ACLRow) int { return compareACLRows(*a, *b) })
	return out
}
