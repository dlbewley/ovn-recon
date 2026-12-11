import type {
    BGPSessionState,
    ClusterUserDefinedNetwork,
    FRRConfiguration,
    FrrRouter,
    NetworkAttachmentDefinition,
    RouteAdvertisements,
    UserDefinedNetwork,
} from '../types';
import { subnetCidrs } from '../topology/subnets';
import type { Source, SourceStatus } from './cnoConfigModel';
import { parsePrefix, prefixContains } from './ipPrefix';
import { routeAdvertisementSelectsCudn } from './nodeVisualizationSelectors';

/**
 * BGP as FRR-K8s publishes it, tied to a VRF on a node (ovn-recon-az0.2). Pure: the
 * watches arrive as two sources (`useBgpSources`), each of which may be forbidden or
 * absent on its own, and everything here is a function of them and of what the views
 * already watch. The rules are written up in docs/tasks/FRR_K8S_READ_MODEL.md.
 *
 *   network -> RouteAdvertisements   the NADs' `k8s.ovn.org/route-advertisements`
 *                                    annotation (what OVN-Kubernetes resolved), else
 *                                    the RouteAdvertisements' networkSelectors
 *   VRF on a node -> advertised      a generated FRRConfiguration of that node has a
 *                                    router whose `imports[].vrf` or own `vrf` names it
 *   peers                            the neighbours of that router
 *   session                          the BGPSessionState with that node, that peer and
 *                                    the VRF of the router holding the neighbour
 *                                    (absent for the default VRF)
 *
 * Nothing here asks the collector: prefix counts and learned routes are ovn-recon-az0.4.
 */

export const FRR_NAMESPACE = 'openshift-frr-k8s';
/** On a NAD: a JSON list of names. On a generated FRRConfiguration: a label (the name) and an annotation (`<ra>/<source>/<node>`). */
export const ROUTE_ADVERTISEMENTS_KEY = 'k8s.ovn.org/route-advertisements';
const NETWORK_ID_KEY = 'k8s.ovn.org/network-id';
const HOSTNAME_LABEL = 'kubernetes.io/hostname';
const GENERATED_PREFIX = 'ovnk-generated-';
const ESTABLISHED = 'Established';
const VRF_NAME_LIMIT = 15;

export interface BgpSources {
    frrConfigurations: Source<FRRConfiguration[]>;
    bgpSessionStates: Source<BGPSessionState[]>;
}

/** No FRR-K8s on the cluster, or a view that does not watch it. */
export const NO_BGP_SOURCES: BgpSources = {
    frrConfigurations: { status: 'absent' },
    bgpSessionStates: { status: 'absent' },
};

export interface NetworkIdentity {
    kind: 'cudn' | 'udn';
    name: string;
    namespace?: string;
}

export interface BgpNetworkInputs {
    cudns: ClusterUserDefinedNetwork[];
    udns: UserDefinedNetwork[];
    nads: NetworkAttachmentDefinition[];
    routeAdvertisements: RouteAdvertisements[];
}

/** The NADs a CUDN or UDN generated, by owner reference. */
export const nadsOfNetwork = (
    network: NetworkIdentity, nads: NetworkAttachmentDefinition[],
): NetworkAttachmentDefinition[] => {
    const ownerKind = network.kind === 'cudn' ? 'ClusterUserDefinedNetwork' : 'UserDefinedNetwork';
    return nads.filter((nad) =>
        (network.kind === 'cudn' || nad.metadata?.namespace === network.namespace)
        && (nad.metadata?.ownerReferences ?? []).some((owner) => owner.kind === ownerKind && owner.name === network.name));
};

const annotatedNames = (nad: NetworkAttachmentDefinition): string[] => {
    const raw = nad.metadata?.annotations?.[ROUTE_ADVERTISEMENTS_KEY];
    if (!raw) return [];
    try {
        const parsed: unknown = JSON.parse(raw);
        return Array.isArray(parsed) ? parsed.filter((name): name is string => typeof name === 'string' && name !== '') : [];
    } catch {
        return [];
    }
};

/** Whether a RouteAdvertisements says it was accepted; undefined when it reports nothing. */
export const routeAdvertisementAccepted = (ra: RouteAdvertisements | undefined): boolean | undefined => {
    const condition = ra?.status?.conditions?.find((entry) => entry?.type === 'Accepted');
    if (condition?.status) return condition.status === 'True';
    return ra?.status?.status ? ra.status.status === 'Accepted' : undefined;
};

