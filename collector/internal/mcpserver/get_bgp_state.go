package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

const (
	bgpVRFsDefaultLimit = 20
	bgpVRFsMaxLimit     = 100
	// bgpPrefixesShown caps a peer's advertised list and a VRF's BGP table in
	// one answer. The counts are always whole.
	bgpPrefixesShown = 40

	bgpStateEstablished = "Established"
)

// GetBGPStateInput is get_bgp_state's arguments.
type GetBGPStateInput struct {
	Node           string `json:"node" jsonschema:"The node whose FRR to read, exactly as list_nodes names it"`
	VRF            string `json:"vrf,omitempty" jsonschema:"Return only this VRF, by name. default is the default VRF"`
	Peer           string `json:"peer,omitempty" jsonschema:"Return only the sessions with this neighbour: its address, or the interface of an unnumbered session"`
	Prefix         string `json:"prefix,omitempty" jsonschema:"An IP address or CIDR. Narrows each peer's advertised list and each VRF's BGP table to the prefixes that equal, cover or lie inside it, and makes the summary say whether it is advertised. Use it for 'is this network advertised from this node?'"`
	ResponseFormat string `json:"response_format,omitempty" jsonschema:"concise (default): per VRF its peers with state, counters and advertised prefixes. detailed: adds each VRF's BGP table (what was learned, with paths), and next hop and AS path on advertised prefixes"`
	Limit          int    `json:"limit,omitempty" jsonschema:"Most VRFs to return. Default 20, at most 100"`
	Offset         int    `json:"offset,omitempty" jsonschema:"VRFs to skip, for the next page"`
}

// GetBGPStateOutput is get_bgp_state's answer.
type GetBGPStateOutput struct {
	Node         string         `json:"node"`
	Live         bool           `json:"live" jsonschema:"true only when this was read from the node just now. false means fixture or placeholder data that says nothing about the node's present state"`
	Provenance   string         `json:"provenance" jsonschema:"Where the answer came from, in a sentence. Repeat it when you report BGP state"`
	SourceHealth string         `json:"sourceHealth" jsonschema:"healthy, or degraded when the live read failed"`
	GeneratedAt  string         `json:"generatedAt,omitempty" jsonschema:"When the answer was produced (RFC 3339)"`
	Warnings     []Warning      `json:"warnings,omitempty" jsonschema:"LIVE_PROBE_FAILED carries the reason a live read failed. BGP_ADVERTISED_UNAVAILABLE: some peers' advertised lists could not be read and are empty, not known to be empty. BGP_ROUTES_TRUNCATED: the collector cut a list; the counts are still whole. EVPN_STATE_UNAVAILABLE: the EVPN commands could not be run, so l2VpnEvpn peers and evpnVnis are missing, not known to be absent"`
	Available    bool           `json:"available" jsonschema:"false when the node has no frr-k8s pod: FRR does not run there, so it has no BGP sessions. That is an answer, not a failure (unless live is false too, when nothing is known)"`
	Total        int            `json:"total" jsonschema:"VRFs FRR runs BGP in on the node, before filtering and paging"`
	Summary      string         `json:"summary" jsonschema:"The result in a sentence or two: sessions up and down, and with prefix whether it is advertised"`
	VRFs         []BGPVRFState  `json:"vrfs"`
	EVPNVNIs     []EVPNVNIState `json:"evpnVnis,omitempty" jsonschema:"The node's EVPN VNIs as zebra reports them (show evpn vni): absent when the node has none. With vrf, only that VRF's. An EVPN session is a peer with addressFamily l2VpnEvpn in vrfs"`
	More         string         `json:"more,omitempty" jsonschema:"Present when VRFs were left out: how to get them"`
	ConsoleLink  string         `json:"consoleLink" jsonschema:"The node's physical topology in OVN Recon, which draws its VRFs with their BGP state"`
	NotCovered   string         `json:"notCovered" jsonschema:"What this answer cannot see, and where to look instead"`
}

