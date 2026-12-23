package snapshot

// The BGP runtime contract: the response of GET /api/v1/frr/bgp/{node},
// what the node's FRR is doing, read with vtysh in the frr container of the
// node's frr-k8s pod (ovn-recon-az0.4). The FRR-K8s objects say what is
// configured and whether a session is up; this says what was sent and
// learned (docs/tasks/FRR_K8S_READ_MODEL.md). Mirrored by
// collector/api/frr-bgp.schema.json and by the plugin's types in
// src/types.ts; frr_bgp_contract_test.go keeps the schema and these types
// in step.
//
// Like the OVS bonds it is runtime state and is never cached.

// FRRBGPSchemaVersion is metadata.schemaVersion of a BGP runtime response.
const FRRBGPSchemaVersion = "v1alpha1"

// Warning codes of a BGP runtime response, beside LIVE_PROBE_FAILED.
const (
	// WarningBGPRoutesTruncated: a VRF's table or a peer's advertised list
	// was cut at the limit; totalRoutes and prefixesSent keep the counts.
	WarningBGPRoutesTruncated = "BGP_ROUTES_TRUNCATED"
	// WarningBGPAdvertisedUnavailable: the advertised routes of one or more
	// peers could not be read; their lists are empty, not known to be.
	WarningBGPAdvertisedUnavailable = "BGP_ADVERTISED_UNAVAILABLE"
	// WarningEVPNStateUnavailable: the EVPN commands could not be run; the
	// l2vpn evpn peers and evpnVnis are missing, not known to be absent.
	WarningEVPNStateUnavailable = "EVPN_STATE_UNAVAILABLE"
)

// BGP address families as FRR's summary keys them. Any other key FRR
// prints is passed through on a peer as it is.
const (
	BGPIPv4Unicast = "ipv4Unicast"
	BGPIPv6Unicast = "ipv6Unicast"
	// BGPL2VPNEVPN is the EVPN family: a peer in it carries the MAC and IP
	// routes of every EVPN network of the node (ovn-recon-az0.12).
	BGPL2VPNEVPN = "l2VpnEvpn"
)

// FRRBGPResponse is one node's BGP runtime state.
type FRRBGPResponse struct {
	Metadata Metadata  `json:"metadata"`
	Warnings []Warning `json:"warnings"`
	// Available is false when the node has no frr-k8s pod: there is no FRR
	// to ask, which is an answer and not a failure. VRFs is then empty.
	Available bool `json:"available"`
	// VRFs holds every VRF FRR runs BGP in, the default VRF first, then by
	// name. Empty, never absent.
	VRFs []BGPVRF `json:"vrfs"`
	// EVPNVNIs is every VNI zebra knows, by number, from `show evpn vni
	// json` (ovn-recon-az0.12). Absent on a node with none.
	EVPNVNIs []EVPNVNI `json:"evpnVnis,omitempty"`
}

// EVPNVNI is one VNI of `show evpn vni json`: what the node learned over
// the tunnel. TenantVRF is the kernel VRF, which ties the VNI to a network
// at runtime with no naming rule.
type EVPNVNI struct {
	VNI int64 `json:"vni"`
	// Type is L2 (a MAC-VRF) or L3 (an IP-VRF).
	Type           string `json:"type,omitempty"`
	VXLANInterface string `json:"vxlanInterface,omitempty"`
	TenantVRF      string `json:"tenantVrf,omitempty"`
	// MACs and ARPND count what an L2 VNI holds, local and remote.
	MACs  *int64 `json:"macs,omitempty"`
	ARPND *int64 `json:"arpNd,omitempty"`
	// RemoteVTEPs is the tunnel endpoints the VNI reaches, in address
	// order. Empty, never absent.
	RemoteVTEPs []string `json:"remoteVteps"`
}

// BGPVRF is one BGP instance: FRR names it for the kernel VRF, and
// "default" for the default VRF.
type BGPVRF struct {
	Name     string `json:"name"`
	RouterID string `json:"routerId,omitempty"`
	LocalAS  int64  `json:"localAs,omitempty"`
	// Peers has one entry per neighbour and address family, by address
	// then family. Empty for a VRF that only imports routes.
	Peers []BGPPeer `json:"peers"`
	// Routes is the VRF's BGP table (IPv4 then IPv6 unicast, in prefix
	// order), cut at the limit; TotalRoutes counts them all.
	Routes      []BGPRoute `json:"routes"`
	TotalRoutes int        `json:"totalRoutes"`
}

