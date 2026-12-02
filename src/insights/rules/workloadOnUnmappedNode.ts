import { getActiveBridgeMappings, getLocalnetNetworks, localnetNadKeys } from '../network';
import { makeFinding, nadRefByName, nnsRef, nodeRef } from '../refs';
import type { Finding, PhysicalRule } from '../types';

const MAPPINGS_PATH = 'status.currentState.ovn.bridge-mappings';

const countText = (count: number, noun: string): string => `${count} ${noun}${count === 1 ? '' : 's'}`;

/** "2 pods and 1 VM launcher pod", leaving out a kind with none. */
const workloadText = (pods: number, virtLaunchers: number): string =>
    [pods > 0 ? countText(pods, 'pod') : '', virtLaunchers > 0 ? countText(virtLaunchers, 'VM launcher pod') : '']
        .filter(Boolean)
        .join(' and ');

/**
 * workload-on-unmapped-node (ovn-recon-7i6.2): a pod or VM attached to a Localnet
 * network runs on a node that has no bridge mapping for the network's physical
 * network, while other nodes do map it. The pod starts and holds a port on the
 * network's switch, but its traffic has no way off that host.
 *
 * This is the breakage behind partial coverage, which on its own is deliberately not
 * a finding (README.md). A physical network mapped on NO node is `localnet-unmapped`,
 * once on the network; it is not repeated here per node.
 *
 * Where the pods are comes from the collector's attachment counts (the
 * Logical_Switch_Port rows of each live zone): counts, no pod names. Quiet without
 * that answer, without the cluster's NodeNetworkStates, and for a node with no
 * NodeNetworkState, whose mappings are unknown rather than missing.
 *
 * One finding per network per node, on the network object, scoped to the node: it
 * shows on the network's page, on the node's Findings tab and on the network's graph
 * node on that node alone. It reads ctx.cluster only, so it is a network-scope rule to
 * the evaluator.
 */
export const workloadOnUnmappedNode: PhysicalRule = {
    id: 'workload-on-unmapped-node',
    severity: 'warning',
    scope: 'network',
    domain: 'physical',
    title: 'Workload on a node without its Localnet mapping',
    evaluate: ({ cluster }) => {
        const states = cluster.nodeNetworkStates;
        const attachments = cluster.attachments;
        if (!states || states.length === 0 || !attachments) return [];

        const mappedByNode = new Map<string, Set<string>>();
        const nodesByPhysicalNetwork = new Map<string, string[]>();
        states.forEach((nns) => {
            const node = nns.metadata?.name;
            if (!node) return;
            const mapped = new Set<string>();
            getActiveBridgeMappings(nns).forEach((mapping) => {
                mapped.add(mapping.localnet);
                nodesByPhysicalNetwork.set(mapping.localnet, [...(nodesByPhysicalNetwork.get(mapping.localnet) ?? []), node]);
            });
            mappedByNode.set(node, mapped);
        });
        const counted = new Set(attachments.zones);
        const countsByNad = new Map(attachments.networks.map((network) => [network.nad, network.nodes]));

        return getLocalnetNetworks(cluster.cudns, cluster.nads).flatMap((network): Finding[] => {
            const physnet = network.physicalNetworkName;
            const mappedNodes = (nodesByPhysicalNetwork.get(physnet) ?? []).slice().sort();
            // Mapped nowhere is localnet-unmapped's, once on the network.
            if (mappedNodes.length === 0) return [];

            const onNode = new Map<string, { pods: number; virtLaunchers: number; nads: string[] }>();
            localnetNadKeys(network, cluster.cudns, cluster.nads).forEach((nad) => {
                (countsByNad.get(nad) ?? []).forEach(({ nodeName, pods, virtLaunchers }) => {
                    if (pods + virtLaunchers <= 0 || !counted.has(nodeName)) return;
                    const mapped = mappedByNode.get(nodeName);
                    if (!mapped || mapped.has(physnet)) return;
                    const sum = onNode.get(nodeName) ?? { pods: 0, virtLaunchers: 0, nads: [] };
                    onNode.set(nodeName, {
                        pods: sum.pods + pods,
                        virtLaunchers: sum.virtLaunchers + virtLaunchers,
                        nads: [...sum.nads, nad]
                    });
                });
            });

            return Array.from(onNode.entries()).sort(([a], [b]) => a.localeCompare(b)).map(([node, sum]) => {
                const workloads = workloadText(sum.pods, sum.virtLaunchers);
                const total = sum.pods + sum.virtLaunchers;
                return makeFinding({
                    ruleId: workloadOnUnmappedNode.id,
                    severity: workloadOnUnmappedNode.severity,
                    subject: { kind: 'k8s', ref: network.ref },
                    scope: { node, network: network.ref },
                    summary: `${workloads} on ${node} ${total === 1 ? 'is' : 'are'} attached to ${network.ref.kind} `
                        + `${network.ref.name}, but ${node} has no bridge mapping for its physical network ${physnet}.`,
                    evidence: [
                        {
                            fact: `${network.ref.kind} ${network.ref.name} names physical network ${physnet}.`,
                            sources: [network.ref],
                            path: network.physicalNetworkPath,
                            inferred: network.physicalNetworkInferred
                        },
                        {
                            fact: `${workloads} on ${node} ${total === 1 ? 'holds' : 'hold'} a port on the network through `
                                + `${sum.nads.join(', ')}.`,
                            sources: sum.nads.map((nad) => {
                                const [namespace, name] = nad.split('/');
                                return nadRefByName(namespace, name);
                            }),
                            origin: `the collector's attachment counts, from the Logical_Switch_Port rows of ${node}'s zone `
                                + `(${attachments.metadata.generatedAt})`
                        },
                        {
                            fact: `No bridge mapping names ${physnet} on ${node}.`,
                            sources: [nnsRef(node)],
                            path: MAPPINGS_PATH
                        },
                        {
                            fact: `${physnet} is mapped on ${mappedNodes.length} of ${states.length} nodes: ${mappedNodes.join(', ')}.`,
                            sources: mappedNodes.map((name) => nnsRef(name)),
                            path: MAPPINGS_PATH
                        }
                    ],
                    remedy: {
                        text: `Map ${physnet} to a bridge on ${node} with a NodeNetworkConfigurationPolicy, or keep workloads `
                            + `on ${network.ref.name} to the nodes that map it (a node selector or affinity on the pods and VMs).`,
                        target: nodeRef(node),
                        verb: 'view'
                    }
                });
            });
        });
    }
};
