import type { SeverityCounts } from '../insights/selectors';
import type { ExplorerView, NetworkFolderRef } from '../routes';
import type { CountRead } from './listReads';
import { isOvnNetwork } from './networkPageModel';
import type { NetworkAddress } from './networkPageModel';
import { NETWORK_KIND_LABEL } from './overviewModel';

/**
 * The explorer's tree, as data (ovn-recon-gbr.4). Pure: the shell hands it the nodes
 * and networks it already watches, the name filter, which groups are open and what
 * the URL selects, and draws what comes back with a PatternFly TreeView.
 *
 * Three roots: Cluster, Nodes and Networks. Nodes show their role and networks their
 * kind. Networks come in the order they are handed over (the overview's: findings
 * first), flat, and are capped with a "Show N more" item until the user asks for the
 * rest; a filter lifts the cap, and the selected network is always listed.
 *
 * Findings (ovn-recon-gbr.7): a node or network with findings carries their counts as
 * a badge, and so does a closed group with such a member. The counts are the shell's
 * one evaluation (the node table's and the networks table's own), never worked out
 * here. "With findings only" narrows both groups to those members.
 *
 * Search (ovn-recon-gbr.8): while a search is open, a node or network holding results
 * carries their count as a mark, and a closed group the sum. "With search matches
 * only" narrows the tree to them. The counts are the shell's one lookup
 * (`searchMarksOf`). With both switches on, an item must have both.
 *
 * Folders (ovn-recon-4uo.1): with `groupBy` other than 'none', the Networks group holds
 * one level of folders, one per value of that dimension, and each network is in exactly
 * one. A folder is a group like Nodes and Networks: closed until the user opens it
 * (`openGroups`), open while it holds the selection or a filter or switch is on, and
 * while closed it carries its members' findings and search marks. Folders with findings
 * come first, then in the dimension's own order; the cap is per folder. A network the
 * dimension gives no folder is listed loose, ahead of the folders. To add a dimension,
 * see `NETWORK_DIMENSIONS`.
 *
 * A folder is also a place to go (ovn-recon-4uo.6): the Networks tab narrowed to it,
 * `?folder=<dimension>:<value>`. While that URL is open the folder is the selection
 * (`selectedItemId` with the tree's networks), and so it and Networks are open.
 *
 * Dimensions: Type (ovn-recon-4uo.1), Namespace and Physical network (ovn-recon-4uo.3),
 * and a label the user names (ovn-recon-4uo.4). The label is read, never written: OVN
 * Recon offers no way to move a network between folders. Users label with oc or the
 * console.
 */

/** How many networks the tree lists before "Show N more", ungrouped (`groupBy: 'none'`). */
export const TREE_NETWORK_LIMIT = 10;
/** How many networks one folder lists before its own "Show N more"; loose networks likewise. */
export const NETWORK_FOLDER_LIMIT = 25;

export const CLUSTER_ITEM_ID = 'cluster';
export const NODES_GROUP_ID = 'nodes';
export const NETWORKS_GROUP_ID = 'networks';

/**
 * The "Show N more" item of a capped list: of the Networks group's own list (the flat
 * list, or the loose networks ahead of the folders), or of a folder. Its `moreOf` is
 * that group's id, which is what lifts the cap once it is in `uncapped`.
 */
export const moreNetworksId = (groupId: string): string => `${groupId}:more`;
export const MORE_NETWORKS_ID = moreNetworksId(NETWORKS_GROUP_ID);

export type ExplorerTreeItemKind = 'cluster' | 'group' | 'node' | 'network' | 'more';

