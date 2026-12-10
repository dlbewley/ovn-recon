import * as React from 'react';
import {
    CloneIcon, ConnectedIcon, InfrastructureIcon, LinuxIcon, MigrationIcon, NetworkIcon,
    PficonVcenterIcon, PluggedIcon, ResourcePoolIcon, RouteIcon, TagIcon
} from '@patternfly/react-icons';

import {
    findCudnNameForNad,
    findEvpnNetworkForDevice,
    findInterfaceHoldingAddress,
    findPatchPortsForCudn,
    findPrimaryNetworkForVrf,
    findSriovParent,
    findVtepForDevice,
    getSriovNadResourceName,
    getCudnsUsingVtep,
    getNadUpstreamNodeIdsForEdges,
    getVrfEgressInterfaces,
    parseNadConfig,
    patchPortNetworkName,
    CUDN_NETWORK_PREFIX,
    EVPN_NETWORK_DEVICES,
    LldpNeighborNode,
    NETWORK_ID_ANNOTATION,
    NODE_VTEPS_ANNOTATION,
    OvsBond,
    SRIOV_RESOURCE_NAME_ANNOTATION
} from '../components/nodeVisualizationSelectors';
import { describeVfIds, findSriovPoolsForResource } from './sriovNodeState';
import {
    ClusterUserDefinedNetwork, Interface, NetworkAttachmentDefinition, OvnBridgeMapping,
    UserDefinedNetwork
} from '../types';
import { getVrfConnectionInfo } from '../components/nodeVisualizationSelectors';
import { formatSubnets } from './subnets';
import { InterfaceRole, interfacesWithRole } from './classify';
import { EdgeMeaning } from '../components/nodeVisualizationModel';
import { BgpHealth, bgpHealthText } from '../components/bgpModel';
import { vrfBgpInContext } from './bgp';
import { GraphContext } from './context';
import {
    attachmentNodeId, attachmentSourceNodeId, bridgeMappingNodeId, cudnNodeId,
    integrationBridgeNodeId, interfaceNodeId, nadNodeId, ovsBondNodeId, udnNodeId
} from './ids';
import { BadgeTone, CATEGORICAL, NodeStatus } from './palette';
import { liveOvsBondRuntime } from './ovsBondRuntime';
import { getUdnTopologyAndRole } from './registry';
import {
    AttachmentNode, IntegrationBridgeNode, NetworkColumnItem, NodeKind, ResourceRef
} from './types';

/**
 * One descriptor per kind of node the graph draws.
 *
 * Adding a node type used to mean ten coordinated edits across the component -- a
 * filter, a lane entry, a position block, a sort call, a height calculation, a render
 * branch, an icon case, a colour literal, a view-model branch and an edge rule -- none
 * of which were enforced, and each of which failed differently and silently when
 * forgotten. All of that now lives here, in one object per type.
 *
 * CLASSIFICATION STAYS CENTRALISED. Interface-backed descriptors declare the ROLE they
 * render and topology/classify.ts remains the single ordered rule table that decides
 * what an interface is. Scattering `match` predicates across descriptors would turn
 * classify's two load-bearing orderings into an invisible coupling between files -- see
 * the note on ovn-recon-s3t.9.
 */

export type NodeTypeId =
    | 'physical' | 'sriov-vf' | 'bond' | 'ovs-bond' | 'vlan' | 'vxlan' | 'bridge' | 'bridge-port' | 'vrf'
    | 'integration-bridge'
    | 'ovn-mapping' | 'cudn' | 'udn' | 'attachment' | 'nad' | 'lldp-neighbor' | 'other';

/** What the node shows on the canvas and in the drawer header. */
export interface NodePresentation {
    label: string;
    subtitle: string;
    /** Abbreviation shown on the canvas. Falls back to the subtitle. */
    graphLabel?: string;
    state?: string;
    namespaces?: string[];
    resourceRef?: ResourceRef;
    isSynthetic?: boolean;
}

/**
 * Collects edges, so a descriptor never constructs the result shape itself.
 *
 * Both entry points demand an EdgeMeaning: a descriptor whose edges() cannot say
 * what a line means, how far to trust it and which fields it came from is a rule
 * nobody understands well enough to ship (ovn-recon-s3t.30). The rationale is
 * written per instance, naming the actual values, not per rule.
 */
export interface EdgeSink {
    /** An edge between two known node ids. */
    edge: (
        source: string | undefined,
        target: string | undefined,
        rule: string,
        meaning: EdgeMeaning
    ) => void;
    /**
     * An edge to whatever an interface NAME refers to. Records the reference when it
     * resolves to nothing, rather than dropping it in silence.
     */
    named: (
        rule: string,
        from: string,
        reference: string | undefined,
        direction: 'to' | 'from',
        meaning: EdgeMeaning
    ) => void;
}

/**
 * The table holds descriptors for differently-shaped items, so its element type is
 * erased. Required fields are still enforced per descriptor at its declaration site,
 * which is what makes an incomplete one a compile error.
 */
// eslint-disable-next-line @typescript-eslint/no-explicit-any
export type AnyNodeTypeDescriptor = NodeTypeDescriptor<any>;

export type NodeBadgeTone = BadgeTone;

export interface NodeBadge {
    text: string;
    tone: NodeBadgeTone;
    /** What the badge says in words: the tooltip and the node's accessible name. */
    title: string;
}

/** Health to tone: only a session known to be down warns; what cannot be seen stays neutral. */
const BGP_BADGE_TONE: Record<BgpHealth, NodeBadgeTone> = {
    established: 'success',
    down: 'warning',
    unknown: 'neutral',
    'not-configured': 'neutral',
    'not-visible': 'neutral',
};

/**
 * The legend's rows for the BGP badge (ovn-recon-az0.6), one per tone, kept beside the
 * table that picks the tone so the two cannot drift. `covers` is every health the tone
 * stands for; descriptors.test checks it against BGP_BADGE_TONE.
 */
