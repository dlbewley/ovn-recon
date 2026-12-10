import { ADVERTISED_VRF, bgpNodeInput, collectorRouting } from '../components/bgpTesting';
import type { NnsRoute } from '../components/nodeVisualizationSelectors';
import { buildGraphContext, GraphContext } from './context';
import { descriptorFor } from './descriptors';
import { buildNodeViewModel } from './viewModel';
import { nodeKindRegistry } from './registry';
import type { Fact, FactTable } from './types';

/**
 * The drawers' route tables with the collector's kernel table laid over the context
 * (ovn-recon-az0.3): the node of test/fixtures/nns/bgp-two-primary-vrfs.json, whose
 * NodeNetworkState lists no BGP route, and the collector's fixtures for it.
 */
const watched = buildGraphContext(bgpNodeInput());
const withCollector: GraphContext = { ...watched, nodeRouting: collectorRouting() };

const factsFor = (name: string, ctx: GraphContext): Fact[] => {
    const item = ctx.interfaces.find((iface) => iface.name === name && (iface.type === 'vrf' || iface.type === 'ovs-bridge'))!;
    const [kind, type] = item.type === 'vrf' ? ['vrf', 'vrf'] as const : ['interface', 'bridge'] as const;
    const node = buildNodeViewModel(item, descriptorFor(type as never)!, ctx);
    return nodeKindRegistry[kind].facts!(node, ctx);
};
const byLabel = (facts: Fact[], label: string): Fact | undefined => facts.find((fact) => fact.label === label);
const routesOf = (fact: Fact | undefined): NnsRoute[] => (fact?.value as FactTable).routes;

describe('the VRF drawer\'s Routes', () => {
    it('are NodeNetworkState\'s without the collector, with the note on what they leave out', () => {
        const facts = factsFor(ADVERTISED_VRF, watched);
        expect(routesOf(byLabel(facts, 'Routes')).some((route) => route.destination === '10.254.254.0/24')).toBe(false);
        expect(routesOf(byLabel(facts, 'Routes')).every((route) => route.protocol === undefined)).toBe(true);
        expect(byLabel(facts, 'Not Listed')?.value).toContain('nmstate does not report them');
    });

    it('are the kernel\'s with the collector: the BGP route is there, tied to its peer, and the note is gone', () => {
        const facts = factsFor(ADVERTISED_VRF, withCollector);
        const routes = routesOf(byLabel(facts, 'Routes'));
        expect(routes.find((route) => route.destination === '10.254.254.0/24')).toEqual(expect.objectContaining({
            protocol: 'bgp', tableId: 2109, nextHopInterface: 'br-ex',
            learnedFrom: { peer: '192.0.2.1', remoteAs: 65001, asPath: '65001', sourceVrf: 'default' },
        }));
        // The VRF's connected route, which nmstate never reports.
        expect(routes.find((route) => route.destination === '10.65.0.0/24')?.protocol).toBe('kernel');
        // Only this VRF's table and ports: nothing from the main table's other devices.
        expect(routes.every((route) => route.tableId === 2109 || route.nextHopInterface === 'ovn-k8s-mp5')).toBe(true);
        expect(byLabel(facts, 'Not Listed')).toBeUndefined();
        expect(byLabel(facts, 'Routes')?.hint).toContain('Read from the node\'s kernel by the collector');
        // And the BGP section gains FRR's own rows.
        expect(byLabel(facts, 'Routes Learned')?.section).toBe('BGP');
    });

    it('still finds the VRF\'s network from NodeNetworkState', () => {
        expect(byLabel(factsFor(ADVERTISED_VRF, withCollector), 'Primary Network')?.value)
            .toEqual(byLabel(factsFor(ADVERTISED_VRF, watched), 'Primary Network')?.value);
    });

    it('keep NodeNetworkState and say why when the collector could not be read', () => {
        const failed: GraphContext = { ...watched, nodeRouting: { routesProblem: 'Collector is not answering (HTTP 502)' } };
        const facts = factsFor(ADVERTISED_VRF, failed);
        expect(routesOf(byLabel(facts, 'Routes'))).toEqual(routesOf(byLabel(factsFor(ADVERTISED_VRF, watched), 'Routes')));
        expect(byLabel(facts, 'Not Listed')?.value)
            .toContain('The collector\'s kernel table would list them: Collector is not answering (HTTP 502).');
    });
});

describe('an interface drawer\'s routes', () => {
    it('come from the kernel table with the collector: the BGP route and the connected route are there', () => {
        const fact = byLabel(factsFor('br-ex', withCollector), 'Routes via this interface');
        expect((fact?.value as FactTable).viaInterface).toBe('br-ex');
        const via = routesOf(fact).filter((route) => route.nextHopInterface === 'br-ex');
        expect(via.some((route) => route.protocol === 'bgp' && route.destination === '10.254.254.0/24')).toBe(true);
        expect(via.some((route) => route.protocol === 'kernel')).toBe(true);
        expect(fact?.hint).toContain('Kernel routes whose next hop leaves through br-ex');
        expect(byLabel(factsFor('br-ex', watched), 'Routes via this interface')?.hint).toContain('NNS routes.running');
    });
});
