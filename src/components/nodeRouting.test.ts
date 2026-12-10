import { buildGraphContext } from '../topology/context';
import { vrfBgpInContext } from '../topology/bgp';
import { peerRuntimeText, vrfBgpFacts } from '../topology/bgpFacts';
import type { Fact, FactItem } from '../topology/types';
import type { FrrBgpResponse, HostRoutesResponse } from '../types';
import { ADVERTISED_VRF, bgpNodeInput, collectorRouting, loadFrrBgp, loadHostRoutes } from './bgpTesting';
import { buildKernelRouteTables, kernelRouteSummary, MAIN_TABLE_ID } from './kernelRoutes';
import {
    formatUptime, hostRoutesAsRows, isLiveNodeRead, nodeRoutingRuntime, NOT_LIVE_PROBLEM, routeLearnedFrom,
} from './nodeRouting';
import type { NnsRoute } from './nodeVisualizationSelectors';

/**
 * Route provenance (ovn-recon-az0.3), from the fixtures the collector ships for the
 * node of test/fixtures/frr: one prefix advertised (10.65.0.0/24) and one learned
 * from the peer (10.254.254.0/24), which the kernel holds as a `bgp` route in the
 * main table and in the advertised network's VRF.
 */

const LEARNED = '10.254.254.0/24';
const VRF_TABLE = 2109;

const degraded = <T extends FrrBgpResponse | HostRoutesResponse>(response: T): T => ({
    ...response,
    metadata: { ...response.metadata, sourceHealth: 'degraded' },
    warnings: [{ code: 'LIVE_PROBE_FAILED', message: 'Live probe collection failed' }],
});

describe('hostRoutesAsRows', () => {
    const rows = hostRoutesAsRows(loadHostRoutes(), loadFrrBgp());
    const find = (destination: string, tableId: number) =>
        rows.find((row) => row.destination === destination && row.tableId === tableId);

    it('marks the route BGP installed and ties it to the peer FRR learned it from', () => {
        expect(find(LEARNED, MAIN_TABLE_ID)).toEqual({
            destination: LEARNED, nextHopAddress: '192.0.2.1', nextHopInterface: 'br-ex', metric: 20,
            tableId: MAIN_TABLE_ID, protocol: 'bgp',
            learnedFrom: { peer: '192.0.2.1', remoteAs: 65001, asPath: '65001' },
        });
    });

    it('finds the peer of a route leaked into the network\'s VRF in the VRF it was imported from', () => {
        const leaked = find(LEARNED, VRF_TABLE)!;
        expect(leaked.vrfName).toBe(ADVERTISED_VRF);
        expect(leaked.learnedFrom).toEqual({ peer: '192.0.2.1', remoteAs: 65001, asPath: '65001', sourceVrf: 'default' });
    });

    it('names the protocol of every route, connected ones included', () => {
        expect(rows.every((row) => Boolean(row.protocol))).toBe(true);
        expect(find('192.0.2.0/24', MAIN_TABLE_ID)?.protocol).toBe('kernel');
        expect(find('0.0.0.0/0', MAIN_TABLE_ID)?.protocol).toBe('dhcp');
        expect(find('10.128.0.0/14', MAIN_TABLE_ID)?.protocol).toBe('boot');
        // Only BGP's routes carry a path.
        expect(rows.filter((row) => row.learnedFrom).map((row) => row.protocol)).toEqual(['bgp', 'bgp']);
    });

    it('leaves out the kernel\'s per-address entries and per-interface link-local routes', () => {
        expect(loadHostRoutes().routes.some((route) => route.type === 'local')).toBe(true);
        expect(rows.some((row) => row.destination === '10.65.0.2/32' && row.tableId === VRF_TABLE)).toBe(false);
        expect(rows.some((row) => row.destination === 'fe80::/64')).toBe(false);
        // A route that is not unicast keeps its type.
        expect(rows.find((row) => row.routeType === 'unreachable' && row.tableId === VRF_TABLE)?.destination).toBe('0.0.0.0/0');
        expect(find(LEARNED, MAIN_TABLE_ID)?.routeType).toBeUndefined();
    });

    it('keeps the MTU NodeNetworkState reports for the same route', () => {
        const nns: NnsRoute[] = [
            { destination: '0.0.0.0/0', nextHopInterface: 'br-ex', tableId: VRF_TABLE, mtu: 1400 },
            { destination: '0.0.0.0/0', nextHopInterface: 'br-ex', tableId: MAIN_TABLE_ID, mtu: 9000 },
        ];
        const merged = hostRoutesAsRows(loadHostRoutes(), undefined, nns);
        const inVrf = merged.find((row) => row.destination === '0.0.0.0/0' && row.tableId === VRF_TABLE && row.nextHopInterface === 'br-ex');
        expect(inVrf?.mtu).toBe(1400);
        expect(merged.find((row) => row.destination === LEARNED)?.mtu).toBeUndefined();
        // Without FRR's table the route is still BGP's, with no path to show.
        expect(merged.find((row) => row.destination === LEARNED)).toEqual(expect.objectContaining({ protocol: 'bgp' }));
        expect(merged.find((row) => row.destination === LEARNED)?.learnedFrom).toBeUndefined();
    });

    it('lists a multipath route as one entry per next hop, which the table folds into one ECMP row', () => {
        const response: HostRoutesResponse = {
            ...loadHostRoutes(),
            routes: [{
                destination: '203.0.113.0/24', family: 'ipv4', tableId: MAIN_TABLE_ID, protocol: 'bgp', type: 'unicast', metric: 20,
                nextHops: [{ gateway: '192.0.2.1', device: 'eth0', weight: 1 }, { gateway: '192.0.2.2', device: 'eth1', weight: 1 }],
            }],
        };
        const multipath = hostRoutesAsRows(response);
        expect(multipath.map((row) => `${row.nextHopAddress} ${row.nextHopInterface} ${row.weight}`))
            .toEqual(['192.0.2.1 eth0 1', '192.0.2.2 eth1 1']);
        const [table] = buildKernelRouteTables(multipath);
        expect(table.rows).toHaveLength(1);
        expect(table.rows[0]).toEqual(expect.objectContaining({ protocol: 'bgp' }));
        expect(kernelRouteSummary(table.rows)).toBe('1 route · 1 ECMP · 1 BGP');
    });
});

