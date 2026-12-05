import { parseNadConfig } from '../../components/nodeVisualizationSelectors';
import { makeFinding, nadRef, nnsRef } from '../refs';
import type { PhysicalRule } from '../types';

const NAD_BRIDGE_TYPES = ['bridge', 'cnv-bridge'];
const INTERFACES_PATH = 'status.currentState.interfaces';

/**
 * nad-bridge-missing (ovn-recon-7i6.2): a bridge-type NetworkAttachmentDefinition
 * (`bridge` or `cnv-bridge`) names a bridge that no node reports as an interface, so
 * no node has the bridge its attachments are meant to join.
 *
 * Fires once per NAD, never once per node. A bridge present on only SOME nodes is
 * deliberately not a finding, as with a Localnet mapping: that is often how a cluster
 * confines a network to the nodes that carry it. Quiet when the cluster's
 * NodeNetworkState list is absent or empty, and on a config that did not parse
 * (nad-config-unparsed says that).
 */
export const nadBridgeMissing: PhysicalRule = {
    id: 'nad-bridge-missing',
    severity: 'warning',
    scope: 'network',
    domain: 'physical',
    title: 'NAD names a bridge that is on no node',
    evaluate: ({ cluster }) => {
        const states = cluster.nodeNetworkStates;
        if (!states || states.length === 0) return [];
        const reported = new Set(states.flatMap((nns) =>
            (nns.status?.currentState?.interfaces ?? []).map((iface) => iface.name)));
        const allNodes = states.map((nns) => nnsRef(nns));

        return cluster.nads.flatMap((nad) => {
            const config = parseNadConfig(nad.spec?.config);
            const bridge = typeof config?.bridge === 'string' ? config.bridge : undefined;
            if (!bridge || !NAD_BRIDGE_TYPES.includes(String(config?.type)) || reported.has(bridge)) return [];
            const ref = nadRef(nad);
            const label = `${ref.namespace}/${ref.name}`;
            return [makeFinding({
                ruleId: nadBridgeMissing.id,
                severity: nadBridgeMissing.severity,
                subject: { kind: 'k8s', ref },
                scope: { network: ref },
                summary: `NetworkAttachmentDefinition ${label} attaches to bridge ${bridge}, which no node reports.`,
                evidence: [
                    {
                        fact: `NetworkAttachmentDefinition ${label} (${config?.type}) attaches to bridge ${bridge}.`,
                        sources: [ref],
                        path: 'spec.config.bridge'
                    },
                    {
                        fact: `No interface named ${bridge} is in any of the ${states.length} nodes' NodeNetworkState.`,
                        sources: allNodes,
                        path: INTERFACES_PATH
                    }
                ],
                remedy: {
                    text: `Create ${bridge} with a NodeNetworkConfigurationPolicy on the nodes that should carry ${label}, `
                        + 'or point the NetworkAttachmentDefinition at a bridge that exists.',
                    target: ref,
                    path: 'spec.config.bridge'
                }
            })];
        });
    }
};
