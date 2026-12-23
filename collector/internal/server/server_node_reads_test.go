package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dlbewley/ovn-recon/collector/internal/probe"
	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

const (
	frrBGPFixtureDir     = "../../fixtures/frr-bgp"
	hostRoutesFixtureDir = "../../fixtures/host-routes"
)

type fakeBGPCollector struct {
	result probe.FRRBGP
	err    error
	calls  int
	ctx    context.Context
}

func (f *fakeBGPCollector) CollectFRRBGP(ctx context.Context, _ string) (probe.FRRBGP, error) {
	f.calls++
	f.ctx = ctx
	return f.result, f.err
}

type fakeRoutesCollector struct {
	result probe.HostRoutes
	err    error
	calls  int
}

func (f *fakeRoutesCollector) CollectHostRoutes(context.Context, string) (probe.HostRoutes, error) {
	f.calls++
	return f.result, f.err
}

// newNodeReadsServer has both routes on; a nil collector leaves a route on
// its fixtures. Typed nils are passed as untyped so the handlers see none.
func newNodeReadsServer(bgp *fakeBGPCollector, routes *fakeRoutesCollector, nodes []string) *Server {
	s := New(snapshot.NewFileStore(filepath.Join("..", "..", "fixtures", "snapshots"), "default.json"))
	var bgpCollector FRRBGPCollector
	if bgp != nil {
		bgpCollector = bgp
	}
	var routesCollector HostRoutesCollector
	if routes != nil {
		routesCollector = routes
	}
	s = s.WithFRRBGP(bgpCollector, snapshot.NewFRRBGPFixtures(frrBGPFixtureDir)).
		WithHostRoutes(routesCollector, snapshot.NewHostRoutesFixtures(hostRoutesFixtureDir))
	if nodes != nil {
		s = s.WithNodeLister(fakeLister{nodes: nodes})
	}
	return s
}

func getNodeRead[T any](t *testing.T, s *Server, path string) (*httptest.ResponseRecorder, T) {
	t.Helper()
	rr := httptest.NewRecorder()
	s.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
	var payload T
	if rr.Code == http.StatusOK {
		if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode %s: %v (%s)", path, err, rr.Body.String())
		}
	}
	return rr, payload
}

func liveBGP() probe.FRRBGP {
	sent := int64(1)
	return probe.FRRBGP{Available: true, Warnings: []snapshot.Warning{}, VRFs: []snapshot.BGPVRF{{
		Name: "default", LocalAS: 65002, TotalRoutes: 0, Routes: []snapshot.BGPRoute{},
		Peers: []snapshot.BGPPeer{{Address: "192.0.2.1", AddressFamily: "ipv4Unicast", RemoteAS: 65001, LocalAS: 65002,
			State: "Established", PrefixesSent: &sent, Advertised: []snapshot.BGPAdvertisedRoute{}}},
	}}}
}

func TestFRRBGPLiveAnswer(t *testing.T) {
	collector := &fakeBGPCollector{result: liveBGP()}
	s := newNodeReadsServer(collector, nil, []string{"worker-1"})
	now := time.Date(2026, 12, 9, 20, 15, 0, 0, time.UTC)
	s.now = func() time.Time { return now }

	rr, payload := getNodeRead[snapshot.FRRBGPResponse](t, s, "/api/v1/frr/bgp/worker-1")
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	if got := rr.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control %q", got)
	}
	if got := rr.Header().Get(headerSnapshotSourceHealth); got != "healthy" {
		t.Fatalf("source health header %q", got)
	}
	want := snapshot.Metadata{SchemaVersion: "v1alpha1", GeneratedAt: now, SourceHealth: "healthy", NodeName: "worker-1"}
	if payload.Metadata != want {
		t.Fatalf("metadata %+v, want %+v", payload.Metadata, want)
	}
	if !payload.Available || len(payload.VRFs) != 1 || payload.VRFs[0].Peers[0].State != "Established" {
		t.Fatalf("unexpected payload %+v", payload)
	}
	if deadline, ok := collector.ctx.Deadline(); !ok || time.Until(deadline) > nodeReadProbeTimeout {
		t.Fatalf("the probe should run under the node read timeout, deadline %v (set %v)", deadline, ok)
	}
	if raw := rr.Body.String(); !strings.Contains(raw, `"warnings":[]`) {
		t.Fatalf("warnings should encode as []: %s", raw)
	}
	// A node with no EVPN: the field is left out, not sent empty.
	if raw := rr.Body.String(); strings.Contains(raw, "evpnVnis") || strings.Contains(raw, "l2VpnEvpn") {
		t.Fatalf("a node with no EVPN should not carry EVPN fields: %s", raw)
	}

	// A second request within the memo does not exec again; a later one does.
	getNodeRead[snapshot.FRRBGPResponse](t, s, "/api/v1/frr/bgp/worker-1")
	if collector.calls != 1 {
		t.Fatalf("expected the memo to answer, got %d probes", collector.calls)
	}
	now = now.Add(nodeReadMemoTTL)
	getNodeRead[snapshot.FRRBGPResponse](t, s, "/api/v1/frr/bgp/worker-1")
	if collector.calls != 2 {
		t.Fatalf("expected a fresh probe after the memo, got %d", collector.calls)
	}
}

