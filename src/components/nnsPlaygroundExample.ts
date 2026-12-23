/**
 * The playground's built-in example (ovn-recon-jdc.3): a small made-up node, written
 * the way `oc get nns <node> -o yaml` prints one. Two NICs in an LACP bond under
 * br-ex, a third NIC carrying a VLAN into a second OVS bridge, and that bridge
 * mapped to a localnet. Every address is from a documentation range.
 */
export const PLAYGROUND_EXAMPLE = `apiVersion: nmstate.io/v1beta1
kind: NodeNetworkState
metadata:
  name: example-node
status:
  currentState:
    interfaces:
      - name: eno1
        type: ethernet
        state: up
        controller: bond0
        mtu: 1500
        mac-address: 02:00:00:00:00:01
      - name: eno2
        type: ethernet
        state: up
        controller: bond0
        mtu: 1500
        mac-address: 02:00:00:00:00:02
      - name: bond0
        type: bond
        state: up
        controller: br-ex
        mtu: 1500
        mac-address: 02:00:00:00:00:01
        link-aggregation:
          mode: 802.3ad
          port:
            - eno1
            - eno2
      - name: br-ex
        type: ovs-bridge
        state: up
        bridge:
          port:
            - name: bond0
            - name: br-ex
      - name: br-ex
        type: ovs-interface
        state: up
        controller: br-ex
        mtu: 1500
        mac-address: 02:00:00:00:00:01
        ipv4:
          enabled: true
          address:
            - ip: 192.0.2.10
              prefix-length: 24
      - name: eno3
        type: ethernet
        state: up
        mtu: 9000
        mac-address: 02:00:00:00:00:03
      - name: eno3.100
        type: vlan
        state: up
        controller: br-vm
        mtu: 9000
        vlan:
          base-iface: eno3
          id: 100
      - name: br-vm
        type: ovs-bridge
        state: up
        bridge:
          port:
            - name: eno3.100
    ovn:
      bridge-mappings:
        - localnet: physnet-vm
          bridge: br-vm
          state: present
    routes:
      running:
        - destination: 0.0.0.0/0
          next-hop-address: 192.0.2.1
          next-hop-interface: br-ex
          table-id: 254
---
# A network pasted beside the node is drawn on it: this one rides the physnet-vm mapping.
apiVersion: k8s.ovn.org/v1
kind: ClusterUserDefinedNetwork
metadata:
  name: vm-network
spec:
  namespaceSelector:
    matchLabels:
      network/vm: ""
  network:
    topology: Localnet
    localnet:
      role: Secondary
      physicalNetworkName: physnet-vm
      vlan:
        mode: Access
        access:
          id: 200
`;
