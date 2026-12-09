import { bgpHealthText, BgpPeer, describeSource, FRR_NAMESPACE, VrfBgp } from '../components/bgpModel';
import type { Fact, FactItem, ResourceRef } from './types';

/**
 * The VRF drawer's BGP section (ovn-recon-az0.2), as facts: what the node's FRR is
 * asked to advertise for this VRF, to whom, and whether the sessions are up. Drawn
 * only for a VRF that vrfBgpInContext ties to BGP; an unadvertised VRF gets nothing.
 *
 * Watched objects only. What was actually sent, anything learned, uptime and flaps
 * need vtysh on the node's frr-k8s pod, which the collector will ask (ovn-recon-az0.4);
 * until then the section ends with a link to that pod's terminal.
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

export const vrfBgpFacts = (bgp: VrfBgp | undefined): Fact[] => {
    if (!bgp) return [];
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
                + 'BGPSessionStates (whether each session is up). Counts actually sent and routes learned are not in these objects.'
        },
        {
            label: 'Route Advertisements',
            value: bgp.routeAdvertisements.map((entry): FactItem => ({
                text: entry.name,
                ref: raRef(entry.name),
                ...(entry.accepted === undefined ? {} : { detail: entry.accepted ? '(Accepted)' : '(Not accepted)' })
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
            ? [{
                label: 'Prefixes Advertised',
                value: bgp.prefixes.map((prefix): FactItem => ({ text: prefix })),
                provenance: 'declared',
                hint: 'What the generated FRRConfiguration tells FRR to advertise: the prefixes its router originates '
                    + 'that each neighbour\'s toAdvertise filter allows, narrowed to this network\'s subnets. '
                    + 'Configured, not counted: whether the peer received them is not in the object.',
                emptyText: 'None configured.'
            } as Fact,
            {
                label: 'Peers',
                value: bgp.peers.map((peer): FactItem => ({ text: peerText(peer, sessionsVisible) })),
                provenance: sessionsVisible ? 'observed' : 'declared',
                hint: 'The neighbours of the router that imports or runs in this VRF, each with the BGPSessionState '
                    + 'of this node, that peer and the router\'s VRF. BFD is shown where the neighbour has a BFD profile.',
                emptyText: 'The router naming this VRF has no neighbours.'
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
