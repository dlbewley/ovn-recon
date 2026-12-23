package snapshot

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// The contracts of the per-node runtime reads added with ovn-recon-az0.4:
// GET /api/v1/frr/bgp/{node} and GET /api/v1/host/routes/{node}.

func loadSchema(t *testing.T, path string) jsonObject {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var schema jsonObject
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	return schema
}

type schemaObject struct {
	name   string
	schema jsonObject
	goType reflect.Type
}

// assertSchemaMatchesTypes keeps a schema and its Go types in step both
// ways: every JSON field a type emits is a schema property and the
// reverse, and a field is required exactly when Go always emits it.
func assertSchemaMatchesTypes(t *testing.T, objects []schemaObject) {
	t.Helper()
	for _, object := range objects {
		var fields, always []string
		for index := 0; index < object.goType.NumField(); index++ {
			field := object.goType.Field(index)
			name, options, _ := strings.Cut(field.Tag.Get("json"), ",")
			if name == "" || name == "-" {
				t.Fatalf("%s.%s has no JSON name", object.goType.Name(), field.Name)
			}
			fields = append(fields, name)
			if !strings.Contains(options, "omitempty") {
				always = append(always, name)
			}
		}
		properties := []string{}
		for name := range schemaAt(t, object.schema, "properties") {
			properties = append(properties, name)
		}
		if !reflect.DeepEqual(sorted(properties), sorted(fields)) {
			t.Errorf("%s: schema properties %v, Go fields %v", object.name, sorted(properties), sorted(fields))
		}
		if required := stringsOf(object.schema["required"]); !reflect.DeepEqual(sorted(required), sorted(always)) {
			t.Errorf("%s: schema requires %v, Go always emits %v", object.name, sorted(required), sorted(always))
		}
		if object.schema["additionalProperties"] != false {
			t.Errorf("%s: schema must set additionalProperties false", object.name)
		}
	}
}

func assertConforms(t *testing.T, schema jsonObject, label string, value any) {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("encode %s: %v", label, err)
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("decode %s: %v", label, err)
	}
	if problems := validateAgainst(schema, decoded, "response"); len(problems) > 0 {
		t.Errorf("%s does not conform to the schema:\n  %s", label, strings.Join(problems, "\n  "))
	}
}

// assertFixturesConform validates every <dir>/<node>.json as it is on
// disk, and returns the nodes.
func assertFixturesConform(t *testing.T, schema jsonObject, dir string) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no fixtures found in %s: %v", dir, err)
	}
	nodes := []string{}
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		var decoded any
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		if problems := validateAgainst(schema, decoded, "response"); len(problems) > 0 {
			t.Errorf("fixture %s does not conform to the schema:\n  %s", path, strings.Join(problems, "\n  "))
		}
		nodes = append(nodes, strings.TrimSuffix(filepath.Base(path), ".json"))
	}
	return nodes
}

const (
	frrBGPSchemaPath      = "../../api/frr-bgp.schema.json"
	frrBGPFixtureDir      = "../../fixtures/frr-bgp"
	hostRoutesSchemaPath  = "../../api/host-routes.schema.json"
	hostRoutesFixtureDir  = "../../fixtures/host-routes"
	notAFixtureNodeEscape = "../snapshots/cnv-1"
)

func TestFRRBGPSchemaMatchesGoTypes(t *testing.T) {
	schema := loadSchema(t, frrBGPSchemaPath)
	vrf := schemaAt(t, schema, "properties", "vrfs", "items")
	peer := schemaAt(t, vrf, "properties", "peers", "items")
	route := schemaAt(t, vrf, "properties", "routes", "items")
	assertSchemaMatchesTypes(t, []schemaObject{
		{"response", schema, reflect.TypeOf(FRRBGPResponse{})},
		{"metadata", schemaAt(t, schema, "properties", "metadata"), reflect.TypeOf(Metadata{})},
		{"warning", schemaAt(t, schema, "properties", "warnings", "items"), reflect.TypeOf(Warning{})},
		{"vrf", vrf, reflect.TypeOf(BGPVRF{})},
		{"peer", peer, reflect.TypeOf(BGPPeer{})},
		{"advertised", schemaAt(t, peer, "properties", "advertised", "items"), reflect.TypeOf(BGPAdvertisedRoute{})},
		{"route", route, reflect.TypeOf(BGPRoute{})},
		{"path", schemaAt(t, route, "properties", "paths", "items"), reflect.TypeOf(BGPPath{})},
		{"evpnVni", schemaAt(t, schema, "properties", "evpnVnis", "items"), reflect.TypeOf(EVPNVNI{})},
	})
	version := stringsOf(schemaAt(t, schema, "properties", "metadata", "properties", "schemaVersion")["enum"])
	if !reflect.DeepEqual(version, []string{FRRBGPSchemaVersion}) {
		t.Errorf("schemaVersion enum %v, Go %q", version, FRRBGPSchemaVersion)
	}
}

