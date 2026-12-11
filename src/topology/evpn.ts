import { nadsOfNetwork, NetworkIdentity, RawEvpnVni, VrfBgp } from '../components/bgpModel';
import { parsePrefix, prefixContains } from '../components/ipPrefix';
import {
    evpnVtepDeviceName,
    findEvpnNetworkForDevice,
    findInterfaceHoldingAddress,
    findPrimaryNetworkForVrf,
    NODE_VTEPS_ANNOTATION,
    parseNadConfig,
} from '../components/nodeVisualizationSelectors';
import type { EvpnNetworkConfig, Interface, Vtep } from '../types';
import type { GraphContext } from './context';
import { ifaceNodeId } from './ids';
import type { Fact, FactItem, ResourceRef } from './types';

/*
 * EVPN for one VRF of a node (ovn-recon-az0.8): what the VRF's network declares (VTEP,
 * VNI and route target per MAC-VRF and IP-VRF), where that lands on this node (the
 * VTEP's address and the interface holding it, the VXLAN device and bridge, the SVIs),
 * and whether the raw `l2vpn evpn` part of the generated FRRConfiguration says the
 * same. Watched objects only: the EVPN routes themselves are FRR's to report.
 */

export type EvpnVrfKind = 'MAC-VRF' | 'IP-VRF';

export interface VrfEvpnVrf {
    kind: EvpnVrfKind;
    vni?: number;
    routeTarget?: string;
    /** The VLAN the NAD's config gives this VRF on the EVPN bridge. */
    vid?: number;
}

export interface VrfEvpn {
    network: NetworkIdentity;
    vtepName?: string;
    /** The VTEP object, when it could be read. */
    vtep?: Vtep;
    vrfs: VrfEvpnVrf[];
    /** The VTEP's address on this node, and where it was read. */
    address?: string;
    addressBasis?: 'node-annotation' | 'vxlan-local';
    /** The interface of this node holding that address. */
    holder?: string;
    vxlan?: string;
    bridge?: string;
    svis: { name: string; state?: string; vlanId?: number; vid?: number }[];
}

type NadEvpn = { vtep?: string; macVRF?: VrfEvpnVrf; ipVRF?: VrfEvpnVrf };

const vrfOf = (kind: EvpnVrfKind, declared: { vni?: number; routeTarget?: string } | undefined, nad: VrfEvpnVrf | undefined):
    VrfEvpnVrf[] => {
    const source = declared ?? nad;
    if (!source) return [];
    return [{ kind, vni: source.vni, routeTarget: source.routeTarget, vid: nad?.vid }];
};

export const vrfEvpnInContext = (vrf: Interface | undefined, ctx: GraphContext): VrfEvpn | undefined => {
    if (!vrf?.name) return undefined;
    const primary = findPrimaryNetworkForVrf(vrf, ctx.cudns, ctx.udns, ctx.interfaces, ctx.nads);
    if (!primary) return undefined;
    const network: NetworkIdentity = { kind: primary.kind, name: primary.name, namespace: primary.namespace };
    const declared: EvpnNetworkConfig | undefined = network.kind === 'cudn'
        ? ctx.cudns.find((entry) => entry.metadata?.name === network.name)?.spec?.network?.evpn
        : (ctx.udns.find((entry) => entry.metadata?.name === network.name && entry.metadata?.namespace === network.namespace)
            ?.spec as { evpn?: EvpnNetworkConfig } | undefined)?.evpn;
    // The NAD's config carries the same block plus the VLAN id of each VRF, so the
    // section does not depend on the CUDN being readable.
    const fromNad = nadsOfNetwork(network, ctx.nads)
        .map((nad) => parseNadConfig(nad.spec?.config)?.evpn as NadEvpn | undefined)
        .find(Boolean);
    if (!declared && !fromNad) return undefined;

    const vtepName = declared?.vtep ?? fromNad?.vtep;
    const present = (name: string | undefined) => ctx.interfaces.find((iface) => iface.name === name);
    const vxlan = vtepName
        ? present(evpnVtepDeviceName('evx4', vtepName)) ?? present(evpnVtepDeviceName('evx6', vtepName))
        : undefined;
    const annotated = vtepName ? ctx.nodeVteps[vtepName]?.[0] : undefined;
    const address = annotated ?? vxlan?.vxlan?.local;

    return {
        network,
        vtepName,
        vtep: ctx.vteps.find((candidate) => candidate.metadata?.name === vtepName),
        vrfs: [
            ...vrfOf('MAC-VRF', declared?.macVRF, fromNad?.macVRF),
            ...vrfOf('IP-VRF', declared?.ipVRF, fromNad?.ipVRF),
        ],
        address,
        addressBasis: annotated ? 'node-annotation' : address ? 'vxlan-local' : undefined,
        holder: findInterfaceHoldingAddress(address, ctx.interfaces)?.name,
        vxlan: vxlan?.name,
        bridge: vtepName ? present(evpnVtepDeviceName('evbr', vtepName))?.name : undefined,
        svis: ctx.interfaces
            .map((iface) => ({ iface, device: findEvpnNetworkForDevice(iface.name, ctx.cudns, ctx.udns, ctx.nads) }))
            .filter(({ device }) => device && device.prefix !== 'ovl2' && device.network?.kind === network.kind
                && device.network.name === network.name
                && (device.network.kind === 'cudn' || device.network.namespace === network.namespace))
            .map(({ iface, device }) => ({ name: iface.name, state: iface.state, vlanId: iface.vlan?.id, vid: device?.vid })),
    };
};