/**
 * How a RouteAdvertisements was tied to a network:
 *   nad-annotation     a NAD of the network lists it; OVN-Kubernetes resolved that. Declared.
 *   network-selector   its networkSelectors match the CUDN's labels; the browser evaluated them.
 *   frr-label          a generated FRRConfiguration naming the VRF carries its name as a label.
 */
export type AdvertisementBasis = 'nad-annotation' | 'network-selector' | 'frr-label';

export interface AdvertisementRef {
    name: string;
    /** The object, when the RouteAdvertisements watch holds it. */
    resource?: RouteAdvertisements;
    accepted?: boolean;
    basis: AdvertisementBasis;
    /** The NAD whose annotation named it. */
    nad?: { namespace: string; name: string };
}

/**
 * "(Accepted; advertises PodNetwork, EgressIP)": the RouteAdvertisements' own status and
 * its spec.advertisements, as written. What each type puts on the wire is not restated here.
 */
export const advertisementDetail = (
    entry: Pick<AdvertisementRef, 'accepted' | 'resource'>,
): { detail?: string } => {
    const types = entry.resource?.spec?.advertisements ?? [];
    const parts = [
        entry.accepted === undefined ? '' : entry.accepted ? 'Accepted' : 'Not accepted',
        types.length > 0 ? `advertises ${types.join(', ')}` : '',
    ].filter(Boolean);
    return parts.length > 0 ? { detail: `(${parts.join('; ')})` } : {};
};

/** The RouteAdvertisements that advertise a network: the NAD annotation, else the selectors. */
export const routeAdvertisementsForNetwork = (
    network: NetworkIdentity, inputs: BgpNetworkInputs,
): AdvertisementRef[] => {
    const byName = new Map<string, AdvertisementRef>();
    const find = (name: string) => inputs.routeAdvertisements.find((ra) => ra.metadata?.name === name);
    nadsOfNetwork(network, inputs.nads).forEach((nad) => {
        annotatedNames(nad).forEach((name) => {
            if (byName.has(name)) return;
            const resource = find(name);
            byName.set(name, {
                name, resource, accepted: routeAdvertisementAccepted(resource), basis: 'nad-annotation',
                nad: { namespace: nad.metadata?.namespace || '', name: nad.metadata?.name || '' },
            });
        });
    });
    if (byName.size === 0 && network.kind === 'cudn') {
        const cudn = inputs.cudns.find((entry) => entry.metadata?.name === network.name);
        if (cudn) {
            inputs.routeAdvertisements.filter((ra) => routeAdvertisementSelectsCudn(ra, cudn)).forEach((ra) => {
                const name = ra.metadata?.name || '';
                if (name) byName.set(name, { name, resource: ra, accepted: routeAdvertisementAccepted(ra), basis: 'network-selector' });
            });
        }
    }
    return [...byName.values()].sort((a, b) => a.name.localeCompare(b.name));
};

/** A network's subnets, for narrowing a shared router's prefixes to one network. */
export const networkSubnets = (network: NetworkIdentity, inputs: Pick<BgpNetworkInputs, 'cudns' | 'udns'>): string[] => {
    if (network.kind === 'cudn') {
        const spec = inputs.cudns.find((entry) => entry.metadata?.name === network.name)?.spec?.network;
        return subnetCidrs(spec?.topology === 'Layer3' ? spec.layer3?.subnets : spec?.layer2?.subnets);
    }
    const spec = inputs.udns.find((entry) =>
        entry.metadata?.name === network.name && entry.metadata?.namespace === network.namespace)?.spec;
    return subnetCidrs(spec?.topology === 'Layer3' ? spec.layer3?.subnets : spec?.layer2?.subnets);
};

/**
 * A network carried over EVPN (ovn-recon-az0.7): `transport: EVPN`, or an `evpn` block.
 * Its generated FRRConfiguration names no VRF, so it is tied to the network through
 * its RouteAdvertisements label instead (see vrfBgp).
 */
export const isEvpnNetwork = (network: NetworkIdentity, inputs: Pick<BgpNetworkInputs, 'cudns' | 'udns'>): boolean => {
    const resource = network.kind === 'cudn'
        ? inputs.cudns.find((entry) => entry.metadata?.name === network.name)
        : inputs.udns.find((entry) => entry.metadata?.name === network.name && entry.metadata?.namespace === network.namespace);
    const spec = (network.kind === 'cudn'
        ? (resource as ClusterUserDefinedNetwork | undefined)?.spec?.network
        : resource?.spec) as { transport?: string; evpn?: unknown } | undefined;
    return (spec?.transport || '').toLowerCase() === 'evpn' || Boolean(spec?.evpn);
};

