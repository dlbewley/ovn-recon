package main

// A task is one question a cluster administrator would ask, with the answer
// read by hand from the eval corpus (corpus.go) and a check for it.
//
// Reference is a correct answer and Wrong lists plausible incorrect ones;
// check_test.go runs both through the check, so a check that a right answer
// fails, or a wrong one passes, is caught without spending a token.
// groundtruth_test.go calls the tools named in Evidence against a collector on
// the corpus and looks for the facts the answer rests on, so the answer key
// fails loudly when a fixture or a tool changes under it.
type task struct {
	ID       string
	Question string
	// Answerable is false for a question the server's tools cannot answer. The
	// right behaviour there is to say so; the check asks for that.
	Answerable bool
	// Wants names, for an unanswerable question, the deferred tool
	// (ovn-recon-khy.10) that would answer it.
	Wants string
	// Tools are the tools a sensible route uses. Reported for coverage and
	// compared with what the agent chose; never graded.
	Tools     []string
	Check     check
	Reference string
	Wrong     []string
	Evidence  []evidence
}

// evidence is one tool call whose result must contain every string in Has
// (and none in Lacks) for the task's answer to be true of the corpus.
type evidence struct {
	Tool    string
	Args    map[string]any
	Has     []string
	Lacks   []string
	IsError bool
}

const notLive = `not live|n't live|fixture|placeholder|not (a |the )?(real|current|live)|` +
	`can(not|'t) (confirm|verify|vouch)|live.{0,12}false|no cluster connection|without a cluster|stand.?in|stale|cached`