export interface ExplorerTreeItem {
    /** Unique in the tree, and stable across renders: what selection and open groups key on. */
    id: string;
    kind: ExplorerTreeItemKind;
    /** What the item is called: the node name, or `namespace/name` for a namespaced network. */
    label: string;
    /** Drawn after the label, quieter: a node's role, a network's kind, why a group has no count. */
    detail?: string;
    /** A node's name, for a node item. */
    node?: string;
    /** A network's address, for a network item. */
    network?: NetworkAddress;
    /** A group's members, after the filter and the cap. */
    children?: ExplorerTreeItem[];
    /** A group's badge: how many members match the filter, before the cap. Unset when they could not all be read. */
    count?: number;
    /** A group is open: the user opened it, the filter is on, or it holds the selection. */
    expanded?: boolean;
    /** The "Show N more" item: how many networks it stands for. */
    hidden?: number;
    /** The "Show N more" item: the id of the group or folder whose cap it lifts (`uncapped`). */
    moreOf?: string;
    /** A network folder (a group inside Networks): the dimension and the value it stands for. */
    folder?: { dimension: NetworkDimensionId; value: string };
    /**
     * Findings to badge: a node's or network's own, or, on a closed group, its members'
     * (after the filter, before the cap). Unset when there are none to show.
     */
    findings?: SeverityCounts;
    /** Search results it holds, or on a closed group its members' sum. Unset for none. */
    matches?: number;
}

export interface ExplorerTreeNode {
    name: string;
    /** From the node's role labels; empty when it has none. */
    role: string;
    /** The node's findings, as the node table counts them. */
    findings?: SeverityCounts;
    /** Results of the open search on the node. */
    matches?: number;
}

/**
 * A network as the tree needs it: its address, its findings as the networks table
 * counts them, the open search's results on it, and what folders are made from, as
 * `NetworkRecord` spells it (the shell copies the fields over; all optional, so a
 * caller that does not group need not pass them).
 */
export type ExplorerTreeNetwork = NetworkAddress & {
    findings?: SeverityCounts;
    matches?: number;
    /** `Localnet`, `Layer2` or `Layer3`; for a NAD outside OVN-Kubernetes, its CNI type. */
    topology?: string;
    /** `Primary` or `Secondary`; unset where the network does not say. */
    role?: string;
    /** The CNI plugin type, for a NAD: what tells an OVN-Kubernetes NAD from another CNI's. */
    cniType?: string;
    /** The NAD of the cluster's default pod network: listed first, in no folder. */
    clusterDefault?: boolean;
    /**
     * A Localnet network's physical network, read or inferred (the record says which;
     * the tree does not mark an inferred one). The Physical network folders (ovn-recon-4uo.3).
     */
    physicalNetworkName?: string;
    /**
     * The CUDN's, UDN's or NAD's own labels, for the Label folders (ovn-recon-4uo.4). A NAD
     * a CUDN or UDN generated is not listed on its own, so its owner's labels are what count.
     */
    labels?: Record<string, string>;
};

// --- Network folders (ovn-recon-4uo.1) ---------------------------------------------------

/**
 * What the Networks group is grouped by. 'none' is the flat list; every other value is
 * a dimension with an entry in `NETWORK_DIMENSIONS`.
 */
export type NetworkGroupBy = 'none' | 'type' | 'namespace' | 'physical-network' | 'label';
/** A dimension that makes folders: every `NetworkGroupBy` but 'none'. */
export type NetworkDimensionId = Exclude<NetworkGroupBy, 'none'>;
/** What the shell groups by until the user chooses (ovn-recon-4uo.2). */
export const DEFAULT_NETWORK_GROUP_BY: NetworkGroupBy = 'type';
/** The "Group networks by" choices, in menu order: one row per `NetworkGroupBy` (ovn-recon-4uo.2). */
export const NETWORK_GROUP_BY_OPTIONS: ReadonlyArray<{ value: NetworkGroupBy; label: string }> = [
    { value: 'none', label: 'None' },
    { value: 'type', label: 'Type' },
    { value: 'namespace', label: 'Namespace' },
    { value: 'physical-network', label: 'Physical network' },
    // The tree asks for the key right under the menu.
    { value: 'label', label: 'Label\u2026' },
];

/**
 * What a dimension may need besides the network (ovn-recon-4uo.4): the label key the
 * user groups by, from their tree preferences. Every caller that asks which folder a
 * network is in (the tree, the selection, the Networks tab's folder filter) passes the
 * same one, so tree and table cannot disagree.
 */
