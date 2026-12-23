package mcpserver

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

// The tools over the collector's per-node runtime reads (ovn-recon-khy.12).

func int64p(value int64) *int64 { return &value }

// ---------------------------------------------------------- get_bgp_state

func TestGetBGPStateOverTheFixturesSaysItIsNotLive(t *testing.T) {
	session := connect(t, newFixtureSource(), Options{ConsoleURL: "https://console.example.com"})

	var output GetBGPStateOutput
	result := call(t, session, "get_bgp_state", map[string]any{"node": "cnv-1"}, &output)
	if output.Live || !output.Available || !strings.HasPrefix(output.Provenance, "NOT LIVE") || !strings.HasPrefix(output.Summary, "Not live data. ") {
		t.Errorf("live=%v available=%v provenance=%q summary=%q", output.Live, output.Available, output.Provenance, output.Summary)
	}
	wantContains(t, output.Summary, "1 BGP sessions in 2 VRFs, all Established")
	if output.Total != 2 || len(output.VRFs) != 2 || output.VRFs[0].Name != "default" || output.VRFs[1].Name != "mp5-udn-vrf" {
		t.Fatalf("vrfs = %s", dump(output.VRFs))
	}
	vrf := output.VRFs[0]
	if vrf.LocalAS != 65002 || vrf.TotalRoutes != 2 || len(vrf.Routes) != 0 || len(vrf.Peers) != 1 {
		t.Fatalf("default VRF = %s", dump(vrf))
	}
	peer := vrf.Peers[0]
	if peer.Address != "192.0.2.1" || peer.RemoteAS != 65001 || peer.LocalAS != 65002 || peer.State != "Established" ||
		peer.UptimeSeconds == nil || *peer.UptimeSeconds != 3424 || *peer.PrefixesSent != 1 || *peer.PrefixesReceived != 1 || *peer.ConnectionsDropped != 0 {
		t.Errorf("peer = %s", dump(peer))
	}
	if len(peer.Advertised) != 1 || peer.Advertised[0].Prefix != "10.65.0.0/24" || peer.Advertised[0].NextHop != "" || peer.ConnectionsEstablished != nil {
		t.Errorf("concise advertised = %s", dump(peer))
	}
	// The leaked shape: the network's VRF has no peers of its own.
	if leaked := output.VRFs[1]; len(leaked.Peers) != 0 || leaked.TotalRoutes != 2 {
		t.Errorf("mp5-udn-vrf = %s", dump(leaked))
	}
	wantContains(t, output.NotCovered, "RouteAdvertisements", "https://console.example.com/ovn-recon/node-network-state/cnv-1")

	var detailed GetBGPStateOutput
	detailedResult := call(t, session, "get_bgp_state", map[string]any{"node": "cnv-1", "vrf": "mp5-udn-vrf", "response_format": "detailed"}, &detailed)
	if len(detailed.VRFs) != 1 || len(detailed.VRFs[0].Routes) != 2 || detailed.VRFs[0].Routes[1].Paths[0].SourceVRF != "default" {
		t.Errorf("detailed = %s", dump(detailed.VRFs))
	}
	if len(textOf(result)) > 4000 || len(textOf(detailedResult)) > 4000 {
		t.Errorf("answers are %d and %d bytes", len(textOf(result)), len(textOf(detailedResult)))
	}

	// One network: is it advertised from this node?
	var asked GetBGPStateOutput
	call(t, session, "get_bgp_state", map[string]any{"node": "cnv-1", "prefix": "10.65.0.7"}, &asked)
	wantContains(t, asked.Summary, "10.65.0.7/32 is advertised to 192.0.2.1 (AS 65001, Established, VRF default)")
	if routes := asked.VRFs[1].Routes; len(routes) != 1 || routes[0].Prefix != "10.65.0.0/24" {
		t.Errorf("routes narrowed to the prefix = %s", dump(routes))
	}
	var absent GetBGPStateOutput
	call(t, session, "get_bgp_state", map[string]any{"node": "cnv-1", "prefix": "10.99.0.0/24"}, &absent)
	wantContains(t, absent.Summary, "10.99.0.0/24 is not advertised to any peer from this node")
	wantContains(t, absent.VRFs[0].Peers[0].AdvertisedNote, "1 prefixes sent in all")

	// A node the fixtures hold no BGP for: nothing known, and not an error.
	var none GetBGPStateOutput
	call(t, session, "get_bgp_state", map[string]any{"node": "cnv-2"}, &none)
	if none.Available || none.Live || len(none.VRFs) != 0 {
		t.Errorf("cnv-2 = %s", dump(none))
	}

	wantContains(t, callError(t, session, "get_bgp_state", map[string]any{"node": "cnv-1", "vrf": "blue"}), "Its BGP VRFs: default, mp5-udn-vrf")
	wantContains(t, callError(t, session, "get_bgp_state", map[string]any{"node": "cnv-1", "peer": "192.0.2.9"}), "Its peers: 192.0.2.1")
	wantContains(t, callError(t, session, "get_bgp_state", map[string]any{"node": "cnv-1", "prefix": "ten"}), "not an IP address or CIDR")
	wantContains(t, callError(t, session, "get_bgp_state", map[string]any{"node": "cnv-9"}), "not known to the collector")
}