// EVPNVNIState is one EVPN VNI on the node.
type EVPNVNIState struct {
	VNI            int64    `json:"vni"`
	Type           string   `json:"type,omitempty" jsonschema:"L2 (a MAC-VRF: one layer 2 segment) or L3 (an IP-VRF: routing between segments)"`
	VXLANInterface string   `json:"vxlanInterface,omitempty"`
	TenantVRF      string   `json:"tenantVrf,omitempty" jsonschema:"The kernel VRF the VNI belongs to: the same name as a vrfs entry and as get_host_routes' vrf"`
	MACs           *int64   `json:"macs,omitempty" jsonschema:"MAC addresses the VNI holds, local and remote"`
	ARPND          *int64   `json:"arpNd,omitempty" jsonschema:"ARP and neighbour entries the VNI holds"`
	RemoteVTEPs    []string `json:"remoteVteps" jsonschema:"Tunnel endpoints the VNI reaches. Empty means no other VTEP has joined it: nothing is reachable over the tunnel"`
}

// BGPVRFState is one BGP instance on the node.
type BGPVRFState struct {
	Name        string          `json:"name" jsonschema:"The kernel VRF's name, or default"`
	RouterID    string          `json:"routerId,omitempty"`
	LocalAS     int64           `json:"localAs,omitempty"`
	Peers       []BGPPeerState  `json:"peers" jsonschema:"One entry per neighbour and address family. Empty for a VRF that only imports routes: its sessions are then in the default VRF"`
	TotalRoutes int             `json:"totalRoutes" jsonschema:"Prefixes in this VRF's BGP table (originated, imported and learned)"`
	Routes      []BGPTableRoute `json:"routes,omitempty" jsonschema:"The BGP table: with response_format detailed, or the prefixes that match the prefix argument"`
	RoutesNote  string          `json:"routesNote,omitempty" jsonschema:"Present when routes were left out of the list"`
}

// BGPPeerState is one neighbour in one address family.
type BGPPeerState struct {
	Address            string               `json:"address" jsonschema:"The neighbour: an address, or an interface name for an unnumbered session"`
	AddressFamily      string               `json:"addressFamily" jsonschema:"ipv4Unicast, ipv6Unicast, or another family FRR reports (l2VpnEvpn)"`
	Hostname           string               `json:"hostname,omitempty"`
	RemoteAS           int64                `json:"remoteAs"`
	LocalAS            int64                `json:"localAs"`
	State              string               `json:"state" jsonschema:"Established means the session is up. Idle, Connect, Active, OpenSent and OpenConfirm all mean it is not: nothing is advertised to or learned from this peer"`
	PeerState          string               `json:"peerState,omitempty" jsonschema:"FRR's own summary: OK, Admin (shut down by configuration), Policy (a missing policy blocks the session's routes), ..."`
	UptimeSeconds      *int64               `json:"uptimeSeconds,omitempty" jsonschema:"How long the session has been in its state. Short on an Established session means it flapped recently"`
	PrefixesReceived   *int64               `json:"prefixesReceived,omitempty"`
	PrefixesSent       *int64               `json:"prefixesSent,omitempty" jsonschema:"How many prefixes this node advertises to the peer"`
	ConnectionsDropped *int64               `json:"connectionsDropped,omitempty" jsonschema:"Times the session went down since FRR started. Above zero on an Established session means it has been flapping"`
	Advertised         []BGPAdvertisedEntry `json:"advertised" jsonschema:"The prefixes advertised to this peer. Read only for an Established IPv4 or IPv6 unicast session; empty otherwise, and narrowed by the prefix argument"`
	AdvertisedNote     string               `json:"advertisedNote,omitempty" jsonschema:"Present when the list is not the whole of what was sent, and why"`
	// Detailed only.
	ConnectionsEstablished *int64 `json:"connectionsEstablished,omitempty"`
}

// BGPAdvertisedEntry is one prefix sent to a peer.
type BGPAdvertisedEntry struct {
	Prefix  string `json:"prefix"`
	NextHop string `json:"nextHop,omitempty" jsonschema:"Detailed only. 0.0.0.0 or :: means this node sets itself as the next hop"`
	ASPath  string `json:"asPath,omitempty" jsonschema:"Detailed only. Empty for a prefix this node originates"`
}

// BGPTableRoute is one prefix of a VRF's BGP table.
type BGPTableRoute struct {
	Prefix string         `json:"prefix"`
	Paths  []BGPTablePath `json:"paths"`
}