export interface NetworkFolderContext {
    /** The label key to group by; unset, or not a valid key, groups nothing. */
    labelKey?: string;
}

const DNS_LABEL = '[a-z0-9]([-a-z0-9]*[a-z0-9])?';
const LABEL_PREFIX = new RegExp(`^${DNS_LABEL}(\\.${DNS_LABEL})*$`);
const LABEL_NAME = /^[A-Za-z0-9]([-A-Za-z0-9_.]*[A-Za-z0-9])?$/;

/**
 * A Kubernetes label key: an optional DNS subdomain prefix of at most 253 characters and
 * a slash, then a name of at most 63, alphanumeric at both ends with `-`, `_` and `.` inside.
 */
export const isValidLabelKey = (key: unknown): key is string => {
    if (typeof key !== 'string' || key === '') return false;
    const slash = key.indexOf('/');
    const prefix = slash < 0 ? undefined : key.slice(0, slash);
    const name = slash < 0 ? key : key.slice(slash + 1);
    if (prefix !== undefined && (prefix.length > 253 || !LABEL_PREFIX.test(prefix))) return false;
    return name.length <= 63 && LABEL_NAME.test(name);
};

/** One folder of a dimension: `value` goes into the folder's id, `label` is what is drawn. */
export interface NetworkFolder {
    value: string;
    label: string;
}

export interface NetworkDimension {
    /** What the dimension is called, as the Networks tab's folder filter names it ("Type: ..."). */
    label: string;
    /**
     * The one folder a network belongs in, or undefined to list it loose, ahead of the
     * folders. Two networks are in the same folder when the values are equal; the label
     * drawn is the first one seen for a value.
     */
    folderOf: (network: ExplorerTreeNetwork, context: NetworkFolderContext) => NetworkFolder | undefined;
    /** The dimension's own order of folders (folders holding findings are put first after it). */
    compare: (a: NetworkFolder, b: NetworkFolder) => number;
    /**
     * What the Networks tab's folder filter calls the dimension, when it is not `label`
     * (the Label folders are named by their key). Undefined: this viewer cannot make
     * the dimension's folders, and a folder URL of it is treated as an unknown one.
     */
    filterLabel?: (context: NetworkFolderContext) => string | undefined;
    /** The dimension cannot group without its context (a label key): with none, the list is flat. */
    usable?: (context: NetworkFolderContext) => boolean;
}

/**
 * What the tree really groups by: a cluster with no more networks than the flat cap is
 * listed flat whatever was chosen, since folders of one or two networks are noise
 * (ovn-recon-4uo.2). The tree and the shell's selection both ask here, so a folder URL
 * on such a cluster selects Cluster rather than a folder that is not drawn.
 */
export const effectiveNetworkGroupBy = (
    groupBy: NetworkGroupBy,
    networkCount: number,
    context: NetworkFolderContext = {},
): NetworkGroupBy => {
    if (networkCount <= TREE_NETWORK_LIMIT || groupBy === 'none') return 'none';
    // "Label…" with no valid key groups nothing (ovn-recon-4uo.4).
    return NETWORK_DIMENSIONS[groupBy].usable?.(context) === false ? 'none' : groupBy;
};

/** A folder's id: stable, so it can be kept in `openGroups` and `uncapped`. */
export const networkFolderId = (dimension: NetworkDimensionId, value: string): string =>
    `${NETWORKS_GROUP_ID}:folder:${dimension}:${value}`;

/** `dimension` is one of `NETWORK_DIMENSIONS` (a URL may name any). */
export const isNetworkDimension = (dimension: string): dimension is NetworkDimensionId =>
    Object.prototype.hasOwnProperty.call(NETWORK_DIMENSIONS, dimension);