export const BGP_BADGE_LEGEND: { tone: NodeBadgeTone; covers: BgpHealth[]; label: string; description: string }[] = [
    {
        tone: 'success',
        covers: ['established'],
        label: 'Every session Established',
        description: 'Each peer of this node\'s FRR router has a reported session, all are Established, and none '
            + 'reports BFD down.',
    },
    {
        tone: 'warning',
        covers: ['down'],
        label: 'A session is not Established',
        description: 'A reported session is in another state (Idle, Connect, Active, OpenSent, OpenConfirm), or is '
            + 'Established with BFD down. The state is FRR\'s own, as FRR-K8s last wrote it to the BGPSessionState.',
    },
    {
        tone: 'neutral',
        covers: ['unknown', 'not-configured', 'not-visible'],
        label: 'Session state not known',
        description: 'A peer has no BGPSessionState, no FRRConfiguration generated for this node names the VRF, or '
            + 'the FRR-K8s objects cannot be read. This is not a session down; hover the badge or open the VRF for which.',
    },
];

/** Every health a tone is drawn for, from the table the badge uses. */
export const bgpHealthsOfTone = (tone: NodeBadgeTone): BgpHealth[] =>
    (Object.keys(BGP_BADGE_TONE) as BgpHealth[]).filter((health) => BGP_BADGE_TONE[health] === tone);

export interface NodeTypeDescriptor<T = never> {
    type: NodeTypeId;
    /** Which drawer panel set this node uses. */
    kind: NodeKind;
    /** Lane it draws in, or null when it is placed outside the lanes. */
    lane: string | null;
    /** Sub-header, when more than one type shares a lane. */
    groupTitle?: string;
    /** Extra gap above this type when it follows another in the same lane. */
    gapBefore?: number;
    items: (ctx: GraphContext) => T[];
    id: (item: T, ctx: GraphContext) => string;
    icon: React.ReactNode;
    /**
     * Accent: the card's stripe and icon colour. A categorical colour from
     * topology/palette, never a status colour -- state has its own icon (ovn-recon-nt4.1).
     */
    color: string;
    /**
     * What the legend calls this kind and one sentence on what it is (ovn-recon-nt4.2).
     * Required, so a new kind cannot reach the canvas without an entry.
     */
    legend: { label: string; description: string };
    /** Node height when it varies with content. */
    height?: (item: T, defaultHeight: number) => number;
    present: (item: T, ctx: GraphContext) => NodePresentation;
    /**
     * What the drawer's Config tab shows as YAML, when not the item itself: an OVS
     * bond's item is the model getOvsBonds built, but what NodeNetworkState reports
     * is the bridge.port entry it was read from (ovn-recon-1tw.2).
     */
    raw?: (item: T) => unknown;
    /**
     * State icon on the node. Omitted by types that have no meaningful up/down. The
     * context is there for a kind whose state is its members' (an OVS bond).
     */
    status?: (item: T, ctx: GraphContext) => NodeStatus;
    /**
     * A small labelled mark on the card for something the kind takes part in (BGP on a
     * VRF, ovn-recon-az0.2), toned by how that is going. Not the node's own state,
     * which `status` shows, and never louder than the findings badge.
     */
    badge?: (item: T, ctx: GraphContext) => NodeBadge | undefined;
    /** Extra content drawn inside the node box, e.g. the attachment namespace list. */
    detail?: (item: T, box: { width: number; height: number }) => React.ReactNode;
    edges?: (item: T, ctx: GraphContext, out: EdgeSink) => void;
    /**
     * The flow-path walk enters this node but does not continue through it.
     *
     * A bridge is assumed to forward between all of its ports, which is what lets a
     * highlight run ens192 -> br-ex -> patch. br-int is not that kind of bridge: what
     * passes between its ports is decided by OVN's flows, which the physical view
     * cannot see. Walking through it joined every provider bridge to every VRF
     * (ovn-recon-2h2). Selecting the node itself still lights every neighbour.
     */
    opaque?: boolean;
}

// --- shared behaviour ------------------------------------------------------

/** Every interface-backed node presents the same way and contributes the same edges. */
/**
 * nmstate's own word, read as up, down, or neither. `ignore`, `absent` and `unknown`
 * are not faults; the old dot drew all three as down.
 */
const interfaceStatus = (state: string | undefined): NodeStatus =>
    (state === 'up' ? 'up' : state === 'down' ? 'down' : 'unknown');

/**
 * Each member's nmstate state, in the bridge's order; undefined for a member the node
 * does not report (ovn-recon-1tw.2).
 */
const ovsBondMemberStates = (bond: OvsBond, ctx: GraphContext): (string | undefined)[] =>
    bond.members.map((member) => ctx.interfaces.find((iface) => iface.name === member.name)?.state);

/**
 * An OVS bond has no state of its own in NodeNetworkState, so it is read off its
 * members (ovn-recon-1tw.2), a member the node does not report counting as not up.
 * Up when any member is up: the bond forwards over the members it has, as a kernel
 * bond does, which nmstate reports up with a member lost. NodeStatus has no
 * degraded state, so a partial bond says how many are up on its state line and
 * bond-degraded puts its warning on the node; painting it down would be the alarm
 * the nt4 palette set out to stop. Down only when every member is down or missing;
 * a member nmstate does not manage (ignore) says nothing either way.
 */
const ovsBondStatus = (states: (string | undefined)[]): NodeStatus => {
    if (states.length === 0) return 'unknown';
    if (states.includes('up')) return 'up';
    return states.every((state) => state === undefined || state === 'down') ? 'down' : 'unknown';
};

const presentInterface = (iface: Interface): NodePresentation => ({
    label: iface.name,
    subtitle: iface.type,
    state: iface.state
});

/**
 * The OVS bond on `bridge` that has `name` as a member, if any (ovn-recon-1tw.2). Such
 * a member reports `controller: <bridge>` like any port, but it is an interface of the
 * bond's port, not a port of the bridge.
 */
const ovsBondHolding = (name: string, bridge: string | undefined, ctx: GraphContext): OvsBond | undefined =>
    (bridge
        ? ctx.ovsBonds.find((bond) => bond.bridge === bridge && bond.members.some((member) => member.name === name))
        : undefined);

