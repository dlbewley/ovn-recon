package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// traceMaxCandidates caps the owners an ambiguous endpoint lists.
const traceMaxCandidates = 20

// TracePathInput is trace_path's arguments.
type TracePathInput struct {
	Source          string `json:"source" jsonschema:"Where the packet starts: an IP address, or a pod as namespace/name. It must resolve to a workload's logical switch port in a zone the collector holds"`
	Destination     string `json:"destination" jsonschema:"Where it is going: an IP address (a pod, a router address, a Service VIP, or anything outside the cluster), or a pod as namespace/name"`
	Network         string `json:"network,omitempty" jsonschema:"Keep only endpoint owners on this network, by OVN network name (default, or a user-defined network's such as cluster_udn_tenant-a). Use it when the answer is ambiguous because subnets overlap"`
	SourceNode      string `json:"source_node,omitempty" jsonschema:"Keep only source owners in this node's zone. Use it when the same address is held on several nodes"`
	DestinationNode string `json:"destination_node,omitempty" jsonschema:"Keep only destination owners in this node's zone"`
	ResponseFormat  string `json:"response_format,omitempty" jsonschema:"concise (default): per hop its node, kind, name, one sentence, the route chosen, and counts of ACLs and NAT rows. detailed: adds the ACL rows in evaluation order (first 10), the routes that matched and lost, NAT row matches and endpoint addresses"`
}

// TracePathOutput is trace_path's answer.
type TracePathOutput struct {
	Outcome     string        `json:"outcome" jsonschema:"reached: a logical path to the destination exists. left-ovn: the path leaves the logical network (a localnet port, or a node's management port). load-balancer: the destination is a Service VIP on the path; backends are listed and none is picked. stopped: the walk could not continue; see stoppedAt. ambiguous: an endpoint has several owners; see its candidates"`
	Summary     string        `json:"summary" jsonschema:"The answer in one or two sentences"`
	Source      TraceEndpoint `json:"source" jsonschema:"What the source resolved to"`
	Destination TraceEndpoint `json:"destination" jsonschema:"What the destination resolved to"`
	Hops        []TraceHop    `json:"hops" jsonschema:"The rows the packet is handed to, in order. Empty when the walk could not start"`
	StoppedAt   *TraceStop    `json:"stoppedAt,omitempty" jsonschema:"Present unless the outcome is reached or left-ovn: the first point the walk could not continue past, and why"`
	ZonesHeld   int           `json:"zonesHeld" jsonschema:"Zone snapshots the collector holds and the walk could read. Compare with list_nodes: a path through a node not held stops at the crossing"`
	Degraded    []string      `json:"degradedZones,omitempty" jsonschema:"Zones on the path whose snapshot is a fallback or stale copy rather than the node's live database, with the warning code. Hops in them may not be true now"`
	NotModelled []string      `json:"notModelled" jsonschema:"What this walk does not see. It applies to every answer, reached included; say so when reporting one"`
	More        string        `json:"more,omitempty" jsonschema:"How to get what this answer left out"`
}

// TraceEndpoint is one end of the trace.
type TraceEndpoint struct {
	Input      string       `json:"input" jsonschema:"The argument as given"`
	Address    string       `json:"address,omitempty" jsonschema:"The address the walk used for this end"`
	Resolved   *TraceOwner  `json:"resolved,omitempty" jsonschema:"The one row that holds it. Absent when nothing holds it, or several do"`
	Candidates []TraceOwner `json:"candidates,omitempty" jsonschema:"Present when several rows hold it: every owner, none picked. User-defined network subnets may overlap, and some addresses repeat on every node"`
	ServiceVIP []string     `json:"loadBalancers,omitempty" jsonschema:"Load balancers with a VIP on this address, by name: it is a Service address, not a workload's"`
	Note       string       `json:"note,omitempty" jsonschema:"What to know about this end"`
}