func TestGetBGPStateLiveDownUnavailableAndFailed(t *testing.T) {
	established := snapshot.BGPPeer{Address: "192.0.2.1", AddressFamily: snapshot.BGPIPv4Unicast, RemoteAS: 65001, LocalAS: 65002, State: "Established",
		UptimeMs: int64p(61000), PrefixesSent: int64p(60), ConnectionsDropped: int64p(3), Advertised: []snapshot.BGPAdvertisedRoute{}}
	for index := range 60 {
		established.Advertised = append(established.Advertised, snapshot.BGPAdvertisedRoute{Prefix: fmt.Sprintf("10.%d.0.0/24", index), NextHop: "0.0.0.0"})
	}
	down := snapshot.BGPPeer{Address: "192.0.2.2", AddressFamily: snapshot.BGPIPv4Unicast, RemoteAS: 65001, LocalAS: 65002, State: "Active", PeerState: "OK",
		PrefixesSent: int64p(0), Advertised: []snapshot.BGPAdvertisedRoute{}}
	evpn := snapshot.BGPPeer{Address: "192.0.2.1", AddressFamily: "l2VpnEvpn", RemoteAS: 65001, LocalAS: 65002, State: "Established", PrefixesSent: int64p(4), Advertised: []snapshot.BGPAdvertisedRoute{}}
	source := &memorySource{
		zones: []snapshot.LogicalTopologySnapshot{zoneOf("node-a", snapshot.LogicalDatabase{})},
		bgp: snapshot.FRRBGPResponse{
			Metadata:  snapshot.Metadata{GeneratedAt: testNow, SourceHealth: snapshot.SourceHealthy},
			Available: true,
			VRFs:      []snapshot.BGPVRF{{Name: "default", LocalAS: 65002, Peers: []snapshot.BGPPeer{established, evpn, down}, TotalRoutes: 900, Routes: []snapshot.BGPRoute{}}},
			EVPNVNIs: []snapshot.EVPNVNI{
				{VNI: 300, Type: "L2", VXLANInterface: "vxlan300", TenantVRF: "purple", MACs: int64p(2), ARPND: int64p(5), RemoteVTEPs: []string{"192.0.2.160"}},
				{VNI: 301, Type: "L2", TenantVRF: "green", RemoteVTEPs: []string{}},
			},
		},
	}
	session := connect(t, source, Options{})

	var live GetBGPStateOutput
	result := call(t, session, "get_bgp_state", map[string]any{"node": "node-a"}, &live)
	if !live.Live || !strings.HasPrefix(live.Provenance, "Live: read from the node with vtysh") {
		t.Errorf("live=%v provenance=%q", live.Live, live.Provenance)
	}
	wantContains(t, live.Summary, "1 of 3 BGP sessions are not Established: 192.0.2.2 (AS 65001, Active, VRF default)")
	// The EVPN VNIs ride along, and the summary counts the ones no other
	// VTEP has joined (ovn-recon-az0.12).
	wantContains(t, live.Summary, "2 EVPN VNIs, 1 with no remote VTEP.")
	if len(live.EVPNVNIs) != 2 || live.EVPNVNIs[0].TenantVRF != "purple" || *live.EVPNVNIs[0].MACs != 2 || live.EVPNVNIs[0].RemoteVTEPs[0] != "192.0.2.160" || live.EVPNVNIs[1].RemoteVTEPs == nil {
		t.Errorf("EVPN VNIs = %s", dump(live.EVPNVNIs))
	}
	peers := live.VRFs[0].Peers
	if len(peers[0].Advertised) != bgpPrefixesShown || !strings.Contains(peers[0].AdvertisedNote, "Showing 40 of 60") || *peers[0].ConnectionsDropped != 3 {
		t.Errorf("the long advertised list is not capped: %d shown, note %q", len(peers[0].Advertised), peers[0].AdvertisedNote)
	}
	wantContains(t, peers[1].AdvertisedNote, "4 prefixes were sent, but the list was not read")
	wantContains(t, peers[2].AdvertisedNote, "not Established")
	if size := len(textOf(result)); size > 8000 {
		t.Errorf("a peer advertising 60 prefixes costs %d bytes", size)
	}

	var one GetBGPStateOutput
	call(t, session, "get_bgp_state", map[string]any{"node": "node-a", "peer": "192.0.2.2", "prefix": "10.7.0.0/24"}, &one)
	if len(one.VRFs[0].Peers) != 1 || one.VRFs[0].Peers[0].Address != "192.0.2.2" {
		t.Errorf("peer filter = %s", dump(one.VRFs[0].Peers))
	}
	wantContains(t, one.Summary, "10.7.0.0/24 is not advertised to any peer")

	// The node name is checked before anything is read from a node.
	source.nodeReads = nil
	wantContains(t, callError(t, session, "get_bgp_state", map[string]any{"node": "node-z; reboot"}), "not known to the collector", "Known nodes: node-a")
	wantContains(t, callError(t, session, "get_bgp_state", map[string]any{"node": " "}), "node is required")
	if len(source.nodeReads) != 0 {
		t.Errorf("an unknown node was read: %v", source.nodeReads)
	}

	// No frr-k8s pod: an answer, not an error.
	source.bgp = snapshot.FRRBGPResponse{Metadata: snapshot.Metadata{GeneratedAt: testNow, SourceHealth: snapshot.SourceHealthy}, VRFs: []snapshot.BGPVRF{}}
	var unavailable GetBGPStateOutput
	call(t, session, "get_bgp_state", map[string]any{"node": "node-a"}, &unavailable)
	if !unavailable.Live || unavailable.Available || len(unavailable.VRFs) != 0 {
		t.Errorf("no frr-k8s pod = %s", dump(unavailable))
	}
	wantContains(t, unavailable.Summary, "no frr-k8s pod", "not a failure")

	// A failed probe: the fixture answer, marked.
	source.notLive = true
	source.bgp = snapshot.FRRBGPResponse{
		Metadata: snapshot.Metadata{GeneratedAt: testNow, SourceHealth: snapshot.SourceDegraded}, Available: true,
		Warnings: []snapshot.Warning{{Code: "LIVE_PROBE_FAILED", Message: "Live probe collection failed for node node-a: no frr container"}},
		VRFs:     []snapshot.BGPVRF{{Name: "default", Peers: []snapshot.BGPPeer{down}}},
	}
	var failed GetBGPStateOutput
	call(t, session, "get_bgp_state", map[string]any{"node": "node-a"}, &failed)
	if failed.Live || failed.SourceHealth != snapshot.SourceDegraded || len(failed.Warnings) != 1 || failed.Warnings[0].Code != "LIVE_PROBE_FAILED" {
		t.Errorf("failed probe = %s", dump(failed))
	}
	wantContains(t, failed.Provenance, "NOT LIVE", "read of the node failed")

	source.runtimeErr = errors.New("fixture unreadable")
	wantContains(t, callError(t, session, "get_bgp_state", map[string]any{"node": "node-a"}), "could not read the BGP state", "Retry")
}

