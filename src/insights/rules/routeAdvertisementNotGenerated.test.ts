import type { MixedNodeOptions } from '../../components/bgpTesting';
import type { RouteAdvertisements } from '../../types';
import { run, subjects, withoutGenerated } from '../bgpRuleTesting';
import { routeAdvertisementNotGenerated, routeAdvertisementSelectsNode } from './routeAdvertisementNotGenerated';

describe('route-advertisement-not-generated', () => {
    it('is quiet on the capture, where every advertised network has a configuration for the node', () => {
        expect(run(routeAdvertisementNotGenerated)).toEqual([]);
    });

    it.each(['blue-net', 'green-net', 'purple-net'])('fires once for %s when nothing was generated for it', (name) => {
        const findings = run(routeAdvertisementNotGenerated, { vary: withoutGenerated(name) });
        expect(subjects(findings)).toEqual([`vrf:${name}`]);
        expect(findings[0].summary).toBe(
            `ClusterUserDefinedNetwork ${name} is advertised by RouteAdvertisements ${name}, which is Accepted and selects worker-1, `
            + 'but no FRR configuration was generated for the node.');
    });

    it('respects the nodeSelector', () => {
        const select = (labels: Record<string, string>): MixedNodeOptions['vary'] => (capture) => {
            withoutGenerated('blue-net')!(capture);
            capture.routeAdvertisements.find((ra) => ra.metadata?.name === 'blue-net')!.spec!.nodeSelector = { matchLabels: labels };
        };
        expect(run(routeAdvertisementNotGenerated, { vary: select({ zone: 'b' }) })).toEqual([]);
        expect(subjects(run(routeAdvertisementNotGenerated, { vary: select({ zone: 'a' }) }))).toEqual(['vrf:blue-net']);
    });

    it('does not judge a selector with matchExpressions', () => {
        const ra: RouteAdvertisements = { spec: { nodeSelector: { matchExpressions: [{ key: 'zone', operator: 'Exists' }] } } };
        expect(routeAdvertisementSelectsNode(ra, { zone: 'a' })).toBeUndefined();
        expect(routeAdvertisementSelectsNode({ spec: {} }, {})).toBe(true);
    });

    it('is quiet when the RouteAdvertisements is not Accepted', () => {
        expect(run(routeAdvertisementNotGenerated, {
            vary: (capture) => {
                withoutGenerated('blue-net')!(capture);
                capture.routeAdvertisements.find((ra) => ra.metadata?.name === 'blue-net')!.status = {
                    status: 'Not Accepted', conditions: [{ type: 'Accepted', status: 'False' }]
                };
            }
        })).toEqual([]);
    });

    it('is quiet when the Nodes are not visible', () => {
        expect(run(routeAdvertisementNotGenerated, { vary: withoutGenerated('blue-net'), nodes: null })).toEqual([]);
        expect(run(routeAdvertisementNotGenerated, { vary: withoutGenerated('blue-net'), nodes: [] })).toEqual([]);
    });

    it.each(['forbidden', 'absent'] as const)('is quiet with FRRConfiguration %s', (sources) => {
        expect(run(routeAdvertisementNotGenerated, { sources, vary: withoutGenerated('blue-net') })).toEqual([]);
    });
});