// TraceOwner is a row that holds an endpoint's address.
type TraceOwner struct {
	Kind        string   `json:"kind" jsonschema:"switch-port (a workload's port), router-port (a router's own address), or remote-switch-port (a port on a node whose zone the collector does not hold)"`
	Node        string   `json:"node" jsonschema:"Node whose zone holds the row. A router port present in several zones names the first; see nodes"`
	Nodes       []string `json:"nodes,omitempty" jsonschema:"Every zone holding a router port of this name, when more than one"`
	Network     string   `json:"network" jsonschema:"OVN network name: default, or a user-defined network's"`
	Port        string   `json:"port" jsonschema:"Port name"`
	Construct   string   `json:"construct" jsonschema:"The logical switch or router the port is on"`
	Addresses   []string `json:"addresses,omitempty" jsonschema:"The port's addresses (detailed only)"`
	ConsoleLink string   `json:"consoleLink,omitempty" jsonschema:"OVN Recon's page for the switch or router"`
}

// TraceHop is one row on the path.
type TraceHop struct {
	Step          int                 `json:"step" jsonschema:"Position on the path, from 1"`
	Node          string              `json:"node" jsonschema:"Node whose zone (northbound database) the row was read from"`
	Kind          string              `json:"kind" jsonschema:"switch-port, switch, router-port, router, localnet-port (where the path leaves OVN for the physical network), or zone-crossing (the path continues in another node's database)"`
	Name          string              `json:"name" jsonschema:"The row's name; for a zone-crossing, the node entered"`
	Network       string              `json:"network,omitempty" jsonschema:"OVN network the row belongs to"`
	On            string              `json:"on,omitempty" jsonschema:"For a port: the switch or router it is on"`
	Detail        string              `json:"detail" jsonschema:"What happens at this hop, in a sentence"`
	Route         *TraceRoute         `json:"route,omitempty" jsonschema:"On a router: the route chosen"`
	NAT           []TraceNAT          `json:"nat,omitempty" jsonschema:"On a router: NAT rows that cover the packet. Reported, and only an unconditional destination NAT is followed"`
	ACLs          *TraceACLs          `json:"acls,omitempty" jsonschema:"On the source and destination ports: the ACLs that apply to the port in the packet's direction. Listed, never evaluated"`
	LoadBalancers []TraceLoadBalancer `json:"loadBalancers,omitempty" jsonschema:"Load balancers attached here whose VIP is the destination"`
	Notes         []string            `json:"notes,omitempty" jsonschema:"Cautions about this hop"`
	ConsoleLink   string              `json:"consoleLink,omitempty" jsonschema:"OVN Recon's page for this switch or router (or the one the port is on)"`
}

// TraceRoute is the route a router chose.
type TraceRoute struct {
	Kind         string   `json:"kind" jsonschema:"connected (a network on one of the router's ports) or static"`
	Prefix       string   `json:"prefix" jsonschema:"The route's prefix"`
	Nexthop      string   `json:"nexthop" jsonschema:"Next hop address; the destination itself for a connected route"`
	Policy       string   `json:"policy,omitempty" jsonschema:"dst-ip or src-ip, for a static route"`
	MatchedOn    string   `json:"matchedOn" jsonschema:"Which address of the packet the prefix matched"`
	OutputPort   string   `json:"outputPort,omitempty" jsonschema:"The router port the packet leaves by"`
	OtherMatches int      `json:"otherMatches" jsonschema:"Routes that also matched and lost to a longer prefix or a preferred kind"`
	Rivals       []string `json:"rivals,omitempty" jsonschema:"Those routes, best first, up to 5 (detailed only; all equal-cost routes when the walk stopped on them)"`
}

