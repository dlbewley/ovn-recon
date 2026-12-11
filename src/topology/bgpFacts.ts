import {
    advertisementDetail, bgpHealthText, BgpPeer, describeSource, EgressIpPrefix, FRR_NAMESPACE, VrfBgp,
} from '../components/bgpModel';
import { networkCidr, parsePrefix } from '../components/ipPrefix';
import {
    bestBgpPath, bgpPeerRuntimes, bgpVrfRuntime, formatUptime, isLearnedBgpRoute, NodeRoutingRuntime,
} from '../components/nodeRouting';
import type { BgpPeerRuntime, BgpVrfRuntime, FrrBgpResponse } from '../types';
import { VrfEvpn, vtepPrefixNote } from './evpn';
import type { Fact, FactItem, ResourceRef } from './types';

/**
 * The VRF drawer's BGP section (ovn-recon-az0.2), as facts: what the node's FRR is
 * asked to advertise for this VRF, to whom, and whether the sessions are up. Drawn
 * only for a VRF that vrfBgpInContext ties to BGP; an unadvertised VRF gets nothing.
 *
 * The watched objects say what is configured and whether a session is up. What was
 * actually sent, anything learned, uptime and drops come from vtysh on the node's
 * frr-k8s pod, which the collector asks (ovn-recon-az0.4): where the context holds
 * that answer (`runtime`, ovn-recon-az0.3) each peer gains its counts, and the section
 * its Prefixes Sent and Routes Learned rows, all observed. Without it the section is
 * as it was, and ends with a link to that pod's terminal.
 */

export const BGP_SECTION = 'BGP';

const FRR_API = 'frrk8s.metallb.io/v1beta1';

const raRef = (name: string): ResourceRef => ({ apiVersion: 'k8s.ovn.org/v1', kind: 'RouteAdvertisements', name });

const frrConfigurationRef = (namespace: string, name: string): ResourceRef =>
    ({ apiVersion: FRR_API, kind: 'FRRConfiguration', namespace, name });

const peerText = (peer: BgpPeer, sessionsVisible: boolean): string => {
    const who = `${peer.address}${peer.asn ? ` (AS ${peer.asn})` : ''}`;
    if (!sessionsVisible) return `${who}: session state not visible`;
    if (!peer.session) return `${who}: no session reported`;
    return `${who}: ${peer.bgpStatus || 'state not reported'}${peer.bfdStatus ? `, BFD ${peer.bfdStatus}` : ''}`;
};

const canonical = (prefix: string): string => {
    const parsed = parsePrefix(prefix);
    return parsed ? networkCidr(parsed) : prefix;
};

const UNICAST: ReadonlySet<string> = new Set(['ipv4Unicast', 'ipv6Unicast']);

/** FRR's view of a configured peer: its unicast entries in the VRF the session runs in. */
const peerRuntimes = (peer: BgpPeer, frr: FrrBgpResponse | undefined): BgpPeerRuntime[] =>
    bgpPeerRuntimes(bgpVrfRuntime(frr, peer.sessionVrf), peer.address).filter((entry) => UNICAST.has(entry.addressFamily));

const sum = (values: (number | undefined)[]): number | undefined =>
    values.some((value) => value !== undefined)
        ? values.reduce<number>((total, value) => total + (value ?? 0), 0)
        : undefined;

/** "sent 1, received 1, up 1h 23m, dropped 0 times": what FRR counted for the session. */
export const peerRuntimeText = (entries: BgpPeerRuntime[]): string => {
    if (entries.length === 0) return '';
    const sent = sum(entries.map((entry) => entry.prefixesSent));
    const received = sum(entries.map((entry) => entry.prefixesReceived));
    const uptime = entries.find((entry) => entry.state === 'Established')?.uptimeMs;
    const dropped = Math.max(...entries.map((entry) => entry.connectionsDropped ?? -1));
    return [
        sent !== undefined ? `sent ${sent}` : '',
        received !== undefined ? `received ${received}` : '',
        uptime !== undefined ? `up ${formatUptime(uptime)}` : '',
        dropped >= 0 ? `dropped ${dropped} time${dropped === 1 ? '' : 's'}` : '',
    ].filter(Boolean).join(', ');
};

/**
 * Each configured prefix with the peers FRR says it sent it to. A prefix FRR sent to
 * no peer says so: configured and not sent is the gap this row exists to show.
 */