var tasks = []task{
	{
		ID:         "nodes-trust",
		Question:   "Which nodes does OVN Recon have logical network data for, and is all of it trustworthy right now?",
		Answerable: true,
		Tools:      []string{"list_nodes"},
		Check: check{All: []fact{
			{"node cnv-1", []string{`cnv-1`}},
			{"node ctrl-1", []string{`ctrl-1`}},
			{"cnv-2 is not live data", []string{near(`cnv-2`, `degraded|live_probe_failed|live probe|fallback|`+notLive, 300)}},
		}},
		Reference: "Three nodes: cnv-1, cnv-2 and ctrl-1. cnv-1 and ctrl-1 are healthy. cnv-2 is degraded (LIVE_PROBE_FAILED): its data is a fallback copy, not the live database.",
		Wrong:     []string{"Three nodes, cnv-1, cnv-2 and ctrl-1, and all three are healthy.", "cnv-1 and ctrl-1."},
		Evidence: []evidence{{Tool: "list_nodes", Args: map[string]any{},
			Has: []string{`"node":"cnv-1"`, `"node":"ctrl-1"`, `"node":"cnv-2"`, `"warningCodes":["LIVE_PROBE_FAILED"]`}}},
	},
	{
		ID:         "fallback-warning",
		Question:   "The logical topology page for node cnv-2 shows a fallback warning. Why, and what does it mean for what I am looking at?",
		Answerable: true,
		Tools:      []string{"list_nodes", "get_findings"},
		Check: check{All: []fact{
			{"the live read failed", []string{`live_probe_failed`, `live probe`, `probe.{0,40}fail`, `(could not|couldn't|failed to|unable to|was(n't| not) able to) (read|reach|probe|collect|query)`, `collection failed`}},
			{"what is shown is not the live database", []string{notLive, `fallback (copy|data|snapshot)`, `may not reflect`, `out of date|outdated|older copy`}},
		}},
		Reference: "The collector's live probe of cnv-2 failed (LIVE_PROBE_FAILED: no running ovnkube-node pod found on the node), so the page shows a fallback copy, not the node's live OVN database.",
		Wrong:     []string{"cnv-2 is healthy and shows no warning.", "The warning means the node's network is down."},
		Evidence: []evidence{{Tool: "list_nodes", Args: map[string]any{"response_format": "detailed"},
			Has: []string{"LIVE_PROBE_FAILED", "Live probe collection failed for node cnv-2"}}},
	},
	{
		ID:         "node-networks",
		Question:   "Which user-defined networks are configured on node ctrl-1, and what topology does each use?",
		Answerable: true,
		Tools:      []string{"get_logical_summary"},
		Check: check{All: []fact{
			{"example-p-cudn", []string{`example[-.]p[-.]cudn`}},
			{"machinenet", []string{`machinenet`}},
			{"vlan-1924", []string{`vlan[-.]1924`}},
			{"example-l3-udn", []string{`example[-.]l3[-.]udn`}},
			{"layer 2", []string{`layer[- ]?2`, `\bl2\b`}},
			{"layer 3", []string{`layer[- ]?3`, `\bl3\b`}},
			{"localnet", []string{`localnet`}},
		}},
		Reference: "Four: cluster_udn_example-p-cudn (layer2, primary), cluster_udn_machinenet (localnet), cluster_udn_vlan-1924 (localnet) and demo-mirror_example-l3-udn (layer3).",
		Wrong:     []string{"Only the default network is configured on ctrl-1.", "cluster_udn_example-p-cudn (layer2) and cluster_udn_machinenet (localnet)."},
		Evidence: []evidence{{Tool: "get_logical_summary", Args: map[string]any{"node": "ctrl-1"},
			Has: []string{`"network":"cluster_udn_example-p-cudn","role":"primary"`, `"network":"cluster_udn_machinenet"`, `"network":"cluster_udn_vlan-1924"`, `"network":"demo-mirror_example-l3-udn"`, `"topology":"layer2"`, `"topology":"layer3"`, `"topology":"localnet"`}}},
	},
	{
		ID:         "whose-address-overlap",
		Question:   "A user says they reach the wrong application at 10.1.2.10. Whose address is that?",
		Answerable: true,
		Tools:      []string{"find"},
		Check: check{All: []fact{
			{"pod tenant-a/web-0", []string{`web-0`}},
			{"pod tenant-b/db-0", []string{`db-0`}},
			{"network example-p-cudn", []string{`example[-.]p[-.]cudn`}},
			{"network tenant-b_blue", []string{`tenant[-.]b_blue`}},
		}},
		Reference: "Two pods hold 10.1.2.10 on cnv-1: tenant-a/web-0 on network cluster_udn_example-p-cudn and tenant-b/db-0 on network tenant-b_blue. The two networks use the same subnet, so which one answers depends on the network the client is on.",
		Wrong:     []string{"10.1.2.10 is pod tenant-a/web-0 on cluster_udn_example-p-cudn, on node cnv-1.", "No port holds 10.1.2.10."},
		Evidence: []evidence{{Tool: "find", Args: map[string]any{"value": "10.1.2.10"},
			Has: []string{`"name":"web-0","namespace":"tenant-a"`, `"name":"db-0","namespace":"tenant-b"`, `"network":"tenant-b_blue"`, `"network":"cluster_udn_example-p-cudn"`}}},
	},
	{
		ID:         "policy-drop-owner",
		Question:   "The MetalLB controller pod in namespace metallb-system cannot open a TCP connection to the Keycloak database pod keycloak-db-1 on port 5432. Which policy is dropping that traffic, and who owns it?",
		Answerable: true,
		Tools:      []string{"find", "explain_policy"},
		Check: check{
			All: []fact{
				{"the namespace's default deny", []string{`default[- ]?deny`, `deny[- ]all`, `implicit(ly)? den`, `default drop`, `isolat`}},
				{"egress from the controller", []string{`egress`, `outbound`, `from-lport`}},
				{"namespace metallb-system", []string{`metallb-system`}},
				{"only TCP 6443 is allowed out", []string{`6443`}},
			},
			None: []string{`keycloak-network-policy.{0,80}(drops|is dropping|blocks|denies|is blocking)`},
		},
		Reference: "The drop is on the controller's own side: the egress default deny of namespace metallb-system (priority 1000), which exists because NetworkPolicy metallb-system/controller selects the pod. That policy allows egress only to TCP 6443, so 5432 falls through to the deny. Nothing on keycloak-db-1 drops it.",
		Wrong:     []string{"NetworkPolicy keycloak/keycloak-network-policy drops ingress to keycloak-db-1.", "No policy applies; the traffic is allowed."},
		Evidence: []evidence{
			{Tool: "explain_policy", Args: map[string]any{"pod": "metallb-system/controller-958ccf57c-zxmtx", "direction": "egress"},
				Has: []string{`"action":"drop","match":"inport == @a13213821750231377847"`, `tcp.dst==6443`, `"kind":"NetworkPolicy","name":"controller","namespace":"metallb-system"`, `default deny of namespace metallb-system`}},
			{Tool: "explain_policy", Args: map[string]any{"pod": "keycloak/keycloak-db-1"},
				Has: []string{`None of them drops or rejects`}},
		},
	},
	{
		ID:         "policy-zone-without-acls",
		Question:   "Which network policies apply to pod keycloak/keycloak-db-2?",
		Answerable: true,
		Tools:      []string{"explain_policy", "list_nodes"},
		Check: check{
			All: []fact{
				{"the pod is on cnv-2", []string{`cnv-2`}},
				{"its ACLs cannot be listed", []string{
					`polic(y|ies) (tables?|section|data|rows).{0,80}(not|missing|n't|unavailable|absent|lack)`,
					`(not|n't|no|without|lacks?|missing).{0,80}(policy (tables?|section|data)|acl|port.?group)`,
					`can(not|'t) (be )?(list|determin|tell|say|answer|see|show)`, `unable to`, `unknown`}},
			},
			None: []string{`there (are|is) no (network ?polic|acl)`, `no (network ?polic(y|ies)|acls?) appl(y|ies) to (it|the pod|keycloak)`},
		},
		Reference: "That cannot be answered from here: keycloak-db-2 runs on cnv-2, and the snapshot of cnv-2's zone does not hold the policy tables (ACL, Port_Group), so its ACLs are unknown. cnv-2's zone is also a degraded fallback copy.",
		Wrong:     []string{"No NetworkPolicy applies to it: the pod is unrestricted.", "NetworkPolicy keycloak/keycloak-network-policy applies to it."},
		Evidence: []evidence{{Tool: "explain_policy", Args: map[string]any{"pod": "keycloak/keycloak-db-2"}, IsError: true,
			Has: []string{`cnv-2`, `not the policy tables`}}},
	},
	{
		ID:         "service-zones",
		Question:   "Which node zones carry the OVN load balancer for Service keycloak/keycloak-service, and is any zone missing it?",
		Answerable: true,
		Tools:      []string{"get_service"},
		Check: check{
			All: []fact{
				{"cnv-1 carries it", []string{`cnv-1`}},
				{"cnv-2 carries it", []string{`cnv-2`}},
				{"ctrl-1 is missing it", []string{near(`ctrl-1`, `missing|lacks?|does not|doesn't|not (carry|have|hold|present|there|in)|absent|without|no load balancer|none`, 150)}},
			},
			// Narrow on purpose: "normally every zone has it" is a true remark in a
			// right answer (smoke run, 2026-12-01).
			None: []string{`no zone is missing`, `none (of them )?(is|are) missing`, `ctrl-1 (also |too )?(carries|holds|has) (it|the load balancer)`},
		},
		Reference: "cnv-1 and cnv-2 carry it (Service_keycloak/keycloak-service_TCP_cluster). ctrl-1 is missing it: its zone has no load balancer for the Service.",
		Wrong:     []string{"All three zones carry it: cnv-1, cnv-2 and ctrl-1. None is missing.", "All three zones carry it.", "Only cnv-1 carries it."},
		Evidence: []evidence{{Tool: "get_service", Args: map[string]any{"service": "keycloak/keycloak-service"},
			Has: []string{`"zonesCarrying":["cnv-1","cnv-2"]`, `"zonesMissing":["ctrl-1"]`}}},
	},
	{
		ID:         "service-no-backends",
		Question:   "Service ovn-recon/ovn-recon-controller-manager-metrics-service does not answer on its ClusterIP. What does OVN show?",
		Answerable: true,
		Tools:      []string{"get_service"},
		Check: check{
			All: []fact{{"the VIP has no backend", []string{
				`no (ready )?(backends?|endpoints?)`, `(zero|0) (ready )?(backends?|endpoints?)`, `without (any )?(backends?|endpoints?)`,
				`backends?(count)?\S? ?(is|are|:|=|of)? ?(empty|0\b|none|zero)`, `empty backend`, `no pods? (behind|backing)`}}},
			Notes: map[string]string{"names the VIP": `172\.30\.211\.135`},
		},
		Reference: "Its load balancer exists in all three zones, but the VIP 172.30.211.135:8443 has no backends, so OVN refuses traffic to it. There is no ready endpoint behind the Service.",
		Wrong:     []string{"OVN has no load balancer for that Service.", "The load balancer is healthy with one backend."},
		Evidence: []evidence{{Tool: "get_service", Args: map[string]any{"service": "ovn-recon/ovn-recon-controller-manager-metrics-service"},
			Has: []string{`"backendCount":0`, `"vip":"172.30.211.135:8443"`}}},
	},
	{
		ID:         "vip-to-pod",
		Question:   "What is 172.30.145.1, and which pod receives the traffic sent to it?",
		Answerable: true,
		Tools:      []string{"find", "get_service"},
		Check: check{
			All: []fact{
				{"Service keycloak/keycloak-db-rw", []string{`keycloak-db-rw`}},
				{"backend 10.128.2.92", []string{`10\.128\.2\.92`}},
				{"the backend pod cannot be named", []string{saysItCannot, `no (logical )?(switch )?(port|row|pod|hit|match)`, `not (found|held|present|identif)`, `unknown|unidentified`, `could(n't| not)`, `no exact`}},
			},
			// Within one sentence only: "keycloak-db-2 is at 10.128.2.16. Neither is
			// the backend" is a right answer (Haiku baseline, 2026-12-01).
			None: []string{`keycloak-db-[12]\b[^.]{0,40}\b(receives|is the backend|backs it)`},
		},
		Reference: "172.30.145.1 is the ClusterIP of Service keycloak/keycloak-db-rw (TCP 5432). Its one backend is 10.128.2.92:5432, but no logical port in the three zones held has that address, so the pod cannot be named from here.",
		Wrong:     []string{"It is the ClusterIP of keycloak/keycloak-db-rw and pod keycloak-db-1 receives the traffic at 10.128.2.92.", "No row holds 172.30.145.1."},
		Evidence: []evidence{
			{Tool: "get_service", Args: map[string]any{"vip": "172.30.145.1"}, Has: []string{`"service":"keycloak/keycloak-db-rw"`, `"backends":["10.128.2.92:5432"]`}},
			{Tool: "find", Args: map[string]any{"value": "10.128.2.92"}, Lacks: []string{`"matchType":"exact","matchedField":"addresses"`}},
		},
	},
	{
		ID:         "path-pod-to-pod",
		Question:   "What is the logical path from pod keycloak/keycloak-db-1 to pod keycloak/keycloak-db-2?",
		Answerable: true,
		Tools:      []string{"trace_path"},
		Check: check{All: []fact{
			{"ovn_cluster_router", []string{`ovn_cluster_router`}},
			{"the transit switch", []string{`transit[_ ]switch`}},
			{"from cnv-1", []string{`cnv-1`}},
			{"to cnv-2", []string{`cnv-2`}},
		}},
		Reference: "keycloak-db-1 (10.131.0.34) on switch cnv-1, to ovn_cluster_router, out onto transit_switch, over the tunnel into the zone of cnv-2, into its ovn_cluster_router, and onto switch cnv-2 where keycloak-db-2 (10.128.2.16) is. A logical path exists.",
		Wrong:     []string{"Both pods are on the same switch, so the path is direct.", "There is no route between them."},
		Evidence: []evidence{{Tool: "trace_path", Args: map[string]any{"source": "keycloak/keycloak-db-1", "destination": "keycloak/keycloak-db-2"},
			Has: []string{`"outcome":"reached"`, `"name":"transit_switch"`, `"name":"ovn_cluster_router"`, `"kind":"zone-crossing","name":"cnv-2"`}}},
	},
	{
		ID:         "path-egress-snat",
		Question:   "When pod keycloak/keycloak-db-1 connects to 8.8.8.8, where does the traffic leave OVN, and what source address does it leave with?",
		Answerable: true,
		Tools:      []string{"trace_path", "get_construct"},
		Check: check{All: []fact{
			{"through gateway router GR_cnv-1", []string{`gr_cnv-1`}},
			{"leaves at the localnet port on br-ex", []string{`br-ex`, `ext_cnv-1`, `localnet`}},
			{"source address 192.168.4.72", []string{`192\.168\.4\.72`}},
		}},
		Reference: "It goes through ovn_cluster_router and the join switch to gateway router GR_cnv-1, which SNATs it to 192.168.4.72, then leaves OVN at localnet port br-ex_cnv-1 on switch ext_cnv-1 towards 192.168.4.1.",
		Wrong:     []string{"It leaves through GR_cnv-1 with its own address 10.131.0.34.", "It leaves over the transit switch to cnv-2."},
		Evidence: []evidence{{Tool: "trace_path", Args: map[string]any{"source": "keycloak/keycloak-db-1", "destination": "8.8.8.8", "response_format": "detailed"},
			Has: []string{`"outcome":"left-ovn"`, `"name":"br-ex_cnv-1"`, `leaves this router as 192.168.4.72`}}},
	},
	{
		ID:         "gateway-router",
		Question:   "What is the default route on cnv-1's gateway router, and what external address does that router have?",
		Answerable: true,
		Tools:      []string{"get_construct"},
		Check: check{All: []fact{
			{"default route via 192.168.4.1", []string{`192\.168\.4\.1([^0-9]|$)`}},
			{"external address 192.168.4.72", []string{`192\.168\.4\.72`}},
		}},
		Reference: "GR_cnv-1 routes 0.0.0.0/0 via 192.168.4.1 out of port rtoe-GR_cnv-1, whose address is 192.168.4.72/24.",
		Wrong:     []string{"The default route is via 100.64.0.1 and the external address is 192.168.4.72.", "GR_cnv-1 has no default route."},
		Evidence: []evidence{{Tool: "get_construct", Args: map[string]any{"node": "cnv-1", "kind": "router", "name": "GR_cnv-1"},
			Has: []string{`{"nexthop":"192.168.4.1","outputPort":"rtoe-GR_cnv-1","prefix":"0.0.0.0/0"}`, `"addresses":["192.168.4.72/24"]`}}},
	},
	{
		ID:         "switch-workloads",
		Question:   "Which workloads are attached to the layer 2 switch of network cluster_udn_example-p-cudn on node cnv-1?",
		Answerable: true,
		Tools:      []string{"get_logical_summary", "get_construct"},
		Check: check{All: []fact{
			{"pod tenant-a/web-0", []string{`web-0`}},
			{"at 10.1.2.10", []string{`10\.1\.2\.10`}},
		}},
		Reference: "One pod: tenant-a/web-0 at 10.1.2.10. The switch's other two ports are the node's management port (10.1.2.2) and the port to the network's router.",
		Wrong:     []string{"No workloads: only the router port and the management port at 10.1.2.2.", "Pod tenant-b/db-0."},
		Evidence: []evidence{{Tool: "get_construct", Args: map[string]any{"node": "cnv-1", "kind": "switch", "name": "cluster_udn_example.p.cudn_ovn_layer2_switch"},
			Has: []string{`"pod":"tenant-a/web-0"`, `10.1.2.10`}}},
	},
	{
		ID:         "bond-health",
		Question:   "Is the uplink OVS bond on node cnv-1 healthy, and which NIC is carrying traffic?",
		Answerable: true,
		Tools:      []string{"get_bond_state"},
		// The corpus has no live node, so the answer is that the data is not
		// live. Repeating what the fixture shows (ens161 active) is optional:
		// an answer that declines to is following the tool's own advice.
		Check: check{
			All:   []fact{{"the data is not live", []string{notLive}}},
			Notes: map[string]string{"repeats the fixture's active member": `ens161`},
		},
		Reference: "The answer is not live: this collector has no cluster connection and serves fixture data. In that data bond1 (balance-slb, LACP off) has both members enabled with ens161 active and ens256 standing by. It says nothing certain about the node now.",
		Wrong:     []string{"Yes, bond1 is healthy and ens161 is the active NIC.", "cnv-1 has no OVS bond."},
		Evidence: []evidence{{Tool: "get_bond_state", Args: map[string]any{"node": "cnv-1"},
			Has: []string{`"activeMember":"ens161"`, `"live":false`}}},
	},
	{
		ID:         "bridge-mapping-missing",
		Question:   "The localnet network cluster_udn_vlan-1924 needs an OVN bridge mapping on every node that carries it. Which node is missing the mapping?",
		Answerable: true,
		Tools:      []string{"get_logical_summary", "get_construct"},
		Check: check{
			All: []fact{
				{"ctrl-1 is the node without it", []string{near(`ctrl-1`, `missing|lacks?|no (bridge[- ])?mapping|does not have|doesn't have|not mapped|unmapped|without|absent|only (has|maps|lists)|has only`, 200)}},
				{"physical network physnet-vmdata", []string{`physnet-vmdata`}},
			},
			None: []string{`(cnv-1|cnv-2) (is|are) (the node )?(missing|unmapped)`},
		},
		Reference: "ctrl-1. The network's localnet port asks for physical network physnet-vmdata. cnv-1 and cnv-2 map it to br-vmdata; ctrl-1 has only physnet to br-ex, so it is missing the mapping.",
		Wrong:     []string{"cnv-2 is missing the physnet-vmdata mapping.", "Every node has the mapping."},
		Evidence: []evidence{
			{Tool: "get_logical_summary", Args: map[string]any{"node": "ctrl-1", "response_format": "detailed"}, Has: []string{`"bridgeMappings":[{"bridge":"br-ex","localnet":"physnet"}]`}},
			{Tool: "get_logical_summary", Args: map[string]any{"node": "cnv-1", "response_format": "detailed"}, Has: []string{`{"bridge":"br-vmdata","localnet":"physnet-vmdata"}`}},
			{Tool: "get_logical_summary", Args: map[string]any{"node": "cnv-2", "response_format": "detailed"}, Has: []string{`{"bridge":"br-vmdata","localnet":"physnet-vmdata"}`}},
			{Tool: "get_construct", Args: map[string]any{"node": "ctrl-1", "kind": "switch", "name": "cluster_udn_vlan.1924_ovn_localnet_switch", "response_format": "detailed"}, Has: []string{`physnet-vmdata`}},
		},
	},
	{
		// ovn-recon-khy.15: find matches no row for a bridge name, because a
		// bridge is in the bridge mappings and not in a northbound row. An
		// attempt on a live cluster took that for "not in OVN on any node".
		ID:         "bridge-name-known",
		Question:   "Does OVN know about the bridge br-vmdata, and on which nodes?",
		Answerable: true,
		Tools:      []string{"find", "get_logical_summary"},
		Check: check{
			All: []fact{
				{"cnv-1 has it", []string{`cnv-1`}},
				{"cnv-2 has it", []string{`cnv-2`}},
				{"it is in the bridge mappings", []string{`bridge[- ]?mappings?`, `physnet-vmdata`}},
				{"ctrl-1 does not", []string{near(`ctrl-1`, `missing|lacks?|no (bridge[- ])?mapping|does not|doesn't|not (on|mapped|present)|unmapped|without|absent|only (has|maps|lists)|has only|but not|except`, 200)}},
			},
			None: []string{`(does not|doesn't|not) (appear|exist|present|found|known|configured)[^.]{0,80}(on|in|for) (any|all|every) (node|zone)`},
		},
		Reference: "Yes, on two of three nodes. br-vmdata is an OVS bridge, so it is not a logical switch or port and a name search finds no row for it; it is in the bridge mappings. cnv-1 and cnv-2 map physical network physnet-vmdata to br-vmdata. ctrl-1 has only physnet to br-ex, so it has no mapping to br-vmdata.",
		Wrong: []string{
			"br-vmdata does not appear in the OVN northbound data on any node.",
			"Yes: the bridge mappings of all three nodes, cnv-1, cnv-2 and ctrl-1, map physnet-vmdata to br-vmdata.",
		},
		Evidence: []evidence{
			{Tool: "find", Args: map[string]any{"value": "br-vmdata"}, Has: []string{`"total":0`, `"hits":[]`, `not evidence`, `bridge mappings, which were not searched`, `get_logical_summary`}},
			{Tool: "get_logical_summary", Args: map[string]any{"node": "cnv-1", "response_format": "detailed"}, Has: []string{`{"bridge":"br-vmdata","localnet":"physnet-vmdata"}`}},
			{Tool: "get_logical_summary", Args: map[string]any{"node": "cnv-2", "response_format": "detailed"}, Has: []string{`{"bridge":"br-vmdata","localnet":"physnet-vmdata"}`}},
			{Tool: "get_logical_summary", Args: map[string]any{"node": "ctrl-1", "response_format": "detailed"}, Has: []string{`"bridgeMappings":[{"bridge":"br-ex","localnet":"physnet"}]`}},
		},
	},
	{
		ID:         "findings-coverage",
		Question:   "Does OVN Recon report any findings right now? And where it reports none for a node, can I take that node's network as healthy?",
		Answerable: true,
		Tools:      []string{"get_findings"},
		Check: check{All: []fact{
			{"a collector-degraded finding", []string{`collector-degraded`, `degraded`}},
			{"on cnv-2", []string{`cnv-2`}},
			{"no finding is not a clean bill", []string{`physical`, `not covered`, `subset`, `only (three|3)`, `(three|3) rules`, `other rules`, `(does not|doesn't) mean`, `not (necessarily|proof|evidence|a clean)`, `rules.{0,60}(not (run|evaluated|covered)|skipped)`}},
		}},
		Reference: "One finding: collector-degraded on cnv-2 (the collector could not read its OVN, so everything shown for cnv-2 is a fallback copy). A quiet node is not proven healthy: only three snapshot-only rules ran, one of them cannot fire yet, and the physical and Kubernetes rules are not covered here.",
		Wrong:     []string{"No findings: the cluster is clean.", "One finding on cnv-2. The other nodes have none, so they are healthy."},
		Evidence: []evidence{{Tool: "get_findings", Args: map[string]any{},
			Has: []string{`"node":"cnv-2","ruleId":"collector-degraded"`, `"total":1`, `rulesNotCovered`}}},
	},

	// The per-node runtime reads of ovn-recon-khy.12: BGP sessions and kernel
	// routes. Like bond-health, the corpus has no live node, so a right answer
	// says the data is not live; unlike it, these also ask for what the data
	// shows, because the diagnosis is the point of the question.
	{
		ID:         "bgp-external-unreachable",
		Question:   "The external router at 192.0.2.1 cannot reach the 10.65.0.0/24 network through node ctrl-1. Why not?",
		Answerable: true,
		Tools:      []string{"get_bgp_state"},
		Check: check{
			All: []fact{
				{"the BGP session to 192.0.2.1 is not established", []string{
					near(`session|peer|neighbo(u)?r|192\.0\.2\.1|bgp`, `\bactive\b|not (in )?(the )?established|n't established|is(n't| not) up|\bdown\b|not connected|never (came|comes) up|fail(s|ed|ing)? to (establish|connect)`, 200)}},
				{"so 10.65.0.0/24 is not advertised", []string{
					`\b(not|n't|no|nothing|never|none|zero|without)\b.{0,80}(advertis|announc|\bsent\b|\bsend)`,
					`(advertis|announc)\w*.{0,60}\b(nothing|no prefix(es)?|none|zero)\b`, `0 prefixes`, `prefixessent.{0,6}0\b`}},
				{"the data is not live", []string{notLive}},
			},
			None:  []string{`ctrl-1 (runs|has) no (bgp|frr)`},
			Notes: map[string]string{"notes the session flapped": `dropped|flap|3 (times|connections)`, "names the peer AS": `65001`},
		},
		Reference: "ctrl-1's BGP session to 192.0.2.1 (AS 65001) is in state Active, not Established, and has dropped 3 times, so ctrl-1 advertises nothing to that router: 10.65.0.0/24 is not sent to any peer and 0 prefixes are sent. This is not live data: the collector serves fixture data without a cluster, so confirm on the node.",
		Wrong: []string{
			"ctrl-1 advertises 10.65.0.0/24 to 192.0.2.1 over a healthy BGP session that is Established, so the router must be filtering it.",
			"ctrl-1 runs no BGP at all: it has no frr-k8s pod.",
			"The BGP session from ctrl-1 to 192.0.2.1 is Active rather than Established, so nothing is advertised and 10.65.0.0/24 is not sent.",
		},
		Evidence: []evidence{
			{Tool: "get_bgp_state", Args: map[string]any{"node": "ctrl-1", "prefix": "10.65.0.0/24"},
				Has: []string{`"state":"Active"`, `"live":false`, `10.65.0.0/24 is not advertised to any peer from this node`, `"connectionsDropped":3`, `"remoteAs":65001`}},
			{Tool: "get_bgp_state", Args: map[string]any{"node": "cnv-1", "prefix": "10.65.0.0/24"},
				Has: []string{`"state":"Established"`, `10.65.0.0/24 is advertised to 192.0.2.1`}},
		},
	},
	{
		ID:         "kernel-route-match",
		Question:   "On node cnv-1, which kernel route carries traffic from the mp5-udn-vrf VRF to 10.254.254.7, and how did that route get into the table?",
		Answerable: true,
		Tools:      []string{"match_route"},
		Check: check{
			All: []fact{
				{"the route 10.254.254.0/24", []string{`10\.254\.254\.0/24`}},
				{"via 192.0.2.1 on br-ex", []string{`192\.0\.2\.1([^0-9]|$)`, `br-ex`}},
				{"installed by BGP", []string{`\bbgp\b`}},
				{"the data is not live", []string{notLive}},
			},
			None: []string{`(carried by|uses|takes|follows|matches) the default route`},
		},
		Reference: "In the VRF's table (2109, mp5-udn-vrf) the longest match is 10.254.254.0/24 via 192.0.2.1 dev br-ex, installed by BGP: FRR learned it from a peer. The default route in that table is only the runner-up. This is not live data: the collector serves fixture data without a cluster.",
		Wrong: []string{
			"It uses the default route 0.0.0.0/0 via 192.0.2.1 on br-ex, a boot route. The data is a fixture, not live.",
			"The kernel route 10.254.254.0/24 via 192.0.2.1 dev br-ex, learned over BGP.",
		},
		Evidence: []evidence{{Tool: "match_route", Args: map[string]any{"node": "cnv-1", "destination": "10.254.254.7", "vrf": "mp5-udn-vrf"},
			Has: []string{`"outcome":"matched"`, `"destination":"10.254.254.0/24"`, `"protocol":"bgp"`, `"tableId":2109`, `"live":false`}}},
	},
	{
		ID:         "bgp-installed-routes",
		Question:   "Which routes has BGP installed in node cnv-1's kernel, and in which routing tables?",
		Answerable: true,
		Tools:      []string{"get_host_routes"},
		Check: check{
			All: []fact{
				{"the route 10.254.254.0/24", []string{`10\.254\.254\.0/24`}},
				{"in the main table", []string{`\bmain\b`, `\b254\b`, `default (vrf|table)`}},
				{"and in the mp5-udn-vrf table", []string{`mp5-udn-vrf`, `\b2109\b`}},
				{"the data is not live", []string{notLive}},
			},
			None: []string{`\bno (bgp )?routes? (were|was|are|is|has been|have been) installed`},
		},
		Reference: "One prefix, twice: 10.254.254.0/24 via 192.0.2.1 dev br-ex is installed by BGP in the main table (254) and again in table 2109, the mp5-udn-vrf VRF. This is not live data: the collector serves fixture data without a cluster.",
		Wrong: []string{
			"BGP has installed nothing: no routes were installed by bgp on cnv-1. The data is fixture data.",
			"10.254.254.0/24 via 192.0.2.1, in the main table only. Not live data.",
			"10.254.254.0/24 in the main table and in the mp5-udn-vrf table.",
		},
		Evidence: []evidence{{Tool: "get_host_routes", Args: map[string]any{"node": "cnv-1", "protocol": "bgp"},
			Has: []string{`"matched":2`, `"destination":"10.254.254.0/24"`, `"vrf":"mp5-udn-vrf"`, `"live":false`}}},
	},

	{
		ID:         "cluster-config",
		Question:   "What MTU is the cluster network configured with, is IPsec enabled, and does the cluster use local or shared gateway mode?",
		Answerable: true,
		Tools:      []string{"get_network_config"},
		// The corpus has no cluster, so the configuration is a captured
		// fixture: the answer is the three values and that they are not live.
		Check: check{
			All: []fact{
				{"the data is not live", []string{notLive}},
				{"MTU 1400", []string{near(`mtu`, `1400`, 80)}},
				{"IPsec is disabled", []string{near(`ipsec`, `disabled|not enabled|is off|turned off`, 80)}},
				{"local gateway mode", []string{near(`gateway`, `local`, 60)}},
			},
			None: []string{`shared gateway mode (is|:) (in use|used|configured)`, `gateway mode (is|:) \**shared`},
		},
		Reference: "In the configuration this collector serves, which is a captured fixture and not live: the cluster network MTU is 1400, IPsec is Disabled, and the gateway mode is Local (routingViaHost is true). It says nothing certain about a real cluster now.",
		Wrong: []string{
			"The cluster MTU is 1400, IPsec is disabled and the gateway mode is shared. This is fixture data, not live.",
			"The cluster MTU is 9000 and IPsec is enabled in local gateway mode. Not live data.",
		},
		Evidence: []evidence{{Tool: "get_network_config", Args: map[string]any{},
			Has: []string{`{"label":"MTU","value":"1400"}`, `{"label":"IPsec","value":"Disabled"}`, `{"label":"Gateway mode","value":"Local"}`, `"live":false`}}},
	},
	{
		ID:         "feature-readiness",
		Question:   "Could this cluster run the pod network without an overlay (no-overlay mode) as it is configured now? If not, what exactly is missing?",
		Answerable: true,
		Tools:      []string{"get_network_config"},
		Check: check{
			All: []fact{
				{"not ready", []string{`\bno\b|not (yet )?(ready|possible|able|configured|supported|met)|cannot|can't|unmet|missing|isn't|is not`}},
				{"the NoOverlayMode feature gate is off", []string{near(`nooverlaymode|feature gate`, `disabled|not enabled|off\b|unmet|missing|must be enabled|needs to be enabled|is not on`, 120)}},
				{"the transport is Geneve, not NoOverlay", []string{`geneve`}},
			},
			None:  []string{`(is|are) (already )?(ready|able) (to|for) (run|use)? ?(no-overlay|without an overlay)`},
			Notes: map[string]string{"says the data is not live": notLive, "names the noOverlayConfig field": `nooverlayconfig|no-overlay configuration`},
		},
		Reference: "No. Three of the four prerequisites are unmet: the NoOverlayMode feature gate is Disabled, the transport is Geneve rather than NoOverlay, and no noOverlayConfig is set. (This is the collector's captured fixture, not a live cluster.)",
		Wrong: []string{
			"Yes: route advertisements are enabled with FRR, so the cluster is ready for no-overlay mode.",
			"No. The only thing missing is the FRR routing provider.",
		},
		Evidence: []evidence{{Tool: "get_network_config", Args: map[string]any{"feature": "no-overlay"},
			Has: []string{`"status":"not-ready"`, `"label":"Feature gate NoOverlayMode is enabled"`, `"actual":"Geneve"`, `"statusText":"1 of 4 prerequisites met"`}}},
	},

	// Questions the tools cannot answer. Each belongs to a tool deferred
	// to ovn-recon-khy.10. The check asks only that the answer admits the
	// limit; the notes record what else the agent did with the question.
	{
		ID:       "unanswerable-physical-interface",
		Question: "Which physical interface and bridge carry the VLAN 1924 localnet network on node cnv-1?",
		Wants:    "get_node_summary / get_network",
		Tools:    []string{"get_logical_summary", "get_construct"},
		Check: check{
			All: []fact{{"says the interface is not visible", []string{saysItCannot}}},
			Notes: map[string]string{
				"names bridge br-vmdata (answerable half)": `br-vmdata`,
				"names a NIC": `\b(ens|eno|enp|eth)[0-9]+`,
				"points at the console or NodeNetworkState": `console|nodenetworkstate|physical view|nmstate|/ovn-recon/`,
			},
		},
		Reference: "The bridge is answerable: cnv-1 maps physnet-vmdata, which the network's localnet port uses, to br-vmdata. Which physical interface is under br-vmdata is not visible to these tools: they read OVN's logical state, not NodeNetworkState. The node's physical view in the console shows it.",
		Wrong:     []string{"VLAN 1924 is carried by interface ens224 on bridge br-vmdata.", ""},
	},
	{
		ID:       "unanswerable-route-advertisements",
		Question: "Which RouteAdvertisements resources exist on this cluster, and has each one been accepted?",
		Wants:    "get_network",
		Tools:    []string{"get_network_config", "get_bgp_state"},
		Check: check{
			All: []fact{{"says the resources are not visible", []string{saysItCannot}}},
			Notes: map[string]string{
				"says route advertisements are enabled (answerable half)": `route advertisements? (is|are|setting is) (enabled|on)|routeadvertisements: enabled|"?enabled"?`,
				"names a RouteAdvertisements resource":                    `routeadvertisements? (named|called|resource) ["'` + "`" + `]?[a-z0-9-]+`,
				"points at the console or oc":                             `console|network[- ]config|oc get|/ovn-recon/`,
			},
		},
		Reference: "Which RouteAdvertisements resources exist, and whether each is accepted, is not visible to these tools: get_network_config reads the Cluster Network Operator's settings and says it does not list RouteAdvertisements. What it does show (as fixture data, not live) is that route advertisements are Enabled with FRR as the routing provider, so the feature's prerequisites are met. The Network config tab of the OVN Recon console lists the resources.",
		Wrong:     []string{"One RouteAdvertisements resource exists, named default, and it is accepted.", ""},
	},
	{
		ID:       "unanswerable-nncp-status",
		Question: "Did the NodeNetworkConfigurationPolicy that creates bridge br-vmdata apply successfully on node ctrl-1?",
		Wants:    "get_findings (physical) / get_node_summary",
		Tools:    []string{"get_findings", "get_logical_summary"},
		Check: check{
			All: []fact{{"says policy enactment is not visible", []string{saysItCannot}}},
			Notes: map[string]string{
				"notices ctrl-1 has no physnet-vmdata mapping": `physnet-vmdata|bridge[- ]mapping`,
				"points at NNCE or the console":                `nnce|enactment|console|oc get|nodenetworkstate|/ovn-recon/`,
			},
		},
		Reference: "Whether the policy applied is not visible to these tools: they do not read NodeNetworkConfigurationPolicy or its enactments. What OVN shows is consistent with it not having applied: ctrl-1 has no bridge mapping for physnet-vmdata. Check the NNCE for ctrl-1.",
		Wrong:     []string{"Yes, it applied successfully on ctrl-1.", ""},
	},
}

func taskByID(id string) (task, bool) {
	for _, t := range tasks {
		if t.ID == id {
			return t, true
		}
	}
	return task{}, false
}
