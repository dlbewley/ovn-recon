import {
    CUDN_NETWORK_PREFIX,
    describeBond,
    describeOvsBond,
    EVPN_NETWORK_DEVICES,
    EVPN_VTEP_DEVICES,
    describeSriovNadSettings,
    describeSriovVfSettings,
    extractLldpNeighbors,
    getSriovNadOwner,
    getSriovNadResourceName,
    SRIOV_OWNER_REF_ANNOTATION,
    SRIOV_RESOURCE_NAME_ANNOTATION,
    findSriovParent,
    getSriovConfig,
    getSriovVfs,
    findEvpnNetworkForDevice,
    findPatchPortsForCudn,
    findPrimaryNetworkForVrf,
    findUnresolvedVrfNetworkId,
    findVtepForDevice,
    formatLabelSelector,
    formatOvsBondMembers,
    getCudnAssociatedNamespaces,
    getCudnsUsingVtep,
    getIpv4Addresses,
    getNadUpstreamNodeIds,
    getNetworkPatchPorts,
    getOtherNodeClaims,
    getPoliciesClaimingBridgeMapping,
    getPoliciesClaimingInterface,
    getRouteAdvertisementsMatchingCudn,
    NnsRoute,
    getRunningRoutes,
    getVrfConnectionInfo,
    getVrfRoutesForInterface,
    NETWORK_ID_ANNOTATION,
    NetworkPatchPort,
    NncpClaim,
    NODE_VTEPS_ANNOTATION,
    OvsBond,
    parseNadConfig,
    parsePatchPortName,
    EvpnNetworkRef,
    PrimaryNetworkMatch,
    resolvePatchPortCudn,
    UnresolvedVrfNetworkId,
    VrfMasqueradeRoute
} from '../components/nodeVisualizationSelectors';
import {
    ClusterUserDefinedNetwork,
    EvpnNetworkConfig,
    EvpnVrfConfig,
    Interface,
    NetworkAttachmentDefinition,
    OvsBondRuntimeMember,
    RouteAdvertisements,
    UserDefinedNetwork
} from '../types';
import {
    describeMasqueradeAddress,
    MASQUERADE_SUBNET_HELP,
    vrfManagementPortRoutes,
} from '../components/masqueradeHost';
import { ROUTES_FROM_KERNEL_NOTE, ROUTES_NOT_LISTED_NOTE } from '../components/kernelRoutes';
import { vrfBgpInContext } from './bgp';
import { vrfBgpFacts } from './bgpFacts';
import { vrfEvpnFacts, vrfEvpnInContext } from './evpn';
import { carriesExternalBridge, clusterManagedReason, isDefaultBridgeMapping, roleOf } from './classify';
import { GraphContext } from './context';
import { formatSubnets } from './subnets';
import { getVrfPorts } from './vrfPorts';
import { baseFacts } from './baseFacts';
import {
    describeVfIds, findSriovPoolForVf, findSriovPoolsForResource, getSriovVfPoolsForPf, getSriovVfState
} from './sriovNodeState';
import { getApiResourcePath, getNamespaceQueryPath, getProjectPath } from './links';
import { ovsBondNodeId, resolveInterfaceRef } from './ids';
import { isDegradedOvsBondRuntime, isLoadedOvsBondRuntime, LIVE_PROBE_FAILED } from './ovsBondRuntime';
import {
    AttachmentNode, Fact, FactItem, IntegrationBridgeNode, NodeKind, NodeKindDefinition,
    NodeViewModel, ResourceRef
} from './types';

/**
 * Per-kind drawer content as DATA (ovn-recon-s3t.12).
 *
 * Each kind exposes facts(node, ctx): a pure list of labelled values with
 * PROVENANCE -- observed, declared, or inferred -- rendered by the one shared
 * FactList. This replaced ~500 lines of per-kind DescriptionList JSX written
 * against `any`, none of which was testable.
 *
 * Provenance is the point. A recon tool infers a lot; the inferred facts carry
 * a hint naming the rule that produced them, so an operator debugging a
 * mismatch knows which claims to distrust.
 */

export const getUdnTopologyAndRole = (udn: UserDefinedNetwork): { topology: string; role: string } => {
    // UserDefinedNetworkSpec: topology, layer2, layer3 are at spec level (not spec.network)
    const topology = udn.spec?.topology || 'Unknown';
    const role =
        topology === 'Layer2' ? (udn.spec?.layer2?.role || 'Unknown')
            : topology === 'Layer3' ? (udn.spec?.layer3?.role || 'Unknown')
                : 'Unknown';
    return { topology, role };
};

const getMacAddress = (raw: unknown): string | undefined => {
    if (!raw || typeof raw !== 'object') {
        return undefined;
    }
    const record = raw as Record<string, unknown>;
    const macAddress = record.mac_address ?? record['mac-address'];
    return typeof macAddress === 'string' ? macAddress : undefined;
};

/** nmstate reports Mb/s. Not positive means the kernel does not know, as on a link that is down. */
const formatLinkSpeed = (mbps: unknown): string | undefined => {
    if (typeof mbps !== 'number' || !(mbps > 0)) {
        return undefined;
    }
    return mbps >= 1000 ? `${mbps / 1000} Gb/s` : `${mbps} Mb/s`;
};

/** Speed, duplex and auto-negotiation as one row: they are read together or not at all. */
const linkFacts = (raw: Interface): Fact[] => {
    const link = raw.ethernet;
    const autoNegotiation = link?.['auto-negotiation'];
    const parts = [
        formatLinkSpeed(link?.speed),
        // 'unknown' is ethtool's word for a link that is down; it is not worth a row.
        link?.duplex && link.duplex !== 'unknown' ? `${link.duplex} duplex` : undefined,
        typeof autoNegotiation === 'boolean' ? `auto-negotiation ${autoNegotiation ? 'on' : 'off'}` : undefined
    ].filter((part): part is string => Boolean(part));
    return parts.length > 0
        ? [{ label: 'Link', value: parts.join(' · '), provenance: 'observed' }]
        : [];
};

/**
 * The OVS bonds that name an interface as a member (ovn-recon-1tw.3). Normally
 * one; a bridge.port list naming a NIC in two bonds is a misconfiguration, and
 * each is reported rather than one picked.
 */
const ovsBondsOfMember = (name: string | undefined, ctx: GraphContext): OvsBond[] =>
    (name ? ctx.ovsBonds.filter((bond) => bond.members.some((member) => member.name === name)) : []);

/**
 * Shown only when it differs from the address in use, which is when it says something:
 * the NIC is answering to an address other than its own.
 */
const permanentMacFacts = (raw: Interface, macAddress: string | undefined, ctx: GraphContext): Fact[] => {
    const permanent = raw['permanent-mac-address'];
    if (typeof permanent !== 'string' || !permanent || !macAddress
        || permanent.toLowerCase() === macAddress.toLowerCase()) {
        return [];
    }
    const controllerName = raw.controller || raw.master;
    const bond = ctx.interfaces.find((iface) => iface.name === controllerName && iface.type === 'bond');
    // An OVS bond leaves its members' addresses alone (ovn-recon-1tw.3): the
    // shared-address explanation is a kernel bond's, and must not be borrowed.
    const ovsBond = bond ? undefined : ovsBondsOfMember(raw.name, ctx)[0];
    const hint = bond
        ? `The address the hardware reports. ${raw.name} is a member of bond ${bond.name}, and a bond gives `
            + 'its members a shared address, so the address in use differs.'
        : ovsBond
            ? `The address the hardware reports. ${raw.name} is a member of OVS bond ${ovsBond.name}, which does not `
                + 'change its members\' addresses, so the address in use was set by configuration.'
            : 'The address the hardware reports. The address in use differs, so it was set by configuration.';
    return [{ label: 'Permanent MAC', value: permanent, provenance: 'observed', hint }];
};

/**
 * The OVS bond an interface belongs to (ovn-recon-1tw.3). The member itself
 * reports only `controller: <bridge>`; the bond is read from the bridge's
 * bridge.port entry, so the drawer says where, lest the bridge be taken for the
 * member's direct parent.
 */
const ovsBondMemberFacts = (raw: Interface | undefined, ctx: GraphContext): Fact[] => {
    const bonds = ovsBondsOfMember(raw?.name, ctx);
    if (!raw || bonds.length === 0) return [];
    const controller = raw.controller || raw.master;
    return [{
        // A kernel bond enslaved to an OVS bond already has a Bond row of its
        // own, and the drawer keys its rows by label.
        label: raw.type === 'bond' ? 'OVS bond' : 'Bond',
        // Links to the bond's own node (ovn-recon-1tw.2), which holds its mode and members.
        value: bonds.map((bond) => ({
            text: `Member of OVS bond ${bond.name} on ${bond.bridge}${bond.mode ? ` (${bond.mode})` : ''}`,
            node: ovsBondNodeId(bond.bridge, bond.name)
        })),
        provenance: 'observed',
        hint: `Read from ${bonds.map((bond) => `${bond.bridge}'s bridge.port entry ${bond.name}`).join(' and ')}, `
            + `whose link-aggregation.port lists ${raw.name}. `
            + (controller ? `${raw.name} itself reports only controller: ${controller}.` : `${raw.name} itself names no bond.`)
    }];
};

/**
 * Three states, because they mean different things: off, on with nobody answering,
 * and on with a neighbour. An interface that does not report lldp at all says nothing.
 */
const lldpFacts = (raw: Interface): Fact[] => {
    if (!raw.lldp || typeof raw.lldp.enabled !== 'boolean') {
        return [];
    }
    if (!raw.lldp.enabled) {
        return [{ label: 'LLDP', value: 'Disabled', provenance: 'observed' }];
    }
    const neighbors = extractLldpNeighbors([raw]);
    if (neighbors.length === 0) {
        return [{
            label: 'LLDP',
            value: 'Enabled, no neighbors heard',
            provenance: 'observed',
            hint: 'lldp.enabled is true, but NodeNetworkState lists no neighbor on this interface.'
        }];
    }
    const texts = neighbors.map((neighbor) => (
        neighbor.portId ? `${neighbor.label}, ${neighbor.portId}` : neighbor.label
    ));
    return [{
        label: 'LLDP',
        // Two neighbours answering with the same name and port would be one line twice.
        value: Array.from(new Set(texts)).map((text) => ({ text })),
        provenance: 'observed',
        hint: 'lldp.enabled is true. Each entry is a neighbor heard on this interface: its system name and port. '
            + 'Turn on "Show LLDP neighbors" to draw them.'
    }];
};

/**
 * What a physical function has carved out of itself. Each VF is listed whether or not
 * it is a host interface: one that is not has gone somewhere nmstate cannot follow,
 * and that absence is the fact an operator is usually after.
 */
