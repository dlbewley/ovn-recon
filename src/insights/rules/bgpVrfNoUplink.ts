import { vrfBgpInContext } from '../../topology/bgp';
import { vrfNodeId } from '../../topology/ids';
import { bgpNetworkRef, bgpSubjectText, frrConfigurationRef } from '../bgpRefs';
import { getVrfPorts } from '../../topology/vrfPorts';
import { interfacePath, nnsFact, nodeNameOf } from '../node';
import { makeFinding, nodeRef } from '../refs';
import type { Evidence, PhysicalRule } from '../types';

const MANAGEMENT_PORT = /^ovn-k8s-mp\d+$/;

/**
 * bgp-vrf-no-uplink (ovn-recon-az0.11): the node's generated FRRConfiguration runs a
 * BGP router inside this VRF (VRF-lite) with a neighbour, and the VRF holds no port
 * but its OVN management port. The session has to leave the node through an interface
 * of the VRF, so without one FRR cannot reach the peer: this is the likely cause of a
 * bgp-session-not-established on the same VRF.
 *
 * Quiet for a leaked or EVPN network, whose session is in the default VRF, and when
 * FRRConfiguration cannot be read. What the uplink should be is not known here (a
 * VLAN, a NIC), only that there is none.
 */
export const bgpVrfNoUplink: PhysicalRule = {
    id: 'bgp-vrf-no-uplink',
    severity: 'warning',
    scope: 'node-network',
    domain: 'physical',
    title: 'VRF-lite VRF has no uplink to its BGP peer',
    evaluate: ({ node: ctx }) => {
        if (!ctx || ctx.bgp?.frrConfigurations.status !== 'ok') return [];
        const node = nodeNameOf(ctx);
        return ctx.interfaces.filter((iface) => iface.type === 'vrf').flatMap((vrf) => {
            const bgp = vrfBgpInContext(vrf, ctx);
            if (!bgp?.advertised || bgp.evpn) return [];
            const inVrf = bgp.peers.filter((peer) => peer.sessionVrf === vrf.name);
            if (inVrf.length === 0) return [];
            const ports = getVrfPorts(vrf);
            if (ports.some((port) => !MANAGEMENT_PORT.test(port))) return [];

            const network = bgpNetworkRef(bgp);
            const peers = inVrf.map((peer) => peer.address).join(', ');
            const generated = bgp.generated[0];
            const states = inVrf.filter((peer) => peer.session);
            const evidence: Evidence[] = [
                ...(generated
                    ? [{
                        fact: `FRRConfiguration ${generated.name} for ${node} has a router in VRF ${vrf.name} with `
                            + `${inVrf.length === 1 ? 'neighbour' : 'neighbours'} ${peers}.`,
                        sources: [frrConfigurationRef(generated.name, generated.namespace)],
                        path: 'spec.bgp.routers'
                    } as Evidence]
                    : []),
                nnsFact(
                    ctx,
                    ports.length > 0
                        ? `VRF ${vrf.name} holds only ${ports.join(', ')}, the OVN management port.`
                        : `VRF ${vrf.name} holds no port.`,
                    interfacePath(vrf.name, 'vrf.port')),
                ...states.map((peer): Evidence => ({
                    fact: `The session to ${peer.address} in VRF ${vrf.name} is ${peer.bgpStatus || 'in no reported state'}.`,
                    sources: [{
                        group: 'frrk8s.metallb.io', version: 'v1beta1', kind: 'BGPSessionState',
                        name: peer.session?.metadata?.name || '', namespace: peer.session?.metadata?.namespace || ''
                    }],
                    path: 'status.bgpStatus'
                }))
            ];
            return [makeFinding({
                ruleId: bgpVrfNoUplink.id,
                severity: bgpVrfNoUplink.severity,
                subject: { kind: 'graph-node', node, graphNodeId: vrfNodeId(vrf.name) },
                scope: { node, ...(network ? { network } : {}) },
                summary: `${bgpSubjectText(bgp)} peers with ${peers} from inside VRF ${vrf.name} on ${node}, `
                    + 'but the VRF has no uplink: no interface besides its OVN management port. '
                    + 'A BGP session in this VRF cannot reach its peer.',
                evidence,
                remedy: {
                    text: `Give VRF ${vrf.name} an interface on ${node} that reaches ${peers} (for VRF-lite, usually a VLAN `
                        + 'sub-interface with an address in the peer\'s subnet, added to the VRF by a '
                        + 'NodeNetworkConfigurationPolicy).',
                    target: network ?? nodeRef(node),
                    verb: 'view'
                }
            })];
        });
    }
};
