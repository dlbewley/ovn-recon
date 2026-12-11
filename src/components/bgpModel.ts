import type {
    BGPSessionState,
    ClusterUserDefinedNetwork,
    FRRConfiguration,
    FrrNeighbor,
    FrrRouter,
    Interface,
    NetworkAttachmentDefinition,
    RouteAdvertisements,
    UserDefinedNetwork,
} from '../types';
import { subnetCidrs } from '../topology/subnets';
import type { Source, SourceStatus } from './cnoConfigModel';
import { networkCidr, parsePrefix, prefixContains } from './ipPrefix';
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
 *   EgressIP prefixes                a host prefix the router originates for a
 *                                    RouteAdvertisements that advertises EgressIP,
 *                                    inside a subnet of a host interface of the node
 *                                    (ovn-recon-az0.9)
 *
 * Nothing here asks the collector: prefix counts and learned routes are ovn-recon-az0.4.
 */

export const FRR_NAMESPACE = 'openshift-frr-k8s';
/** On a NAD: a JSON list of names. On a generated FRRConfiguration: a label (the name) and an annotation (`<ra>/<source>/<node>`). */
export const ROUTE_ADVERTISEMENTS_KEY = 'k8s.ovn.org/route-advertisements';
const NETWORK_ID_KEY = 'k8s.ovn.org/network-id';
const EGRESS_IP = 'EgressIP';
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
    const target = entry.resource?.spec?.targetVRF;
    const parts = [
        entry.accepted === undefined ? '' : entry.accepted ? 'Accepted' : 'Not accepted',
        types.length > 0 ? `advertises ${types.join(', ')}` : '',
        // As written; what it means is the Session VRF row's to say.
        entry.resource ? (target ? `targetVRF ${target}` : 'targetVRF not set') : '',
    ].filter(Boolean);
    return parts.length > 0 ? { detail: `(${parts.join('; ')})` } : {};
};

/**
 * The networks a RouteAdvertisements advertises, as `routeAdvertisementsForNetwork`
 * reads each CUDN and UDN (`name`, or `namespace/name` for a UDN), plus "the default
 * network" when it selects it.
 */