// TraceNAT is a NAT row covering the packet.
type TraceNAT struct {
	Type       string `json:"type" jsonschema:"snat, dnat or dnat_and_snat"`
	LogicalIP  string `json:"logicalIp" jsonschema:"The inside address or subnet"`
	ExternalIP string `json:"externalIp" jsonschema:"The outside address"`
	Effect     string `json:"effect" jsonschema:"What the row does to this packet, and whether that depends on a match the walk does not evaluate"`
	Match      string `json:"match,omitempty" jsonschema:"The row's match expression, when it has one (detailed only)"`
	UUID       string `json:"uuid,omitempty" jsonschema:"NAT row uuid (detailed only)"`
}

// TraceACLs is the ACLs applying to a port in one direction.
type TraceACLs struct {
	Collected bool       `json:"collected" jsonschema:"false when this zone's snapshot has no policy section: the ACLs are unknown, not absent"`
	Direction string     `json:"direction" jsonschema:"from-lport (leaving the workload: egress policy) or to-lport (towards it: ingress policy)"`
	Count     int        `json:"count" jsonschema:"ACLs that apply to the port in this direction, through its port groups and its switch"`
	Summary   string     `json:"summary" jsonschema:"Count by action. The walk does not evaluate their matches, so it cannot say whether this packet is allowed"`
	Rules     []TraceACL `json:"rules,omitempty" jsonschema:"The first 10 in evaluation order: lower tier first, then higher priority (detailed only)"`
}

// TraceACL is one ACL row.
type TraceACL struct {
	Tier     int    `json:"tier" jsonschema:"Evaluated before priority; tier 0 first"`
	Priority int    `json:"priority" jsonschema:"Higher is evaluated first within a tier"`
	Action   string `json:"action" jsonschema:"allow, allow-related, allow-stateless, drop, reject or pass"`
	Match    string `json:"match" jsonschema:"The match expression as stored; @name is a port group, $name an address set"`
	Name     string `json:"name,omitempty" jsonschema:"ACL name, when set"`
	Owner    string `json:"owner,omitempty" jsonschema:"The owner ovn-kubernetes recorded: type and name, for example NetworkPolicy ns:policy"`
}

// TraceLoadBalancer is a load balancer whose VIP is the destination.
type TraceLoadBalancer struct {
	Name         string   `json:"name" jsonschema:"Load_Balancer name"`
	Service      string   `json:"service,omitempty" jsonschema:"The owning Service as namespace/name, when recorded"`
	Protocol     string   `json:"protocol" jsonschema:"tcp, udp or sctp"`
	VIP          string   `json:"vip" jsonschema:"The VIP and port"`
	BackendCount int      `json:"backendCount" jsonschema:"Backends behind this VIP; 0 means the Service has no ready endpoint"`
	Backends     []string `json:"backends" jsonschema:"Backend address:port, the first 10"`
}

// TraceStop is where a walk ended and why.
type TraceStop struct {
	AfterStep int    `json:"afterStep" jsonschema:"The last hop the walk made; 0 when it could not start"`
	Reason    string `json:"reason" jsonschema:"Why the walk cannot continue"`
	TryNext   string `json:"tryNext,omitempty" jsonschema:"What to check or call next"`
}

// traceNotModelled is said with every answer.
var traceNotModelled = []string{
	"Northbound rows only. Southbound and datapath state is not read: whether a port is really bound, tunnels between nodes, conntrack, MAC bindings and the OpenFlow that ovn-controller installed.",
	"ACL and NAT match expressions are listed, never evaluated. 'reached' means a logical path exists, not that policy allows this packet.",
	"Logical_Router_Policy rows are not collected. A reroute policy can override the route shown at a router hop; a hop on a router that has policies says so.",
	"Load balancer backend choice, hairpin and the return path are not walked. Trace the reverse direction separately.",
	"Route choice follows ovn-northd's order (longest prefix; then connected, dst-ip static, src-ip static). Named route tables, BFD state and ECMP hashing are not followed.",
	"Nothing past a localnet port or a node's management port: the physical network and the host's own routing are outside OVN.",
}

