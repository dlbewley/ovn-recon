package probe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"reflect"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"

	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

// The vtysh answers recorded with the research (ovn-recon-az0.1), keyed by
// command: one prefix sent to one eBGP peer and one received.
const vtyshFixturePath = "../../../test/fixtures/frr/advertised-primary-cudn.vtysh.json"

// emptyIPv6Tables is what `show bgp vrf all ipv6 unicast json` answered on
// the same node, spacing and all: no IPv6 routes in either VRF.
const emptyIPv6Tables = `{
"default":{
 "vrfId": 0,
 "vrfName": "default",
 "tableVersion": 0,
 "routerId": "192.0.2.72",
 "defaultLocPrf": 100,
 "localAS": 65002,
 "routes": {  } , "totalRoutes": 0, "totalPaths": 0 } 
,
"mp5-udn-vrf":{
 "vrfId": 1110,
 "vrfName": "mp5-udn-vrf",
 "tableVersion": 0,
 "routerId": "10.65.0.2",
 "defaultLocPrf": 100,
 "localAS": 65002,
 "routes": {  } , "totalRoutes": 0, "totalPaths": 0 } 
}
`

func vtyshFixture(t *testing.T) map[string]json.RawMessage {
	t.Helper()
	raw, err := os.ReadFile(vtyshFixturePath)
	if err != nil {
		t.Fatalf("read the vtysh fixture: %v", err)
	}
	var byCommand map[string]json.RawMessage
	if err := json.Unmarshal(raw, &byCommand); err != nil {
		t.Fatalf("decode the vtysh fixture: %v", err)
	}
	return byCommand
}

func capturedBGPState(t *testing.T) string {
	t.Helper()
	fixture := vtyshFixture(t)
	return string(fixture["show bgp vrf all summary json"]) + "\n" +
		string(fixture["show bgp vrf all ipv4 unicast json"]) + "\n" + emptyIPv6Tables
}

func capturedAdvertised(t *testing.T) string {
	t.Helper()
	return string(vtyshFixture(t)["show bgp ipv4 unicast neighbors <peer> advertised-routes json"]) + "\n"
}

func int64p(value int64) *int64 { return &value }

func TestParseBGPStateCapture(t *testing.T) {
	result, err := ParseBGPState(capturedBGPState(t))
	if err != nil {
		t.Fatalf("ParseBGPState: %v", err)
	}
	if !result.Available || len(result.Warnings) != 0 {
		t.Fatalf("unexpected result %+v", result)
	}
	if len(result.VRFs) != 2 || result.VRFs[0].Name != "default" || result.VRFs[1].Name != "mp5-udn-vrf" {
		t.Fatalf("expected default then mp5-udn-vrf, got %+v", result.VRFs)
	}

	def := result.VRFs[0]
	wantPeer := snapshot.BGPPeer{
		Address: "192.0.2.1", AddressFamily: "ipv4Unicast", Hostname: "edge-router",
		RemoteAS: 65001, LocalAS: 65002, State: "Established", PeerState: "OK",
		UptimeMs: int64p(3424000), PrefixesReceived: int64p(1), PrefixesSent: int64p(1),
		ConnectionsEstablished: int64p(1), ConnectionsDropped: int64p(0),
		Advertised: []snapshot.BGPAdvertisedRoute{},
	}
	if def.RouterID != "192.0.2.72" || def.LocalAS != 65002 || len(def.Peers) != 1 || !reflect.DeepEqual(def.Peers[0], wantPeer) {
		t.Fatalf("default VRF %+v\nwant peer %+v", def, wantPeer)
	}
	wantRoutes := []snapshot.BGPRoute{
		{Prefix: "10.65.0.0/24", AddressFamily: "ipv4Unicast", Paths: []snapshot.BGPPath{
			{Valid: true, Best: true, ASPath: "", Origin: "IGP", NextHops: []string{"0.0.0.0"}, Metric: int64p(0)},
		}},
		{Prefix: "10.254.254.0/24", AddressFamily: "ipv4Unicast", Paths: []snapshot.BGPPath{
			{Valid: true, Best: true, Peer: "192.0.2.1", ASPath: "65001", Origin: "IGP", NextHops: []string{"192.0.2.1"}, Metric: int64p(0)},
		}},
	}
	if def.TotalRoutes != 2 || !reflect.DeepEqual(def.Routes, wantRoutes) {
		t.Fatalf("default VRF routes\n got %+v\nwant %+v", def.Routes, wantRoutes)
	}

	// The network's VRF has no neighbours of its own: it imports from the
	// default VRF, and says so on each path.
	vrf := result.VRFs[1]
	if len(vrf.Peers) != 0 || vrf.Peers == nil || vrf.RouterID != "10.65.0.2" || vrf.LocalAS != 65002 || vrf.TotalRoutes != 2 {
		t.Fatalf("mp5-udn-vrf %+v", vrf)
	}
	learned := vrf.Routes[1].Paths[0]
	if vrf.Routes[1].Prefix != "10.254.254.0/24" || learned.SourceVRF != "default" || learned.Peer != "" || learned.ASPath != "65001" {
		t.Fatalf("imported path %+v", learned)
	}
}