const interfaceEdges = (iface: Interface, ctx: GraphContext, out: EdgeSink) => {
    const id = interfaceNodeId(iface, ctx);
    // Enslavement: this interface is a port of its controller.
    const controller = iface.controller || iface.master;
    // An OVS bridge's internal port shares the bridge's name; say which one this is.
    const self = iface.name === controller ? `${iface.name} (${iface.type})` : iface.name;
    // Not for a member of an OVS bond on that bridge (ovn-recon-1tw.2): the ovs-bond
    // descriptor draws member -> bond -> bridge instead. Drawing both put two
    // independent uplinks on a bridge configured with one bonded uplink -- with STP
    // off, the picture of a switching loop.
    if (!ovsBondHolding(iface.name, controller, ctx)) {
        out.named('controller', id, controller, 'to', {
            kind: 'membership',
            provenance: 'observed',
            rationale: `${self} is a port of ${controller}: NodeNetworkState reports controller: ${controller}.`
        });
    }
    // Layering: a VLAN or MACVLAN device is built on its base interface.
    const vlanBase = iface.vlan?.['base-iface'];
    const macvlanBase = iface['mac-vlan']?.['base-iface'];
    const vlanLabel = iface.vlan?.id != null ? `VLAN ${iface.vlan.id} ${iface.name}` : `VLAN ${iface.name}`;
    out.named('base-iface', id, vlanBase || macvlanBase, 'from', {
        kind: 'layering',
        provenance: 'observed',
        rationale: vlanBase
            ? `${vlanLabel} is carried on ${vlanBase}: vlan.base-iface is ${vlanBase}.`
            : `${iface.name} is a MACVLAN on ${macvlanBase}: mac-vlan.base-iface is ${macvlanBase}.`
    });
    // Carving: a VF is cut out of the PF that lists it, by the PF's own report.
    const parent = findSriovParent(iface.name, ctx.interfaces);
    if (parent) {
        out.named('sriov-pf', id, parent.pf.name, 'from', {
            kind: 'layering',
            provenance: 'observed',
            rationale: `${iface.name} is VF ${parent.vf.id} of ${parent.pf.name}: `
                + `ethernet.sr-iov.vfs[${parent.vf.id}].iface-name on ${parent.pf.name} is ${iface.name}.`
        });
    }
    // Underlay: a VXLAN device tunnels over whichever interface holds its VTEP address.
    // nmstate names the address, not the interface, so the holder is looked up; an
    // address nothing on this node holds is reported as unresolved, not dropped.
    const vtep = iface.vxlan?.local;
    // EVPN: the cluster-scoped VTEP this device was created for, by its name.
    const vtepDevice = findVtepForDevice(iface.name, ctx.vtepNames);
    // The Node annotation records the address OVN-Kubernetes discovered for each VTEP
    // here. When it equals this device's own local address the two agree without any
    // appeal to naming -- which lifts what follows from a guess to a statement.
    const annotated = Boolean(vtepDevice && vtep && ctx.nodeVteps[vtepDevice.vtepName]?.includes(vtep));
    if (iface.type === 'vxlan' && vtep) {
        const underlay = findInterfaceHoldingAddress(vtep, ctx.interfaces);
        const discovered = annotated
            ? ` OVN-Kubernetes recorded the same address for VTEP ${vtepDevice?.vtepName} in the Node's ${NODE_VTEPS_ANNOTATION} annotation.`
            : '';
        out.named('vxlan-local', id, underlay?.name ?? vtep, 'from', {
            kind: 'layering',
            provenance: 'observed',
            rationale: (underlay
                ? `${iface.name} tunnels over ${underlay.name}: vxlan.local ${vtep} is an address of ${underlay.name}.`
                : `${iface.name} tunnels from ${vtep}: vxlan.local names an address no interface on this node holds.`)
                + discovered
        });
    }
    // The networks riding on the tunnel: every CUDN that names this VTEP. Drawn from
    // the VXLAN device only -- the VTEP's bridge reaches the same networks through
    // its port, and a second line per network would say one thing twice.
    if (vtepDevice && vtepDevice.prefix !== 'evbr') {
        const nameRule = vtepDevice.how === 'hash'
            ? `${iface.name} is ${vtepDevice.prefix} plus the first 8 hex digits of sha256("${vtepDevice.vtepName}")`
            : `${iface.name} is ${vtepDevice.prefix} plus the VTEP name`;
        getCudnsUsingVtep(vtepDevice.vtepName, ctx.cudns).forEach((cudn) => {
            const cudnName = cudn.metadata?.name;
            const declared = `CUDN ${cudnName} declares spec.network.evpn.vtep: ${vtepDevice.vtepName}`;
            out.edge(id, cudnNodeId(cudnName), 'evpn-vtep', {
                kind: 'reference',
                provenance: annotated ? 'declared' : 'inferred',
                rationale: annotated
                    ? `${declared}, and the Node's ${NODE_VTEPS_ANNOTATION} annotation gives that VTEP the address `
                        + `${vtep}, which is ${iface.name}'s vxlan.local. The device name agrees: ${nameRule}.`
                    : `${declared}, and ${nameRule}. Inferred: the naming is an OVN-Kubernetes `
                        + 'implementation detail, and no Node annotation was read to confirm the address.'
            });
        });
    }
    // The network a per-network EVPN device belongs to, read from its name.
    const networkDevice = findEvpnNetworkForDevice(iface.name, ctx.cudns, ctx.udns, ctx.nads);
    if (networkDevice?.network) {
        const { network } = networkDevice;
        const label = network.kind === 'cudn' ? `CUDN ${network.name}` : `UDN ${network.namespace}/${network.name}`;
        const targetId = network.kind === 'cudn'
            ? cudnNodeId(network.name)
            : udnNodeId({ metadata: { namespace: network.namespace, name: network.name } });
        const how = networkDevice.how === 'name'
            ? `its name is ${networkDevice.prefix} plus the CUDN name`
            : `its name is ${networkDevice.prefix} plus network ID ${networkDevice.key}, which NetworkAttachmentDefinition `
                + `${networkDevice.nad?.namespace}/${networkDevice.nad?.name} carries as ${NETWORK_ID_ANNOTATION}`;
        const vlan = networkDevice.vid != null && iface.vlan?.id === networkDevice.vid
            ? ` Its VLAN id ${networkDevice.vid} is the vid that network's EVPN config assigns.`
            : '';
        out.edge(id, targetId, 'evpn-network', {
            kind: 'reference',
            provenance: 'inferred',
            rationale: `${iface.name} is the ${EVPN_NETWORK_DEVICES[networkDevice.prefix]} of ${label}: ${how}.${vlan}`
                + ' Inferred: the naming is an OVN-Kubernetes implementation detail.'
        });
    }
};