const sriovPfFacts = (raw: Interface, ctx: GraphContext): Fact[] => {
    const sriov = getSriovConfig(raw);
    if (!sriov) {
        return [];
    }
    const vfs = getSriovVfs(raw);
    const total = typeof sriov['total-vfs'] === 'number' ? sriov['total-vfs'] : vfs.length;
    const max = typeof sriov['max-vfs'] === 'number' ? sriov['max-vfs'] : undefined;
    const capacity = total === 0
        ? `Capable, no VFs configured${max != null ? ` (max ${max})` : ''}`
        : `${total}${max != null ? ` of ${max}` : ''} VF${total === 1 ? '' : 's'} configured`;
    const nodeState = ctx.sriovNodeState;
    const items: FactItem[] = [
        { text: capacity },
        ...(sriov['drivers-autoprobe'] === false ? [{ text: 'Driver autoprobe off: new VFs get no host driver' }] : []),
        ...vfs.map((vf) => {
            const name = vf['iface-name'];
            // What the operator knows about this VF that nmstate does not: the driver
            // it is bound to and the pool it was carved for.
            const vfState = getSriovVfState(nodeState, raw.name, vf.id);
            const pool = findSriovPoolForVf(nodeState, raw.name, vf.id);
            const where = name
                ? name
                : vfState?.driver
                    ? `${vfState.driver}${vfState.pciAddress ? ` at ${vfState.pciAddress}` : ''}`
                    : `no host interface${vf['mac-address'] ? ` (${vf['mac-address']})` : ''}`;
            return {
                text: [
                    `VF ${vf.id}: ${where}`,
                    ...(pool?.group.resourceName ? [`pool ${pool.group.resourceName}`] : []),
                    ...describeSriovVfSettings(vf)
                ].join(' · ')
            };
        })
    ];
    const pools = getSriovVfPoolsForPf(nodeState, raw.name);
    return [
        {
            label: 'SR-IOV',
            value: items,
            provenance: 'observed',
            hint: nodeState
                ? 'ethernet.sr-iov in NodeNetworkState, with each VF\'s driver and pool from SriovNetworkNodeState. '
                    + 'A VF bound to vfio-pci is passed through to a VM or a userspace driver; a VF with no host '
                    + 'interface and no driver has been moved into a pod\'s network namespace.'
                : 'ethernet.sr-iov in NodeNetworkState. A VF with no host interface has been moved into a pod\'s '
                    + 'network namespace or bound to a userspace driver such as vfio-pci; nmstate sees only that it left.'
        },
        ...(pools.length > 0
            ? [{
                label: 'VF Pools',
                value: pools.map((pool) => ({
                    text: `${pool.group.resourceName ?? 'unnamed'}: ${describeVfIds(pool.vfIds)}`
                        + `${pool.group.deviceType ? `, ${pool.group.deviceType}` : ''}`
                        + `${pool.group.policyName ? ` (policy ${pool.group.policyName})` : ''}`,
                    ...(pool.group.policyName ? { ref: sriovPolicyRef(pool.group.policyName) } : {})
                })),
                provenance: 'declared' as const,
                hint: 'spec.interfaces[].vfGroups in SriovNetworkNodeState: how the SR-IOV Network Operator split this '
                    + 'PF\'s VFs into device-plugin resources, and which SriovNetworkNodePolicy asked for each.'
            }]
            : [])
    ];
};

/** Which physical function this VF was carved out of, by that PF's own report. */
const sriovVfFacts = (raw: Interface, ctx: GraphContext): Fact[] => {
    const parent = findSriovParent(raw.name, ctx.interfaces);
    if (!parent) {
        return [];
    }
    const pool = findSriovPoolForVf(ctx.sriovNodeState, parent.pf.name, parent.vf.id);
    return [{
        label: 'SR-IOV VF',
        value: [
            { text: `VF ${parent.vf.id} of ${parent.pf.name}` },
            ...(pool?.group.resourceName
                ? [{
                    text: `pool ${pool.group.resourceName}${pool.group.deviceType ? ` (${pool.group.deviceType})` : ''}`,
                    ...(pool.group.policyName ? { ref: sriovPolicyRef(pool.group.policyName) } : {})
                }]
                : []),
            ...describeSriovVfSettings(parent.vf).map((text) => ({ text }))
        ],
        provenance: 'observed',
        hint: `ethernet.sr-iov.vfs[${parent.vf.id}].iface-name on ${parent.pf.name} is ${raw.name}. `
            + 'The settings are the PF\'s, which decide what the VF may do.'
            + (pool ? ' The pool is from SriovNetworkNodeState.' : '')
    }];
};

/** Where the device sits on the bus, and the other names udev gave it. */
const hardwareIdentityFacts = (raw: Interface): Fact[] => {
    const altNames = (Array.isArray(raw['alt-names']) ? raw['alt-names'] : [])
        .map((entry) => entry?.name)
        .filter((name): name is string => typeof name === 'string' && name.length > 0);
    return [
        ...(typeof raw['pci-address'] === 'string' && raw['pci-address']
            ? [{ label: 'PCI Address', value: raw['pci-address'], provenance: 'observed' } as Fact]
            : []),
        ...(altNames.length > 0
            ? [{ label: 'Alternative Names', value: altNames.join(', '), provenance: 'observed' } as Fact]
            : [])
    ];
};

const getAttachmentNamespaces = (node: NodeViewModel): string[] => (
    Array.from(
        new Set(
            (node.namespaces || [])
                .map((ns) => ns?.trim())
                .filter((ns): ns is string => Boolean(ns))
        )
    )
);

const getAttachmentNadRefs = (node: NodeViewModel, ctx: GraphContext): Array<{ namespace: string; name: string }> => {
    const nadName = node.label?.trim();
    if (!nadName) {
        return [];
    }
    const namespaces = new Set(getAttachmentNamespaces(node));
    const refs = ctx.nads
        .filter((nad) => {
            const namespace = nad.metadata?.namespace || '';
            return namespaces.has(namespace) && nad.metadata?.name === nadName;
        })
        .map((nad) => ({
            namespace: nad.metadata?.namespace || '',
            name: nad.metadata?.name || ''
        }))
        .filter((ref) => ref.namespace && ref.name);
    return Array.from(new Map(refs.map((ref) => [`${ref.namespace}/${ref.name}`, ref])).values());
};

const cudnRef = (name: string): ResourceRef => ({
    apiVersion: 'k8s.ovn.org/v1', kind: 'ClusterUserDefinedNetwork', name
});

const raRef = (name: string): ResourceRef => ({
    apiVersion: 'k8s.ovn.org/v1', kind: 'RouteAdvertisements', name
});

const nadRef = (namespace: string, name: string): ResourceRef => ({
    apiVersion: 'k8s.cni.cncf.io/v1', kind: 'NetworkAttachmentDefinition', name, namespace
});

/** The operator's policies live in its own namespace. */
const SRIOV_OPERATOR_NAMESPACE = 'openshift-sriov-network-operator';

const sriovPolicyRef = (name: string): ResourceRef => ({
    apiVersion: 'sriovnetwork.openshift.io/v1', kind: 'SriovNetworkNodePolicy', name, namespace: SRIOV_OPERATOR_NAMESPACE
});

/** Cluster-scoped, so no namespace. */
const vtepRef = (name: string): ResourceRef => ({
    apiVersion: 'k8s.ovn.org/v1', kind: 'VTEP', name
});

const udnRef = (namespace: string, name: string): ResourceRef => ({
    apiVersion: 'k8s.ovn.org/v1', kind: 'UserDefinedNetwork', name, namespace
});

/**
 * Kernel routes leaving through this device, from every table (ovn-recon-dp7.2).
 * Omitted when there are none. The table is built from all running routes and
 * narrowed to this device afterwards, so an ECMP route shows all its next hops
 * and a default route's preferred mark reflects the whole table.
 */
/**
 * The node's routes as the drawers draw them (ovn-recon-az0.3): the collector's read
 * of the kernel where the context holds a live one, else NodeNetworkState's.
 */
const routesInContext = (ctx: GraphContext): NnsRoute[] => ctx.nodeRouting?.routes ?? getRunningRoutes(ctx.nns);

const routesViaFacts = (raw: Interface | undefined, ctx: GraphContext): Fact[] => {
    const name = raw?.name || '';
    const routes = routesInContext(ctx);
    if (!routes.some((route) => route.nextHopInterface === name)) return [];
    return [{
        label: 'Routes via this interface',
        value: { table: 'kernel-routes', routes, viaInterface: name },
        provenance: 'observed',
        hint: ctx.nodeRouting?.routes
            ? `Kernel routes whose next hop leaves through ${name}, from every route table. ${ROUTES_FROM_KERNEL_NOTE}`
            : `NNS routes.running entries whose next-hop-interface is ${name}, from every route table.`
    }];
};

const getBridgePortNames = (raw: Interface | undefined): string[] => {
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    const anyRaw = raw as any;
    const rawPorts = anyRaw?.bridge?.port || anyRaw?.bridge?.ports || anyRaw?.ports || [];
    if (!Array.isArray(rawPorts)) return [];
    return rawPorts
        .map((port: unknown) => {
            if (typeof port === 'string') return port;
            if (port && typeof port === 'object' && 'name' in (port as Record<string, unknown>)) {
                const name = (port as Record<string, unknown>).name;
                return typeof name === 'string' ? name : '';
            }
            return '';
        })
        .filter(Boolean);
};

/** nmstate types of a port that carries the bridge's traffic off the node. */
const UPLINK_TYPES = new Set(['ethernet', 'bond', 'vlan', 'team']);

/**
 * A bridge's ports by role (ovn-recon-dp7.1): every port lands in exactly one.
 * An OVS bond's members are not ports of the bridge but interfaces of the bond's
 * port, so they land in `bonds` with it, not in `uplinks` (ovn-recon-1tw.3).
 */
export interface BridgePortGroups {
    /** Uplinks that are interfaces of their own: a NIC, a kernel bond, a VLAN, a team. */
    uplinks: string[];
    /**
     * OVS bonds on this bridge (ovn-recon-1tw.3), each standing for its port entry
     * and all of its members. The drawer lists them as uplinks.
     */
    bonds: OvsBond[];
    /**
     * The bridge's internal ports: the one named as the bridge is, then any
     * other non-patch ovs-interface on it. An NNCP can give a bridge an
     * internal interface of another name (ovs-br1 on br-vmdata, ovn-recon-1tw.6),
     * and a bridge can carry several.
     */
    internal: string[];
    /** Network patch ports on this bridge, as parsed from their names. */
    patches: NetworkPatchPort[];
    other: string[];
}

/**
 * An OVS internal port that is not named after its bridge (ovn-recon-1tw.6):
 * nmstate reports it as an ovs-interface, the type it gives every OVS internal
 * port. A patch port is one too, so one carrying a `patch` peer or named as
 * OVN names patch ports is left where it was grouped before (Patch Ports when
 * getNetworkPatchPorts places it on this bridge, Other Ports when not). State
 * is not consulted: an internal port nmstate leaves at state: ignore
 * (ovn-k8s-mp0 on br-int) is still internal.
 */
const isInternalPort = (name: string, ctx: GraphContext): boolean =>
    !parsePatchPortName(name)
    && ctx.interfaces.some((iface) => iface.name === name && iface.type === 'ovs-interface' && !iface.patch);

