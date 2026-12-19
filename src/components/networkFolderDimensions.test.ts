import { networksFolderPath, parseFolderParam, viewForLocation } from '../routes';
import type { NetworkAttachmentDefinition } from '../types';
import {
    buildExplorerTree,
    CLUSTER_ITEM_ID,
    CLUSTER_SCOPED_FOLDER,
    effectiveNetworkGroupBy,
    EMPTY_LABEL_VALUE_FOLDER,
    ExplorerTreeInput,
    ExplorerTreeItem,
    ExplorerTreeNetwork,
    findNetworkFolder,
    flattenTree,
    isValidLabelKey,
    NETWORK_GROUP_BY_OPTIONS,
    NetworkGroupBy,
    networkFolderId,
    networkItemId,
    NETWORKS_GROUP_ID,
    NO_PHYSICAL_NETWORK_FOLDER,
    selectedItemId,
    UNLABELLED_FOLDER,
} from './explorerTreeModel';
import { manyNetworks, NAMESPACE_COUNT, PHYSICAL_NETWORK_COUNT, TEAM_LABEL, TEAM_VALUES } from './manyNetworksTesting';
import { listNetworks, NetworkRecord } from './networkPageModel';
import { filterNetworkRows, folderFilterLabel, NO_FILTERS, treeNetworkOf } from './networksTableFilterModel';
import type { OverviewNetworkRow } from './overviewModel';
import { sanitizeTreePreferences } from './treePreferencesModel';

/**
 * The Namespace and Physical network folders (ovn-recon-4uo.3) and the Label folders
 * (ovn-recon-4uo.4): which folder each network is in, their order, the label key, and
 * that the Networks tab's folder filter keeps exactly the tree's members.
 */

const NO_FINDINGS = { warning: 0, info: 0, total: 0 };
const OVN = 'ovn-k8s-cni-overlay';
const TEAM = 'example.com/team';

const rowOf = (record: NetworkRecord): OverviewNetworkRow => ({
    key: `${record.kind}/${record.namespace ?? ''}/${record.name}`,
    record,
    path: '',
    notCreated: false,
    findings: NO_FINDINGS,
});

const nets: ExplorerTreeNetwork[] = [
    { kind: 'cudn', name: 'vlan-20', topology: 'Localnet', role: 'Secondary', physicalNetworkName: 'physnet-b', labels: { [TEAM]: 'payments' } },
    { kind: 'cudn', name: 'blue', topology: 'Layer2', role: 'Primary', labels: { [TEAM]: 'search' } },
    { kind: 'udn', namespace: 'zeta', name: 'green', topology: 'Layer3', role: 'Primary', labels: { [TEAM]: 'payments' } },
    { kind: 'udn', namespace: 'alpha', name: 'red', topology: 'Layer2', role: 'Primary', labels: { [TEAM]: '' } },
    { kind: 'nad', namespace: 'alpha', name: 'vlan-10', topology: 'Localnet', role: 'Secondary', cniType: OVN, physicalNetworkName: 'physnet-a' },
    { kind: 'nad', namespace: 'zeta', name: 'bridge', topology: 'bridge', cniType: 'bridge' },
    { kind: 'nad', namespace: 'openshift-ovn-kubernetes', name: 'default', topology: 'Cluster default network', cniType: OVN, clusterDefault: true },
];

const grouped = (groupBy: NetworkGroupBy, overrides: Partial<ExplorerTreeInput> = {}): ExplorerTreeItem[] => buildExplorerTree({
    nodes: [],
    networks: nets,
    filter: '',
    openGroups: new Set([NETWORKS_GROUP_ID]),
    selectedId: CLUSTER_ITEM_ID,
    groupBy,
    ...overrides,
});
const networksChildren = (tree: ExplorerTreeItem[]) => tree.find((item) => item.id === NETWORKS_GROUP_ID)!.children!;
/** Each child of Networks: a loose network's label, or a folder's label with its members' labels. */
const layout = (tree: ExplorerTreeItem[]) => networksChildren(tree).map((child) => (child.kind === 'group'
    ? [child.label, child.children!.map((member) => member.label)]
    : child.label));

