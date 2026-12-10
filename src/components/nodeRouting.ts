import type {
    BgpPathRuntime,
    BgpPeerRuntime,
    BgpRouteRuntime,
    BgpVrfRuntime,
    FrrBgpResponse,
    HostRoute,
    HostRoutesResponse,
    LogicalTopologyMetadata,
    LogicalTopologyWarning,
} from '../types';
import { networkCidr, parsePrefix } from './ipPrefix';
import type { NnsRoute, RouteLearnedFrom } from './nodeVisualizationSelectors';

/**
 * What the collector read on one node for routing (ovn-recon-az0.3): the kernel's
 * routing tables (`GET /host/routes/<node>`) and FRR's BGP state (`GET /frr/bgp/<node>`),
 * both from ovn-recon-az0.4. Pure: the hook (useNodeRouting) fetches, this shapes.
 *
 * NodeNetworkState is augmented, not replaced. Where the collector's table is live it
 * is the one drawn, because it holds what nmstate never reports (routes BGP installed,
 * connected routes), and each route keeps the MTU and weight NodeNetworkState reports
 * for it. With the collector off, failing, or serving a fixture, NodeNetworkState's
 * routes are drawn as before, with the note that says what they leave out.
 */
export interface NodeRoutingRuntime {
    /** The live kernel table as route rows; undefined when there is none to trust. */
    routes?: NnsRoute[];
    /** When the collector read `routes`. */
    routesGeneratedAt?: string;
    /** One line on why `routes` is missing, when the collector was asked and it is. */
    routesProblem?: string;
    /** FRR's live BGP state; undefined when not read, not live, or the node runs no FRR. */
    bgp?: FrrBgpResponse;
    /** One line on why `bgp` is missing, when the collector was asked and FRR may be there. */
    bgpProblem?: string;
}

/** The collector's warning when it could not read the node and served a fixture, or nothing. */
const LIVE_PROBE_FAILED = 'LIVE_PROBE_FAILED';

/** The answer is the node's live state, not a fixture served after a failed probe. */
export const isLiveNodeRead = (
    response: { metadata?: Partial<LogicalTopologyMetadata>; warnings?: LogicalTopologyWarning[] } | undefined,
): boolean =>
    Boolean(response)
    && response?.metadata?.sourceHealth !== 'degraded'
    && !(response?.warnings ?? []).some((warning) => warning.code === LIVE_PROBE_FAILED);

export const NOT_LIVE_PROBLEM = 'Collector could not read this node (it answered with a fixture, not live state)';

/** FRR names the default VRF `default`; the kernel's main table has no VRF. */
export const DEFAULT_BGP_VRF = 'default';

const canonical = (prefix: string): string => {
    const parsed = parsePrefix(prefix);
    return parsed ? networkCidr(parsed) : prefix;
};

export const bgpVrfRuntime = (bgp: FrrBgpResponse | undefined, vrfName: string | undefined): BgpVrfRuntime | undefined =>
    bgp?.vrfs?.find((vrf) => vrf.name === (vrfName || DEFAULT_BGP_VRF));

const bestPath = (route: BgpRouteRuntime | undefined): BgpPathRuntime | undefined =>
    route?.paths?.find((path) => path.best) ?? route?.paths?.[0];

const routeFor = (vrf: BgpVrfRuntime | undefined, destination: string): BgpRouteRuntime | undefined => {
    const wanted = canonical(destination);
    return vrf?.routes?.find((route) => canonical(route.prefix) === wanted);
};

const remoteAsOf = (vrf: BgpVrfRuntime | undefined, peer: string | undefined): number | undefined =>
    peer ? vrf?.peers?.find((entry) => entry.address === peer)?.remoteAs : undefined;

/**
 * Where FRR learned the prefix of a route BGP installed: the best path for it in the
 * BGP table of the route's VRF. A path imported from another VRF (OVN-Kubernetes'
 * default shape leaks the default VRF's routes into the network's) names no peer of
 * its own, so the peer is read from that VRF's table. Undefined when FRR's table has
 * no such prefix: the kernel route is then marked as BGP's and nothing more is said.
 */
export const routeLearnedFrom = (
    route: Pick<HostRoute, 'destination' | 'vrf'>, bgp: FrrBgpResponse | undefined,
): RouteLearnedFrom | undefined => {
    const vrf = bgpVrfRuntime(bgp, route.vrf);
    const path = bestPath(routeFor(vrf, route.destination));
    if (!path) return undefined;
    if (path.peer) {
        return { peer: path.peer, remoteAs: remoteAsOf(vrf, path.peer), asPath: path.asPath };
    }
    const sourceVrf = path.sourceVrf && path.sourceVrf !== vrf?.name ? bgpVrfRuntime(bgp, path.sourceVrf) : undefined;
    const sourcePath = bestPath(routeFor(sourceVrf, route.destination));
    return {
        ...(sourcePath?.peer ? { peer: sourcePath.peer, remoteAs: remoteAsOf(sourceVrf, sourcePath.peer) } : {}),
        asPath: path.asPath,
        ...(path.sourceVrf ? { sourceVrf: path.sourceVrf } : {}),
    };
};

/** Address bookkeeping the kernel keeps in a VRF's table; `ip route` lists it, a route table need not. */
const BOOKKEEPING_TYPES: ReadonlySet<string> = new Set(['local', 'broadcast', 'anycast', 'multicast']);