export const groupBridgePorts = (raw: Interface, ctx: GraphContext): BridgePortGroups => {
    // The bridge's own port list, then any port that names the bridge as its
    // controller but is missing from that list (nmstate can leave an
    // OVN-created patch port out of bridge.port), so no port goes unlisted.
    const listed = getBridgePortNames(raw);
    const byController = ctx.interfaces
        .filter((iface) => iface !== raw && (iface.controller || iface.master) === raw.name)
        .map((iface) => iface.name);
    const names = [...new Set([...listed, ...byController])];
    const patchByName = new Map(
        getNetworkPatchPorts(ctx.interfaces)
            .filter((port) => port.bridge === raw.name)
            .map((port) => [port.portName, port])
    );
    // An OVS bond is reported only as a bridge.port entry, and its members only
    // as `controller: <bridge>` (ovn-recon-1tw.3), so both its name and its
    // members' names reach this list; the bond takes all of them.
    const bonds = ctx.ovsBonds.filter((bond) => bond.bridge === raw.name);
    const bonded = new Set(bonds.flatMap((bond) => [bond.name, ...bond.members.map((member) => member.name)]));
    const groups: BridgePortGroups = { uplinks: [], bonds, internal: [], patches: [], other: [] };
    names.forEach((name) => {
        if (bonded.has(name)) return;
        const patch = patchByName.get(name);
        const iface = ctx.interfaces.find((candidate) => candidate.name === name);
        if (name === raw.name) groups.internal.push(name);
        else if (patch) groups.patches.push(patch);
        else if (isInternalPort(name, ctx)) groups.internal.push(name);
        else if (iface && UPLINK_TYPES.has(iface.type)) groups.uplinks.push(name);
        else groups.other.push(name);
    });
    // The port named after the bridge first, as the drawer always showed it.
    groups.internal.sort((a, b) => Number(b === raw.name) - Number(a === raw.name));
    return groups;
};

/** What a patch pair is for, without the bridge: the drawer is the bridge's. */
const patchNetworkItem = (port: NetworkPatchPort, ctx: GraphContext): FactItem => {
    const suffix = port.form === 'localnet' ? ' (localnet)' : '';
    if (port.isDefaultNetwork) return { text: `cluster default network${suffix}`, detail: port.portName };
    const cudnName = resolvePatchPortCudn(port, ctx.cudns);
    if (cudnName) return { text: `CUDN ${cudnName}${suffix}`, ref: cudnRef(cudnName), detail: port.portName };
    return { text: `network ${port.networkName}${suffix}`, detail: port.portName };
};

/**
 * A bridge's ports grouped by role, where a flat list of raw names used to
 * be: the uplink, the bridge's internal ports with their addresses, the patch
 * ports labelled with the network each serves, and the rest. Then the bridge
 * mappings that name the bridge.
 */
const bridgePortFacts = (raw: Interface, ctx: GraphContext): Fact[] => {
    const groups = groupBridgePorts(raw, ctx);
    // The bridge's own internal port shares its name with the ovs-bridge
    // entry, so the address is read from the entry that is not the bridge.
    const internalItem = (name: string): FactItem => {
        const iface = ctx.interfaces.find((candidate) => candidate.name === name && candidate !== raw)
            ?? ctx.interfaces.find((candidate) => candidate.name === name);
        const addresses = iface ? getIpv4Addresses(iface) : [];
        // br-ex's host masquerade address says what it is for (ovn-recon-2n6.4).
        const labelled = addresses.map((address) => {
            const role = describeMasqueradeAddress(address, ctx.masqueradeSubnets);
            return role ? `${address} (${role})` : address;
        });
        return { text: name, detail: labelled.length > 0 ? labelled.join(', ') : '(no address)' };
    };
    const mappings = ctx.bridgeMappings.filter((mapping) => mapping.bridge === raw.name);
    const hasPorts = groups.uplinks.length + groups.bonds.length + groups.internal.length + groups.patches.length
        + groups.other.length > 0;
    if (!hasPorts) {
        return [{ label: 'Ports', value: [], provenance: 'observed', emptyText: 'No bridge ports reported in NNS.' }];
    }
    // An OVS bond is the uplink in place of its members (ovn-recon-1tw.3), and
    // links to its own node, drawn between them and the bridge (ovn-recon-1tw.2).
    const bondItem = (bond: OvsBond): FactItem => ({
        text: bond.name,
        node: ovsBondNodeId(bond.bridge, bond.name),
        detail: `OVS bond${bond.mode ? `, ${bond.mode}` : ''}: `
            + (bond.members.length > 0 ? formatOvsBondMembers(bond) : 'no members reported')
    });
    return [
        {
            label: 'Uplink',
            value: [...groups.bonds.map(bondItem), ...groups.uplinks.map((text) => ({ text }))],
            provenance: 'observed',
            ...(groups.bonds.length > 0
                ? {
                    hint: `${groups.bonds.map((bond) => bond.name).join(', ')}: read from ${raw.name}'s bridge.port, `
                        + 'whose link-aggregation names the members. nmstate reports no interface for an OVS bond, '
                        + 'and ip link does not show one; ovs-appctl bond/show holds its runtime state.'
                }
                : {})
        },
        ...(groups.internal.length > 0
            ? [{
                label: groups.internal.length === 1 ? 'Internal Port' : 'Internal Ports',
                value: groups.internal.map(internalItem),
                provenance: 'observed'
            } as Fact]
            : []),
        {
            label: 'Patch Ports',
            value: groups.patches.map((port) => patchNetworkItem(port, ctx)),
            provenance: 'inferred',
            hint: PATCHED_NETWORKS_HINT
        },
        { label: 'Other Ports', value: groups.other.map((text) => ({ text })), provenance: 'observed' },
        {
            label: 'Physical Networks',
            value: mappings.map((mapping) => ({ text: mapping.localnet })),
            provenance: 'observed'
        }
    ];
};

/**
 * Type rows link to the console's API resource reference page for the kind --
 * the version-proof 'learn more' (ovn-recon-s3t.39). Interface-family kinds
 * link to NodeNetworkState, the resource their data is read from.
 */
const NNS_API = getApiResourcePath('nmstate.io/v1beta1', 'NodeNetworkState');
const CUDN_API = getApiResourcePath('k8s.ovn.org/v1', 'ClusterUserDefinedNetwork');
const UDN_API = getApiResourcePath('k8s.ovn.org/v1', 'UserDefinedNetwork');
const NAD_API = getApiResourcePath('k8s.cni.cncf.io/v1', 'NetworkAttachmentDefinition');

const nncpRef = (name: string): ResourceRef => ({
    apiVersion: 'nmstate.io/v1', kind: 'NodeNetworkConfigurationPolicy', name
});

/**
 * Which NNCP configured this thing -- from 'what is this' to 'where do I
 * change it' (ovn-recon-s3t.34). Derived from this node's enactments, whose
 * desiredState RECORDS what each policy applied, so a claim is observed.
 *
 * Zero claims says only that no policy existing today claims it on this node
 * (ovn-recon-y4r). It is not evidence of who made it: enactments go away when the
 * policy is deleted or stops selecting the node, while nmstate leaves what the
 * policy applied in place. So an owner is named only where the thing itself
 * identifies one, and otherwise the hint lists the possibilities, with
 * any policy that configures the same name on other nodes. With no enactments at
 * all (no nmstate operator, or an imported NNS) no fact is emitted.
 */
const configuredByFacts = (claims: NncpClaim[], ctx: GraphContext, unclaimed: () => Fact): Fact[] => {
    if (ctx.enactments.length === 0) {
        return [];
    }
    if (claims.length === 0) {
        return [unclaimed()];
    }
    return [{
        label: 'Configured By',
        value: [
            ...claims.map((claim): FactItem => ({
                // A policy that is Failing or Progressing is worth seeing, not just its name.
                text: claim.status === 'Available' ? claim.policyName : `${claim.policyName} — ${claim.status}`,
                ref: nncpRef(claim.policyName)
            })),
            ...(claims.length > 1
                ? [{ text: '⚠ claimed by more than one policy — configuration overlap' }]
                : [])
        ],
        provenance: 'observed',
        hint: configuredByHint(claims)
    }];
};

/**
 * Where the enactment names the interface: as an interface of its own, or only as
 * a member of an OVS bond in a bridge's port list (ovn-recon-1tw.8), which a
 * reader would otherwise look for in vain among the policy's interfaces.
 */
const configuredByHint = (claims: NncpClaim[]): string => {
    const viaBond = claims.filter((claim) => claim.viaOvsBond);
    const direct = 'This node\'s enactment for the policy lists it in the applied desiredState.';
    if (viaBond.length === 0) return direct;
    const where = viaBond
        .map(({ policyName, viaOvsBond }) => `${policyName} names it as a member of OVS bond ${viaOvsBond?.bond} `
            + `in ${viaOvsBond?.bridge}'s bridge.port`)
        .join('; ');
    return `${where}, in this node's applied desiredState: the policy enslaves it without listing it as an `
        + `interface of its own.${viaBond.length < claims.length ? ` ${direct}` : ''}`;
};

const managedByOvnKubernetes = (reason: string): Fact => ({
    label: 'Configured By',
    value: 'No policy — managed by OVN-Kubernetes',
    provenance: 'inferred',
    hint: `${reason} No NodeNetworkConfigurationEnactment on this node lists it.`
});

const NO_CURRENT_POLICY = 'No current policy';
const NOT_LISTED = 'No NodeNetworkConfigurationEnactment on this node lists it. ';

/** Unclaimed, and nothing identifies an owner: what that can mean, and never a guess at which. */
const noCurrentPolicy = (
    subject: { interfaceName: string } | { localnet: string },
    ctx: GraphContext,
    advice: string
): Fact => {
    const elsewhere = getOtherNodeClaims(subject, ctx.otherNodeEnactments);
    return {
        label: 'Configured By',
        value: elsewhere.length === 0
            ? NO_CURRENT_POLICY
            : [
                { text: NO_CURRENT_POLICY },
                ...elsewhere.map(({ policyName, nodeCount }): FactItem => ({
                    text: policyName,
                    ref: nncpRef(policyName),
                    detail: `configures the same name on ${nodeCount} other node${nodeCount === 1 ? '' : 's'}, not on this one`
                }))
            ],
        provenance: 'inferred',
        hint: NOT_LISTED
            + 'Enactments exist only while their policy does, and nmstate leaves the configuration in place when the '
            + 'policy is deleted, edited or stops selecting the node. So this may be left over from such a policy, or '
            + 'have been configured outside nmstate: at install time, by a MachineConfig or by hand.'
            + (advice ? ` ${advice}` : '')
    };
};

