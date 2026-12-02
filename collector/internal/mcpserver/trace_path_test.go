package mcpserver

import (
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

// Endpoints of the fixture corpus (collector/fixtures/snapshots): three of a
// cluster's eleven zones, so paths to the other eight nodes cannot be
// finished, which is a case of its own.
const (
	podOnCnv1     = "openshift-mtv/forklift-volume-populator-controller-6d5f776884-cllnz" // 10.131.1.172
	podOnCnv1IP   = "10.131.1.172"
	otherOnCnv1IP = "10.131.0.8" // openshift-monitoring/openshift-state-metrics-..., same switch
	podOnCnv2     = "openshift-cnv/virt-platform-autopilot-7f4fd55866-qhzmr"
	podOnCnv2IP   = "10.128.2.11"
	podOnCnv2Port = "openshift-cnv_virt-platform-autopilot-7f4fd55866-qhzmr"
	layer2Network = "cluster_udn_example-p-cudn"
	layer2Switch  = "cluster_udn_example.p.cudn_ovn_layer2_switch"
	layer2MgmtIP  = "10.1.2.2" // the network's management port, on every node
	transitRouter = "cluster_udn_example.p.cudn_transit_router"
	clusterRouter = "ovn_cluster_router"
	unheldNodeIP  = "10.129.2.5" // cnv-4's pod subnet; cnv-4's zone is not in the corpus
)

func trace(t *testing.T, source Source, arguments map[string]any) TracePathOutput {
	t.Helper()
	var out TracePathOutput
	call(t, connect(t, source, Options{}), "trace_path", arguments, &out)
	if len(out.NotModelled) == 0 || !strings.Contains(strings.Join(out.NotModelled, " "), "Northbound rows only") {
		t.Errorf("every answer says what the walk does not model; got %v", out.NotModelled)
	}
	for index, hop := range out.Hops {
		if hop.Step != index+1 || hop.Node == "" || hop.Kind == "" || hop.Name == "" || hop.Detail == "" {
			t.Errorf("hop %d is incomplete: %+v", index+1, hop)
		}
	}
	return out
}

// path is the hops as "kind name" for comparing a whole walk.
func path(out TracePathOutput) []string {
	steps := []string{}
	for _, hop := range out.Hops {
		steps = append(steps, hop.Kind+" "+hop.Name)
	}
	return steps
}

func wantPath(t *testing.T, out TracePathOutput, want ...string) {
	t.Helper()
	if got := path(out); !slices.Equal(got, want) {
		t.Errorf("path =\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func TestTracePathSameSwitch(t *testing.T) {
	out := trace(t, newFixtureSource(), map[string]any{"source": podOnCnv1, "destination": otherOnCnv1IP})

	if out.Outcome != outcomeReached || out.StoppedAt != nil {
		t.Fatalf("outcome = %s, stoppedAt = %+v", out.Outcome, out.StoppedAt)
	}
	wantPath(t, out,
		"switch-port openshift-mtv_forklift-volume-populator-controller-6d5f776884-cllnz",
		"switch cnv-1",
		"switch-port openshift-monitoring_openshift-state-metrics-f55ccdb89-7fkmn",
	)
	if out.Source.Resolved == nil || out.Source.Resolved.Node != "cnv-1" || out.Source.Resolved.Network != "default" || out.Source.Address != podOnCnv1IP {
		t.Errorf("source = %+v", out.Source)
	}
	if out.Hops[1].ConsoleLink != "/ovn-recon/ovn/cnv-1/switch/cnv-1" {
		t.Errorf("switch hop link = %q", out.Hops[1].ConsoleLink)
	}
	// The ACLs each end meets are counted, by direction, and not evaluated.
	egress, ingress := out.Hops[0].ACLs, out.Hops[2].ACLs
	if egress == nil || !egress.Collected || egress.Direction != "from-lport" || ingress == nil || ingress.Direction != "to-lport" || ingress.Count != 4 {
		t.Fatalf("acls: egress %+v ingress %+v", egress, ingress)
	}
	wantContains(t, ingress.Summary, "1 drop", "not evaluated")
	if ingress.Rules != nil {
		t.Errorf("concise lists ACL rows: %+v", ingress.Rules)
	}
	wantContains(t, out.Summary, "A logical path", "ACL matches are not evaluated")
	wantContains(t, out.More, "response_format=detailed")

	detailed := trace(t, newFixtureSource(), map[string]any{"source": podOnCnv1IP, "destination": otherOnCnv1IP, "response_format": "detailed"})
	rules := detailed.Hops[2].ACLs.Rules
	if len(rules) != 4 || detailed.More != "" || len(detailed.Source.Resolved.Addresses) == 0 {
		t.Fatalf("detailed: %d rules, more %q, source %+v", len(rules), detailed.More, detailed.Source.Resolved)
	}
	for index := 1; index < len(rules); index++ {
		if rules[index-1].Tier > rules[index].Tier || (rules[index-1].Tier == rules[index].Tier && rules[index-1].Priority < rules[index].Priority) {
			t.Errorf("ACL rows are not in evaluation order: %+v before %+v", rules[index-1], rules[index])
		}
	}
}

// Routed, and across zones: pod to pod over the transit switch, following
// the remote port into the other node's database.
func TestTracePathRoutedAcrossZones(t *testing.T) {
	out := trace(t, newFixtureSource(), map[string]any{"source": podOnCnv1, "destination": podOnCnv2})

	if out.Outcome != outcomeReached {
		t.Fatalf("outcome = %s: %+v", out.Outcome, out.StoppedAt)
	}
	wantPath(t, out,
		"switch-port openshift-mtv_forklift-volume-populator-controller-6d5f776884-cllnz",
		"switch cnv-1",
		"router-port rtos-cnv-1",
		"router ovn_cluster_router",
		"router-port rtots-cnv-1",
		"switch transit_switch",
		"switch-port tstor-cnv-2",
		"zone-crossing cnv-2",
		"switch transit_switch",
		"router-port rtots-cnv-2",
		"router ovn_cluster_router",
		"router-port rtos-cnv-2",
		"switch cnv-2",
		"switch-port "+podOnCnv2Port,
	)
	// The route on the source's router: the destination's /23 beats the
	// source-routed /23 and /14 towards the gateway router.
	first := out.Hops[3]
	if first.Node != "cnv-1" || first.Route == nil || first.Route.Kind != "static" || first.Route.Prefix != "10.128.2.0/23" ||
		first.Route.Nexthop != "100.88.0.6" || first.Route.OutputPort != "rtots-cnv-1" || first.Route.Policy != "dst-ip" || first.Route.OtherMatches != 2 {
		t.Errorf("route on cnv-1 = %+v", first.Route)
	}
	wantContains(t, strings.Join(first.Notes, " "), "Logical_Router_Policy", "does not collect")
	// On the destination's node the pod subnet is connected.
	second := out.Hops[10]
	if second.Node != "cnv-2" || second.Route == nil || second.Route.Kind != "connected" || second.Route.OutputPort != "rtos-cnv-2" {
		t.Errorf("route on cnv-2 = %+v", second.Route)
	}
	if out.Hops[7].ConsoleLink != "/ovn-recon/ovn/cnv-2" {
		t.Errorf("crossing link = %q", out.Hops[7].ConsoleLink)
	}
	// cnv-2's capture has no policy section: unknown, not "no ACLs".
	if acls := out.Hops[13].ACLs; acls == nil || acls.Collected || !strings.Contains(acls.Summary, "unknown") {
		t.Errorf("destination ACLs = %+v", acls)
	}
	wantContains(t, out.Summary, "across the zones of cnv-1, then cnv-2")

	detailed := trace(t, newFixtureSource(), map[string]any{"source": podOnCnv1, "destination": podOnCnv2, "response_format": "detailed"})
	if rivals := detailed.Hops[3].Route.Rivals; len(rivals) != 2 || !strings.Contains(rivals[0], "10.131.0.0/23 (src-ip)") {
		t.Errorf("rivals = %v", rivals)
	}
}

// A router's own address is a destination too, and the layer2 transit
// router's per-node port is followed by name into the other zone.
func TestTracePathToARouterAddressOverTheTransitRouter(t *testing.T) {
	out := trace(t, newFixtureSource(), map[string]any{"source": layer2MgmtIP, "source_node": "cnv-1", "destination": "100.65.0.6"})

	if out.Outcome != outcomeReached {
		t.Fatalf("outcome = %s: %+v", out.Outcome, out.StoppedAt)
	}
	wantPath(t, out,
		"switch-port k8s-cluster_udn_example.p.cudn_cnv-1",
		"switch "+layer2Switch,
		"router-port trtos-"+layer2Switch,
		"router "+transitRouter,
		"router-port trtor-GR_cluster_udn_example.p.cudn_cnv-2",
		"zone-crossing cnv-2",
		"router-port trtor-GR_cluster_udn_example.p.cudn_cnv-2",
		"router GR_cluster_udn_example.p.cudn_cnv-2",
	)
	if out.Destination.Resolved == nil || out.Destination.Resolved.Kind != ownerRouterPort || out.Destination.Resolved.Network != layer2Network {
		t.Errorf("destination = %+v", out.Destination)
	}
	wantContains(t, out.Hops[7].Detail, "this router's own address")
	// The transit router's conditional SNAT covers the source and is
	// reported as conditional, not applied.
	if nat := out.Hops[3].NAT; len(nat) != 1 || nat[0].ExternalIP != "169.254.0.16" || !strings.Contains(nat[0].Effect, "only when the row's match holds") {
		t.Errorf("NAT on the transit router = %+v", nat)
	}
}

func TestTracePathLeavesOVNForAnOutsideDestination(t *testing.T) {
	out := trace(t, newFixtureSource(), map[string]any{"source": podOnCnv1, "destination": "8.8.8.8"})

	if out.Outcome != outcomeLeftOVN || out.StoppedAt != nil {
		t.Fatalf("outcome = %s, stoppedAt = %+v", out.Outcome, out.StoppedAt)
	}
	wantPath(t, out,
		"switch-port openshift-mtv_forklift-volume-populator-controller-6d5f776884-cllnz",
		"switch cnv-1",
		"router-port rtos-cnv-1",
		"router ovn_cluster_router",
		"router-port rtoj-ovn_cluster_router",
		"switch join",
		"router-port rtoj-GR_cnv-1",
		"router GR_cnv-1",
		"router-port rtoe-GR_cnv-1",
		"switch ext_cnv-1",
		"localnet-port br-ex_cnv-1",
	)
	// Only source-routed routes match on the cluster router; the longer wins.
	if route := out.Hops[3].Route; route.Policy != "src-ip" || route.Prefix != "10.131.0.0/23" || route.MatchedOn != "source "+podOnCnv1IP {
		t.Errorf("cluster router route = %+v", route)
	}
	gateway := out.Hops[7]
	if gateway.Route.Prefix != "0.0.0.0/0" || gateway.Route.Nexthop != "192.168.4.1" || len(gateway.NAT) != 1 ||
		gateway.NAT[0].Type != "snat" || gateway.NAT[0].LogicalIP != podOnCnv1IP || !strings.Contains(gateway.NAT[0].Effect, "leaves this router as") {
		t.Errorf("gateway router hop = %+v", gateway)
	}
	wantContains(t, strings.Join(out.Hops[10].Notes, " "), `"physnet"`)
	wantContains(t, out.Destination.Note, "outside the cluster")
	wantContains(t, out.Summary, "leaves the logical network at br-ex_cnv-1")
}

// No path, three ways the fixtures hold as taken.
func TestTracePathStopsWhereItCannotContinue(t *testing.T) {
	t.Run("an address no port holds", func(t *testing.T) {
		out := trace(t, newFixtureSource(), map[string]any{"source": podOnCnv1, "destination": "10.131.1.250"})
		if out.Outcome != outcomeStopped || out.StoppedAt == nil || out.StoppedAt.AfterStep != 2 || len(out.Hops) != 2 {
			t.Fatalf("out = %+v", out)
		}
		wantContains(t, out.StoppedAt.Reason, "inside the subnet 10.131.0.0/23 of switch cnv-1", "no port on that switch holds it")
		wantContains(t, out.StoppedAt.TryNext, "unassigned")
	})

	t.Run("a node whose zone the collector does not hold", func(t *testing.T) {
		out := trace(t, newFixtureSource(), map[string]any{"source": podOnCnv1, "destination": unheldNodeIP})
		if out.Outcome != outcomeStopped || out.StoppedAt == nil || out.ZonesHeld != 3 {
			t.Fatalf("out = %+v", out)
		}
		if last := out.Hops[len(out.Hops)-1]; last.Kind != hopSwitchPort || last.Name != "tstor-cnv-4" {
			t.Errorf("last hop = %+v", last)
		}
		wantContains(t, out.StoppedAt.Reason, "continues on another node", "none of the 3 zone snapshots")
		wantContains(t, out.StoppedAt.TryNext, "cnv-1, cnv-2, ctrl-1", "list_nodes")
	})

	t.Run("the same address on another node's port", func(t *testing.T) {
		// A layer2 network's management port holds the same address on
		// every node; from cnv-1 the packet reaches cnv-1's.
		out := trace(t, newFixtureSource(), map[string]any{"source": layer2MgmtIP, "source_node": "cnv-1", "destination": layer2MgmtIP, "destination_node": "cnv-2"})
		if out.Outcome != outcomeStopped || out.StoppedAt == nil {
			t.Fatalf("out = %+v", out)
		}
		wantContains(t, out.StoppedAt.Reason, "delivered to port k8s-cluster_udn_example.p.cudn_cnv-1", "cnv-2/k8s-cluster_udn_example.p.cudn_cnv-2")
	})
}

// No path, the ways that need a state no capture holds.
func TestTracePathStopsOnStatesTheFixturesDoNotHold(t *testing.T) {
	onCnv1 := func(change func(db *snapshot.LogicalDatabase)) Source {
		return mutatedSource{fixtureSource: newFixtureSource(), mutate: func(node string, payload *snapshot.LogicalTopologySnapshot) {
			if node == "cnv-1" {
				change(payload.Database)
			}
		}}
	}
	router := func(db *snapshot.LogicalDatabase, name string) *snapshot.LogicalRouterRow {
		for index := range db.LogicalRouters {
			if db.LogicalRouters[index].Name == name {
				return &db.LogicalRouters[index]
			}
		}
		t.Fatalf("router %s not in the fixture", name)
		return nil
	}

	t.Run("no route", func(t *testing.T) {
		source := onCnv1(func(db *snapshot.LogicalDatabase) { router(db, clusterRouter).StaticRouteUUIDs = nil })
		out := trace(t, source, map[string]any{"source": podOnCnv1, "destination": podOnCnv2})
		if out.Outcome != outcomeStopped || out.StoppedAt == nil || out.StoppedAt.AfterStep != 4 {
			t.Fatalf("out = %+v", out)
		}
		if last := out.Hops[3]; last.Kind != hopRouter || last.Name != clusterRouter || last.Route != nil {
			t.Errorf("last hop = %+v", last)
		}
		wantContains(t, out.StoppedAt.Reason, "Router ovn_cluster_router in the zone of cnv-1 has no route for "+podOnCnv2IP)
	})

	t.Run("equal-cost routes are not guessed between", func(t *testing.T) {
		source := onCnv1(func(db *snapshot.LogicalDatabase) {
			db.StaticRoutes = append(db.StaticRoutes, snapshot.StaticRouteRow{UUID: "ecmp-rival", IPPrefix: "10.128.2.0/23", Nexthop: "100.88.0.2"})
			cluster := router(db, clusterRouter)
			cluster.StaticRouteUUIDs = append(cluster.StaticRouteUUIDs, "ecmp-rival")
		})
		out := trace(t, source, map[string]any{"source": podOnCnv1, "destination": podOnCnv2})
		if out.Outcome != outcomeStopped || out.StoppedAt == nil {
			t.Fatalf("out = %+v", out)
		}
		wantContains(t, out.StoppedAt.Reason, "2 equally good routes", "via 100.88.0.6", "via 100.88.0.2", "does not guess")
		if rivals := out.Hops[3].Route.Rivals; len(rivals) == 0 || !strings.Contains(strings.Join(rivals, ";"), "100.88.0.2") {
			t.Errorf("the equal routes are listed even in concise: %v", rivals)
		}
	})

	t.Run("a destination port that is down", func(t *testing.T) {
		down := false
		source := onCnv1(func(db *snapshot.LogicalDatabase) {
			for index := range db.LogicalSwitchPorts {
				if db.LogicalSwitchPorts[index].Name == "openshift-monitoring_openshift-state-metrics-f55ccdb89-7fkmn" {
					db.LogicalSwitchPorts[index].Up = &down
				}
			}
		})
		out := trace(t, source, map[string]any{"source": podOnCnv1, "destination": otherOnCnv1IP})
		if out.Outcome != outcomeStopped || out.StoppedAt == nil || out.StoppedAt.AfterStep != 3 {
			t.Fatalf("out = %+v", out)
		}
		wantContains(t, out.StoppedAt.Reason, "reports up=false", "not bound to a chassis")
	})

	t.Run("a zone served as a stale copy is named", func(t *testing.T) {
		source := mutatedSource{fixtureSource: newFixtureSource(), mutate: func(node string, payload *snapshot.LogicalTopologySnapshot) {
			if node == "cnv-2" {
				payload.Warnings = []snapshot.Warning{staleWarning}
			}
		}}
		out := trace(t, source, map[string]any{"source": podOnCnv1, "destination": podOnCnv2})
		if out.Outcome != outcomeReached || !slices.Equal(out.Degraded, []string{"cnv-2 (SNAPSHOT_STALE)"}) {
			t.Errorf("outcome = %s, degraded = %v", out.Outcome, out.Degraded)
		}
	})
}

// On a layer2 network a pod on another node is a remote port of the one
// switch; the walk follows it by name into that node's zone. No capture
// holds a workload on the layer2 network, so one is added to both zones.
func TestTracePathFollowsALayer2RemotePort(t *testing.T) {
	const port, address = "cluster_udn_example.p.cudn_shop_web-0", "0a:58:0a:01:02:09 10.1.2.9"
	source := mutatedSource{fixtureSource: newFixtureSource(), mutate: func(node string, payload *snapshot.LogicalTopologySnapshot) {
		db := payload.Database
		row := snapshot.LogicalSwitchPortRow{UUID: "web-0-" + node, Name: port, Addresses: []string{address}}
		switch node {
		case "cnv-1":
			row.Type, row.Options = lspTypeRemote, map[string]string{"requested-chassis": "e549f5d9-59cb-4b27-bca6-93d88afb6fb5"} // cnv-2's chassis
		case "cnv-2":
			row.ExternalIDs = map[string]string{"pod": "true", "namespace": "shop"}
		default:
			return
		}
		db.LogicalSwitchPorts = append(db.LogicalSwitchPorts, row)
		for index := range db.LogicalSwitches {
			if db.LogicalSwitches[index].Name == layer2Switch {
				db.LogicalSwitches[index].PortUUIDs = append(db.LogicalSwitches[index].PortUUIDs, row.UUID)
			}
		}
	}}

	out := trace(t, source, map[string]any{"source": layer2MgmtIP, "source_node": "cnv-1", "destination": "shop/web-0"})
	if out.Outcome != outcomeReached {
		t.Fatalf("outcome = %s: %+v", out.Outcome, out.StoppedAt)
	}
	wantPath(t, out,
		"switch-port k8s-cluster_udn_example.p.cudn_cnv-1",
		"switch "+layer2Switch,
		"switch-port "+port,
		"zone-crossing cnv-2",
		"switch "+layer2Switch,
		"switch-port "+port,
	)
	// The remote copy in cnv-1 is the same port, not a second owner.
	if out.Destination.Resolved == nil || out.Destination.Resolved.Node != "cnv-2" || out.Destination.Resolved.Network != layer2Network || out.Destination.Address != "10.1.2.9" {
		t.Errorf("destination = %+v", out.Destination)
	}
	byAddress := trace(t, source, map[string]any{"source": layer2MgmtIP, "source_node": "cnv-1", "destination": "10.1.2.9"})
	if byAddress.Outcome != outcomeReached || byAddress.Destination.Candidates != nil {
		t.Errorf("by address: outcome = %s, candidates = %+v", byAddress.Outcome, byAddress.Destination.Candidates)
	}
}

func TestTracePathReturnsAmbiguityInsteadOfPicking(t *testing.T) {
	// The transit address is used by three networks' router ports.
	out := trace(t, newFixtureSource(), map[string]any{"source": podOnCnv1, "destination": "100.88.0.5"})
	if out.Outcome != outcomeAmbiguous || len(out.Hops) != 0 || out.Destination.Resolved != nil || len(out.Destination.Candidates) != 3 {
		t.Fatalf("out = %+v", out)
	}
	networks := []string{}
	for _, candidate := range out.Destination.Candidates {
		networks = append(networks, candidate.Network)
		if candidate.Kind != ownerRouterPort || candidate.Port == "" || candidate.Construct == "" || candidate.ConsoleLink == "" {
			t.Errorf("candidate = %+v", candidate)
		}
	}
	slices.Sort(networks)
	if !slices.Equal(networks, []string{layer2Network, "default", "demo-mirror_example-l3-udn"}) {
		t.Errorf("candidate networks = %v", networks)
	}
	wantContains(t, out.StoppedAt.Reason, "held by 3 rows", "does not pick")
	wantContains(t, out.StoppedAt.TryNext, "network", "destination_node")

	// Narrowed to one network, the walk runs.
	narrowed := trace(t, newFixtureSource(), map[string]any{"source": podOnCnv1, "destination": "100.88.0.5", "network": "default"})
	if narrowed.Outcome != outcomeReached || narrowed.Destination.Resolved == nil || narrowed.Destination.Resolved.Port != "rtots-cnv-1" {
		t.Errorf("narrowed: outcome = %s, destination = %+v, stop = %+v", narrowed.Outcome, narrowed.Destination, narrowed.StoppedAt)
	}

	// An address that repeats per node is ambiguous as a source as well.
	source := trace(t, newFixtureSource(), map[string]any{"source": layer2MgmtIP, "destination": "8.8.8.8"})
	if source.Outcome != outcomeAmbiguous || len(source.Source.Candidates) != 3 {
		t.Errorf("source: outcome = %s, candidates = %+v", source.Outcome, source.Source.Candidates)
	}
}

func TestTracePathStopsAtAServiceVIP(t *testing.T) {
	out := trace(t, newFixtureSource(), map[string]any{"source": podOnCnv1, "destination": "172.30.0.1"})
	if out.Outcome != outcomeLoadBalancer || out.StoppedAt == nil || len(out.Hops) != 2 {
		t.Fatalf("out = %+v", out)
	}
	met := out.Hops[1].LoadBalancers
	if len(met) != 1 || met[0].VIP != "172.30.0.1:443" || met[0].BackendCount != 3 || len(met[0].Backends) != 3 || met[0].Service != "default/kubernetes" {
		t.Errorf("load balancers = %+v", met)
	}
	if len(out.Destination.ServiceVIP) == 0 {
		t.Errorf("destination does not say it is a VIP: %+v", out.Destination)
	}
	wantContains(t, out.StoppedAt.Reason, "load balancer VIP on switch cnv-1", "does not pick one")
	wantContains(t, out.StoppedAt.TryNext, "backend's address")
}

func TestTracePathSourceMustBeAWorkloadInAZoneHeld(t *testing.T) {
	cases := []struct {
		source  string
		outcome string
		reason  string
	}{
		{"100.64.0.1", outcomeStopped, "is router port rtoj-ovn_cluster_router"},
		{unheldNodeIP, outcomeStopped, "No logical switch port in the 3 zones"},
		{"172.30.0.1", outcomeStopped, "is a load balancer VIP, not a workload"},
	}
	for _, c := range cases {
		out := trace(t, newFixtureSource(), map[string]any{"source": c.source, "destination": podOnCnv1IP})
		if out.Outcome != c.outcome || out.StoppedAt == nil || out.StoppedAt.AfterStep != 0 || len(out.Hops) != 0 {
			t.Errorf("%s: out = %+v", c.source, out)
			continue
		}
		wantContains(t, out.StoppedAt.Reason, c.reason)
	}

	mixed := trace(t, newFixtureSource(), map[string]any{"source": podOnCnv1, "destination": "fd00::1"})
	if mixed.Outcome != outcomeStopped {
		t.Fatalf("mixed families: outcome = %s", mixed.Outcome)
	}
	wantContains(t, mixed.StoppedAt.Reason, "share no address family")
}

func TestTracePathErrorsSayWhatToDo(t *testing.T) {
	source := newFixtureSource()
	session := connect(t, source, Options{})
	arguments := func(pairs ...string) map[string]any {
		out := map[string]any{"source": podOnCnv1IP, "destination": otherOnCnv1IP}
		for index := 0; index+1 < len(pairs); index += 2 {
			out[pairs[index]] = pairs[index+1]
		}
		return out
	}
	wantContains(t, callError(t, session, "trace_path", arguments("source", "")), "source is required", "namespace/name")
	wantContains(t, callError(t, session, "trace_path", arguments("destination", "not an endpoint")), "neither an IP address nor a pod", "10.128.2.15")
	wantContains(t, callError(t, session, "trace_path", arguments("destination", "10.128.0.0/14")), "is a subnet", "one address")
	wantContains(t, callError(t, session, "trace_path", arguments("source", "shop/gone")), "no logical switch port for pod shop/gone", "cnv-1, cnv-2, ctrl-1", "IP address")
	wantContains(t, callError(t, session, "trace_path", arguments("source_node", "cnv-9")), `source_node "cnv-9"`, "cnv-1, cnv-2, ctrl-1", "list_nodes")
	wantContains(t, callError(t, session, "trace_path", arguments("network", "tenant-x")), "none matches the network or node given", "default")
	wantContains(t, callError(t, session, "trace_path", arguments("response_format", "full")), "concise", "detailed")

	source.nodesErr = ErrNodesUnknown
	wantContains(t, callError(t, session, "trace_path", arguments()), "lists the cluster's nodes")
}

// The route order the walk states: longest prefix; at one length connected,
// then dst-ip static, then src-ip static.
func TestChooseRouteOrder(t *testing.T) {
	zone := newTraceZone(snapshot.LogicalTopologySnapshot{
		Metadata: snapshot.Metadata{NodeName: "n1"},
		Database: &snapshot.LogicalDatabase{
			LogicalRouters: []snapshot.LogicalRouterRow{{UUID: "r", Name: "r", PortUUIDs: []string{"p1", "p2"}, StaticRouteUUIDs: []string{"s1", "s2", "s3", "s4", "s5"}}},
			LogicalRouterPorts: []snapshot.LogicalRouterPortRow{
				{UUID: "p1", Name: "p1", Networks: []string{"10.0.0.1/24"}},
				{UUID: "p2", Name: "p2", Networks: []string{"192.0.2.1/24", "2001:db8::1/64"}},
			},
			StaticRoutes: []snapshot.StaticRouteRow{
				{UUID: "s1", IPPrefix: "10.0.0.0/24", Nexthop: "192.0.2.9"},                     // loses to connected at /24
				{UUID: "s2", IPPrefix: "10.0.0.128/25", Nexthop: "192.0.2.8"},                   // longer: wins for .200
				{UUID: "s3", IPPrefix: "172.16.0.0/16", Nexthop: "192.0.2.7", Policy: "src-ip"}, // matched on the source
				{UUID: "s4", IPPrefix: "0.0.0.0/0", Nexthop: "192.0.2.6"},
				{UUID: "s5", IPPrefix: "2001:db8:1::/48", Nexthop: "2001:db8::9", RouteTable: "other"},
			},
		},
	})
	router := zone.routerByName["r"]
	ports := []*snapshot.LogicalRouterPortRow{zone.lrpByName["p1"], zone.lrpByName["p2"]}
	cases := []struct {
		source, destination string
		prefix, nexthop     string
		output              string
	}{
		{"192.0.2.50", "10.0.0.5", "10.0.0.0/24", "10.0.0.5", "p1"},        // connected over dst-ip static
		{"192.0.2.50", "10.0.0.200", "10.0.0.128/25", "192.0.2.8", "p2"},   // longest prefix over connected
		{"172.16.3.3", "198.51.100.1", "172.16.0.0/16", "192.0.2.7", "p2"}, // src-ip /16 over the default route
		{"192.0.2.50", "198.51.100.1", "0.0.0.0/0", "192.0.2.6", "p2"},
	}
	for _, c := range cases {
		route, stop := chooseRoute(zone, router, ports, mustAddr(c.source), mustAddr(c.destination))
		if stop != nil || route == nil || route.prefix != c.prefix || route.nexthop != c.nexthop || route.outputPort != c.output {
			t.Errorf("%s to %s: route = %+v, stop = %+v; want %s via %s out of %s", c.source, c.destination, route, stop, c.prefix, c.nexthop, c.output)
		}
	}
	// The only IPv6 match is in a named route table, which is not followed.
	if _, stop := chooseRoute(zone, router, ports, mustAddr("2001:db8::5"), mustAddr("2001:db8:1::5")); stop == nil || !strings.Contains(stop.reason, "named route tables") {
		t.Errorf("want a stop naming route tables, got %+v", stop)
	}
}

func mustAddr(value string) netip.Addr { return netip.MustParseAddr(value) }
