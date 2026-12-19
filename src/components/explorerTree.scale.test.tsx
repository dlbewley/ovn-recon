import * as React from 'react';
import { act } from 'react';
import { createRoot } from 'react-dom/client';

import { manyNetworks } from './manyNetworksTesting';
import {
    buildExplorerTree,
    flattenTree,
    NETWORK_FOLDER_LIMIT,
    NETWORKS_GROUP_ID,
    type ExplorerTreeItem,
} from './explorerTreeModel';
import ExplorerTree from './ExplorerTree';
import { treeNetworkOf } from './networksTableFilterModel';
import { overviewNetworkRows } from './overviewModel';

/**
 * Scale checks for the Networks group (ovn-recon-4uo.7): with folders the tree's size follows
 * the number of folders, not the number of networks.
 */

const treeNetworks = (count: number) =>
    overviewNetworkRows(manyNetworks(count), undefined, []).map((row) => treeNetworkOf(row));

const build = (count: number, open: ReadonlySet<string> | 'all', showAllNetworks = false) => {
    const networks = treeNetworks(count);
    const base = { nodes: [], networks, filter: '', showAllNetworks, groupBy: 'type' as const, selectedId: null };
    const closed = buildExplorerTree({ ...base, openGroups: new Set([NETWORKS_GROUP_ID]) });
    const folderIds = flattenTree(closed).filter((item) => item.folder).map((item) => item.id);
    const openGroups = open === 'all' ? new Set([NETWORKS_GROUP_ID, ...folderIds]) : open;
    const items = buildExplorerTree({ ...base, openGroups });
    return { networks, folderIds, items, networksItem: items.find((item) => item.id === NETWORKS_GROUP_ID)! };
};

const COUNTS = [300, 1200];

/** What is drawn: the children of a closed group are in the model but not on screen. */
const visible = (items: ExplorerTreeItem[]): ExplorerTreeItem[] =>
    items.flatMap((item) => [item, ...(item.kind === 'group' && !item.expanded ? [] : visible(item.children ?? []))]);

describe('Networks tree at scale (ovn-recon-4uo.7)', () => {
    it.each(COUNTS)('lists only folders under Networks while they are closed (%i networks)', (count) => {
        const { networksItem, folderIds } = build(count, new Set([NETWORKS_GROUP_ID]));
        const below = visible(networksItem.children ?? []);
        expect(folderIds.length).toBeGreaterThan(0);
        expect(below.length).toBeLessThan(15);
        expect(below.every((item) => item.kind === 'group' || item.kind === 'network' || item.kind === 'more')).toBe(true);
    });

    it('lists the same number of items at 300 and 1200 networks', () => {
        const small = visible(build(300, new Set([NETWORKS_GROUP_ID])).networksItem.children ?? []);
        const large = visible(build(1200, new Set([NETWORKS_GROUP_ID])).networksItem.children ?? []);
        expect(large.length).toBe(small.length);
    });

    it.each(COUNTS)('caps every open folder at the folder limit plus Show more (%i networks)', (count) => {
        const { networksItem, folderIds } = build(count, 'all');
        const folders = (networksItem.children ?? []).filter((item) => item.folder);
        folders.forEach((folder) => {
            const members = folder.children ?? [];
            expect(members.filter((item) => item.kind === 'network').length).toBeLessThanOrEqual(NETWORK_FOLDER_LIMIT);
            expect(members.filter((item) => item.kind === 'more').length).toBeLessThanOrEqual(1);
        });
        const below = visible(networksItem.children ?? []);
        expect(below.length).toBeLessThanOrEqual(folderIds.length * (NETWORK_FOLDER_LIMIT + 2) + NETWORK_FOLDER_LIMIT + 2);
    });

    it.each(COUNTS)('puts every network in exactly one folder (%i networks)', (count) => {
        const { networks, networksItem } = build(count, 'all', true);
        const ids = flattenTree(networksItem.children ?? []).filter((item) => item.kind === 'network').map((item) => item.id);
        expect(new Set(ids).size).toBe(ids.length);
        expect(ids.length).toBe(networks.length);
    });

    it.each(COUNTS)('folder counts add up to the network count (%i networks)', (count) => {
        const { networks, networksItem } = build(count, new Set([NETWORKS_GROUP_ID]));
        const children: ExplorerTreeItem[] = networksItem.children ?? [];
        const loose = children.filter((item) => item.kind === 'network').length;
        const counted = children.filter((item) => item.folder).reduce((sum, item) => sum + (item.count ?? 0), 0);
        expect(networksItem.count).toBe(networks.length);
        expect(loose + counted).toBe(networks.length);
    });

    it('builds the tree for 1200 networks quickly', () => {
        const networks = treeNetworks(1200);
        const run = (): number => {
            const start = performance.now();
            buildExplorerTree({
                nodes: [], networks, filter: '', openGroups: new Set([NETWORKS_GROUP_ID]),
                groupBy: 'type', selectedId: null,
            });
            return performance.now() - start;
        };
        run();
        const times = Array.from({ length: 7 }, run).sort((a, b) => a - b);
        const median = times[Math.floor(times.length / 2)];
        console.info(`buildExplorerTree, 1200 networks, median ${median.toFixed(2)} ms`);
        expect(median).toBeLessThan(20);
    });

    it('draws a bounded number of rows with 300 networks and the folders closed', () => {
        const container = document.createElement('div');
        document.body.appendChild(container);
        const root = createRoot(container);
        act(() => {
            root.render(
                <ExplorerTree
                    nodes={[]}
                    networks={treeNetworks(300)}
                    selectedId={null}
                    filter=""
                    onLabelKeyChange={jest.fn()}
                    onFilterChange={jest.fn()}
                    openGroups={new Set([NETWORKS_GROUP_ID])}
                    onGroupToggle={jest.fn()}
                    uncapped={new Set()}
                    groupBy="type"
                    onGroupByChange={jest.fn()}
                    findingsOnly={false}
                    onFindingsOnlyChange={jest.fn()}
                    matchesOnly={false}
                    onMatchesOnlyChange={jest.fn()}
                    onSelectItem={jest.fn()}
                />,
            );
        });
        const rows = container.querySelectorAll('[role="treeitem"]').length;
        act(() => root.unmount());
        container.remove();
        expect(rows).toBeGreaterThan(0);
        expect(rows).toBeLessThan(20);
    });
});