// A node running EVPN answers with the l2vpn evpn peer among its VRF's
// peers and its VNIs (ovn-recon-az0.12).
func TestFRRBGPLiveAnswerWithEVPN(t *testing.T) {
	live := liveBGP()
	count := int64(2)
	live.VRFs[0].Peers = append(live.VRFs[0].Peers, snapshot.BGPPeer{Address: "192.0.2.160", AddressFamily: snapshot.BGPL2VPNEVPN,
		RemoteAS: 64513, LocalAS: 65002, State: "Established", PrefixesSent: &count, Advertised: []snapshot.BGPAdvertisedRoute{}})
	live.EVPNVNIs = []snapshot.EVPNVNI{{VNI: 300, Type: "L2", VXLANInterface: "evx4.bec79cb6", TenantVRF: "purple-net",
		MACs: &count, ARPND: &count, RemoteVTEPs: []string{"192.0.2.160"}}}
	s := newNodeReadsServer(&fakeBGPCollector{result: live}, nil, []string{"worker-1"})

	rr, payload := getNodeRead[snapshot.FRRBGPResponse](t, s, "/api/v1/frr/bgp/worker-1")
	if rr.Code != http.StatusOK || len(payload.EVPNVNIs) != 1 || payload.EVPNVNIs[0].TenantVRF != "purple-net" || payload.EVPNVNIs[0].RemoteVTEPs[0] != "192.0.2.160" {
		t.Fatalf("status %d, VNIs %+v", rr.Code, payload.EVPNVNIs)
	}
	if peers := payload.VRFs[0].Peers; len(peers) != 2 || peers[1].AddressFamily != "l2VpnEvpn" || *peers[1].PrefixesSent != 2 {
		t.Fatalf("peers %+v", peers)
	}
	if raw := rr.Body.String(); !strings.Contains(raw, `"evpnVnis":[{"vni":300,"type":"L2"`) {
		t.Fatalf("unexpected encoding: %s", raw)
	}
}

// A node with no frr-k8s pod is a healthy answer that says so.
func TestFRRBGPNodeWithoutFRR(t *testing.T) {
	s := newNodeReadsServer(&fakeBGPCollector{result: probe.FRRBGP{Available: false}}, nil, []string{"worker-2"})
	rr, payload := getNodeRead[snapshot.FRRBGPResponse](t, s, "/api/v1/frr/bgp/worker-2")
	if rr.Code != http.StatusOK || payload.Metadata.SourceHealth != "healthy" || payload.Available || len(payload.Warnings) != 0 {
		t.Fatalf("expected 200 healthy and not available, got %d %+v", rr.Code, payload)
	}
	if raw := rr.Body.String(); !strings.Contains(raw, `"available":false`) || !strings.Contains(raw, `"vrfs":[]`) {
		t.Fatalf("expected available false and an empty list: %s", raw)
	}
}

func TestFRRBGPFailedProbeFallsBack(t *testing.T) {
	collector := &fakeBGPCollector{err: errors.New("vtysh: exit 1")}
	s := newNodeReadsServer(collector, nil, []string{"cnv-1", "worker-2"})

	// With a fixture: the fixture, degraded and marked.
	rr, payload := getNodeRead[snapshot.FRRBGPResponse](t, s, "/api/v1/frr/bgp/cnv-1")
	if rr.Code != http.StatusOK || payload.Metadata.SourceHealth != "degraded" || rr.Header().Get(headerSnapshotSourceHealth) != "degraded" {
		t.Fatalf("expected a degraded 200, got %d %+v", rr.Code, payload.Metadata)
	}
	if len(payload.Warnings) != 1 || payload.Warnings[0].Code != "LIVE_PROBE_FAILED" || !strings.Contains(payload.Warnings[0].Message, "vtysh: exit 1") {
		t.Fatalf("warnings %+v", payload.Warnings)
	}
	if len(payload.VRFs) != 2 || payload.Metadata.NodeName != "cnv-1" {
		t.Fatalf("expected the cnv-1 fixture, got %+v", payload)
	}

	// Without one: empty, not available, degraded. Never memoized.
	rr, payload = getNodeRead[snapshot.FRRBGPResponse](t, s, "/api/v1/frr/bgp/worker-2")
	if rr.Code != http.StatusOK || payload.Metadata.SourceHealth != "degraded" || payload.Available || len(payload.VRFs) != 0 || len(payload.Warnings) != 1 {
		t.Fatalf("expected an empty degraded answer, got %d %+v", rr.Code, payload)
	}
	getNodeRead[snapshot.FRRBGPResponse](t, s, "/api/v1/frr/bgp/worker-2")
	if collector.calls != 3 {
		t.Fatalf("a failed probe must not be remembered, got %d probes", collector.calls)
	}
}