// BGPTablePath is one path to a prefix.
type BGPTablePath struct {
	Best      bool     `json:"best" jsonschema:"The path FRR chose and gave the kernel"`
	Valid     bool     `json:"valid"`
	Peer      string   `json:"peer,omitempty" jsonschema:"The neighbour it was learned from. Absent for a path this node originates or imports from another VRF"`
	ASPath    string   `json:"asPath,omitempty" jsonschema:"Empty for a locally originated path"`
	NextHops  []string `json:"nextHops,omitempty"`
	SourceVRF string   `json:"sourceVrf,omitempty" jsonschema:"The VRF the path was imported (leaked) from"`
}

const getBGPStateDescription = `Read what BGP is doing on one node right now: for each VRF that FRR runs BGP in, every peer's remote and local AS, session state, uptime, prefixes sent and received, connections dropped, and the prefixes advertised to it. Use it for "is this network actually advertised from this node?", "is the BGP session to the router up?" or "why can an external router not reach a pod network?".

The collector runs vtysh in the node's frr-k8s pod at the moment of the call. FRR-K8s objects in the cluster say what is configured; this says what was sent and learned.

Reading the answer:
- Check live first. live false means the collector could not read the node, or runs without a cluster, and what is shown is fixture or placeholder data: say so whenever you report it, and never present it as the node's present state. provenance says which.
- EVPN: a session carrying EVPN routes is a peer with addressFamily l2VpnEvpn, and evpnVnis lists each VNI with its tenant VRF, MAC and neighbour counts and remote VTEPs. A VNI with no remote VTEP reaches nothing over the tunnel. evpnVnis is absent on a node with no EVPN.
- available false (with live true) means the node has no frr-k8s pod, so it runs no BGP. That is normal on a cluster, or a node, that advertises nothing.
- A peer whose state is not Established advertises nothing and learns nothing. prefixesSent 0 on an Established session means the session is up and nothing is selected for advertisement.
- Pass prefix (an address or CIDR) to ask about one network: advertised and the BGP table are narrowed to it and summary says to which peers it is advertised.
- A network's own VRF often has no peers: ovn-kubernetes peers in the default VRF and leaks routes between the two. Look for the network's prefix in the advertised lists of the default VRF's peers, and for sourceVrf on its paths.

It does not say which user-defined network or RouteAdvertisements a VRF or prefix belongs to: match a prefix to a network by its subnet (find takes a CIDR). The routes BGP installed in the kernel are in get_host_routes (protocol bgp). Read-only; same data as the collector's GET /api/v1/frr/bgp/{node}.`

func registerGetBGPState(server *sdk.Server, d deps) {
	addTool(server, &sdk.Tool{
		Name:        "get_bgp_state",
		Title:       "Read a node's BGP sessions and advertised prefixes",
		Description: getBGPStateDescription,
	}, func(ctx context.Context, _ *sdk.CallToolRequest, input GetBGPStateInput) (*sdk.CallToolResult, GetBGPStateOutput, error) {
		output, err := getBGPState(ctx, d, input)
		return nil, output, err
	})
}