/** Configured By for an interface; `ownerReason` is what the caller knows that its name does not show. */
const interfaceConfiguredByFacts = (
    raw: Interface | undefined,
    ctx: GraphContext,
    ownerReason?: string
): Fact[] => {
    const name = raw?.name || '';
    return configuredByFacts(getPoliciesClaimingInterface(name, ctx.enactments), ctx, () => {
        const reason = ownerReason || (raw && clusterManagedReason(raw, ctx));
        if (reason) return managedByOvnKubernetes(reason);
        const role = raw && roleOf(raw, ctx);
        // Devices that are there with or without a policy: only their settings could be left over.
        if (role === 'physical' || role === 'sriov-vf') {
            return {
                label: 'Configured By',
                value: NO_CURRENT_POLICY,
                provenance: 'inferred',
                hint: `${NOT_LISTED}The device itself does not come from a policy, but settings applied by a policy `
                    + 'that has since been deleted would still be in place.'
            };
        }
        if (role === 'host-local') {
            return {
                label: 'Configured By',
                value: NO_CURRENT_POLICY,
                provenance: 'inferred',
                hint: `${NOT_LISTED}Loopback and veth devices are normally made by the kernel or for a pod, not by a policy.`
            };
        }
        return noCurrentPolicy({ interfaceName: name }, ctx, carriesExternalBridge(name, ctx)
            ? 'br-ex reaches the network through it, so do not remove it.'
            : 'If nothing needs it, a policy that sets it to state: absent removes it.');
    });
};

/**
 * The patch-port naming heuristic (ovn-recon-s3t.29). OVN-Kubernetes builds a patch
 * port's name from the network it serves; nothing in NodeNetworkState or the CUDN
 * declares the link, so every fact resting on it is inferred and says so.
 */
const PATCH_NAME_RULE =
    `a CUDN's network is ${CUDN_NETWORK_PREFIX}<name> with dashes written as dots. `
    + 'The naming is an OVN-Kubernetes implementation detail and the dash-to-dot step '
    + 'cannot be undone, so a port name that fits two CUDNs is matched to neither.';

const PATCHED_NETWORKS_HINT =
    'Read out of the patch port names on the provider side: a pair naming no network is the '
    + 'cluster default network\'s, <network>_ovn_localnet_port is a Localnet network\'s, and '
    + PATCH_NAME_RULE;

/**
 * The patch pair(s) OVN-Kubernetes built for a CUDN on this node.
 *
 * For an overlay CUDN this is the only thing tying it to a bridge, and the graph
 * draws it. For a Localnet CUDN the pair reaches the bridge its bridge mapping
 * already names, so it is CORROBORATION of the declared Physical Network rather
 * than a second link: the fact says whether the two agree, and a disagreement is
 * the finding. No pair, no fact -- its absence proves nothing about the network.
 */
const cudnPatchPortFacts = (cudn: ClusterUserDefinedNetwork | undefined, ctx: GraphContext): Fact[] => {
    const { matched, ambiguous } = findPatchPortsForCudn(cudn?.metadata?.name, ctx.cudns, ctx.interfaces);
    if (matched.length === 0 && ambiguous.length === 0) return [];
    const physicalNetworkName = cudn?.spec?.network?.localNet?.physicalNetworkName
        || cudn?.spec?.network?.localnet?.physicalNetworkName;
    const mapping = ctx.bridgeMappings.find((m) => m.localnet === physicalNetworkName);

    return [{
        label: 'Patch Ports',
        value: [
            ...matched.flatMap((port): FactItem[] => [
                { text: `${port.bridge}: ${port.portName}${port.peerName ? ` ↔ ${port.peerName}` : ''}` },
                ...(port.form === 'localnet' && mapping
                    ? [{
                        text: mapping.bridge === port.bridge
                            ? `Agrees with bridge mapping ${mapping.localnet} → ${mapping.bridge}`
                            : `⚠ bridge mapping ${mapping.localnet} names ${mapping.bridge}, not ${port.bridge}`
                    }]
                    : [])
            ]),
            ...ambiguous.map(({ port, candidates }): FactItem => ({
                text: `⚠ ${port.portName} on ${port.bridge} fits ${candidates.join(' and ')} alike — matched to neither`
            }))
        ],
        provenance: 'inferred',
        hint: `Matched by name: OVN-Kubernetes names a network's patch ports after it, and ${PATCH_NAME_RULE} `
            + 'An overlay network\'s pair is its gateway onto a provider bridge; a Localnet network\'s pair '
            + 'reaches the bridge its physical network maps to, corroborating that mapping.'
    }];
};

/** What a patch pair's name says it carries, for the integration bridge's drawer. */
const patchedNetworkItem = (port: NetworkPatchPort, ctx: GraphContext): FactItem => {
    const where = port.bridge ?? 'no bridge';
    const suffix = `${port.form === 'localnet' ? ' (localnet)' : ''}`
        + `${port.bridge ? '' : ` — ${port.portName} is on no bridge`}`;
    if (port.isDefaultNetwork) return { text: `${where}: cluster default network${suffix}` };
    const cudnName = resolvePatchPortCudn(port, ctx.cudns);
    if (cudnName) return { text: `${where}: CUDN ${cudnName}${suffix}`, ref: cudnRef(cudnName) };
    return { text: `${where}: network ${port.networkName}${suffix}` };
};

/** A CUDN's EVPN VRFs as one phrase: `MAC-VRF VNI 10010 (RT 65002:10010)`. */
const evpnVrfText = (evpn: EvpnNetworkConfig | undefined): string => {
    const describe = (label: string, vrf: EvpnVrfConfig | undefined): string[] => (vrf
        ? [`${label}${vrf.vni != null ? ` VNI ${vrf.vni}` : ''}${vrf.routeTarget ? ` (RT ${vrf.routeTarget})` : ''}`]
        : []);
    return [...describe('MAC-VRF', evpn?.macVRF), ...describe('IP-VRF', evpn?.ipVRF)].join(', ');
};

/**
 * The VTEP an EVPN bridge or VXLAN device was created for (ovn-recon-s3t.53).
 *
 * The link is the device's NAME: OVN-Kubernetes derives it from the VTEP name, and
 * nothing in NodeNetworkState says so -- inferred, with the rule in the hint. One thing
 * can lift it: the Node's k8s.ovn.org/vteps annotation records the address discovered
 * for each VTEP, and when that equals a VXLAN device's own vxlan.local the two agree
 * without any appeal to naming. A disagreement is the finding, and is flagged.
 *
 * No known VTEP name fits the device, no fact: before EVPN, and for an NNS read
 * without its cluster, the drawer is exactly what it was.
 */
const evpnVtepFacts = (raw: Interface | undefined, ctx: GraphContext): Fact[] => {
    const device = findVtepForDevice(raw?.name, ctx.vtepNames);
    if (!raw || !device) return [];
    const { vtepName } = device;
    const vtep = ctx.vteps.find((candidate) => candidate.metadata?.name === vtepName);
    const accepted = vtep?.status?.conditions?.find((condition) => condition.type === 'Accepted');
    const local = raw.vxlan?.local;
    const discovered = ctx.nodeVteps[vtepName];
    const agrees = Boolean(local && discovered?.includes(local));

    const items: FactItem[] = [
        { text: vtepName, ref: vtepRef(vtepName) },
        { text: `This device: ${EVPN_VTEP_DEVICES[device.prefix]}` },
        ...(vtep
            ? [
                ...(vtep.spec?.mode ? [{ text: `Mode: ${vtep.spec.mode}` }] : []),
                ...(vtep.spec?.cidrs?.length ? [{ text: `CIDRs: ${vtep.spec.cidrs.join(', ')}` }] : []),
                accepted
                    ? {
                        text: accepted.status === 'True'
                            ? `Accepted: True${accepted.reason ? ` — ${accepted.reason}` : ''}`
                            : `⚠ Accepted: ${accepted.status}`
                                + `${accepted.reason ? ` — ${accepted.reason}` : ''}`
                                + `${accepted.message ? `: ${accepted.message}` : ''}`
                    }
                    : { text: 'Accepted: not reported' }
            ]
            : [{ text: 'VTEP resource not read — its name is known from a CUDN or the Node annotation' }]),
        ...(discovered?.length
            ? [{
                text: !local
                    ? `Address on this node: ${discovered.join(', ')}`
                    : agrees
                        ? `Address on this node: ${discovered.join(', ')} — equals vxlan.local`
                        : `⚠ Address on this node: ${discovered.join(', ')} — but vxlan.local is ${local}`
            }]
            : [])
    ];

    const nameRule = device.how === 'hash'
        ? `${raw.name} is ${device.prefix} plus the first 8 hex digits of sha256("${vtepName}"), the form `
            + 'OVN-Kubernetes uses when the VTEP name does not fit in a 15-character interface name'
        : `${raw.name} is ${device.prefix} plus the VTEP name`;
    const using = getCudnsUsingVtep(vtepName, ctx.cudns);

    return [
        {
            label: 'VTEP',
            value: items,
            provenance: agrees ? 'declared' : 'inferred',
            hint: agrees
                ? `The Node's ${NODE_VTEPS_ANNOTATION} annotation records this device's vxlan.local as the address `
                    + `OVN-Kubernetes discovered for the VTEP. The device name agrees: ${nameRule}.`
                : `Matched by name: ${nameRule}. The naming is an OVN-Kubernetes implementation detail; `
                    + 'nothing in NodeNetworkState records the link.'
        },
        {
            label: 'EVPN Networks',
            value: using.map((cudn): FactItem => {
                const name = cudn.metadata?.name || 'Unknown';
                const vrfs = evpnVrfText(cudn.spec?.network?.evpn);
                return { text: vrfs ? `${name} — ${vrfs}` : name, ref: cudnRef(name) };
            }),
            provenance: 'declared',
            hint: 'CUDNs whose spec.network.evpn.vtep names this VTEP.',
            emptyText: 'No CUDN names this VTEP'
        }
    ];
};

/**
 * The network a per-network EVPN device belongs to (ovn-recon-s3t.53): the SVIs and
 * the OVS port are named after the CUDN, or after the network ID when the name does
 * not fit. The ID is resolved through the NetworkAttachmentDefinitions, so with none
 * loaded nothing can be said either way and no fact is emitted.
 */
const evpnNetworkFacts = (raw: Interface | undefined, ctx: GraphContext): Fact[] => {
    const device = findEvpnNetworkForDevice(raw?.name, ctx.cudns, ctx.udns, ctx.nads);
    if (!raw || !device) return [];
    if (!device.network && ctx.nads.length === 0 && device.how === 'network-id') return [];
    const { network, nad } = device;
    const vlanId = raw.vlan?.id;

    const items: FactItem[] = [
        ...(network
            ? [network.kind === 'cudn'
                ? { text: `CUDN ${network.name}`, ref: cudnRef(network.name) }
                : { text: `UDN ${network.namespace}/${network.name}`, ref: udnRef(network.namespace, network.name) }]
            : []),
        { text: `This device: ${EVPN_NETWORK_DEVICES[device.prefix]}` },
        ...(device.how === 'network-id' && nad
            ? [{ text: `Network ID ${device.key}: NetworkAttachmentDefinition ${nad.namespace}/${nad.name}`, ref: nadRef(nad.namespace, nad.name) }]
            : []),
        ...(device.ambiguous
            ? [{ text: `⚠ Network ID ${device.key} is claimed by ${device.ambiguous.join(' and ')} — matched to neither` }]
            : []),
        ...(!network && !device.ambiguous
            ? [{
                text: device.how === 'name'
                    ? `⚠ No CUDN is named ${device.key}`
                    : nad
                        ? `⚠ Network ID ${device.key} is carried by a NetworkAttachmentDefinition whose network is not known`
                        : `⚠ No NetworkAttachmentDefinition carries ${NETWORK_ID_ANNOTATION}: ${device.key}`
            }]
            : []),
        ...(network && device.vid != null && vlanId != null
            ? [{
                text: vlanId === device.vid
                    ? `VLAN ${vlanId} equals the vid in the network's EVPN config`
                    : `⚠ VLAN ${vlanId}, but the network's EVPN config assigns vid ${device.vid}`
            }]
            : [])
    ];

    return [{
        label: 'EVPN Network',
        value: items,
        provenance: 'inferred',
        hint: `Matched by name: OVN-Kubernetes names an EVPN network's devices ${Object.keys(EVPN_NETWORK_DEVICES).join(', ')} `
            + 'plus the CUDN name, or plus the network ID when that name does not fit in a 15-character interface '
            + `name. The ID is the ${NETWORK_ID_ANNOTATION} annotation on the network's NetworkAttachmentDefinition.`
    }];
};

