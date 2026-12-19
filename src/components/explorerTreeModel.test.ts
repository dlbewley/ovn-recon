import { networksFolderPath, viewForLocation } from '../routes';
import {
    buildExplorerTree,
    CLUSTER_ITEM_ID,
    ExplorerTreeInput,
    findNetworkFolder,
    inNetworkFolder,
    ExplorerTreeItem,
    flattenTree,
    ExplorerTreeNetwork,
    MORE_NETWORKS_ID,
    moreNetworksId,
    NETWORK_DIMENSIONS,
    NETWORK_FOLDER_LIMIT,
    networkFolderId,
    NETWORKS_GROUP_ID,
    networkItemId,
    nodeItemId,
    NODES_GROUP_ID,
    selectedItemId,
    treeHasFindings,
    treeHasMatches,
} from './explorerTreeModel';

const nodes = [
    { name: 'control-0', role: 'control plane' },
    { name: 'worker-1', role: 'worker' },
    { name: 'worker-2', role: '' },
];

const networks = Array.from({ length: 14 }, (_, index) => (index % 2 === 0
    ? { kind: 'cudn' as const, name: `cudn-${index}` }
    : { kind: 'udn' as const, namespace: `team-${index}`, name: `udn-${index}` }));

const input = (overrides: Partial<ExplorerTreeInput> = {}): ExplorerTreeInput => ({
    nodes,
    networks,
    filter: '',
    openGroups: new Set([NODES_GROUP_ID]),
    showAllNetworks: false,
    selectedId: CLUSTER_ITEM_ID,
    limit: 10,
    ...overrides,
});

const group = (items: ExplorerTreeItem[], id: string): ExplorerTreeItem => items.find((item) => item.id === id)!;
const childIds = (items: ExplorerTreeItem[], id: string): string[] =>
    (group(items, id).children ?? []).map((item) => item.id);