func getBGPState(ctx context.Context, d deps, input GetBGPStateInput) (GetBGPStateOutput, error) {
	detailed, err := parseFormat(input.ResponseFormat)
	if err != nil {
		return GetBGPStateOutput{}, err
	}
	var wanted *netip.Prefix
	if raw := strings.TrimSpace(input.Prefix); raw != "" {
		prefix, err := parseDestination(raw)
		if err != nil {
			return GetBGPStateOutput{}, fmt.Errorf("prefix %q is not an IP address or CIDR. Give one such as 10.65.0.0/24 or 10.65.0.7", raw)
		}
		wanted = &prefix
	}
	node, known, err := knownNode(ctx, d, input.Node)
	if err != nil {
		return GetBGPStateOutput{}, err
	}
	payload, live, err := d.source.FRRBGP(ctx, node)
	if errors.Is(err, snapshot.ErrNotFound) {
		return GetBGPStateOutput{}, errUnknownNode(node, known)
	}
	if err != nil {
		return GetBGPStateOutput{}, fmt.Errorf("the collector could not read the BGP state of node %q (%v). Retry shortly; list_nodes shows whether the collector reaches that node", node, err)
	}

	output := GetBGPStateOutput{
		Node:         node,
		Live:         live,
		SourceHealth: payload.Metadata.SourceHealth,
		GeneratedAt:  timestamp(payload.Metadata.GeneratedAt),
		Warnings:     warningsOf(payload.Warnings),
		Available:    payload.Available,
		Total:        len(payload.VRFs),
		VRFs:         []BGPVRFState{},
		ConsoleLink:  d.links.nodePhysical(node),
		NotCovered:   "BGP runtime only, as this node's FRR reports it. Which network or RouteAdvertisements a VRF or prefix belongs to, the FRRConfiguration behind a session, and the peer's own side are not here: the node's physical view in the console (" + d.links.nodePhysical(node) + ") ties a VRF to its network and RouteAdvertisements. Kernel routes are in get_host_routes.",
	}
	output.Provenance = runtimeProvenance(live, payload.Warnings, "vtysh in the node's frr-k8s pod", output.GeneratedAt)

	vrfs := payload.VRFs
	if name := strings.TrimSpace(input.VRF); name != "" {
		names := make([]string, 0, len(vrfs))
		kept := []snapshot.BGPVRF{}
		for _, vrf := range vrfs {
			names = append(names, vrf.Name)
			if vrf.Name == name {
				kept = append(kept, vrf)
			}
		}
		if len(kept) == 0 {
			if len(names) == 0 {
				return GetBGPStateOutput{}, fmt.Errorf("node %q reports no BGP instance at all, so there is no VRF %q. %s", node, name, output.Provenance)
			}
			return GetBGPStateOutput{}, fmt.Errorf("node %q runs no BGP in a VRF named %q. Its BGP VRFs: %s", node, name, listNames(names))
		}
		vrfs = kept
	}
	peerFilter := strings.TrimSpace(input.Peer)
	if peerFilter != "" {
		peers := []string{}
		found := false
		for _, vrf := range vrfs {
			for _, peer := range vrf.Peers {
				peers = append(peers, peer.Address)
				found = found || peer.Address == peerFilter
			}
		}
		if !found {
			if len(peers) == 0 {
				return GetBGPStateOutput{}, fmt.Errorf("node %q has no BGP peer at all in the VRFs read, so there is no peer %q. %s", node, peerFilter, output.Provenance)
			}
			return GetBGPStateOutput{}, fmt.Errorf("node %q has no BGP peer %q. Its peers: %s", node, peerFilter, listNames(dedupe(peers)))
		}
	}

	window, err := paginate(len(vrfs), input.Limit, input.Offset, bgpVRFsDefaultLimit, bgpVRFsMaxLimit)
	if err != nil {
		return GetBGPStateOutput{}, err
	}
	output.More = window.more("VRFs", "pass vrf=NAME for one VRF")

	tally := bgpTally{wanted: wanted}
	for index, vrf := range vrfs {
		entry := BGPVRFState{Name: vrf.Name, RouterID: vrf.RouterID, LocalAS: vrf.LocalAS, Peers: []BGPPeerState{}, TotalRoutes: vrf.TotalRoutes}
		for _, peer := range vrf.Peers {
			if peerFilter != "" && peer.Address != peerFilter {
				continue
			}
			entry.Peers = append(entry.Peers, bgpPeerState(vrf.Name, peer, wanted, detailed, &tally))
		}
		if detailed || wanted != nil {
			entry.Routes, entry.RoutesNote = bgpTableRoutes(vrf, wanted)
		}
		if index >= window.start && index < window.end {
			output.VRFs = append(output.VRFs, entry)
		}
	}
	output.Summary = tally.summary(payload, live, len(vrfs))
	wantedVRF := strings.TrimSpace(input.VRF)
	lonely := 0
	for _, vni := range payload.EVPNVNIs {
		if wantedVRF != "" && vni.TenantVRF != wantedVRF {
			continue
		}
		remote := vni.RemoteVTEPs
		if remote == nil {
			remote = []string{}
		}
		if len(remote) == 0 {
			lonely++
		}
		output.EVPNVNIs = append(output.EVPNVNIs, EVPNVNIState{
			VNI: vni.VNI, Type: vni.Type, VXLANInterface: vni.VXLANInterface, TenantVRF: vni.TenantVRF,
			MACs: vni.MACs, ARPND: vni.ARPND, RemoteVTEPs: remote,
		})
	}
	if count := len(output.EVPNVNIs); count > 0 {
		output.Summary += fmt.Sprintf(" %d EVPN VNIs", count)
		if lonely > 0 {
			output.Summary += fmt.Sprintf(", %d with no remote VTEP", lonely)
		}
		output.Summary += "."
	}
	return output, nil
}