describe('network folders by namespace and physical network (ovn-recon-4uo.3)', () => {
    it('offers None, Type, Namespace, Physical network and Label… in the Group by menu', () => {
        expect(NETWORK_GROUP_BY_OPTIONS.map((option) => option.label))
            .toEqual(['None', 'Type', 'Namespace', 'Physical network', 'Label\u2026']);
    });

    it('puts a UDN or NAD under its namespace and every CUDN under Cluster-scoped, first, then by name', () => {
        const tree = grouped('namespace');
        expect(layout(tree)).toEqual([
            // The cluster default network is in no folder, as with Type.
            'openshift-ovn-kubernetes/default',
            ['Cluster-scoped', ['vlan-20', 'blue']],
            // Inside a namespace folder the label drops the namespace.
            ['alpha', ['red', 'vlan-10']],
            ['zeta', ['green', 'bridge']],
        ]);
        expect(networksChildren(tree)[1]).toMatchObject({
            id: networkFolderId('namespace', CLUSTER_SCOPED_FOLDER.value),
            folder: { dimension: 'namespace', value: ':cluster-scoped' },
        });
        // The filter still reads the namespace.
        const filtered = grouped('namespace', { filter: 'alpha' });
        expect(flattenTree(filtered).filter((item) => item.kind === 'network').map((item) => item.label)).toEqual(['red', 'vlan-10']);
    });

    it('cannot mistake Cluster-scoped for a namespace: no namespace name holds a colon', () => {
        const tricky: ExplorerTreeNetwork = { kind: 'udn', namespace: 'cluster-scoped', name: 'x', topology: 'Layer2' };
        const tree = grouped('namespace', { networks: [...nets, tricky] });
        expect(layout(tree)).toContainEqual(['cluster-scoped', ['x']]);
        expect(layout(tree)).toContainEqual(['Cluster-scoped', ['vlan-20', 'blue']]);
    });

    it('puts a Localnet network under its physical network and every other under No physical network, last', () => {
        expect(layout(grouped('physical-network'))).toEqual([
            'openshift-ovn-kubernetes/default',
            ['physnet-a', ['alpha/vlan-10']],
            ['physnet-b', ['vlan-20']],
            ['No physical network', ['blue', 'zeta/green', 'alpha/red', 'zeta/bridge']],
        ]);
    });

    it('files a Localnet NAD by its inferred physical network name, unmarked', () => {
        // No physicalNetworkName: OVN-Kubernetes takes the config's name.
        const nad = {
            apiVersion: 'k8s.cni.cncf.io/v1',
            kind: 'NetworkAttachmentDefinition',
            metadata: { name: 'vlan-30', namespace: 'apps' },
            spec: { config: JSON.stringify({ cniVersion: '0.4.0', name: 'tenant-vlan', type: OVN, topology: 'localnet', netAttachDefName: 'apps/vlan-30' }) },
        } as NetworkAttachmentDefinition;
        const [record] = listNetworks({ cudns: [], udns: [], nads: [nad], routeAdvertisements: [] });
        expect(record.physicalNetworkInferred).toBeTruthy();
        const network = treeNetworkOf(rowOf(record));
        const tree = grouped('physical-network', { networks: [...nets, network] });
        expect(layout(tree)).toContainEqual(['tenant-vlan', ['apps/vlan-30']]);
        expect(findNetworkFolder({ dimension: 'physical-network', value: 'tenant-vlan' }, [network])?.folder)
            .toEqual({ value: 'tenant-vlan', label: 'tenant-vlan' });
    });

    it('leaves a Localnet network whose physical network cannot be read under No physical network', () => {
        const odd: ExplorerTreeNetwork = { kind: 'cudn', name: 'odd', topology: 'Localnet' };
        expect(findNetworkFolder({ dimension: 'physical-network', value: NO_PHYSICAL_NETWORK_FOLDER.value }, [odd])?.folder.label)
            .toBe('No physical network');
    });

    it('keeps findings first, ahead of each dimension\'s own order', () => {
        const withFindings = nets.map((network) => (network.name === 'blue'
            ? { ...network, findings: { warning: 1, info: 0, total: 1 } } : network));
        const folders = networksChildren(grouped('physical-network', { networks: withFindings }))
            .filter((child) => child.kind === 'group').map((child) => child.label);
        expect(folders).toEqual(['No physical network', 'physnet-a', 'physnet-b']);
    });

    it('groups 300 networks into a folder per namespace and per physical network, each network once', () => {
        const records = listNetworks(manyNetworks());
        const all = records.map((record) => treeNetworkOf(rowOf(record)));
        const byNamespace = networksChildren(grouped('namespace', { networks: all, openGroups: new Set() }));
        expect(byNamespace.map((child) => child.label).slice(0, 2)).toEqual(['Cluster-scoped', 'team-ns-00']);
        expect(byNamespace).toHaveLength(NAMESPACE_COUNT + 1);
        expect(byNamespace.reduce((sum, child) => sum + (child.count ?? 0), 0)).toBe(all.length);
        const byPhysnet = networksChildren(grouped('physical-network', { networks: all, openGroups: new Set() }));
        expect(byPhysnet.map((child) => child.label)).toEqual([
            ...Array.from({ length: PHYSICAL_NETWORK_COUNT }, (_, index) => `physnet-${index}`),
            'No physical network',
        ]);
    });
});

