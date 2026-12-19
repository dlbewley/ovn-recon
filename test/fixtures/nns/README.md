# NodeNetworkState Fixtures

These fixtures are sanitized snapshots used by unit tests in `src/components/*.test.ts`.

## Sanitization Rules

- Remove cluster-identifying values (real hostnames, domains, IPs tied to environments).
- Keep structural shape and key variations that parser logic depends on.
- Preserve edge-case key styles when relevant (for example `mac-address` and `mac_address`).
- Keep fixture scope minimal to the behavior under test.

## Naming Convention

- Use lowercase, kebab-case filenames.
- Name fixtures by scenario, not by environment.
- Examples: `basic-host.json`, `vrf-mixed-routes.json`, `partial-missing-fields.json`.

## Minimum Fields

Each fixture should include:

- `apiVersion`
- `kind`
- `metadata.name`
- `status.currentState.interfaces`

Optional sections such as routes and bridge mappings should be included only when needed by tests.

## Maintenance

- Add or update fixtures when parser/model behavior changes.
- Keep fixture diffs small and focused.
- Add or update tests in the same change that modifies fixture semantics.

## Inventory

| Fixture | Captured from | Covers |
|---|---|---|
| `basic-host.json` | synthetic | minimal single-NIC node: one bridge, one localnet mapping |
| `host-lldp.json` | synthetic | LLDP neighbour TLVs and the LLDP toggle |
| `vrf-mixed-routes.json` | synthetic | VRF route matching: one route in the VRF's table, one in the main table leaving by a VRF port, one that is neither |
| `partial-missing-fields.json` | synthetic | absent optional sections; parsers must not throw |
| `primary-cudn-vrf.json` | real CNV worker | ovs-interface shadowing a same-named ovs-bridge and holding the node IP; linux VLAN interface; VRF created by a Primary (Layer2) CUDN with its own route table; two OVS bridges with two localnet mappings, both patched to br-int (br-ex twice: default network and the Primary CUDN's gateway; br-vmdata once, for a localnet CUDN); VRF route table with a default route via br-ex; patch/veth/geneve/loopback tail |
| `evpn-vxlan.json` | real CNV worker, EVPN-enabled | a VXLAN device (`evx4.*`, VNI 0, `vxlan.local` = the node IP held by the `br-ex` internal port) enslaved to a linux bridge (`evbr.*`) whose ports carry per-VLAN VNIs; a kernel VLAN (`svl2.9`) on that bridge enslaved to a Layer2 UDN VRF (`mp9-udn-vrf`, table 1146) alongside its `ovn-k8s-mp9` port; an `ovl2.*` OVS internal port that is both on br-int and a port of the linux bridge; the EVPN CUDN br-ex patch pair; VRF route table with the cluster service route via br-ex. Trimmed to the EVPN chain plus the default-network ports |
| `bonded-lldp.json` | real bonded UCS worker | three 802.3ad bonds — one into `br-ex`, one into a second OVS bridge, one standalone carrying its own address; LLDP neighbours on six NICs across two leaf switches; **27 localnet mappings on a single bridge** — a legacy, now-discouraged shape (see note below), retained because such clusters exist and must render; a half-configured localnet patch port that is down and unattached; two unused NICs in `down` state |
| `kernel-routes.json` | synthetic | kernel route tables (ovn-recon-dp7.2): two IPv4 default routes in the main table at different metrics (`br-ex` 48, a second NIC 100), an ECMP route with two weighted next hops beside the same destination at a higher metric, on-link routes with `0.0.0.0` and `::` next hops, IPv6 routes, a longer prefix inside a shorter one, and a second table (100) with its own default route. Documentation address ranges only |
| `ovs-bond-slb.json` | real 4.22 VMware worker (nmstatectl 2.2.60), ethtool blocks dropped | a bond that lives inside an OVS bridge (ovn-recon-1tw.1): `br-vmdata`'s `bridge.port` carries `bond1` with `link-aggregation` mode `balance-slb` over `ens161` and `ens256`, and NNS has no interface named `bond1` (the members only report `controller: br-vmdata`); beside it a kernel `active-backup` `bond0` (`ens192`, `ens224`) under VLAN `bond0.1926` under `br-ex`, so kernel and OVS bonds can be told apart; `br-vmdata`'s internal port `ovs-br1`, an `ovs-interface` not named after its bridge; STP and RSTP off on both bridges; bridge mappings `physnet` (`br-ex`) and `physnet-vmdata` (`br-vmdata`). Addresses moved to 192.0.2.0/24; the VMware MACs are as captured |
| `bgp-two-primary-vrfs.json` | `primary-cudn-vrf.json` plus one VRF from a real 5.0 worker | two Primary networks' VRFs on one node (ovn-recon-az0.2): `example-p-cudn` as captured, and `mp5-udn-vrf` (table 2109, port `ovn-k8s-mp5` at 10.65.0.2/24, its four routes) for the CUDN that `test/fixtures/frr/advertised-primary-cudn.json` advertises over BGP. The first is advertised by nothing, so the two must draw differently. The added interfaces keep only the fields the other entries of this fixture keep; MACs and the gateway follow its sanitized values |

`primary-cudn-vrf.json` has a companion in `test/fixtures/cudn/` holding the
`ClusterUserDefinedNetwork` objects from the same cluster, since the VRF, the localnet
mappings and the attachment namespaces only make sense together.

`bgp-two-primary-vrfs.json` pairs with `test/fixtures/frr/advertised-primary-cudn.json` (the node is
`worker-1` in both) and with the CUDNs of `primary-cudn-vrf.json`; `src/components/bgpTesting.ts`
loads the three together.

`evpn-vxlan.json` has three: the CUDN in `test/fixtures/cudn/`, the VTEP it names in
`test/fixtures/vtep/`, and the NAD carrying its network ID in `test/fixtures/nad/`. The
device names in the NNS are derived from the VTEP name and the network ID, so none of
the four can be renamed alone.

Prefer extending a real capture over inventing a synthetic one. Synthetic fixtures only
prove the parsers handle shapes we already thought of — the real captures are what surfaced
the `prefix-length` / `prefix_length` split and the bridge-shadowing case.

A fixture being real does not make it exemplary. `bonded-lldp.json` carries 27 localnet mappings
on one bridge, which was a **necessity before Localnet CUDNs** — every NetworkAttachmentDefinition
had to name its own distinct localnet. Since roughly OpenShift 4.19 a CUDN creates the NAD and
several CUDNs reference a single `physicalNetworkName`, so one mapping per bridge is the expected
shape and a large fan-out reads as pre-4.19 leftovers. Note in the fixture inventory when a capture
shows a legacy or discouraged pattern, so nobody mistakes it for a model to build toward.

Anonymisation must preserve relationships, not just replace strings. In `bonded-lldp.json` the
802.3ad members share their bond's MAC while `permanent-mac-address` keeps the burned-in one, and
`ovn-k8s-mp0`'s MAC encodes its own IP address (`0A:58:AC:16:18:02` ⇄ `172.22.24.2`) — rewriting
either half alone would produce a fixture that looks real and is not. Localnet renames must be
applied to the dotted form in patch port names as well as the dashed form in the mappings.