func TestNodeReadsWithoutLiveProbing(t *testing.T) {
	s := newNodeReadsServer(nil, nil, []string{"cnv-1", "cnv-2"})
	rr, bgp := getNodeRead[snapshot.FRRBGPResponse](t, s, "/api/v1/frr/bgp/cnv-1")
	if rr.Code != http.StatusOK || bgp.Metadata.SourceHealth != "healthy" || len(bgp.Warnings) != 0 || len(bgp.VRFs) != 2 {
		t.Fatalf("the fixture is the whole answer without a cluster, got %d %+v", rr.Code, bgp)
	}
	rr, routes := getNodeRead[snapshot.HostRoutesResponse](t, s, "/api/v1/host/routes/cnv-1")
	if rr.Code != http.StatusOK || routes.Metadata.SourceHealth != "healthy" || len(routes.Routes) == 0 {
		t.Fatalf("host routes fixture, got %d %+v", rr.Code, routes.Metadata)
	}
	// A known node without a fixture has nothing to invent.
	rr, routes = getNodeRead[snapshot.HostRoutesResponse](t, s, "/api/v1/host/routes/cnv-2")
	if rr.Code != http.StatusOK || len(routes.Routes) != 0 || !strings.Contains(rr.Body.String(), `"routes":[]`) {
		t.Fatalf("expected an empty list for cnv-2, got %d %s", rr.Code, rr.Body.String())
	}
}

func TestHostRoutesLiveAnswerAndFallback(t *testing.T) {
	collector := &fakeRoutesCollector{result: probe.HostRoutes{
		Routes: []snapshot.HostRoute{{Destination: "10.254.254.0/24", Family: "ipv4", Gateway: "192.0.2.1", Device: "br-ex",
			TableID: 254, Protocol: "bgp", Type: "unicast", Metric: 20}},
		Warnings: []snapshot.Warning{{Code: snapshot.WarningVRFTablesUnavailable, Message: "no VRF names"}},
	}}
	s := newNodeReadsServer(nil, collector, []string{"cnv-1", "worker-1"})
	rr, payload := getNodeRead[snapshot.HostRoutesResponse](t, s, "/api/v1/host/routes/worker-1")
	if rr.Code != http.StatusOK || payload.Metadata.SourceHealth != "healthy" || payload.Metadata.SchemaVersion != "v1alpha1" {
		t.Fatalf("expected a healthy 200, got %d %+v", rr.Code, payload.Metadata)
	}
	if len(payload.Routes) != 1 || payload.Routes[0].Protocol != "bgp" || len(payload.Warnings) != 1 {
		t.Fatalf("unexpected payload %+v", payload)
	}
	if got := rr.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control %q", got)
	}

	collector.err = errors.New("no running pods on node")
	rr, payload = getNodeRead[snapshot.HostRoutesResponse](t, s, "/api/v1/host/routes/cnv-1")
	if rr.Code != http.StatusOK || payload.Metadata.SourceHealth != "degraded" || len(payload.Routes) == 0 {
		t.Fatalf("expected the degraded fixture, got %d %+v", rr.Code, payload.Metadata)
	}
	if last := payload.Warnings[len(payload.Warnings)-1]; last.Code != "LIVE_PROBE_FAILED" {
		t.Fatalf("warnings %+v", payload.Warnings)
	}
}

// The collector's own 404s name the route, which is how the plugin tells
// them from a proxy route that goes nowhere.
func TestNodeReadsNotFound(t *testing.T) {
	s := newNodeReadsServer(&fakeBGPCollector{result: liveBGP()}, &fakeRoutesCollector{}, []string{"worker-1"})
	cases := []struct{ path, want string }{
		{"/api/v1/frr/bgp/nope", `node "nope" not found; expected /api/v1/frr/bgp/<node>`},
		{"/api/v1/frr/bgp/", "expected /api/v1/frr/bgp/<node>"},
		{"/api/v1/frr/bgp", "expected /api/v1/frr/bgp/<node>"},
		{"/api/v1/frr/ospf/worker-1", "expected /api/v1/frr/bgp/<node>"},
		{"/api/v1/frr/bgp/worker-1/extra", "expected /api/v1/frr/bgp/<node>"},
		{"/api/v1/host/routes/nope", `node "nope" not found; expected /api/v1/host/routes/<node>`},
		{"/api/v1/host/rules/worker-1", "expected /api/v1/host/routes/<node>"},
	}
	for _, test := range cases {
		rr := httptest.NewRecorder()
		s.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, test.path, nil))
		if rr.Code != http.StatusNotFound || strings.TrimSpace(rr.Body.String()) != test.want {
			t.Errorf("%s: %d %q, want 404 %q", test.path, rr.Code, strings.TrimSpace(rr.Body.String()), test.want)
		}
	}

	rr := httptest.NewRecorder()
	s.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/v1/host/routes/worker-1", nil))
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST should be refused, got %d", rr.Code)
	}
}