export const networksOfRouteAdvertisement = (name: string, inputs: BgpNetworkInputs): string[] => {
    const covers = (network: NetworkIdentity) =>
        routeAdvertisementsForNetwork(network, inputs).some((entry) => entry.name === name);
    const networks = [
        ...inputs.cudns.map((cudn): NetworkIdentity => ({ kind: 'cudn', name: cudn.metadata?.name || '' })),
        ...inputs.udns.map((udn): NetworkIdentity => ({
            kind: 'udn', name: udn.metadata?.name || '', namespace: udn.metadata?.namespace,
        })),
    ].filter((network) => network.name && covers(network))
        .map((network) => (network.kind === 'udn' ? `${network.namespace}/${network.name}` : network.name));
    const ra = inputs.routeAdvertisements.find((entry) => entry.metadata?.name === name);
    if ((ra?.spec?.networkSelectors ?? []).some((selector) => selector?.networkSelectionType === 'DefaultNetwork')) {
        networks.push('the default network');
    }
    return networks.sort();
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

// --- Host addresses ----------------------------------------------------------------

/** A subnet a host interface of the node holds an address in. */
export interface HostSubnet {
    /** In CIDR form: `192.0.2.0/24`. */
    cidr: string;
    interface: string;
}

const LINK_LOCAL = ['169.254.0.0/16', 'fe80::/10'].map((cidr) => parsePrefix(cidr)!);

/**
 * The subnets of the node's host interfaces, from its NodeNetworkState: where an
 * EgressIP (or any other address of the host) can live. Loopback, VRFs and what is
 * enslaved to them, OVN's management ports (`ovn-k8s-mp*`, which hold pod subnets)
 * and link-local addresses (the masquerade subnet among them) are left out.
 */
export const hostSubnetsOf = (interfaces: Interface[]): HostSubnet[] => {
    const vrfs = new Set(interfaces.filter((iface) => iface.type === 'vrf').map((iface) => iface.name));
    const subnets: HostSubnet[] = [];
    interfaces.forEach((iface) => {
        if (!iface?.name || iface.type === 'loopback' || iface.type === 'vrf' || iface.name.startsWith('ovn-k8s-mp')) return;
        if (vrfs.has(iface.controller || '') || vrfs.has(iface.master || '')) return;
        const ipv6 = (iface as { ipv6?: { address?: { ip?: string; 'prefix-length'?: number }[] } }).ipv6;
        [...(iface.ipv4?.address ?? []), ...(ipv6?.address ?? [])].forEach((entry) => {
            if (!entry?.ip || entry['prefix-length'] === undefined) return;
            const parsed = parsePrefix(`${entry.ip}/${entry['prefix-length']}`);
            if (!parsed || LINK_LOCAL.some((range) => prefixContains(range, parsed))) return;
            const cidr = networkCidr(parsed);
            if (!subnets.some((known) => known.cidr === cidr && known.interface === iface.name)) {
                subnets.push({ cidr, interface: iface.name });
            }
        });
    });
    return subnets;
};

/** The host interface whose subnet holds a host prefix (/32 or /128); undefined for anything wider. */
const hostInterfaceFor = (prefix: string, hostSubnets: HostSubnet[]): string | undefined => {
    const parsed = parsePrefix(prefix);
    if (!parsed || parsed.length !== (parsed.family === 4 ? 32 : 128)) return undefined;
    return hostSubnets.find((subnet) => {
        const outer = parsePrefix(subnet.cidr);
        return outer !== null && prefixContains(outer, parsed);
    })?.interface;
};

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
    /** EgressIP prefixes it is configured to advertise to the peer (see VrfBgp.egressIps). */
    egressIpPrefixes: string[];
    /** The VRF the session runs in; undefined is the default VRF. */
    sessionVrf?: string;
    /** The BGPSessionState, when the sessions are visible and one exists. */
    session?: BGPSessionState;
    bgpStatus?: string;
    /** Absent when the neighbour has no BFD profile (`N/A`). */
    bfdStatus?: string;
    /** The generated FRRConfiguration naming the neighbour. */
    config: string;
    /**
     * What the neighbour may teach this router (its toReceive.allowed): `all`, the
     * prefixes of a filter, or `none` when nothing is allowed, FRR-K8s' default.
     */
    accepts: { mode: 'all' | 'filtered' | 'none'; prefixes: string[] };
}

/** A neighbour's toReceive.allowed as BgpPeer.accepts; a filter entry keeps its ge and le. */
const acceptsOf = (neighbor: FrrNeighbor): BgpPeer['accepts'] => {
    const allowed = neighbor.toReceive?.allowed;
    if ((allowed?.mode || '').toLowerCase() === 'all') return { mode: 'all', prefixes: [] };
    const prefixes = (allowed?.prefixes ?? []).filter((entry) => entry?.prefix).map((entry) => {
        const bounds = [entry.ge !== undefined ? `ge ${entry.ge}` : '', entry.le !== undefined ? `le ${entry.le}` : ''].filter(Boolean);
        return `${entry.prefix}${bounds.length ? ` (${bounds.join(', ')})` : ''}`;
    });
    return prefixes.length > 0 ? { mode: 'filtered', prefixes } : { mode: 'none', prefixes: [] };
};

/**
 *   established     every peer's session is Established
 *   down            a peer's session is in another state, or its BFD is down
 *   unknown         a peer has no BGPSessionState, though sessions are visible
 *   not-configured  FRRConfigurations are visible and none for this node names the VRF
 *   not-visible     the FRRConfigurations or the sessions could not be read
 */
