import { ADVERTISED_VRF, bgpNodeInput } from '../../components/bgpTesting';
import type { NodeNetworkState } from '../../types';
import { fixtureNames, loadFixture, physicalContext } from '../testing';
import { bgpSessionNotEstablished } from './bgpSessionNotEstablished';

/**
 * From the capture in test/fixtures/frr/: CUDN cudn-10-65-0-0-24 advertised from
 * worker-1 (VRF mp5-udn-vrf) to 192.0.2.1 by RouteAdvertisements `default`.
 */
describe('bgp-session-not-established', () => {
    it('fires on the VRF when the only session to the peer is in Connect', () => {
        const findings = bgpSessionNotEstablished.evaluate(physicalContext(bgpNodeInput({ bgpStatus: 'Connect' })));

        expect(findings).toHaveLength(1);
        expect(findings[0]).toEqual(expect.objectContaining({
            severity: 'warning',
            subject: { kind: 'graph-node', node: 'worker-1', graphNodeId: `vrf:${ADVERTISED_VRF}` },
            scope: {
                node: 'worker-1',
                network: { group: 'k8s.ovn.org', version: 'v1', kind: 'ClusterUserDefinedNetwork', name: 'cudn-10-65-0-0-24' }
            },
            summary: 'ClusterUserDefinedNetwork cudn-10-65-0-0-24 is advertised from worker-1 by RouteAdvertisements default, '
                + 'but no BGP session to its peer is Established.'
        }));
        expect(findings[0].evidence.map((evidence) => evidence.fact)).toEqual([
            'RouteAdvertisements default is Accepted and advertises ClusterUserDefinedNetwork cudn-10-65-0-0-24.',
            'FRRConfiguration ovnk-generated-7hmsh for worker-1 names VRF mp5-udn-vrf with neighbour 192.0.2.1.',
            'The session to 192.0.2.1 in the default VRF is Connect.'
        ]);
        expect(findings[0].evidence[2].sources).toEqual([{
            group: 'frrk8s.metallb.io', version: 'v1beta1', kind: 'BGPSessionState',
            name: 'worker-1-lbmvn', namespace: 'openshift-frr-k8s'
        }]);
        // Where to look: the node's frr-k8s pod, where vtysh says why.
        expect(findings[0].remedy).toEqual(expect.objectContaining({
            verb: 'view', target: expect.objectContaining({ kind: 'Pod', name: 'frr-k8s-aaaaa', namespace: 'openshift-frr-k8s' })
        }));
    });

    it('is quiet while the session is Established', () => {
        expect(bgpSessionNotEstablished.evaluate(physicalContext(bgpNodeInput()))).toEqual([]);
    });

    it.each(['forbidden', 'absent', 'loading', 'error'] as const)('is quiet when BGPSessionStates are %s', (status) => {
        const input = bgpNodeInput({ bgpStatus: 'Connect', bgpSessionStates: status });
        expect(bgpSessionNotEstablished.evaluate(physicalContext(input))).toEqual([]);
    });

    it('is quiet when FRRConfigurations cannot be read', () => {
        const input = bgpNodeInput({ bgpStatus: 'Connect', frrConfigurations: 'forbidden' });
        expect(bgpSessionNotEstablished.evaluate(physicalContext(input))).toEqual([]);
    });

    it('is quiet when the RouteAdvertisements is not Accepted', () => {
        const input = bgpNodeInput({ bgpStatus: 'Connect' });
        input.routeAdvertisements[0].status = {
            status: 'Not Accepted', conditions: [{ type: 'Accepted', status: 'False', reason: 'ConfigurationError' }]
        };
        expect(bgpSessionNotEstablished.evaluate(physicalContext(input))).toEqual([]);
    });

    it('is quiet when no BGPSessionState reports on the peer: a state nobody reported is not a state', () => {
        const input = bgpNodeInput({ vary: (capture) => { capture.bgpSessionStates = []; } });
        expect(bgpSessionNotEstablished.evaluate(physicalContext(input))).toEqual([]);
    });

    it('is quiet where the view watches no FRR-K8s', () => {
        const input = bgpNodeInput({ bgpStatus: 'Connect' });
        expect(bgpSessionNotEstablished.evaluate(physicalContext({ ...input, bgp: undefined }))).toEqual([]);
    });

    it.each(fixtureNames('nns'))('is quiet on the %s capture', (name) => {
        const nns = loadFixture<NodeNetworkState>('nns', name);
        const items = (nns as unknown as { items?: NodeNetworkState[] }).items ?? [nns];
        items.forEach((item) => expect(bgpSessionNotEstablished.evaluate(physicalContext({ nns: item }))).toEqual([]));
    });
});