const sentTo = (bgp: VrfBgp, frr: FrrBgpResponse, prefix: string): string => {
    const wanted = canonical(prefix);
    const to = bgp.peers
        .filter((peer) => peerRuntimes(peer, frr)
            .some((entry) => entry.advertised.some((route) => canonical(route.prefix) === wanted)))
        .map((peer) => peer.address);
    return to.length > 0 ? `sent to ${to.join(', ')}` : 'not sent to any peer';
};

/** The network's prefixes, then its EgressIPs (ovn-recon-az0.9), each with where FRR sent it. */
const prefixesSentItems = (bgp: VrfBgp, frr: FrrBgpResponse): FactItem[] => [
    ...bgp.prefixes.map((prefix): FactItem => ({ text: prefix, detail: `(${sentTo(bgp, frr, prefix)})` })),
    ...bgp.egressIps.map((entry): FactItem => ({ text: entry.prefix, detail: `(EgressIP; ${sentTo(bgp, frr, entry.prefix)})` })),
];

/**
 * An EgressIP prefix: the host interface whose subnet holds it and, where the
 * RouteAdvertisements also advertises other networks, that its network cannot be told.
 */
const egressIpItem = (entry: EgressIpPrefix): FactItem => ({
    text: entry.prefix,
    detail: entry.sharedWith.length > 0
        ? `(on ${entry.interface}'s subnet; RouteAdvertisements ${entry.routeAdvertisement} also advertises `
            + `${entry.sharedWith.join(', ')}, so which network's EgressIP this is cannot be told)`
        : `(on ${entry.interface}'s subnet)`,
});

/** The routes in this VRF's BGP table that FRR learned rather than originated. */
const routesLearnedItems = (vrf: BgpVrfRuntime | undefined): FactItem[] =>
    (vrf?.routes ?? []).filter(isLearnedBgpRoute).map((route): FactItem => {
        const path = bestBgpPath(route);
        const from = path?.peer
            ? `from ${path.peer}`
            : path?.sourceVrf ? `imported from VRF ${path.sourceVrf}` : '';
        const asPath = path?.asPath ? `AS path ${path.asPath}` : '';
        const detail = [from, asPath].filter(Boolean).join(', ');
        return { text: route.prefix, ...(detail ? { detail: `(${detail})` } : {}) };
    });

