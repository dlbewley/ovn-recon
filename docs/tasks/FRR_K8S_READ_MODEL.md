# OVN Recon: the FRR-K8s read model (research)

Epic: `ovn-recon-az0` · Bead: `ovn-recon-az0.1`

## Summary

FRR-K8s publishes what BGP is configured to do, and whether its sessions are up, as
Kubernetes objects. This note records their shapes, how they map to a node, a VRF and a
RouteAdvertisements, what they leave out, and the design that follows for the physical
view. It was taken read-only from the hub on 2026-12-09 (OpenShift 5.0.3, FRR 10.4.3)
with the demo in `demo-rhone-26/demo/bgp` applied: one Primary Layer2 CUDN advertised to
one eBGP peer from all ten nodes. Sanitized captures are in `test/fixtures/frr/`.

## The case that prompted it

A node carries two VRFs, `example-p-cudn` and `mp5-udn-vrf`. Both belong to a Primary
CUDN. Only the second network is selected by a RouteAdvertisements, and its subnet is
advertised over an Established session. The physical view draws the two alike.

The reason: `findRouteAdvertisementForVrf` ties a VRF to a RouteAdvertisements only when
the RouteAdvertisements' **name** equals the VRF name. That holds for nothing here (the
RouteAdvertisements is `default`, the VRF `mp5-udn-vrf`), so no edge and no drawer row
appear. The name match is a coincidence of some VRF-lite examples, not a rule OVN-Kubernetes
follows.

## Objects

All are `frrk8s.metallb.io/v1beta1`. OpenShift keeps them in `openshift-frr-k8s`.

| Kind | Scope | Since (openshift/frr branch) | Written by |
|---|---|---|---|
| `FRRConfiguration` | namespaced | 4.17 or earlier | the user, and OVN-Kubernetes (`ovnk-generated-*`) |
| `FRRNodeState` | cluster, one per node, named for the node | 4.17 or earlier | the node's frr-k8s pod |
| `BGPSessionState` | namespaced, one per node, peer and VRF | **4.19** (`bgp_session_state_types.go` is absent on release-4.18) | the node's frr-k8s pod (`frr-status` container) |
| `FRRK8sConfiguration` | namespaced | not checked | operator settings; not needed |

### FRRConfiguration

| Field | Meaning |
|---|---|
| `spec.nodeSelector` | Nodes the configuration applies to. Empty on the user's object; one `kubernetes.io/hostname` on each generated one |
| `spec.bgp.routers[]` | One per ASN and VRF |
| `…routers[].asn` | Local ASN |
| `…routers[].vrf` | The VRF the router runs in. **Absent for the default VRF** |
| `…routers[].prefixes[]` | Prefixes the router originates (`network` statements) |
| `…routers[].imports[].vrf` | VRFs whose routes are leaked into this router (`import vrf`) |
| `…routers[].neighbors[]` | `address`, `asn`, `toAdvertise.allowed.{mode,prefixes}`, `toReceive.allowed.{mode,prefixes[].prefix}`, BFD and timers |
| `spec.raw.rawConfig` | Free-form FRR configuration appended to the rendered one |

### FRRNodeState

| Field | Meaning |
|---|---|
| `metadata.name` | The node |
| `status.runningConfig` | The text of `show running-config`: configuration, **not** state. It names every kernel VRF zebra sees (an empty `vrf X / exit-vrf` stanza), each `router bgp <asn> [vrf X]`, its `network` and `import vrf` lines, neighbours and route maps |
| `status.lastConversionResult`, `status.lastReloadResult` | `success`, or the error of the last render or reload |

It holds no session state, no received or advertised prefixes and no routes.

### BGPSessionState

| Field | Meaning |
|---|---|
| `status.node` | The node |
| `status.peer` | The neighbour's address |
| `status.vrf` | The VRF of the session. **Absent for the default VRF** |
| `status.bgpStatus` | FRR's state: `Idle`, `Connect`, `Active`, `OpenSent`, `OpenConfirm`, `Established` |
| `status.bfdStatus` | `up`, `down`, or `N/A` when the neighbour has no BFD profile |
| labels `frrk8s.metallb.io/node`, `/peer`, `/vrf` | The same three; `vrf` is the empty string for the default VRF |
| `metadata.ownerReferences[0]` | The node's `frr-k8s-*` Pod |