describe('network folders by a label the user names (ovn-recon-4uo.4)', () => {
    it('validates a label key as Kubernetes does', () => {
        ['app', 'example.com/team', 'recon.bewley.net/folder', 'a_b.c-d', 'A1', `${'a'.repeat(63)}`, `${'a.'.repeat(126)}a/x`]
            .forEach((key) => expect([key, isValidLabelKey(key)]).toEqual([key, true]));
        ['', '/team', 'example.com/', '-team', 'team-', 'a b', 'Example.com/team', 'example..com/team', 'a/b/c',
            `${'a'.repeat(64)}`, `${'a.'.repeat(127)}a/x`, 7, undefined]
            .forEach((key) => expect([key, isValidLabelKey(key)]).toEqual([key, false]));
    });

    it('folders by the label\'s value, an empty value apart, Unlabelled last', () => {
        expect(layout(grouped('label', { labelKey: TEAM }))).toEqual([
            'openshift-ovn-kubernetes/default',
            ['(empty)', ['alpha/red']],
            ['payments', ['vlan-20', 'zeta/green']],
            ['search', ['blue']],
            ['Unlabelled', ['alpha/vlan-10', 'zeta/bridge']],
        ]);
        expect(findNetworkFolder({ dimension: 'label', value: EMPTY_LABEL_VALUE_FOLDER.value }, nets, { labelKey: TEAM })?.folder.label)
            .toBe('(empty)');
    });

    it('caps and closes Unlabelled like any folder', () => {
        const unlabelled = Array.from({ length: 30 }, (_, index): ExplorerTreeNetwork => ({ kind: 'cudn', name: `n-${index}`, topology: 'Layer2' }));
        const tree = grouped('label', { networks: unlabelled, labelKey: TEAM, openGroups: new Set([NETWORKS_GROUP_ID]) });
        const folder = networksChildren(tree)[0];
        expect(folder).toMatchObject({ id: networkFolderId('label', UNLABELLED_FOLDER.value), label: 'Unlabelled', count: 30, expanded: false });
        expect(folder.children!.at(-1)).toMatchObject({ kind: 'more', hidden: 5 });
    });

    it('groups nothing with no key or an invalid one: the list is flat', () => {
        expect(effectiveNetworkGroupBy('label', 300, { labelKey: TEAM })).toBe('label');
        expect(effectiveNetworkGroupBy('label', 300)).toBe('none');
        expect(effectiveNetworkGroupBy('label', 300, { labelKey: 'not a key' })).toBe('none');
        expect(effectiveNetworkGroupBy('namespace', 300)).toBe('namespace');
        // Asked for anyway, the model lists every network loose rather than in folders.
        expect(networksChildren(grouped('label')).every((child) => child.kind !== 'group')).toBe(true);
    });

    it('files a network a labelled CUDN generated by the CUDN\'s label: the NAD is folded into it', () => {
        const records = listNetworks(manyNetworks());
        const cudn = records.find((record) => record.kind === 'cudn' && record.resource.metadata?.labels?.[TEAM_LABEL]
            && record.name === 'cudn-000')!;
        expect(records.filter((record) => record.owner?.name === cudn.name)).toEqual([]);
        const network = treeNetworkOf(rowOf(cudn));
        expect(network.labels?.[TEAM_LABEL]).toBe(TEAM_VALUES[0]);
        const all = records.map((record) => treeNetworkOf(rowOf(record)));
        const folders = networksChildren(grouped('label', { networks: all, labelKey: TEAM_LABEL, openGroups: new Set() }));
        expect(folders.map((child) => child.label)).toEqual([...[...TEAM_VALUES].sort(), 'Unlabelled']);
        const payments = networksChildren(grouped('label', {
            networks: all, labelKey: TEAM_LABEL, openGroups: new Set([networkFolderId('label', TEAM_VALUES[0])]), folderLimit: 1000,
        })).find((child) => child.label === TEAM_VALUES[0])!;
        expect(payments.children!.map((child) => child.id)).toContain(networkItemId(network));
    });
});