/** An interface-backed descriptor differs only in role, lane, icon, colour and legend. */
const interfaceType = (
    type: NodeTypeId,
    role: InterfaceRole,
    lane: string | null,
    icon: React.ReactNode,
    color: string,
    legend: { label: string; description: string }
): NodeTypeDescriptor<Interface> => ({
    type,
    kind: 'interface',
    lane,
    icon,
    color,
    legend,
    items: (ctx) => interfacesWithRole(ctx, role),
    id: (iface, ctx) => interfaceNodeId(iface, ctx),
    present: presentInterface,
    status: (iface) => interfaceStatus(iface.state),
    edges: interfaceEdges
});

const resourceRefOf = (
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    resource: any,
    defaultKind: string
): ResourceRef | undefined => (resource.metadata?.name
    ? {
        apiVersion: resource.apiVersion || '',
        kind: resource.kind || defaultKind,
        name: resource.metadata.name,
        namespace: resource.metadata.namespace
    }
    : undefined);

// --- the table -------------------------------------------------------------

/**
 * ACCENTS FOLLOW THE LANES, left to right: blue for NICs and bonds, cyan for devices cut
 * or tagged from them (VFs, VLANs), purple for host bridges and their ports (an OVS
 * bond among them, though it draws in the Bonds lane), jade for OVN's own plumbing and
 * the Layer 3 lane (br-int, bridge mappings, VRFs) and for tunnels, magenta for CUDNs,
 * violet for attachments, gray for what sits outside the lanes. Within a family the
 * icon tells kinds apart; where two kinds share a lane AND an icon (br-int and the
 * bridges, a kernel bond and an OVS bond, a UDN and a CUDN) their accents differ
 * instead, and topology.test.ts holds that.
 *
 * ORDER MATTERS WITHIN A LANE. Descriptors sharing a lane stack in table order and take
 * their group rank from it, so bridge mappings must precede VRFs in the Layer 3 lane.
 * Getting this backwards inverts the lane and moves every edge that touches it -- which
 * it did, once, before the snapshot caught it.
 */
