import type {
    ClusterUserDefinedNetwork,
    NetworkAttachmentDefinition,
    NetworkAttachmentsResponse,
    NodeNetworkState
} from '../../types';
import { clone, clusterContext, loadItems } from '../testing';
import { workloadOnUnmappedNode } from './workloadOnUnmappedNode';

// A real capture: ten nodes, six Localnet CUDNs, the NADs they generated. physnet is
// mapped on all ten, physnet-vmdata on the four workers, thirdmap and secondmap on none.
const coverage = {
    cudns: loadItems<ClusterUserDefinedNetwork>('cudn', 'cluster-localnet-coverage.json'),
    nads: loadItems<NetworkAttachmentDefinition>('nad', 'cluster-localnet-coverage.json'),
    nodeNetworkStates: loadItems<NodeNetworkState>('nns', 'cluster-localnet-coverage.json')
};
const nodeNames = coverage.nodeNetworkStates.map((nns) => nns.metadata?.name || '').sort();
const mapsVmdata = (nns: NodeNetworkState): boolean =>
    (nns.status?.currentState?.ovn?.['bridge-mappings'] ?? []).some((m) => m.localnet === 'physnet-vmdata');
const mappedNodes = coverage.nodeNetworkStates.filter(mapsVmdata).map((nns) => nns.metadata?.name || '').sort();
const unmappedNode = nodeNames.find((name) => !mappedNodes.includes(name)) as string;

/** The collector's answer, in the shape of GET /api/v1/attachments. */
const attachments = (
    networks: NetworkAttachmentsResponse['networks'],
    zones: string[] = nodeNames
): NetworkAttachmentsResponse => ({
    metadata: { schemaVersion: '1', generatedAt: '2026-11-10T12:00:00Z', sourceHealth: 'healthy' },
    zones,
    networks,
    warnings: []
});

const on = (nodeName: string, pods: number, virtLaunchers = 0) => ({ nodeName, pods, virtLaunchers });

