# OVN Collector (Phase 2 Skeleton)

This component provides a Go-based server-side collector for Phase 2 logical OVN visualization.

## Current State

This scaffold includes:
- `cmd/ovn-collector` entrypoint
- `internal/snapshot` canonical payload types and file store
- `internal/probe` typed OVN parser + snapshot assembly pipeline
- in-cluster pod exec runner for live OVN interrogation
- HTTP endpoints for health/readiness and node-scoped snapshot retrieval
- fixture corpus under `fixtures/snapshots` (`cnv-1` carries the `policy`
  section, all three node fixtures the `services` section)
- collector-local `Makefile` and `Dockerfile`

## Endpoints

- `GET /healthz`
- `GET /readyz`
- `GET /api/v1/snapshots/:nodeName`: one node's zone snapshot
- `GET /api/v1/snapshots`: every reachable node's zone snapshot in one
  response (`ClusterLogicalTopology`)
- `GET /api/v1/sections/<section>[,<section>]/snapshots[/:nodeName]`: the
  same two endpoints with optional sections added (see below)
- `GET /api/v1/status`: the aggregate's envelope without its databases: per
  zone its node, `generatedAt`, source health, OVN version and warnings, the
  aggregate's own warnings, and while the start-up cache sweep runs its
  progress (`warmUp: {nodes, done}`). Zones resolve exactly as for the
  aggregate, so the two agree. The plugin's collector status line polls this
  ([schema](api/collector-status.schema.json), ovn-recon-1zx)
- `GET /api/v1/attachments`: how many pods each user-defined OVN network has
  on each node, by NAD, counted from the `Logical_Switch_Port` rows of the
  zones that hold live data (`zones` names them; a node missing there is
  unknown, not zero). Counts only, no pod names. The network page reads this
  instead of watching pods
  ([schema](api/network-attachments.schema.json), ovn-recon-nfs.4)
