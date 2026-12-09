import { FRR_NAMESPACE, routeAdvertisementAccepted, VrfBgp } from '../../components/bgpModel';
import { vrfBgpInContext } from '../../topology/bgp';
import { vrfNodeId } from '../../topology/ids';
import { nodeNameOf } from '../node';
import { cudnRef, makeFinding } from '../refs';
import type { Evidence, K8sRef, PhysicalRule } from '../types';

const FRR_GROUP = 'frrk8s.metallb.io';
const FRR_VERSION = 'v1beta1';

const raRef = (name: string): K8sRef => ({ group: 'k8s.ovn.org', version: 'v1', kind: 'RouteAdvertisements', name });

const networkRefOf = (bgp: VrfBgp): K8sRef | undefined => {
    if (!bgp.network) return undefined;
    return bgp.network.kind === 'cudn'
        ? cudnRef(bgp.network.name)
        : { group: 'k8s.ovn.org', version: 'v1', kind: 'UserDefinedNetwork', name: bgp.network.name, namespace: bgp.network.namespace };
};

/**
 * bgp-session-not-established (ovn-recon-az0.2): a RouteAdvertisements that advertises
 * a network this node serves is Accepted, the node's generated FRRConfiguration names
 * the network's VRF with at least one neighbour, and no session to those neighbours is
 * Established. The network's routes are then not reaching any peer from this node.
 *
 * Read from watched objects alone: the RouteAdvertisements' own Accepted condition, the
 * generated FRRConfiguration and the node's BGPSessionStates. Quiet when either FRR-K8s
 * kind cannot be read or is not served, when the RouteAdvertisements is not Accepted
 * (that is its own condition to read), and when no BGPSessionState exists for any of
 * the peers: a state nobody reported is not a state.
 */
export const bgpSessionNotEstablished: PhysicalRule = {
    id: 'bgp-session-not-established',
    severity: 'warning',
    scope: 'node-network',
    domain: 'physical',
    title: 'Advertised network has no Established BGP session',
    evaluate: ({ node: ctx }) => {
        if (!ctx || ctx.bgp?.frrConfigurations.status !== 'ok' || ctx.bgp.bgpSessionStates.status !== 'ok') return [];
        const node = nodeNameOf(ctx);
        return ctx.interfaces.filter((iface) => iface.type === 'vrf').flatMap((vrf) => {
            const bgp = vrfBgpInContext(vrf, ctx);
            if (!bgp?.advertised) return [];
            const accepted = bgp.routeAdvertisements.filter((entry) => routeAdvertisementAccepted(entry.resource) === true);
            const reported = bgp.peers.filter((peer) => peer.session);
            if (accepted.length === 0 || reported.length === 0) return [];
            if (reported.some((peer) => peer.bgpStatus === 'Established')) return [];

            const network = networkRefOf(bgp);
            const names = accepted.map((entry) => entry.name).join(', ');
            const what = network ? `${network.kind} ${network.name}` : `VRF ${vrf.name}`;
            const generated = bgp.generated[0];
            const evidence: Evidence[] = [
                {
                    fact: `RouteAdvertisements ${names} ${accepted.length === 1 ? 'is' : 'are'} Accepted and `
                        + `advertise${accepted.length === 1 ? 's' : ''} ${what}.`,
                    sources: accepted.map((entry) => raRef(entry.name)),
                    path: 'status.conditions[type=Accepted]'
                },
                ...(generated
                    ? [{
                        fact: `FRRConfiguration ${generated.name} for ${node} names VRF ${vrf.name} with `
                            + `${bgp.peers.length === 1 ? 'neighbour' : 'neighbours'} ${bgp.peers.map((peer) => peer.address).join(', ')}.`,
                        sources: [{
                            group: FRR_GROUP, version: FRR_VERSION, kind: 'FRRConfiguration',
                            name: generated.name, namespace: generated.namespace
                        }],
                        path: 'spec.bgp.routers'
                    } as Evidence]
                    : []),
                ...reported.map((peer): Evidence => ({
                    fact: `The session to ${peer.address} in the ${peer.sessionVrf || 'default'} VRF is ${peer.bgpStatus || 'in no reported state'}`
                        + `${peer.bfdStatus ? ` (BFD ${peer.bfdStatus})` : ''}.`,
                    sources: [{
                        group: FRR_GROUP, version: FRR_VERSION, kind: 'BGPSessionState',
                        name: peer.session?.metadata?.name || '', namespace: peer.session?.metadata?.namespace || FRR_NAMESPACE
                    }],
                    path: 'status.bgpStatus'
                }))
            ];
            return [makeFinding({
                ruleId: bgpSessionNotEstablished.id,
                severity: bgpSessionNotEstablished.severity,
                subject: { kind: 'graph-node', node, graphNodeId: vrfNodeId(vrf.name) },
                scope: { node, ...(network ? { network } : {}) },
                summary: `${what} is advertised from ${node} by RouteAdvertisements ${names}, `
                    + `but no BGP session to ${bgp.peers.length === 1 ? 'its peer' : 'its peers'} is Established.`,
                evidence,
                remedy: bgp.frrPod
                    ? {
                        text: `Check the peer and the path to it from ${node}; on the node's frr-k8s pod, `
                            + '"vtysh -c \'show bgp vrf all summary\'" says why the session is not up.',
                        target: { group: '', version: 'v1', kind: 'Pod', name: bgp.frrPod.name, namespace: bgp.frrPod.namespace },
                        verb: 'view'
                    }
                    : {
                        text: `Check the peer and the path to it from ${node}, and the neighbour the source FRRConfiguration names.`,
                        target: raRef(accepted[0].name),
                        verb: 'view'
                    }
            })];
        });
    }
};