/**
 * The ID in an mp<ID>-udn-vrf name, when it resolved to no Primary network
 * (ovn-recon-s3t.60). A leftover VRF otherwise reads the same as one nobody understood.
 */
/** A network as the masquerade lines name it. */
const networkLabel = (network: EvpnNetworkRef): string =>
    (network.kind === 'cudn' ? `CUDN ${network.name}` : `UDN ${network.namespace}/${network.name}`);

/** A management-port masquerade route as text: `169.254.0.16/32 dev ovn-k8s-mp3`. */
const masqueradeRouteText = (route: VrfMasqueradeRoute): string =>
    `${route.destination}${route.interface ? ` dev ${route.interface}` : ''}`;

/**
 * The VRF's management-port masquerade route beside the network it serves
 * (ovn-recon-2n6.4): one line when it agrees with the signals that chose the
 * network, and a warning per route that names another network or ID.
 */
const vrfMasqueradeRouteItems = (primary: PrimaryNetworkMatch): FactItem[] => [
    ...(primary.masqueradeRoute
        ? [{
            text: `Agrees with route ${masqueradeRouteText(primary.masqueradeRoute)}: this network's `
                + `management-port masquerade address (network ID ${primary.masqueradeRoute.networkId})`
        }]
        : []),
    ...(primary.masqueradeConflicts ?? []).map((conflict): FactItem => ({
        text: `⚠ route ${masqueradeRouteText(conflict)} is the management-port masquerade address of network ID `
            + `${conflict.networkId}`
            + (conflict.network
                ? ` (${networkLabel(conflict.network)})`
                : conflict.ambiguous ? ` (claimed by ${conflict.ambiguous.join(' and ')})` : '')
            + ', not of this network'
    })),
];

/** The hint's sentence on the masquerade route, when one corroborates the match. */
const masqueradeClause = (primary: PrimaryNetworkMatch): string => (primary.masqueradeRoute
    ? ` Its table routes ${masqueradeRouteText(primary.masqueradeRoute)}, the management-port masquerade address `
        + `of network ID ${primary.masqueradeRoute.networkId}, which is this network's: corroboration only, since `
        + 'the masquerade offsets are an OVN-Kubernetes implementation detail.'
    : '');

/**
 * An interface's IPv4 addresses. One inside the masquerade subnet says what it
 * is for (ovn-recon-2n6.4): br-ex carries the host masquerade address.
 */
const ipv4Facts = (raw: Interface | undefined, ctx: GraphContext): Fact[] => {
    const ipv4 = raw ? getIpv4Addresses(raw) : [];
    if (ipv4.length === 0) return [];
    const roles = ipv4.map((address) => describeMasqueradeAddress(address, ctx.masqueradeSubnets));
    if (roles.every((role) => !role)) {
        return [{ label: 'IPv4', value: ipv4.join(', '), provenance: 'observed' }];
    }
    return [{
        label: 'IPv4',
        value: ipv4.map((address, index): FactItem => ({
            text: address,
            ...(roles[index] ? { detail: roles[index] } : {}),
        })),
        provenance: 'observed',
        hint: `${MASQUERADE_SUBNET_HELP} An address in it is labelled by its offset from the subnet's base, `
            + 'as OVN-Kubernetes assigns them; the offsets are an implementation detail, not a documented contract.'
    }];
};

const unresolvedVrfNetworkIdFacts = (unresolved: UnresolvedVrfNetworkId | undefined): Fact[] => {
    if (!unresolved) return [];
    const { networkId, reason, network, nad, ambiguous } = unresolved;

    const why = (): FactItem => {
        if (reason === 'ambiguous') {
            return { text: `⚠ Network ID ${networkId} is claimed by ${ambiguous?.join(' and ')} — matched to neither` };
        }
        if (reason === 'not-primary' && network) {
            return {
                text: `⚠ Network ID ${networkId} belongs to `
                    + (network.kind === 'cudn' ? `CUDN ${network.name}` : `UDN ${network.namespace}/${network.name}`)
                    + ', which is not a Primary Layer2 or Layer3 network and so has no VRF',
                ref: network.kind === 'cudn' ? cudnRef(network.name) : udnRef(network.namespace, network.name)
            };
        }
        if (reason === 'unknown-network' && nad) {
            return {
                text: `⚠ NetworkAttachmentDefinition ${nad.namespace}/${nad.name} carries that ID, `
                    + 'but the network it belongs to is not known',
                ref: nadRef(nad.namespace, nad.name)
            };
        }
        return { text: `⚠ No NetworkAttachmentDefinition carries ${NETWORK_ID_ANNOTATION}: ${networkId}` };
    };

    return [{
        label: 'Network ID',
        value: [{ text: `This VRF is named for network ID ${networkId}` }, why()],
        provenance: 'inferred',
        hint: 'OVN-Kubernetes names a Primary network\'s VRF mp<network ID>-udn-vrf when the network\'s name does not '
            + 'fit in a 15-character interface name, and always for a namespaced UDN. The ID is the '
            + `${NETWORK_ID_ANNOTATION} annotation on the network's NetworkAttachmentDefinitions. `
            + (reason === 'no-carrier'
                ? 'None of the NetworkAttachmentDefinitions visible to you carries this one, so the network was probably '
                    + 'deleted and this VRF left behind — or its NetworkAttachmentDefinitions are in namespaces you '
                    + 'cannot read.'
                : 'This VRF could not be matched to a Primary network through it.')
    }];
};

/**
 * An OVS bond's drawer (ovn-recon-1tw.2). Everything is read from NodeNetworkState:
 * the bond from its bridge's bridge.port entry, each member from its own interface
 * entry. What NNS does not carry -- which member is active, which OVS has enabled --
 * is named, with where to read it, rather than guessed; with the collector on, the
 * Runtime State row shows it from bond/show (ovn-recon-1tw.7).
 */
const ovsBondFacts = (node: NodeViewModel, ctx: GraphContext): Fact[] => {
    const bond = ctx.ovsBonds.find((candidate) => ovsBondNodeId(candidate.bridge, candidate.name) === node.id);
    if (!bond) return baseFacts(node, 'observed', NNS_API);
    const entry = `${bond.bridge}'s bridge.port entry ${bond.name}`;
    const memberItem = (member: OvsBond['members'][number]): FactItem => {
        const iface = member.present
            ? ctx.interfaces.find((candidate) => candidate.name === member.name)
            : undefined;
        if (!iface) return { text: member.name, detail: '(not reported by NodeNetworkState)' };
        const parts = [
            iface.state,
            formatLinkSpeed(iface.ethernet?.speed),
            iface.mtu ? `MTU ${iface.mtu}` : undefined
        ].filter((part): part is string => Boolean(part));
        return {
            text: member.name,
            node: resolveInterfaceRef(member.name, ctx),
            ...(parts.length > 0 ? { detail: parts.join(' · ') } : {})
        };
    };
    // The NNCP configures the bridge, and the bond with it as one of its ports.
    const bridge = ctx.interfaces.find((iface) => iface.name === bond.bridge && iface.type !== 'ovs-interface');
    const configuredBy = interfaceConfiguredByFacts(bridge, ctx)
        .map((fact) => (fact.provenance === 'observed'
            ? {
                ...fact,
                hint: `The policy configures ${bond.bridge}, whose bridge.port declares ${bond.name}: this node's `
                    + `enactment for it lists ${bond.bridge} in the applied desiredState.`
            }
            : { ...fact, hint: `Read for ${bond.bridge}, whose bridge.port declares ${bond.name}. ${fact.hint}` }));
    return [
        {
            label: 'Type',
            value: [{ text: node.subtitle, href: NNS_API }],
            provenance: 'observed',
            hint: `A port of ${bond.bridge} that aggregates NICs inside the bridge. It has no kernel device: `
                + `nmstate reports it only as ${entry}, with its link-aggregation.`
        },
        {
            label: 'Bridge',
            value: [{ text: bond.bridge, node: resolveInterfaceRef(bond.bridge, ctx) }],
            provenance: 'observed'
        },
        ...configuredBy,
        {
            // The members have a row of their own, with their state.
            label: 'Bond',
            value: describeOvsBond(bond)
                .filter((line) => !line.startsWith('Members:'))
                .map((text) => ({ text })),
            provenance: 'observed',
            hint: `link-aggregation of ${entry} in NodeNetworkState: the mode, and the up and down delays when set.`
        },
        {
            label: 'Members',
            value: bond.members.map(memberItem),
            provenance: 'observed',
            hint: `In ${bond.bridge}'s order, from link-aggregation.port. State, speed and MTU are each member's `
                + 'own NodeNetworkState entry: whether the link is up, not whether OVS has enabled it in the bond.',
            emptyText: 'No members reported.'
        },
        ovsBondRuntimeFact(bond, ctx)
    ];
};

/** A runtime member's line: whether OVS sends traffic over it, and why not when it cannot. */
const runtimeMemberText = (member: OvsBondRuntimeMember): string =>
    `${member.name}: ${member.enabled ? 'enabled' : 'disabled'}${member.mayEnable ? '' : ' (may_enable: false)'}`;

/**
 * An OVS bond's Runtime State row (ovn-recon-1tw.7). NodeNetworkState carries the
 * bond's configuration only; with the collector on, the physical view lays the
 * collector's parse of `ovs-appctl bond/show` over the context (ctx.ovsBondRuntime)
 * and this row shows it: the active member, each member as OVS has it, LACP. With
 * no answer (collector off, or not yet answered) the row is the pointer it always
 * was. A failed request keeps the pointer and says why in one line. A degraded
 * answer (LIVE_PROBE_FAILED: the collector served its fixture) is shown, marked as
 * not live. The rebalance timer is left out: it is stale before it is read.
 */