/**
 * The VRF names a Primary network may have on a node, without a NodeNetworkState to
 * read: its status.vrfName, `mp<ID>-udn-vrf` for each network ID its NADs carry, and
 * its own name where that fits in an interface name.
 */
export const vrfNamesOfNetwork = (network: NetworkIdentity, inputs: BgpNetworkInputs): string[] => {
    const names = new Set<string>();
    const resource = network.kind === 'cudn'
        ? inputs.cudns.find((entry) => entry.metadata?.name === network.name)
        : inputs.udns.find((entry) => entry.metadata?.name === network.name && entry.metadata?.namespace === network.namespace);
    const published = (resource?.status as { vrfName?: string } | undefined)?.vrfName;
    if (published) names.add(published);
    nadsOfNetwork(network, inputs.nads).forEach((nad) => {
        const id = nad.metadata?.annotations?.[NETWORK_ID_KEY];
        if (id && /^\d+$/.test(id.trim())) names.add(`mp${id.trim()}-udn-vrf`);
    });
    if (network.kind === 'cudn' && network.name.length <= VRF_NAME_LIMIT) names.add(network.name);
    return [...names];
};

// --- FRRConfiguration ------------------------------------------------------------

/** One OVN-Kubernetes wrote for a RouteAdvertisements, as opposed to the user's own. */
export const isGeneratedFrrConfiguration = (config: FRRConfiguration): boolean =>
    Boolean(config.metadata?.labels?.[ROUTE_ADVERTISEMENTS_KEY])
    || (config.metadata?.name || '').startsWith(GENERATED_PREFIX);

/** The node a generated FRRConfiguration is for. */
export const frrConfigurationNode = (config: FRRConfiguration): string | undefined =>
    config.spec?.nodeSelector?.matchLabels?.[HOSTNAME_LABEL];

/** What a generated FRRConfiguration says it was made from: `<ra>/<source FRRConfiguration>/<node>`. */
export const generatedFrom = (config: FRRConfiguration): { routeAdvertisement?: string; source?: string } => {
    const [ra, source] = (config.metadata?.annotations?.[ROUTE_ADVERTISEMENTS_KEY] || '').split('/');
    return {
        routeAdvertisement: config.metadata?.labels?.[ROUTE_ADVERTISEMENTS_KEY] || ra || undefined,
        source: source || undefined,
    };
};

const routersOf = (config: FRRConfiguration): FrrRouter[] => config.spec?.bgp?.routers ?? [];

const routerNamesVrf = (router: FrrRouter, vrfName: string): boolean =>
    router.vrf === vrfName || (router.imports ?? []).some((entry) => entry?.vrf === vrfName);

// --- A VRF on a node ---------------------------------------------------------------

export interface BgpPeer {
    address: string;
    asn?: number;
    /** Prefixes this router is configured to advertise to the peer for the VRF. */
    prefixes: string[];
    /** The VRF the session runs in; undefined is the default VRF. */
    sessionVrf?: string;
    /** The BGPSessionState, when the sessions are visible and one exists. */
    session?: BGPSessionState;
    bgpStatus?: string;
    /** Absent when the neighbour has no BFD profile (`N/A`). */
    bfdStatus?: string;
    /** The generated FRRConfiguration naming the neighbour. */
    config: string;
}

/**
 *   established     every peer's session is Established
 *   down            a peer's session is in another state, or its BFD is down
 *   unknown         a peer has no BGPSessionState, though sessions are visible
 *   not-configured  FRRConfigurations are visible and none for this node names the VRF
 *   not-visible     the FRRConfigurations or the sessions could not be read
 */
export type BgpHealth = 'established' | 'down' | 'unknown' | 'not-configured' | 'not-visible';