/**
 * Not a route anyone reads the table for: the kernel's per-address entries, and the
 * link-local fe80::/64 it adds for every interface (one per pod on a busy node).
 */
const isBookkeeping = (route: HostRoute): boolean =>
    BOOKKEEPING_TYPES.has(route.type)
    || (route.protocol === 'kernel' && route.family === 'ipv6' && canonical(route.destination) === 'fe80::/64');

const nnsKey = (destination: string, tableId: number | undefined, device: string | undefined): string =>
    `${canonical(destination)}|${tableId ?? ''}|${device ?? ''}`;

/**
 * The collector's kernel table as the rows the route tables draw. One entry per next
 * hop, as NodeNetworkState lists a multipath route, so the ECMP folding is shared.
 * `nnsRoutes` are the node's NodeNetworkState routes: a route found there too keeps
 * the MTU (and next-hop weight) nmstate reports, which the collector does not read.
 */
export const hostRoutesAsRows = (
    response: HostRoutesResponse, bgp?: FrrBgpResponse, nnsRoutes: NnsRoute[] = [],
): NnsRoute[] => {
    const fromNns = new Map<string, NnsRoute>();
    nnsRoutes.forEach((route) => {
        const key = nnsKey(route.destination, route.tableId, route.nextHopInterface);
        if (!fromNns.has(key)) fromNns.set(key, route);
    });
    return (response.routes ?? []).filter((route) => !isBookkeeping(route)).flatMap((route): NnsRoute[] => {
        const learnedFrom = route.protocol === 'bgp' ? routeLearnedFrom(route, bgp) : undefined;
        const hops = route.nextHops?.length ? route.nextHops : [{ gateway: route.gateway, device: route.device, weight: undefined }];
        return hops.map((hop) => {
            const nns = fromNns.get(nnsKey(route.destination, route.tableId, hop.device));
            return {
                destination: route.destination,
                ...(hop.gateway ? { nextHopAddress: hop.gateway } : {}),
                ...(hop.device ? { nextHopInterface: hop.device } : {}),
                metric: route.metric,
                tableId: route.tableId,
                ...(route.vrf ? { vrfName: route.vrf } : {}),
                ...(route.source ? { source: route.source } : {}),
                ...(nns?.mtu !== undefined ? { mtu: nns.mtu } : {}),
                ...(hop.weight ?? nns?.weight) !== undefined ? { weight: hop.weight ?? nns?.weight } : {},
                protocol: route.protocol,
                ...(route.type && route.type !== 'unicast' ? { routeType: route.type } : {}),
                ...(learnedFrom ? { learnedFrom } : {}),
            };
        });
    });
};

export interface NodeRoutingAnswers {
    hostRoutes?: HostRoutesResponse;
    hostRoutesError?: string;
    bgp?: FrrBgpResponse;
    bgpError?: string;
}

/** The two answers (or failures) as the views read them. */
export const nodeRoutingRuntime = (answers: NodeRoutingAnswers, nnsRoutes: NnsRoute[] = []): NodeRoutingRuntime => {
    const bgpLive = answers.bgp && isLiveNodeRead(answers.bgp) && answers.bgp.available ? answers.bgp : undefined;
    const routesLive = answers.hostRoutes && isLiveNodeRead(answers.hostRoutes) ? answers.hostRoutes : undefined;
    return {
        ...(routesLive
            ? { routes: hostRoutesAsRows(routesLive, bgpLive, nnsRoutes), routesGeneratedAt: routesLive.metadata?.generatedAt }
            : {}),
        ...(answers.hostRoutesError
            ? { routesProblem: answers.hostRoutesError }
            : answers.hostRoutes && !routesLive ? { routesProblem: NOT_LIVE_PROBLEM } : {}),
        ...(bgpLive ? { bgp: bgpLive } : {}),
        ...(answers.bgpError
            ? { bgpProblem: answers.bgpError }
            : answers.bgp && !isLiveNodeRead(answers.bgp) ? { bgpProblem: NOT_LIVE_PROBLEM } : {}),
    };
};

/** A session's peers in one VRF, by address: the unicast families first, as the drawer counts those. */
export const bgpPeerRuntimes = (vrf: BgpVrfRuntime | undefined, address: string): BgpPeerRuntime[] =>
    (vrf?.peers ?? []).filter((peer) => peer.address === address);

/** "3d 4h", "1h 23m", "5m", "42s". */
export const formatUptime = (ms: number): string => {
    const seconds = Math.floor(ms / 1000);
    const days = Math.floor(seconds / 86400);
    const hours = Math.floor((seconds % 86400) / 3600);
    const minutes = Math.floor((seconds % 3600) / 60);
    if (days > 0) return `${days}d ${hours}h`;
    if (hours > 0) return `${hours}h ${minutes}m`;
    if (minutes > 0) return `${minutes}m`;
    return `${seconds}s`;
};

/** A route FRR learned rather than originated: its best path has an AS path or a neighbour. */
export const isLearnedBgpRoute = (route: BgpRouteRuntime): boolean => {
    const path = bestPath(route);
    return Boolean(path) && (Boolean(path?.asPath) || Boolean(path?.peer));
};

export const bestBgpPath = bestPath;