describe('workload-on-unmapped-node', () => {
    it('fires for a workload on a node that lacks the mapping other nodes have', () => {
        const findings = workloadOnUnmappedNode.evaluate(clusterContext({
            ...coverage,
            attachments: attachments([
                { nad: 'demo-mirror/vlan-1924', nodes: [on(mappedNodes[0], 3), on(unmappedNode, 2, 1)] }
            ])
        }));

        expect(findings).toHaveLength(1);
        const [finding] = findings;
        expect(finding.subject).toEqual({
            kind: 'k8s', ref: expect.objectContaining({ kind: 'ClusterUserDefinedNetwork', name: 'vlan-1924' })
        });
        expect(finding.scope).toEqual({ node: unmappedNode, network: expect.objectContaining({ name: 'vlan-1924' }) });
        expect(finding.summary).toBe(
            `2 pods and 1 VM launcher pod on ${unmappedNode} are attached to ClusterUserDefinedNetwork vlan-1924, `
            + `but ${unmappedNode} has no bridge mapping for its physical network physnet-vmdata.`);
        expect(finding.evidence[1]).toEqual(expect.objectContaining({
            sources: [expect.objectContaining({ kind: 'NetworkAttachmentDefinition', namespace: 'demo-mirror', name: 'vlan-1924' })],
            origin: expect.stringContaining('collector')
        }));
        expect(finding.evidence[3].fact).toBe(
            `physnet-vmdata is mapped on 4 of 10 nodes: ${mappedNodes.join(', ')}.`);
        expect(finding.remedy.target).toEqual(expect.objectContaining({ kind: 'Node', name: unmappedNode }));
    });

    it('is quiet when every workload runs where the mapping is', () => {
        expect(workloadOnUnmappedNode.evaluate(clusterContext({
            ...coverage,
            attachments: attachments([
                { nad: 'demo-mirror/vlan-1924', nodes: mappedNodes.map((node) => on(node, 2)) },
                // physnet is mapped on every node.
                { nad: 'demo-mirror/machinenet', nodes: nodeNames.map((node) => on(node, 1)) }
            ])
        }))).toEqual([]);
    });

    it('leaves a network mapped on no node to localnet-unmapped', () => {
        expect(workloadOnUnmappedNode.evaluate(clusterContext({
            ...coverage,
            attachments: attachments([{ nad: 'default/vlan-333', nodes: [on(unmappedNode, 4)] }])
        }))).toEqual([]);
    });

    it('is quiet without the collector\'s counts or the NodeNetworkStates', () => {
        const counts = attachments([{ nad: 'demo-mirror/vlan-1924', nodes: [on(unmappedNode, 1)] }]);
        expect(workloadOnUnmappedNode.evaluate(clusterContext(coverage))).toEqual([]);
        expect(workloadOnUnmappedNode.evaluate(clusterContext({ ...coverage, nodeNetworkStates: undefined, attachments: counts })))
            .toEqual([]);
    });

    it('does not read a node it knows nothing about as unmapped', () => {
        const counts = attachments([{ nad: 'demo-mirror/vlan-1924', nodes: [on(unmappedNode, 1)] }]);
        // No NodeNetworkState for the node: its mappings are unknown.
        const without = coverage.nodeNetworkStates.filter((nns) => nns.metadata?.name !== unmappedNode);
        expect(workloadOnUnmappedNode.evaluate(clusterContext({ ...coverage, nodeNetworkStates: without, attachments: counts })))
            .toEqual([]);
        // A node outside the counted zones, and a zero count, say nothing.
        expect(workloadOnUnmappedNode.evaluate(clusterContext({
            ...coverage,
            attachments: attachments(
                [{ nad: 'demo-mirror/vlan-1924', nodes: [on(unmappedNode, 1), on(nodeNames.find((n) => n !== unmappedNode && !mappedNodes.includes(n)) as string, 0)] }],
                nodeNames.filter((name) => name !== unmappedNode)
            )
        }))).toEqual([]);
    });

    it('counts a mapping nmstate was asked to remove as missing', () => {
        const states = clone(coverage.nodeNetworkStates);
        const target = states.find((nns) => nns.metadata?.name === mappedNodes[0]) as NodeNetworkState;
        target.status?.currentState?.ovn?.['bridge-mappings']
            .forEach((mapping) => { if (mapping.localnet === 'physnet-vmdata') mapping.state = 'absent'; });
        const findings = workloadOnUnmappedNode.evaluate(clusterContext({
            ...coverage,
            nodeNetworkStates: states,
            attachments: attachments([{ nad: 'demo-mirror/vlan-1924', nodes: [on(mappedNodes[0], 1)] }])
        }));
        expect(findings.map((f) => f.scope.node)).toEqual([mappedNodes[0]]);
        expect(findings[0].summary).toContain('1 pod on');
        expect(findings[0].summary).toContain(' is attached to ');
    });

    it('reports a standalone Localnet NAD under its own name, summing nothing else in', () => {
        const standalone: NetworkAttachmentDefinition = {
            apiVersion: 'k8s.cni.cncf.io/v1',
            kind: 'NetworkAttachmentDefinition',
            metadata: { name: 'tenant-x', namespace: 'tenant-x' },
            spec: {
                config: JSON.stringify({
                    cniVersion: '0.3.1', name: 'tenant-x', type: 'ovn-k8s-cni-overlay', topology: 'localnet',
                    physicalNetworkName: 'physnet-vmdata'
                })
            }
        };
        const findings = workloadOnUnmappedNode.evaluate(clusterContext({
            ...coverage,
            nads: [...coverage.nads, standalone],
            attachments: attachments([{ nad: 'tenant-x/tenant-x', nodes: [on(unmappedNode, 0, 2)] }])
        }));
        expect(findings).toHaveLength(1);
        expect(findings[0].subject).toEqual({
            kind: 'k8s', ref: expect.objectContaining({ kind: 'NetworkAttachmentDefinition', name: 'tenant-x' })
        });
        expect(findings[0].summary).toContain('2 VM launcher pods on');
    });
});