export interface VrfBgp {
    vrfName: string;
    node: string;
    network?: NetworkIdentity;
    routeAdvertisements: AdvertisementRef[];
    configurations: SourceStatus;
    sessions: SourceStatus;
    /** The node's generated FRRConfigurations that name the VRF. */
    generated: { name: string; namespace: string; routeAdvertisement?: string; source?: string }[];
    /** A generated FRRConfiguration of this node names the VRF. */
    advertised: boolean;
    localAsn?: number;
    /** Every session runs in another VRF than this one: its routes are leaked there. */
    leaked: boolean;
    /**
     * The network is carried over EVPN and the node's configuration was tied to it by
     * its RouteAdvertisements label alone: no router names the VRF, the session is on
     * the default-VRF router, and reachability travels as EVPN routes, not IP prefixes.
     */
    evpn: boolean;
    /** The union of the peers' prefixes. */
    prefixes: string[];
    /**
     * What an EVPN network's default-VRF router originates: underlay prefixes (the
     * VTEP's address), not the network's own. Empty unless `evpn`.
     */
    underlayPrefixes: string[];
    peers: BgpPeer[];
    health: BgpHealth;
    /** The node's frr-k8s pod: the owner of its BGPSessionStates. */
    frrPod?: { namespace: string; name: string };
}

export interface VrfBgpQuery {
    vrfName: string;
    node: string;
    /** The Primary network the VRF serves, when one was matched. */
    network?: NetworkIdentity;
}

const VRF_LABEL = 'frrk8s.metallb.io/vrf';

/** The session's VRF, '' for the default: status.vrf, else the label FRR-K8s writes beside it. */
const sessionVrfOf = (session: BGPSessionState): string =>
    session.status?.vrf || session.metadata?.labels?.[VRF_LABEL] || '';

const narrowToSubnets = (prefixes: string[], subnets: string[]): string[] => {
    const parsedSubnets = subnets.map(parsePrefix).filter((subnet): subnet is NonNullable<typeof subnet> => subnet !== null);
    if (parsedSubnets.length === 0) return prefixes;
    const inside = prefixes.filter((prefix) => {
        const parsed = parsePrefix(prefix);
        return parsed !== null
            && parsedSubnets.some((subnet) => prefixContains(subnet, parsed) || prefixContains(parsed, subnet));
    });
    // A router that advertises nothing inside the network's subnets is not one this
    // model understands; show what it is configured with rather than nothing.
    return inside.length > 0 ? inside : prefixes;
};

const peerPrefixes = (router: FrrRouter, allowed: { mode?: string; prefixes?: string[] } | undefined): string[] => {
    const originated = router.prefixes ?? [];
    if (!allowed || allowed.mode === 'all') return originated;
    const filter = new Set(allowed.prefixes ?? []);
    return originated.filter((prefix) => filter.has(prefix));
};

const frrPodOf = (sessions: BGPSessionState[], node: string): VrfBgp['frrPod'] => {
    for (const session of sessions) {
        if (session.status?.node !== node) continue;
        const owner = (session.metadata?.ownerReferences ?? []).find((reference) => reference.kind === 'Pod');
        if (owner?.name) return { namespace: session.metadata?.namespace || FRR_NAMESPACE, name: owner.name };
    }
    return undefined;
};

const healthOf = (configurations: SourceStatus, sessions: SourceStatus, advertised: boolean, peers: BgpPeer[]): BgpHealth => {
    if (configurations !== 'ok') return 'not-visible';
    if (!advertised) return 'not-configured';
    if (sessions !== 'ok') return 'not-visible';
    if (peers.some((peer) => peer.session && (peer.bgpStatus !== ESTABLISHED || peer.bfdStatus === 'down'))) return 'down';
    if (peers.length === 0 || peers.some((peer) => !peer.session)) return 'unknown';
    return 'established';
};

/**
 * BGP for one VRF on one node, or undefined when nothing ties the VRF to BGP: no
 * RouteAdvertisements advertises its network and no generated FRRConfiguration names it.
 */