/** Why a configured prefix is the VTEP's, or undefined when it is not. */
export const vtepPrefixNote = (prefix: string, evpn: VrfEvpn | undefined): string | undefined => {
    if (!evpn) return undefined;
    const parsed = parsePrefix(prefix);
    if (!parsed) return undefined;
    const host = prefix.split('/')[0];
    const inCidr = (evpn.vtep?.spec?.cidrs ?? []).some((cidr) => {
        const pool = parsePrefix(cidr);
        return Boolean(pool) && prefixContains(pool!, parsed);
    });
    const onNode = evpn.address === host;
    if (!inCidr && !onNode) return undefined;
    const where = onNode && evpn.holder ? `, held by ${evpn.holder}` : '';
    return `(VTEP address (underlay)${evpn.vtepName ? ` of ${evpn.vtepName}` : ''}${where})`;
};

const vtepRef = (name: string): ResourceRef => ({ apiVersion: 'k8s.ovn.org/v1', kind: 'VTEP', name });

const rawText = (raw: RawEvpnVni): string => {
    const targets = [
        ...(raw.importTargets.length ? [`import ${raw.importTargets.join(', ')}`] : []),
        ...(raw.exportTargets.length ? [`export ${raw.exportTargets.join(', ')}`] : []),
    ];
    return `vni ${raw.vni}${targets.length ? `, route-target ${targets.join(', ')}` : ''}`;
};

/**
 * Whether the raw stanza agrees with what the network declares. An item per VNI the
 * stanza names, then one per declared VRF the stanza does not name.
 */
const rawItems = (evpn: VrfEvpn, raw: RawEvpnVni[]): FactItem[] => {
    const declared = evpn.vrfs.filter((entry) => entry.vni !== undefined);
    const items = raw.map((entry): FactItem => {
        const match = declared.find((candidate) => candidate.vni === entry.vni);
        if (!match) {
            const wanted = declared.map((candidate) => `${candidate.kind} VNI ${candidate.vni}`).join(', ');
            return { text: rawText(entry), detail: `⚠ Disagrees with the network, which declares ${wanted || 'no VNI'}` };
        }
        const targets = [...entry.importTargets, ...entry.exportTargets];
        const sameTarget = !match.routeTarget || (targets.length > 0 && targets.every((target) => target === match.routeTarget));
        return {
            text: rawText(entry),
            detail: sameTarget
                ? `Matches the network's ${match.kind}`
                : `⚠ VNI matches the network's ${match.kind}, but its route target is ${match.routeTarget}`
        };
    });
    declared.filter((candidate) => candidate.kind === 'MAC-VRF' && raw.length > 0 && !raw.some((entry) => entry.vni === candidate.vni))
        .forEach((candidate) => items.push({
            text: `${candidate.kind} VNI ${candidate.vni} is not in the raw configuration`,
            detail: '⚠ The network declares it'
        }));
    return items;
};

/**
 * Where the raw stanza and the network disagree, one sentence each; empty when they
 * agree (the finding evpn-vni-mismatch, ovn-recon-az0.11). A declared MAC-VRF the
 * stanza does not name counts only when the network gives it a route target: that is
 * what the stanza is generated to carry. An IP-VRF absent from it is not judged.
 */
export const rawEvpnProblems = (evpn: VrfEvpn, raw: RawEvpnVni[]): string[] => {
    const declared = evpn.vrfs.filter((entry) => entry.vni !== undefined);
    const problems: string[] = [];
    raw.forEach((entry) => {
        const match = declared.find((candidate) => candidate.vni === entry.vni);
        const targets = [...entry.importTargets, ...entry.exportTargets];
        if (!match) {
            problems.push(`The raw l2vpn evpn configuration names VNI ${entry.vni}, which the network does not declare.`);
        } else if (match.routeTarget && targets.some((target) => target !== match.routeTarget)) {
            problems.push(`VNI ${entry.vni} has route target ${[...new Set(targets)].join(', ')} in the raw l2vpn evpn `
                + `configuration; the network's ${match.kind} declares ${match.routeTarget}.`);
        }
    });
    declared.filter((candidate) => candidate.kind === 'MAC-VRF' && candidate.routeTarget
        && !raw.some((entry) => entry.vni === candidate.vni))
        .forEach((candidate) => problems.push(
            `The network's ${candidate.kind} declares VNI ${candidate.vni}, which the raw l2vpn evpn configuration does not name.`));
    return problems;
};

/**
 * The VRF drawer's EVPN section: empty for a VRF whose network is not carried over
 * EVPN. `bgp` adds what the generated FRRConfiguration's raw section says.
 */