export const NODE_TYPES: AnyNodeTypeDescriptor[] = [
    interfaceType('physical', 'physical', 'eth', <ResourcePoolIcon />, CATEGORICAL.blue.css, {
        label: 'Physical interface',
        description: 'An Ethernet NIC on the host, as NodeNetworkState reports it.'
    }),
    {
        // nmstate calls a VF `ethernet`; the drawer and canvas say what kind.
        // Its own accent, not its PF's: a VF lane beside the NICs must not read as
        // more NICs (ovn-recon-s3t.63).
        ...interfaceType('sriov-vf', 'sriov-vf', 'vf', <CloneIcon />, CATEGORICAL.cyan.css, {
            label: 'SR-IOV virtual function',
            description: 'A VF carved from a physical NIC and still on the host.'
        }),
        present: (iface) => ({ ...presentInterface(iface), subtitle: 'ethernet (SR-IOV VF)', graphLabel: 'VF' })
    },
    interfaceType('bond', 'bond', 'bond', <PficonVcenterIcon />, CATEGORICAL.blue.css, {
        label: 'Bond',
        description: 'Several NICs aggregated into one link.'
    }),
    {
        type: 'ovs-bond',
        kind: 'ovs-bond',
        // Beside the kernel bonds, below them: between its members and its bridge,
        // where the kernel bond0 -> bond0.1926 -> br-ex chain already reads.
        lane: 'bond',
        icon: <PficonVcenterIcon />,
        // The bridges' purple, not the kernel bond's blue (ovn-recon-1tw.2). The
        // palette's rule is "purple for host bridges and their ports", and an OVS
        // bond is exactly that: a port of its bridge, with no kernel device. It also
        // keeps the two bonds apart where they share a lane and an icon, which
        // topology.test.ts requires. A dashed frame was the other candidate and was
        // rejected: on this canvas a dash means "nothing flows" (reference edges)
        // and on the ladder a folded group, while every frame of the bridge's
        // traffic flows through this one.
        color: CATEGORICAL.purple.css,
        legend: {
            label: 'OVS bond',
            description: 'A port of an OVS bridge that aggregates NICs. No kernel device.'
        },
        // Read once into the context from each ovs-bridge's bridge.port (ovn-recon-1tw.1).
        // Not synthetic: the bond is reported, nested in its bridge, not derived.
        items: (ctx) => ctx.ovsBonds,
        id: (bond) => ovsBondNodeId(bond.bridge, bond.name),
        present: (bond, ctx) => {
            const states = ovsBondMemberStates(bond, ctx);
            const up = states.filter((state) => state === 'up').length;
            // The member count only when some are not up: that is when it says something.
            const partial = states.length > 0 && up < states.length ? `${up}/${states.length} up` : undefined;
            // With live bond/show state (ovn-recon-1tw.7), the count OVS has enabled, but
            // only when OVS disabled a member whose link is up: the one case the up count
            // reads as healthy. A disabled member that is down is already in "1/2 up".
            const runtime = liveOvsBondRuntime(bond.name, ctx);
            const disabledButUp = runtime?.members.some((member) => !member.enabled
                && ctx.interfaces.find((iface) => iface.name === member.name)?.state === 'up');
            const enabled = runtime && disabledButUp
                ? `${runtime.members.filter((member) => member.enabled).length}/${runtime.members.length} enabled`
                : undefined;
            return {
                label: bond.name,
                // nmstate's word for an interface is its type; this is OVS's own term.
                subtitle: 'ovs-bond',
                state: [bond.mode, partial, enabled].filter(Boolean).join(' · ') || undefined
            };
        },
        raw: (bond) => bond.raw,
        status: (bond, ctx) => ovsBondStatus(ovsBondMemberStates(bond, ctx)),
        edges: (bond, ctx, out) => {
            const id = ovsBondNodeId(bond.bridge, bond.name);
            const entry = `${bond.bridge}'s bridge.port entry ${bond.name}`;
            // A member NNS does not list has no node to draw from. It is not reported
            // as an unresolved reference: the bond's drawer lists it, marked, and
            // bond-degraded raises it as a finding.
            bond.members.filter((member) => member.present).forEach((member) => {
                const iface = ctx.interfaces.find((candidate) => candidate.name === member.name);
                const controller = iface?.controller || iface?.master;
                const own = controller === bond.bridge
                    ? `and ${member.name} reports controller: ${bond.bridge}`
                    : controller
                        ? `though ${member.name} reports controller: ${controller}`
                        : `though ${member.name} reports no controller`;
                out.named('ovs-bond-member', id, member.name, 'from', {
                    kind: 'membership',
                    provenance: 'observed',
                    rationale: `${member.name} is a member of OVS bond ${bond.name}: ${entry} lists it in `
                        + `link-aggregation.port, ${own}.`
                });
            });
            out.named('ovs-bond-port', id, bond.bridge, 'to', {
                kind: 'membership',
                provenance: 'observed',
                rationale: `${bond.name} is a port of ${bond.bridge}: ${bond.bridge}'s bridge.port lists it `
                    + 'with link-aggregation.'
            });
        }
    } as NodeTypeDescriptor<OvsBond>,
    interfaceType('vlan', 'vlan', 'vlan', <TagIcon />, CATEGORICAL.cyan.css, {
        label: 'VLAN',
        description: 'A tagged device on a base interface. MACVLAN devices draw here too.'
    }),
    // Shares the VLAN lane: both are devices layered on something to their left. The
    // icon and colour keep a tunnel endpoint tellable from a tag (ovn-recon-s3t.52).
    interfaceType('vxlan', 'vxlan', 'vlan', <ConnectedIcon />, CATEGORICAL.jade.css, {
        label: 'VXLAN',
        description: 'A tunnel endpoint, layered on the interface holding its local address.'
    }),
    interfaceType('bridge', 'bridge', 'bridge', <InfrastructureIcon />, CATEGORICAL.purple.css, {
        label: 'Bridge',
        description: 'An OVS bridge such as br-ex. A Linux bridge shows the Linux icon.'
    }),
    interfaceType('bridge-port', 'bridge-port', 'logical', <NetworkIcon />, CATEGORICAL.purple.css, {
        label: 'Bridge port',
        description: 'An OVS internal interface, such as an OVN management port. Hidden until you show hidden columns.'
    }),
    // Rendered in the grid at the foot of the canvas rather than in a lane.
    interfaceType('other', 'host-local', null, <NetworkIcon />, CATEGORICAL.gray.css, {
        label: 'Other interface',
        description: 'Loopback, veth and other host-local devices, in the grid at the foot of the canvas.'
    }),

    {
        type: 'ovn-mapping',
        kind: 'ovn-mapping',
        lane: 'l3',
        groupTitle: 'Physical Networks',
        icon: <RouteIcon />,
        color: CATEGORICAL.jade.css,
        legend: {
            label: 'Physical network',
            description: 'A physical network name, paired with a provider bridge by an OVN bridge mapping (ovn.bridge-mappings). Nothing flows through it.'
        },
        items: (ctx) => ctx.bridgeMappings,
        id: (mapping) => bridgeMappingNodeId(mapping.localnet),
        present: (mapping) => ({
            label: mapping.localnet,
            subtitle: 'Physical Network (OVN bridge mapping)',
            graphLabel: 'Physical Network',
            state: mapping.bridge ? `Bridge: ${mapping.bridge}` : undefined
        }),
        edges: (mapping, _ctx, out) => {
            out.named('bridge-mapping', bridgeMappingNodeId(mapping.localnet), mapping.bridge, 'from', {
                kind: 'reference',
                provenance: 'observed',
                rationale: `Physical network ${mapping.localnet} resolves to bridge ${mapping.bridge}: `
                    + 'ovn.bridge-mappings in NodeNetworkState. Nothing flows through the mapping; it is the name OVN uses for the bridge.'
            });
        }
    } as NodeTypeDescriptor<OvnBridgeMapping>,

    {
        type: 'vrf',
        kind: 'vrf',
        lane: 'l3',
        groupTitle: 'VRFs',
        gapBefore: 40,
        icon: <InfrastructureIcon />,
        color: CATEGORICAL.jade.css,
        legend: {
            label: 'VRF',
            description: 'A Linux VRF: its own routing table. A Primary network gets one per node.'
        },
        items: (ctx) => interfacesWithRole(ctx, 'vrf'),
        id: (vrf, ctx) => interfaceNodeId(vrf, ctx),
        present: (vrf) => {
            const details: string[] = [];
            if (vrf.vrf?.port) {
                details.push(Array.isArray(vrf.vrf.port) ? vrf.vrf.port.join(', ') : String(vrf.vrf.port));
            }
            if (vrf.vrf?.['route-table-id']) details.push(`Tbl ${vrf.vrf['route-table-id']}`);
            return {
                label: vrf.name,
                subtitle: 'VRF Interface',
                graphLabel: 'VRF',
                state: details.length > 0 ? details.join(' ') : vrf.state
            };
        },
        status: (vrf) => interfaceStatus(vrf.state),
        // BGP (ovn-recon-az0.2): a VRF a RouteAdvertisements advertises wears a badge,
        // coloured by the worst session among its peers; one nothing advertises stays
        // plain. Where FRR-K8s is not visible the badge only says the network is selected.
        badge: (vrf, ctx) => {
            const bgp = vrfBgpInContext(vrf, ctx);
            return bgp ? { text: 'BGP', tone: BGP_BADGE_TONE[bgp.health], title: bgpHealthText(bgp) } : undefined;
        },
        edges: (vrf, ctx, out) => {
            // Egress: the VRF's own route table names the interface its traffic leaves
            // by. Read, not assumed -- br-ex on a stock cluster, but the table decides
            // (ovn-recon-2h2). One edge per egress interface; the VRF's own ports are
            // not egress, they are where the traffic comes from.
            getVrfEgressInterfaces(vrf, ctx.nns).forEach((egress) => {
                const routes = egress.destinations.join(', ');
                out.named('vrf-egress', interfaceNodeId(vrf, ctx), egress.interfaceName, 'from', {
                    kind: 'layering',
                    provenance: 'observed',
                    rationale: `VRF ${vrf.name} routes ${routes} via ${egress.interfaceName}: `
                        + `routes.running in table ${egress.tableId} name next-hop-interface ${egress.interfaceName}.`
                });
            });
            // A Primary network and its side-effect VRF are one relationship even
            // with no RouteAdvertisement present (ovn-recon-s3t.28). The rationale
            // cites the signals that matched, since this is inferred rather than declared.
            const primary = findPrimaryNetworkForVrf(vrf, ctx.cudns, ctx.udns, ctx.interfaces, ctx.nads);
            if (primary) {
                const targetId = primary.kind === 'cudn'
                    ? cudnNodeId(primary.name)
                    : udnNodeId({ metadata: { namespace: primary.namespace, name: primary.name } });
                const network = primary.kind === 'cudn'
                    ? `CUDN ${primary.name}`
                    : `UDN ${primary.namespace}/${primary.name}`;
                const nameClause = primary.name === vrf.name
                    ? `Primary ${network} names this VRF`
                    : `Primary ${network} names this VRF (truncated to ${vrf.name})`;
                const subnetClause = primary.corroboration
                    ? `; port ${primary.corroboration.port} address ${primary.corroboration.address} `
                        + `lies inside its subnet ${primary.corroboration.subnet}`
                    : '; no port address falls inside its subnets';
                // Strongest evidence first (ovn-recon-s3t.57). A network that publishes
                // its own VRF name is declared; an ID read out of the VRF's name, or
                // the network's name on the VRF, is convention and stays inferred.
                const meaning: EdgeMeaning = primary.signals.includes('status')
                    ? {
                        kind: 'reference',
                        provenance: 'declared',
                        rationale: `Primary ${network} reports status.vrfName: ${vrf.name}${subnetClause}.`
                    }
                    : primary.signals.includes('network-id')
                        ? {
                            kind: 'reference',
                            provenance: 'inferred',
                            rationale: `VRF ${vrf.name} is named for network ID ${primary.networkId}, which `
                                + `NetworkAttachmentDefinition ${primary.nad?.namespace}/${primary.nad?.name} of Primary ${network} `
                                + `carries as ${NETWORK_ID_ANNOTATION}${subnetClause}. Inferred: the naming is an `
                                + 'OVN-Kubernetes implementation detail; NodeNetworkState does not record which network a VRF serves.'
                        }
                        : {
                            kind: 'reference',
                            provenance: 'inferred',
                            rationale: `${nameClause}${subnetClause}. Inferred: NodeNetworkState does not record which network a VRF serves.`
                        };
                out.edge(interfaceNodeId(vrf, ctx), targetId, 'primary-network', meaning);
            }
        }
    } as NodeTypeDescriptor<Interface>,


    {
        type: 'integration-bridge',
        kind: 'integration-bridge',
        // In the Bridges lane, as its own group: it IS a bridge, and a lane of
        // its own parked it on unrelated edges' sight-lines (ovn-recon-s3t.48).
        lane: 'bridge',
        groupTitle: 'Integration',
        gapBefore: 40,
        icon: <InfrastructureIcon />,
        // Not the bridges' purple: br-int shares their lane and icon, and is OVN's,
        // not the host's -- it takes the bridge mappings' jade.
        color: CATEGORICAL.jade.css,
        legend: {
            label: 'OVN integration bridge',
            description: 'br-int, where OVN attaches everything. Not reported by nmstate; drawn from the ports that name it.'
        },
        // OVN's flows decide what passes between br-int's ports; a highlight must
        // not guess by walking through it.
        opaque: true,
        // Synthesized: nmstate reports no br-int interface, only ports declaring
        // it as their controller (ovn-recon-s3t.46).
        items: (ctx) => (ctx.integrationBridge ? [ctx.integrationBridge] : []),
        id: (bridge) => integrationBridgeNodeId(bridge.name),
        present: (bridge) => ({
            label: bridge.name,
            subtitle: 'OVS Integration Bridge',
            graphLabel: 'OVN Integration',
            state: `${bridge.ports.length} ports`,
            isSynthetic: true
        }),
        edges: (bridge, ctx, out) => {
            const id = integrationBridgeNodeId(bridge.name);
            // One peer edge per provider bridge: the reciprocal patch.peer pair is
            // a virtual cable, and several pairs to one bridge are still one link.
            const providers = new Set<string>();
            bridge.ports.forEach((port) => {
                const peer = ctx.interfaces.find((iface) => iface.name === port.patch?.peer);
                if (!peer) return;
                const provider = peer.controller || peer.master;
                if (!provider || providers.has(provider)) return;
                providers.add(provider);
                out.named('patch-peer', id, provider, 'from', {
                    kind: 'peer',
                    provenance: 'observed',
                    rationale: `${bridge.name} port ${port.name} patches to ${peer.name}, a port of ${provider}: `
                        + 'patch.peer on both ends in NodeNetworkState.'
                });
            });
            // The uplink: a VRF's management port (ovn-k8s-mpX) is a port ON br-int.
            interfacesWithRole(ctx, 'vrf').forEach((vrf) => {
                const { brIntPorts } = getVrfConnectionInfo(vrf, ctx.interfaces);
                if (brIntPorts.length > 0) {
                    const names = brIntPorts.map((p) => p.name).join(', ');
                    out.edge(id, interfaceNodeId(vrf, ctx), 'management-port', {
                        kind: 'membership',
                        provenance: 'observed',
                        rationale: `${names} ${brIntPorts.length > 1 ? 'are ports' : 'is a port'} of both `
                            + `${bridge.name} (controller: ${bridge.name}) and VRF ${vrf.name} (vrf.port).`
                    });
                }
            });
        }
    } as NodeTypeDescriptor<IntegrationBridgeNode>,

    {
        type: 'cudn',
        kind: 'cudn',
        lane: 'networks',
        icon: <NetworkIcon />,
        color: CATEGORICAL.magenta.css,
        legend: {
            label: 'ClusterUserDefinedNetwork',
            description: 'A cluster-scoped network (CUDN), with its topology and subnets.'
        },
        items: (ctx) => ctx.cudns,
        id: (cudn) => cudnNodeId(cudn.metadata?.name),
        present: (cudn) => {
            const network = cudn.spec?.network;
            const topology = network?.topology || 'Unknown';
            let state = topology;
            if (topology === 'Localnet') {
                const vlan = network?.localnet?.vlan?.access?.id;
                if (vlan) state += ` VLAN ${vlan}`;
            } else if (topology === 'Layer2' || topology === 'Layer3') {
                const subnets = topology === 'Layer2' ? network?.layer2?.subnets : network?.layer3?.subnets;
                const formatted = formatSubnets(subnets);
                if (formatted) state += ` ${formatted}`;
            }
            return {
                label: cudn.metadata?.name || '',
                subtitle: `${topology} ClusterUserDefinedNetwork`,
                graphLabel: 'CUDN',
                state,
                resourceRef: resourceRefOf(cudn, 'ClusterUserDefinedNetwork')
            };
        },
        edges: (cudn, ctx, out) => {
            const name = cudn.metadata?.name;
            const physicalNetworkName = cudn.spec?.network?.localNet?.physicalNetworkName
                || cudn.spec?.network?.localnet?.physicalNetworkName;
            if (physicalNetworkName) {
                out.edge(bridgeMappingNodeId(physicalNetworkName), cudnNodeId(name), 'physical-network-name', {
                    kind: 'reference',
                    provenance: 'declared',
                    rationale: `CUDN ${name} declares spec.network.localnet.physicalNetworkName: ${physicalNetworkName}.`
                });
            }
            // An overlay (Layer2/Layer3) CUDN has no bridge mapping, so nothing above
            // ties it to the node. Its gateway's patch pair does: OVN-Kubernetes names
            // the pair after the network (ovn-recon-s3t.29). GATEWAY FORM ONLY -- a
            // Localnet CUDN's localnet-form pair reaches the bridge its mapping already
            // names, so a second line would draw one attachment twice; that pair is
            // corroboration, and is reported as a fact on the CUDN instead.
            findPatchPortsForCudn(name, ctx.cudns, ctx.interfaces).matched
                .filter((port) => port.form === 'gateway')
                .forEach((port) => {
                    out.named('patch-port-cudn', cudnNodeId(name), port.bridge, 'from', {
                        kind: 'reference',
                        provenance: 'inferred',
                        rationale: `CUDN ${name} reaches ${port.bridge} through patch port ${port.portName}: `
                            + `the port is on ${port.bridge} and its name embeds ${CUDN_NETWORK_PREFIX}${patchPortNetworkName(name || '')}, `
                            + 'this CUDN\'s name with dashes written as dots. Inferred: the naming is an '
                            + 'OVN-Kubernetes implementation detail, not something NodeNetworkState declares.'
                    });
                });
        }
    } as NodeTypeDescriptor<ClusterUserDefinedNetwork>,

    {
        type: 'udn',
        kind: 'udn',
        lane: 'networks',
        icon: <NetworkIcon />,
        // Shares the CUDN's lane and icon, so not its colour.
        color: CATEGORICAL.cyan.css,
        legend: {
            label: 'UserDefinedNetwork',
            description: 'A namespaced network (UDN), labelled with its namespace.'
        },
        items: (ctx) => ctx.udns,
        id: (udn) => udnNodeId(udn),
        present: (udn) => {
            const ns = udn.metadata?.namespace || '';
            const { topology, role } = getUdnTopologyAndRole(udn);
            return {
                label: udn.metadata?.name || '',
                subtitle: `UserDefinedNetwork · ${ns} · ${topology} · ${role}`,
                graphLabel: ns ? `UDN · ${ns}` : 'UDN',
                state: `${topology} · ${role}`,
                resourceRef: resourceRefOf(udn, 'UserDefinedNetwork')
            };
        }
    } as NodeTypeDescriptor<UserDefinedNetwork>,

    {
        type: 'attachment',
        kind: 'attachment',
        lane: 'attachments',
        icon: <MigrationIcon />,
        color: CATEGORICAL.violet.css,
        legend: {
            label: 'Attached namespaces',
            description: 'The namespaces a network is attached to, from its status.'
        },
        // Synthetic: built by the caller from CUDN status and UDN presence, so it is
        // supplied rather than derived from the context.
        items: (ctx) => ctx.attachmentNodes ?? [],
        id: (attachment) => attachmentNodeId(attachment),
        height: (attachment, defaultHeight) => {
            const chars = attachment.namespaces.join(', ').length;
            // Base height for icon and title, plus a line per ~25 characters.
            return Math.max(defaultHeight, 60 + Math.ceil(chars / 25) * 12 + 10);
        },
        present: (attachment) => ({
            label: attachment.name,
            subtitle: 'NetworkAttachmentDefinition',
            graphLabel: 'NAD',
            state: 'Namespaces:',
            namespaces: attachment.namespaces || [],
            isSynthetic: true
        }),
        detail: (attachment, box) => (
            <foreignObject x={10} y={60} width={box.width - 20} height={box.height - 70}>
                <div style={{ fontSize: '10px', color: 'var(--pf-t--global--text--color--subtle)', wordWrap: 'break-word', lineHeight: '1.2' }}>
                    {attachment.namespaces.join(', ')}
                </div>
            </foreignObject>
        ),
        edges: (attachment, _ctx, out) => {
            const count = attachment.namespaces.length;
            const plural = count === 1 ? 'namespace' : 'namespaces';
            out.edge(attachmentSourceNodeId(attachment), attachmentNodeId(attachment), 'attached-namespaces', {
                kind: 'membership',
                provenance: 'declared',
                rationale: attachment.cudn
                    ? `${count} ${plural} attached to CUDN ${attachment.cudn}, as listed in its NetworkCreated status condition.`
                    : `${count} ${plural} attached to UDN ${attachment.udn?.namespace}/${attachment.udn?.name}: `
                        + 'a UDN attaches the namespace it is created in.'
            });
        }
    } as NodeTypeDescriptor<AttachmentNode>,

    {
        type: 'nad',
        kind: 'nad',
        lane: 'nads',
        icon: <RouteIcon />,
        color: CATEGORICAL.violet.css,
        legend: {
            label: 'NetworkAttachmentDefinition',
            description: 'A NAD in a namespace. Hidden until you show Net Attach Defs.'
        },
        items: (ctx) => ctx.nads,
        id: (nad) => nadNodeId(nad),
        present: (nad) => {
            const config = parseNadConfig(nad.spec?.config);
            const nadType = typeof config?.type === 'string' ? config.type : undefined;
            return {
                label: nad.metadata?.name || '',
                subtitle: 'NetworkAttachmentDefinition',
                graphLabel: 'NAD',
                state: nadType ? `Type: ${nadType}` : undefined,
                resourceRef: resourceRefOf(nad, 'NetworkAttachmentDefinition')
            };
        },
        edges: (nad, ctx, out) => {
            const id = nadNodeId(nad);
            const nadName = nad.metadata?.name;
            const nadRef = `${nad.metadata?.namespace}/${nadName}`;
            const cudnName = findCudnNameForNad(nad, ctx.cudns);
            if (cudnName) {
                // A CUDN creates a NAD of its own name in each attached namespace; the
                // match here is by name (or the network name in spec.config), not by
                // an owner reference, so it stays inferred.
                const how = nadName === cudnName ? 'shares its name with' : 'names in spec.config the network of';
                out.edge(cudnNodeId(cudnName), id, 'cudn-created-nad', {
                    kind: 'reference',
                    provenance: 'inferred',
                    rationale: `NAD ${nadRef} ${how} CUDN ${cudnName}, which creates a NAD of its own name in each attached namespace.`
                });
            }

            const udnForNad = ctx.udns.find(
                (u) => u.metadata?.namespace === nad.metadata?.namespace
                    && u.metadata?.name === nad.metadata?.name
            );
            if (udnForNad) {
                out.edge(udnNodeId(udnForNad), id, 'udn-created-nad', {
                    kind: 'reference',
                    provenance: 'inferred',
                    rationale: `NAD ${nadRef} and UDN ${nadRef} share namespace and name; a UDN creates a NAD of its own name.`
                });
            }

            // An sriov NAD draws VFs from a pool; SriovNetworkNodeState says which PFs
            // carve that pool on this node (ovn-recon-s3t.66). The VFs themselves are
            // not nodes -- one handed to a pod has left the host -- so the PF is the end.
            const resource = getSriovNadResourceName(nad);
            findSriovPoolsForResource(ctx.sriovNodeState, resource).forEach((pool) => {
                const { group } = pool;
                out.named('sriov-pool', id, pool.pfName, 'from', {
                    kind: 'reference',
                    provenance: 'declared',
                    rationale: `NAD ${nadRef} attaches VFs from pool ${group.resourceName} `
                        + `(${SRIOV_RESOURCE_NAME_ANNOTATION}: ${resource}); SriovNetworkNodeState maps that pool to `
                        + `${describeVfIds(pool.vfIds)} of ${pool.pfName}`
                        + `${group.deviceType ? ` as ${group.deviceType}` : ''}`
                        + `${group.policyName ? `, per SriovNetworkNodePolicy ${group.policyName}` : ''}.`
                });
            });

            getNadUpstreamNodeIdsForEdges(nad, ctx.cudns).forEach((upstream) => {
                // Localnet references already arrive canonical; bridges arrive as names.
                if (upstream.startsWith('ovn:')) {
                    out.edge(upstream, id, 'nad-physical-network', {
                        kind: 'reference',
                        provenance: 'declared',
                        rationale: `NAD ${nadRef} spec.config names physicalNetworkName ${upstream.slice('ovn:'.length)}.`
                    });
                } else {
                    out.named('nad-bridge', id, upstream, 'from', {
                        kind: 'reference',
                        provenance: 'declared',
                        rationale: `NAD ${nadRef} spec.config is a bridge attachment naming bridge ${upstream}.`
                    });
                }
            });
        }
    } as NodeTypeDescriptor<NetworkAttachmentDefinition>,

    {
        type: 'lldp-neighbor',
        kind: 'lldp-neighbor',
        lane: 'lldp',
        icon: <PluggedIcon />,
        color: CATEGORICAL.gray.css,
        legend: {
            label: 'LLDP neighbour',
            description: 'The switch port at the far end of a NIC\'s cable, as heard over LLDP.'
        },
        items: (ctx) => ctx.lldpNeighbors ?? [],
        id: (neighbor) => neighbor.id,
        present: (neighbor) => {
            const details: string[] = [];
            if (neighbor.localInterface) details.push(`Local: ${neighbor.localInterface}`);
            if (neighbor.portId) details.push(`Port: ${neighbor.portId}`);
            return {
                label: neighbor.label || `LLDP Neighbor ${neighbor.neighborIndex + 1}`,
                subtitle: 'LLDP Neighbor',
                graphLabel: 'LLDP',
                state: details.join(' · ')
            };
        },
        edges: (neighbor, _ctx, out) => {
            const who = neighbor.systemName || neighbor.label;
            const port = neighbor.portId ? ` port ${neighbor.portId}` : '';
            out.named('lldp', neighbor.id, neighbor.localInterface, 'to', {
                kind: 'peer',
                provenance: 'observed',
                rationale: `${neighbor.localInterface} heard ${who}${port} over LLDP: lldp.neighbors in NodeNetworkState.`
            });
        }
    } as NodeTypeDescriptor<LldpNeighborNode>
];