export const vrfBgpFacts = (bgp: VrfBgp | undefined, runtime?: NodeRoutingRuntime, evpn?: VrfEvpn): Fact[] => {
    if (!bgp) return [];
    const frr = runtime?.bgp;
    const vrfRuntime = bgpVrfRuntime(frr, bgp.vrfName);
    const sessionsVisible = bgp.sessions === 'ok';
    const configurationsVisible = bgp.configurations === 'ok';
    const selectorOnly = bgp.routeAdvertisements.some((entry) => entry.basis === 'network-selector');
    const sessionVrfs = [...new Set(bgp.peers.map((peer) => peer.sessionVrf || 'default'))];
    const notVisible = [
        describeSource('FRRConfiguration', bgp.configurations),
        describeSource('BGPSessionState', bgp.sessions),
    ].filter((line): line is string => Boolean(line));

    const facts: Omit<Fact, 'section'>[] = [
        {
            label: 'Status',
            value: bgpHealthText(bgp),
            provenance: bgp.health === 'not-visible' || bgp.health === 'not-configured' ? 'declared' : 'observed',
            hint: 'From the node\'s generated FRRConfiguration (what FRR is asked to advertise) and its '
                + 'BGPSessionStates (whether each session is up). Counts actually sent and routes learned are not in these objects'
                + (frr ? '; the rows below that show them are read from FRR by the collector.' : '.')
        },
        {
            label: 'Route Advertisements',
            value: bgp.routeAdvertisements.map((entry): FactItem => ({
                text: entry.name,
                ref: raRef(entry.name),
                ...advertisementDetail(entry)
            })),
            provenance: selectorOnly ? 'inferred' : 'declared',
            hint: selectorOnly
                ? 'Matched by evaluating the RouteAdvertisements\' networkSelectors against the network\'s labels: '
                    + 'no NetworkAttachmentDefinition of the network carries the k8s.ovn.org/route-advertisements annotation yet.'
                : 'The RouteAdvertisements OVN-Kubernetes resolved for this VRF\'s network: the '
                    + 'k8s.ovn.org/route-advertisements annotation on its NetworkAttachmentDefinition, '
                    + 'or the label of the generated FRRConfiguration naming the VRF.'
        },
        ...(notVisible.length > 0
            ? [{
                label: 'Session State',
                value: `Not visible. ${notVisible.join(' ')}`,
                provenance: 'observed'
            } as Fact]
            : []),
        ...(bgp.localAsn !== undefined
            ? [{ label: 'Local ASN', value: String(bgp.localAsn), provenance: 'declared' } as Fact]
            : []),
        ...(configurationsVisible && bgp.advertised
            ? [(bgp.evpn
                ? {
                    label: 'Underlay Prefixes',
                    value: bgp.underlayPrefixes.map((prefix): FactItem => {
                        const note = vtepPrefixNote(prefix, evpn);
                        return { text: prefix, ...(note ? { detail: note } : {}) };
                    }),
                    provenance: 'declared',
                    hint: 'What the generated FRRConfiguration\'s default-VRF router originates for an EVPN network: '
                        + 'the underlay the tunnels run over (the VTEP\'s address), not this network\'s subnets. '
                        + 'The network\'s own MAC and IP reachability is advertised as EVPN routes on the same session, '
                        + 'which these objects do not list.',
                    emptyText: 'None configured.'
                } as Fact
                : {
                    label: 'Prefixes Advertised',
                    value: bgp.prefixes.map((prefix): FactItem => ({ text: prefix })),
                    provenance: 'declared',
                    hint: 'What the generated FRRConfiguration tells FRR to advertise: the prefixes its router originates '
                        + 'that each neighbour\'s toAdvertise filter allows, narrowed to this network\'s subnets '
                        + '(EgressIPs, where the router originates any, have a row of their own). '
                        + 'Configured, not counted: whether the peer received them is not in the object.',
                    emptyText: 'None configured.'
                } as Fact),
            ...(!bgp.evpn && bgp.egressIps.length > 0
                ? [{
                    label: 'EgressIP Prefixes',
                    value: bgp.egressIps.map(egressIpItem),
                    provenance: 'inferred',
                    hint: 'Host prefixes the same router originates beside the network\'s own, in a FRRConfiguration '
                        + 'generated for a RouteAdvertisements that advertises EgressIP: each lies in the subnet of a host '
                        + 'interface of this node (its NodeNetworkState), so it is an EgressIP assigned to this node. '
                        + 'Told from the addresses, not from the EgressIP objects, which are not read. Configured, not counted.'
                } as Fact]
                : []),
            {
                label: 'Peers',
                value: bgp.peers.map((peer): FactItem => {
                    const counted = frr ? peerRuntimeText(peerRuntimes(peer, frr)) : '';
                    return { text: peerText(peer, sessionsVisible), ...(counted ? { detail: `(${counted})` } : {}) };
                }),
                provenance: sessionsVisible || frr ? 'observed' : 'declared',
                hint: 'The neighbours of the router that imports or runs in this VRF, each with the BGPSessionState '
                    + 'of this node, that peer and the router\'s VRF. BFD is shown where the neighbour has a BFD profile.'
                    + (frr
                        ? ' The counts are FRR\'s own, read by the collector with vtysh: prefixes sent and received '
                            + 'over the session (every network it carries, not this VRF\'s alone), how long it has '
                            + 'been up, and how many times it went down.'
                        : ''),
                emptyText: 'The router naming this VRF has no neighbours.'
            } as Fact,
            ...(bgp.peers.length > 0
                ? [{
                    label: 'Accepted From Peers',
                    value: bgp.peers.map((peer): FactItem => ({
                        text: `${peer.address}: ${peer.accepts.mode === 'all'
                            ? 'all routes'
                            : peer.accepts.mode === 'none' ? 'nothing' : peer.accepts.prefixes.join(', ')}`
                    })),
                    provenance: 'declared',
                    hint: 'Each neighbour\'s toReceive.allowed in the generated FRRConfiguration: what this router keeps of '
                        + 'what the peer advertises. "all" keeps everything, a filter keeps the listed prefixes within '
                        + 'their ge and le lengths, and with neither FRR-K8s keeps nothing. Configured, not counted.'
                } as Fact]
                : []),
            ...(bgp.importsInto.length > 0
                ? [{
                    label: 'Routes Imported',
                    value: `The routes of ${bgp.importsInto.map((name) => (name === 'default' ? 'the default VRF' : `VRF ${name}`)).join(', ')} `
                        + `are imported into ${bgp.vrfName} (import vrf): this is how what the peer advertises reaches this VRF.`,
                    provenance: 'declared',
                    hint: 'A router of the generated FRRConfiguration runs in this VRF and lists the other under imports. '
                        + 'It is the return half of the leak: the default-VRF router imports this VRF to advertise it.'
                } as Fact]
                : [])]
            : []),
        ...(frr && configurationsVisible && bgp.advertised && (bgp.prefixes.length > 0 || bgp.egressIps.length > 0)
            ? [{
                label: 'Prefixes Sent',
                value: prefixesSentItems(bgp, frr),
                provenance: 'observed',
                hint: 'Each configured prefix against what FRR reports it advertised to each Established peer '
                    + '(show bgp ... neighbors <peer> advertised-routes), read by the collector. Sent means FRR put it '
                    + 'in an update to the peer; whether the peer accepted it is the peer\'s to say.'
            } as Fact]
            : []),
        ...(frr
            ? [{
                label: 'Routes Learned',
                value: routesLearnedItems(vrfRuntime),
                provenance: 'observed',
                hint: 'Prefixes in this VRF\'s BGP table that FRR learned rather than originated, with the neighbour '
                    + 'and AS path of the best path, read by the collector. The ones FRR installed are the BGP '
                    + 'routes in the Routes table above.',
                emptyText: 'None.'
            } as Fact]
            : []),
        ...(!frr && runtime?.bgpProblem
            ? [{
                label: 'Sent and Learned',
                value: `Not read. ${runtime.bgpProblem}.`,
                provenance: 'observed'
            } as Fact]
            : []),
        ...(bgp.evpn
            ? [{
                label: 'Session VRF',
                value: `The session runs in the ${sessionVrfs.join(', ')} VRF, not in ${bgp.vrfName}: `
                    + 'this network is carried over EVPN, and its routes travel on that session as EVPN routes '
                    + '(address family l2vpn evpn), not as prefixes leaked from the VRF.',
                provenance: 'declared',
                hint: 'The generated FRRConfiguration names no VRF for an EVPN network; it is tied to this one by the '
                    + 'RouteAdvertisements it was generated for (its k8s.ovn.org/route-advertisements label). The EVPN '
                    + 'part of the configuration is in its raw section. A BGPSessionState says the session is up, not '
                    + 'that the EVPN address family was negotiated.'
            } as Fact]
            : []),
        ...(bgp.leaked
            ? [{
                label: 'Session VRF',
                value: `The session runs in the ${sessionVrfs.join(', ')} VRF, not in ${bgp.vrfName}: `
                    + 'this VRF\'s routes are leaked into it (import vrf).',
                provenance: 'declared',
                hint: 'The neighbours sit on a router without this VRF as its own; that router imports the VRF. '
                    + 'A BGPSessionState filtered on this VRF\'s name finds nothing.'
            } as Fact]
            : []),
        ...(bgp.generated.length > 0
            ? [{
                label: 'FRRConfiguration',
                value: bgp.generated.flatMap((config): FactItem[] => [
                    ...(config.source
                        ? [{ text: config.source, ref: frrConfigurationRef(config.namespace, config.source), detail: '(source)' }]
                        : []),
                    { text: config.name, ref: frrConfigurationRef(config.namespace, config.name), detail: '(generated for this node)' }
                ]),
                provenance: 'declared',
                hint: 'OVN-Kubernetes writes one FRRConfiguration per RouteAdvertisements, selected FRRConfiguration and node; '
                    + 'its k8s.ovn.org/route-advertisements annotation names all three.'
            } as Fact]
            : []),
        ...(bgp.generated.some((config) => config.rawConfig)
            ? [{
                label: 'Raw Configuration',
                value: bgp.generated.filter((config) => config.rawConfig).map((config): FactItem => {
                    const lines = config.rawConfig!.trimEnd().split('\n').length;
                    return { text: `${config.name}: ${lines} ${lines === 1 ? 'line' : 'lines'}`, code: config.rawConfig!.trimEnd() };
                }),
                provenance: 'declared',
                hint: 'spec.raw.rawConfig of the generated FRRConfiguration: FRR configuration appended as written to what '
                    + 'FRR-K8s renders from the rest of the object. Shown as it is and not interpreted here, apart from '
                    + 'the VNI lines the EVPN section compares.'
            } as Fact]
            : []),
        ...(bgp.frrPod
            ? [{
                label: 'FRR Pod',
                value: [{
                    text: bgp.frrPod.name,
                    target: { type: 'pod-terminal', namespace: bgp.frrPod.namespace || FRR_NAMESPACE, name: bgp.frrPod.name }
                }],
                provenance: 'observed',
                hint: 'The node\'s frr-k8s pod, the owner of its BGPSessionStates. Opens the pod\'s Terminal tab, '
                    + 'where vtysh answers what these objects do not: show bgp vrf all summary.'
            } as Fact]
            : [])
    ];
    return facts.map((fact) => ({ ...fact, section: BGP_SECTION }));
};