func TestApplyAdvertised(t *testing.T) {
	result, err := ParseBGPState(capturedBGPState(t))
	if err != nil {
		t.Fatalf("ParseBGPState: %v", err)
	}
	queries := advertisedQueries(result.VRFs)
	if len(queries) != 1 || queries[0].command != "show bgp vrf default ipv4 unicast neighbors 192.0.2.1 advertised-routes json" {
		t.Fatalf("queries %+v", queries)
	}
	if err := applyAdvertised(&result, queries, capturedAdvertised(t)); err != nil {
		t.Fatalf("applyAdvertised: %v", err)
	}
	want := []snapshot.BGPAdvertisedRoute{{Prefix: "10.65.0.0/24", NextHop: "0.0.0.0", ASPath: "", Origin: "IGP", Metric: int64p(0)}}
	if got := result.VRFs[0].Peers[0].Advertised; !reflect.DeepEqual(got, want) {
		t.Fatalf("advertised %+v, want %+v", got, want)
	}

	// FRR answers an unknown neighbour with a warning object: an empty list.
	if err := applyAdvertised(&result, queries, `{"warning":"No such neighbor in this view/vrf"}`); err != nil {
		t.Fatalf("a warning answer is not an error: %v", err)
	}
	if got := result.VRFs[0].Peers[0].Advertised; got == nil || len(got) != 0 {
		t.Fatalf("advertised after a warning answer %+v", got)
	}
	if err := applyAdvertised(&result, queries, "% Unknown command\n"); err == nil {
		t.Fatalf("a missing document should fail")
	}
}

func TestAdvertisedQueriesSkipWhatCannotBeAsked(t *testing.T) {
	vrfs := []snapshot.BGPVRF{{Name: "default", Peers: []snapshot.BGPPeer{
		{Address: "192.0.2.1", AddressFamily: "ipv4Unicast", State: "Established"},
		{Address: "192.0.2.2", AddressFamily: "ipv4Unicast", State: "Active"},
		{Address: "2001:db8::1", AddressFamily: "ipv6Unicast", State: "Established"},
		{Address: "192.0.2.1", AddressFamily: "l2VpnEvpn", State: "Established"},
		{Address: "eth0; reload", AddressFamily: "ipv4Unicast", State: "Established"},
	}}}
	var commands []string
	for _, query := range advertisedQueries(vrfs) {
		commands = append(commands, query.command)
	}
	want := []string{
		"show bgp vrf default ipv4 unicast neighbors 192.0.2.1 advertised-routes json",
		"show bgp vrf default ipv6 unicast neighbors 2001:db8::1 advertised-routes json",
	}
	if !reflect.DeepEqual(commands, want) {
		t.Fatalf("commands %v, want %v", commands, want)
	}
}