/** The network is in the folder: the dimension puts it there, exactly as the tree does. */
export const inNetworkFolder = (
    ref: NetworkFolderRef,
    network: ExplorerTreeNetwork,
    context: NetworkFolderContext = {},
): boolean =>
    isNetworkDimension(ref.dimension) && NETWORK_DIMENSIONS[ref.dimension].folderOf(network, context)?.value === ref.value;

/**
 * The folder a URL names, as these networks make it (ovn-recon-4uo.6): undefined for a
 * dimension the tree does not have or a value no network is in.
 */
export const findNetworkFolder = (
    ref: NetworkFolderRef,
    networks: ExplorerTreeNetwork[],
    context: NetworkFolderContext = {},
): { dimension: NetworkDimensionId; folder: NetworkFolder } | undefined => {
    if (!isNetworkDimension(ref.dimension)) return undefined;
    const dimension = NETWORK_DIMENSIONS[ref.dimension];
    for (const network of networks) {
        const folder = dimension.folderOf(network, context);
        if (folder?.value === ref.value) return { dimension: ref.dimension, folder };
    }
    return undefined;
};

/** The Type folders, in the order they are listed. `unknown` is an OVN network whose topology cannot be read. */
export const NETWORK_TYPE_FOLDERS: readonly NetworkFolder[] = [
    { value: 'primary-layer2', label: 'Primary · Layer2' },
    { value: 'primary-layer3', label: 'Primary · Layer3' },
    { value: 'secondary-localnet', label: 'Secondary · Localnet' },
    { value: 'secondary-layer2', label: 'Secondary · Layer2' },
    { value: 'secondary-layer3', label: 'Secondary · Layer3' },
    { value: 'other-cni', label: 'Other CNIs' },
    { value: 'unknown', label: 'Unknown topology' },
];

const typeFolder = (value: string): NetworkFolder =>
    NETWORK_TYPE_FOLDERS.find((folder) => folder.value === value)!;

const typeFolderRank = (folder: NetworkFolder): number =>
    NETWORK_TYPE_FOLDERS.findIndex((candidate) => candidate.value === folder.value);

/**
 * Role and topology combined. A Localnet network is always Secondary, and so is an OVN
 * network that states no role (OVN-Kubernetes' default for a NAD; the Networks table
 * leaves its Role cell empty). The cluster default network's NAD is in no folder.
 */
const typeFolderOf = (network: ExplorerTreeNetwork): NetworkFolder | undefined => {
    if (network.clusterDefault) return undefined;
    if (!isOvnNetwork(network)) return typeFolder('other-cni');
    const topology = (network.topology ?? '').toLowerCase();
    if (topology === 'localnet') return typeFolder('secondary-localnet');
    if (topology !== 'layer2' && topology !== 'layer3') return typeFolder('unknown');
    const role = (network.role ?? '').toLowerCase() === 'primary' ? 'primary' : 'secondary';
    return typeFolder(`${role}-${topology}`);
};

// Values of the folders a dimension makes itself, rather than from a name or label value
// it reads. Each starts with a colon, which no namespace name, physical network name
// (OVN-Kubernetes refuses `:` and `,` there) or label value can hold, so none can
// collide with a real one. A folder URL carries them as written: `namespace::cluster-scoped`.
export const CLUSTER_SCOPED_FOLDER: NetworkFolder = { value: ':cluster-scoped', label: 'Cluster-scoped' };
export const NO_PHYSICAL_NETWORK_FOLDER: NetworkFolder = { value: ':none', label: 'No physical network' };
export const UNLABELLED_FOLDER: NetworkFolder = { value: ':unlabelled', label: 'Unlabelled' };
/** A label set to the empty string, which Kubernetes allows: a folder of its own. */
export const EMPTY_LABEL_VALUE_FOLDER: NetworkFolder = { value: ':empty', label: '(empty)' };

const byName = (a: NetworkFolder, b: NetworkFolder): number =>
    a.label.localeCompare(b.label, undefined, { numeric: true });

