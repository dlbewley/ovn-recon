import type { RouteAdvertisements } from '../../types';
import { vrfBgpInContext } from '../../topology/bgp';
import { vrfNodeId } from '../../topology/ids';
import { acceptedAdvertisements, bgpNetworkRef, bgpSubjectText, routeAdvertisementsRef } from '../bgpRefs';
import { nodeNameOf } from '../node';
import { makeFinding, nodeRef } from '../refs';
import type { Evidence, PhysicalRule } from '../types';

type Labels = { [key: string]: string };

/**
 * Whether a RouteAdvertisements' nodeSelector selects a node with these labels:
 * true, false, or undefined when it uses matchExpressions, which are not evaluated.
 * An empty or absent selector selects every node.
 */
export const routeAdvertisementSelectsNode = (ra: RouteAdvertisements | undefined, labels: Labels): boolean | undefined => {
    const selector = ra?.spec?.nodeSelector;
    if ((selector?.matchExpressions ?? []).length > 0) return undefined;
    return Object.entries(selector?.matchLabels ?? {}).every(([key, value]) => labels[key] === value);
};

/**
 * route-advertisement-not-generated (ovn-recon-az0.11): an Accepted RouteAdvertisements
 * advertises the network of a VRF on this node and selects the node, yet no
 * FRRConfiguration generated for the node covers the VRF. Nothing tells FRR on this
 * node to advertise the network, so its routes are not announced from here.
 *
 * Quiet when FRRConfiguration cannot be read, when the Nodes are not visible (the
 * nodeSelector cannot be checked), for a selector with matchExpressions, and for a
 * RouteAdvertisements that is not Accepted, whose own condition says why.
 */
export const routeAdvertisementNotGenerated: PhysicalRule = {
    id: 'route-advertisement-not-generated',
    severity: 'warning',
    scope: 'node-network',
    domain: 'physical',
    title: 'Accepted RouteAdvertisements generated no FRR configuration for a node',
    evaluate: ({ node: ctx, cluster }) => {
        if (!ctx || ctx.bgp?.frrConfigurations.status !== 'ok') return [];
        const node = nodeNameOf(ctx);
        const nodeObject = (cluster.nodes ?? []).find((entry) => entry.metadata?.name === node);
        if (!nodeObject) return [];
        const labels: Labels = nodeObject.metadata?.labels ?? {};
        return ctx.interfaces.filter((iface) => iface.type === 'vrf').flatMap((vrf) => {
            const bgp = vrfBgpInContext(vrf, ctx);
            if (!bgp || bgp.advertised) return [];
            const selecting = acceptedAdvertisements(bgp)
                .filter((entry) => routeAdvertisementSelectsNode(entry.resource, labels) === true);
            if (selecting.length === 0) return [];

            const network = bgpNetworkRef(bgp);
            const names = selecting.map((entry) => entry.name).join(', ');
            const one = selecting.length === 1;
            const evidence: Evidence[] = [
                {
                    fact: `RouteAdvertisements ${names} ${one ? 'is' : 'are'} Accepted and advertise${one ? 's' : ''} ${bgpSubjectText(bgp)}.`,
                    sources: selecting.map((entry) => routeAdvertisementsRef(entry.name)),
                    path: 'status.conditions[type=Accepted]'
                },
                {
                    fact: `${one ? 'Its' : 'Their'} nodeSelector selects ${node}.`,
                    sources: [nodeRef(node)],
                    path: 'metadata.labels'
                },
                {
                    fact: `No FRRConfiguration generated for ${node} covers VRF ${vrf.name}.`,
                    sources: selecting.map((entry) => routeAdvertisementsRef(entry.name)),
                    path: 'metadata.labels[k8s.ovn.org/route-advertisements]'
                }
            ];
            return [makeFinding({
                ruleId: routeAdvertisementNotGenerated.id,
                severity: routeAdvertisementNotGenerated.severity,
                subject: { kind: 'graph-node', node, graphNodeId: vrfNodeId(vrf.name) },
                scope: { node, ...(network ? { network } : {}) },
                summary: `${bgpSubjectText(bgp)} is advertised by RouteAdvertisements ${names}, which ${one ? 'is' : 'are'} `
                    + `Accepted and select${one ? 's' : ''} ${node}, but no FRR configuration was generated for the node.`,
                evidence,
                remedy: {
                    text: `Check that the RouteAdvertisements' frrConfigurationSelector matches an FRRConfiguration that applies to ${node}, `
                        + 'and the ovnkube-cluster-manager logs for why none was generated.',
                    target: routeAdvertisementsRef(selecting[0].name),
                    verb: 'view'
                }
            })];
        });
    }
};
