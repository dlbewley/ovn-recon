package probe

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"reflect"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"

	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

// capturedHostRoutes is hostRoutesCommand's output on a node running BGP
// with two VRFs, sanitized and trimmed of pod interfaces (ovn-recon-az0.4).
func capturedHostRoutes(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/host-routes.txt")
	if err != nil {
		t.Fatalf("read the capture: %v", err)
	}
	return string(raw)
}

func findRoute(routes []snapshot.HostRoute, match func(snapshot.HostRoute) bool) *snapshot.HostRoute {
	for index := range routes {
		if match(routes[index]) {
			return &routes[index]
		}
	}
	return nil
}

func TestParseHostRoutesCapture(t *testing.T) {
	result, err := ParseHostRoutes(capturedHostRoutes(t))
	if err != nil {
		t.Fatalf("ParseHostRoutes: %v", err)
	}
	if len(result.Warnings) != 0 {
		t.Fatalf("unexpected warnings %+v", result.Warnings)
	}

	// The BGP route nmstate never reports, in the main table and leaked
	// into the network's VRF.
	bgp := findRoute(result.Routes, func(r snapshot.HostRoute) bool {
		return r.Protocol == "bgp" && r.TableID == snapshot.RouteTableMain
	})
	want := snapshot.HostRoute{
		Destination: "10.254.254.0/24", Family: "ipv4", Gateway: "192.0.2.1", Device: "br-ex",
		TableID: 254, Protocol: "bgp", Type: "unicast", Metric: 20,
	}
	if bgp == nil || !reflect.DeepEqual(*bgp, want) {
		t.Fatalf("main-table BGP route %+v, want %+v", bgp, want)
	}
	leaked := findRoute(result.Routes, func(r snapshot.HostRoute) bool { return r.Protocol == "bgp" && r.TableID == 2109 })
	if leaked == nil || leaked.VRF != "mp5-udn-vrf" {
		t.Fatalf("the VRF's BGP route should name its VRF, got %+v", leaked)
	}

	// `default` becomes a prefix of its family; a route with no protocol
	// printed is a boot route; a connected route is the kernel's.
	if route := findRoute(result.Routes, func(r snapshot.HostRoute) bool {
		return r.Destination == "0.0.0.0/0" && r.TableID == 254 && r.Device == "br-ex"
	}); route == nil || route.Protocol != "dhcp" || route.Gateway != "192.0.2.1" || route.Source != "192.0.2.72" || route.Metric != 48 {
		t.Fatalf("default route %+v", route)
	}
	if route := findRoute(result.Routes, func(r snapshot.HostRoute) bool {
		return r.Destination == "10.128.0.0/14" && r.TableID == 254
	}); route == nil || route.Protocol != "boot" || route.Type != "unicast" {
		t.Fatalf("a route ip prints no protocol for is a boot route, got %+v", route)
	}
	if route := findRoute(result.Routes, func(r snapshot.HostRoute) bool {
		return r.Destination == "192.0.2.0/24" && r.Protocol == "kernel"
	}); route == nil || route.Scope != "link" || route.Device != "br-ex" {
		t.Fatalf("connected route %+v", route)
	}
	// A bare address is a host route; an unreachable route has no device.
	if route := findRoute(result.Routes, func(r snapshot.HostRoute) bool {
		return r.Destination == "169.254.0.1/32"
	}); route == nil {
		t.Fatalf("169.254.0.1 should read as a /32")
	}
	if route := findRoute(result.Routes, func(r snapshot.HostRoute) bool {
		return r.Type == "unreachable" && r.TableID == 1010
	}); route == nil || route.Destination != "0.0.0.0/0" || route.Device != "" || route.VRF != "example-p-cudn" {
		t.Fatalf("unreachable default of the VRF %+v", route)
	}
	// IPv6 comes after IPv4, with its own default spelling.
	if route := findRoute(result.Routes, func(r snapshot.HostRoute) bool {
		return r.Family == "ipv6" && r.Protocol == "ra" && r.Gateway != ""
	}); route == nil || route.Destination != "2001:db8:1::/64" || route.Metric != 100 {
		t.Fatalf("IPv6 RA route %+v", route)
	}

	for _, route := range result.Routes {
		if route.TableID == snapshot.RouteTableLocal {
			t.Fatalf("the local table must be left out, got %+v", route)
		}
		if !strings.Contains(route.Destination, "/") {
			t.Fatalf("destination %q is not a prefix", route.Destination)
		}
	}
	// A VRF's table keeps the local entries it holds.
	if route := findRoute(result.Routes, func(r snapshot.HostRoute) bool {
		return r.Type == "local" && r.TableID == 2109 && r.Family == "ipv4"
	}); route == nil || route.Destination != "10.65.0.2/32" {
		t.Fatalf("the VRF's own local route %+v", route)
	}
}

