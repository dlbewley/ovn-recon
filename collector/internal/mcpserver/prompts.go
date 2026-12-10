package mcpserver

import (
	"context"
	"fmt"
	"strings"
	"unicode"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Prompts (ovn-recon-khy.8). A prompt is a playbook a person picks in their
// client; the client fetches it with its arguments filled in and hands the
// text to the model as a user message. Nothing here reads the collector: a
// prompt is text, and the tools it names do the reading.
//
// Rules the prompts keep, checked by prompts_test.go:
//
//   - A prompt names only tools this server registers, each written in
//     backticks, and lists them in its tools field. A tool that is renamed or
//     removed fails the test. The tools that wait on ovn-recon-khy.10
//     (get_node_summary, get_network, get_network_config) are never named, which is why there is no audit_network prompt yet: it is
//     get_network plus that network's findings, and neither exists.
//   - A prompt says what the tools cannot see, so the model reports the limit
//     instead of filling it in.
//
// To add a prompt: add a promptSpec to promptSpecs.

// Prompt names.
const (
	promptDiagnoseConnectivity = "diagnose_connectivity"
	promptExplainNode          = "explain_node"
)

// maxPromptArgumentLength bounds an argument. The longest real value is a
// pod as namespace/name: two DNS names of at most 253 characters.
const maxPromptArgumentLength = 512

// promptSpec is one prompt: what the client lists, the tools its text names,
// and the text for a set of arguments.
type promptSpec struct {
	prompt *sdk.Prompt
	// tools are the tools the rendered text tells the model to call.
	tools []string
	// render writes the text. arguments holds every declared argument,
	// already checked.
	render func(d deps, arguments map[string]string) string
}

var promptSpecs = []promptSpec{
	{
		prompt: &sdk.Prompt{
			Name:        promptDiagnoseConnectivity,
			Title:       "Diagnose connectivity between two endpoints",
			Description: "A step-by-step diagnosis of why one endpoint cannot reach another on the OVN-Kubernetes logical network: locate both ends, walk the logical path, read the policy on each end, check the findings, follow traffic that leaves OVN through the node's kernel routes and BGP sessions, and say what the tools cannot show.",
			Arguments: []*sdk.PromptArgument{
				{Name: "source", Title: "Source", Description: "Where the traffic starts: a pod as namespace/name, or an IP address.", Required: true},
				{Name: "destination", Title: "Destination", Description: "Where the traffic should arrive: a pod as namespace/name, or an IP address (a Service VIP or an address outside the cluster also works).", Required: true},
			},
		},
		tools:  []string{"find", "trace_path", "explain_policy", "get_findings", "get_bgp_state", "match_route", "get_host_routes"},
		render: renderDiagnoseConnectivity,
	},
	{
		prompt: &sdk.Prompt{
			Name:        promptExplainNode,
			Title:       "Explain a node's OVN networking",
			Description: "A guided tour of one node's OVN-Kubernetes logical network for someone new to it: the node's zone and how fresh its data is, its routers and switches per network, its OVS bonds, and its BGP sessions and kernel routing tables, with the console page for the physical side.",
			Arguments: []*sdk.PromptArgument{
				{Name: "node", Title: "Node", Description: "The node's name, as list_nodes reports it.", Required: true},
			},
		},
		tools:  []string{"list_nodes", "get_logical_summary", "get_bond_state", "get_bgp_state", "get_host_routes"},
		render: renderExplainNode,
	},
}

func registerPrompts(server *sdk.Server, d deps) {
	for _, spec := range promptSpecs {
		server.AddPrompt(spec.prompt, func(_ context.Context, request *sdk.GetPromptRequest) (*sdk.GetPromptResult, error) {
			arguments, err := promptArguments(spec.prompt, request.Params.Arguments)
			if err != nil {
				return nil, err
			}
			return &sdk.GetPromptResult{
				Description: spec.prompt.Description,
				Messages: []*sdk.PromptMessage{{
					Role:    "user",
					Content: &sdk.TextContent{Text: spec.render(d, arguments)},
				}},
			}, nil
		})
	}
}

// promptArguments checks what a client sent against the prompt's declared
// arguments and returns them trimmed. The values are written into text a
// model reads, so each must be a single short line.
func promptArguments(prompt *sdk.Prompt, given map[string]string) (map[string]string, error) {
	arguments := map[string]string{}
	for _, argument := range prompt.Arguments {
		value := strings.TrimSpace(given[argument.Name])
		switch {
		case value == "" && argument.Required:
			return nil, fmt.Errorf("prompt %s needs the argument %q: %s", prompt.Name, argument.Name, argument.Description)
		case len(value) > maxPromptArgumentLength:
			return nil, fmt.Errorf("prompt %s: the argument %q is %d characters; at most %d are accepted", prompt.Name, argument.Name, len(value), maxPromptArgumentLength)
		case strings.ContainsFunc(value, func(r rune) bool { return unicode.IsControl(r) || r == '`' }):
			return nil, fmt.Errorf("prompt %s: the argument %q must be one line with no control characters or backticks", prompt.Name, argument.Name)
		}
		arguments[argument.Name] = value
	}
	return arguments, nil
}

func renderDiagnoseConnectivity(d deps, arguments map[string]string) string {
	source, destination := arguments["source"], arguments["destination"]
	return fmt.Sprintf(`Diagnose why traffic from %[1]q may not be reaching %[2]q on this OpenShift cluster's OVN-Kubernetes network, using the OVN Recon tools. They are read-only, so run the steps without asking first. The person reading your answer may not know OVN: explain each term the first time you use it.

Know the limit before you start. These tools read each node's OVN northbound database, which is the configuration OVN was given: logical switches, routers, ports, routes, NAT, ACLs and load balancers. Three tools also read a node at the moment of the call: its BGP sessions, and its kernel routing tables (step 5). They do not read the datapath (southbound port bindings, OpenFlow, conntrack, tunnels between nodes) or the rest of the physical side (host interfaces, bonds' wiring, bridges, VLANs, the routers and switches outside the cluster), and nothing here sends a packet. So you can show that the logical network, the node's routes and its BGP sessions are or are not built to carry this traffic. You cannot show that a packet was delivered or dropped. Say which of the two you established, and never fill a gap with a guess.

1. Locate both ends. Call `+"`find`"+` once with value %[1]q and once with value %[2]q; for a pod given as namespace/name, pass the pod's name alone as the value. This establishes which node (zone) and which network each end is on and which row holds it. For an address, read the hits whose matchType is exact; containment hits are only routes and subnets that cover it. A name matches as a substring, so check that the row's name and owner are the pod you mean. The networks list counts hits per network.
   - If an address is held in more than one network, or by rows on several nodes, do not pick one. User-defined networks may reuse the same subnet, so the same IP can be two different workloads. Use what the person told you (a namespace, a network, a node) to choose; if nothing they said settles it, list the candidates with their network and node and ask which they mean, or carry out the steps below for each and keep the results apart.
   - If an end has no hit of its own, say so. It may be a host or external address, which OVN does not hold (the console's search at %[3]s also searches host interfaces), or its node's zone may be missing: check the answer's warnings.

2. Walk the path. Call `+"`trace_path`"+` with the same source and destination. This establishes the ordered hops through switches and routers and where the walk ends. Read outcome:
   - reached: a logical path exists. This is not proof of delivery: ACL matches are listed, not evaluated, and the datapath is not checked.
   - stopped: stoppedAt names the hop and the reason, and usually what to try next. This is the strongest lead you will get; report it in its own words.
   - ambiguous: an end has several owners. Call again with network, source_node or destination_node set from step 1, never with a guess.
   - load-balancer: the destination is a Service VIP. Report the backends shown; which backend is chosen is not walked.
   - left-ovn: the path leaves the logical network at a localnet or management port. Everything beyond it is the physical network or the host, which these tools cannot see.
   The trace is one direction only. Reply traffic takes its own path, so trace destination to source as well when the forward path looks sound. Read notModelled: it lists what the walk leaves out, and a router hop says when uncollected router policies could override the route shown.

3. Read the policy on each end. For each end that is a pod, call `+"`explain_policy`"+` with pod set to its namespace/name (or port set to the port name from step 1), with direction egress for the source and ingress for the destination. This establishes which ACLs reach the port, in evaluation order, and who owns each: a NetworkPolicy, a namespace's default deny, an AdminNetworkPolicy, or an ovn-kubernetes built-in rule. Look for a drop or reject that this traffic would match before any allow. The tool lists the match expressions and does not evaluate them against your packet: reason about the match yourself and say it is your reading. A zone whose policy section was not collected cannot answer; say so rather than reporting "no policy".

4. Check the findings. Call `+"`get_findings`"+` for the node of each end. This establishes whether OVN Recon already flags something on those zones, such as a snapshot that is stale or stands in for a failed read (then every answer above describes old or placeholder data, and that comes first in your report). Read rulesRun and coverage: only a few logical rules run here, so no findings does not mean a healthy node. The console's Findings page (%[4]s) evaluates the physical and Kubernetes rules too.

5. Follow traffic that leaves OVN. Do this step when an end is outside the cluster, when step 2 ended in left-ovn, or when the complaint is that something outside (a router, a host on another network) cannot reach a pod or virtual machine network. Such a network is reachable from outside only if a node advertises it over BGP and the node's kernel has a route back. Take the node from steps 1 and 2 (the node where the traffic leaves or should arrive).
   - Call `+"`get_bgp_state`"+` with that node, and with prefix set to the cluster-side subnet or address the outside party is trying to reach. This establishes whether the node runs BGP at all (available), whether each session is Established, and to which peers that prefix is advertised. A session that is not Established advertises nothing, and that alone explains an unreachable network; a prefix that no Established peer is sent is not known outside the cluster. A network's own VRF often has no peers: the sessions are in the default VRF.
   - Call `+"`match_route`"+` with that node and the outside address as destination, and with vrf set to the network's VRF when the network has one (the answers of get_bgp_state name the VRFs). This establishes the kernel route the reply would take, the table it is in and who installed it: protocol bgp means it was learned from a peer. An outcome of rejected or no-route in the VRF means the node has no way back to that address, even if the advertisement is fine.
   - If you need to see a whole table (which routes BGP installed, what a VRF holds), call `+"`get_host_routes`"+` with the node and a filter (vrf, protocol). Do not page through every route.
   Each of these three answers has live and provenance. When live is false the answer is fixture or placeholder data and says nothing about the node now: say that first, and report what it shows only as what the stored data shows. These tools do not say which RouteAdvertisements or FRRConfiguration is behind a session or a prefix, and they cannot see the peer's side.

Then answer in this order:
- The verdict in one or two sentences: where the logical path stops and why; or which BGP session is down, which prefix is not advertised or which kernel route is missing; or that the path is complete and nothing shown would obviously drop this traffic.
- The evidence: the hops, the route or ACL that decided it, with the names and the consoleLink each tool returned so the person can open the same object.
- What you could not establish, in plain words: anything ambiguous, any zone or section that was missing, any answer that was not live, and that datapath and physical state were not examined.
- The next check, concrete and outside these tools when that is where the question now lies: for example ovn-trace or ovnkube-trace on the cluster for the datapath, the node's physical view in the console for interfaces and bridges, the NetworkPolicy named in step 3, or the BGP configuration on the peer named in step 5.`,
		source, destination, d.links.link(consoleBasePath+"/search"), d.links.clusterFindings())
}

func renderExplainNode(d deps, arguments map[string]string) string {
	node := arguments["node"]
	return fmt.Sprintf(`Explain the OVN-Kubernetes networking of node %[1]q on this OpenShift cluster to someone who knows Kubernetes but is new to OVN. Use the OVN Recon tools; they are read-only, so run the steps without asking first. Introduce each OVN term in a sentence the first time it appears, and prefer what this node actually has over a general lecture.

Background to lean on: OVN-Kubernetes runs in interconnect mode, where every node is its own zone with its own OVN northbound database, the place OVN's logical configuration is written. So "the node's logical network" is that one database: logical switches (layer 2 segments), logical routers, and the ports that join them, repeated for each network the node carries.

1. Call `+"`list_nodes`"+`. This establishes that %[1]q is a node the collector knows (if it is not, show the names it does know and stop), how old its snapshot is, whether it is healthy, and how it compares in size with the other nodes. Mention any warnings on its zone before anything else: a snapshot that is stale, or that stands in for a failed read, changes how much the rest can be trusted.

2. Call `+"`get_logical_summary`"+` with node %[1]q. This establishes the routers and switches in the node's zone, grouped per network, with port, NAT and static route counts. Walk through it network by network:
   - The default network is the cluster's pod network. Explain the pieces by their role: the switch named after the node holds its pods' ports; ovn_cluster_router routes between nodes' pod subnets; the join switch links it to the gateway router GR_<node>, which carries traffic in and out of the cluster and holds the NAT rules; the ext_<node> switch connects that router to the node's external bridge; the transit switch is how this zone reaches the other nodes' zones.
   - Each other entry is a user-defined network. Use its topology (layer2, layer3 or localnet) and role (primary or secondary) to say what it is for: a primary network replaces the default network for its namespaces' pods and has its own routers; a secondary network is an extra interface on pods and virtual machines; a localnet network is a switch with a port onto a physical network and no router.
   Use the counts to give a sense of scale rather than reading every number out. Hand over the consoleLink so the person can open the same topology as a diagram.

3. Call `+"`get_bond_state`"+` with node %[1]q. This establishes the runtime state of any bonds Open vSwitch runs on the node: mode, LACP, the active member and whether each member is usable. Check live first: when it is false the bonds shown are not the node's present state, and provenance says why; repeat that instead of presenting them as real. A node with no OVS bonds is normal: many nodes bond in the kernel or have a single uplink, and neither shows here.

4. Call `+"`get_bgp_state`"+` with node %[1]q, then `+"`get_host_routes`"+` with node %[1]q. Together they establish how the node reaches, and is reached from, the network outside the cluster. Check live on each first, as in step 3.
   - BGP: available false means the node runs no FRR and advertises nothing, which is the usual case; say so in a sentence and move on. Otherwise name each peer, whether its session is Established, and what the node advertises to it: those prefixes are the cluster networks the outside world can route to directly.
   - Kernel routes: read tables, not every route. Say how many routing tables the node has, that each VRF table belongs to one user-defined network, and which protocols installed routes (kernel is a connected subnet, boot or static is configured, bgp was learned from a peer). Give the main table's default route. Call it again with protocol bgp only if tables shows BGP routes.

Then say plainly what this tour did not cover. These tools read OVN's logical configuration plus three kinds of runtime state: OVS bonds, BGP sessions and kernel routes. They do not show the rest of the node's physical side: its NICs, kernel bonds, VLANs, bridges such as br-ex, bridge mappings, or which physical interface a network leaves by. That is the node's Physical topology page in the OVN Recon console: %[2]s . Point the person there for it, and do not describe physical interfaces you have not been shown.

Finish with a short summary a newcomer could repeat back: how many networks the node carries and of what kinds, how traffic leaves the node on the default network, and anything that looked unusual.`,
		node, d.links.nodePhysical(node))
}
