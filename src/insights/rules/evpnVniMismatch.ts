import { vrfBgpInContext } from '../../topology/bgp';
import { rawEvpnProblems, vrfEvpnInContext } from '../../topology/evpn';
import { vrfNodeId } from '../../topology/ids';
import { bgpNetworkRef, bgpSubjectText, frrConfigurationRef } from '../bgpRefs';
import { nodeNameOf } from '../node';
import { makeFinding, nodeRef } from '../refs';
import type { Evidence, PhysicalRule } from '../types';

/**
 * evpn-vni-mismatch (ovn-recon-az0.11): a network carried over EVPN declares a VNI and
 * route target, and the raw `l2vpn evpn` part of this node's generated FRRConfiguration
 * names another VNI, another route target, or leaves the network's MAC-VRF out. FRR
 * would then advertise the network under identifiers its peers do not expect.
 *
 * Only the `vni` and `route-target` lines are read (parseRawEvpnVnis). Quiet when
 * FRRConfiguration cannot be read, for a network that is not EVPN, and for a node with
 * no configuration generated for the network (route-advertisement-not-generated).
 */
export const evpnVniMismatch: PhysicalRule = {
    id: 'evpn-vni-mismatch',
    severity: 'warning',
    scope: 'node-network',
    domain: 'physical',
    title: 'EVPN network and FRR configuration disagree on VNI or route target',
    evaluate: ({ node: ctx }) => {
        if (!ctx || ctx.bgp?.frrConfigurations.status !== 'ok') return [];
        const node = nodeNameOf(ctx);
        return ctx.interfaces.filter((iface) => iface.type === 'vrf').flatMap((vrf) => {
            const bgp = vrfBgpInContext(vrf, ctx);
            if (!bgp?.evpn) return [];
            const evpn = vrfEvpnInContext(vrf, ctx);
            if (!evpn) return [];
            const problems = rawEvpnProblems(evpn, bgp.rawEvpn);
            if (problems.length === 0) return [];

            const network = bgpNetworkRef(bgp);
            const declared = evpn.vrfs
                .map((entry) => `${entry.kind}${entry.vni !== undefined ? ` VNI ${entry.vni}` : ''}`
                    + `${entry.routeTarget ? ` (route target ${entry.routeTarget})` : ''}`)
                .join(', ');
            const sources = bgp.generated.map((entry) => frrConfigurationRef(entry.name, entry.namespace));
            const evidence: Evidence[] = [
                {
                    fact: `${bgpSubjectText(bgp)} declares ${declared || 'no EVPN VRF'}.`,
                    sources: network ? [network] : [],
                    path: bgp.network?.kind === 'udn' ? 'spec.evpn' : 'spec.network.evpn'
                },
                ...problems.map((fact): Evidence => ({ fact, sources, path: 'spec.raw.rawConfig' }))
            ];
            return [makeFinding({
                ruleId: evpnVniMismatch.id,
                severity: evpnVniMismatch.severity,
                subject: { kind: 'graph-node', node, graphNodeId: vrfNodeId(vrf.name) },
                scope: { node, ...(network ? { network } : {}) },
                summary: `${bgpSubjectText(bgp)} is carried over EVPN, and the FRR configuration generated for ${node} `
                    + 'does not carry the VNI or route target the network declares.',
                evidence,
                remedy: {
                    text: 'OVN-Kubernetes generates this configuration from the network, so a difference usually means the '
                        + 'network changed after it was generated, or the generation failed: compare the two and check the '
                        + 'RouteAdvertisements\' conditions.',
                    target: sources[0] ?? network ?? nodeRef(node),
                    verb: 'view'
                }
            })];
        });
    }
};