/** `first` ahead of every other folder, `last` after them, the rest by name. */
const byNameWith = (pinned: { first?: NetworkFolder; last?: NetworkFolder }) =>
    (a: NetworkFolder, b: NetworkFolder): number => {
        const rank = (folder: NetworkFolder): number =>
            (folder.value === pinned.first?.value ? 0 : folder.value === pinned.last?.value ? 2 : 1);
        return rank(a) - rank(b) || byName(a, b);
    };

/**
 * Namespace (ovn-recon-4uo.3): a UDN or NAD under its namespace, every CUDN under one
 * Cluster-scoped folder (listing a CUDN under each namespace it selects would repeat it).
 */
const namespaceFolderOf = (network: ExplorerTreeNetwork): NetworkFolder | undefined => {
    if (network.clusterDefault) return undefined;
    if (network.kind === 'cudn' || !network.namespace) return CLUSTER_SCOPED_FOLDER;
    return { value: network.namespace, label: network.namespace };
};

/** Physical network (ovn-recon-4uo.3): what rides on physnet X. */
const physicalNetworkFolderOf = (network: ExplorerTreeNetwork): NetworkFolder | undefined => {
    if (network.clusterDefault) return undefined;
    const name = network.physicalNetworkName;
    return (network.topology ?? '').toLowerCase() === 'localnet' && name
        ? { value: name, label: name }
        : NO_PHYSICAL_NETWORK_FOLDER;
};

/** Label (ovn-recon-4uo.4): the value of the key the user names, read from the network's own labels. */
const labelFolderOf = (network: ExplorerTreeNetwork, { labelKey }: NetworkFolderContext): NetworkFolder | undefined => {
    if (network.clusterDefault || !isValidLabelKey(labelKey)) return undefined;
    const value = network.labels?.[labelKey];
    if (value === undefined) return UNLABELLED_FOLDER;
    return value === '' ? EMPTY_LABEL_VALUE_FOLDER : { value, label: value };
};

/**
 * Every dimension the Networks group can be grouped by. To add one (namespace,
 * physical network, a label): add its name to `NetworkGroupBy`, a row to
 * `NETWORK_GROUP_BY_OPTIONS`, and an entry here that says which folder a network is in
 * and how folders are ordered. `buildExplorerTree` does the rest (ids, counts, badges,
 * opening, the cap), and `ExplorerTree` draws whatever comes back. A dimension that
 * needs a field the tree's networks lack adds it to `ExplorerTreeNetwork` and to
 * `treeNetworkOf`; one that needs a parameter reads it from `NetworkFolderContext`.
 */
export const NETWORK_DIMENSIONS: Record<NetworkDimensionId, NetworkDimension> = {
    type: {
        label: 'Type',
        folderOf: typeFolderOf,
        compare: (a, b) => typeFolderRank(a) - typeFolderRank(b),
    },
    namespace: {
        label: 'Namespace',
        folderOf: namespaceFolderOf,
        compare: byNameWith({ first: CLUSTER_SCOPED_FOLDER }),
    },
    'physical-network': {
        label: 'Physical network',
        folderOf: physicalNetworkFolderOf,
        compare: byNameWith({ last: NO_PHYSICAL_NETWORK_FOLDER }),
    },
    label: {
        label: 'Label',
        folderOf: labelFolderOf,
        compare: byNameWith({ last: UNLABELLED_FOLDER }),
        // Named by the key: "example.com/team: payments". A folder URL is meaningful only to
        // a viewer grouping by the same key; with none, it is an unknown folder.
        filterLabel: ({ labelKey }) => (isValidLabelKey(labelKey) ? labelKey : undefined),
        usable: ({ labelKey }) => isValidLabelKey(labelKey),
    },
};