One object per node, peer and VRF; the name is `<node>-<random>`. It carries no ASN, no
uptime and no prefix counts.

## Mapping rules

**Object to node.** `BGPSessionState.status.node`; `FRRNodeState.metadata.name`; a
generated `FRRConfiguration`'s `spec.nodeSelector.matchLabels["kubernetes.io/hostname"]`.
A user's FRRConfiguration applies to every node its selector matches (all, when empty).

**Node to its FRR pod.** The owner reference of any of the node's BGPSessionStates. No pod
watch is needed.

**RouteAdvertisements to generated FRRConfiguration.** OVN-Kubernetes writes one
FRRConfiguration per RouteAdvertisements, selected FRRConfiguration and node:

- label `k8s.ovn.org/route-advertisements: <RouteAdvertisements name>`
- annotation `k8s.ovn.org/route-advertisements: <RouteAdvertisements>/<source FRRConfiguration>/<node>`
- no owner reference (the RouteAdvertisements is cluster-scoped, the object namespaced)

**Network to RouteAdvertisements.** Each NAD of a selected network carries the annotation
`k8s.ovn.org/route-advertisements: ["default"]`, a JSON list of the RouteAdvertisements
that advertise it. This is what OVN-Kubernetes resolved, so it beats re-evaluating
`networkSelectors` in the browser, and it works for a UDN as it does for a CUDN. The
existing selector match (`routeAdvertisementSelectsCudn`) stays as the fallback and for a
RouteAdvertisements that is not yet Accepted.

**VRF to network.** Unchanged: `findPrimaryNetworkForVrf` (status.vrfName, then the
network ID in `mp<ID>-udn-vrf`, then the name). FRR uses the kernel VRF name verbatim in
`routers[].vrf`, `imports[].vrf`, the running config and `BGPSessionState.status.vrf`, so
`mp5-udn-vrf` here and a network's own name where that fits in 15 characters.

**VRF to "advertised".** A VRF on node N is advertised when a generated FRRConfiguration
for N has a router whose `imports[].vrf` or own `vrf` names it. In the capture:

```yaml
routers:
- asn: 65002                    # default VRF: holds the session
  imports: [{vrf: mp5-udn-vrf}] # leaks the network's routes in
  prefixes: [10.65.0.0/24]      # originates the subnet
  neighbors:
  - address: 192.0.2.1
    asn: 65001
    toAdvertise: {allowed: {mode: filtered, prefixes: [10.65.0.0/24]}}
    toReceive:  {allowed: {mode: filtered, prefixes: [{prefix: 10.254.254.0/24}]}}
- asn: 65002
  vrf: mp5-udn-vrf              # the network's VRF: no neighbours
  imports: [{vrf: default}]     # learns what the default VRF learned
```

So the advertised prefixes of a VRF, per peer, are the default router's
`toAdvertise.allowed.prefixes` intersected with its `prefixes`; the peers are the
neighbours of the router that imports the VRF. This is the default (leaked) shape. With
VRF-lite (`spec.targetVRF`) the neighbours sit on the router whose `vrf` is the VRF and
the session's `status.vrf` names it; the same rule covers it, because it reads
neighbours from whichever router imports or is the VRF. VRF-lite was not on the hub and
is unverified.

**VRF to session.** For each peer found above, the BGPSessionState with that node, that
peer and the VRF of the router holding the neighbour (absent for default). In the leaked
shape the drawer must say the session runs in the default VRF; a filter on
`status.vrf == <this VRF>` finds nothing.

## What the objects do not say

