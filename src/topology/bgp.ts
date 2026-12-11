import { hostSubnetsOf, NetworkIdentity, vrfBgp, VrfBgp } from '../components/bgpModel';
import { findPrimaryNetworkForVrf } from '../components/nodeVisualizationSelectors';
import type { Interface } from '../types';
import type { GraphContext } from './context';

/**
 * BGP for one VRF of the node a GraphContext describes (ovn-recon-az0.2): the VRF's
 * Primary network (findPrimaryNetworkForVrf), the RouteAdvertisements that advertise
 * it, and what the node's generated FRRConfiguration and BGPSessionStates say. The
 * one place the badge, the drawer section and the finding ask, so they cannot
 * disagree. Undefined for a VRF nothing ties to BGP.
 *
 * The node's host interface subnets go along so that the EgressIPs a leaked network's
 * router originates are told apart from its own prefixes (ovn-recon-az0.9).
 *
 * A RouteAdvertisements used to be tied to a VRF when the two shared a name. That
 * held for some VRF-lite examples and is no rule of OVN-Kubernetes; it is gone.
 */
export const vrfBgpInContext = (vrf: Interface, ctx: GraphContext): VrfBgp | undefined => {
    const node = ctx.nns?.metadata?.name || '';
    if (!vrf?.name || !node) return undefined;
    const primary = findPrimaryNetworkForVrf(vrf, ctx.cudns, ctx.udns, ctx.interfaces, ctx.nads);
    const network: NetworkIdentity | undefined = primary
        ? { kind: primary.kind, name: primary.name, namespace: primary.namespace }
        : undefined;
    return vrfBgp({ vrfName: vrf.name, node, network, hostSubnets: hostSubnetsOf(ctx.interfaces) }, ctx, ctx.bgp);
};