// -------------------------------------------------------- get_host_routes

func TestGetHostRoutesOverTheFixturesFiltersAndSaysItIsNotLive(t *testing.T) {
	session := connect(t, newFixtureSource(), Options{})

	var output GetHostRoutesOutput
	call(t, session, "get_host_routes", map[string]any{"node": "cnv-1"}, &output)
	if output.Live || !strings.HasPrefix(output.Provenance, "NOT LIVE") || !strings.HasPrefix(output.Summary, "Not live data. ") {
		t.Errorf("live=%v provenance=%q summary=%q", output.Live, output.Provenance, output.Summary)
	}
	// 44 routes, 32 of them unicast, a page of 25, main table first.
	if output.Total != 44 || output.Matched != 32 || len(output.Routes) != hostRoutesDefaultLimit || output.Routes[0].TableID != snapshot.RouteTableMain {
		t.Fatalf("total=%d matched=%d shown=%d first=%s", output.Total, output.Matched, len(output.Routes), dump(output.Routes[0]))
	}
	wantContains(t, output.More, "1 to 25 of 32", "offset=25", "narrow with vrf, protocol or family")
	if len(output.Tables) != 4 || output.Tables[0].Name != "main" || output.Tables[0].ByProtocol["bgp"] != 1 || output.Tables[0].Routes != 18 {
		t.Errorf("tables = %s", dump(output.Tables))
	}
	for _, route := range output.Routes {
		if route.Type != "" || route.Family != "" || route.Source != "" {
			t.Errorf("a default answer carries a non-unicast route or detailed fields: %s", dump(route))
		}
	}

	var bgp GetHostRoutesOutput
	call(t, session, "get_host_routes", map[string]any{"node": "cnv-1", "protocol": "BGP"}, &bgp)
	if bgp.Matched != 2 || len(bgp.Routes) != 2 || bgp.More != "" {
		t.Fatalf("bgp routes = %s", dump(bgp.Routes))
	}
	if first, second := bgp.Routes[0], bgp.Routes[1]; first.Destination != "10.254.254.0/24" || first.Gateway != "192.0.2.1" || first.Device != "br-ex" || first.VRF != "" ||
		second.TableID != 2109 || second.VRF != "mp5-udn-vrf" || second.Protocol != "bgp" {
		t.Errorf("bgp routes = %s", dump(bgp.Routes))
	}

	var vrf GetHostRoutesOutput
	call(t, session, "get_host_routes", map[string]any{"node": "cnv-1", "vrf": "mp5-udn-vrf", "family": "ipv4", "response_format": "detailed"}, &vrf)
	if vrf.Matched != 6 || vrf.Routes[1].Destination != "10.65.0.0/24" || vrf.Routes[1].Source != "10.65.0.2" || vrf.Routes[1].Family != "ipv4" {
		t.Errorf("VRF routes = %s", dump(vrf.Routes))
	}
	wantContains(t, vrf.Summary, "6 of the node's 44 routes match in table 2109 (VRF mp5-udn-vrf)")

	var everyType GetHostRoutesOutput
	call(t, session, "get_host_routes", map[string]any{"node": "cnv-1", "table": 2109, "type": "all"}, &everyType)
	var rejecting GetHostRoutesOutput
	call(t, session, "get_host_routes", map[string]any{"node": "cnv-1", "vrf": "mp5-udn-vrf", "type": "unreachable"}, &rejecting)
	if everyType.Matched != 13 || rejecting.Matched != 1 || rejecting.Routes[0].Type != "unreachable" {
		t.Errorf("type all = %d routes, unreachable = %s", everyType.Matched, dump(rejecting.Routes))
	}

	var main GetHostRoutesOutput
	call(t, session, "get_host_routes", map[string]any{"node": "cnv-1", "vrf": "default", "limit": 5, "offset": 15}, &main)
	if main.Matched != 18 || len(main.Routes) != 3 {
		t.Errorf("main table, last page: matched=%d shown=%d", main.Matched, len(main.Routes))
	}

	// "Did BGP install anything?" is answered, not refused.
	var none GetHostRoutesOutput
	call(t, session, "get_host_routes", map[string]any{"node": "cnv-1", "protocol": "ospf"}, &none)
	wantContains(t, none.Summary, `No route on this node was installed by protocol "ospf"`, "Protocols present: bgp, boot, dhcp, kernel, ra")

	wantContains(t, callError(t, session, "get_host_routes", map[string]any{"node": "cnv-1", "vrf": "blue"}), `no routes in a VRF named "blue"`, "table 254 (main)", "table 2109 (VRF mp5-udn-vrf)")
	wantContains(t, callError(t, session, "get_host_routes", map[string]any{"node": "cnv-1", "table": 99}), "no routes in table 99")
	wantContains(t, callError(t, session, "get_host_routes", map[string]any{"node": "cnv-1", "vrf": "mp5-udn-vrf", "table": 254}), "Pass one of vrf and table")
	wantContains(t, callError(t, session, "get_host_routes", map[string]any{"node": "cnv-1", "family": "ipx"}), "Use ipv4 or ipv6")
	wantContains(t, callError(t, session, "get_host_routes", map[string]any{"node": "cnv-1", "type": "weird"}), "unicast, local")
	wantContains(t, callError(t, session, "get_host_routes", map[string]any{"node": "cnv-9"}), "not known to the collector")
}