export const vrfBgp = (
    { vrfName, node, network }: VrfBgpQuery, inputs: BgpNetworkInputs, sources: BgpSources = NO_BGP_SOURCES,
): VrfBgp | undefined => {
    const configurations = sources.frrConfigurations.status;
    const sessions = sources.bgpSessionStates.status;
    const sessionList = sessions === 'ok' ? sources.bgpSessionStates.data ?? [] : [];
    const routeAdvertisements = network ? routeAdvertisementsForNetwork(network, inputs) : [];
    // An EVPN network's configuration names no VRF: its routers are the default-VRF
    // ones, and what says it is this network's is the RouteAdvertisements it was
    // generated for. Only for EVPN: in the unicast shapes one RouteAdvertisements can
    // cover several networks, and the label alone would not say which VRF.
    const evpnNetwork = Boolean(network && isEvpnNetwork(network, inputs));
    const advertisedBy = new Set(routeAdvertisements.map((entry) => entry.name));
    const namesVrf = (config: FRRConfiguration) => routersOf(config).some((router) => routerNamesVrf(router, vrfName));
    const evpnOnly = (config: FRRConfiguration) => evpnNetwork && !namesVrf(config)
        && advertisedBy.has(generatedFrom(config).routeAdvertisement || '');
    const configs = (configurations === 'ok' ? sources.frrConfigurations.data ?? [] : [])
        .filter((config) => isGeneratedFrrConfiguration(config) && frrConfigurationNode(config) === node
            && (namesVrf(config) || evpnOnly(config)))
        .sort((a, b) => (a.metadata?.name || '').localeCompare(b.metadata?.name || ''));
    const viaEvpn = configs.length > 0 && configs.every(evpnOnly);
    configs.forEach((config) => {
        const name = generatedFrom(config).routeAdvertisement;
        if (!name || routeAdvertisements.some((entry) => entry.name === name)) return;
        const resource = inputs.routeAdvertisements.find((ra) => ra.metadata?.name === name);
        routeAdvertisements.push({ name, resource, accepted: routeAdvertisementAccepted(resource), basis: 'frr-label' });
    });
    if (routeAdvertisements.length === 0 && configs.length === 0) return undefined;

    const subnets = network ? networkSubnets(network, inputs) : [];
    const peers: BgpPeer[] = [];
    let localAsn: number | undefined;
    const underlayPrefixes = new Set<string>();
    configs.forEach((config) => {
        const underlay = evpnOnly(config);
        const routers = underlay
            ? routersOf(config).filter((router) => !router.vrf)
            : routersOf(config).filter((router) => routerNamesVrf(router, vrfName));
        routers.forEach((router) => {
            if (localAsn === undefined && typeof router.asn === 'number') localAsn = router.asn;
            if (underlay) (router.prefixes ?? []).forEach((prefix) => underlayPrefixes.add(prefix));
            (router.neighbors ?? []).forEach((neighbor) => {
                const address = neighbor.address;
                if (!address) return;
                const sessionVrf = router.vrf || undefined;
                if (peers.some((peer) => peer.address === address && peer.sessionVrf === sessionVrf)) return;
                const session = sessionList.find((entry) =>
                    entry.status?.node === node && entry.status?.peer === address && sessionVrfOf(entry) === (sessionVrf || ''));
                const bfd = session?.status?.bfdStatus;
                peers.push({
                    address,
                    asn: neighbor.asn,
                    // An EVPN router's prefixes are the underlay's, never the network's.
                    prefixes: underlay ? [] : narrowToSubnets(peerPrefixes(router, neighbor.toAdvertise?.allowed), subnets),
                    sessionVrf,
                    session,
                    bgpStatus: session?.status?.bgpStatus,
                    bfdStatus: bfd && bfd !== 'N/A' ? bfd : undefined,
                    config: config.metadata?.name || '',
                });
            });
        });
    });

    const advertised = configs.length > 0;
    return {
        vrfName,
        node,
        network,
        routeAdvertisements,
        configurations,
        sessions,
        generated: configs.map((config) => ({
            name: config.metadata?.name || '',
            namespace: config.metadata?.namespace || FRR_NAMESPACE,
            ...generatedFrom(config),
        })),
        advertised,
        localAsn,
        leaked: !viaEvpn && peers.length > 0 && peers.every((peer) => peer.sessionVrf !== vrfName),
        evpn: viaEvpn,
        underlayPrefixes: [...underlayPrefixes].sort(),
        prefixes: [...new Set(peers.flatMap((peer) => peer.prefixes))],
        peers,
        health: healthOf(configurations, sessions, advertised, peers),
        frrPod: frrPodOf(sessionList, node),
    };
};

/** Whether the node's FRR is asked to advertise the VRF, with what little can be said when FRR-K8s is not visible. */
export const BGP_HEALTH_TEXT: Record<BgpHealth, string> = {
    established: 'Advertised over BGP; every session is Established',
    down: 'Advertised over BGP; a session is not Established',
    unknown: 'Advertised over BGP; a peer reports no session state',
    'not-configured': 'Selected by a RouteAdvertisements; no FRRConfiguration generated for this node names the VRF',
    'not-visible': 'Selected by a RouteAdvertisements; BGP session state is not visible',
};

/** The badge's and the drawer's one line for a VRF: its health, or what is known without the sessions. */
export const bgpHealthText = (bgp: Pick<VrfBgp, 'health' | 'advertised'>): string =>
    (bgp.health === 'not-visible' && bgp.advertised
        ? 'Advertised over BGP; session state is not visible'
        : BGP_HEALTH_TEXT[bgp.health]);