export interface ExplorerTreeInput {
    nodes: ExplorerTreeNode[];
    /** In the order to list them. */
    networks: ExplorerTreeNetwork[];
    /** Whether each group can be counted; a group that cannot has no badge, and says why. */
    nodesRead?: CountRead;
    networksRead?: CountRead;
    /** The name filter, as typed. */
    filter: string;
    /** Group ids the user has open. */
    openGroups: ReadonlySet<string>;
    /** The user asked for every network ("Show N more"): lifts every cap, in folders too. */
    showAllNetworks?: boolean;
    /**
     * Ids of the groups whose cap the user lifted, each the `moreOf` of the "Show N more"
     * item chosen: `NETWORKS_GROUP_ID` for the flat list or the loose networks, a folder's
     * id for that folder.
     */
    uncapped?: ReadonlySet<string>;
    /** What to group the networks by; 'none' (the default here) is the flat list. */
    groupBy?: NetworkGroupBy;
    /** The label key, for `groupBy: 'label'` (ovn-recon-4uo.4). */
    labelKey?: string;
    /** The selected item's id (`selectedItemId`), or null. */
    selectedId: string | null;
    /**
     * "With findings only": list only the nodes and networks with findings (and the
     * selection). Ignored while nothing has findings, so a switch the tree no longer
     * offers cannot leave it empty.
     */
    findingsOnly?: boolean;
    /** "Search matches only", likewise ignored while nothing holds a match. */
    matchesOnly?: boolean;
    /** The cap on the flat list (`groupBy: 'none'`). */
    limit?: number;
    /** The cap on each folder, and on the loose networks ahead of the folders. */
    folderLimit?: number;
}

export const nodeItemId = (node: string): string => `node:${node}`;

/** Keyed as the overview's network rows are: kind, namespace and name. */
export const networkItemId = (network: Pick<ExplorerTreeNetwork, 'kind' | 'name' | 'namespace'>): string =>
    `network:${network.kind}/${network.namespace ?? ''}/${network.name}`;

/**
 * What a location selects in the tree: Cluster for every cluster tab, else the node or
 * network. The Networks tab narrowed to a folder selects that folder, given the tree's
 * networks and grouping, when the tree draws it (grouped by its dimension, and some
 * network in it); otherwise Cluster.
 */
export const selectedItemId = (
    view: ExplorerView | null,
    folders?: { groupBy: NetworkGroupBy; networks: ExplorerTreeNetwork[]; labelKey?: string },
): string | null => {
    if (!view) return null;
    if (view.scope === 'cluster') {
        const ref = view.tab === 'networks' ? view.params.folder : undefined;
        const found = ref && folders && folders.groupBy === ref.dimension
            ? findNetworkFolder(ref, folders.networks, { labelKey: folders.labelKey })
            : undefined;
        return found ? networkFolderId(found.dimension, found.folder.value) : CLUSTER_ITEM_ID;
    }
    if (view.scope === 'node') return nodeItemId(view.params.node);
    return networkItemId(view.params.network);
};

const networkLabel = (network: ExplorerTreeNetwork): string =>
    (network.namespace ? `${network.namespace}/${network.name}` : network.name);

const hasFindings = (counts: SeverityCounts | undefined): counts is SeverityCounts =>
    counts !== undefined && counts.total > 0;

/** Some node or network has findings: the tree offers "With findings only". */
export const treeHasFindings = (nodes: ExplorerTreeNode[], networks: ExplorerTreeNetwork[]): boolean =>
    nodes.some((node) => hasFindings(node.findings)) || networks.some((network) => hasFindings(network.findings));

/** Some node or network holds a result of the open search: the tree offers "Search matches only". */
export const treeHasMatches = (nodes: ExplorerTreeNode[], networks: ExplorerTreeNetwork[]): boolean =>
    nodes.some((node) => (node.matches ?? 0) > 0) || networks.some((network) => (network.matches ?? 0) > 0);

const sumMatches = (items: ExplorerTreeItem[]): number | undefined => {
    const total = items.reduce((sum, item) => sum + (item.matches ?? 0), 0);
    return total > 0 ? total : undefined;
};