// A node the size of the hub's (156 routes) stays bounded by default, and one
// filter reaches what was asked for.
func TestGetHostRoutesIsBoundedOnALargeNode(t *testing.T) {
	routes := []snapshot.HostRoute{}
	for index := range 150 {
		routes = append(routes, snapshot.HostRoute{Destination: fmt.Sprintf("10.%d.0.0/24", index), Family: "ipv4", Gateway: "192.0.2.1", Device: "br-ex",
			TableID: snapshot.RouteTableMain, Protocol: "boot", Type: "unicast"})
	}
	for index := range 6 {
		routes = append(routes, snapshot.HostRoute{Destination: fmt.Sprintf("172.20.%d.0/24", index), Family: "ipv4", Gateway: "192.0.2.1", Device: "br-ex",
			TableID: 1010, VRF: "blue", Protocol: "bgp", Type: "unicast", Metric: 20})
	}
	source := &memorySource{
		zones:  []snapshot.LogicalTopologySnapshot{zoneOf("node-a", snapshot.LogicalDatabase{})},
		routes: snapshot.HostRoutesResponse{Metadata: snapshot.Metadata{GeneratedAt: testNow, SourceHealth: snapshot.SourceHealthy}, Routes: routes},
	}
	session := connect(t, source, Options{})

	var first GetHostRoutesOutput
	result := call(t, session, "get_host_routes", map[string]any{"node": "node-a"}, &first)
	if !first.Live || first.Total != 156 || len(first.Routes) != hostRoutesDefaultLimit || !strings.HasPrefix(first.Provenance, "Live: read from the node with ip route") {
		t.Errorf("live=%v total=%d shown=%d", first.Live, first.Total, len(first.Routes))
	}
	if size := len(textOf(result)); size > 6000 {
		t.Errorf("the default answer for 156 routes is %d bytes", size)
	}
	if first.Tables[1].VRF != "blue" || first.Tables[1].ByProtocol["bgp"] != 6 {
		t.Errorf("tables = %s", dump(first.Tables))
	}

	var bgp GetHostRoutesOutput
	call(t, session, "get_host_routes", map[string]any{"node": "node-a", "protocol": "bgp"}, &bgp)
	if bgp.Matched != 6 || len(bgp.Routes) != 6 || bgp.More != "" {
		t.Errorf("protocol bgp: matched=%d shown=%d more=%q", bgp.Matched, len(bgp.Routes), bgp.More)
	}
	var all GetHostRoutesOutput
	call(t, session, "get_host_routes", map[string]any{"node": "node-a", "limit": 1000}, &all)
	if len(all.Routes) != 156 && len(all.Routes) != hostRoutesMaxLimit {
		t.Errorf("limit 1000 returned %d routes", len(all.Routes))
	}

	source.runtimeErr = errors.New("exec timed out")
	wantContains(t, callError(t, session, "get_host_routes", map[string]any{"node": "node-a"}), "could not read the kernel routes", "Retry")
}

