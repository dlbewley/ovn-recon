package snapshot

// The host routes contract: the response of GET /api/v1/host/routes/{node},
// the node's kernel routing tables with the protocol that installed each
// route, read with `ip -j route show table all` in a host-networked pod on
// the node (ovn-recon-az0.4). NodeNetworkState lists only the routes of a
// fixed set of protocols (boot, static, ra, dhcp, mrouted, keepalived,
// babel), so routes a routing daemon installs (bgp) and connected routes
// (kernel) never reach it; this is the table as the kernel holds it.
// Mirrored by collector/api/host-routes.schema.json and by the plugin's
// types in src/types.ts; host_routes_contract_test.go keeps them in step.
//
// Runtime state, never cached.

// HostRoutesSchemaVersion is metadata.schemaVersion of a host routes response.
const HostRoutesSchemaVersion = "v1alpha1"

// WarningVRFTablesUnavailable: the VRF devices could not be read, so no
// route names its VRF; tableId still tells the tables apart.
const WarningVRFTablesUnavailable = "VRF_TABLES_UNAVAILABLE"

// The kernel's well-known routing tables.
const (
	RouteTableDefault = 253
	RouteTableMain    = 254
	RouteTableLocal   = 255
)

// HostRoutesResponse is one node's kernel routes.
type HostRoutesResponse struct {
	Metadata Metadata  `json:"metadata"`
	Warnings []Warning `json:"warnings"`
	// Routes holds every table but the kernel's own `local` table (255):
	// IPv4 then IPv6, each in the kernel's order. Empty, never absent.
	Routes []HostRoute `json:"routes"`
}

// HostRoute is one route. What `ip` leaves out because it is the default
// is filled in: protocol boot, type unicast, table 254, metric 0.
type HostRoute struct {
	// Destination is always a prefix: `default` reads 0.0.0.0/0 or ::/0 and
	// a host route carries /32 or /128, as NodeNetworkState spells them.
	Destination string `json:"destination"`
	// Family is ipv4 or ipv6.
	Family  string `json:"family"`
	Gateway string `json:"gateway,omitempty"`
	Device  string `json:"device,omitempty"`
	// TableID is the routing table: 254 is main. NodeNetworkState's
	// table-id is the same number.
	TableID int `json:"tableId"`
	// VRF is the VRF device whose table this is; absent for a table no VRF
	// owns.
	VRF string `json:"vrf,omitempty"`
	// Protocol is who installed the route, as iproute2 names it: kernel,
	// boot, static, dhcp, ra, bgp, zebra, ... (a number where it has no
	// name).
	Protocol string `json:"protocol"`
	// Type is unicast, local, broadcast, anycast, multicast, unreachable,
	// blackhole, prohibit or throw.
	Type   string `json:"type"`
	Metric int64  `json:"metric"`
	// Source is the preferred source address (prefsrc).
	Source string `json:"source,omitempty"`
	Scope  string `json:"scope,omitempty"`
	// NextHops is set for a multipath route only, which then has no
	// gateway or device of its own.
	NextHops []HostRouteNextHop `json:"nextHops,omitempty"`
}

// HostRouteNextHop is one leg of a multipath route.
type HostRouteNextHop struct {
	Gateway string `json:"gateway,omitempty"`
	Device  string `json:"device,omitempty"`
	Weight  int    `json:"weight,omitempty"`
}

// HostRoutesFixtures reads per-node host routes responses from
// <dir>/<node>.json.
type HostRoutesFixtures struct {
	dir string
}

// NewHostRoutesFixtures reads fixtures from dir; an empty dir has none.
func NewHostRoutesFixtures(dir string) *HostRoutesFixtures {
	return &HostRoutesFixtures{dir: dir}
}

// GetByNode returns the node's fixture, or ErrNotFound.
func (f *HostRoutesFixtures) GetByNode(nodeName string) (HostRoutesResponse, error) {
	var payload HostRoutesResponse
	if f == nil {
		return payload, ErrNotFound
	}
	if err := readNodeFixture(f.dir, nodeName, "host routes", &payload); err != nil {
		return HostRoutesResponse{}, err
	}
	if payload.Metadata.NodeName == "" {
		payload.Metadata.NodeName = nodeName
	}
	if payload.Warnings == nil {
		payload.Warnings = []Warning{}
	}
	if payload.Routes == nil {
		payload.Routes = []HostRoute{}
	}
	return payload, nil
}