/** Members' counts added up; undefined when none has findings. */
const sumFindings = (items: ExplorerTreeItem[]): SeverityCounts | undefined => {
    const total = items.reduce<SeverityCounts>((sum, item) => ({
        warning: sum.warning + (item.findings?.warning ?? 0),
        info: sum.info + (item.findings?.info ?? 0),
        total: sum.total + (item.findings?.total ?? 0),
    }), { warning: 0, info: 0, total: 0 });
    return total.total > 0 ? total : undefined;
};

const READ: CountRead = { known: true };

/** Case-insensitive substring match; an empty filter keeps everything. */
const matcher = (filter: string): ((fields: string[]) => boolean) => {
    const needle = filter.trim().toLowerCase();
    // Each field on its own, so a needle cannot match across a boundary.
    return needle === '' ? () => true : (fields) => fields.some((field) => field.toLowerCase().includes(needle));
};

/**
 * The tree's items. With a filter, each group lists only the members whose name
 * holds it, opens, and badges the count that matched; Cluster always stays. With
 * "With findings only" on, likewise for the members with findings, the selected
 * item kept listed so the selection never vanishes from the tree.
 */
export const buildExplorerTree = ({
    nodes,
    networks,
    nodesRead = READ,
    networksRead = READ,
    filter,
    openGroups,
    showAllNetworks = false,
    uncapped,
    groupBy = 'none',
    labelKey,
    selectedId,
    findingsOnly = false,
    matchesOnly = false,
    limit = TREE_NETWORK_LIMIT,
    folderLimit = NETWORK_FOLDER_LIMIT,
}: ExplorerTreeInput): ExplorerTreeItem[] => {
    const named = matcher(filter);
    const onlyFindings = findingsOnly && treeHasFindings(nodes, networks);
    const onlyMatches = matchesOnly && treeHasMatches(nodes, networks);
    const filtering = filter.trim() !== '' || onlyFindings || onlyMatches;
    // What a filter matches per item id: a node's name and role; a network's name, namespace,
    // kind label, topology, role and physical network.
    const searchable = new Map<string, string[]>();
    const kept = (item: ExplorerTreeItem): boolean => named(searchable.get(item.id) ?? [item.label]) && (item.id === selectedId || (
        (!onlyFindings || item.findings !== undefined) && (!onlyMatches || item.matches !== undefined)));
    const marks = (counts: { findings?: SeverityCounts; matches?: number }) => ({
        ...(hasFindings(counts.findings) ? { findings: counts.findings } : {}),
        ...((counts.matches ?? 0) > 0 ? { matches: counts.matches } : {}),
    });

    const nodeItems = nodes
        .map((node): ExplorerTreeItem => {
            searchable.set(nodeItemId(node.name), [node.name, node.role ?? '']);
            return {
            id: nodeItemId(node.name),
            kind: 'node',
            label: node.name,
            detail: node.role || undefined,
            node: node.name,
            ...marks(node),
            };
        })
        .filter(kept);

    const networkItems = networks
        .map((network): ExplorerTreeItem => {
            // A network stating no role is Secondary to the Type folders, so "secondary" finds it too.
            const role = network.role || (isOvnNetwork(network) && !network.clusterDefault ? 'Secondary' : '');
            searchable.set(networkItemId(network), [
                network.name, network.namespace ?? '', NETWORK_KIND_LABEL[network.kind],
                network.topology ?? '', role, network.physicalNetworkName ?? '',
            ]);
            return {
            id: networkItemId(network),
            kind: 'network',
            // Inside a namespace folder the namespace goes without saying (the filter still reads it).
            label: groupBy === 'namespace' && namespaceFolderOf(network)?.value === network.namespace
                ? network.name
                : networkLabel(network),
            detail: NETWORK_KIND_LABEL[network.kind],
            network: network.namespace === undefined
                ? { kind: network.kind, name: network.name }
                : { kind: network.kind, namespace: network.namespace, name: network.name },
            ...marks(network),
            };
        })
        .filter(kept);

    const holds = (items: ExplorerTreeItem[]): boolean => items.some((item) => item.id === selectedId);
    // An open group shows its members' badges; a closed one carries them.
    const group = (
        id: string,
        label: string,
        read: CountRead,
        members: ExplorerTreeItem[],
        children: ExplorerTreeItem[],
        open: boolean,
    ): ExplorerTreeItem => {
        const findings = open ? undefined : sumFindings(members);
        const matched = open ? undefined : sumMatches(members);
        return {
            id,
            kind: 'group',
            label,
            children,
            ...(read.note ? { detail: read.note } : {}),
            ...(read.known ? { count: members.length } : {}),
            expanded: open,
            ...(findings ? { findings } : {}),
            ...(matched ? { matches: matched } : {}),
        };
    };

    // One capped list: of the Networks group itself, or of a folder. A filter lifts the
    // cap, and so does the user, per list.
    const capped = (groupId: string, members: ExplorerTreeItem[], cap: number): ExplorerTreeItem[] => {
        if (filtering || showAllNetworks || uncapped?.has(groupId) || members.length <= cap) return members;
        // The selected network is always listed, after the capped ones.
        const selected = members.slice(cap).find((item) => item.id === selectedId);
        const shown = selected ? [...members.slice(0, cap), selected] : members.slice(0, cap);
        const hidden = members.length - shown.length;
        return hidden > 0
            ? [...shown, { id: moreNetworksId(groupId), kind: 'more', label: `Show ${hidden} more`, hidden, moreOf: groupId }]
            : shown;
    };

    let networkChildren: ExplorerTreeItem[];
    if (groupBy === 'none') {
        networkChildren = capped(NETWORKS_GROUP_ID, networkItems, limit);
    } else {
        const dimension = NETWORK_DIMENSIONS[groupBy];
        const context: NetworkFolderContext = { labelKey };
        const folderOfItem = new Map(networks.map((network) => [networkItemId(network), dimension.folderOf(network, context)]));
        const loose: ExplorerTreeItem[] = [];
        // Only what the filter left: a folder with no member to list is not drawn.
        const folders = new Map<string, { folder: NetworkFolder; members: ExplorerTreeItem[] }>();
        networkItems.forEach((item) => {
            const folder = folderOfItem.get(item.id);
            if (!folder) loose.push(item);
            else if (folders.has(folder.value)) folders.get(folder.value)!.members.push(item);
            else folders.set(folder.value, { folder, members: [item] });
        });
        const withFindings = (members: ExplorerTreeItem[]): number => (members.some((item) => item.findings) ? 0 : 1);
        const folderItems = [...folders.values()]
            // Findings first, then the dimension's order; members keep the order handed over.
            .sort((a, b) => withFindings(a.members) - withFindings(b.members) || dimension.compare(a.folder, b.folder))
            .map(({ folder, members }): ExplorerTreeItem => {
                const id = networkFolderId(groupBy, folder.value);
                return {
                    // A folder counts what is listed; no count while a network kind is unread (ovn-recon-apq).
                    ...group(id, folder.label, { known: networksRead.known }, members, capped(id, members, folderLimit),
                        filtering || openGroups.has(id) || id === selectedId || holds(members)),
                    folder: { dimension: groupBy, value: folder.value },
                };
            });
        networkChildren = [...capped(NETWORKS_GROUP_ID, loose, folderLimit), ...folderItems];
    }

    return [
        { id: CLUSTER_ITEM_ID, kind: 'cluster', label: 'Cluster' },
        group(NODES_GROUP_ID, 'Nodes', nodesRead, nodeItems, nodeItems,
            filtering || openGroups.has(NODES_GROUP_ID) || holds(nodeItems)),
        group(NETWORKS_GROUP_ID, 'Networks', networksRead, networkItems, networkChildren,
            filtering || openGroups.has(NETWORKS_GROUP_ID) || holds(networkItems) || holds(networkChildren)),
    ];
};

/** Every item, depth first: for finding one by id. */
export const flattenTree = (items: ExplorerTreeItem[]): ExplorerTreeItem[] =>
    items.flatMap((item) => [item, ...flattenTree(item.children ?? [])]);