const tracePathDescription = `Walk the OVN logical network from one endpoint to another and return the ordered hops: source port, logical switch, router port, logical router with the route it chooses, and so on to the destination, across node zones. Use it to answer "can A reach B, and by what path" or "where does traffic from A to B go wrong".

source and destination are each an IP address or a pod as namespace/name. The source must be a workload (a pod, a VM, or a node's management port) in a zone the collector holds.

outcome is one of:
- reached: a logical path to the destination exists.
- left-ovn: the path leaves OVN at a localnet port or a node's management port; the last hop says where. Normal for a destination outside the cluster.
- load-balancer: the destination is a Service VIP; the hop lists its backends. Call again with a backend address.
- stopped: stoppedAt gives the first point the walk cannot continue past and why (no route, no port holds the next hop, a port that is down, equal-cost routes, a node whose zone the collector does not hold).
- ambiguous: an endpoint is held by more than one row, on different networks or nodes. The candidates are returned and none is picked, because user-defined network subnets may overlap. Call again with network, source_node or destination_node.

Along the way it reports, without evaluating them: the ACLs that apply to the source port (egress) and destination port (ingress), NAT rows on a router that cover the packet, and load balancers on the path.

Next steps: explain_policy with either pod for the ACL rows on its port and who owns each; get_service for a load balancer the path meets; find to see what an address on the path is.

Limits, repeated in notModelled: this reads the northbound database only. It cannot see datapath or southbound state, does not evaluate ACL matches, and does not see logical router policies, so "reached" is a path that exists in configuration, not proof that packets flow. A stop is reported honestly rather than guessed past. Read-only.`

func registerTracePath(server *sdk.Server, d deps) {
	addTool(server, &sdk.Tool{
		Name:        "trace_path",
		Title:       "Trace a path through the logical network",
		Description: tracePathDescription,
	}, func(ctx context.Context, _ *sdk.CallToolRequest, input TracePathInput) (*sdk.CallToolResult, TracePathOutput, error) {
		output, err := tracePath(ctx, d, input)
		return nil, output, err
	})
}

// traceEnd is one endpoint while it is being resolved.
type traceEnd struct {
	role    string // "source" or "destination"
	input   string
	pod     bool
	address netip.Addr // set for an IP input
	owners  []traceOwner
	vips    []string
}