describe('routeLearnedFrom', () => {
    it('says nothing for a prefix FRR\'s table does not hold', () => {
        expect(routeLearnedFrom({ destination: '198.51.100.0/24' }, loadFrrBgp())).toBeUndefined();
        expect(routeLearnedFrom({ destination: LEARNED }, undefined)).toBeUndefined();
        expect(routeLearnedFrom({ destination: LEARNED, vrf: 'no-such-vrf' }, loadFrrBgp())).toBeUndefined();
    });

    it('matches a prefix however it is spelled', () => {
        expect(routeLearnedFrom({ destination: '10.254.254.7/24' }, loadFrrBgp())?.peer).toBe('192.0.2.1');
    });
});

describe('nodeRoutingRuntime', () => {
    it('holds the kernel table and FRR\'s state when both are live', () => {
        const runtime = collectorRouting();
        expect(runtime.routes?.some((row) => row.protocol === 'bgp')).toBe(true);
        expect(runtime.routesGeneratedAt).toBe(loadHostRoutes().metadata.generatedAt);
        expect(runtime.bgp?.vrfs.map((vrf) => vrf.name)).toEqual(['default', ADVERTISED_VRF]);
        expect(runtime.routesProblem).toBeUndefined();
        expect(runtime.bgpProblem).toBeUndefined();
    });

    it('trusts no fixture served after a failed probe', () => {
        const runtime = nodeRoutingRuntime({ hostRoutes: degraded(loadHostRoutes()), bgp: degraded(loadFrrBgp()) });
        expect(runtime.routes).toBeUndefined();
        expect(runtime.bgp).toBeUndefined();
        expect(runtime.routesProblem).toBe(NOT_LIVE_PROBLEM);
        expect(runtime.bgpProblem).toBe(NOT_LIVE_PROBLEM);
        expect(isLiveNodeRead(degraded(loadHostRoutes()))).toBe(false);
    });

    it('keeps each request\'s failure and the other\'s answer', () => {
        const runtime = nodeRoutingRuntime({ hostRoutes: loadHostRoutes(), bgpError: 'Collector is not answering (HTTP 502)' });
        expect(runtime.routes).toBeDefined();
        // Without FRR's table a BGP route is marked and not tied to a peer.
        expect(runtime.routes?.find((row) => row.destination === LEARNED)?.learnedFrom).toBeUndefined();
        expect(runtime.bgpProblem).toBe('Collector is not answering (HTTP 502)');
        expect(nodeRoutingRuntime({ hostRoutesError: 'older' }).routesProblem).toBe('older');
    });

    it('reads a node without FRR as no BGP state and no problem', () => {
        const none: FrrBgpResponse = { ...loadFrrBgp(), available: false, vrfs: [] };
        const runtime = nodeRoutingRuntime({ hostRoutes: loadHostRoutes(), bgp: none });
        expect(runtime.bgp).toBeUndefined();
        expect(runtime.bgpProblem).toBeUndefined();
        expect(runtime.routes).toBeDefined();
    });
});