| Question | Kubernetes objects | vtysh (verified on the hub) |
|---|---|---|
| Is the session up? | yes, `bgpStatus` | `show bgp vrf all summary json` |
| What are we configured to advertise? | yes, generated FRRConfiguration | running config |
| What did we actually send, and how many prefixes? | no | summary `pfxSnt`; `… neighbors <peer> advertised-routes json` |
| What did we receive? | no (only the `toReceive` filter) | summary `pfxRcd`; `show bgp vrf all ipv4 unicast json` |
| Peer ASN, uptime, flaps | ASN from the configuration only | summary `remoteAs`, `peerUptimeMsec`, `connectionsDropped` |
| Which kernel routes did BGP install? | no | `show ip route vrf all bgp` |

**NodeNetworkState does not report BGP-installed routes, by design.** After the peer
began advertising 10.254.254.0/24, `ip route` on the node showed it (`proto bgp`, in the
main table and in table 2109, `mp5-udn-vrf`), yet the node's NodeNetworkState listed no
route to it and had not updated. nmstate asks the kernel for routes one protocol at a
time from a fixed list (`SUPPORTED_ROUTE_PROTOCOL` in `rust/src/lib/nispor/route.rs`,
checked on nmstate's main branch 2026-12-09): `boot`, `static`, `ra`, `dhcp`, `mrouted`,
`keepalived`, `babel`. Neither `bgp` nor `kernel` is on it, so two classes never appear:

- routes a routing daemon installs (`bgp`, and `zebra`, `ospf`, `bird` and the rest);
- connected routes the kernel adds for each interface address (`proto kernel`).

No open nmstate issue or pull request proposes adding them; the one BGP-related issue
(nmstate/nmstate#3055) is about nmstate deleting `proto bgp` routes, not reporting them.
So NodeNetworkState will not come to hold these routes, and it cannot be the only source
of the Routes tab or the VRF drawers on a node that runs BGP.

**The kernel table can be read with its protocols from the node's frr-k8s pod.** It is
host-networked, and `ip -j route show table all` there returned every route with
`protocol`, `table`, `dev`, `gateway`, `metric` and `nhid` (on cnv-1: 2 `bgp`, 2 `dhcp`,
2 `ra`, 13 with no protocol, and the `kernel` ones). That is a superset of what nmstate
reports, so the collector can serve it (`az0.4`) and the plugin can lay it over the
NodeNetworkState routes: NodeNetworkState stays the source when the collector is off or
has no answer, with a note that daemon-installed and connected routes are not listed
(`az0.2`), and the collector's table replaces it for display when present (`az0.3`).

Watching is therefore enough for "what are we advertising, for which network, and is the
session up". Counts actually sent, anything learned, and uptime need the collector to run
`vtysh` in the node's frr-k8s pod, as it already execs into `openshift-frr-k8s`.

## EVPN shape and the reverse-import router

Observed on a second cluster (OpenShift 5, fixture `test/fixtures/frr/mixed-vrf-lite-leaked-evpn.json`),
facts only. **The leaked shape with EgressIP** (`green-net`, `targetVRF: ""`, advertisements
`PodNetwork` and `EgressIP`): the generated object has two routers. The first is in the default
VRF, with `imports: [{vrf: green-net}]`, the peer, and `prefixes` of the pod subnet plus one /32
per EgressIP, the same list as the neighbour's `toAdvertise`. The second has `vrf: green-net`,
`imports: [{vrf: default}]` and no neighbours (it leaks the default VRF's routes back into the
network's VRF). The session is in the default VRF. **The EVPN MAC-VRF shape** (`purple-net`, CUDN
`transport: EVPN`, `evpn.macVRF` `{vni: 300, routeTarget: 64513:300}`, `evpn.vtep` naming a `VTEP`
object whose `spec.cidrs` is one /32): the generated object has a single default-VRF router with
no `vrf` and no `imports`, whose only prefix, and only `toAdvertise` prefix, is the VTEP's /32
(`toReceive` is that /32 with `ge: 32, le: 32`). The network's VNI and route target appear only
in `spec.raw.rawConfig`, in an `address-family l2vpn evpn` stanza (`neighbor <peer> activate`,
`advertise-all-vni`, `vni 300` with `route-target import` and `export`). The router names no
network and the RouteAdvertisements still has `targetVRF: auto`. The BGPSessionState is in the
default VRF (empty `vrf` label), and the per-VNI state is only in vtysh (`show bgp l2vpn evpn
summary json`, `show evpn vni json`, where `tenantVrf` is the network's VRF).

The EVPN network's NetworkAttachmentDefinition `spec.config` carries the same settings as an `evpn`
block (`vtep`, and `macVRF` with `vni`, `routeTarget` and `vid`) beside `transport: evpn`; the
other five networks' configs have neither. A FRRConfiguration created by MetalLB (named
`metallb-<node>`, no `k8s.ovn.org/route-advertisements` label or annotation, `raw: {}`) can share the
default-VRF router and the peer of a generated object: its prefixes and its `filtered` neighbour
policy sit beside the generated router's, for the same BGPSessionState.

On the node (NodeNetworkState, `test/fixtures/nns/bgp-mixed-vrfs.json`, a capture filtered to the
six networks) the VTEP address and the advertised EgressIPs are addresses of the `br-ex` OVS
interface: the VTEP address as the node's address with its prefix length, each EgressIP as a /32
beside it. Observed:

- A VRF-lite network's VRF lists a VLAN sub-interface of the uplink bond (`bond0.<vid>`, controlled
  by the VRF) beside its `ovn-k8s-mp<network ID>` management port. The sub-interface carries a /30
  shared with the peer: the node holds one host address and the peer's address in the BGP
  neighbour is the other. The one VRF-lite network whose VRF has no such port is the one whose
  session was not Established.
- The EVPN network's VRF lists an SVI named for the network (`svl2-<network>`) beside its management
  port. The SVI is a VLAN on the VXLAN's linux-bridge, and its VLAN ID is the NAD's
  `evpn.macVRF.vid`. It can be `down` while the BGP session is Established. The bridge lists the
  `vxlan` device, whose `local` is the VTEP address.
- Management ports are `ignore` in nmstate and belong to `br-int`; a VRF itself can be `ignore`.

## Permissions

A plain authenticated user can list none of the three kinds. `cluster-reader` grants
`bgpsessionstates`, `frrconfigurations`, `frrk8sconfigurations` and `frrnodestates`; the
namespaced `view` role aggregates rules for the group too. The plugin watches with the
user's token, so each watch becomes a `Source` (`sourceOf`: loading, ok, absent,
forbidden, error) as the Network config tab's do, and the view says "BGP state is not
visible to you" instead of failing. The CRDs are absent where FRR is not an
`additionalRoutingCapabilities` provider; add `OVN_RECON_CRD_*` flags for them.