func tracePath(ctx context.Context, d deps, input TracePathInput) (TracePathOutput, error) {
	detailed, err := parseFormat(input.ResponseFormat)
	if err != nil {
		return TracePathOutput{}, err
	}
	source, err := parseTraceEnd("source", input.Source)
	if err != nil {
		return TracePathOutput{}, err
	}
	destination, err := parseTraceEnd("destination", input.Destination)
	if err != nil {
		return TracePathOutput{}, err
	}

	_, snapshots, err := d.source.Status(ctx)
	if errors.Is(err, ErrNodesUnknown) {
		return TracePathOutput{}, errors.New("the collector has no list of nodes, so it cannot read the zones a path crosses. trace_path needs a collector that lists the cluster's nodes")
	}
	if err != nil {
		return TracePathOutput{}, fmt.Errorf("the collector could not read the cluster's zones (%v). This is usually brief; retry in a few seconds, and call list_nodes if it lasts", err)
	}
	world := newTraceWorld(snapshots)
	if len(world.zones) == 0 {
		return TracePathOutput{}, errors.New("the collector holds no zone snapshot with a database, so there is nothing to walk. Call list_nodes to see its state")
	}
	held := make([]string, 0, len(world.zones))
	for _, zone := range world.zones {
		held = append(held, zone.node)
	}
	for argument, node := range map[string]string{"source_node": input.SourceNode, "destination_node": input.DestinationNode} {
		if node = strings.TrimSpace(node); node != "" && world.byNode[node] == nil {
			return TracePathOutput{}, fmt.Errorf("%s %q is not a node the collector holds a zone for. Zones held: %s. Call list_nodes for the full list", argument, node, listNames(held))
		}
	}

	network := strings.TrimSpace(input.Network)
	if err := source.resolve(world, network, strings.TrimSpace(input.SourceNode), held); err != nil {
		return TracePathOutput{}, err
	}
	if err := destination.resolve(world, network, strings.TrimSpace(input.DestinationNode), held); err != nil {
		return TracePathOutput{}, err
	}

	output := TracePathOutput{
		Source:      source.output(detailed, d.links),
		Destination: destination.output(detailed, d.links),
		Hops:        []TraceHop{},
		ZonesHeld:   len(world.zones),
		NotModelled: traceNotModelled,
	}
	if !detailed {
		output.More = "Call again with response_format=detailed for the ACL rows on each end, the routes that lost at each router, and NAT matches."
	}
	narrow := "Call again with network (the OVN network name), or with source_node or destination_node, to choose one."

	// The source has to be one workload port in a zone held.
	switch {
	case len(source.owners) == 0:
		output.Outcome = outcomeStopped
		reason := fmt.Sprintf("No logical switch port in the %d zones the collector holds has the source %s.", len(world.zones), source.input)
		if len(source.vips) > 0 {
			reason = fmt.Sprintf("The source %s is a load balancer VIP, not a workload: a walk starts at the port a packet is sent from.", source.input)
		}
		output.StoppedAt = &TraceStop{Reason: reason, TryNext: "Give a pod (namespace/name) or the address of a pod, VM or management port. Zones held: " + listNames(held) + "; a workload on any other node cannot be a source."}
	case len(source.owners) > 1:
		output.Outcome = outcomeAmbiguous
		output.StoppedAt = &TraceStop{Reason: fmt.Sprintf("The source %s is held by %d rows; the walk does not pick one.", source.input, len(source.owners)), TryNext: narrow}
	case source.owners[0].kind != ownerPort:
		output.Outcome = outcomeStopped
		reason := fmt.Sprintf("The source %s is router port %s on %s. A walk starts at a workload's switch port, not at a router.", source.input, source.owners[0].port, source.owners[0].construct)
		if source.owners[0].kind == ownerRemotePort {
			reason = fmt.Sprintf("The source %s is port %s, which is on a node whose zone the collector does not hold (chassis %s); only other nodes' remote view of it was found.", source.input, source.owners[0].port, labelOr(source.owners[0].chassis, "not named"))
		}
		output.StoppedAt = &TraceStop{Reason: reason, TryNext: "Zones held: " + listNames(held) + ". Call list_nodes to see why a node's zone is missing."}
	case len(destination.owners) > 1:
		output.Outcome = outcomeAmbiguous
		output.StoppedAt = &TraceStop{Reason: fmt.Sprintf("The destination %s is held by %d rows; the walk does not pick one.", destination.input, len(destination.owners)), TryNext: narrow}
	}
	if output.Outcome != "" {
		output.Summary = output.StoppedAt.Reason
		return output, nil
	}

	sourceAddress, destinationAddress, ok := tracePair(source, destination)
	if !ok {
		output.Outcome = outcomeStopped
		output.StoppedAt = &TraceStop{
			Reason:  fmt.Sprintf("The source (%s) and the destination (%s) share no address family: one is IPv4 only and the other IPv6 only.", joinAddresses(source.candidateAddresses()), joinAddresses(destination.candidateAddresses())),
			TryNext: "Give both ends as addresses of the same family.",
		}
		output.Summary = output.StoppedAt.Reason
		return output, nil
	}
	output.Source.Address, output.Destination.Address = sourceAddress.String(), destinationAddress.String()

	destinationPorts := []string{}
	for _, owner := range destination.owners {
		if owner.kind == ownerPort {
			destinationPorts = append(destinationPorts, owner.zone.node+"/"+owner.port)
		}
	}
	result := runTrace(world, source.owners[0], sourceAddress, destinationAddress, destinationPorts)

	output.Outcome = result.outcome
	for index, hop := range result.hops {
		output.Hops = append(output.Hops, traceHopOf(index+1, hop, detailed, d.links))
	}
	if result.stop != nil {
		output.StoppedAt = &TraceStop{AfterStep: len(result.hops), Reason: result.stop.reason, TryNext: result.stop.tryNext}
	}
	for _, zone := range world.zones {
		if codes := result.degraded[zone.node]; len(codes) > 0 {
			output.Degraded = append(output.Degraded, zone.node+" ("+strings.Join(codes, ", ")+")")
		}
	}
	output.Summary = traceSummary(output, source, destination)
	return output, nil
}