// BGPPeer is one neighbour in one address family, from
// `show bgp vrf all summary json`.
type BGPPeer struct {
	// Address is the neighbour as FRR keys it: an address, or an interface
	// name for an unnumbered session.
	Address       string `json:"address"`
	AddressFamily string `json:"addressFamily"`
	Hostname      string `json:"hostname,omitempty"`
	RemoteAS      int64  `json:"remoteAs"`
	LocalAS       int64  `json:"localAs"`
	// State is FRR's session state: Idle, Connect, Active, OpenSent,
	// OpenConfirm or Established.
	State string `json:"state"`
	// PeerState is FRR's summary of the peer (OK, Admin, Policy, ...).
	PeerState string `json:"peerState,omitempty"`
	// UptimeMs is how long the session has been in its state.
	UptimeMs               *int64 `json:"uptimeMs,omitempty"`
	PrefixesReceived       *int64 `json:"prefixesReceived,omitempty"`
	PrefixesSent           *int64 `json:"prefixesSent,omitempty"`
	ConnectionsEstablished *int64 `json:"connectionsEstablished,omitempty"`
	ConnectionsDropped     *int64 `json:"connectionsDropped,omitempty"`
	// Advertised is what was sent to the peer, read for an Established
	// IPv4 or IPv6 unicast session and empty otherwise.
	Advertised []BGPAdvertisedRoute `json:"advertised"`
}

// BGPAdvertisedRoute is one prefix of
// `show bgp vrf <vrf> <afi> unicast neighbors <peer> advertised-routes json`.
type BGPAdvertisedRoute struct {
	Prefix  string `json:"prefix"`
	NextHop string `json:"nextHop,omitempty"`
	// ASPath is empty for a prefix this node originates.
	ASPath string `json:"asPath"`
	Origin string `json:"origin,omitempty"`
	Metric *int64 `json:"metric,omitempty"`
}

// BGPRoute is one prefix of a VRF's BGP table with every path to it.
type BGPRoute struct {
	Prefix        string    `json:"prefix"`
	AddressFamily string    `json:"addressFamily"`
	Paths         []BGPPath `json:"paths"`
}

// BGPPath is one path of `show bgp vrf all <afi> unicast json`.
type BGPPath struct {
	Valid bool `json:"valid"`
	Best  bool `json:"best"`
	// Peer is the neighbour the path was learned from; absent for a path
	// this node originates or imports from another VRF.
	Peer string `json:"peer,omitempty"`
	// ASPath is empty for a locally originated path.
	ASPath    string   `json:"asPath"`
	Origin    string   `json:"origin,omitempty"`
	NextHops  []string `json:"nextHops"`
	Metric    *int64   `json:"metric,omitempty"`
	LocalPref *int64   `json:"localPref,omitempty"`
	// SourceVRF is the VRF the path was imported from (nhVrfName).
	SourceVRF string `json:"sourceVrf,omitempty"`
}

// FRRBGPFixtures reads per-node BGP runtime responses from
// <dir>/<node>.json: the fallback when a live probe fails and the whole
// answer when the collector runs without a cluster.
type FRRBGPFixtures struct {
	dir string
}

// NewFRRBGPFixtures reads fixtures from dir; an empty dir has none.
func NewFRRBGPFixtures(dir string) *FRRBGPFixtures {
	return &FRRBGPFixtures{dir: dir}
}

// GetByNode returns the node's fixture, or ErrNotFound.
func (f *FRRBGPFixtures) GetByNode(nodeName string) (FRRBGPResponse, error) {
	var payload FRRBGPResponse
	if f == nil {
		return payload, ErrNotFound
	}
	if err := readNodeFixture(f.dir, nodeName, "BGP runtime", &payload); err != nil {
		return FRRBGPResponse{}, err
	}
	if payload.Metadata.NodeName == "" {
		payload.Metadata.NodeName = nodeName
	}
	if payload.Warnings == nil {
		payload.Warnings = []Warning{}
	}
	if payload.VRFs == nil {
		payload.VRFs = []BGPVRF{}
	}
	return payload, nil
}