/** Why a source gave nothing, in words for the drawer. */
export const describeSource = (kind: string, status: SourceStatus): string | undefined => {
    switch (status) {
        case 'forbidden': return `You may not read ${kind} in ${FRR_NAMESPACE}.`;
        case 'absent': return `This cluster does not serve ${kind}.`;
        case 'error': return `${kind} could not be read.`;
        case 'loading': return `${kind} is still loading.`;
        default: return undefined;
    }
};

// --- A network across the cluster --------------------------------------------------

export interface NetworkBgpSummary {
    routeAdvertisements: AdvertisementRef[];
    configurations: SourceStatus;
    sessions: SourceStatus;
    /** Distinct peers across the nodes. */
    peers: { address: string; asn?: number }[];
    /** Nodes whose generated FRRConfiguration names one of the network's VRFs. */
    nodes: string[];
    /** Those of them where every session is Established. */
    established: string[];
    /** One sentence for the network scope. */
    text: string;
}

const list = (items: string[]): string =>
    (items.length <= 1 ? items.join('') : `${items.slice(0, -1).join(', ')} and ${items[items.length - 1]}`);

/**
 * The network scope's one line: advertised by which RouteAdvertisements to which
 * peers, and on how many of the nodes configured for it every session is Established.
 * Undefined for a network no RouteAdvertisements advertises.
 */
export const networkBgpSummary = (
    network: NetworkIdentity, inputs: BgpNetworkInputs, sources: BgpSources = NO_BGP_SOURCES,
): NetworkBgpSummary | undefined => {
    const routeAdvertisements = routeAdvertisementsForNetwork(network, inputs);
    if (routeAdvertisements.length === 0) return undefined;
    const configurations = sources.frrConfigurations.status;
    const sessions = sources.bgpSessionStates.status;
    const vrfNames = vrfNamesOfNetwork(network, inputs);
    const evpnNetwork = isEvpnNetwork(network, inputs);
    const advertisedBy = new Set(routeAdvertisements.map((entry) => entry.name));

    const perNode = new Map<string, VrfBgp>();
    if (configurations === 'ok') {
        (sources.frrConfigurations.data ?? []).forEach((config) => {
            const node = frrConfigurationNode(config);
            if (!node || perNode.has(node) || !isGeneratedFrrConfiguration(config)) return;
            // An EVPN network's configuration names no VRF; vrfBgp ties it by its label.
            const vrfName = vrfNames.find((name) => routersOf(config).some((router) => routerNamesVrf(router, name)))
                ?? (evpnNetwork && advertisedBy.has(generatedFrom(config).routeAdvertisement || '')
                    ? vrfNames[0] ?? network.name
                    : undefined);
            if (!vrfName) return;
            const bgp = vrfBgp({ vrfName, node, network }, inputs, sources);
            if (bgp?.advertised) perNode.set(node, bgp);
        });
    }
    const nodes = [...perNode.keys()].sort();
    const established = nodes.filter((node) => perNode.get(node)?.health === 'established');
    const peers: NetworkBgpSummary['peers'] = [];
    perNode.forEach((bgp) => bgp.peers.forEach((peer) => {
        if (!peers.some((known) => known.address === peer.address && known.asn === peer.asn)) {
            peers.push({ address: peer.address, asn: peer.asn });
        }
    }));
    peers.sort((a, b) => a.address.localeCompare(b.address));

    const by = `Advertised ${evpnNetwork ? 'over EVPN ' : ''}by RouteAdvertisements ${list(routeAdvertisements.map((entry) => entry.name))}`;
    const to = peers.length > 0
        ? ` to ${peers.length === 1 ? 'peer' : 'peers'} ${list(peers.map((peer) => (peer.asn ? `${peer.address} (AS ${peer.asn})` : peer.address)))}`
        : '';
    const count = (n: number) => `${n} ${n === 1 ? 'node' : 'nodes'}`;
    let text: string;
    if (configurations !== 'ok') {
        text = `${by}; BGP configuration and session state are not visible.`;
    } else if (nodes.length === 0) {
        text = `${by}; no node has a generated FRRConfiguration for it.`;
    } else if (sessions !== 'ok') {
        text = `${by}${to} from ${count(nodes.length)}; session state is not visible.`;
    } else {
        text = `${by}${to}: ${established.length} of ${count(nodes.length)} established.`;
    }
    return { routeAdvertisements, configurations, sessions, peers, nodes, established, text };
};