// parseTraceEnd reads an endpoint argument: an IP address or namespace/name.
func parseTraceEnd(role, raw string) (*traceEnd, error) {
	value := strings.TrimSpace(raw)
	end := &traceEnd{role: role, input: value}
	if value == "" {
		return nil, fmt.Errorf("%s is required: an IP address (10.128.2.15) or a pod as namespace/name (openshift-dns/dns-default-abcde)", role)
	}
	if address, err := netip.ParseAddr(value); err == nil {
		end.address = address.Unmap()
		return end, nil
	}
	if _, err := netip.ParsePrefix(value); err == nil {
		return nil, fmt.Errorf("%s %q is a subnet. trace_path walks between two single addresses; give one address inside it", role, value)
	}
	namespace, name, found := strings.Cut(value, "/")
	if !found || namespace == "" || name == "" || strings.Contains(name, "/") {
		return nil, fmt.Errorf("%s %q is neither an IP address nor a pod as namespace/name. Examples: 10.128.2.15, openshift-dns/dns-default-abcde", role, value)
	}
	end.pod = true
	return end, nil
}

// resolve finds the endpoint's owners and narrows them.
func (end *traceEnd) resolve(world *traceWorld, network, node string, held []string) error {
	if end.pod {
		namespace, name, _ := strings.Cut(end.input, "/")
		end.owners = world.ownersOfPod(namespace, name)
		if len(end.owners) == 0 {
			return fmt.Errorf("no logical switch port for pod %s was found in the %d zones the collector holds (%s). Check the namespace and the pod's full name; a pod on a node outside those zones, or one using the host network, has no port here. Its IP address can be given instead", end.input, len(held), listNames(held))
		}
	} else {
		end.owners = world.ownersOfAddress(end.address)
		end.vips = world.vipsOfAddress(end.address)
	}
	if network == "" && node == "" {
		return nil
	}
	kept := []traceOwner{}
	for _, owner := range end.owners {
		if network != "" && owner.network != network {
			continue
		}
		if node != "" && !slices.Contains(owner.zones, node) {
			continue
		}
		kept = append(kept, owner)
	}
	if len(kept) == 0 && len(end.owners) > 0 {
		networks, nodes := []string{}, []string{}
		for _, owner := range end.owners {
			if !slices.Contains(networks, owner.network) {
				networks = append(networks, owner.network)
			}
			for _, zone := range owner.zones {
				if !slices.Contains(nodes, zone) {
					nodes = append(nodes, zone)
				}
			}
		}
		return fmt.Errorf("the %s %s has %d owners, and none matches the network or node given. Its owners are on networks: %s; in the zones of: %s. Network names are exact (get_logical_summary lists them)", end.role, end.input, len(end.owners), listNames(networks), listNames(nodes))
	}
	end.owners = kept
	return nil
}

func (end *traceEnd) candidateAddresses() []netip.Addr {
	if !end.pod {
		return []netip.Addr{end.address}
	}
	if len(end.owners) == 1 {
		return end.owners[0].addresses
	}
	return nil
}

// tracePair picks the address each end is walked with: an IP input as given,
// a pod's address of the other end's family, IPv4 first when both are pods.
func tracePair(source, destination *traceEnd) (netip.Addr, netip.Addr, bool) {
	sources, destinations := source.candidateAddresses(), destination.candidateAddresses()
	for _, wantIPv4 := range []bool{true, false} {
		for _, from := range sources {
			for _, to := range destinations {
				if from.Is4() == wantIPv4 && to.Is4() == wantIPv4 {
					return from, to, true
				}
			}
		}
	}
	return netip.Addr{}, netip.Addr{}, false
}