## Design that follows (decided with Dale, 2026-12-09)

BGP belongs in the **physical** view: FRR, the VRF device, the session from the node
address and the route leak are host-side and per node. The logical view's gateway router
knows nothing of BGP. The network scope gets a summary line, not a graph.

For `az0.2`:

1. **Association.** VRF to RouteAdvertisements goes through the network (the NAD
   annotation, selectors as fallback) and is corroborated by the node's generated
   FRRConfiguration. The RouteAdvertisements-name match goes.
2. **Badge.** An advertised VRF carries a badge on its node in the graph, coloured by the
   worst session state among its peers. An unadvertised VRF stays plain.
3. **Drawer.** The VRF drawer gets a BGP section: local ASN, prefixes advertised, each
   peer with ASN and session state (and BFD when it is not `N/A`), a line saying the
   session runs in the default VRF when it does, and links to the RouteAdvertisements,
   the source and generated FRRConfiguration, and the node's FRR pod. The pod link opens
   the console's pod page on its Terminal tab, through a `LinkOutProvider`.
4. **Degrading.** Without read access, the badge falls back to "selected by a
   RouteAdvertisements" from watches the plugin already has, and the drawer says the
   session state is not visible.

As built (`az0.2`), beyond the four points:

- A router shared by several advertised networks originates all their subnets, so a VRF's
  prefixes are narrowed to those inside its own network's subnets; when none is, every
  prefix the router is configured with is shown rather than nothing.