// ------------------------------------------------------------ match_route

func TestMatchRouteOverTheFixtures(t *testing.T) {
	session := connect(t, newFixtureSource(), Options{})

	// In the main table: the BGP route beats the two defaults.
	var learned MatchRouteOutput
	call(t, session, "match_route", map[string]any{"node": "cnv-1", "destination": "10.254.254.7"}, &learned)
	if learned.Live || !strings.HasPrefix(learned.Summary, "Not live data. ") || learned.Outcome != matchOutcomeMatched || learned.TableID != 254 || learned.VRF != "" {
		t.Fatalf("match = %s", dump(learned))
	}
	if route := learned.Route; route == nil || route.Destination != "10.254.254.0/24" || route.Protocol != "bgp" || route.Gateway != "192.0.2.1" || route.Device != "br-ex" {
		t.Errorf("winner = %s", dump(learned.Route))
	}
	wantContains(t, learned.Summary, "10.254.254.7/32 is carried by 10.254.254.0/24 via 192.0.2.1 dev br-ex (bgp) in table 254 (main)", "longest match (/24)", "installed by bgp")
	// The runners-up, best first: the default with the lower metric.
	if also := learned.AlsoCovering; len(also) != 2 || also[0].Metric != 48 || also[1].Metric != 100 || also[1].Device != "ens256" {
		t.Errorf("alsoCovering = %s", dump(learned.AlsoCovering))
	}
	if other := learned.OtherTables; len(other) != 2 || other[0].TableID != 1010 || other[0].Destination != "0.0.0.0/0" || other[1].TableID != 2109 || other[1].Protocol != "bgp" {
		t.Errorf("otherTables = %s", dump(learned.OtherTables))
	}

	// In the network's VRF: its connected subnet.
	var connected MatchRouteOutput
	call(t, session, "match_route", map[string]any{"node": "cnv-1", "destination": "10.65.0.9", "vrf": "mp5-udn-vrf", "response_format": "detailed"}, &connected)
	if route := connected.Route; connected.TableID != 2109 || connected.VRF != "mp5-udn-vrf" || route.Destination != "10.65.0.0/24" || route.Protocol != "kernel" || route.Device != "ovn-k8s-mp5" || route.Source != "10.65.0.2" {
		t.Errorf("VRF match = %s", dump(connected))
	}
	wantContains(t, connected.Summary, "in table 2109 (VRF mp5-udn-vrf)", "installed by kernel")

	// A CIDR is matched by what covers all of it: a /16 is not carried by a /24.
	var wide MatchRouteOutput
	call(t, session, "match_route", map[string]any{"node": "cnv-1", "destination": "10.254.0.0/16", "table": 254}, &wide)
	if wide.Route == nil || wide.Route.Destination != "0.0.0.0/0" || wide.Route.Metric != 48 {
		t.Errorf("a /16 = %s", dump(wide.Route))
	}

	var v6 MatchRouteOutput
	call(t, session, "match_route", map[string]any{"node": "cnv-1", "destination": "2001:db8::1", "vrf": "main"}, &v6)
	if v6.Route != nil && strings.Contains(v6.Route.Destination, ".") {
		t.Errorf("an IPv6 destination matched an IPv4 route: %s", dump(v6.Route))
	}

	wantContains(t, callError(t, session, "match_route", map[string]any{"node": "cnv-1", "destination": "keycloak-db-1"}), "not an IP address or CIDR", "call find")
	wantContains(t, callError(t, session, "match_route", map[string]any{"node": "cnv-1", "destination": " "}), "destination is required")
	wantContains(t, callError(t, session, "match_route", map[string]any{"node": "cnv-1", "destination": "10.0.0.1", "vrf": "blue"}), `no routes in a VRF named "blue"`)
	wantContains(t, callError(t, session, "match_route", map[string]any{"node": "cnv-9", "destination": "10.0.0.1"}), "not known to the collector")
}

