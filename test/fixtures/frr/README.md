# FRR-K8s fixtures

Captures behind the Routing and BGP epic (`ovn-recon-az0`). The research they support is
written up in `docs/tasks/FRR_K8S_READ_MODEL.md`.

## Inventory

| Fixture | Covers |
|---|---|
| `advertised-primary-cudn.json` | One Primary Layer2 CUDN (`cudn-10-65-0-0-24`, network ID 5, VRF `mp5-udn-vrf`) advertised by RouteAdvertisements `default` to one eBGP peer. Keys: `routeAdvertisements`, `clusterUserDefinedNetworks`, `networkAttachmentDefinitions`, `frrConfigurations` (the user's `edge-router` plus the `ovnk-generated-*` object of three nodes), `bgpSessionStates` (the same three nodes, all `Established`, in the default VRF) and `frrNodeStates` (`worker-1` only, with its `status.runningConfig`). |
| `advertised-primary-cudn.vtysh.json` | What `vtysh` on `worker-1` answered at the same time, keyed by the command: `show bgp vrf all summary json`, `show bgp vrf all ipv4 unicast json` and `show bgp ipv4 unicast neighbors <peer> advertised-routes json`. One prefix sent (10.65.0.0/24), one received (10.254.254.0/24). The collector's parser tests read it (`collector/internal/probe/frr_bgp_test.go`, `ovn-recon-az0.4`), and `collector/fixtures/frr-bgp/cnv-1.json` is `GET /api/v1/frr/bgp/<node>`'s answer built from it. The kernel routes captured on the same node are `collector/internal/probe/testdata/host-routes.txt`, sanitized by the rules below. |
| `mixed-vrf-lite-leaked-evpn.json` | Three BGP shapes side by side on one node (`worker-1`, node network 192.0.2.0/24) of a second cluster, running OpenShift 5 (`ovn-recon-az0.13`). **VRF-lite** (`blue-net`, `red-net`, `orange-net`, `black-net`; RouteAdvertisements `targetVRF: auto`): each generated FRRConfiguration has one router with `vrf: <network>` and one peer inside that VRF (198.51.100.x), one session per VRF, `red-net`'s `Active`, the rest `Established`. **Leaked with EgressIP** (`green-net`; `targetVRF: ""`, advertisements `PodNetwork` and `EgressIP`): a default-VRF router importing `green-net` that originates the pod subnet and two EgressIP /32s, plus a second router `vrf: green-net` with `imports: [default]` and no neighbours; session in the default VRF. **EVPN MAC-VRF** (`purple-net`; CUDN `transport: EVPN`, `evpn.macVRF` VNI 300, VTEP `purple-net-vtep`): a default-VRF router with no `vrf` and no `imports` whose only prefix is the VTEP's /32, and a `spec.raw.rawConfig` holding the `address-family l2vpn evpn` stanza; session in the default VRF. Keys as the first capture (`routeAdvertisements`, `clusterUserDefinedNetworks`, `networkAttachmentDefinitions`, `frrConfigurations`: six generated and six source, `bgpSessionStates`) plus `vteps`; no `frrNodeStates`. |
| `mixed-vrf-lite-leaked-evpn.vtysh.json` | What `vtysh` on `worker-1` answered for the EVPN network, keyed by command: `show bgp l2vpn evpn summary json` (one peer, `pfxRcd` 1, `pfxSnt` 6) and `show evpn vni json` (VNI 300, `tenantVrf` `purple-net`, one remote VTEP). |

`advertised-primary-cudn.json` is rendered with `test/fixtures/nns/bgp-two-primary-vrfs.json`, the
NodeNetworkState of its `worker-1` (`src/components/bgpTesting.ts` loads them together and varies
the session state for the tests).

`mixed-vrf-lite-leaked-evpn.json` is rendered with `test/fixtures/nns/bgp-mixed-vrfs.json`, the
NodeNetworkState of its `worker-1`: one VRF interface per network (named for it, port
`ovn-k8s-mp<network ID>`) and a route table for each. `src/components/bgpTesting.ts` loads them
(`loadMixedFrrCapture`, `loadMixedVtysh`, `loadMixedNns`), and `src/components/bgpFixtures.mixed.test.ts`
checks that the files agree with each other and carry nothing of the real cluster. It does not
assert what the model makes of them.

The first pair was taken read-only (`oc get ... -o json`, `oc exec ... vtysh -c 'show ...'`) from an
OpenShift 5.0 cluster running FRR 10.4.3.

## Sanitization rules

- Removed `managedFields`, UIDs, resource versions, creation timestamps, generations and
  every annotation outside `k8s.ovn.org/`; set each condition's `lastTransitionTime` to
  one fixed time.
- Node names became `worker-1`, `master-1` and `worker-2`, everywhere they appear: the
  `kubernetes.io/hostname` node selector, the third field of the generated object's
  `k8s.ovn.org/route-advertisements` annotation, the BGPSessionState name, labels and
  status, and `hostname` in the running config and the vtysh output. Change them
  together or the node mapping the tests rely on breaks.
- The node network became 192.0.2.0/24 (TEST-NET-1), the last octet kept; the peer is
  192.0.2.1. FRR's router ID is the node address, so it moved with it.
- The user's FRRConfiguration and the peer's host name became `edge-router`; pod names
  became `frr-k8s-aaaaa` and so on.
- **Kept on purpose:** the ASNs (65001, 65002), the network name and its subnet
  10.65.0.0/24 (the name embeds the subnet), the network ID 5 and VRF `mp5-udn-vrf`
  (the VRF name embeds the ID), and the received prefix 10.254.254.0/24. All are
  private-range lab values.

### Second capture (`mixed-*`): captured versus hand-written

The second cluster runs OpenShift 5 and its owner pasted only some of the objects, so the
fixture mixes two kinds of content.

**Captured, then sanitized:** the six generated FRRConfigurations, the six RouteAdvertisements,
the six BGPSessionStates (five rows of the table, one full object; the others built in the same
shape, named `worker-1-aaaaa` and so on), the `purple-net` and `green-net` CUDNs, `purple-net`'s
source FRRConfiguration, the VTEP, and the two vtysh answers.

**Hand-written, derived to agree with the captured objects:**

- the four VRF-lite CUDNs (Layer2, Primary; each subnet is its generated configuration's prefix);
- the five other source FRRConfigurations (label `network: <name>`, a router and neighbour
  matching the generated one, `vrf` set for the VRF-lite four);
- all six NetworkAttachmentDefinitions (one per network in namespace `project-<colour>`,
  network IDs 10 to 15, the annotation layout of the first capture; the purple one does not
  carry the EVPN settings, which were not seen);
- the NodeNetworkState (`bgp-mixed-vrfs.json`: the non-VRF parts of `bgp-two-primary-vrfs.json`,
  route-table IDs 1010 to 1015, `br-ex` at 192.0.2.231 to agree with FRR's router ID).

Replace them with captures when a cluster is at hand:

```bash
oc get clusteruserdefinednetwork blue-net red-net orange-net black-net -o yaml
oc get network-attachment-definitions.k8s.cni.cncf.io -A -l k8s.ovn.org/user-defined-network -o yaml
oc get frrconfiguration -n openshift-frr-k8s -l '!k8s.ovn.org/route-advertisements' -o yaml
oc get nodenetworkstate <node> -o yaml
oc get bgpsessionstate -n openshift-frr-k8s -o yaml
```

Sanitization of this capture, beyond the rules below: the node became `worker-1` and the
session objects `worker-1-aaaaa` to `-fffff`, owned by pod `frr-k8s-aaaaa`; the default-VRF
node network moved to 192.0.2.0/24 with the last octet kept (peers .1 and .160, VTEP .99,
EgressIPs .230 and .231, router ID .231); the per-VRF peer addresses became 198.51.100.1, .5,
.9 and .13 (TEST-NET-2); the EVPN peer's host name became `evpn-peer` and the vxlan device
`evx4.<hex>` became `evx4.00000000`; the lab's own labels were dropped, the `network: <name>`
labels kept. Kept on purpose: the network names, ASNs 64510, 64512 and 64513, the pod subnets
(10.56.x), VNI 300, route target 64513:300 and the VTEP name.

Re-sanitize any new capture the same way before it is committed, and check it for host
names, node names and real addresses.