func TestParseHostRoutesShapes(t *testing.T) {
	multipath := `[{"dst":"default","protocol":"bgp","metric":20,"flags":[],"nexthops":[` +
		`{"gateway":"192.0.2.1","dev":"eth0","weight":1,"flags":[]},` +
		`{"via":{"family":"inet6","host":"fe80::1"},"dev":"eth1","weight":2,"flags":[]}]},` +
		`{"dst":"203.0.113.0/24","via":{"family":"inet6","host":"fe80::2"},"dev":"eth1","table":"default","protocol":"186","flags":[]}]`
	result, err := ParseHostRoutes(multipath + "\n[{\"dst\":\"default\",\"dev\":\"eth0\",\"table\":\"custom\",\"flags\":[]}]\n")
	if err != nil {
		t.Fatalf("ParseHostRoutes: %v", err)
	}
	if len(result.Warnings) != 1 || result.Warnings[0].Code != snapshot.WarningVRFTablesUnavailable {
		t.Fatalf("a missing VRF document should warn, got %+v", result.Warnings)
	}
	want := []snapshot.HostRoute{
		{Destination: "0.0.0.0/0", Family: "ipv4", TableID: 254, Protocol: "bgp", Type: "unicast", Metric: 20,
			NextHops: []snapshot.HostRouteNextHop{{Gateway: "192.0.2.1", Device: "eth0", Weight: 1}, {Gateway: "fe80::1", Device: "eth1", Weight: 2}}},
		{Destination: "203.0.113.0/24", Family: "ipv4", Gateway: "fe80::2", Device: "eth1", TableID: 253, Protocol: "186", Type: "unicast"},
		{Destination: "::/0", Family: "ipv6", Device: "eth0", TableID: 0, Protocol: "boot", Type: "unicast"},
	}
	if !reflect.DeepEqual(result.Routes, want) {
		t.Fatalf("routes\n got %+v\nwant %+v", result.Routes, want)
	}

	if result, err := ParseHostRoutes("[]\n[]\n[]\n"); err != nil || len(result.Routes) != 0 || result.Routes == nil || len(result.Warnings) != 0 {
		t.Fatalf("empty tables: %+v, %v", result, err)
	}
	for _, bad := range []string{"", "[]", "sh: ip: not found", `{"not":"a list"}` + "\n[]\n"} {
		if _, err := ParseHostRoutes(bad); err == nil {
			t.Errorf("ParseHostRoutes(%q) should fail", bad)
		}
	}
}

func hostNetworked(pod *corev1.Pod) *corev1.Pod {
	pod.Spec.HostNetwork = true
	return pod
}

type recordingHostFactory struct {
	inner *KubernetesExecRunnerFactory
	exec  podExecFunc
}

func (f *recordingHostFactory) HostNetworkRunnerForNode(nodeName string) (Runner, error) {
	runner, err := f.inner.HostNetworkRunnerForNode(nodeName)
	if err != nil {
		return nil, err
	}
	runner.(*KubernetesExecRunner).execPod = f.exec
	return runner, nil
}