func joinAddresses(addresses []netip.Addr) string {
	out := make([]string, 0, len(addresses))
	for _, address := range addresses {
		out = append(out, address.String())
	}
	return strings.Join(out, ", ")
}

func (end *traceEnd) output(detailed bool, links linker) TraceEndpoint {
	out := TraceEndpoint{Input: end.input, ServiceVIP: end.vips}
	if !end.pod {
		out.Address = end.address.String()
	}
	switch {
	case len(end.owners) == 1:
		owner := traceOwnerOf(end.owners[0], detailed, links)
		out.Resolved = &owner
	case len(end.owners) > 1:
		for _, owner := range end.owners[:min(len(end.owners), traceMaxCandidates)] {
			out.Candidates = append(out.Candidates, traceOwnerOf(owner, detailed, links))
		}
		if len(end.owners) > traceMaxCandidates {
			out.Note = fmt.Sprintf("Showing %d of %d owners. Narrow with network or the node argument.", traceMaxCandidates, len(end.owners))
		}
	case len(end.vips) > 0:
		out.Note = "A load balancer VIP: no port holds it. The walk reports the load balancer where the path meets one that carries it."
	case end.role == "destination":
		out.Note = "No row in the zones held has this address. It is outside the cluster, unassigned, or on a node whose zone the collector does not hold; the walk follows the routes towards it."
	}
	return out
}

func traceOwnerOf(owner traceOwner, detailed bool, links linker) TraceOwner {
	kind := constructKindSwitch
	if owner.kind == ownerRouterPort {
		kind = constructKindRouter
	}
	out := TraceOwner{
		Kind: owner.kind, Node: owner.zone.node, Network: owner.network, Port: owner.port, Construct: owner.construct,
		ConsoleLink: links.construct(owner.zone.node, kind, owner.construct),
	}
	if len(owner.zones) > 1 {
		out.Nodes = owner.zones
	}
	if detailed {
		for _, address := range owner.addresses {
			out.Addresses = append(out.Addresses, address.String())
		}
	}
	return out
}

func traceHopOf(step int, hop *traceHop, detailed bool, links linker) TraceHop {
	out := TraceHop{Step: step, Node: hop.node, Kind: hop.kind, Name: hop.name, Network: hop.network, On: hop.construct, Detail: hop.detail, Notes: hop.notes}
	switch hop.kind {
	case hopSwitch:
		out.ConsoleLink = links.construct(hop.node, constructKindSwitch, hop.name)
	case hopRouter:
		out.ConsoleLink = links.construct(hop.node, constructKindRouter, hop.name)
	case hopZoneCrossing:
		out.ConsoleLink = links.nodeLogical(hop.node)
	}
	if hop.route != nil {
		out.Route = &TraceRoute{
			Kind: hop.route.kind, Prefix: hop.route.prefix, Nexthop: hop.route.nexthop, Policy: hop.route.policy,
			MatchedOn: hop.route.matchedOn, OutputPort: hop.route.outputPort, OtherMatches: len(hop.route.rivals) + hop.route.moreRivals,
		}
		if detailed || hop.route.outputPort == "" {
			out.Route.Rivals = hop.route.rivals
		}
	}
	for _, nat := range hop.nats {
		entry := TraceNAT{Type: nat.natType, LogicalIP: nat.logicalIP, ExternalIP: nat.externalIP, Effect: nat.effect}
		if detailed {
			entry.Match, entry.UUID = nat.match, nat.uuid
		}
		out.NAT = append(out.NAT, entry)
	}
	if hop.moreNATs > 0 {
		out.Notes = append(slices.Clone(out.Notes), fmt.Sprintf("%d more NAT rows on this router cover the packet.", hop.moreNATs))
	}
	if hop.acls != nil {
		out.ACLs = traceACLsOf(hop.acls, detailed)
	}
	for _, lb := range hop.lbs {
		out.LoadBalancers = append(out.LoadBalancers, TraceLoadBalancer{
			Name: lb.name, Service: lb.owner, Protocol: lb.protocol, VIP: lb.vip,
			BackendCount: len(lb.backends), Backends: lb.backends[:min(len(lb.backends), traceMaxBackends)],
		})
	}
	if hop.moreLBs > 0 {
		out.Notes = append(slices.Clone(out.Notes), fmt.Sprintf("%d more load balancer VIPs here are on the destination address (other ports or protocols).", hop.moreLBs))
	}
	return out
}