func TestFRRBGPResponsesConformToSchema(t *testing.T) {
	schema := loadSchema(t, frrBGPSchemaPath)
	number := int64(1)
	at := time.Date(2026, 12, 9, 20, 15, 0, 0, time.UTC)

	full := FRRBGPResponse{
		Metadata:  Metadata{SchemaVersion: FRRBGPSchemaVersion, GeneratedAt: at, SourceHealth: SourceDegraded, NodeName: "worker-1"},
		Warnings:  []Warning{{Code: "LIVE_PROBE_FAILED", Message: "example"}, {Code: WarningBGPRoutesTruncated, Message: "example"}},
		Available: true,
		VRFs: []BGPVRF{{
			Name: "default", RouterID: "192.0.2.72", LocalAS: 65002, TotalRoutes: 1,
			Peers: []BGPPeer{{
				Address: "192.0.2.1", AddressFamily: BGPIPv4Unicast, Hostname: "edge-router", RemoteAS: 65001, LocalAS: 65002,
				State: "Established", PeerState: "OK", UptimeMs: &number, PrefixesReceived: &number, PrefixesSent: &number,
				ConnectionsEstablished: &number, ConnectionsDropped: &number,
				Advertised: []BGPAdvertisedRoute{{Prefix: "10.65.0.0/24", NextHop: "0.0.0.0", Origin: "IGP", Metric: &number}},
			}},
			Routes: []BGPRoute{{Prefix: "10.254.254.0/24", AddressFamily: BGPIPv4Unicast, Paths: []BGPPath{{
				Valid: true, Best: true, Peer: "192.0.2.1", ASPath: "65001", Origin: "IGP", NextHops: []string{"192.0.2.1"},
				Metric: &number, LocalPref: &number, SourceVRF: "default",
			}}}},
		}},
		EVPNVNIs: []EVPNVNI{
			{VNI: 300, Type: "L2", VXLANInterface: "vxlan300", TenantVRF: "red", MACs: &number, ARPND: &number, RemoteVTEPs: []string{"192.0.2.160"}},
			{VNI: 301, RemoteVTEPs: []string{}},
		},
	}
	assertConforms(t, schema, "full response", full)

	bare := FRRBGPResponse{
		Metadata: Metadata{SchemaVersion: FRRBGPSchemaVersion, GeneratedAt: at, SourceHealth: SourceHealthy, NodeName: "worker-2"},
		Warnings: []Warning{},
		VRFs: []BGPVRF{{Name: "red", Peers: []BGPPeer{{Address: "eth0", AddressFamily: "l2VpnEvpn", State: "Active", Advertised: []BGPAdvertisedRoute{}}},
			Routes: []BGPRoute{{Prefix: "10.0.0.0/8", AddressFamily: BGPIPv6Unicast, Paths: []BGPPath{{NextHops: []string{}}}}}}},
	}
	assertConforms(t, schema, "bare response", bare)
	assertConforms(t, schema, "not available", FRRBGPResponse{Metadata: bare.Metadata, Warnings: []Warning{}, VRFs: []BGPVRF{}})

	fixtures := NewFRRBGPFixtures(frrBGPFixtureDir)
	for _, node := range assertFixturesConform(t, schema, frrBGPFixtureDir) {
		payload, err := fixtures.GetByNode(node)
		if err != nil || payload.Metadata.NodeName != node {
			t.Errorf("fixture %s: %v, names node %q", node, err, payload.Metadata.NodeName)
		}
	}
}