func (f *recordingHostFactory) FRRRunnerForNode(nodeName string) (Runner, error) {
	runner, err := f.inner.FRRRunnerForNode(nodeName)
	if err != nil {
		return nil, err
	}
	runner.(*KubernetesExecRunner).execPod = f.exec
	return runner, nil
}

var probeNamespaces = []string{"openshift-ovn-kubernetes", "openshift-frr-k8s"}

// TestHostRoutesCollectorPicksAHostNetworkedContainer: the frr container
// first; on a node without frr-k8s, ovnkube-node's ovn-controller; never a
// pod with its own network namespace and never another node's pod.
func TestHostRoutesCollectorPicksAHostNetworkedContainer(t *testing.T) {
	clientset := fake.NewSimpleClientset(
		hostNetworked(newRunningPod("openshift-ovn-kubernetes", "ovnkube-node-a", "worker-a", []string{"nbdb", "ovn-controller"})),
		newRunningPod("openshift-ovn-kubernetes", "not-host-networked", "worker-a", []string{"frr"}),
		hostNetworked(newRunningPod("openshift-frr-k8s", "frr-k8s-a", "worker-a", []string{"controller", "frr"})),
		hostNetworked(newRunningPod("openshift-ovn-kubernetes", "ovnkube-node-b", "worker-b", []string{"nbdb", "ovn-controller"})),
	)
	factory := &recordingHostFactory{inner: NewKubernetesExecRunnerFactory(clientset, &rest.Config{Host: "https://example.invalid"}, probeNamespaces, slog.Default())}

	var tried []string
	factory.exec = func(_ context.Context, _, pod, container string, command []string) (string, string, error) {
		tried = append(tried, pod+"/"+container)
		if !reflect.DeepEqual(command, hostRoutesCommand) {
			t.Fatalf("unexpected command %v", command)
		}
		return capturedHostRoutes(t), "", nil
	}
	collector := NewHostRoutesCollector(factory, slog.Default(), false)
	result, err := collector.CollectHostRoutes(context.Background(), "worker-a")
	if err != nil || len(result.Routes) == 0 {
		t.Fatalf("CollectHostRoutes: %v (%d routes)", err, len(result.Routes))
	}
	if !reflect.DeepEqual(tried, []string{"frr-k8s-a/frr"}) {
		t.Fatalf("tried %v, want the frr container first", tried)
	}

	// worker-b has no frr-k8s pod: its ovnkube-node pod answers.
	tried = nil
	if _, err := collector.CollectHostRoutes(context.Background(), "worker-b"); err != nil {
		t.Fatalf("CollectHostRoutes on a node without frr-k8s: %v", err)
	}
	if !reflect.DeepEqual(tried, []string{"ovnkube-node-b/ovn-controller"}) {
		t.Fatalf("tried %v, want ovn-controller of the node's ovnkube-node pod", tried)
	}

	// A container without ip fails the exec, and the next one is tried.
	tried = nil
	factory.exec = func(_ context.Context, _, pod, container string, _ []string) (string, string, error) {
		tried = append(tried, pod+"/"+container)
		if container == "frr" {
			return "", "sh: ip: not found", errors.New("exit 127")
		}
		return "[]\n[]\n[]\n", "", nil
	}
	if _, err := collector.CollectHostRoutes(context.Background(), "worker-a"); err != nil {
		t.Fatalf("CollectHostRoutes after a failed container: %v", err)
	}
	if !reflect.DeepEqual(tried, []string{"frr-k8s-a/frr", "ovnkube-node-a/ovn-controller"}) {
		t.Fatalf("tried %v", tried)
	}

	// No host-networked pod on the node: an error, not another node's table.
	factory.exec = func(context.Context, string, string, string, []string) (string, string, error) {
		t.Fatalf("a node without host-networked pods must not exec anywhere")
		return "", "", nil
	}
	if _, err := collector.CollectHostRoutes(context.Background(), "worker-c"); err == nil || !errors.Is(err, ErrNoExecTarget) {
		t.Fatalf("expected ErrNoExecTarget for worker-c, got %v", err)
	}
}