- `GET /api/v1/lookup/<ip|mac|cidr|name>/<value>`: where an address or a name
  is, across every stored zone snapshot (see [Lookup](#lookup))
- `GET /api/v1/ovs/bonds/:nodeName`: runtime state of the bonds inside one
  node's OVS bridges, read live (see [OVS bonds](#ovs-bonds))
- `GET /api/v1/frr/bgp/:nodeName`: what the node's FRR is doing with BGP,
  read live with `vtysh` (see [BGP runtime](#bgp-runtime))
- `GET /api/v1/host/routes/:nodeName`: the node's kernel routing tables with
  each route's protocol, read live (see [Host routes](#host-routes))
- `POST /mcp`: a read-only Model Context Protocol server over the same data,
  only with `COLLECTOR_MCP_ENABLED=true` (see [MCP server](#mcp-server))

### Who may call the REST routes

With `COLLECTOR_REST_AUTH_MODE=token`, which the operator always sets, every
`/api/v1` route needs `Authorization: Bearer <token>` from a user who may `get`
`nodes` (`ovn-recon-49x`). The console puts the signed-in user's token on each
request it forwards to a plugin and the plugin's nginx passes it on, so the
plugin sends nothing itself. The check is the one
[direct-access mode](#direct-access-mode) makes for `/mcp`, with the same
30-second reuse of a verdict.

| Request | Answer |
|---|---|
| no token, or one the API server rejects | `401` |
| a valid token whose user may not get nodes | `403` |
| the reviews cannot be made, or the mode has another value | `503`; nothing is served |

Each refusal is one line starting `ovn-recon collector: `, by which the plugin
tells it from a 401 or 403 of the console's own. `/healthz` and `/readyz` are
always open, and the MCP tools are not affected: they read the collector in
process. Unset, the routes answer anyone and the collector logs a warning at
start-up. That is for running it locally, and for an operator older than the
check, which grants the collector no permission to review tokens.

Example:

```bash
curl -s http://localhost:8090/api/v1/snapshots/worker-a
curl -s --compressed http://localhost:8090/api/v1/sections/policy,services/snapshots/worker-a
curl -s --compressed 'http://localhost:8090/api/v1/snapshots/worker-a?include=policy,services'
```

### Optional sections

Both snapshot endpoints can add optional sections to a response. Without
them a response carries the ladder tables only, which is what the topology
views fetch. There are two equivalent spellings, served by the same code:

- In the path: `/api/v1/sections/<section>[,<section>]/snapshots[/:nodeName]`.
  **This is the one the console plugin uses, and the one to use for anything
  that reaches the collector through the OpenShift console.** The console's
  plugin asset handler forwards a request's path and drops its query string,
  so a query parameter silently never arrives (`ovn-recon-e2b.12`).
- As a query parameter: `?include=<section>[,<section>]` (the parameter may
  also repeat). Convenient for direct use with `curl`.

A request that uses both gets the union.

| Section | Adds to `database` | NB tables |
|---|---|---|
| `policy` | `acls`, `portGroups`, `addressSets` | `ACL`, `Port_Group`, `Address_Set` |
| `services` | `loadBalancers`, `loadBalancerGroups` | `Load_Balancer`, `Load_Balancer_Group` |

An unknown section name is a `400` whose body lists the valid ones. In a
response, an absent section key means the section was not requested or not
collected; an empty array means it was collected and the table is empty.

The sections exist because of their size. Measured on a ten-node cluster with
a few hundred Services and NetworkPolicies, the ladder tables are 100 to
200 KB per node, the policy tables add about 1 MB and the service tables
about 200 KB, and both are nearly identical in every zone, so a polling
topology view (and above all the aggregate, which would repeat them once per
node) should not carry them. The collector still reads every table in one
transaction and caches one full snapshot per node; the section list only
selects what a response carries, so asking for a section never triggers a
second collection. The aggregate endpoint honours it too, but a client that
wants section data for a cluster-wide view should read it from one node's
snapshot.

The `services` section is populated: `loadBalancers` are the NB rows as
stored (`vips` maps `"vip:port"` to the comma-separated backend list, empty
for a VIP without endpoints; `externalIds` name the owning Service) and
`loadBalancerGroups` are the named sets that switches and routers attach by
uuid (`logicalSwitches[].loadBalancerGroup`, `logicalRouters[].loadBalancerGroup`).
A switch or router sees its own `loadBalancer` rows plus the members of each
group it attaches.

The `policy` section is populated too (`ovn-recon-e2b.5`). `acls` are the NB
rows as stored: `priority`, `direction` (`from-lport` or `to-lport`),
`action`, `match`, `tier`, the logging columns when set (`log`, `severity`,
`meter`, `label`), `options` and `externalIds`. `portGroups` carry `name`,
`ports` (switch port uuids) and `acls` (ACL uuids); every row is delivered,
including the groups with neither. `addressSets` carry `name` and
`addresses`. An ACL applies where it is attached: to the member ports of a
port group that lists it, or to every port of a switch that lists it in
`logicalSwitches[].acls`. Inside a `match`, `@name` is a port group and
`$name` an address set, both by `name`; the collector does not resolve them.
The owner of each row is in `externalIds` (`k8s.ovn.org/owner-controller`,
`k8s.ovn.org/owner-type`, `k8s.ovn.org/name`, `k8s.ovn.org/id`). Under
interconnect a zone's port groups list only that zone's own ports, so read a
port's groups from its own node's snapshot.

### Lookup

`GET /api/v1/lookup/<kind>/<value>` answers "where is this address or name?"
with every row, in every zone, that holds it (`ovn-recon-tpp.1`).

```bash
curl -s --compressed http://localhost:8090/api/v1/lookup/ip/10.131.0.70
curl -s --compressed http://localhost:8090/api/v1/lookup/mac/0a:58:0a:83:00:46
curl -s --compressed http://localhost:8090/api/v1/lookup/cidr/10.1.2.0%2F24
curl -s --compressed http://localhost:8090/api/v1/lookup/name/thanos-querier
```

| Kind | Value | Matches |
|---|---|---|
| `ip` | one IPv4 or IPv6 address | rows that hold the address, and CIDRs that contain it |
| `mac` | six octets, any common spelling | rows that hold the MAC |
| `cidr` | `address/length` (host bits are masked off) | the same CIDR, CIDRs that contain it, and addresses and CIDRs inside it |
| `name` | text, case-insensitive substring | switch port, switch and router names, and network identities |

**Everything is in the path; nothing is read from a query string.** The
console's plugin asset handler drops query strings (`ovn-recon-e2b.12`), and
it also decodes the path before forwarding it, so a CIDR's `%2F` reaches the
collector as a literal slash. The value is therefore everything after the
kind segment: `/lookup/cidr/10.1.2.0%2F24` and `/lookup/cidr/10.1.2.0/24` are
the same request. Encode the value (`encodeURIComponent`) so that it survives
any hop that does not decode.

**A lookup reads stored snapshots only.** With live probing that is the
snapshot cache: whatever entry each current node has, however old and
whichever collector build wrote it. A lookup never collects, never starts
the background refresh a snapshot request would, and never answers from the
fixture files. Without live probing it searches the fixture corpus, as the
snapshot endpoints serve it. Each hit carries `snapshotGeneratedAt`, and
`zones` lists every zone that was searched with its snapshot time, so a
client can say how old an answer is; to refresh, request the snapshots and
look up again. A node with no cache entry is not searched and is named in a
`ZONE_NOT_CACHED` warning; a collector that probes live but has no cache
(`COLLECTOR_CACHE_DIR` unset) answers with no zones and a
`LOOKUP_CACHE_DISABLED` warning.

What is searched, by `table` and `matchedField`:

| Table | `ip` and `cidr` | `mac` | `name` |
|---|---|---|---|
| `Logical_Switch_Port` | `addresses`, `dynamicAddresses`, `portSecurity` | the same three | `name`, `externalIds.namespace` |
| `Logical_Router_Port` | `networks` | `mac` | |
| `NAT` | `externalIp`, `logicalIp` | `externalMac` | |
| `Logical_Router_Static_Route` | `ipPrefix` | | |
| `Logical_Switch` | `otherConfig.subnet`, `otherConfig.ipv6_prefix` | | `name`, `externalIds.k8s.ovn.org/network` |
| `Logical_Router` | | | `name`, `externalIds.k8s.ovn.org/network` |
| `Load_Balancer` | `vips` (the address of each key) | | |

Load balancer VIPs are matched only in a snapshot that carries the `services`
section. A cache entry written by a current collector does; an entry left by
a collector that predates the section, or a ladder-only fixture, does not.

`matchType` says how the stored value relates to the query:

- `exact`: the stored address, CIDR or name equals it.
- `containment`: a stored CIDR contains the queried address or CIDR. The row
  is about a range the query falls in (a subnet-wide SNAT rule, a route, a
  switch subnet), not about the address itself. A zero-length prefix (a
  default route) is never a containment match.
- `within` (`cidr` only): the stored address or CIDR lies inside the queried
  CIDR.
- `substring` (`name` only): the stored name contains the text.

An address written with a mask on a port (`100.88.0.5/16` on a router port or
a remote switch port) is that port's address: it matches on the address and
never by the mask beside it. A row is one hit however many of its fields
match (a pod port holds its address in `addresses` and in `portSecurity`);
the best match type is reported, and between equals the first field in the
table above.

Each hit:

```json
{
  "node": "worker-a",
  "table": "Logical_Switch_Port",
  "rowUuid": "0b6a4d0e-…",
  "rowName": "openshift-monitoring_thanos-querier-7b7bd6f866-nhwtv",
  "construct": { "kind": "switch", "name": "worker-a", "uuid": "5c1f…" },
  "network": "default",
  "owner": { "kind": "Pod", "namespace": "openshift-monitoring", "name": "thanos-querier-7b7bd6f866-nhwtv" },
  "matchedField": "addresses",
  "matchedValue": "0a:58:0a:83:00:46 10.131.0.70",
  "matchType": "exact",
  "snapshotGeneratedAt": "2026-11-10T12:00:00Z"
}
```

- `node` is the zone. The same row seen from another zone is another hit.
- `construct` is the switch that lists a port, the router that lists a port,
  NAT rule or static route, or the row itself when it is a switch or router.
  It is absent for a load balancer, which many switches and routers attach,
  and for a row nothing in the zone references.
- `network` is the `k8s.ovn.org/network` identity (`default`,
  `cluster_udn_<name>`, `<namespace>_<name>`): the row's own
  `k8s.ovn.org/network` external_id, else the network of its
  `k8s.ovn.org/owner-controller`, else the same from its construct, else
  `default`. These are the plugin's classification rules
  (`logicalClassification.ts`, `ovnOwner.ts`), not a second set.
- `owner` is present when external_ids name one: `Pod` for a switch port
  flagged `pod=true` with a `namespace` (the pod name is the last
  underscore-separated segment of the port name; the `pod` external_id is a
  flag, not a name); the `k8s.ovn.org/kind` and `k8s.ovn.org/owner`
  (`namespace/name`) pair that load balancers carry; otherwise
  `k8s.ovn.org/owner-type` with `k8s.ovn.org/name` as written.
- `rowName` is absent for `NAT` and `Logical_Router_Static_Route`, which have
  no name column.

**Every hit is returned; none is chosen.** User-defined network subnets may
overlap, and the transit and join subnets are the same in every network, so
one address is often in several networks at once, in one zone. Use `network`
and `construct` to tell the hits apart.

A name lookup matches the names OVN stores. Those spell a network with dots
for dashes (`cluster_udn_example.p.cudn_ovn_layer2_switch` for the network
`example-p-cudn`), so switches and routers are also matched on their network
identity, which keeps the real name. A virtual machine is found through its
`virt-launcher-<vm>-…` pod.

Hits are ordered best first: `exact`, `containment` (longest stored prefix
first), `within`, `substring`; then by node, table and row name. A response
carries at most 200 hits: `total` counts every matching row, `limit` is the
cap, and `truncated` is true when hits were cut. What is cut is the tail of
that order.

Errors: `400` with a plain-text reason for an unknown kind, a missing value,
or a value that does not parse as its kind (an `ip` with a mask, a `cidr`
without one, a `mac` that is not six octets); `405` for anything but `GET`.

The search itself is `snapshot.Lookup` / `snapshot.LookupSearch` in
`internal/snapshot/lookup.go`, a pure function over snapshots, for any other
caller that needs the same answer.

### OVS bonds

`GET /api/v1/ovs/bonds/<node>` answers what OVS is doing with the bonds
that live inside a node's OVS bridges (`ovn-recon-1tw.7`): the mode, which
member is active, each member's enabled and `may_enable` state, LACP status
and the up/down delays. NodeNetworkState reports a bond's configuration but
none of its runtime state.

```bash
curl -s --compressed http://localhost:8090/api/v1/ovs/bonds/cnv-1
```

```json
{
  "metadata": { "schemaVersion": "v1alpha1", "generatedAt": "2026-11-16T20:15:00Z", "sourceHealth": "healthy", "nodeName": "cnv-1" },
  "warnings": [],
  "bonds": [
    {
      "name": "bond1", "mode": "balance-slb", "lacpStatus": "off", "lacpFallbackAb": false,
      "allMembersActive": false, "updelayMs": 0, "downdelayMs": 0, "nextRebalanceMs": 9036,
      "activeMember": { "name": "ens161", "mac": "00:50:56:b4:1b:27" },
      "members": [
        { "name": "ens161", "enabled": true, "active": true, "mayEnable": true },
        { "name": "ens256", "enabled": true, "active": false, "mayEnable": true }
      ]
    }
  ]
}
```

**What it runs.** One exec per request: `ovs-appctl --timeout=10 bond/show`
(no bond argument, so every bond on the node) in the node's own
`ovnkube-node` pod, container `ovn-controller` first, which mounts the
host's `/var/run/openvswitch` and so reaches the host `ovs-vswitchd`. The
exec never falls back to another node's pod, as a zone snapshot may: from
there `ovs-appctl` would describe the wrong machine. `bond/show` has no JSON
mode, so `probe.ParseOVSBondShow` reads its text; lines it does not know
(per-member hash loads, the MACs an SLB bucket carries, LACP details) are
skipped. The exec is capped at 20 seconds on top of the request's own
context.

**Not cached.** The active member and the rebalance timer move, so nothing
is written to the snapshot cache. A live answer is reused for 3 seconds per
node, to absorb the double request a cold console load makes; a failure is
never reused.

**Fields.** Every bond field but `name` and `members` is absent when OVS
printed no line for it (`nextRebalanceMs` exists only for a balancing mode).
`activeBackupPrimary` is absent for `<none>`, `activeMember` when no member
is active. `members` keep OVS's order; `active` marks the member whose block
says `active member`. A node without OVS bonds answers `bonds: []` with
`sourceHealth: "healthy"`, the value a live zone snapshot carries
(collectors before `ovn-recon-8cv` said `"ok"`).

**Fallback.** When the exec fails the response is the node's fixture,
`${OVS_BONDS_DIR}/<node>.json`, or an empty `bonds` list when there is none
(there is no `default.json`: a bond is not invented for a node), with a
`LIVE_PROBE_FAILED` warning and `sourceHealth: "degraded"`, as a zone
snapshot served from a fixture is marked. Without a cluster (`make run` with
no kubeconfig) the fixture is served as it is, and a node without one is an
empty list.

- Default (local): `./fixtures/ovs-bonds`
- Default (container image): `/app/fixtures/ovs-bonds`

The fixtures follow the snapshot corpus's node names: `cnv-1` carries the
`balance-slb` `bond1` captured from OVS 3.5.2, `cnv-2` and `ctrl-1` have no
bonds.

Errors: `404` with the usage line for a path that is not
`/api/v1/ovs/bonds/<node>`, and for a node the collector's node discovery
does not list and no fixture names (when discovery itself fails, the probe
decides); `405` for anything but `GET`. Responses carry
`X-OVN-Recon-Snapshot-Source-Health` and `X-OVN-Recon-Snapshot-Node-Name`
besides the headers below.

### BGP runtime

`GET /api/v1/frr/bgp/<node>` answers what the node's FRR is doing
(`ovn-recon-az0.4`). The FRR-K8s objects (`FRRConfiguration`,
`BGPSessionState`, `FRRNodeState`) say what is configured and whether a
session is up; they carry no ASN of the peer as negotiated, no uptime, no
prefix counts and no routes. This does. See
`../docs/tasks/FRR_K8S_READ_MODEL.md`.

```bash
curl -s --compressed http://localhost:8090/api/v1/frr/bgp/cnv-1
```

```json
{
  "metadata": { "schemaVersion": "v1alpha1", "generatedAt": "2026-12-09T20:15:00Z",
                "sourceHealth": "healthy", "nodeName": "cnv-1" },
  "warnings": [],
  "available": true,
  "vrfs": [
    {
      "name": "default", "routerId": "192.0.2.72", "localAs": 65002,
      "peers": [
        { "address": "192.0.2.1", "addressFamily": "ipv4Unicast", "hostname": "edge-router",
          "remoteAs": 65001, "localAs": 65002, "state": "Established", "peerState": "OK",
          "uptimeMs": 3424000, "prefixesReceived": 1, "prefixesSent": 1,
          "connectionsEstablished": 1, "connectionsDropped": 0,
          "advertised": [ { "prefix": "10.65.0.0/24", "nextHop": "0.0.0.0", "asPath": "", "origin": "IGP", "metric": 0 } ] }
      ],
      "routes": [
        { "prefix": "10.254.254.0/24", "addressFamily": "ipv4Unicast",
          "paths": [ { "valid": true, "best": true, "peer": "192.0.2.1", "asPath": "65001",
                       "origin": "IGP", "nextHops": ["192.0.2.1"], "metric": 0 } ] }
      ],
      "totalRoutes": 2
    },
    { "name": "mp5-udn-vrf", "routerId": "10.65.0.2", "localAs": 65002, "peers": [], "routes": [], "totalRoutes": 2 }
  ]
}
```

(The example is cut short; the full one is `fixtures/frr-bgp/cnv-1.json`.)

A node running EVPN also has an `l2VpnEvpn` peer among a VRF's `peers` and,
beside `vrfs`, its VNIs:

```json
"evpnVnis": [
  { "vni": 300, "type": "L2", "vxlanInterface": "evx4.bec79cb6", "tenantVrf": "purple-net",
    "macs": 2, "arpNd": 5, "remoteVteps": ["192.0.2.160"] }
]
```

`tenantVrf` is the kernel VRF, spelled as `vrfs[].name`, so a VNI is tied to
a VRF with no naming rule. `macs` and `arpNd` count what an L2 VNI holds,
local and remote. An empty `remoteVteps` means no other tunnel endpoint has
joined the VNI.

**What it runs.** Three execs per request, all in the `frr` container of the
node's own `frr-k8s` pod and nowhere else:

1. `vtysh -c 'show bgp vrf all summary json' -c 'show bgp vrf all ipv4 unicast json' -c 'show bgp vrf all ipv6 unicast json'`.
   vtysh prints one JSON document per `-c`, which `probe.ParseBGPState` reads
   as a stream.
2. One `vtysh` with a
   `-c 'show bgp vrf <vrf> <ipv4|ipv6> unicast neighbors <peer> advertised-routes json'`
   for each Established IPv4 or IPv6 unicast session the summary named (64 at
   most). FRR answers a neighbour it does not know with `{"warning": ...}`,
   which reads as an empty list. When this exec fails the peers and tables
   are still served, with a `BGP_ADVERTISED_UNAVAILABLE` warning.
3. `vtysh -c 'show bgp l2vpn evpn summary json' -c 'show evpn vni json'`
   (`probe.ApplyEVPNState`). Each peer of the first joins its VRF's `peers`
   with `addressFamily` `l2VpnEvpn`; the second becomes `evpnVnis`. Each
   document is told by its shape, and text printed in place of one is
   skipped, so a node with no EVPN gains nothing and `evpnVnis` is left out.
   When this exec fails the rest is still served, with an
   `EVPN_STATE_UNAVAILABLE` warning.

Nothing is cached beyond a 3-second memo of a live answer, and the probe is
capped at 20 seconds, as for the OVS bonds.

**Fields.** `vrfs` has every VRF FRR runs BGP in, `default` first; the name
is the kernel VRF name, the one `BGPSessionState.status.vrf` and the host
routes' `vrf` use. A peer appears once per address family; a family other
than IPv4 or IPv6 unicast (`l2VpnEvpn`) is listed with its counts and an
empty `advertised`. A VRF that only imports routes (OVN-Kubernetes' default
shape for an advertised network) has no peers, and its paths carry
`sourceVrf`. `best` marks the path FRR selected, the one the kernel got. A
table is cut at 2000 prefixes and an advertised list at 2000, with a
`BGP_ROUTES_TRUNCATED` warning; `totalRoutes` and `prefixesSent` keep the
counts.

**A node without FRR.** Where the node has no `frr-k8s` pod (FRR is not an
additional routing capability, or the DaemonSet does not run there) the
answer is `200`, `sourceHealth: "healthy"`, `available: false` and
`vrfs: []`: there is no FRR to ask, which is not a failed probe. The
collector says so only when it could list every probe namespace; a
namespace it could not read is a failed probe instead.

**Fallback.** As for the bonds: the node's fixture
`${FRR_BGP_DIR}/<node>.json` (default `./fixtures/frr-bgp`,
`/app/fixtures/frr-bgp` in the image) or an empty answer, with
`LIVE_PROBE_FAILED` and `sourceHealth: "degraded"`. Errors are the bonds
route's: `404` with the usage line `expected /api/v1/frr/bgp/<node>` for
another path or an unknown node, `405` for anything but `GET`.

### Host routes

`GET /api/v1/host/routes/<node>` answers the node's kernel routing tables
with the protocol that installed each route (`ovn-recon-az0.4`).
NodeNetworkState cannot: nmstate reports only `boot`, `static`, `ra`, `dhcp`,
`mrouted`, `keepalived` and `babel` routes, so what a routing daemon installs
(`bgp`) and connected routes (`kernel`) never reach it.

```bash
curl -s --compressed http://localhost:8090/api/v1/host/routes/cnv-1
```

```json
{
  "metadata": { "schemaVersion": "v1alpha1", "generatedAt": "2026-12-09T20:15:00Z",
                "sourceHealth": "healthy", "nodeName": "cnv-1" },
  "warnings": [],
  "routes": [
    { "destination": "0.0.0.0/0", "family": "ipv4", "gateway": "192.0.2.1", "device": "br-ex",
      "tableId": 254, "protocol": "dhcp", "type": "unicast", "metric": 48, "source": "192.0.2.72" },
    { "destination": "10.254.254.0/24", "family": "ipv4", "gateway": "192.0.2.1", "device": "br-ex",
      "tableId": 2109, "vrf": "mp5-udn-vrf", "protocol": "bgp", "type": "unicast", "metric": 20 }
  ]
}
```

**What it runs.** One exec per request:
`sh -c 'ip -j -4 route show table all && echo && ip -j -6 route show table all && echo && { ip -j -d link show type vrf || true; }'`.
The families are read apart because `default` does not say which it is; the
VRF devices give each table its VRF name, and failing to read them costs
only the names (`VRF_TABLES_UNAVAILABLE`).

**Where it runs.** Only in a host-networked pod on the node itself, so the
answer is the node's table and never a pod's: the `frr` container of its
`frr-k8s` pod first, then `ovn-controller` and the other containers of its
`ovnkube-node` pod, which shares the same kernel. So a node without an
`frr-k8s` pod still answers, from `ovnkube-node`. A container without `ip`
fails the exec and the next is tried. A node with no host-networked pod in
the probe namespaces is a failed probe.

**Fields.** What `ip` leaves out because it is the default is filled in:
`protocol` `boot`, `type` `unicast`, `tableId` 254 (main), `metric` 0.
`destination` is always a prefix (`default` reads `0.0.0.0/0` or `::/0`, a
bare address gets `/32` or `/128`) and `tableId` is NodeNetworkState's
`table-id`, so a route can be matched to the one nmstate reports. The
kernel's own `local` table (255) is left out, as `ip route` leaves it out
unless asked: it holds four entries per interface address and would be most
of the answer. A VRF's table keeps the local and broadcast entries it holds.
A multipath route has `nextHops` and no `gateway` or `device` of its own.

**Fallback.** `${HOST_ROUTES_DIR}/<node>.json` (default
`./fixtures/host-routes`, `/app/fixtures/host-routes` in the image) or an
empty `routes` list, with `LIVE_PROBE_FAILED` and `sourceHealth: "degraded"`.
Errors as above, with the usage line `expected /api/v1/host/routes/<node>`.

### Response headers

- `Cache-Control: no-store`
- `Vary: Accept-Encoding`
- `Content-Encoding: gzip` when the request sends `Accept-Encoding: gzip`
  (snapshot JSON compresses about five times, the policy tables seven to
  eight); a request without it gets the uncompressed body
- `X-OVN-Recon-Snapshot-Generated-At` (per-node endpoint, when metadata
  includes `generatedAt`)
- `X-OVN-Recon-Snapshot-Source-Health` (snapshot endpoints)
- `X-OVN-Recon-Snapshot-Node-Name` (per-node endpoint)

The lookup endpoint sends the first three; its snapshot times are in the
body.

## MCP server

With `COLLECTOR_MCP_ENABLED=true` the collector also serves a read-only
[Model Context Protocol](https://modelcontextprotocol.io) server at `POST /mcp`
(epic `ovn-recon-khy`, plan: `../docs/tasks/MCP_SERVER_PLAN.md`). It is off by
default; `make run` turns it on. The REST routes above are the same either way.

It is stateless Streamable HTTP: no session is issued, `GET /mcp` answers 405,
and every answer is plain JSON. It reads no gateway header and returns bare tool
names, so the same endpoint works behind an MCP gateway (which adds its prefix)
and straight from a desktop client. By default it has no authentication of its
own and trusts whatever can reach it, which in a cluster is the MCP gateway;
[direct-access mode](#direct-access-mode) makes it check callers itself.

| Tool | Arguments | Returns |
|---|---|---|
| `list_nodes` | `response_format`, `limit`, `offset` | Per node zone: source health, snapshot age, OVN version, warnings, counts of switches, routers and ports, a console link; warm-up progress while it runs. The same collection as `GET /api/v1/status` |
| `get_logical_summary` | `node`, `network`, `response_format`, `limit`, `offset` | One zone's routers and switches grouped per network, with port, NAT and static route counts |
| `find` | `value`, `kind`, `network`, `node`, `response_format`, `limit`, `offset` | Every row holding an IP, MAC, CIDR or name across the stored zone snapshots, with its match type, network, construct, owner and console link. It never picks one: an address reused by two networks is two hits. A name matches switches, routers, their network tag, switch ports and namespaces only; a search with no hit says what it read and what it did not, and points at `get_logical_summary` for bridge mappings, so it is not read as "absent from OVN" (`ovn-recon-khy.15`). The same search as `GET /api/v1/lookup/{kind}/{value}` |
| `explain_policy` | `pod` or `port`, `node`, `direction`, `response_format`, `limit`, `offset` | Per port of a pod, its port groups and the ACLs that reach it through them and its switch, in evaluation order, each with the policy that owns it. Reads the policy section of the pod's own zone |
| `get_service` | `service` or `vip`, `node`, `response_format`, `limit`, `offset` | A Service's load balancers merged across zones: VIPs, backends, the switches and routers that apply them, and the zones that carry them. Reads the services section |
| `get_construct` | `node`, `kind`, `name`, `section`, `response_format`, `limit`, `offset` | One logical switch or router: ports with addresses and state, NAT grouped by intent, static routes, and a count of router policies (their rows are not collected) |
| `get_bond_state` | `node`, `bond`, `response_format`, `limit`, `offset` | A node's OVS bond runtime state, as `GET /api/v1/ovs/bonds/{node}`. `live` is false, and `provenance` says why, when a fixture answered instead of the node |
| `get_bgp_state` | `node`, `vrf`, `peer`, `prefix`, `response_format`, `limit`, `offset` | A node's BGP runtime, as `GET /api/v1/frr/bgp/{node}`: per VRF each peer's remote and local AS, state, uptime, prefixes sent and received, connections dropped and the prefixes advertised to it (40 a peer at most; `prefix` narrows them to one network and the summary says whether it is advertised). `detailed` adds each VRF's BGP table. `available` is false for a node with no `frr-k8s` pod, which is an answer and not an error. `live` and `provenance` as `get_bond_state` With EVPN on the node, `evpnVnis` lists each VNI with its tenant VRF, counts and remote VTEPs. |
| `get_host_routes` | `node`, `vrf` or `table`, `protocol`, `family`, `type`, `response_format`, `limit`, `offset` | A node's kernel routing tables, as `GET /api/v1/host/routes/{node}`: a superset of NodeNetworkState's routes, which lack `bgp` and `kernel` routes. Unicast routes only unless `type` says otherwise, 25 a page (200 at most), main table first; `tables` counts every table's routes per protocol whatever the filters. `live` and `provenance` as `get_bond_state` |
| `match_route` | `node`, `destination` (an address or CIDR), `vrf` or `table`, `response_format` | The longest-prefix match for the destination over the same kernel routes, in the VRF's table or else main: the winning route (`outcome` `matched`, `rejected` for an unreachable, blackhole or prohibit route, or `no-route`), the table it came from, the other routes that cover it, and the best match in each other table. It does not read `ip rule` or the kernel's local table |
| `trace_path` | `source`, `destination` (each an IP or a pod as `namespace/name`), `network`, `source_node`, `destination_node`, `response_format` | The ordered hops through the logical network (switch port, switch, router port, router with the route chosen), across node zones; the ACLs each end meets, NAT rows and load balancers on the way; and where the walk stops, with the reason. An endpoint with several owners comes back as `ambiguous` with the candidates |
| `get_network_config` | `feature`, `response_format` | The Cluster Network Operator's configuration, as the console's Network config tab models it: headline values (network type, gateway mode, transport, MTU, IPsec, routing), each setting marked `set`, `default`, `reported` or `unset` (concise: only those changed from the platform default), a checklist of the advanced features with each prerequisite `met`, `unmet` or `unknown` and the field to change, the operator's conditions, and whether the spec has been applied. `unread` names every object that could not be read; what it holds is left out, never reported as a default. `feature` gives one feature's prerequisites in full. Computed by the [derived-model sidecar](#derived-model-sidecar) |
| `get_findings` | `node`, `severity`, `response_format`, `limit`, `offset` | Findings under the console's rule ids, from the three rules that read a snapshot alone (`match-ref-unresolved`, `mac-binding-orphan`, `collector-degraded`), each with a console link. Every answer names the rules that ran, the zones each skipped, and the rules it does not cover |

Every tool takes `response_format`: `concise` (the default) or `detailed`. Lists
are capped (for example 50 zones, 20 networks, 25 hits, 25 findings, 40 ACLs per
port) and a `more` field says how to get the rest. An error says what to try
next: an unknown node lists the known ones. Each answer says what the server
cannot see (`notCovered`; `coverage` on `get_findings`, `notModelled` on
`trace_path`) and names the console page that shows it.

Tools read stored or cached zone snapshots. The exceptions read the node at the
moment of the call, with the collector's own fixed commands and after checking the
node's name against the collector's node list: `get_bond_state` (`ovs-appctl
bond/show`), `get_bgp_state` (`vtysh` in the node's `frr-k8s` pod), and
`get_host_routes` and `match_route` (`ip -j route show table all`, shared for three
seconds). No tool argument becomes part of a command: `vrf`, `table`, `protocol`,
`prefix` and `destination` filter the answer. When the read fails the node's fixture
or an empty answer stands in, with a `LIVE_PROBE_FAILED` warning, `live: false` and
a `provenance` that says so.

`get_network_config` reads nine objects by name at the moment of the call, with one
`get` each and no list or watch: the `operator.openshift.io` and `config.openshift.io`
`Network` named `cluster`, `ClusterOperator` `network`, `FeatureGate` and
`Infrastructure` `cluster`, and the ConfigMaps `applied-cluster`, `mtu`,
`ovn-kubernetes-config-overrides` and `gateway-mode-config` in
`openshift-network-operator` (`internal/netconfig`; a test reads
`src/components/cnoConfigModel.ts` and fails when the two lists differ). With a cluster
they are read with the collector's ServiceAccount and never replaced by a fixture: a
read that fails is passed to the model with its HTTP status, so a ConfigMap that is
not there (404) reads absent, a refusal (403) forbidden, and anything else an error.
Without a cluster `${NETWORK_CONFIG_DIR}/cluster.json` (default
`./fixtures/network-config`) answers, with `live: false`. It does not list
RouteAdvertisements, VTEPs, Nodes or the networks, so the model's notes about those
and the masquerade subnet layout are not in the answer; it says so (`notCovered`).

`trace_path` reads northbound rows only. It does not see southbound or datapath
state, does not evaluate ACL or NAT matches, and does not see logical router
policies (not collected), so `reached` means a path exists in configuration. It
says so in every answer (`notModelled`), and stops rather than guess at
equal-cost routes, a conditional NAT, or a node whose zone the collector does
not hold. `get_findings` with no findings is not a clean cluster: the physical
and Kubernetes rules, `lsp-down` and `mnp-missing-nad` are evaluated only by the
console (`src/insights`). `findings_rules_test.go` reads
`src/insights/registry.ts` and fails when the two rule lists drift.

| Resource | Content |
|---|---|
| `ovnrecon://schema/logical-topology-snapshot` | `api/logical-topology-snapshot.schema.json` |
| `ovnrecon://nodes/{name}/snapshot` | One node's raw snapshot, as `GET /api/v1/snapshots/{name}` serves it |
| `ovnrecon://docs/event-reasons` | `../docs/EVENT_REASON_CATALOG.md` |

Resources are read from this endpoint directly. The Kuadrant MCP gateway
federates only `ui://` resources: of these it lists the two static ones, answers
`resources/read` itself with `Resource not found`, and does not serve resource
templates (`ovn-recon-khy.14`; the requests and results are in
[TROUBLESHOOTING.md](../docs/TROUBLESHOOTING.md#mcp-gateway-smoke-test)). The
server cannot tell whether a gateway is in front of it, so it says so wherever
it hands out a resource URI: at the end of each resource's description
(`resourceAccessNote`), and in `resourceNote` beside `snapshotResource` in the
`detailed` answers of `list_nodes` and `get_logical_summary`
(`snapshotResourceNote`), which names `get_construct` and `find` as the tools
that do pass. `resources_note_test.go` fails when a tool file hands out a
resource URI without the note. No tool returns a whole snapshot, the schema or
the event-reason catalog.

Console links in the answers are paths (`/ovn-recon/ovn/<node>`) unless
`COLLECTOR_CONSOLE_URL` names the console, which makes them absolute. The paths
are Go copies of the plugin's `src/routes.ts`; `internal/mcpserver/links_test.go`
reads that file and fails when a pattern differs.

### Derived-model sidecar

Some tools need what the plugin derives in the browser, not what the collector
collects. Those models are not ported to Go (`ovn-recon-khy.11`): they run as the
plugin's own TypeScript, under Node, in a second container of the collector pod
(`ovn-recon-khy.10.1`). The Go collector gathers a model's inputs, sends them to the
sidecar, and shapes the answer; the tool is registered in Go like every other, so
authorization, `provenance` and the eval coverage check are the same.

| Part | Where |
|---|---|
| Entry point and routes | `models/server.ts`: `POST /v1/network-config`, `GET /healthz` |
| Bundle | `models/build.js` (esbuild): `server.ts` and what it imports from `../src`, as one CommonJS file, `models/dist/models.cjs` |
| Guard | The build fails when the bundle holds React, react-router, PatternFly, the console SDK, a `.tsx` file or an asset, and prints the import chain that reached it |
| Go client | `internal/models`: the wire types and the contract number (`Contract`, `CONTRACT` in `server.ts`) |
| Image | `models/Dockerfile`, built with the repository root as context; `quay.io/dbewley/ovn-collector-models` |

The sidecar's code lives in `collector/models` because it ships and is released with
the collector, and its only job is to answer the collector. It is not under `src/`
because nothing there may import Node's `http` or `fs`, and the plugin's webpack
build, lint and route guards would have to learn to skip it. It imports the models
from `src/` in place, unchanged: there is one copy of each model.

| Variable | Read by | Meaning |
|---|---|---|
| `COLLECTOR_MODELS_SOCKET` | collector | Path of the sidecar's Unix socket. Unset: no sidecar, and the tools that need one say so |
| `MODELS_SOCKET` | sidecar | The path to listen on. Required; the image sets `/run/ovn-recon-models/models.sock` |
| `NETWORK_CONFIG_DIR` | collector | Where `cluster.json` is read from when the collector has no cluster. Default `./fixtures/network-config` |

The call is local to the pod. The sidecar listens on a Unix socket
(`MODELS_SOCKET`) on a volume the two containers share, and on no TCP port, so it is
not reachable from the pod network, a Service or a Route. It holds no credentials
and makes no request: every route is a pure function of its request body. The
collector is told the socket's path with `COLLECTOR_MODELS_SOCKET`.

With the variable unset, or the sidecar not answering, `get_network_config` returns a
tool error that says so and names the console page that shows the same thing; nothing
is read as a default, and the other twelve tools do not touch the sidecar. A sidecar
from another release (a different contract number) is refused the same way.

Three checks run the real bundle, not a stand-in:

- `models/bundle.test.ts` (Jest, with the plugin's suite): builds the bundle, runs it
  as its own process and compares its answer for each file in
  `../test/fixtures/network-config` with what `buildCnoConfigModel` gives when
  compiled as the plugin compiles it.
- `internal/mcpserver/get_network_config_test.go`: for the same fixtures, every
  setting, prerequisite, condition and headline of the model is in the tool's
  `detailed` answer, unchanged.
- `make eval-test`: the eval suite's answer key, against the collector binary with
  the sidecar beside it.

The Go tests need Node and `npm ci` at the repository root, and skip without them
unless `MODELS_REQUIRE_SIDECAR` is set, as it is in CI.

On a cluster the operator adds the sidecar and the nine reads when `spec.mcp.enabled` is
on, and removes them when it is off: see "What MCP adds to the collector pod" in
[`OPERATOR.md`](../OPERATOR.md).

To add a model: import it in `models/server.ts`, add a route, add the request and
answer types to `internal/models`, and bump the contract number only when an existing
route changes shape. A model that reaches React will fail the build; move the pure
part into a `.ts` file of its own first.

### Try it

Start the collector on the fixtures. A kubeconfig that reaches a cluster makes
`make run` probe that cluster instead, so point `KUBECONFIG` at nothing to stay
on the fixtures:

```bash
cd collector
KUBECONFIG=/dev/null make run
```

`get_network_config` also needs the sidecar. In a second terminal (after `npm ci`
at the repository root):

```bash
make -C collector models-run
```

and start the collector with the same socket:

```bash
cd collector
KUBECONFIG=/dev/null COLLECTOR_MODELS_SOCKET=/tmp/ovn-recon-models.sock make run
```

Then, with any MCP client. [MCP Inspector](https://github.com/modelcontextprotocol/inspector)
from the command line:

```bash
npx @modelcontextprotocol/inspector --cli http://localhost:8090/mcp --transport http --method tools/list
npx @modelcontextprotocol/inspector --cli http://localhost:8090/mcp --transport http \
  --method tools/call --tool-name get_logical_summary --tool-arg node=cnv-1
```

Claude Code:

```bash
claude mcp add --transport http ovn-recon http://localhost:8090/mcp
```

Or one request with `curl`, since nothing needs a handshake:

```bash
curl -s http://localhost:8090/mcp \
  -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_nodes","arguments":{}}}'
```

### Direct-access mode

`COLLECTOR_MCP_AUTH_MODE=direct` (default `gateway`; the operator's
`spec.mcp.auth.mode`) is for a cluster with no MCP gateway (`ovn-recon-khy.6`).
`/mcp` then needs `Authorization: Bearer <token>` with a token the cluster's API
server accepts. `internal/mcpauth` wraps the handler in the SDK's
`auth.RequireBearerToken`, whose verifier creates a `TokenReview` for the token
and then a `SubjectAccessReview` asking whether that user may `get` `nodes`:

| Request | Answer |
|---|---|
| no token, or one the API server rejects | `401`, `WWW-Authenticate: Bearer resource_metadata="..."` |
| a valid token whose user may not get nodes | `403` |
| a valid token whose user may | the tool answer |
| the reviews cannot be made | `500`; nothing is served |

The caller's token is sent in that one `TokenReview` and nowhere else: not in
the `SubjectAccessReview`, not upstream, not in a log line. Verdicts are reused
for 30 seconds from a cache of at most 1024 entries keyed by the token's
SHA-256 digest. `TestCallerTokenGoesNowhereButTheTokenReview` records every
request the process sends and fails on any other use.

RFC 9728 protected resource metadata is served, in this mode only, at
`/.well-known/oauth-protected-resource/mcp` and
`/.well-known/oauth-protected-resource`. The REST routes have
[their own check](#who-may-call-the-rest-routes), whatever this mode is.

| Variable | Meaning |
|---|---|
| `COLLECTOR_MCP_AUTH_MODE` | `gateway` (default) or `direct`. An unknown value, or `direct` with no way to reach the API server, leaves `/mcp` unserved rather than open. |
| `COLLECTOR_MCP_AUTH_AUDIENCES` | Comma-separated audiences a token must be valid for. Empty: the API server's own. |
| `COLLECTOR_MCP_RESOURCE_URL` | The endpoint's public URL, the metadata's `resource`. Empty: derived from each request's `Host` and `X-Forwarded-Proto`. |
| `COLLECTOR_MCP_AUTHORIZATION_SERVERS` | Comma-separated issuer URLs for the metadata's `authorization_servers`. Empty: none is published. |

The collector's identity needs `create` on `tokenreviews` and
`subjectaccessreviews` (the `system:auth-delegator` ClusterRole). To try it
locally against the cluster in your kubeconfig, as a user with that right:

```bash
COLLECTOR_MCP_AUTH_MODE=direct make run
curl -s http://localhost:8090/mcp \
  -H "Authorization: Bearer $(oc whoami -t)" \
  -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'
```

### Adding a tool

The server is `internal/mcpserver`. A tool is one file there with typed input
and output structs (the `jsonschema` struct tag is the description a model
reads) and a `register<Name>` function that calls `addTool`, which sets the
read-only annotations and the `response_format` values. Add the function to
`registrations` in `server.go`. Tools read through the `Source` interface, which
`internal/server` implements over the same zone resolution as the REST routes
(`mcp.go`, `mcp_tools.go`). A tool that needs one of the plugin's models calls the
[derived-model sidecar](#derived-model-sidecar) through `deps.models`. A new tool also
needs a task in `evals/`: `make eval-test` fails on a tool no task covers.

`docs/EVENT_REASON_CATALOG.md` is embedded as a copy, because `go:embed` cannot
reach outside the module. After editing the original run
`go generate ./internal/mcpserver`; a test fails while the two differ.

## Snapshot Source

The server first attempts live OVN collection using Kubernetes pod exec in `COLLECTOR_TARGET_NAMESPACES`.
If live collection fails, it falls back to snapshot JSON from `SNAPSHOT_DIR` and adds a `LIVE_PROBE_FAILED` warning.

While the start-up cache sweep runs, every zone snapshot served also carries a `COLLECTOR_WARMING` warning. The plugin holds back its `collector-degraded` finding while it is present: an upgrade restarts the collector and ovnkube-node together, so a probe that fails then is expected.

- Default (local): `./fixtures/snapshots`
- Default (container image): `/app/fixtures/snapshots`

Lookup order:
1. `${SNAPSHOT_DIR}/<nodeName>.json`
2. `${SNAPSHOT_DIR}/default.json` fallback

## Contract Artifacts

- Go types: `internal/snapshot/types.go`, `internal/snapshot/lookup_types.go`,
  `internal/snapshot/ovs_bonds_types.go`, `internal/snapshot/frr_bgp_types.go`,
  `internal/snapshot/host_routes_types.go`
- JSON schemas: `api/logical-topology-snapshot.schema.json`,
  `api/cluster-logical-topology.schema.json`,
  `api/lookup-response.schema.json`, `api/ovs-bonds.schema.json`,
  `api/frr-bgp.schema.json`, `api/host-routes.schema.json`
- UI TypeScript types: `../src/types.ts`
- Fixture corpus: `fixtures/snapshots/*.json`, `fixtures/ovs-bonds/*.json`,
  `fixtures/frr-bgp/*.json`, `fixtures/host-routes/*.json`

`ovs_bonds_contract_test.go` keeps `ovs-bonds.schema.json` and the Go types
in step the same way, and validates the fixtures against the schema;
`node_reads_contract_test.go` does it for `frr-bgp.schema.json` and
`host-routes.schema.json`.

The lookup contract is checked on both sides: the collector's tests compare
the Go types and enums with `lookup-response.schema.json` and validate real
responses against it, and `../src/lookupContract.test.ts` compares the
TypeScript types with the same schema.

The schemas and the fixture corpus are kept in canonical serializer form:
exactly `JSON.stringify(value, null, 2)` plus a trailing newline (Python's
`json.dumps(value, indent=2, ensure_ascii=False)` produces the same bytes).
That lets a script in either language load, edit and dump a contract file
without a formatting diff. After editing one by hand, run
`npm run format:contract` from the repository root; `npm run check:contract`
(also run by CI and by the Jest suite) fails when a file is not canonical.

## Build and Run

```bash
cd collector
make build
make run
```

## Image Build

```bash
cd collector
make image IMAGE_TAG=dev
```

## Runtime and RBAC Assumptions (Planned)

Live OVN collection requires read + pod exec access in at least one namespace
that contains runnable OVN probe pods. The default target namespace list is:
- `openshift-ovn-kubernetes`
- `openshift-frr-k8s`

`openshift-frr-k8s` is optional. Clusters only have that namespace when the
OpenShift FRR stack is enabled. If the namespace is missing, forbidden, or has no
running pods, the collector logs a warning and continues with other configured
probe namespaces. Current logical topology collection reads the OVN NB
database in one `ovsdb-client transact` exec against the `nbdb` container
(falling back to per-table `ovn-nbctl list` with an `NB_TRANSACT_FAILED`
warning) plus one `ovn-sbctl` exec for chassis bridge mappings, and can remain
healthy when `openshift-ovn-kubernetes` is available. The OVS bonds endpoint
adds one `ovs-appctl` exec into the node's `ovnkube-node` pod
(`ovn-controller` container); the same `pods/exec` grant covers it. The BGP
runtime endpoint execs `vtysh` in the `frr` container of the node's
`frr-k8s` pod, and the host routes endpoint execs `ip` there or in the
node's `ovnkube-node` pod; the operator's Role in each probe namespace
already grants `pods/exec`, so neither needs new RBAC.

Namespace targets should remain configurable.

## Runtime Semantics

Design notes for snapshot transport/freshness/degraded behavior and initial budgets:
- `../docs/tasks/OVN_COLLECTOR_RUNTIME_SEMANTICS.md`