func TestParseBGPStateShapes(t *testing.T) {
	// A session that is not up, a second family for the same peer, a VRF
	// answered with a warning, and prefixes out of order.
	summary := `{"default":{
	  "ipv6Unicast":{"routerId":"192.0.2.72","as":65002,"peers":{"192.0.2.9":{"remoteAs":65009,"localAs":65002,"state":"Active","peerUptimeMsec":0,"pfxRcd":0,"pfxSnt":0}}},
	  "ipv4Unicast":{"routerId":"192.0.2.72","as":65002,"peers":{
	    "192.0.2.9":{"remoteAs":65009,"localAs":65002,"state":"Active"},
	    "192.0.2.10":{"remoteAs":65010,"localAs":65002,"state":"Idle (Admin)","peerState":"Admin"}}}},
	 "warning":"something"}`
	v4 := `{"default":{"routerId":"192.0.2.72","localAS":65002,"routes":{
	  "10.10.0.0/16":[{"valid":true,"bestpath":true,"peerId":"192.0.2.9","path":"65009 65100","origin":"incomplete","locPrf":100,"nexthops":[{"ip":"192.0.2.9"},{"ip":"192.0.2.9"}]},
	                  {"valid":true,"peerId":"192.0.2.10","path":"65010","origin":"IGP","nexthops":[{"ip":"192.0.2.10"}]}],
	  "10.2.0.0/16":[{"valid":false,"peerId":"192.0.2.9","path":"65009","origin":"IGP","nexthops":[]}],
	  "10.2.0.0/24":[{"valid":true,"bestpath":true,"peerId":"(unspec)","path":"","origin":"IGP","nexthops":[{"ip":"0.0.0.0"}]}]}}}`
	v6 := `{"default":{"routes":{"2001:db8::/32":[{"valid":true,"bestpath":true,"peerId":"192.0.2.9","path":"65009","origin":"IGP","nexthops":[{"ip":"2001:db8::1"},{"ip":"fe80::1"}]}]}},"red":{"warning":"no table"}}`
	result, err := ParseBGPState(summary + v4 + v6)
	if err != nil {
		t.Fatalf("ParseBGPState: %v", err)
	}
	if len(result.VRFs) != 2 || result.VRFs[1].Name != "red" {
		t.Fatalf("VRFs %+v", result.VRFs)
	}
	def := result.VRFs[0]
	var peers, prefixes []string
	for _, peer := range def.Peers {
		peers = append(peers, peer.Address+" "+peer.AddressFamily+" "+peer.State)
	}
	if want := []string{"192.0.2.9 ipv4Unicast Active", "192.0.2.9 ipv6Unicast Active", "192.0.2.10 ipv4Unicast Idle (Admin)"}; !reflect.DeepEqual(peers, want) {
		t.Fatalf("peers %v, want %v", peers, want)
	}
	if def.Peers[0].PrefixesSent != nil || def.Peers[0].UptimeMs != nil || def.Peers[1].PrefixesSent == nil {
		t.Fatalf("a count FRR did not print must stay absent: %+v", def.Peers)
	}
	for _, route := range def.Routes {
		prefixes = append(prefixes, route.Prefix)
	}
	if want := []string{"10.2.0.0/16", "10.2.0.0/24", "10.10.0.0/16", "2001:db8::/32"}; !reflect.DeepEqual(prefixes, want) || def.TotalRoutes != 4 {
		t.Fatalf("prefixes %v (total %d), want %v", prefixes, def.TotalRoutes, want)
	}
	multi := def.Routes[2].Paths
	if len(multi) != 2 || !multi[0].Best || multi[1].Best || !reflect.DeepEqual(multi[0].NextHops, []string{"192.0.2.9"}) || *multi[0].LocalPref != 100 {
		t.Fatalf("paths %+v", multi)
	}
	if hops := def.Routes[0].Paths[0].NextHops; hops == nil || len(hops) != 0 {
		t.Fatalf("a path without next hops carries an empty list, got %#v", hops)
	}

	for _, bad := range []string{"", "{}", "{}{}", "% BGP instance not found\n", "{}{}{}{}"} {
		if _, err := ParseBGPState(bad); err == nil {
			t.Errorf("ParseBGPState(%q) should fail", bad)
		}
	}
	if result, err := ParseBGPState("{}\n{}\n{}\n"); err != nil || len(result.VRFs) != 0 || result.VRFs == nil || !result.Available {
		t.Fatalf("an FRR without BGP: %+v, %v", result, err)
	}
}

func TestParseBGPStateCutsALargeTable(t *testing.T) {
	routes := make([]string, 0, maxBGPRoutesPerVRF+5)
	for index := 0; index < maxBGPRoutesPerVRF+5; index++ {
		routes = append(routes, fmt.Sprintf(`"10.%d.%d.0/24":[{"valid":true,"bestpath":true,"peerId":"192.0.2.1","path":"65001","nexthops":[]}]`, index/256, index%256))
	}
	result, err := ParseBGPState(`{}{"default":{"routes":{` + strings.Join(routes, ",") + `}}}{}`)
	if err != nil {
		t.Fatalf("ParseBGPState: %v", err)
	}
	vrf := result.VRFs[0]
	if len(vrf.Routes) != maxBGPRoutesPerVRF || vrf.TotalRoutes != maxBGPRoutesPerVRF+5 {
		t.Fatalf("%d routes listed of %d", len(vrf.Routes), vrf.TotalRoutes)
	}
	if len(result.Warnings) != 1 || result.Warnings[0].Code != snapshot.WarningBGPRoutesTruncated {
		t.Fatalf("warnings %+v", result.Warnings)
	}
}