describe('explorerTreeModel', () => {
    it('leaves a group\'s count out, with the reason, when it could not be read (ovn-recon-apq)', () => {
        const tree = buildExplorerTree(input({ nodes: [], nodesRead: { known: false, note: 'not visible to you' } }));
        expect(group(tree, NODES_GROUP_ID)).not.toHaveProperty('count');
        expect(group(tree, NODES_GROUP_ID).detail).toBe('not visible to you');
        // A list that answered with nothing says so.
        expect(group(buildExplorerTree(input({ nodes: [] })), NODES_GROUP_ID)).toMatchObject({ count: 0 });
        expect(group(tree, NETWORKS_GROUP_ID)).toMatchObject({ count: 14 });
    });

    it('has three roots: Cluster, then Nodes and Networks with their counts', () => {
        const tree = buildExplorerTree(input());
        expect(tree.map((item) => [item.id, item.label, item.count])).toEqual([
            [CLUSTER_ITEM_ID, 'Cluster', undefined],
            [NODES_GROUP_ID, 'Nodes', 3],
            [NETWORKS_GROUP_ID, 'Networks', 14],
        ]);
    });

    it('shows each node with its role and each network with its kind and namespace', () => {
        const tree = buildExplorerTree(input({ showAllNetworks: true }));
        expect(group(tree, NODES_GROUP_ID).children!.map((item) => [item.label, item.detail, item.node])).toEqual([
            ['control-0', 'control plane', 'control-0'],
            ['worker-1', 'worker', 'worker-1'],
            ['worker-2', undefined, 'worker-2'],
        ]);
        const [first, second] = group(tree, NETWORKS_GROUP_ID).children!;
        expect([first.label, first.detail, first.network]).toEqual(['cudn-0', 'CUDN', { kind: 'cudn', name: 'cudn-0' }]);
        expect([second.label, second.detail, second.network]).toEqual([
            'team-1/udn-1', 'UDN', { kind: 'udn', namespace: 'team-1', name: 'udn-1' },
        ]);
    });

    it('keeps the networks in the order handed over, capped with "Show N more"', () => {
        const ids = childIds(buildExplorerTree(input()), NETWORKS_GROUP_ID);
        expect(ids).toHaveLength(11);
        expect(ids.slice(0, 10)).toEqual(networks.slice(0, 10).map(networkItemId));
        const more = group(buildExplorerTree(input()), NETWORKS_GROUP_ID).children![10];
        expect([more.id, more.kind, more.label, more.hidden]).toEqual([MORE_NETWORKS_ID, 'more', 'Show 4 more', 4]);
    });

    it('lists every network once the user asks, and when there are no more than the cap', () => {
        expect(childIds(buildExplorerTree(input({ showAllNetworks: true })), NETWORKS_GROUP_ID))
            .toEqual(networks.map(networkItemId));
        expect(childIds(buildExplorerTree(input({ limit: 14 })), NETWORKS_GROUP_ID))
            .toEqual(networks.map(networkItemId));
    });

    it('always lists the selected network, even past the cap', () => {
        const selectedId = networkItemId(networks[12]);
        const tree = buildExplorerTree(input({ selectedId }));
        const ids = childIds(tree, NETWORKS_GROUP_ID);
        expect(ids.slice(10)).toEqual([selectedId, MORE_NETWORKS_ID]);
        expect(group(tree, NETWORKS_GROUP_ID).children![11].label).toBe('Show 3 more');
        // And the group opens to show it.
        expect(group(tree, NETWORKS_GROUP_ID).expanded).toBe(true);
    });

    it('opens the groups the user opened, and a group holding the selection', () => {
        const tree = buildExplorerTree(input());
        expect(group(tree, NODES_GROUP_ID).expanded).toBe(true);
        expect(group(tree, NETWORKS_GROUP_ID).expanded).toBe(false);

        const closed = buildExplorerTree(input({ openGroups: new Set(), selectedId: nodeItemId('worker-1') }));
        expect(group(closed, NODES_GROUP_ID).expanded).toBe(true);
        expect(group(closed, NETWORKS_GROUP_ID).expanded).toBe(false);
    });

    it('filters node and network names, opens both groups, counts what matched and lifts the cap', () => {
        const tree = buildExplorerTree(input({ filter: '  WORKER ', openGroups: new Set() }));
        expect(childIds(tree, NODES_GROUP_ID)).toEqual([nodeItemId('worker-1'), nodeItemId('worker-2')]);
        expect(group(tree, NODES_GROUP_ID).count).toBe(2);
        expect(childIds(tree, NETWORKS_GROUP_ID)).toEqual([]);
        expect(group(tree, NETWORKS_GROUP_ID).count).toBe(0);
        expect(tree.filter((item) => item.kind === 'group').every((item) => item.expanded)).toBe(true);
        expect(tree[0].id).toBe(CLUSTER_ITEM_ID);

        const byNamespace = buildExplorerTree(input({ filter: 'team-1' }));
        // team-1, team-11 and team-13, uncapped.
        expect(childIds(byNamespace, NETWORKS_GROUP_ID)).toEqual([1, 11, 13].map((index) => networkItemId(networks[index])));
        expect(childIds(buildExplorerTree(input({ filter: '-' })), NETWORKS_GROUP_ID)).toHaveLength(14);
    });

    it('gives every item a unique id', () => {
        const ids = flattenTree(buildExplorerTree(input())).map((item) => item.id);
        expect(new Set(ids).size).toBe(ids.length);
    });

    describe('findings (ovn-recon-gbr.7)', () => {
        const counts = (warning: number, info: number) => ({ warning, info, total: warning + info });
        const withFindings = {
            nodes: nodes.map((node) => (node.name === 'worker-1' ? { ...node, findings: counts(2, 1) } : node)),
            // cudn-0 has a warning; team-13/udn-13, past the cap, an info finding.
            networks: networks.map((network, index) => {
                if (index === 0) return { ...network, findings: counts(1, 0) };
                if (index === 13) return { ...network, findings: counts(0, 1) };
                return { ...network, findings: counts(0, 0) };
            }),
        };
        const item = (tree: ExplorerTreeItem[], id: string) => flattenTree(tree).find((candidate) => candidate.id === id);

        it('badges each node and network with findings, and nothing else', () => {
            const tree = buildExplorerTree(input({ ...withFindings, showAllNetworks: true, openGroups: new Set([NODES_GROUP_ID, NETWORKS_GROUP_ID]) }));
            expect(item(tree, nodeItemId('worker-1'))?.findings).toEqual(counts(2, 1));
            expect(item(tree, networkItemId(networks[0]))?.findings).toEqual(counts(1, 0));
            expect(item(tree, networkItemId(networks[13]))?.findings).toEqual(counts(0, 1));
            const badged = flattenTree(tree).filter((candidate) => candidate.findings).map((candidate) => candidate.id);
            expect(badged).toEqual([nodeItemId('worker-1'), networkItemId(networks[0]), networkItemId(networks[13])]);
        });

        it('badges a closed group with its members\' findings, those past the cap included, and an open one not', () => {
            const closed = buildExplorerTree(input({ ...withFindings, openGroups: new Set() }));
            expect(group(closed, NODES_GROUP_ID).findings).toEqual(counts(2, 1));
            expect(group(closed, NETWORKS_GROUP_ID).findings).toEqual(counts(1, 1));
            const open = buildExplorerTree(input({ ...withFindings, openGroups: new Set([NODES_GROUP_ID, NETWORKS_GROUP_ID]) }));
            expect(group(open, NODES_GROUP_ID).findings).toBeUndefined();
            expect(group(open, NETWORKS_GROUP_ID).findings).toBeUndefined();
            // A closed group's badge counts only what the filter leaves.
            const filtered = buildExplorerTree(input({ ...withFindings, filter: 'worker-2', openGroups: new Set() }));
            expect(group(filtered, NODES_GROUP_ID).findings).toBeUndefined();
        });

        it('narrows both groups to what has findings, opened and uncapped, with "With findings only"', () => {
            const tree = buildExplorerTree(input({ ...withFindings, findingsOnly: true, openGroups: new Set() }));
            expect(childIds(tree, NODES_GROUP_ID)).toEqual([nodeItemId('worker-1')]);
            expect(childIds(tree, NETWORKS_GROUP_ID)).toEqual([networkItemId(networks[0]), networkItemId(networks[13])]);
            expect([group(tree, NODES_GROUP_ID).count, group(tree, NETWORKS_GROUP_ID).count]).toEqual([1, 2]);
            expect(tree.filter((candidate) => candidate.kind === 'group').every((candidate) => candidate.expanded)).toBe(true);
            expect(tree[0].id).toBe(CLUSTER_ITEM_ID);
        });

        it('keeps the selection listed with "With findings only", and combines with the name filter', () => {
            const selected = buildExplorerTree(input({ ...withFindings, findingsOnly: true, selectedId: nodeItemId('worker-2') }));
            expect(childIds(selected, NODES_GROUP_ID)).toEqual([nodeItemId('worker-1'), nodeItemId('worker-2')]);
            const both = buildExplorerTree(input({ ...withFindings, findingsOnly: true, filter: 'team' }));
            expect(childIds(both, NODES_GROUP_ID)).toEqual([]);
            expect(childIds(both, NETWORKS_GROUP_ID)).toEqual([networkItemId(networks[13])]);
        });

        it('with no findings: no badges, nothing to narrow, and the switch ignored', () => {
            const none = { nodes, networks: networks.map((network) => ({ ...network, findings: counts(0, 0) })) };
            expect(treeHasFindings(none.nodes, none.networks)).toBe(false);
            expect(treeHasFindings(withFindings.nodes, withFindings.networks)).toBe(true);
            const tree = buildExplorerTree(input({ ...none, findingsOnly: true, openGroups: new Set() }));
            expect(flattenTree(tree).some((candidate) => candidate.findings)).toBe(false);
            expect(tree.map((candidate) => candidate.expanded)).toEqual([undefined, false, false]);
            expect(childIds(tree, NETWORKS_GROUP_ID)).toHaveLength(11);
        });
    });

    describe('search matches (ovn-recon-gbr.8)', () => {
        const withMatches = {
            nodes: nodes.map((node) => (node.name === 'worker-2' ? { ...node, matches: 3 } : { ...node, matches: 0 })),
            networks: networks.map((network, index) => (index === 1 ? { ...network, matches: 2 } : network)),
        };
        const item = (tree: ExplorerTreeItem[], id: string) => flattenTree(tree).find((candidate) => candidate.id === id);

        it('marks each node and network holding results, and a closed group with their sum', () => {
            const open = buildExplorerTree(input({ ...withMatches, openGroups: new Set([NODES_GROUP_ID, NETWORKS_GROUP_ID]) }));
            expect(flattenTree(open).filter((candidate) => candidate.matches).map((candidate) => [candidate.id, candidate.matches]))
                .toEqual([[nodeItemId('worker-2'), 3], [networkItemId(networks[1]), 2]]);
            const closed = buildExplorerTree(input({ ...withMatches, openGroups: new Set() }));
            expect([group(closed, NODES_GROUP_ID).matches, group(closed, NETWORKS_GROUP_ID).matches]).toEqual([3, 2]);
            expect(item(closed, nodeItemId('worker-1'))?.matches).toBeUndefined();
        });

        it('narrows to what holds results with "Search matches only", keeping the selection', () => {
            const tree = buildExplorerTree(input({ ...withMatches, matchesOnly: true, selectedId: nodeItemId('control-0') }));
            expect(childIds(tree, NODES_GROUP_ID)).toEqual([nodeItemId('control-0'), nodeItemId('worker-2')]);
            expect(childIds(tree, NETWORKS_GROUP_ID)).toEqual([networkItemId(networks[1])]);
            expect(tree.filter((candidate) => candidate.kind === 'group').every((candidate) => candidate.expanded)).toBe(true);
        });

        it('with both switches on, lists only what has findings and results', () => {
            const both = {
                nodes: withMatches.nodes.map((node) => (node.name !== 'control-0'
                    ? { ...node, findings: { warning: 1, info: 0, total: 1 } } : node)),
                networks: withMatches.networks,
            };
            const tree = buildExplorerTree(input({ ...both, findingsOnly: true, matchesOnly: true }));
            expect(childIds(tree, NODES_GROUP_ID)).toEqual([nodeItemId('worker-2')]);
            expect(childIds(tree, NETWORKS_GROUP_ID)).toEqual([]);
        });

        it('with no open search: no marks, and the switch ignored', () => {
            expect(treeHasMatches(nodes, networks)).toBe(false);
            expect(treeHasMatches(withMatches.nodes, withMatches.networks)).toBe(true);
            const tree = buildExplorerTree(input({ matchesOnly: true, openGroups: new Set() }));
            expect(flattenTree(tree).some((candidate) => candidate.matches)).toBe(false);
            expect(childIds(tree, NODES_GROUP_ID)).toHaveLength(3);
        });
    });

    describe('network folders (ovn-recon-4uo.1)', () => {
        const counts = (warning: number, info: number) => ({ warning, info, total: warning + info });
        const cudn = (name: string, topology: string, role?: string): ExplorerTreeNetwork =>
            ({ kind: 'cudn', name, topology, ...(role ? { role } : {}) });
        const OVN = 'ovn-k8s-cni-overlay';
        // In the order the shell hands them over: findings first, then as listed.
        const typed: ExplorerTreeNetwork[] = [
            { ...cudn('l3-secondary', 'Layer3', 'Secondary'), findings: counts(1, 1) },
            cudn('localnet-b', 'Localnet', 'Secondary'),
            cudn('localnet-a', 'Localnet'),
            { kind: 'udn', namespace: 'team', name: 'l2-primary', topology: 'Layer2', role: 'Primary' },
            cudn('l3-primary', 'Layer3', 'Primary'),
            cudn('l2-secondary', 'Layer2', 'Secondary'),
            // A NAD that states no role is Secondary; one of another CNI is in Other CNIs.
            { kind: 'nad', namespace: 'team', name: 'l2-no-role', topology: 'Layer2', cniType: OVN },
            { kind: 'nad', namespace: 'team', name: 'bridge', topology: 'bridge', cniType: 'bridge' },
            { kind: 'nad', namespace: 'openshift-ovn-kubernetes', name: 'default', topology: 'Cluster default network', cniType: OVN, clusterDefault: true },
        ];
        const folderId = (value: string) => networkFolderId('type', value);
        const grouped = (overrides: Partial<ExplorerTreeInput> = {}) => buildExplorerTree(input({
            networks: typed,
            groupBy: 'type',
            openGroups: new Set([NETWORKS_GROUP_ID]),
            ...overrides,
        }));
        const item = (tree: ExplorerTreeItem[], id: string) => flattenTree(tree).find((candidate) => candidate.id === id)!;
        const folders = (tree: ExplorerTreeItem[]) => group(tree, NETWORKS_GROUP_ID).children!.filter((child) => child.kind === 'group');
        const memberIds = (tree: ExplorerTreeItem[], value: string) => item(tree, folderId(value)).children!.map((child) => child.id);
        const named = (name: string) => networkItemId(typed.find((network) => network.name === name)!);

        it('puts the networks in Type folders with their counts, the cluster default network first and loose', () => {
            const tree = grouped({ networks: typed.map((network) => ({ ...network, findings: undefined })) });
            const children = group(tree, NETWORKS_GROUP_ID).children!;
            expect(children.map((child) => [child.id, child.kind, child.label, child.count])).toEqual([
                [named('default'), 'network', 'openshift-ovn-kubernetes/default', undefined],
                [folderId('primary-layer2'), 'group', 'Primary · Layer2', 1],
                [folderId('primary-layer3'), 'group', 'Primary · Layer3', 1],
                [folderId('secondary-localnet'), 'group', 'Secondary · Localnet', 2],
                [folderId('secondary-layer2'), 'group', 'Secondary · Layer2', 2],
                [folderId('secondary-layer3'), 'group', 'Secondary · Layer3', 1],
                [folderId('other-cni'), 'group', 'Other CNIs', 1],
            ]);
            expect(folderId('other-cni')).toBe('networks:folder:type:other-cni');
            expect(item(tree, folderId('other-cni')).folder).toEqual({ dimension: 'type', value: 'other-cni' });
            // The Networks group still counts networks, not folders.
            expect(group(tree, NETWORKS_GROUP_ID).count).toBe(typed.length);
            // Members keep the order handed over, their ids and their kind as detail.
            expect(memberIds(tree, 'secondary-localnet')).toEqual([named('localnet-b'), named('localnet-a')]);
            expect(memberIds(tree, 'secondary-layer2')).toEqual([named('l2-secondary'), named('l2-no-role')]);
            expect(item(tree, named('l2-primary'))).toMatchObject({ label: 'team/l2-primary', detail: 'UDN' });
        });

        it('has every network in exactly one place, with unique ids', () => {
            const tree = grouped({ openGroups: new Set([NETWORKS_GROUP_ID, ...folders(grouped()).map((folder) => folder.id)]) });
            const ids = flattenTree(tree).map((candidate) => candidate.id);
            expect(new Set(ids).size).toBe(ids.length);
            expect(ids.filter((id) => id.startsWith('network:')).sort()).toEqual(typed.map(networkItemId).sort());
        });

        it('puts an OVN network whose topology cannot be read in a last folder of its own', () => {
            const tree = grouped({ networks: [cudn('odd', 'Unknown'), cudn('l2', 'Layer2')] });
            expect(folders(tree).map((folder) => folder.label)).toEqual(['Secondary · Layer2', 'Unknown topology']);
        });

        it('starts folders closed, carrying their members\' findings and search marks; an open one does not', () => {
            const networks = typed.map((network) => (network.name === 'localnet-a' ? { ...network, matches: 2 } : network));
            const closed = grouped({ networks });
            expect(folders(closed).every((folder) => folder.expanded === false)).toBe(true);
            expect(item(closed, folderId('secondary-layer3')).findings).toEqual(counts(1, 1));
            expect(item(closed, folderId('secondary-localnet')).matches).toBe(2);
            expect(item(closed, folderId('secondary-localnet')).findings).toBeUndefined();
            // Networks is open, so the sums are on the folders, not on it.
            expect(group(closed, NETWORKS_GROUP_ID).findings).toBeUndefined();
            expect(group(closed, NETWORKS_GROUP_ID).matches).toBeUndefined();

            const open = grouped({
                networks,
                openGroups: new Set([NETWORKS_GROUP_ID, folderId('secondary-layer3'), folderId('secondary-localnet')]),
            });
            expect(item(open, folderId('secondary-layer3')).expanded).toBe(true);
            expect(item(open, folderId('secondary-layer3')).findings).toBeUndefined();
            expect(item(open, folderId('secondary-localnet')).expanded).toBe(true);
            expect(item(open, folderId('secondary-localnet')).matches).toBeUndefined();
            expect(item(open, named('l3-secondary')).findings).toEqual(counts(1, 1));
            expect(item(open, named('localnet-a')).matches).toBe(2);

            // Closed itself, Networks carries every member's.
            const shut = grouped({ networks, openGroups: new Set() });
            expect(group(shut, NETWORKS_GROUP_ID)).toMatchObject({ expanded: false, findings: counts(1, 1), matches: 2 });
        });

        it('lists folders holding findings first, then in the dimension\'s order', () => {
            const networks = typed.map((network) => (network.name === 'bridge' ? { ...network, findings: counts(0, 1) } : network));
            expect(folders(grouped({ networks })).map((folder) => folder.label)).toEqual([
                'Secondary · Layer3', 'Other CNIs',
                'Primary · Layer2', 'Primary · Layer3', 'Secondary · Localnet', 'Secondary · Layer2',
            ]);
        });

        it('leaves out a folder with nothing in it', () => {
            const tree = grouped({ networks: typed.filter((network) => network.topology === 'Localnet') });
            expect(group(tree, NETWORKS_GROUP_ID).children!.map((child) => child.id)).toEqual([folderId('secondary-localnet')]);
        });

        const many = (count: number): ExplorerTreeNetwork[] => [
            ...Array.from({ length: count }, (_, index) => cudn(`l2-${index}`, 'Layer2', 'Secondary')),
            ...Array.from({ length: 3 }, (_, index) => cudn(`l3-${index}`, 'Layer3', 'Secondary')),
        ];

        it('caps each folder on its own, with its own "Show N more", and always lists the selection', () => {
            expect(NETWORK_FOLDER_LIMIT).toBe(25);
            const networks = many(NETWORK_FOLDER_LIMIT + 5);
            const layer2 = folderId('secondary-layer2');
            const more = moreNetworksId(layer2);
            const tree = grouped({ networks });
            const shown = memberIds(tree, 'secondary-layer2');
            expect(shown).toHaveLength(NETWORK_FOLDER_LIMIT + 1);
            expect(item(tree, more)).toEqual({ id: more, kind: 'more', label: 'Show 5 more', hidden: 5, moreOf: layer2 });
            expect(more).not.toBe(MORE_NETWORKS_ID);
            // The folder's count is its members, not what the cap leaves.
            expect(item(tree, layer2).count).toBe(NETWORK_FOLDER_LIMIT + 5);
            expect(memberIds(tree, 'secondary-layer3')).toHaveLength(3);

            const selectedId = networkItemId(networks[NETWORK_FOLDER_LIMIT + 3]);
            const selected = grouped({ networks, selectedId, folderLimit: 4 });
            expect(memberIds(selected, 'secondary-layer2').slice(4)).toEqual([selectedId, more]);
            expect(item(selected, more).label).toBe(`Show ${NETWORK_FOLDER_LIMIT} more`);

            // The user lifts one folder's cap, or every cap.
            expect(memberIds(grouped({ networks, uncapped: new Set([layer2]) }), 'secondary-layer2')).toHaveLength(NETWORK_FOLDER_LIMIT + 5);
            expect(memberIds(grouped({ networks, uncapped: new Set([folderId('secondary-layer3')]) }), 'secondary-layer2'))
                .toHaveLength(NETWORK_FOLDER_LIMIT + 1);
            expect(memberIds(grouped({ networks, showAllNetworks: true }), 'secondary-layer2')).toHaveLength(NETWORK_FOLDER_LIMIT + 5);
            // The flat list's cap is not a folder's.
            expect(memberIds(grouped({ networks, limit: 2, folderLimit: 40 }), 'secondary-layer2')).toHaveLength(NETWORK_FOLDER_LIMIT + 5);
        });

        it('opens the folder holding the selection, and Networks with it', () => {
            const tree = grouped({ openGroups: new Set(), selectedId: named('l2-no-role') });
            expect(group(tree, NETWORKS_GROUP_ID).expanded).toBe(true);
            expect(folders(tree).filter((folder) => folder.expanded).map((folder) => folder.id)).toEqual([folderId('secondary-layer2')]);
            // A loose selection opens Networks and no folder.
            const loose = grouped({ openGroups: new Set(), selectedId: named('default') });
            expect(group(loose, NETWORKS_GROUP_ID).expanded).toBe(true);
            expect(folders(loose).some((folder) => folder.expanded)).toBe(false);
        });

        it('opens the folders and lifts the cap while a name filter is on, listing only folders with a match', () => {
            const networks = many(NETWORK_FOLDER_LIMIT + 5);
            const tree = grouped({ networks, filter: 'L2-', openGroups: new Set() });
            expect(folders(tree).map((folder) => [folder.id, folder.expanded, folder.count, folder.children!.length])).toEqual([
                [folderId('secondary-layer2'), true, NETWORK_FOLDER_LIMIT + 5, NETWORK_FOLDER_LIMIT + 5],
            ]);
            expect(group(tree, NETWORKS_GROUP_ID).count).toBe(NETWORK_FOLDER_LIMIT + 5);
        });

        it('opens the folders and lifts the cap with either switch on', () => {
            const networks = many(NETWORK_FOLDER_LIMIT + 5).map((network, index) => ({
                ...network,
                ...(index % 2 === 0 ? { findings: counts(1, 0) } : { matches: 1 }),
            }));
            const half = Math.ceil((NETWORK_FOLDER_LIMIT + 5) / 2);
            const withFindings = grouped({ networks, findingsOnly: true, openGroups: new Set() });
            expect(folders(withFindings).every((folder) => folder.expanded)).toBe(true);
            expect(memberIds(withFindings, 'secondary-layer2')).toHaveLength(half);
            expect(item(withFindings, folderId('secondary-layer2')).count).toBe(half);
            const withMatches = grouped({ networks, matchesOnly: true, openGroups: new Set() });
            expect(folders(withMatches).every((folder) => folder.expanded)).toBe(true);
            expect(memberIds(withMatches, 'secondary-layer2')).toHaveLength(NETWORK_FOLDER_LIMIT + 5 - half);
            expect(flattenTree(withMatches).some((candidate) => candidate.kind === 'more')).toBe(false);
        });

        it('caps the loose networks as a folder, under the Networks group\'s own "Show N more"', () => {
            const spy = jest.spyOn(NETWORK_DIMENSIONS.type, 'folderOf').mockReturnValue(undefined);
            try {
                const children = group(grouped({ folderLimit: 4 }), NETWORKS_GROUP_ID).children!;
                expect(children.map((child) => child.id)).toEqual([...typed.slice(0, 4).map(networkItemId), MORE_NETWORKS_ID]);
                expect(children[4]).toMatchObject({ hidden: typed.length - 4, moreOf: NETWORKS_GROUP_ID });
                expect(group(grouped({ folderLimit: 4, uncapped: new Set([NETWORKS_GROUP_ID]) }), NETWORKS_GROUP_ID).children)
                    .toHaveLength(typed.length);
            } finally {
                spy.mockRestore();
            }
        });

        it('with groupBy none, is today\'s flat list whatever the networks say of their type', () => {
            const flat = buildExplorerTree(input({ networks: typed, groupBy: 'none', limit: 4, selectedId: named('bridge') }));
            const bare = typed.map(({ kind, name, namespace, findings }) => ({ kind, name, namespace, findings }) as ExplorerTreeNetwork);
            // The default, and the same tree as networks that carry nothing to group by.
            expect(flat).toEqual(buildExplorerTree(input({ networks: typed, limit: 4, selectedId: named('bridge') })));
            expect(flat).toEqual(buildExplorerTree(input({ networks: bare, limit: 4, selectedId: named('bridge') })));
            expect(childIds(flat, NETWORKS_GROUP_ID)).toEqual([...typed.slice(0, 4).map(networkItemId), named('bridge'), MORE_NETWORKS_ID]);
            expect(flattenTree(flat).some((candidate) => candidate.folder)).toBe(false);
            // Lifted by the old boolean or by the group's id.
            expect(childIds(buildExplorerTree(input({ networks: typed, limit: 4, uncapped: new Set([NETWORKS_GROUP_ID]) })), NETWORKS_GROUP_ID))
                .toEqual(typed.map(networkItemId));
        });
    });

    describe('selectedItemId', () => {
        const select = (url: string): string | null => {
            const [pathname, search] = url.split('?');
            return selectedItemId(viewForLocation({ pathname, search: search ? `?${search}` : '' }));
        };

        it('selects Cluster on every cluster tab', () => {
            ['/ovn-recon', '/ovn-recon/networks', '/ovn-recon/findings', '/ovn-recon/ovn', '/ovn-recon/search?q=10.0.0.1']
                .forEach((url) => expect(select(url)).toBe(CLUSTER_ITEM_ID));
        });

        it('selects the node on every node view, the construct page included', () => {
            ['/ovn-recon/node-network-state/worker-1', '/ovn-recon/ovn/worker-1', '/ovn-recon/ovn/worker-1/switch/join']
                .forEach((url) => expect(select(url)).toBe(nodeItemId('worker-1')));
        });

        it('selects the network, matching the ids the tree gives networks', () => {
            expect(select('/ovn-recon/networks/cudn/cudn-0')).toBe(networkItemId(networks[0]));
            expect(select('/ovn-recon/networks/udn/team-1/udn-1')).toBe(networkItemId(networks[1]));
            expect(select('/ovn-recon/networks/nad/default/br-ex')).toBe('network:nad/default/br-ex');
        });

        it('selects nothing on a path OVN Recon does not serve', () => {
            expect(select('/ovn-recon/nope')).toBeNull();
        });

        describe('a folder on the Networks tab (ovn-recon-4uo.6)', () => {
            const typed: ExplorerTreeNetwork[] = [
                { kind: 'cudn', name: 'vlan-1', topology: 'Localnet', role: 'Secondary' },
                { kind: 'cudn', name: 'blue', topology: 'Layer2', role: 'Primary' },
            ];
            const view = (dimension: string, value: string) => {
                const [pathname, search] = networksFolderPath({ dimension, value }).split('?');
                return viewForLocation({ pathname, search: `?${search}` });
            };
            const folders = { groupBy: 'type' as const, networks: typed };

            it('selects the folder the URL names, as the tree ids it', () => {
                expect(selectedItemId(view('type', 'secondary-localnet'), folders))
                    .toBe(networkFolderId('type', 'secondary-localnet'));
            });

            it('selects Cluster for an unknown dimension, an empty folder, another grouping, or no networks given', () => {
                expect(selectedItemId(view('nope', 'secondary-localnet'), folders)).toBe(CLUSTER_ITEM_ID);
                expect(selectedItemId(view('type', 'secondary-layer3'), folders)).toBe(CLUSTER_ITEM_ID);
                expect(selectedItemId(view('type', 'secondary-localnet'), { ...folders, groupBy: 'none' })).toBe(CLUSTER_ITEM_ID);
                expect(selectedItemId(view('type', 'secondary-localnet'))).toBe(CLUSTER_ITEM_ID);
            });

            it('finds the folder and its members exactly as the tree files them', () => {
                const ref = { dimension: 'type', value: 'primary-layer2' };
                expect(findNetworkFolder(ref, typed)).toEqual({
                    dimension: 'type',
                    folder: { value: 'primary-layer2', label: 'Primary · Layer2' },
                });
                expect(typed.filter((network) => inNetworkFolder(ref, network)).map((network) => network.name)).toEqual(['blue']);
                expect(inNetworkFolder({ dimension: 'nope', value: 'primary-layer2' }, typed[1])).toBe(false);
                expect(findNetworkFolder({ dimension: 'toString', value: 'x' }, typed)).toBeUndefined();
            });

            it('opens the selected folder, and Networks, though the user opened neither', () => {
                const selectedId = networkFolderId('type', 'secondary-localnet');
                const tree = buildExplorerTree(input({ networks: typed, groupBy: 'type', openGroups: new Set(), selectedId }));
                const networksGroup = group(tree, NETWORKS_GROUP_ID);
                expect(networksGroup.expanded).toBe(true);
                const byId = new Map(flattenTree(tree).map((item) => [item.id, item]));
                expect(byId.get(selectedId)?.expanded).toBe(true);
                expect(byId.get(networkFolderId('type', 'primary-layer2'))?.expanded).toBe(false);
            });
        });
    });

    describe('filtering on more than the name (ovn-recon-4uo.5)', () => {
        const nets: ExplorerTreeNetwork[] = [
            { kind: 'cudn', name: 'alpha', topology: 'Layer3', role: 'Primary' },
            { kind: 'cudn', name: 'beta', topology: 'Localnet', role: 'Secondary', physicalNetworkName: 'physnet-blue' },
            { kind: 'udn', namespace: 'team-red', name: 'gamma', topology: 'Layer2', role: 'Primary' },
            { kind: 'nad', namespace: 'team-red', name: 'delta', cniType: 'ovn-k8s-cni-overlay', topology: 'Layer2' },
        ];
        const names = (filter: string, groupBy: 'none' | 'type'): string[] =>
            flattenTree(buildExplorerTree(input({ networks: nets, filter, groupBy })))
                .filter((item) => item.kind === 'network')
                .map((item) => item.label.replace(/^.*\//, ''))
                .sort();

        it.each(['none', 'type'] as const)('matches topology, role, namespace and physical network with groupBy %s', (groupBy) => {
            expect(names('localnet', groupBy)).toEqual(['beta']);
            expect(names('PRIMARY', groupBy)).toEqual(['alpha', 'gamma']);
            // A network stating no role is Secondary, as the Type folders have it.
            expect(names('secondary', groupBy)).toEqual(['beta', 'delta']);
            expect(names('team-red', groupBy)).toEqual(['delta', 'gamma']);
            expect(names('physnet-bl', groupBy)).toEqual(['beta']);
        });

        it('matches a node by role as well as name', () => {
            const tree = buildExplorerTree(input({ filter: 'control plane' }));
            expect(childIds(tree, NODES_GROUP_ID)).toEqual([nodeItemId('control-0')]);
            expect(childIds(buildExplorerTree(input({ filter: 'worker-2' })), NODES_GROUP_ID)).toEqual([nodeItemId('worker-2')]);
        });

        it('does not match a needle that spans two fields', () => {
            expect(names('layer3primary', 'none')).toEqual([]);
            expect(names('layer3 primary', 'type')).toEqual([]);
            expect(names('team-redgamma', 'none')).toEqual([]);
        });
    });
});