func traceACLsOf(acls *traceACLs, detailed bool) *TraceACLs {
	out := &TraceACLs{Collected: acls.collected, Direction: acls.direction, Count: len(acls.rows)}
	if !acls.collected {
		out.Summary = "This zone's snapshot has no policy section, so the ACLs on this port are unknown."
		return out
	}
	if len(acls.rows) == 0 {
		out.Summary = "No ACL applies to this port in this direction."
		return out
	}
	actions, counts := []string{}, map[string]int{}
	for _, acl := range acls.rows {
		if counts[acl.Action] == 0 {
			actions = append(actions, acl.Action)
		}
		counts[acl.Action]++
	}
	slices.Sort(actions)
	parts := make([]string, 0, len(actions))
	for _, action := range actions {
		parts = append(parts, fmt.Sprintf("%d %s", counts[action], action))
	}
	out.Summary = strings.Join(parts, ", ") + ". Matches are not evaluated: whether this packet is allowed is not decided here."
	if detailed {
		for _, acl := range acls.rows[:min(len(acls.rows), traceMaxACLs)] {
			entry := TraceACL{Tier: acl.Tier, Priority: acl.Priority, Action: acl.Action, Match: acl.Match, Name: acl.Name}
			if ownerType := acl.ExternalIDs[ownerTypeKey]; ownerType != "" {
				entry.Owner = strings.TrimSpace(ownerType + " " + acl.ExternalIDs[ownerNameKey])
			}
			out.Rules = append(out.Rules, entry)
		}
		if len(acls.rows) > traceMaxACLs {
			out.Summary += fmt.Sprintf(" Showing the first %d of %d in evaluation order.", traceMaxACLs, len(acls.rows))
		}
	}
	return out
}

func traceSummary(output TracePathOutput, source, destination *traceEnd) string {
	nodes := []string{}
	for _, hop := range output.Hops {
		if !slices.Contains(nodes, hop.Node) {
			nodes = append(nodes, hop.Node)
		}
	}
	via := fmt.Sprintf("%d hops in the zone of %s", len(output.Hops), strings.Join(nodes, ", then "))
	if len(nodes) > 1 {
		via = fmt.Sprintf("%d hops across the zones of %s", len(output.Hops), strings.Join(nodes, ", then "))
	}
	caveat := " This is the northbound configuration only: ACL matches are not evaluated and the datapath is not checked."
	last := ""
	if len(output.Hops) > 0 {
		last = output.Hops[len(output.Hops)-1].Name
	}
	switch output.Outcome {
	case outcomeReached:
		return fmt.Sprintf("A logical path from %s to %s exists: %s, ending at %s.%s", source.input, destination.input, via, last, caveat)
	case outcomeLeftOVN:
		return fmt.Sprintf("The path from %s towards %s leaves the logical network at %s after %s. What happens beyond is outside OVN.", source.input, destination.input, last, via)
	case outcomeLoadBalancer:
		return fmt.Sprintf("%s is a Service VIP: the path from %s meets its load balancer at %s. Trace to a backend for the rest.", destination.input, source.input, last)
	}
	return fmt.Sprintf("The walk from %s to %s stopped after %s. %s", source.input, destination.input, via, output.StoppedAt.Reason)
}