func TestFRRBGPFixturesGetByNode(t *testing.T) {
	fixtures := NewFRRBGPFixtures(frrBGPFixtureDir)
	payload, err := fixtures.GetByNode("cnv-1")
	if err != nil {
		t.Fatalf("cnv-1: %v", err)
	}
	if !payload.Available || len(payload.VRFs) != 2 || len(payload.VRFs[0].Peers) != 1 || len(payload.VRFs[0].Peers[0].Advertised) != 1 {
		t.Fatalf("cnv-1 fixture should carry one peer with one advertised prefix, got %+v", payload.VRFs)
	}
	for _, node := range []string{"no-such-node", "", notAFixtureNodeEscape} {
		if _, err := fixtures.GetByNode(node); err != ErrNotFound {
			t.Errorf("GetByNode(%q) = %v, want ErrNotFound", node, err)
		}
	}
	if _, err := NewFRRBGPFixtures("").GetByNode("cnv-1"); err != ErrNotFound {
		t.Errorf("no directory should have no fixtures, got %v", err)
	}
}

func TestHostRoutesSchemaMatchesGoTypes(t *testing.T) {
	schema := loadSchema(t, hostRoutesSchemaPath)
	route := schemaAt(t, schema, "properties", "routes", "items")
	assertSchemaMatchesTypes(t, []schemaObject{
		{"response", schema, reflect.TypeOf(HostRoutesResponse{})},
		{"metadata", schemaAt(t, schema, "properties", "metadata"), reflect.TypeOf(Metadata{})},
		{"warning", schemaAt(t, schema, "properties", "warnings", "items"), reflect.TypeOf(Warning{})},
		{"route", route, reflect.TypeOf(HostRoute{})},
		{"nextHop", schemaAt(t, route, "properties", "nextHops", "items"), reflect.TypeOf(HostRouteNextHop{})},
	})
	version := stringsOf(schemaAt(t, schema, "properties", "metadata", "properties", "schemaVersion")["enum"])
	if !reflect.DeepEqual(version, []string{HostRoutesSchemaVersion}) {
		t.Errorf("schemaVersion enum %v, Go %q", version, HostRoutesSchemaVersion)
	}
}

func TestHostRoutesResponsesConformToSchema(t *testing.T) {
	schema := loadSchema(t, hostRoutesSchemaPath)
	at := time.Date(2026, 12, 9, 20, 15, 0, 0, time.UTC)

	full := HostRoutesResponse{
		Metadata: Metadata{SchemaVersion: HostRoutesSchemaVersion, GeneratedAt: at, SourceHealth: SourceDegraded, NodeName: "worker-1"},
		Warnings: []Warning{{Code: WarningVRFTablesUnavailable, Message: "example"}},
		Routes: []HostRoute{
			{Destination: "10.254.254.0/24", Family: "ipv4", Gateway: "192.0.2.1", Device: "br-ex", TableID: 2109, VRF: "mp5-udn-vrf",
				Protocol: "bgp", Type: "unicast", Metric: 20, Source: "192.0.2.72", Scope: "link"},
			{Destination: "::/0", Family: "ipv6", TableID: RouteTableMain, Protocol: "bgp", Type: "unicast",
				NextHops: []HostRouteNextHop{{Gateway: "fe80::1", Device: "eth0", Weight: 1}, {}}},
		},
	}
	assertConforms(t, schema, "full response", full)
	assertConforms(t, schema, "empty response", HostRoutesResponse{Metadata: full.Metadata, Warnings: []Warning{}, Routes: []HostRoute{}})

	fixtures := NewHostRoutesFixtures(hostRoutesFixtureDir)
	for _, node := range assertFixturesConform(t, schema, hostRoutesFixtureDir) {
		payload, err := fixtures.GetByNode(node)
		if err != nil || payload.Metadata.NodeName != node {
			t.Errorf("fixture %s: %v, names node %q", node, err, payload.Metadata.NodeName)
		}
	}
}

func TestHostRoutesFixturesGetByNode(t *testing.T) {
	fixtures := NewHostRoutesFixtures(hostRoutesFixtureDir)
	payload, err := fixtures.GetByNode("cnv-1")
	if err != nil {
		t.Fatalf("cnv-1: %v", err)
	}
	bgp := 0
	for _, route := range payload.Routes {
		if route.Protocol == "bgp" {
			bgp++
		}
	}
	if bgp != 2 {
		t.Fatalf("cnv-1 fixture should carry the BGP route in the main table and in its VRF, got %d", bgp)
	}
	for _, node := range []string{"no-such-node", "", notAFixtureNodeEscape} {
		if _, err := fixtures.GetByNode(node); err != ErrNotFound {
			t.Errorf("GetByNode(%q) = %v, want ErrNotFound", node, err)
		}
	}
	if _, err := NewHostRoutesFixtures("").GetByNode("cnv-1"); err != ErrNotFound {
		t.Errorf("no directory should have no fixtures, got %v", err)
	}
}