describe('formatUptime', () => {
    it.each([[42_000, '42s'], [300_000, '5m'], [4_982_000, '1h 23m'], [273_600_000, '3d 4h']])('%d ms is %s', (ms, text) => {
        expect(formatUptime(ms)).toBe(text);
    });
});

describe('the VRF drawer\'s BGP section with FRR\'s runtime state', () => {
    const byLabel = (facts: Fact[], label: string): Fact | undefined => facts.find((fact) => fact.label === label);
    const items = (fact: Fact | undefined): FactItem[] => fact?.value as FactItem[];
    const bgpOf = () => {
        const ctx = buildGraphContext(bgpNodeInput());
        return vrfBgpInContext(ctx.interfaces.find((iface) => iface.name === ADVERTISED_VRF)!, ctx);
    };

    it('adds what was sent to and received from each peer, read in the session\'s VRF', () => {
        const facts = vrfBgpFacts(bgpOf(), collectorRouting());
        expect(items(byLabel(facts, 'Peers'))).toEqual([{
            text: '192.0.2.1 (AS 65001): Established',
            detail: '(sent 1, received 1, up 57m, dropped 0 times)',
        }]);
        expect(byLabel(facts, 'Peers')?.provenance).toBe('observed');
    });

    it('says which configured prefixes FRR sent, and to whom', () => {
        const facts = vrfBgpFacts(bgpOf(), collectorRouting());
        expect(items(byLabel(facts, 'Prefixes Sent'))).toEqual([{ text: '10.65.0.0/24', detail: '(sent to 192.0.2.1)' }]);

        const runtime = collectorRouting();
        runtime.bgp!.vrfs[0].peers[0].advertised = [];
        expect(items(byLabel(vrfBgpFacts(bgpOf(), runtime), 'Prefixes Sent')))
            .toEqual([{ text: '10.65.0.0/24', detail: '(not sent to any peer)' }]);
    });

    it('lists the routes the VRF learned, not the ones it originates', () => {
        const facts = vrfBgpFacts(bgpOf(), collectorRouting());
        expect(items(byLabel(facts, 'Routes Learned'))).toEqual([
            { text: LEARNED, detail: '(imported from VRF default, AS path 65001)' },
        ]);
    });

    it('is as it was without the collector, and says why when the collector failed', () => {
        const plain = vrfBgpFacts(bgpOf());
        expect(plain).toEqual(vrfBgpFacts(bgpOf(), undefined));
        expect(byLabel(plain, 'Prefixes Sent')).toBeUndefined();
        expect(byLabel(plain, 'Routes Learned')).toBeUndefined();
        expect(items(byLabel(plain, 'Peers'))).toEqual([{ text: '192.0.2.1 (AS 65001): Established' }]);

        const failed = vrfBgpFacts(bgpOf(), { bgpProblem: 'Collector does not report BGP runtime state: it is older than this plugin' });
        expect(byLabel(failed, 'Sent and Learned')?.value)
            .toBe('Not read. Collector does not report BGP runtime state: it is older than this plugin.');
        expect(byLabel(failed, 'Routes Learned')).toBeUndefined();
    });

    it('sums a peer\'s families and reports nothing FRR did not count', () => {
        expect(peerRuntimeText([])).toBe('');
        expect(peerRuntimeText([
            { address: 'a', addressFamily: 'ipv4Unicast', remoteAs: 1, localAs: 2, state: 'Established', uptimeMs: 60_000, prefixesSent: 2, prefixesReceived: 3, connectionsDropped: 1, advertised: [] },
            { address: 'a', addressFamily: 'ipv6Unicast', remoteAs: 1, localAs: 2, state: 'Established', uptimeMs: 60_000, prefixesSent: 1, prefixesReceived: 0, connectionsDropped: 1, advertised: [] },
        ])).toBe('sent 3, received 3, up 1m, dropped 1 time');
        expect(peerRuntimeText([
            { address: 'a', addressFamily: 'ipv4Unicast', remoteAs: 1, localAs: 2, state: 'Active', advertised: [] },
        ])).toBe('');
    });
});
