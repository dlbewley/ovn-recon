import type {
    ClusterUserDefinedNetwork, NetworkAttachmentDefinition, NodeNetworkConfigurationEnactment, NodeNetworkState
} from '../../types';
import { clone, loadFixture, loadItems, physicalContext } from '../testing';
import type { Finding } from '../types';
import { evpnNetworkOfInterface, interfaceDown } from './interfaceDown';

const evpn = {
    nns: loadFixture<NodeNetworkState>('nns', 'evpn-vxlan.json'),
    cudns: loadItems<ClusterUserDefinedNetwork>('cudn', 'evpn-vxlan.json'),
    nads: loadItems<NetworkAttachmentDefinition>('nad', 'evpn-vxlan.json')
};
const worker = {
    nns: loadFixture<NodeNetworkState>('nns', 'primary-cudn-vrf.json'),
    cudns: loadItems<ClusterUserDefinedNetwork>('cudn', 'primary-cudn-vrf.json'),
    enactments: loadItems<NodeNetworkConfigurationEnactment>('nnce', 'primary-cudn-vrf.json')
};

const setState = (nns: NodeNetworkState, name: string, state: string): NodeNetworkState => {
    const copy = clone(nns);
    copy.status!.currentState!.interfaces.forEach((iface) => { if (iface.name === name) iface.state = state; });
    return copy;
};

const subjects = (findings: Finding[]) =>
    findings.map((finding) => finding.subject.kind === 'graph-node' && finding.subject.graphNodeId);