- BFD `down` on an Established session tones the badge as a session that is not up.
- The finding `bgp-session-not-established` needs an Accepted RouteAdvertisements and at
  least one BGPSessionState for the VRF's peers; a peer with no BGPSessionState at all is
  shown as "no session reported" and is not a finding.
- The network scope's line counts a node as established when every session to its peers is.
- The Routes tab and the VRF drawer's route table always say that daemon-installed and
  connected routes are not listed.

As built (`az0.7`), the EVPN shape:

- A network carried over EVPN (`transport: EVPN`, or an `evpn` block) is tied to a node's
  generated FRRConfiguration by the RouteAdvertisements it was generated for (its
  `k8s.ovn.org/route-advertisements` label), not by a router naming the VRF, since none
  does. Its peers are the neighbours of that configuration's default-VRF routers and the
  session is in the default VRF. The rule is for EVPN networks only: in the unicast shapes
  one RouteAdvertisements can cover several networks and the label does not say which VRF.
- That router's prefixes are the underlay's (the VTEP address), so the drawer shows them
  as "Underlay Prefixes" and lists no network prefix; the Session VRF row says EVPN rather
  than leaked. The network Summary's row reads "Advertised over EVPN by ...".
- A session's VRF is `status.vrf`, else the `frrk8s.metallb.io/vrf` label beside it.

As built (`az0.9`), EgressIP prefixes:

- A RouteAdvertisements advertising `EgressIP` makes the generated configuration's router
  originate each EgressIP assigned to the node as a host prefix beside the pod subnet. They
  lie outside the network's subnets, so the narrowing above used to drop them. A host
  prefix (/32, /128) the router originates for a RouteAdvertisements that advertises
  EgressIP, outside the network's subnets and inside the subnet of a host interface of the
  node (NodeNetworkState: not loopback, not a VRF or its members, not `ovn-k8s-mp*`, not
  link-local), is kept apart as `VrfBgp.egressIps`, each with that interface. No EgressIP
  object is watched; without the node's interfaces (the network Summary) none is told apart.
- They belong to the VRF whose router originates them, and the configuration is the
  RouteAdvertisements'. When that RouteAdvertisements also advertises other networks, the
  drawer lists the EgressIPs with those networks named and says which network's they are
  cannot be told; it does not guess.
- The drawer draws them as "EgressIP Prefixes" after Prefixes Advertised (inferred), and
  with the collector's answer they join Prefixes Sent, marked EgressIP. The network
  Summary's sentence is unchanged: it is cluster-wide, and EgressIPs are per node.
