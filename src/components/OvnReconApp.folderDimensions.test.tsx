import * as React from 'react';
import { act } from 'react';
import { createRoot, Root } from 'react-dom/client';
import { MemoryRouter, Route, Routes, useLocation } from 'react-router';

import { loadItems } from '../insights/testing';
import { BASE_PATH, networksFolderPath, networksPath, overviewPath } from '../routes';
import type { NodeNetworkState } from '../types';
import {
    CLUSTER_ITEM_ID,
    CLUSTER_SCOPED_FOLDER,
    networkFolderId,
    NETWORKS_GROUP_ID,
    UNLABELLED_FOLDER,
} from './explorerTreeModel';
import { LABEL_KEY_EMPTY_HELP, LABEL_KEY_INVALID_HELP } from './ExplorerTree';
import { manyNetworks, TEAM_LABEL, TEAM_VALUES } from './manyNetworksTesting';
import { listNetworks, NetworkRecord } from './networkPageModel';
import OvnReconApp from './OvnReconApp';
import { DEFAULT_TREE_PREFERENCES, sanitizeTreePreferences, TreePreferences } from './treePreferencesModel';

/**
 * The Namespace and Label… groupings in the shell (ovn-recon-4uo.3, ovn-recon-4uo.4): the
 * Group by menu offers them, "Label…" asks for a key right under the menu and keeps it in
 * the user's preferences (committed on Enter or blur, never per keystroke), and a folder
 * of either opens the Networks tab narrowed to it, by click or by URL. The console's user
 * settings are a store that outlives the component and is read through the sanitiser, as
 * `useTreePreferences` reads it, so an unmount and mount again is a reload. Sixty
 * generated networks, so the tree groups at all (ten or fewer stay flat).
 */

const mockStore: { value: unknown; writes: Partial<TreePreferences>[] } = { value: undefined, writes: [] };

jest.mock('./useTreePreferences', () => {
    const ReactActual = jest.requireActual('react');
    const model = jest.requireActual('./treePreferencesModel');
    return {
        useTreePreferences: () => {
            const [stored, setStored] = ReactActual.useState(mockStore.value);
            const preferences = ReactActual.useMemo(() => model.sanitizeTreePreferences(stored), [stored]);
            const update = ReactActual.useCallback((change: Partial<TreePreferences>) => {
                mockStore.value = { ...model.sanitizeTreePreferences(mockStore.value), ...change };
                mockStore.writes.push(change);
                setStored(mockStore.value);
            }, []);
            return [preferences, update, true];
        },
    };
});

const mockWatches: Record<string, unknown[]> = {};

jest.mock('@openshift-console/dynamic-plugin-sdk', () => ({
    DocumentTitle: () => null,
    useK8sWatchResource: (resource: { groupVersionKind: { kind: string } } | null) =>
        (resource ? [mockWatches[resource.groupVersionKind.kind] ?? [], true, undefined] : [undefined, true, undefined]),
}));

jest.mock('./useOvnCollectorFeatureGate', () => ({
    useOvnCollectorFeatureGate: () => ({ enabled: false, loaded: true, loadError: null }),
}));

const nns = loadItems<NodeNetworkState>('nns', 'cluster-localnet-coverage.json');
const inputs = manyNetworks(60);
const records = listNetworks(inputs);
const testId = (record: NetworkRecord): string => [record.kind, record.namespace, record.name].filter(Boolean).join('-');

const firstUdn = records.find((record) => record.kind === 'udn')!;
const NAMESPACE = firstUdn.namespace!;
const NAMESPACE_FOLDER = networkFolderId('namespace', NAMESPACE);
const inNamespace = records.filter((record) => record.kind !== 'cudn' && record.namespace === NAMESPACE).map(testId);

const STORAGE = 'storage';
const STORAGE_FOLDER = networkFolderId('label', STORAGE);
const labelledStorage = records.filter((record) => record.resource.metadata?.labels?.[TEAM_LABEL] === STORAGE).map(testId);

