import type { BgpSources } from './bgpModel';
import { sourceOf, SourceStatus } from './cnoConfigModel';
import type { NetworkConfigSources } from './useNetworkConfigSources';

/**
 * Whether each cluster-wide list was read (ovn-recon-apq). A refused or failed watch
 * hands back no objects, the same as a cluster that has none, so a count taken from
 * the list alone says 0 for "you may not see these". Everything the explorer counts
 * asks here first: a count is stated only for a list that answered.
 *
 * `absent` means the cluster does not serve the kind. For a network kind that is a
 * true "none"; without NodeNetworkState nothing is known about the nodes.
 */

/** What the console's watch reports for a kind it has no model for (the SDK's NoModelError). */
const NO_MODEL_MESSAGE = 'Model does not exist';

/** One list watch's status. An empty list is an answer (`ok`), not an absence. */
export const listStatusOf = (loaded: boolean, error: unknown): SourceStatus => {
    if ((error as { message?: unknown } | undefined)?.message === NO_MODEL_MESSAGE) return 'absent';
    if (error || !loaded) return sourceOf(undefined, loaded, error).status;
    return 'ok';
};

/** The cluster-wide lists the explorer counts, or evaluates its findings from. */
export interface ClusterReads {
    nodeNetworkStates: SourceStatus;
    nodes: SourceStatus;
    cudns: SourceStatus;
    udns: SourceStatus;
    nads: SourceStatus;
    routeAdvertisements: SourceStatus;
    enactments: SourceStatus;
    vteps: SourceStatus;
    multiNetworkPolicies: SourceStatus;
}

const LABEL: Record<keyof ClusterReads, string> = {
    nodeNetworkStates: 'NodeNetworkStates',
    nodes: 'Nodes',
    cudns: 'ClusterUserDefinedNetworks',
    udns: 'UserDefinedNetworks',
    nads: 'NetworkAttachmentDefinitions',
    routeAdvertisements: 'RouteAdvertisements',
    enactments: 'NodeNetworkConfigurationEnactments',
    vteps: 'VTEPs',
    multiNetworkPolicies: 'MultiNetworkPolicies',
};

/** Refused or failed. A kind the cluster does not serve is not unread: it has none. */
export const isUnread = (status: SourceStatus): boolean => status === 'forbidden' || status === 'error';

interface Unread {
    label: string;
    status: SourceStatus;
}

const unreadOf = (reads: ClusterReads, keys: (keyof ClusterReads)[]): Unread[] =>
    keys.filter((key) => isUnread(reads[key])).map((key) => ({ label: LABEL[key], status: reads[key] }));

const joined = (labels: string[]): string =>
    (labels.length < 2 ? labels.join('') : `${labels.slice(0, -1).join(', ')} and ${labels[labels.length - 1]}`);

/** "Nodes and VTEPs are not visible to you; UserDefinedNetworks could not be read"; undefined for nothing unread. */
const describeUnread = (unread: Unread[]): string | undefined => {
    const labels = (status: SourceStatus) => unread.filter((entry) => entry.status === status).map((entry) => entry.label);
    const forbidden = labels('forbidden');
    const failed = labels('error');
    const text = [
        forbidden.length > 0 && `${joined(forbidden)} are not visible to you`,
        failed.length > 0 && `${joined(failed)} could not be read`,
    ].filter(Boolean).join('; ');
    return text === '' ? undefined : text.charAt(0).toUpperCase() + text.slice(1);
};

/** Whether a group of objects can be counted, and what to say in the count's place. */
export interface CountRead {
    /** Every list behind the count has answered. */
    known: boolean;
    /** Why the count is left out; unset while it is only loading. */
    note?: string;
}

/** The nodes, which are counted from their NodeNetworkStates. */
export const nodesRead = ({ nodeNetworkStates: status }: ClusterReads): CountRead => {
    if (status === 'forbidden') return { known: false, note: 'not visible to you' };
    if (status === 'error') return { known: false, note: 'could not be read' };
    if (status === 'absent') return { known: false, note: 'no NodeNetworkState' };
    return { known: status === 'ok' };
};

/** Why NodeNetworkStates are missing, when they are: the start of a sentence. */
export const unreadNodeStatesText = ({ nodeNetworkStates: status }: ClusterReads): string =>
    (status === 'forbidden' ? 'NodeNetworkStates are not visible to you' : 'NodeNetworkStates could not be read');

const NETWORK_LISTS: (keyof ClusterReads)[] = ['cudns', 'udns', 'nads'];

/** The networks, counted from three kinds: one unread kind leaves the total unknown. */
export const networksRead = (reads: ClusterReads): CountRead => {
    const unread = unreadOf(reads, NETWORK_LISTS);
    if (unread.length > 0) {
        const why = unread.some((entry) => entry.status === 'forbidden') ? 'not visible to you' : 'could not be read';
        // Where another kind answered, what is listed is real, and not all there is.
        return { known: false, note: NETWORK_LISTS.some((key) => reads[key] === 'ok') ? `some ${why}` : why };
    }
    return { known: NETWORK_LISTS.every((key) => reads[key] !== 'loading') };
};

/** Which network kinds are missing from the networks table, as a sentence. */
export const unreadNetworksText = (reads: ClusterReads): string | undefined => {
    const text = describeUnread(unreadOf(reads, NETWORK_LISTS));
    return text && `${text}.`;
};

/**
 * What the findings could not be checked against, as a sentence, other than
 * NodeNetworkStates (whose absence leaves every node's findings unknown and is said
 * separately). Undefined when every input answered: only then does "none" mean none.
 */
export const unreadFindingInputsText = (
    reads: ClusterReads,
    bgp: BgpSources,
    networkConfig: NetworkConfigSources,
): string | undefined => {
    const unread = unreadOf(reads, [
        'nodes', 'cudns', 'udns', 'nads', 'routeAdvertisements', 'enactments', 'vteps', 'multiNetworkPolicies',
    ]);
    if (isUnread(bgp.frrConfigurations.status)) unread.push({ label: 'FRRConfigurations', status: bgp.frrConfigurations.status });
    if (isUnread(bgp.bgpSessionStates.status)) unread.push({ label: 'BGPSessionStates', status: bgp.bgpSessionStates.status });
    const { operatorNetwork, configNetwork, clusterOperator, featureGate, infrastructure, configMaps } = networkConfig;
    const config = [operatorNetwork, configNetwork, clusterOperator, featureGate, infrastructure, ...Object.values(configMaps)]
        .map((source) => source.status)
        .filter(isUnread);
    if (config.length > 0) {
        unread.push({ label: 'the cluster network settings', status: config.includes('forbidden') ? 'forbidden' : 'error' });
    }
    const text = describeUnread(unread);
    return text && `${text}, so findings that need them may be missing.`;
};