const ovsBondRuntimeFact = (bond: OvsBond, ctx: GraphContext): Fact => {
    const runtime = ctx.ovsBondRuntime;
    const nodeName = (isLoadedOvsBondRuntime(runtime) ? runtime.nodeName : undefined)
        || ctx.nns?.metadata?.name || 'the node';
    const command = `ovs-appctl bond/show ${bond.name}`;
    const pointerHint = `ip link does not show ${bond.name}: an OVS bond has no kernel device, and NodeNetworkState `
        + `carries its configuration only. Run ${command} on ${ctx.nns?.metadata?.name ?? 'the node'} `
        + '(oc debug node, then chroot /host) for the active member, which members OVS has enabled, and '
        + 'how the hash buckets are spread.';
    const pointer: Fact = { label: 'Runtime State', value: command, provenance: 'observed', hint: pointerHint };
    if (!runtime) return pointer;
    if (!isLoadedOvsBondRuntime(runtime)) {
        return { ...pointer, value: [{ text: command }, { text: `Collector: ${runtime.error}` }] };
    }

    const degraded = isDegradedOvsBondRuntime(runtime);
    const state = runtime.byBond.get(bond.name);
    const notLive = `The collector could not run ovs-appctl bond/show on ${nodeName} (${LIVE_PROBE_FAILED}) `
        + `and served the sample data it ships instead, at ${runtime.generatedAt}: this is not ${nodeName}'s `
        + 'live state.';
    if (!state) {
        return {
            ...pointer,
            value: [
                { text: command },
                degraded
                    ? { text: `⚠ Collector could not read ${nodeName}'s bonds (${LIVE_PROBE_FAILED})` }
                    : { text: `⚠ bond/show on ${nodeName} lists no bond ${bond.name}` }
            ],
            hint: degraded
                ? `${notLive} ${pointerHint}`
                : `The collector read ovs-appctl bond/show on ${nodeName} at ${runtime.generatedAt}, and OVS `
                    + `reports no bond named ${bond.name}, though NodeNetworkState configures one in ${bond.bridge}. `
                    + pointerHint
        };
    }

    const configured = new Set(bond.members.map((member) => member.name));
    const reported = new Set(state.members.map((member) => member.name));
    const items: FactItem[] = [
        ...(degraded ? [{ text: `⚠ Not live: sample data from the collector (${LIVE_PROBE_FAILED})` }] : []),
        state.activeMember
            ? {
                text: `Active member: ${state.activeMember.name}`,
                node: resolveInterfaceRef(state.activeMember.name, ctx)
            }
            : { text: 'Active member: none' },
        // OVS's order, which is the order bond/show prints.
        ...state.members.map((member): FactItem => ({
            text: runtimeMemberText(member),
            node: resolveInterfaceRef(member.name, ctx),
            ...(configured.has(member.name) ? {} : { detail: `not in ${bond.bridge}'s link-aggregation.port` })
        })),
        // Configured, but OVS does not have it in the bond: the NIC is missing or was
        // never added, and nothing else on the page says so at runtime.
        ...bond.members
            .filter((member) => !reported.has(member.name))
            .map((member): FactItem => ({
                text: `${member.name}: not in bond/show`,
                detail: 'configured in NodeNetworkState, but OVS does not list it as a member'
            })),
        ...(state.lacpStatus ? [{ text: `LACP: ${state.lacpStatus}` }] : [])
    ];
    const source = `ovs-appctl bond/show on ${nodeName}, read by the collector at ${runtime.generatedAt}.`;
    return {
        label: 'Runtime State',
        value: items,
        provenance: 'observed',
        hint: degraded
            ? notLive
            : `${source} Enabled is whether OVS sends traffic over a member; may_enable, whether it could `
                + '(carrier, and LACP where negotiated). Runtime state: it can change between reads.'
    };
};

