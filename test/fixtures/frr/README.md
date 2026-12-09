# FRR-K8s fixtures

Captures behind the Routing and BGP epic (`ovn-recon-az0`). The research they support is
written up in `docs/tasks/FRR_K8S_READ_MODEL.md`.

## Inventory

| Fixture | Covers |
|---|---|
| `advertised-primary-cudn.json` | One Primary Layer2 CUDN (`cudn-10-65-0-0-24`, network ID 5, VRF `mp5-udn-vrf`) advertised by RouteAdvertisements `default` to one eBGP peer. Keys: `routeAdvertisements`, `clusterUserDefinedNetworks`, `networkAttachmentDefinitions`, `frrConfigurations` (the user's `edge-router` plus the `ovnk-generated-*` object of three nodes), `bgpSessionStates` (the same three nodes, all `Established`, in the default VRF) and `frrNodeStates` (`worker-1` only, with its `status.runningConfig`). |
| `advertised-primary-cudn.vtysh.json` | What `vtysh` on `worker-1` answered at the same time, keyed by the command: `show bgp vrf all summary json`, `show bgp vrf all ipv4 unicast json` and `show bgp ipv4 unicast neighbors <peer> advertised-routes json`. One prefix sent (10.65.0.0/24), one received (10.254.254.0/24). The collector's parser tests read it (`collector/internal/probe/frr_bgp_test.go`, `ovn-recon-az0.4`), and `collector/fixtures/frr-bgp/cnv-1.json` is `GET /api/v1/frr/bgp/<node>`'s answer built from it. The kernel routes captured on the same node are `collector/internal/probe/testdata/host-routes.txt`, sanitized by the rules below. |

`advertised-primary-cudn.json` is rendered with `test/fixtures/nns/bgp-two-primary-vrfs.json`, the
NodeNetworkState of its `worker-1` (`src/components/bgpTesting.ts` loads them together and varies
the session state for the tests).

Both were taken read-only (`oc get ... -o json`, `oc exec ... vtysh -c 'show ...'`) from an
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

Re-sanitize any new capture the same way before it is committed, and check it for host
names, node names and real addresses.