describe('interface-down', () => {
    describe('the EVPN devices of a network (ovn-recon-7i6.2)', () => {
        // The real EVPN capture: svl2.9 (vlan, a port of VRF mp9-udn-vrf) and ovl2.9 (the
        // OVS-side port) are down, as on every node of a healthy EVPN cluster.
        it('is quiet on the EVPN SVI that is down', () => {
            expect(interfaceDown.evaluate(physicalContext(evpn))).toEqual([]);
        });

        it('recognises both of the network\'s EVPN devices from the network data', () => {
            const ctx = physicalContext(evpn).node!;
            expect(evpnNetworkOfInterface({ name: 'svl2.9' }, ctx)).toBe('ClusterUserDefinedNetwork demo-evpn-vni10010');
            expect(evpnNetworkOfInterface({ name: 'ovl2.9' }, ctx)).toBe('ClusterUserDefinedNetwork demo-evpn-vni10010');
            expect(evpnNetworkOfInterface({ name: 'ovn-k8s-mp9' }, ctx)).toBeUndefined();
        });

        it('still fires on an ordinary port of the same EVPN network\'s VRF', () => {
            const findings = interfaceDown.evaluate(physicalContext({ ...evpn, nns: setState(evpn.nns, 'ovn-k8s-mp9', 'down') }));
            expect(subjects(findings)).toEqual(['iface:ovn-k8s-mp9']);
        });

        it('does not go by the device name alone: fires when the network declares no EVPN', () => {
            const cudns = clone(evpn.cudns);
            cudns.forEach((cudn) => { delete cudn.spec!.network!.evpn; });
            const nads = clone(evpn.nads);
            nads.forEach((nad) => {
                const config = JSON.parse(String(nad.spec?.config ?? '{}'));
                delete config.evpn;
                nad.spec = { ...nad.spec, config: JSON.stringify(config) };
            });
            const findings = interfaceDown.evaluate(physicalContext({ ...evpn, cudns, nads }));

            expect(findings.map((f) => f.subject)).toEqual([
                { kind: 'graph-node', node: 'worker-evpn', graphNodeId: 'iface:svl2.9' }
            ]);
            expect(findings[0].summary).toBe('Interface svl2.9 on worker-evpn is down.');
            expect(findings[0].evidence.map((e) => e.fact)).toEqual([
                'svl2.9 (vlan) is in state down.',
                'svl2.9 is a port of VRF mp9-udn-vrf.',
                'svl2.9 is enslaved to VRF mp9-udn-vrf.'
            ]);
            expect(findings[0].remedy.target).toEqual(expect.objectContaining({ kind: 'Node', name: 'worker-evpn' }));
        });

        it('fires when the device resolves to no network (no NADs to read its ID from)', () => {
            expect(subjects(interfaceDown.evaluate(physicalContext({ ...evpn, nads: [] })))).toEqual(['iface:svl2.9']);
        });
    });

    it('fires on an ordinary VRF port that is down, as a warning', () => {
        const findings = interfaceDown.evaluate(physicalContext({ ...worker, nns: setState(worker.nns, 'ovn-k8s-mp3', 'down') }));
        expect(findings).toHaveLength(1);
        expect(findings[0].severity).toBe('warning');
        expect(findings[0].summary).toBe('Interface ovn-k8s-mp3 on worker-1 is down.');
    });

    it('fires on the uplink of a mapped bridge, naming the policy that configures it', () => {
        const findings = interfaceDown.evaluate(physicalContext({ ...worker, nns: setState(worker.nns, 'ens224', 'down') }));

        expect(findings.map((f) => f.subject)).toEqual([
            { kind: 'graph-node', node: 'worker-1', graphNodeId: 'iface:ens224' }
        ]);
        expect(findings[0].evidence[1].fact).toBe(
            'ens224 is an uplink of bridge br-vmdata, which physical network physnet-vmdata is mapped to.');
    });

    it('is quiet on unused NICs that are down (the real CNV worker capture)', () => {
        // ens161 and ens256 are down and carry nothing.
        expect(interfaceDown.evaluate(physicalContext(worker))).toEqual([]);
    });

    it('is quiet on the bonded capture, whose down NICs and patch port carry nothing', () => {
        const nns = loadFixture<NodeNetworkState>('nns', 'bonded-lldp.json');
        expect(interfaceDown.evaluate(physicalContext({ nns }))).toEqual([]);
    });

    it('leaves a down bond member to bond-degraded', () => {
        const nns = setState(loadFixture<NodeNetworkState>('nns', 'bonded-lldp.json'), 'ens5f0np0', 'down');
        expect(interfaceDown.evaluate(physicalContext({ nns }))).toEqual([]);
    });

    it('leaves a down OVS bond member to bond-degraded, though it is an uplink of a mapped bridge (ovn-recon-1tw.4)', () => {
        // ens256 reports only controller: br-vmdata; bond1 in br-vmdata's port list is what makes it a member.
        const ovsBonded = loadFixture<NodeNetworkState>('nns', 'ovs-bond-slb.json');
        expect(interfaceDown.evaluate(physicalContext({ nns: ovsBonded }))).toEqual([]);
        expect(interfaceDown.evaluate(physicalContext({ nns: setState(ovsBonded, 'ens256', 'down') }))).toEqual([]);
    });

    it('still fires on a down uplink beside an OVS bond that is not one of its members', () => {
        // bond0.1926 is br-ex's uplink on the same capture; the kernel bond beneath it is not an OVS bond.
        const nns = setState(loadFixture<NodeNetworkState>('nns', 'ovs-bond-slb.json'), 'bond0.1926', 'down');
        expect(interfaceDown.evaluate(physicalContext({ nns })).map((f) => f.summary)).toEqual([
            'Interface bond0.1926 on worker-1 is down.'
        ]);
    });

    it('fires on a bridge a bridge-type NAD attaches to', () => {
        const nns = setState(loadFixture<NodeNetworkState>('nns', 'sriov.json'), 'br-mirror', 'down');
        const nad: NetworkAttachmentDefinition = {
            apiVersion: 'k8s.cni.cncf.io/v1',
            kind: 'NetworkAttachmentDefinition',
            metadata: { name: 'mirror', namespace: 'demo' },
            spec: { config: JSON.stringify({ cniVersion: '0.3.1', name: 'mirror', type: 'cnv-bridge', bridge: 'br-mirror' }) }
        };
        const findings = interfaceDown.evaluate(physicalContext({ nns, nads: [nad] }));
        expect(findings.map((f) => f.subject.kind === 'graph-node' && f.subject.graphNodeId)).toEqual(['iface:br-mirror']);
        expect(findings[0].evidence[1]).toEqual(expect.objectContaining({
            fact: 'NetworkAttachmentDefinition demo/mirror attaches to bridge br-mirror.',
            sources: [expect.objectContaining({ kind: 'NetworkAttachmentDefinition', name: 'mirror' })]
        }));
    });
});