export const vrfEvpnFacts = (evpn: VrfEvpn | undefined, bgp?: VrfBgp): Fact[] => {
    if (!evpn) return [];
    const accepted = evpn.vtep?.status?.conditions?.find((condition) => condition.type === 'Accepted');
    const vtepItems: FactItem[] = evpn.vtepName
        ? [
            {
                text: evpn.vtepName,
                ref: vtepRef(evpn.vtepName),
                detail: evpn.vtep
                    ? [
                        accepted ? (accepted.status === 'True' ? 'Accepted' : `Not accepted: ${accepted.reason || accepted.message || 'no reason given'}`) : '',
                        evpn.vtep.spec?.mode ? `mode ${evpn.vtep.spec.mode}` : '',
                        evpn.vtep.spec?.cidrs?.length ? `CIDRs ${evpn.vtep.spec.cidrs.join(', ')}` : '',
                    ].filter(Boolean).join('; ')
                    : 'VTEP object not read'
            },
            ...(evpn.address
                ? [{
                    text: `Address on this node: ${evpn.address}`,
                    detail: evpn.holder ? `held by ${evpn.holder}` : 'no interface of this node holds it',
                    ...(evpn.holder ? { node: ifaceNodeId(evpn.holder) } : {})
                }]
                : [{ text: 'Address on this node: not known' }]),
            ...(evpn.vxlan ? [{ text: `VXLAN device: ${evpn.vxlan}`, node: ifaceNodeId(evpn.vxlan) }] : []),
            ...(evpn.bridge ? [{ text: `EVPN bridge: ${evpn.bridge}`, node: ifaceNodeId(evpn.bridge) }] : []),
        ]
        : [];
    const readRaw = Boolean(bgp?.evpn && bgp.configurations === 'ok');

    const facts: Omit<Fact, 'section'>[] = [
        {
            label: 'Transport',
            value: 'EVPN over VXLAN. This network\'s MAC and IP reachability is advertised as EVPN routes '
                + '(BGP address family l2vpn evpn), not as IP prefixes. Those routes are not listed here: '
                + 'they are not in any object this view reads.',
            provenance: 'declared',
            hint: 'From the network\'s evpn block (the CUDN or UDN spec, else its NetworkAttachmentDefinition\'s config).'
        },
        {
            label: 'EVPN VRFs',
            value: evpn.vrfs.map((entry): FactItem => ({
                text: `${entry.kind}${entry.vni !== undefined ? ` VNI ${entry.vni}` : ''}${entry.routeTarget ? ` (RT ${entry.routeTarget})` : ''}`,
                ...(entry.vid !== undefined ? { detail: `VLAN ${entry.vid} on the EVPN bridge` } : {})
            })),
            provenance: 'declared',
            hint: 'A Layer2 network has a MAC-VRF, a routed one an IP-VRF, and a network may have both. '
                + 'The VLAN is the vid its NetworkAttachmentDefinition\'s config assigns the VRF on the VTEP\'s bridge.',
            emptyText: 'None declared.'
        },
        {
            label: 'VTEP',
            value: vtepItems,
            provenance: evpn.addressBasis ? 'observed' : 'declared',
            hint: evpn.addressBasis === 'node-annotation'
                ? `The address is the one OVN-Kubernetes recorded for the VTEP in the Node's ${NODE_VTEPS_ANNOTATION} annotation.`
                : evpn.addressBasis === 'vxlan-local'
                    ? 'The address is the vxlan.local of the VTEP\'s VXLAN device on this node; the devices are matched by the names '
                        + 'OVN-Kubernetes derives from the VTEP name.'
                    : 'The network\'s evpn block names the VTEP; its address on this node was not found.',
            emptyText: 'The network names no VTEP.'
        },
        ...(evpn.svis.length > 0
            ? [{
                label: 'SVI',
                value: evpn.svis.map((svi): FactItem => ({
                    text: svi.name,
                    node: ifaceNodeId(svi.name),
                    detail: [
                        svi.state ? `state ${svi.state}` : '',
                        svi.vlanId !== undefined ? `VLAN ${svi.vlanId}` : '',
                        svi.vlanId !== undefined && svi.vid !== undefined && svi.vlanId !== svi.vid
                            ? `⚠ the network's EVPN config assigns vid ${svi.vid}` : '',
                    ].filter(Boolean).join('; ')
                })),
                provenance: 'observed',
                hint: 'The VLAN interface on the VTEP\'s bridge that this VRF holds for the network, matched by its name.'
            } as Fact]
            : []),
        ...(readRaw
            ? [{
                label: 'FRR EVPN Configuration',
                value: rawItems(evpn, bgp!.rawEvpn),
                provenance: 'declared',
                hint: 'From the raw section of the node\'s generated FRRConfiguration: only "vni N" and the "route-target" lines '
                    + 'under it, inside "address-family l2vpn evpn", are read, and compared with the network\'s evpn block. '
                    + 'Configured, not observed: whether FRR installed the VNI is not in the object.',
                emptyText: 'The raw section of the generated FRRConfiguration names no VNI.'
            } as Fact]
            : []),
    ];
    return facts.map((fact) => ({ ...fact, section: 'EVPN' }) as Fact);
};