const BY_TYPE = new Map(NODE_TYPES.map((d) => [d.type, d]));
export const descriptorFor = (type: NodeTypeId): AnyNodeTypeDescriptor | undefined =>
    BY_TYPE.get(type);

/** Descriptors drawing in a given lane, in table order. */
export const descriptorsInLane = (lane: string): AnyNodeTypeDescriptor[] =>
    NODE_TYPES.filter((d) => d.lane === lane);

/** Ids of every node the flow-path walk may enter but not pass through. */
export const opaqueNodeIds = (ctx: GraphContext): Set<string> =>
    new Set(
        NODE_TYPES.filter((d) => d.opaque)
            .flatMap((d) => d.items(ctx).map((item: unknown) => d.id(item, ctx)))
    );

/**
 * A few icons are keyed on the nmstate type rather than the node type, because all
 * interface roles share one descriptor family but draw different pictures.
 */
const INTERFACE_ICONS: Record<string, React.ReactNode> = {
    ethernet: <ResourcePoolIcon />,
    bond: <PficonVcenterIcon />,
    'linux-bridge': <LinuxIcon />,
    'ovs-bridge': <InfrastructureIcon />,
    'ovs-interface': <NetworkIcon />,
    vlan: <TagIcon />,
    'mac-vlan': <TagIcon />,
    vxlan: <ConnectedIcon />
};

export const iconFor = (descriptor: AnyNodeTypeDescriptor, item: unknown): React.ReactNode => {
    // A VF is `ethernet` to nmstate; its descriptor, not its type, says what to draw.
    if (descriptor.kind === 'interface' && descriptor.type !== 'sriov-vf') {
        const type = (item as Interface | undefined)?.type;
        return (type && INTERFACE_ICONS[type]) || descriptor.icon;
    }
    return descriptor.icon;
};

export type { NetworkColumnItem };