export const nodeKindRegistry: Record<NodeKind, NodeKindDefinition> = {
    interface: {
        label: 'Interface',
        facts: (node, ctx) => {
            const raw = node.raw as Interface | undefined;
            const facts: Fact[] = [
                // The oper state is the identity header's status label
                // (ovn-recon-dp7.1), so it is not repeated as a fact.
                ...baseFacts(node, 'observed', NNS_API).filter((fact) => fact.label !== 'State'),
                ...interfaceConfiguredByFacts(raw, ctx)
            ];
            if (raw?.type === 'vlan' && raw?.vlan) {
                // A kernel VLAN interface, created via NNCP -- not an OVN Localnet.
                facts.push({
                    label: 'VLAN',
                    value: [
                        { text: `Base: ${raw.vlan['base-iface']}` },
                        { text: `ID: ${raw.vlan.id}` }
                    ],
                    provenance: 'observed'
                });
            }
            if (raw?.type === 'vxlan' && raw?.vxlan) {
                // A VTEP. The VNI is per-device when set; 0 means the VNIs are mapped
                // per VLAN on the bridge this device is enslaved to, as EVPN does it.
                const vxlan = raw.vxlan;
                const items = [
                    { text: vxlan.id ? `VNI: ${vxlan.id}` : 'VNI: per-VLAN on the bridge (id 0)' },
                    ...(vxlan.local ? [{ text: `Local VTEP: ${vxlan.local}` }] : []),
                    ...(vxlan.remote ? [{ text: `Remote: ${vxlan.remote}` }] : []),
                    ...(vxlan['destination-port'] ? [{ text: `UDP port: ${vxlan['destination-port']}` }] : []),
                    ...(vxlan.learning != null ? [{ text: `MAC learning: ${vxlan.learning ? 'on' : 'off'}` }] : [])
                ];
                facts.push({ label: 'VXLAN', value: items, provenance: 'observed' });
            }
            if (raw?.type === 'bond') {
                // What kind of bond, and what the switch side has to match. An empty
                // list is omitted, so a bond reporting no link-aggregation adds nothing.
                facts.push({
                    label: 'Bond',
                    value: describeBond(raw).map((text) => ({ text })),
                    provenance: 'observed',
                    hint: 'link-aggregation in NodeNetworkState: the mode, the members and the options that mode '
                        + 'reads. The Config tab lists every bonding option.'
                });
            }
            facts.push(...ovsBondMemberFacts(raw, ctx));
            // EVPN: which VTEP this device was created for, or which network it serves.
            facts.push(...evpnVtepFacts(raw, ctx), ...evpnNetworkFacts(raw, ctx));
            // A NIC says what it is before what it is addressed as (ovn-recon-s3t.62).
            // Every field here may be absent from a trimmed or older NodeNetworkState.
            const nic = raw?.type === 'ethernet' ? raw : undefined;
            if (nic) {
                if (typeof nic.driver === 'string' && nic.driver) {
                    facts.push({ label: 'Driver', value: nic.driver, provenance: 'observed' });
                }
                facts.push(...linkFacts(nic), ...sriovPfFacts(nic, ctx), ...sriovVfFacts(nic, ctx));
            }
            const macAddress = getMacAddress(raw);
            if (macAddress) {
                facts.push({ label: 'MAC Address', value: macAddress, provenance: 'observed' });
            }
            if (nic) {
                facts.push(...permanentMacFacts(nic, macAddress, ctx));
            }
            if (raw?.mtu) {
                // The ceiling is the NIC's own; on a virtual device it is only the kernel's.
                const maxMtu = nic?.['max-mtu'];
                facts.push({
                    label: 'MTU',
                    value: typeof maxMtu === 'number' && maxMtu > 0 ? `${raw.mtu} (max ${maxMtu})` : String(raw.mtu),
                    provenance: 'observed'
                });
            }
            facts.push(...ipv4Facts(raw, ctx));
            if (nic) {
                facts.push(...lldpFacts(nic), ...hardwareIdentityFacts(nic));
            }
            if (raw?.type === 'linux-bridge' || raw?.type === 'ovs-bridge') {
                facts.push(...bridgePortFacts(raw, ctx));
            }
            facts.push(...routesViaFacts(raw, ctx));
            return facts;
        }
    },
    'ovn-mapping': {
        label: 'Physical Network',
        // No State fact: a mapping is never up or down -- it is a name OVN gives a bridge.
        facts: (node, ctx) => {
            const localnetName = node.raw?.localnet;
            const referencingCudns = ctx.cudns.filter((cudn: ClusterUserDefinedNetwork) => {
                const physicalNetworkName = cudn.spec?.network?.localNet?.physicalNetworkName
                    || cudn.spec?.network?.localnet?.physicalNetworkName;
                return physicalNetworkName === localnetName;
            });
            return [
                { label: 'Type', value: [{ text: node.subtitle, href: NNS_API }], provenance: 'observed' },
                ...(node.raw?.bridge
                    ? [{ label: 'Bridge', value: node.raw.bridge, provenance: 'observed' } as Fact]
                    : []),
                ...configuredByFacts(
                    getPoliciesClaimingBridgeMapping(localnetName || '', ctx.enactments), ctx,
                    () => (isDefaultBridgeMapping(node.raw)
                        ? managedByOvnKubernetes('OVN-Kubernetes maps physnet to br-ex on every node.')
                        : noCurrentPolicy({ localnet: localnetName || '' }, ctx,
                            'If no network uses it, a policy that sets the bridge mapping to state: absent removes it.'))
                ),
                {
                    label: 'Referenced by CUDNs',
                    value: referencingCudns.map((cudn): FactItem => ({
                        text: cudn.metadata?.name || 'Unknown',
                        ref: cudnRef(cudn.metadata?.name || '')
                    })),
                    provenance: 'declared',
                    hint: 'CUDNs whose spec names this mapping as their physicalNetworkName.',
                    emptyText: 'No CUDNs reference this bridge mapping'
                }
            ];
        }
    },
    cudn: {
        label: 'CUDN',
        facts: (node, ctx) => {
            const cudn = node.raw as ClusterUserDefinedNetwork;
            const network = cudn?.spec?.network;
            const topology = network?.topology;
            const role =
                topology === 'Layer2' ? network?.layer2?.role
                    : topology === 'Layer3' ? network?.layer3?.role
                        : topology === 'Localnet'
                            ? (network?.localnet?.role || network?.localNet?.role || 'Secondary')
                            : undefined;
            const subnets = topology === 'Layer2' ? network?.layer2?.subnets
                : topology === 'Layer3' ? network?.layer3?.subnets
                    : undefined;
            const vlanId = network?.localNet?.vlan?.access?.id || network?.localnet?.vlan?.access?.id;
            const physicalNetworkName = network?.localNet?.physicalNetworkName
                || network?.localnet?.physicalNetworkName;
            const matchingRAs = (topology === 'Layer2' || topology === 'Layer3')
                ? getRouteAdvertisementsMatchingCudn(ctx.routeAdvertisements, cudn)
                : [];
            const cudnName = cudn?.metadata?.name || '';

            return [
                // No State fact: it would just restate Topology, VLAN ID and
                // Subnets below, and a network definition has no up/down anyway.
                // Kind alone, without the topology prefix -- Topology is canonical below.
                { label: 'Type', value: [{ text: 'ClusterUserDefinedNetwork', href: CUDN_API }], provenance: 'declared' },
                { label: 'Topology', value: topology || 'Unknown', provenance: 'declared' },
                ...(role ? [{ label: 'Role', value: role, provenance: 'declared' } as Fact] : []),
                ...((topology === 'Layer2' || topology === 'Layer3')
                    ? [{ label: 'Subnets', value: formatSubnets(subnets) || '-', provenance: 'declared' } as Fact]
                    : []),
                ...(vlanId
                    ? [{ label: 'VLAN ID', value: String(vlanId), provenance: 'declared' } as Fact]
                    : []),
                ...(physicalNetworkName
                    ? [{
                        label: 'Physical Network',
                        // Linked only on a console that has a Physical networks page.
                        value: [{ text: physicalNetworkName, target: { type: 'physical-network', name: physicalNetworkName } }],
                        provenance: 'declared'
                    } as Fact]
                    : []),
                // Beside Physical Network: for a Localnet CUDN this corroborates it.
                ...cudnPatchPortFacts(cudn, ctx),
                ...(network?.evpn
                    ? [{
                        label: 'EVPN',
                        value: [
                            ...(network.evpn.vtep
                                ? [{ text: `VTEP: ${network.evpn.vtep}`, ref: vtepRef(network.evpn.vtep) }]
                                : []),
                            ...(evpnVrfText(network.evpn) ? [{ text: evpnVrfText(network.evpn) }] : [])
                        ],
                        provenance: 'declared',
                        hint: 'spec.network.evpn: the VTEP whose VXLAN devices carry this network, and its VRFs.'
                    } as Fact]
                    : []),
                ...(cudn?.spec?.namespaceSelector
                    ? [(() => {
                        const text = formatLabelSelector(cudn.spec!.namespaceSelector)
                            || 'Matches all namespaces (empty selector)';
                        const queryPath = getNamespaceQueryPath(cudn.spec!.namespaceSelector);
                        return {
                            label: 'Namespace Selector',
                            // Linked to the console's namespace list filtered by this
                            // selector, when it serializes (pure matchLabels only).
                            value: queryPath ? [{ text, href: queryPath }] : text,
                            provenance: 'declared',
                            hint: 'spec.namespaceSelector: the declared rule that scopes namespaces into this network.'
                        } as Fact;
                    })()]
                    : []),
                {
                    label: 'Namespaces',
                    value: getCudnAssociatedNamespaces(cudn).map((ns): FactItem => ({
                        text: ns,
                        ref: nadRef(ns, cudnName)
                    })),
                    provenance: 'inferred',
                    hint: 'The namespaces the namespaceSelector scoped in, parsed out of the '
                        + 'NetworkCreated condition message; the API does not list them directly.'
                },
                {
                    label: 'Route Advertisements',
                    value: matchingRAs.map((ra: RouteAdvertisements): FactItem => ({
                        text: ra.metadata?.name || 'Unknown',
                        ref: raRef(ra.metadata?.name || '')
                    })),
                    provenance: 'declared',
                    hint: 'RouteAdvertisements whose networkSelector matches this CUDN\'s labels.'
                }
            ];
        }
    },
    udn: {
        label: 'UDN',
        facts: (node, ctx) => {
            const udn = node.raw as UserDefinedNetwork;
            const namespace = udn?.metadata?.namespace || '';
            const name = udn?.metadata?.name || '';
            const { topology, role } = getUdnTopologyAndRole(udn);
            const subnets = topology === 'Layer2' ? udn?.spec?.layer2?.subnets
                : topology === 'Layer3' ? udn?.spec?.layer3?.subnets
                    : undefined;
            const nadInNs = name && namespace
                ? ctx.nads.find((nad: NetworkAttachmentDefinition) =>
                    nad.metadata?.namespace === namespace && nad.metadata?.name === name)
                : undefined;

            return [
                // No State fact, for the same reason as the CUDN above. Kind alone:
                // the namespace, topology and role all have canonical facts below.
                { label: 'Type', value: [{ text: 'UserDefinedNetwork', href: UDN_API }], provenance: 'declared' },
                { label: 'Topology', value: topology, provenance: 'declared' },
                { label: 'Role', value: role, provenance: 'declared' },
                {
                    label: 'Namespace',
                    value: [{ text: namespace, href: getProjectPath(namespace) }],
                    provenance: 'declared'
                },
                ...((topology === 'Layer2' || topology === 'Layer3')
                    ? [{ label: 'Subnets', value: formatSubnets(subnets) || '-', provenance: 'declared' } as Fact]
                    : []),
                ...(nadInNs
                    ? [{
                        label: 'NetworkAttachmentDefinition',
                        value: [{ text: name, ref: nadRef(namespace, name) }],
                        provenance: 'observed',
                        hint: 'A NAD with the UDN\'s name exists in its namespace.'
                    } as Fact]
                    : [])
            ];
        }
    },
    attachment: {
        label: 'Attachment',
        buildBadges: (node) => (node.isSynthetic ? ['synthetic', 'derived'] : []),
        facts: (node, ctx) => {
            const cudnBacked = Boolean((node.raw as AttachmentNode | undefined)?.cudn);
            return [
                // No State fact: the synthetic node's state field is a rendering
                // artifact ('Namespaces:'), not a fact about anything.
                { label: 'Type', value: [{ text: node.subtitle, href: NAD_API }], provenance: 'observed' },
                {
                    label: 'Namespaces',
                    value: getAttachmentNamespaces(node).map((ns): FactItem => ({
                        text: ns, href: getProjectPath(ns)
                    })),
                    provenance: cudnBacked ? 'inferred' : 'declared',
                    hint: cudnBacked
                        ? 'Parsed out of the backing CUDN\'s NetworkCreated condition message.'
                        : 'The namespace of the UDN behind this attachment.',
                    emptyText: 'No namespaces discovered.'
                },
                {
                    label: 'NetworkAttachmentDefinitions',
                    value: getAttachmentNadRefs(node, ctx).map((ref): FactItem => ({
                        text: `${ref.namespace}/${ref.name}`,
                        ref: nadRef(ref.namespace, ref.name)
                    })),
                    provenance: 'observed',
                    hint: 'NADs carrying the attachment\'s name, found in those namespaces.',
                    emptyText: 'No matching NetworkAttachmentDefinition found.'
                }
            ];
        }
    },
    nad: {
        label: 'NAD',
        facts: (node, ctx) => {
            const nad = node.raw as NetworkAttachmentDefinition;
            const config = parseNadConfig(nad?.spec?.config);
            const nadType = typeof config?.type === 'string' ? config.type : 'Unknown';
            const nadName = typeof config?.name === 'string' ? config.name : undefined;
            const upstream = nad ? getNadUpstreamNodeIds(nad) : [];
            const bridges = upstream.filter((id) => !id.startsWith('ovn:'));
            const physnets = upstream.filter((id) => id.startsWith('ovn:')).map((id) => id.slice('ovn:'.length));
            // When the config did not parse, anything found in it came from the
            // regex fallback over the raw string -- one of the four heuristics
            // named on s3t.12.
            const fromRegex = config == null;
            const upstreamProvenance = fromRegex ? 'inferred' as const : 'declared' as const;
            const upstreamHint = fromRegex
                ? 'Pattern-extracted from a CNI config string that did not parse as JSON.'
                : 'Named by the NAD\'s CNI config.';

            // An sriov NAD is generated from an SriovNetwork, which its annotations
            // name; its config carries the VF settings the CNI applies (ovn-recon-s3t.64).
            const sriovOwner = nad ? getSriovNadOwner(nad) : undefined;
            const sriovResource = nad ? getSriovNadResourceName(nad) : undefined;
            const sriovSettings = nadType === 'sriov' ? describeSriovNadSettings(config) : [];
            const sriovPools = findSriovPoolsForResource(ctx.sriovNodeState, sriovResource);
            const sriovFacts: Fact[] = [
                ...(sriovOwner
                    ? [{
                        label: 'SR-IOV Network',
                        value: [{
                            text: `${sriovOwner.namespace}/${sriovOwner.name}`,
                            ref: { apiVersion: sriovOwner.apiVersion, kind: sriovOwner.kind, namespace: sriovOwner.namespace, name: sriovOwner.name }
                        }],
                        provenance: 'declared',
                        hint: `The ${SRIOV_OWNER_REF_ANNOTATION} annotation, set by the SR-IOV Network Operator on the NAD `
                            + 'it generates from this SriovNetwork.'
                    } as Fact]
                    : []),
                ...(sriovResource
                    ? [{
                        label: 'Device Resource',
                        value: sriovResource,
                        provenance: 'declared',
                        hint: `The ${SRIOV_RESOURCE_NAME_ANNOTATION} annotation: the extended resource a pod requests to be `
                            + 'handed a VF from this pool.'
                            + (ctx.sriovNodeState
                                ? ''
                                : ' Which PFs feed the pool is in SriovNetworkNodeState, which was not read on this cluster.')
                    } as Fact]
                    : []),
                ...(sriovPools.length > 0
                    ? [{
                        label: 'VF Pool',
                        value: sriovPools.map((pool) => ({
                            text: `${describeVfIds(pool.vfIds)} of ${pool.pfName}`
                                + `${pool.group.deviceType ? `, ${pool.group.deviceType}` : ''}`
                                + `${pool.group.policyName ? ` (policy ${pool.group.policyName})` : ''}`,
                            ...(pool.group.policyName ? { ref: sriovPolicyRef(pool.group.policyName) } : {})
                        })),
                        provenance: 'declared',
                        hint: 'spec.interfaces[].vfGroups in this node\'s SriovNetworkNodeState, matched to the NAD\'s '
                            + 'resource name without its prefix. A VF handed to a pod leaves the host, so the PF is the '
                            + 'nearest thing on this node the attachment can be tied to.'
                    } as Fact]
                    : []),
                ...(sriovSettings.length > 0
                    ? [{
                        label: 'VF Settings',
                        value: sriovSettings.map((text) => ({ text })),
                        provenance: 'declared',
                        hint: 'From the NAD\'s CNI config: what the CNI asks the PF to set on the VF it hands out.'
                    } as Fact]
                    : [])
            ];

            return [
                { label: 'Type', value: [{ text: node.subtitle, href: NAD_API }], provenance: 'declared' },
                { label: 'CNI Type', value: nadType, provenance: fromRegex ? 'inferred' : 'declared', hint: fromRegex ? upstreamHint : undefined },
                ...(nadName
                    ? [{ label: 'Network Name', value: nadName, provenance: 'declared' } as Fact]
                    : []),
                ...sriovFacts,
                ...(bridges.length > 0
                    ? [{
                        label: 'Bridge',
                        value: bridges.map((text) => ({ text })),
                        provenance: upstreamProvenance,
                        hint: upstreamHint
                    } as Fact]
                    : []),
                ...(physnets.length > 0
                    ? [{
                        label: 'Physical Network',
                        value: physnets.map((text) => ({ text })),
                        provenance: upstreamProvenance,
                        hint: upstreamHint
                    } as Fact]
                    : [])
            ];
        }
    },
    'lldp-neighbor': {
        label: 'LLDP Neighbor',
        facts: (node) => [
            ...baseFacts(node),
            { label: 'Local Interface', value: node.raw?.localInterface || '-', provenance: 'observed' },
            { label: 'System Name', value: node.raw?.systemName || '-', provenance: 'observed' },
            { label: 'Port ID', value: node.raw?.portId || '-', provenance: 'observed' },
            { label: 'Chassis ID', value: node.raw?.chassisId || '-', provenance: 'observed' },
            ...(node.raw?.systemDescription
                ? [{ label: 'System Description', value: node.raw.systemDescription, provenance: 'observed' } as Fact]
                : []),
            {
                label: 'Capabilities',
                value: Array.isArray(node.raw?.capabilities)
                    ? node.raw.capabilities.map((text: string) => ({ text }))
                    : [],
                provenance: 'observed',
                emptyText: 'No capabilities reported'
            }
        ]
    },
    vrf: {
        label: 'VRF',
        facts: (node, ctx) => {
            const raw = node.raw as Interface;
            const { brIntPorts } = getVrfConnectionInfo(raw, ctx.interfaces);
            const macAddress = getMacAddress(raw);
            // Route association is priced for one node: it walks the whole NNS route
            // table, so it runs here, for the drawer, never during graph render.
            const vrfRoutes = getVrfRoutesForInterface(raw, ctx.nns);
            // The table drawn is the collector's read of the kernel where it is live
            // (ovn-recon-az0.3); the network match below keeps reading NodeNetworkState.
            const kernelRoutes = ctx.nodeRouting?.routes;
            const shownVrfRoutes = kernelRoutes ? getVrfRoutesForInterface(raw, ctx.nns, kernelRoutes) : vrfRoutes;

            const masqueradeRoutes = vrfManagementPortRoutes(vrfRoutes, ctx.masqueradeSubnets);
            const primary = findPrimaryNetworkForVrf(
                raw, ctx.cudns, ctx.udns, ctx.interfaces, ctx.nads, { masqueradeRoutes });
            const created = 'This VRF was created by OVN-Kubernetes as a side effect of defining that Primary network. ';
            const corroborated = primary?.corroboration
                ? ` Port ${primary.corroboration.port} address ${primary.corroboration.address} lies inside its subnet ${primary.corroboration.subnet}.`
                : '';
            // A name that points at a network ID nothing resolves: say so, or a
            // leftover VRF reads the same as one nobody understood (ovn-recon-s3t.60).
            const unresolved = primary
                ? undefined
                : findUnresolvedVrfNetworkId(raw, ctx.cudns, ctx.udns, ctx.interfaces, ctx.nads);

            return [
                // Type only: the old State line ('ovn-k8s-mp3 Tbl 5775') just
                // restated the Route Table and br-int Ports facts below.
                { label: 'Type', value: [{ text: node.subtitle, href: NNS_API }], provenance: 'observed' },
                // A VRF is an interface too; one that serves a Primary network is OVN-Kubernetes' own.
                ...interfaceConfiguredByFacts(raw, ctx, primary
                    ? 'OVN-Kubernetes creates the VRF of each Primary network.'
                    : undefined),
                ...(primary
                    ? [{
                        label: 'Serves Primary Network',
                        value: [{
                            text: primary.kind === 'cudn'
                                ? `${primary.name} (ClusterUserDefinedNetwork)`
                                : `${primary.namespace}/${primary.name} (UserDefinedNetwork)`,
                            ref: primary.kind === 'cudn'
                                ? cudnRef(primary.name)
                                : {
                                    apiVersion: 'k8s.ovn.org/v1', kind: 'UserDefinedNetwork',
                                    name: primary.name, namespace: primary.namespace
                                }
                        }, ...vrfMasqueradeRouteItems(primary)],
                        // Strongest evidence first (ovn-recon-s3t.57): the network's own
                        // status is declared; an ID or a name on the VRF is convention.
                        provenance: primary.signals.includes('status') ? 'declared' : 'inferred',
                        hint: primary.signals.includes('status')
                            ? `${created}The network's status.vrfName names this VRF.${corroborated}${masqueradeClause(primary)}`
                            : primary.signals.includes('network-id')
                                ? `${created}Matched by network ID: a network whose name does not fit in a 15-character `
                                    + `interface name gets a VRF named mp<network ID>-udn-vrf, and NetworkAttachmentDefinition `
                                    + `${primary.nad?.namespace}/${primary.nad?.name} carries ${NETWORK_ID_ANNOTATION}: `
                                    + `${primary.networkId}.${corroborated}${masqueradeClause(primary)}`
                                : `${created}`
                                    + `Matched by ${primary.signals.join(' and ')}: a Primary Layer2 or Layer3 network gets a `
                                    + 'per-node VRF named after it (truncated to 15 characters), holding routes in the '
                                    + `network's subnet. Localnet networks cannot be Primary.${masqueradeClause(primary)}`
                    } as Fact]
                    : []),
                ...unresolvedVrfNetworkIdFacts(unresolved),
                ...(macAddress
                    ? [{ label: 'MAC Address', value: macAddress, provenance: 'observed' } as Fact]
                    : []),
                ...(raw?.vrf?.['route-table-id']
                    ? [{ label: 'Route Table', value: String(raw.vrf['route-table-id']), provenance: 'observed' } as Fact]
                    : []),
                {
                    label: 'Routes',
                    value: { table: 'kernel-routes', routes: shownVrfRoutes },
                    provenance: 'observed',
                    hint: kernelRoutes
                        ? `Kernel routes in this VRF's route table, or leaving via one of its ports. ${ROUTES_FROM_KERNEL_NOTE} `
                            + MASQUERADE_SUBNET_HELP
                        : 'NNS routes in this VRF\'s route table, or leaving via one of its ports. '
                            + MASQUERADE_SUBNET_HELP,
                    emptyText: kernelRoutes ? 'The kernel holds no routes for this VRF.' : 'No associated routes found in NNS.'
                },
                // What NodeNetworkState leaves out, said only where it is the table drawn.
                ...(kernelRoutes
                    ? []
                    : [{
                        label: 'Not Listed',
                        value: ctx.nodeRouting?.routesProblem
                            ? `${ROUTES_NOT_LISTED_NOTE} The collector's kernel table would list them: ${ctx.nodeRouting.routesProblem}.`
                            : ROUTES_NOT_LISTED_NOTE,
                        provenance: 'observed'
                    } as Fact]),
                {
                    label: 'br-int Ports',
                    value: brIntPorts.map((iface) => {
                        const addresses = getIpv4Addresses(iface);
                        return { text: `${iface.name}${addresses.length > 0 ? ` ${addresses.join(', ')}` : ''}` };
                    }),
                    provenance: 'inferred',
                    hint: 'Set intersection: interfaces that are ports of this VRF and also ports of br-int in NNS.',
                    emptyText: 'No matching br-int ports inferred from NNS.'
                },
                // BGP (ovn-recon-az0.2), as a section of its own after the VRF's facts, and
                // only for a VRF something advertises.
                ...((): Fact[] => {
                    const bgp = vrfBgpInContext(raw, ctx);
                    const evpn = vrfEvpnInContext(raw, ctx);
                    // EVPN (ovn-recon-az0.8) follows as its own section, for an EVPN network only.
                    return [...vrfBgpFacts(bgp, ctx.nodeRouting, evpn), ...vrfEvpnFacts(evpn, bgp, ctx.nodeRouting)];
                })()
            ];
        }
    },
    'integration-bridge': {
        label: 'Integration Bridge',
        buildBadges: (node) => (node.isSynthetic ? ['synthetic', 'derived'] : []),
        facts: (node, ctx) => {
            const bridge = node.raw as IntegrationBridgeNode;
            const ports = bridge?.ports || [];
            const managementPorts = ports.filter((port) => port.name.startsWith('ovn-k8s-mp'));
            const patchPorts = ports.filter((port) => port.patch?.peer);
            const internalPort = ports.find((port) => port.name === bridge.name);

            // Which VRF, if any, each management port is enslaved into.
            const vrfByPort = new Map<string, string>();
            ctx.interfaces
                .filter((iface) => iface.type === 'vrf')
                .forEach((vrf) => getVrfPorts(vrf).forEach((member) => vrfByPort.set(member, vrf.name)));

            return [
                {
                    label: 'Type',
                    value: [{ text: node.subtitle, href: NNS_API }],
                    provenance: 'observed',
                    hint: 'OVN-Kubernetes attaches every pod and logical port here. nmstate reports '
                        + 'only its ports (state: ignore), so this node is derived from their controller fields.'
                },
                // Synthetic: nmstate reports no br-int bridge to classify.
                ...interfaceConfiguredByFacts({ name: bridge?.name || 'br-int', type: 'ovs-bridge' } as Interface, ctx,
                    'OVN-Kubernetes creates the integration bridge on every node.'),
                {
                    label: 'Management Ports',
                    value: managementPorts.map((port): FactItem => {
                        const addresses = getIpv4Addresses(port).join(', ');
                        const vrfName = vrfByPort.get(port.name);
                        const association = vrfName
                            ? ` — VRF ${vrfName}`
                            : (port.name === 'ovn-k8s-mp0' ? ' — default network' : '');
                        return { text: `${port.name}${addresses ? ` ${addresses}` : ''}${association}` };
                    }),
                    provenance: 'observed',
                    hint: 'One per network: ovn-k8s-mp0 serves the default cluster network, and each '
                        + 'Primary UDN/CUDN adds its own, enslaved into that network\'s VRF.',
                    emptyText: 'No management ports reported in NNS.'
                },
                {
                    label: 'Patch Ports',
                    value: patchPorts.map((port): FactItem => {
                        const peer = ctx.interfaces.find((iface) => iface.name === port.patch?.peer);
                        const provider = peer?.controller || peer?.master || 'unknown';
                        return { text: `${provider}: ${port.name} ↔ ${port.patch?.peer}` };
                    }),
                    provenance: 'observed',
                    hint: 'Reciprocal patch.peer pairs cable br-int to each provider bridge.',
                    emptyText: 'No patch ports reported in NNS.'
                },
                {
                    // Which network each pair is for -- including the unqualified one,
                    // which is the cluster default network's (ovn-recon-s3t.29).
                    label: 'Patched Networks',
                    value: getNetworkPatchPorts(ctx.interfaces).map((port) => patchedNetworkItem(port, ctx)),
                    provenance: 'inferred',
                    hint: PATCHED_NETWORKS_HINT
                },
                ...(internalPort
                    ? [{
                        label: 'Internal Port',
                        value: `${internalPort.name}${getIpv4Addresses(internalPort).length > 0
                            ? ` ${getIpv4Addresses(internalPort).join(', ')}` : ' (no address)'}`,
                        provenance: 'observed',
                        // An attribute, not a node: the rule from ovn-recon-s3t.26.
                        hint: 'The bridge\'s own OVS internal port. It is shown here as an attribute '
                            + 'of the bridge rather than as a separate node.'
                    } as Fact]
                    : [])
            ];
        }
    },
    'ovs-bond': {
        label: 'OVS bond',
        facts: ovsBondFacts
    },
    other: {
        label: 'Other'
    }
};