describe('the Networks tab\'s folder filter keeps exactly the tree\'s members (ovn-recon-4uo.3, 4uo.4)', () => {
    const rows = listNetworks(manyNetworks()).map(rowOf);
    const all = rows.map((row) => treeNetworkOf(row));
    const names = (kept: OverviewNetworkRow[]) => kept.map((row) => row.key);
    const members = (groupBy: NetworkGroupBy, value: string, labelKey?: string): string[] => {
        const id = networkFolderId(groupBy as 'namespace', value);
        const tree = grouped(groupBy, { networks: all, labelKey, openGroups: new Set([id]), folderLimit: 1000 });
        return flattenTree(tree).find((item) => item.id === id)!.children!
            .map((child) => child.id.replace(/^network:/, ''));
    };

    it.each([
        ['namespace', 'team-ns-07', undefined, 'Namespace: team-ns-07'],
        ['namespace', CLUSTER_SCOPED_FOLDER.value, undefined, 'Namespace: Cluster-scoped'],
        ['physical-network', 'physnet-3', undefined, 'Physical network: physnet-3'],
        ['physical-network', NO_PHYSICAL_NETWORK_FOLDER.value, undefined, 'Physical network: No physical network'],
        ['label', 'storage', TEAM_LABEL, `${TEAM_LABEL}: storage`],
        ['label', UNLABELLED_FOLDER.value, TEAM_LABEL, `${TEAM_LABEL}: Unlabelled`],
    ] as const)('%s %s', (dimension, value, labelKey, label) => {
        // Through the URL, as a click or a reload gives it.
        const [pathname, search] = networksFolderPath({ dimension, value }).split('?');
        const ref = parseFolderParam(new URLSearchParams(search).get('folder'))!;
        expect(ref).toEqual({ dimension, value });
        const kept = filterNetworkRows(rows, NO_FILTERS, ref, { labelKey });
        expect(kept.length).toBeGreaterThan(0);
        expect(names(kept)).toEqual(members(dimension, value, labelKey));
        expect(folderFilterLabel(ref, rows, { labelKey })).toBe(label);
        const view = viewForLocation({ pathname, search: `?${search}` });
        expect(selectedItemId(view, { groupBy: dimension, networks: all, labelKey })).toBe(networkFolderId(dimension, value));
    });

    it('treats a label folder as unknown to a viewer with no key: nothing kept, named as the URL spells it, Cluster selected', () => {
        const ref = { dimension: 'label', value: 'storage' };
        expect(filterNetworkRows(rows, NO_FILTERS, ref)).toEqual([]);
        expect(folderFilterLabel(ref, rows)).toBe('label: storage');
        const [pathname, search] = networksFolderPath(ref).split('?');
        expect(selectedItemId(viewForLocation({ pathname, search: `?${search}` }), { groupBy: 'label', networks: all }))
            .toBe(CLUSTER_ITEM_ID);
    });

    it('carries the resource\'s labels from the row', () => {
        const labelled = rows.find((row) => row.record.resource.metadata?.labels?.[TEAM_LABEL])!;
        expect(treeNetworkOf(labelled).labels).toEqual(labelled.record.resource.metadata?.labels);
    });
});

describe('the label key in the tree preferences (ovn-recon-4uo.4)', () => {
    it('keeps a valid key and drops an invalid one', () => {
        expect(sanitizeTreePreferences({ networkGroupBy: 'label', networkLabelKey: TEAM })).toMatchObject({
            networkGroupBy: 'label', networkLabelKey: TEAM,
        });
        ['not a key', '', 42, null, '/x'].forEach((networkLabelKey) => {
            const sanitized = sanitizeTreePreferences({ networkGroupBy: 'label', networkLabelKey });
            expect(sanitized.networkGroupBy).toBe('label');
            expect('networkLabelKey' in sanitized).toBe(false);
        });
        expect(sanitizeTreePreferences({ networkGroupBy: 'namespace' }).networkGroupBy).toBe('namespace');
        expect(sanitizeTreePreferences({ networkGroupBy: 'physical-network' }).networkGroupBy).toBe('physical-network');
    });
});
