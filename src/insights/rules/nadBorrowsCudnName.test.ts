import type { ClusterUserDefinedNetwork, NetworkAttachmentDefinition } from '../../types';
import { getLocalnetNetworks, isCudnGeneratedNad } from '../network';
import { clone, clusterContext, fixtureNames, loadItems } from '../testing';
import { nadBorrowsCudnName } from './nadBorrowsCudnName';

const cudns = loadItems<ClusterUserDefinedNetwork>('cudn', 'cluster-localnet-coverage.json');
const nads = loadItems<NetworkAttachmentDefinition>('nad', 'cluster-localnet-coverage.json');
const generated = nads.find((nad) => nad.metadata?.namespace === 'demo-mirror' && nad.metadata?.name === 'vlan-1924')!;

/** A hand-made NAD: no owner, the CUDN's network name, and whatever else is changed. */
const handMade = (changes: Record<string, unknown>): NetworkAttachmentDefinition => {
    const nad = clone(generated);
    nad.metadata = { name: 'vlan-1925', namespace: 'demo-mirror' };
    nad.spec!.config = JSON.stringify({ ...JSON.parse(nad.spec!.config), ...changes });
    return nad;
};

describe('nad-borrows-cudn-name', () => {
    it('fires on an unowned NAD that names a CUDN network but differs from the generated NAD', () => {
        const nad = handMade({ physicalNetworkName: 'physnet-vmdata-fake', vlanID: 1925 });

        const findings = nadBorrowsCudnName.evaluate(clusterContext({ cudns, nads: [...nads, nad] }));

        expect(findings).toHaveLength(1);
        expect(findings[0]).toEqual(expect.objectContaining({
            subject: { kind: 'k8s', ref: expect.objectContaining({ kind: 'NetworkAttachmentDefinition', name: 'vlan-1925', namespace: 'demo-mirror' }) },
            summary: 'NetworkAttachmentDefinition demo-mirror/vlan-1925 names the network of ClusterUserDefinedNetwork vlan-1924 '
                + 'but differs from it in physicalNetworkName, vlanID.'
        }));
        expect(findings[0].evidence.map((evidence) => evidence.fact)).toEqual([
            'spec.config names network cluster_udn_vlan-1924, the network of ClusterUserDefinedNetwork vlan-1924.',
            'demo-mirror/vlan-1925 has no owner reference to a ClusterUserDefinedNetwork; demo-mirror/vlan-1924, which vlan-1924 generated, has one.',
            'physicalNetworkName is physnet-vmdata-fake in demo-mirror/vlan-1925 and physnet-vmdata in demo-mirror/vlan-1924.',
            'vlanID is 1925 in demo-mirror/vlan-1925 and 1924 in demo-mirror/vlan-1924.'
        ]);
        expect(findings[0].remedy.path).toBe('spec.config.name');
    });

    it('leaves such a NAD to the other rules as a network of its own', () => {
        const nad = handMade({ physicalNetworkName: 'physnet-vmdata-fake' });
        const all = [...nads, nad];
        expect(isCudnGeneratedNad(nad, cudns, all)).toBe(false);
        expect(getLocalnetNetworks(cudns, all).map((network) => network.physicalNetworkName))
            .toContain('physnet-vmdata-fake');
    });

    it('is quiet on an unowned copy that agrees with the generated NAD, which stays the CUDN\'s', () => {
        const nad = handMade({ netAttachDefName: 'demo-mirror/vlan-1925' });
        const all = [...nads, nad];
        expect(nadBorrowsCudnName.evaluate(clusterContext({ cudns, nads: all }))).toEqual([]);
        expect(isCudnGeneratedNad(nad, cudns, all)).toBe(true);
    });

    it('is quiet when the CUDN generated no NAD to compare with', () => {
        const nad = handMade({ vlanID: 1925 });
        expect(nadBorrowsCudnName.evaluate(clusterContext({ cudns, nads: [nad] }))).toEqual([]);
        expect(isCudnGeneratedNad(nad, cudns, [nad])).toBe(true);
    });

    it('is quiet on a name that belongs to no CUDN', () => {
        const nad = handMade({ name: 'cluster_udn_nobody', vlanID: 1925 });
        expect(nadBorrowsCudnName.evaluate(clusterContext({ cudns, nads: [...nads, nad] }))).toEqual([]);
    });

    it.each(fixtureNames('nad'))('is quiet on the %s capture', (name) => {
        const captured = loadItems<NetworkAttachmentDefinition>('nad', name);
        const capturedCudns = fixtureNames('cudn').includes(name) ? loadItems<ClusterUserDefinedNetwork>('cudn', name) : cudns;
        expect(nadBorrowsCudnName.evaluate(clusterContext({ cudns: capturedCudns, nads: captured }))).toEqual([]);
    });
});