// bgpTally counts what the summary reports, over every VRF kept by the
// filters (not only the page shown).
type bgpTally struct {
	wanted      *netip.Prefix
	sessions    int
	down        []string
	advertisers []string
	unreadPeers int
}

func bgpPeerState(vrf string, peer snapshot.BGPPeer, wanted *netip.Prefix, detailed bool, tally *bgpTally) BGPPeerState {
	entry := BGPPeerState{
		Address:            peer.Address,
		AddressFamily:      peer.AddressFamily,
		Hostname:           peer.Hostname,
		RemoteAS:           peer.RemoteAS,
		LocalAS:            peer.LocalAS,
		State:              peer.State,
		PeerState:          peer.PeerState,
		PrefixesReceived:   peer.PrefixesReceived,
		PrefixesSent:       peer.PrefixesSent,
		ConnectionsDropped: peer.ConnectionsDropped,
		Advertised:         []BGPAdvertisedEntry{},
	}
	if peer.UptimeMs != nil {
		seconds := *peer.UptimeMs / 1000
		entry.UptimeSeconds = &seconds
	}
	if detailed {
		entry.ConnectionsEstablished = peer.ConnectionsEstablished
	}
	label := fmt.Sprintf("%s (AS %d, %s, VRF %s)", peer.Address, peer.RemoteAS, peer.State, vrf)
	tally.sessions++
	established := peer.State == bgpStateEstablished
	if !established {
		tally.down = append(tally.down, label)
	}

	matched := 0
	for _, route := range peer.Advertised {
		if wanted != nil && !prefixesRelated(*wanted, route.Prefix) {
			continue
		}
		matched++
		if len(entry.Advertised) >= bgpPrefixesShown {
			continue
		}
		advertised := BGPAdvertisedEntry{Prefix: route.Prefix}
		if detailed {
			advertised.NextHop, advertised.ASPath = route.NextHop, route.ASPath
		}
		entry.Advertised = append(entry.Advertised, advertised)
	}
	if wanted != nil && matched > 0 {
		tally.advertisers = append(tally.advertisers, label)
	}

	sent := int64(len(peer.Advertised))
	if peer.PrefixesSent != nil {
		sent = *peer.PrefixesSent
	}
	switch {
	case !established:
		entry.AdvertisedNote = "The session is not Established, so nothing is advertised to this peer."
	case len(peer.Advertised) == 0 && sent > 0:
		tally.unreadPeers++
		entry.AdvertisedNote = fmt.Sprintf("%d prefixes were sent, but the list was not read (only IPv4 and IPv6 unicast lists are, and see warnings). Not known to be empty.", sent)
	case matched > len(entry.Advertised):
		entry.AdvertisedNote = fmt.Sprintf("Showing %d of %d. Pass prefix=CIDR to ask about one network.", len(entry.Advertised), matched)
	case wanted == nil && int64(len(peer.Advertised)) < sent:
		entry.AdvertisedNote = fmt.Sprintf("The collector read %d of the %d prefixes sent. Pass prefix=CIDR to ask about one network.", len(peer.Advertised), sent)
	case wanted != nil && matched == 0:
		entry.AdvertisedNote = fmt.Sprintf("Nothing that equals, covers or lies inside %s is advertised to this peer (%d prefixes sent in all).", wanted, sent)
	}
	return entry
}