func TestMatchRoutePrefersLengthThenMetricAndReportsRejectsAndGaps(t *testing.T) {
	route := func(destination, protocol, routeType string, table int, vrf string, metric int64) snapshot.HostRoute {
		family := "ipv4"
		if strings.Contains(destination, ":") {
			family = "ipv6"
		}
		return snapshot.HostRoute{Destination: destination, Family: family, Device: "eth0", TableID: table, VRF: vrf, Protocol: protocol, Type: routeType, Metric: metric}
	}
	source := &memorySource{
		zones: []snapshot.LogicalTopologySnapshot{zoneOf("node-a", snapshot.LogicalDatabase{})},
		routes: snapshot.HostRoutesResponse{Metadata: snapshot.Metadata{GeneratedAt: testNow, SourceHealth: snapshot.SourceHealthy}, Routes: []snapshot.HostRoute{
			route("10.0.0.0/8", "static", "unicast", 254, "", 0),
			route("10.1.0.0/16", "bgp", "unicast", 254, "", 200),
			route("10.1.0.0/16", "static", "unicast", 254, "", 10),
			route("10.1.2.0/24", "kernel", "throw", 254, "", 0),
			route("fd00::/8", "ra", "unicast", 254, "", 0),
			route("0.0.0.0/0", "boot", "unreachable", 1010, "blue", 4278198272),
			route("10.9.0.0/24", "kernel", "unicast", 1010, "blue", 0),
			route("192.0.2.4/32", "kernel", "local", 1010, "blue", 0),
		}},
	}
	session := connect(t, source, Options{})
	match := func(arguments map[string]any) MatchRouteOutput {
		t.Helper()
		arguments["node"] = "node-a"
		var output MatchRouteOutput
		call(t, session, "match_route", arguments, &output)
		return output
	}

	// Longest prefix, then the lowest metric; a throw route decides nothing.
	equal := match(map[string]any{"destination": "10.1.2.3"})
	if !equal.Live || equal.Route.Destination != "10.1.0.0/16" || equal.Route.Protocol != "static" || len(equal.AlsoCovering) != 2 ||
		equal.AlsoCovering[0].Protocol != "bgp" || equal.AlsoCovering[1].Destination != "10.0.0.0/8" {
		t.Errorf("match = %s", dump(equal))
	}
	if got := match(map[string]any{"destination": "fd00::5"}); got.Route == nil || got.Route.Destination != "fd00::/8" || len(got.AlsoCovering) != 0 {
		t.Errorf("IPv6 match = %s", dump(got))
	}
	if got := match(map[string]any{"destination": "::ffff:10.2.0.1"}); got.Route == nil || got.Route.Destination != "10.0.0.0/8" {
		t.Errorf("an IPv4-mapped address = %s", dump(got))
	}

	// A VRF's unreachable default is "no real route", said as such.
	rejected := match(map[string]any{"destination": "8.8.8.8", "vrf": "blue"})
	if rejected.Outcome != matchOutcomeRejected || rejected.Route.Type != "unreachable" {
		t.Errorf("rejected = %s", dump(rejected))
	}
	wantContains(t, rejected.Summary, "no usable route in table 1010 (VRF blue)", "unreachable route 0.0.0.0/0")
	if got := match(map[string]any{"destination": "192.0.2.4", "vrf": "blue"}); got.Outcome != matchOutcomeMatched || got.Route.Type != "local" {
		t.Errorf("the VRF's own address = %s", dump(got))
	}

	// Nothing in the main table: no-route, with what the VRF would answer.
	missing := match(map[string]any{"destination": "172.16.0.1"})
	if missing.Outcome != matchOutcomeNoRoute || missing.Route != nil || len(missing.OtherTables) != 1 || missing.OtherTables[0].VRF != "blue" {
		t.Errorf("no-route = %s", dump(missing))
	}
	wantContains(t, missing.Summary, "No route in table 254 (main) covers 172.16.0.1/32")

	source.notLive = true
	source.routes.Metadata.SourceHealth = snapshot.SourceDegraded
	source.routes.Warnings = []snapshot.Warning{{Code: "LIVE_PROBE_FAILED", Message: "exec failed"}}
	failed := match(map[string]any{"destination": "10.1.2.3"})
	if failed.Live || failed.Warnings[0].Code != "LIVE_PROBE_FAILED" || !strings.Contains(failed.Provenance, "read of the node failed") || !strings.HasPrefix(failed.Summary, "Not live data. ") {
		t.Errorf("failed probe = %s", dump(failed))
	}
}