- A FRRConfiguration MetalLB created can add prefixes and neighbours to the same
  default-VRF router and session. It is not generated by OVN-Kubernetes, so it is never
  read into a VRF and its prefixes (MetalLB's service addresses) are not shown.

As built (`az0.8`), the VRF drawer's EVPN section (`topology/evpn.ts`):

- Drawn after BGP for a VRF whose network has an `evpn` block (the CUDN or UDN spec, else
  its NAD's config, which also gives each VRF's `vid`); it does not need the FRR sources.
- Rows: Transport (the EVPN routes are not listed), EVPN VRFs (VNI, route target, VLAN),
  VTEP (the object, its address on the node from the Node annotation else the VXLAN
  device's `vxlan.local`, the interface holding it, the VXLAN device and bridge), SVI
  (with its state), and FRR EVPN Configuration.
- FRR EVPN Configuration reads only `vni N` and the `route-target` lines under it inside
  `address-family l2vpn evpn` of the generated configuration's `spec.raw.rawConfig`
  (`parseRawEvpnVnis`), and says whether each matches the network's VNI and route target.
- An underlay prefix inside a VTEP CIDR, or equal to the VTEP's address on the node, is
  marked "VTEP address (underlay)" with the interface holding it.

As built (`az0.12`), FRR's own EVPN state, through the collector:

- `GET /api/v1/frr/bgp/<node>` runs a third exec, `show bgp l2vpn evpn summary json` and
  `show evpn vni json`. The EVPN peers join their VRF's `peers` as `addressFamily`
  `l2VpnEvpn`; the VNIs are `evpnVnis` (number, type, VXLAN device, `tenantVrf`, MAC and
  ARP/ND counts, remote VTEPs), left out on a node with none. The exec failing costs only
  this part (`EVPN_STATE_UNAVAILABLE`).
- The drawer's EVPN section adds two observed rows when the answer is live
  (`vrfEvpnRuntime`): "EVPN Sessions" (every `l2VpnEvpn` peer: state, uptime, sent,
  received, dropped; the counts are the session's, for every EVPN network of the node)
  and "VNIs in FRR" (the VNIs whose `tenantVrf` is this VRF; one with no `tenantVrf` is
  taken by its number). A VNI with no remote VTEP, or one the network does not declare,
  is marked.
- An answer with no `evpnVnis` says nothing about VNIs (no VNI on the node, or a
  collector older than the read), so the row is left out and never reads "none". With
  the read failed the section says "Not read" and why; with the collector off it is
  exactly the `az0.8` section.
- The Session VRF, Underlay Prefixes and unicast counters of the BGP section are
  unchanged: they count the IPv4 and IPv6 unicast families only.

As built (`az0.11`), three more findings on the VRF, each quiet unless FRRConfiguration is read:

- `bgp-vrf-no-uplink`: a VRF-lite router with a neighbour in a VRF that holds only its
  management port. Both it and `bgp-session-not-established` fire on such a VRF; this one
  says why.
- `evpn-vni-mismatch`: the raw `l2vpn evpn` stanza and the network's `evpn` block disagree
  (`rawEvpnProblems` in `topology/evpn.ts`).
- `route-advertisement-not-generated`: an Accepted RouteAdvertisements that selects the node
  (`matchLabels` only; needs the Nodes) with no configuration generated for the VRF.

As built (`az0.10`), four more things the drawer's BGP section says:

- `targetVRF` beside each RouteAdvertisements, as written (`auto`, or "not set").
- Accepted From Peers: each neighbour's `toReceive.allowed` (`all`, a filter's prefixes with
  their `ge` and `le`, or nothing, FRR-K8s' default).
- Routes Imported: a router in this VRF that imports another (`default` in the leaked
  shape), the return half of the leak.
- Raw Configuration: `spec.raw.rawConfig` verbatim behind an expander, not interpreted.

Later, not in `az0.2`:

- **Peers as nodes.** A `bgp-peer` node (address, ASN) beside the LLDP neighbours, the
  session as an edge from the node's uplink, and advertised VRFs edged to it. Expected to
  take iteration.
- **Every peer of a node's FRR.** A node-level table of all sessions in all VRFs, with
  prefixes sent and received, from the collector.
- **A terminal on the FRR pod inside OVN Recon.** An idea only.

## Initial Beads Backlog Mapping

| Bead | Type | P | Title | Depends on |
|---|---|---|---|---|
| `ovn-recon-az0` | epic | 2 | Routing and BGP: from RouteAdvertisements to FRR sessions to kernel routes | |
| `ovn-recon-az0.1` | task | 2 | Research: FRR-K8s read model and how it maps to nodes, VRFs and RouteAdvertisements (this note) | |
| `ovn-recon-az0.2` | feature | 2 | BGP in the physical view: advertised badge on the VRF and a BGP section in its drawer | `az0.1` |
| `ovn-recon-az0.3` | feature | 3 | Route provenance: mark kernel routes learned by BGP and show what each RouteAdvertisements advertises | `az0.1`, `az0.4` |
| `ovn-recon-az0.4` | feature | 3 | Collector: BGP runtime per node from vtysh (peers, prefixes sent and received, BGP routes) | `az0.1` |
| `ovn-recon-az0.5` | feature | 3 | Draw BGP peers as nodes in the physical view | `az0.2` |