func bgpTableRoutes(vrf snapshot.BGPVRF, wanted *netip.Prefix) ([]BGPTableRoute, string) {
	routes := []BGPTableRoute{}
	matched := 0
	for _, route := range vrf.Routes {
		if wanted != nil && !prefixesRelated(*wanted, route.Prefix) {
			continue
		}
		matched++
		if len(routes) >= bgpPrefixesShown {
			continue
		}
		entry := BGPTableRoute{Prefix: route.Prefix, Paths: make([]BGPTablePath, 0, len(route.Paths))}
		for _, path := range route.Paths {
			entry.Paths = append(entry.Paths, BGPTablePath{Best: path.Best, Valid: path.Valid, Peer: path.Peer, ASPath: path.ASPath, NextHops: path.NextHops, SourceVRF: path.SourceVRF})
		}
		routes = append(routes, entry)
	}
	note := ""
	switch {
	case matched > len(routes):
		note = fmt.Sprintf("Showing %d of %d matching prefixes. Pass prefix=CIDR to narrow.", len(routes), matched)
	case wanted == nil && len(vrf.Routes) < vrf.TotalRoutes:
		note = fmt.Sprintf("The collector holds %d of this VRF's %d prefixes. Pass prefix=CIDR to ask about one; match_route answers from the kernel table, which is whole.", len(vrf.Routes), vrf.TotalRoutes)
	case wanted != nil && matched == 0 && len(vrf.Routes) < vrf.TotalRoutes:
		note = fmt.Sprintf("No match among the %d of %d prefixes the collector holds for this VRF; the rest were not read.", len(vrf.Routes), vrf.TotalRoutes)
	}
	return routes, note
}

func (t bgpTally) summary(payload snapshot.FRRBGPResponse, live bool, vrfs int) string {
	var b strings.Builder
	if !live {
		b.WriteString("Not live data. ")
	}
	switch {
	case !payload.Available && live:
		b.WriteString("This node has no frr-k8s pod, so FRR does not run here and the node has no BGP sessions and advertises nothing. That is not a failure.")
		return b.String()
	case !payload.Available:
		b.WriteString("Nothing is known about BGP on this node: it was not read live and there is no fixture for it.")
		return b.String()
	case t.sessions == 0:
		fmt.Fprintf(&b, "FRR runs BGP in %d VRFs with no peer session among them.", vrfs)
	case len(t.down) == 0:
		fmt.Fprintf(&b, "%d BGP sessions in %d VRFs, all Established.", t.sessions, vrfs)
	default:
		fmt.Fprintf(&b, "%d of %d BGP sessions are not Established: %s.", len(t.down), t.sessions, listInOrder(t.down))
	}
	if t.wanted != nil {
		switch {
		case len(t.advertisers) > 0:
			fmt.Fprintf(&b, " %s is advertised to %s.", t.wanted, listInOrder(t.advertisers))
		case t.unreadPeers > 0:
			fmt.Fprintf(&b, " %s is in no advertised list that was read, but %d peers' lists could not be read: not known.", t.wanted, t.unreadPeers)
		default:
			fmt.Fprintf(&b, " %s is not advertised to any peer from this node.", t.wanted)
		}
	}
	return b.String()
}

// parseDestination reads an address or a CIDR as a prefix; an address is its
// own host prefix.
func parseDestination(raw string) (netip.Prefix, error) {
	raw = strings.TrimSpace(raw)
	if prefix, err := netip.ParsePrefix(raw); err == nil {
		return netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()).Masked(), nil
	}
	address, err := netip.ParseAddr(raw)
	if err != nil {
		return netip.Prefix{}, err
	}
	address = address.Unmap().WithZone("")
	return netip.PrefixFrom(address, address.BitLen()), nil
}

// prefixCovers says whether outer holds all of inner.
func prefixCovers(outer, inner netip.Prefix) bool {
	return outer.Addr().Is4() == inner.Addr().Is4() && outer.Bits() <= inner.Bits() && outer.Contains(inner.Addr())
}

// prefixesRelated says whether a route's prefix equals, covers or lies
// inside the one asked about.
func prefixesRelated(wanted netip.Prefix, raw string) bool {
	prefix, err := parseDestination(raw)
	if err != nil {
		return false
	}
	return prefixCovers(prefix, wanted) || prefixCovers(wanted, prefix)
}

// listInOrder joins up to namesInAnError items, keeping their order.
func listInOrder(items []string) string {
	if len(items) <= namesInAnError {
		return strings.Join(items, ", ")
	}
	return fmt.Sprintf("%s, and %d more", strings.Join(items[:namesInAnError], ", "), len(items)-namesInAnError)
}

func dedupe(items []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, item := range items {
		if !seen[item] {
			seen[item] = true
			out = append(out, item)
		}
	}
	return out
}
