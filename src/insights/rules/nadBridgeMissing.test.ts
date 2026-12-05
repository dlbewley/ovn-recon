import type { NetworkAttachmentDefinition, NodeNetworkState } from '../../types';
import { clone, clusterContext, loadFixture } from '../testing';
import { nadBridgeMissing } from './nadBridgeMissing';

// The real SR-IOV capture reports the Linux bridge br-mirror.
const withBridge = loadFixture<NodeNetworkState>('nns', 'sriov.json');
const withoutBridge = (name: string): NodeNetworkState => {
    const copy = clone(withBridge);
    copy.metadata = { ...copy.metadata, name };
    copy.status!.currentState!.interfaces = copy.status!.currentState!.interfaces
        .filter((iface) => iface.name !== 'br-mirror');
    return copy;
};

const nad = (config: Record<string, unknown> | string, name = 'mirror'): NetworkAttachmentDefinition => ({
    apiVersion: 'k8s.cni.cncf.io/v1',
    kind: 'NetworkAttachmentDefinition',
    metadata: { name, namespace: 'demo' },
    spec: { config: typeof config === 'string' ? config : JSON.stringify({ cniVersion: '0.3.1', name, ...config }) }
});
const mirror = nad({ type: 'cnv-bridge', bridge: 'br-mirror' });

describe('nad-bridge-missing', () => {
    it('fires once on a bridge NAD whose bridge no node reports', () => {
        const states = [withoutBridge('worker-1'), withoutBridge('worker-2')];
        const findings = nadBridgeMissing.evaluate(clusterContext({ nads: [mirror], nodeNetworkStates: states }));

        expect(findings).toHaveLength(1);
        expect(findings[0]).toEqual(expect.objectContaining({
            severity: 'warning',
            subject: { kind: 'k8s', ref: expect.objectContaining({ kind: 'NetworkAttachmentDefinition', name: 'mirror', namespace: 'demo' }) },
            summary: 'NetworkAttachmentDefinition demo/mirror attaches to bridge br-mirror, which no node reports.'
        }));
        expect(findings[0].scope.node).toBeUndefined();
        expect(findings[0].evidence.map((evidence) => evidence.fact)).toEqual([
            'NetworkAttachmentDefinition demo/mirror (cnv-bridge) attaches to bridge br-mirror.',
            'No interface named br-mirror is in any of the 2 nodes\' NodeNetworkState.'
        ]);
        expect(findings[0].evidence[1].sources).toHaveLength(2);
        expect(findings[0].remedy.path).toBe('spec.config.bridge');
    });

    it('fires for the plain bridge plugin too', () => {
        const findings = nadBridgeMissing.evaluate(clusterContext({
            nads: [nad({ type: 'bridge', bridge: 'br-gone' }, 'gone')], nodeNetworkStates: [withBridge]
        }));
        expect(findings.map((finding) => finding.summary)).toEqual([
            'NetworkAttachmentDefinition demo/gone attaches to bridge br-gone, which no node reports.'
        ]);
    });

    it('is quiet when the real capture reports the bridge', () => {
        expect(nadBridgeMissing.evaluate(clusterContext({ nads: [mirror], nodeNetworkStates: [withBridge] }))).toEqual([]);
    });

    it('is quiet when only some nodes report the bridge', () => {
        const states = [withoutBridge('worker-1'), withBridge, withoutBridge('worker-3')];
        expect(nadBridgeMissing.evaluate(clusterContext({ nads: [mirror], nodeNetworkStates: states }))).toEqual([]);
    });

    it('is quiet without the cluster\'s NodeNetworkStates', () => {
        expect(nadBridgeMissing.evaluate(clusterContext({ nads: [mirror] }))).toEqual([]);
        expect(nadBridgeMissing.evaluate(clusterContext({ nads: [mirror], nodeNetworkStates: [] }))).toEqual([]);
    });

    it('is quiet on a NAD of another type, one naming no bridge, and a config that did not parse', () => {
        const nads = [
            nad({ type: 'ovn-k8s-cni-overlay', topology: 'localnet', bridge: 'br-gone' }, 'ovn'),
            nad({ type: 'macvlan', master: 'ens1' }, 'macvlan'),
            nad({ type: 'bridge' }, 'unnamed'),
            nad('{ "type": "cnv-bridge", "bridge": "br-gone", }', 'broken')
        ];
        expect(nadBridgeMissing.evaluate(clusterContext({ nads, nodeNetworkStates: [withoutBridge('worker-1')] }))).toEqual([]);
    });
});