describe('OvnReconApp: networks grouped by namespace or by a label (ovn-recon-4uo.3, ovn-recon-4uo.4)', () => {
    let container: HTMLDivElement;
    let root: Root;
    let current: { pathname: string; search: string };

    const Probe: React.FC = () => {
        const location = useLocation();
        current = { pathname: location.pathname, search: location.search };
        return null;
    };

    beforeEach(() => {
        mockStore.value = DEFAULT_TREE_PREFERENCES;
        mockStore.writes = [];
        container = document.createElement('div');
        document.body.appendChild(container);
        root = createRoot(container);
        window.sessionStorage.clear();
        mockWatches.NodeNetworkState = nns;
        mockWatches.Node = nns.map((state) => ({ metadata: { name: state.metadata?.name, labels: {} } }));
        mockWatches.ClusterUserDefinedNetwork = inputs.cudns;
        mockWatches.UserDefinedNetwork = inputs.udns;
        mockWatches.NetworkAttachmentDefinition = inputs.nads;
        mockWatches.RouteAdvertisements = [];
        mockWatches.NodeNetworkConfigurationEnactment = [];
        global.fetch = jest.fn().mockRejectedValue(new Error('no collector in this test')) as unknown as typeof fetch;
    });

    afterEach(() => {
        act(() => root.unmount());
        container.remove();
        jest.restoreAllMocks();
    });

    const settle = async () => {
        for (let round = 0; round < 3; round += 1) {
            await act(async () => {
                await Promise.resolve();
            });
        }
    };

    const render = async (initialEntry: string) => {
        await act(async () => {
            root.render(
                <MemoryRouter initialEntries={[initialEntry]}>
                    <Probe />
                    <Routes>
                        <Route path={`${BASE_PATH}/*`} element={<OvnReconApp />} />
                    </Routes>
                </MemoryRouter>,
            );
        });
        await settle();
    };

    /** A reload, as far as the shell can tell: unmounted, then mounted afresh. */
    const reload = async (initialEntry: string) => {
        act(() => root.unmount());
        root = createRoot(container);
        await render(initialEntry);
    };

    const byTestId = (id: string): HTMLElement | null => container.querySelector<HTMLElement>(`[data-testid="${id}"]`);
    const treeItem = (id: string): HTMLElement | null => byTestId(`explorer-tree-${id}`);
    const row = (id: string): HTMLElement => treeItem(id)!.closest<HTMLElement>('[role="treeitem"]')!;
    const caret = (id: string): HTMLElement | null => row(id).querySelector<HTMLElement>('.pf-v6-c-tree-view__node-toggle');
    const click = async (element: Element | null) => {
        expect(element).not.toBeNull();
        await act(async () => {
            (element as HTMLElement).click();
        });
        await settle();
    };
    const toggle = () => byTestId('explorer-tree-group-by');
    // The menu may render into document.body, so options are looked for there.
    const option = (label: string): HTMLElement | null =>
        Array.from(document.querySelectorAll<HTMLElement>('[role="option"]')).find((candidate) => candidate.textContent === label) ?? null;
    const chooseGroupBy = async (label: string) => {
        await click(toggle());
        await click(option(label));
    };
    const keyInput = () => container.querySelector<HTMLInputElement>('input[aria-label="Label key"]');
    const type = async (value: string) => {
        await act(async () => {
            const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set;
            setter?.call(keyInput(), value);
            keyInput()!.dispatchEvent(new Event('input', { bubbles: true }));
        });
    };
    const pressEnter = async () => {
        await act(async () => {
            keyInput()!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
        });
        await settle();
    };
    const networkMembers = (): string[] => Array.from(
        row(NETWORKS_GROUP_ID).querySelectorAll(':scope > [role="group"] > [role="treeitem"]'),
    ).map((item) => item.id);
    const folderMembers = (): string[] => networkMembers().filter((id) => id.startsWith(`${NETWORKS_GROUP_ID}:folder:`));
    const selectedTreeIds = (): string[] =>
        Array.from(container.querySelectorAll('[role="treeitem"][aria-selected="true"]')).map((item) => item.id);
    const currentFolders = (): string[] =>
        Array.from(container.querySelectorAll('[data-current-folder]'))
            .map((item) => item.getAttribute('data-testid')!.replace('explorer-tree-', ''));
    const tableNetworks = (): string[] =>
        Array.from(container.querySelectorAll('table[aria-label="Networks"] tbody tr[data-testid]'))
            .map((item) => item.getAttribute('data-testid')!.replace('overview-network-', ''));

    it('offers every grouping in the Group by menu', async () => {
        await render(overviewPath());
        await click(toggle());
        expect(Array.from(document.querySelectorAll('[role="option"]')).map((candidate) => candidate.textContent))
            .toEqual(['None', 'Type', 'Namespace', 'Physical network', 'Label\u2026']);
    });

    describe('Namespace', () => {
        const expectNamespaceFolderView = () => {
            expect(tableNetworks().sort()).toEqual([...inNamespace].sort());
            expect(byTestId('networks-folder-filter')?.textContent).toBe(`Namespace: ${NAMESPACE}`);
            expect(currentFolders()).toEqual([NAMESPACE_FOLDER]);
            expect(selectedTreeIds()).toEqual([]);
            expect(row(NAMESPACE_FOLDER).getAttribute('aria-expanded')).toBe('true');
            // Its members are named without the namespace.
            expect(treeItem(`network:udn/${NAMESPACE}/${firstUdn.name}`)?.textContent).toMatch(new RegExp(`^${firstUdn.name}UDN`));
        };

        it('folders CUDNs under Cluster-scoped, first, and a namespace folder opens the tab narrowed to it', async () => {
            await render(overviewPath());
            await chooseGroupBy('Namespace');
            expect(toggle()?.textContent).toBe('Group by: Namespace');
            expect(mockStore.writes).toEqual([{ networkGroupBy: 'namespace' }]);
            await click(caret(NETWORKS_GROUP_ID));
            expect(folderMembers()[0]).toBe(networkFolderId('namespace', CLUSTER_SCOPED_FOLDER.value));
            expect(treeItem(folderMembers()[0])?.textContent).toMatch(/^Cluster-scoped/);

            await click(treeItem(NAMESPACE_FOLDER));
            expect(current).toEqual({ pathname: networksPath(), search: `?folder=namespace:${NAMESPACE}` });
            expectNamespaceFolderView();
        });

        it('draws the same view from the URL alone', async () => {
            mockStore.value = { ...DEFAULT_TREE_PREFERENCES, networkGroupBy: 'namespace' };
            await render(networksFolderPath({ dimension: 'namespace', value: NAMESPACE }));
            expectNamespaceFolderView();
        });
    });

    describe('Label…', () => {
        it('asks for a key right under the menu, groups nothing without a valid one, and writes only on Enter', async () => {
            await render(overviewPath());
            expect(keyInput()).toBeNull();
            await chooseGroupBy('Label\u2026');
            expect(toggle()?.textContent).toBe('Group by: Label\u2026');
            mockStore.writes = [];

            // In keyboard order between the menu and the tree.
            const panel = byTestId('explorer-tree-panel')!;
            const focusable = Array.from(panel.querySelectorAll('input, button, [role="treeitem"]'));
            const treeAt = focusable.findIndex((element) => element.getAttribute('role') === 'treeitem');
            expect(focusable.indexOf(toggle()!)).toBeLessThan(focusable.indexOf(keyInput()!));
            expect(focusable.indexOf(keyInput()!)).toBeLessThan(treeAt);

            // No key: helper text, and the list is flat.
            expect(byTestId('explorer-tree-label-key-help')?.textContent).toBe(LABEL_KEY_EMPTY_HELP);
            await click(caret(NETWORKS_GROUP_ID));
            expect(folderMembers()).toEqual([]);

            await type('not a key');
            await pressEnter();
            expect(byTestId('explorer-tree-label-key-help')?.textContent?.startsWith(LABEL_KEY_INVALID_HELP)).toBe(true);
            expect(folderMembers()).toEqual([]);
            expect(mockStore.writes).toEqual([]);

            // Typing writes nothing; Enter writes the key once.
            await type('example.com/');
            await type(TEAM_LABEL);
            expect(mockStore.writes).toEqual([]);
            await pressEnter();
            expect(mockStore.writes).toEqual([{ networkLabelKey: TEAM_LABEL }]);
            expect(byTestId('explorer-tree-label-key-help')).toBeNull();
            // One folder per value and Unlabelled (findings decide which come first).
            expect([...folderMembers()].sort())
                .toEqual([...TEAM_VALUES, UNLABELLED_FOLDER.value].map((value) => networkFolderId('label', value)).sort());
            await pressEnter();
            expect(mockStore.writes).toHaveLength(1);

            // The key survives a reload.
            await reload(overviewPath());
            expect(toggle()?.textContent).toBe('Group by: Label\u2026');
            expect(keyInput()?.value).toBe(TEAM_LABEL);
            expect(folderMembers()).toContain(STORAGE_FOLDER);

            // A label folder opens the tab narrowed to it, named by the key.
            await click(treeItem(STORAGE_FOLDER));
            expect(current).toEqual({ pathname: networksPath(), search: '?folder=label:storage' });
            expect(tableNetworks().sort()).toEqual([...labelledStorage].sort());
            expect(byTestId('networks-folder-filter')?.textContent).toBe(`${TEAM_LABEL}: storage`);
            expect(currentFolders()).toEqual([STORAGE_FOLDER]);
        });

        it('draws a label folder from the URL alone for a viewer grouping by the key', async () => {
            mockStore.value = { ...DEFAULT_TREE_PREFERENCES, networkGroupBy: 'label', networkLabelKey: TEAM_LABEL };
            await render(networksFolderPath({ dimension: 'label', value: STORAGE }));
            expect(tableNetworks().sort()).toEqual([...labelledStorage].sort());
            expect(byTestId('networks-folder-filter')?.textContent).toBe(`${TEAM_LABEL}: storage`);
            expect(currentFolders()).toEqual([STORAGE_FOLDER]);
            expect(row(STORAGE_FOLDER).getAttribute('aria-expanded')).toBe('true');
        });

        it('drops an invalid stored key, and treats a label folder URL as unknown without one', async () => {
            mockStore.value = { ...DEFAULT_TREE_PREFERENCES, networkGroupBy: 'label', networkLabelKey: 'not a key' };
            expect(sanitizeTreePreferences(mockStore.value).networkLabelKey).toBeUndefined();
            await render(networksFolderPath({ dimension: 'label', value: STORAGE }));
            expect(keyInput()?.value).toBe('');
            expect(selectedTreeIds()).toEqual([CLUSTER_ITEM_ID]);
            expect(currentFolders()).toEqual([]);
            expect(folderMembers()).toEqual([]);
            expect(byTestId('networks-folder-filter')?.textContent).toBe('label: storage');
            expect(byTestId('networks-filter-empty')?.textContent).toContain('No networks match the filters');
        });
    });
});