func TestFRRBGPCollector(t *testing.T) {
	clientset := fake.NewSimpleClientset(
		hostNetworked(newRunningPod("openshift-ovn-kubernetes", "ovnkube-node-a", "worker-a", []string{"nbdb", "ovn-controller"})),
		hostNetworked(newRunningPod("openshift-frr-k8s", "frr-k8s-a", "worker-a", []string{"controller", "frr", "reloader"})),
		hostNetworked(newRunningPod("openshift-ovn-kubernetes", "ovnkube-node-b", "worker-b", []string{"nbdb", "ovn-controller"})),
	)
	factory := &recordingHostFactory{inner: NewKubernetesExecRunnerFactory(clientset, &rest.Config{Host: "https://example.invalid"}, probeNamespaces, slog.Default())}

	var commands [][]string
	factory.exec = func(_ context.Context, namespace, pod, container string, command []string) (string, string, error) {
		if namespace+"/"+pod+"/"+container != "openshift-frr-k8s/frr-k8s-a/frr" {
			t.Fatalf("vtysh must run in the node's frr container, got %s/%s/%s", namespace, pod, container)
		}
		commands = append(commands, command)
		if len(commands) == 1 {
			return capturedBGPState(t), "", nil
		}
		return capturedAdvertised(t), "", nil
	}
	collector := NewFRRBGPCollector(factory, slog.Default(), false)
	result, err := collector.CollectFRRBGP(context.Background(), "worker-a")
	if err != nil {
		t.Fatalf("CollectFRRBGP: %v", err)
	}
	wantCommands := [][]string{
		bgpStateCommand,
		{"vtysh", "-c", "show bgp vrf default ipv4 unicast neighbors 192.0.2.1 advertised-routes json"},
	}
	if !reflect.DeepEqual(commands, wantCommands) {
		t.Fatalf("commands %v, want %v", commands, wantCommands)
	}
	if !result.Available || len(result.Warnings) != 0 || len(result.VRFs[0].Peers[0].Advertised) != 1 {
		t.Fatalf("result %+v", result)
	}

	// The advertised read failing costs only the lists.
	commands = nil
	factory.exec = func(_ context.Context, _, _, _ string, command []string) (string, string, error) {
		commands = append(commands, command)
		if len(commands) == 1 {
			return capturedBGPState(t), "", nil
		}
		return "", "vtysh timed out", errors.New("exit 1")
	}
	result, err = collector.CollectFRRBGP(context.Background(), "worker-a")
	if err != nil || len(result.Warnings) != 1 || result.Warnings[0].Code != snapshot.WarningBGPAdvertisedUnavailable {
		t.Fatalf("expected the peers with a warning, got %+v, %v", result, err)
	}
	if peer := result.VRFs[0].Peers[0]; *peer.PrefixesSent != 1 || len(peer.Advertised) != 0 {
		t.Fatalf("peer %+v", peer)
	}

	// vtysh failing is a failed probe.
	factory.exec = func(context.Context, string, string, string, []string) (string, string, error) {
		return "", "failed to connect to any daemons", errors.New("exit 1")
	}
	if _, err := collector.CollectFRRBGP(context.Background(), "worker-a"); err == nil {
		t.Fatalf("expected an error when vtysh fails")
	}

	// worker-b runs no frr-k8s pod: not available, and nothing is executed
	// in its ovnkube-node pod or on another node.
	factory.exec = func(context.Context, string, string, string, []string) (string, string, error) {
		t.Fatalf("a node without an frr container must not exec anywhere")
		return "", "", nil
	}
	result, err = collector.CollectFRRBGP(context.Background(), "worker-b")
	if err != nil || result.Available || result.VRFs == nil || len(result.VRFs) != 0 {
		t.Fatalf("expected not available on worker-b, got %+v, %v", result, err)
	}
}

// TestFRRBGPCollectorDoesNotGuessWhenTheNamespaceIsUnread: a namespace
// that could not be listed may hold the node's frr-k8s pod, so the answer
// is a failed probe, not "this node runs no FRR".
func TestFRRBGPCollectorDoesNotGuessWhenTheNamespaceIsUnread(t *testing.T) {
	clientset := fake.NewSimpleClientset(
		hostNetworked(newRunningPod("openshift-ovn-kubernetes", "ovnkube-node-a", "worker-a", []string{"ovn-controller"})),
	)
	clientset.PrependReactor("list", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.GetNamespace() == "openshift-frr-k8s" {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "", errors.New("no"))
		}
		return false, nil, nil
	})
	factory := &recordingHostFactory{inner: NewKubernetesExecRunnerFactory(clientset, &rest.Config{Host: "https://example.invalid"}, probeNamespaces, slog.Default())}
	_, err := NewFRRBGPCollector(factory, slog.Default(), false).CollectFRRBGP(context.Background(), "worker-a")
	if err == nil || errors.Is(err, ErrNoExecTarget) {
		t.Fatalf("expected a plain probe failure, got %v", err)
	}
}
