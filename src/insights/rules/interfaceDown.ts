import {
    findEvpnNetworkForDevice, getBondMembers, getOvsBonds, parseNadConfig
} from '../../components/nodeVisualizationSelectors';
import type { GraphContext } from '../../topology/context';
import { interfaceNodeId } from '../../topology/ids';
import type { Interface } from '../../types';
import { getActiveBridgeMappings, getBridgeUplinks } from '../network';
import { getVrfPorts } from '../../topology/vrfPorts';
import { interfacePath, interfaceRemedy, nnsFact, nodeNameOf } from '../node';
import { makeFinding, nadRef } from '../refs';
import type { Evidence, PhysicalRule } from '../types';

const NAD_BRIDGE_TYPES = ['bridge', 'cnv-bridge'];

/**
 * The EVPN network an interface was created for, when the interface is one of the
 * per-network devices OVN-Kubernetes makes for EVPN (its L2/L3 SVI, a port of the
 * network's VRF, or its OVS-side port) AND the network it resolves to declares EVPN.
 *
 * Read from the same data the EVPN drawer facts use (findEvpnNetworkForDevice: the
 * device name resolved through the CUDN names and the NADs' network-id annotation),
 * then confirmed against the network itself: a CUDN's spec.network.evpn, or the evpn
 * block of that network's NAD config. A device name that merely looks like svl2.* but
 * resolves to no network, or to one that declares no EVPN, is not matched.
 */
export const evpnNetworkOfInterface = (
    iface: Pick<Interface, 'name'>,
    ctx: Pick<GraphContext, 'cudns' | 'udns' | 'nads'>
): string | undefined => {
    const device = findEvpnNetworkForDevice(iface.name, ctx.cudns, ctx.udns, ctx.nads);
    const network = device?.network;
    if (!network) return undefined;
    if (network.kind === 'cudn') {
        const cudn = ctx.cudns.find((candidate) => candidate.metadata?.name === network.name);
        if (cudn?.spec?.network?.evpn) return `ClusterUserDefinedNetwork ${network.name}`;
    }
    const nad = device.nad && ctx.nads.find((candidate) =>
        candidate.metadata?.name === device.nad?.name
        && (candidate.metadata?.namespace || 'default') === device.nad?.namespace);
    if (nad && parseNadConfig(nad.spec?.config)?.evpn) {
        return network.kind === 'cudn'
            ? `ClusterUserDefinedNetwork ${network.name}`
            : `UserDefinedNetwork ${network.namespace}/${network.name}`;
    }
    return undefined;
};

/**
 * interface-down: an interface that matters is down. It matters when it is
 *
 *   - a port of a VRF (named in vrf.port, or enslaved to the VRF), or
 *   - an uplink of a bridge one of this node's bridge mappings names, or
 *   - a bridge a bridge-type NAD attaches to, or an uplink of one.
 *
 * Unused NICs are down on most hosts and are not reported. Bond members are left to
 * bond-degraded, which can say how many of the bond's members remain. That holds for
 * the members of an OVS bond too (ovn-recon-1tw.4): they report only `controller:
 * <bridge>`, so they would otherwise be reported here as uplinks of the bridge as well.
 *
 * The EVPN devices of a network (evpnNetworkOfInterface) are not reported either
 * (ovn-recon-7i6.2): the SVI, a VLAN port of the network's VRF, is down on every node
 * of a healthy cluster while the EVPN bridge and VXLAN device are up, so down is their
 * normal state. An ordinary port of the same VRF is still reported.
 */
export const interfaceDown: PhysicalRule = {
    id: 'interface-down',
    severity: 'warning',
    scope: 'node',
    domain: 'physical',
    title: 'Interface carrying traffic is down',
    evaluate: ({ node: ctx }) => {
        if (!ctx || ctx.interfaces.length === 0) return [];
        const node = nodeNameOf(ctx);
        const byName = new Map(ctx.interfaces.map((iface) => [iface.name, iface]));
        const reasons = new Map<string, Evidence[]>();
        const addReason = (iface: Interface | undefined, evidence: Evidence) => {
            if (!iface) return;
            const list = reasons.get(iface.name) ?? [];
            if (!list.some((e) => e.fact === evidence.fact)) list.push(evidence);
            reasons.set(iface.name, list);
        };

        const vrfs = ctx.interfaces.filter((iface) => iface.type === 'vrf');
        vrfs.forEach((vrf) => getVrfPorts(vrf).forEach((port) => addReason(byName.get(port), nnsFact(
            ctx, `${port} is a port of VRF ${vrf.name}.`, interfacePath(vrf.name, 'vrf.port')))));
        const vrfNames = new Set(vrfs.map((vrf) => vrf.name));
        ctx.interfaces.forEach((iface) => {
            const controller = iface.controller || iface.master;
            if (controller && vrfNames.has(controller)) {
                addReason(iface, nnsFact(ctx, `${iface.name} is enslaved to VRF ${controller}.`,
                    interfacePath(iface.name, 'controller')));
            }
        });

        getActiveBridgeMappings(ctx.nns).forEach((mapping) => {
            getBridgeUplinks(mapping.bridge, ctx.interfaces).forEach((uplink) => addReason(uplink, nnsFact(
                ctx,
                `${uplink.name} is an uplink of bridge ${mapping.bridge}, which physical network ${mapping.localnet} is mapped to.`,
                interfacePath(uplink.name, 'controller'))));
        });

        ctx.nads.forEach((nad) => {
            const config = parseNadConfig(nad.spec?.config);
            const bridge = typeof config?.bridge === 'string' ? config.bridge : undefined;
            if (!bridge || !NAD_BRIDGE_TYPES.includes(String(config?.type))) return;
            const ref = nadRef(nad);
            const nadName = `${ref.namespace}/${ref.name}`;
            const fact = (text: string): Evidence => ({ fact: text, sources: [ref], path: 'spec.config.bridge' });
            addReason(byName.get(bridge), fact(`NetworkAttachmentDefinition ${nadName} attaches to bridge ${bridge}.`));
            getBridgeUplinks(bridge, ctx.interfaces).forEach((uplink) => addReason(uplink, fact(
                `${uplink.name} is an uplink of bridge ${bridge}, which NetworkAttachmentDefinition ${nadName} attaches to.`)));
        });

        const bondMembers = new Set([
            ...ctx.interfaces.filter((iface) => iface.type === 'bond').flatMap((bond) => getBondMembers(bond)),
            ...getOvsBonds(ctx.interfaces).flatMap((bond) => bond.members.map((member) => member.name))
        ]);

        return ctx.interfaces
            .filter((iface) => iface.state === 'down' && reasons.has(iface.name) && !bondMembers.has(iface.name)
                && !evpnNetworkOfInterface(iface, ctx))
            .map((iface) => makeFinding({
                ruleId: interfaceDown.id,
                severity: interfaceDown.severity,
                subject: { kind: 'graph-node', node, graphNodeId: interfaceNodeId(iface, ctx) },
                scope: { node },
                summary: `Interface ${iface.name} on ${node} is down.`,
                evidence: [
                    nnsFact(ctx, `${iface.name} (${iface.type}) is in state down.`, interfacePath(iface.name, 'state')),
                    ...(reasons.get(iface.name) ?? [])
                ],
                remedy: interfaceRemedy(
                    ctx,
                    iface.name,
                    (policy) => `Check ${iface.name} as NodeNetworkConfigurationPolicy ${policy} configures it, `
                        + 'and the link or device beneath it.',
                    `Check ${iface.name} on ${node}: the link, the switch port or device beneath it, `
                        + 'and whatever is meant to bring it up.'
                )
            }));
    }
};