/** An EgressIP a router naming the VRF originates (ovn-recon-az0.9). */
export interface EgressIpPrefix {
    /** As configured: `192.0.2.230/32`. */
    prefix: string;
    /** The host interface of the node whose subnet holds the address. */
    interface: string;
    /** The RouteAdvertisements the originating configuration was generated for. */
    routeAdvertisement: string;
    /**
     * Other networks that RouteAdvertisements also advertises. When any, the generated
     * configuration's EgressIPs could be any of theirs: which network this one is for
     * cannot be told from the watched objects.
     */
    sharedWith: string[];
}

export type BgpHealth = 'established' | 'down' | 'unknown' | 'not-configured' | 'not-visible';

export interface VrfBgp {
    vrfName: string;
    node: string;
    network?: NetworkIdentity;
    routeAdvertisements: AdvertisementRef[];
    configurations: SourceStatus;
    sessions: SourceStatus;
    /** The node's generated FRRConfigurations that name the VRF. */
    generated: { name: string; namespace: string; routeAdvertisement?: string; source?: string; rawConfig?: string }[];
    /**
     * VRFs whose routes a router of this VRF imports (`default` in the leaked shape):
     * how what the peer teaches the session's VRF reaches this one.
     */
    importsInto: string[];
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
    /** The union of the peers' prefixes: the network's own. */
    prefixes: string[];
    /**
     * EgressIPs the router originates beside the network's own prefixes: host prefixes
     * inside a subnet of a host interface of this node, in a configuration generated for
     * a RouteAdvertisements that advertises EgressIP. Kept apart, as `underlayPrefixes`
     * is for EVPN. Empty for an EVPN VRF, and wherever the host subnets are not known.
     */
    egressIps: EgressIpPrefix[];
    /**
     * What an EVPN network's default-VRF router originates: underlay prefixes (the
     * VTEP's address), not the network's own. Empty unless `evpn`.
     */
    underlayPrefixes: string[];
    /**
     * The VNIs the raw section of an EVPN network's generated configuration declares
     * (parseRawEvpnVnis). Empty unless `evpn`, and when the raw section names none.
     */
    rawEvpn: RawEvpnVni[];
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
    /** The node's host interface subnets (hostSubnetsOf); without them no EgressIP is told apart. */
    hostSubnets?: HostSubnet[];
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

/** One `vni N` block of a raw `address-family l2vpn evpn` stanza. */
export interface RawEvpnVni {
    vni: number;
    importTargets: string[];
    exportTargets: string[];
}

/**
 * The VNIs a raw FRR configuration declares for EVPN (ovn-recon-az0.8): `vni N` and
 * the `route-target import|export|both X` lines under it, inside `address-family
 * l2vpn evpn`. Nothing else in the text is interpreted.
 */
export const parseRawEvpnVnis = (rawConfig: string | undefined): RawEvpnVni[] => {
    const vnis: RawEvpnVni[] = [];
    let inFamily = false;
    let current: RawEvpnVni | undefined;
    (rawConfig || '').split('\n').map((line) => line.trim()).forEach((line) => {
        if (/^address-family\s+l2vpn\s+evpn$/.test(line)) { inFamily = true; current = undefined; return; }
        if (line === 'exit-address-family') { inFamily = false; current = undefined; return; }
        if (!inFamily) return;
        if (line === 'exit-vni') { current = undefined; return; }
        const vni = /^vni\s+(\d+)$/.exec(line);
        if (vni) {
            current = { vni: Number(vni[1]), importTargets: [], exportTargets: [] };
            vnis.push(current);
            return;
        }
        const target = /^route-target\s+(import|export|both)\s+(\S+)$/.exec(line);
        if (target && current) {
            if (target[1] !== 'export') current.importTargets.push(target[2]);
            if (target[1] !== 'import') current.exportTargets.push(target[2]);
        }
    });
    return vnis;
};

/**
 * BGP for one VRF on one node, or undefined when nothing ties the VRF to BGP: no
 * RouteAdvertisements advertises its network and no generated FRRConfiguration names it.
 */
export const vrfBgp = (
    { vrfName, node, network, hostSubnets = [] }: VrfBgpQuery, inputs: BgpNetworkInputs, sources: BgpSources = NO_BGP_SOURCES,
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
    const parsedSubnets = subnets.map(parsePrefix).filter((subnet): subnet is NonNullable<typeof subnet> => subnet !== null);
    const insideNetwork = (prefix: string) => {
        const parsed = parsePrefix(prefix);
        return parsed !== null && parsedSubnets.some((subnet) => prefixContains(subnet, parsed));
    };
    const advertisesEgressIp = (name: string | undefined) => Boolean(name) && (inputs.routeAdvertisements
        .find((ra) => ra.metadata?.name === name)?.spec?.advertisements ?? []).includes(EGRESS_IP);
    const egressIps = new Map<string, EgressIpPrefix>();
    const networkLabel = network ? (network.kind === 'udn' ? `${network.namespace}/${network.name}` : network.name) : '';
    const peers: BgpPeer[] = [];
    let localAsn: number | undefined;
    const underlayPrefixes = new Set<string>();
    configs.forEach((config) => {
        const underlay = evpnOnly(config);
        const generatedFor = generatedFrom(config).routeAdvertisement;
        // A host prefix outside the network's subnets, from a configuration generated
        // for a RouteAdvertisements that advertises EgressIP, is an EgressIP: OVN-Kubernetes
        // adds those beside the pod subnet (ovn-recon-az0.9).
        const egressIpOf = (prefix: string): EgressIpPrefix | undefined => {
            if (underlay || !generatedFor || !advertisesEgressIp(generatedFor) || insideNetwork(prefix)) return undefined;
            const iface = hostInterfaceFor(prefix, hostSubnets);
            if (!iface) return undefined;
            return {
                prefix, interface: iface, routeAdvertisement: generatedFor,
                sharedWith: networksOfRouteAdvertisement(generatedFor, inputs).filter((name) => name !== networkLabel),
            };
        };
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
                const configured = underlay ? [] : peerPrefixes(router, neighbor.toAdvertise?.allowed);
                const egress = configured.map(egressIpOf).filter((entry): entry is EgressIpPrefix => Boolean(entry));
                egress.forEach((entry) => { if (!egressIps.has(entry.prefix)) egressIps.set(entry.prefix, entry); });
                const own = configured.filter((prefix) => !egress.some((entry) => entry.prefix === prefix));
                peers.push({
                    address,
                    asn: neighbor.asn,
                    // An EVPN router's prefixes are the underlay's, never the network's.
                    prefixes: narrowToSubnets(own, subnets),
                    egressIpPrefixes: egress.map((entry) => entry.prefix),
                    sessionVrf,
                    session,
                    bgpStatus: session?.status?.bgpStatus,
                    bfdStatus: bfd && bfd !== 'N/A' ? bfd : undefined,
                    config: config.metadata?.name || '',
                    accepts: acceptsOf(neighbor),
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
            ...(config.spec?.raw?.rawConfig ? { rawConfig: config.spec.raw.rawConfig } : {}),
        })),
        importsInto: [...new Set(configs.flatMap((config) => routersOf(config)
            .filter((router) => router.vrf === vrfName)
            .flatMap((router) => (router.imports ?? []).map((entry) => entry.vrf).filter((name): name is string => Boolean(name)))))],
        advertised,
        localAsn,
        leaked: !viaEvpn && peers.length > 0 && peers.every((peer) => peer.sessionVrf !== vrfName),
        evpn: viaEvpn,
        underlayPrefixes: [...underlayPrefixes].sort(),
        rawEvpn: configs.filter(evpnOnly).flatMap((config) => parseRawEvpnVnis(config.spec?.raw?.rawConfig)),
        prefixes: [...new Set(peers.flatMap((peer) => peer.prefixes))],
        egressIps: [...egressIps.values()],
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
