import * as React from 'react';
import { act } from 'react';
import { createRoot, Root } from 'react-dom/client';
import { MemoryRouter, Route, Routes, useLocation } from 'react-router';

import { loadItems } from '../insights/testing';
import { BASE_PATH, networksFolderPath, networksPath, overviewPath } from '../routes';
import type { ClusterUserDefinedNetwork, NetworkAttachmentDefinition, NodeNetworkState } from '../types';
import { CLUSTER_ITEM_ID, networkFolderId, NETWORKS_GROUP_ID } from './explorerTreeModel';
import OvnReconApp from './OvnReconApp';

/**
 * A tree folder is a place to go (ovn-recon-4uo.6): its label opens the Networks tab
 * narrowed to the folder, `?folder=type:<value>`, with the folder selected in the tree
 * and the filter drawn as a removable label; the URL alone gives the same view. Drawn
 * from the ten-node localnet-coverage capture plus Secondary Layer2 CUDNs, so the tree
 * has two Type folders.
 */

const mockWatches: Record<string, unknown[]> = {};

jest.mock('@openshift-console/dynamic-plugin-sdk', () => ({
    DocumentTitle: () => null,
    useK8sWatchResource: (resource: { groupVersionKind: { kind: string } } | null) =>
        (resource ? [mockWatches[resource.groupVersionKind.kind] ?? [], true, undefined] : [undefined, true, undefined]),
}));

jest.mock('./useOvnCollectorFeatureGate', () => ({
    useOvnCollectorFeatureGate: () => ({ enabled: false, loaded: true, loadError: null }),
}));

const coverage = {
    nns: loadItems<NodeNetworkState>('nns', 'cluster-localnet-coverage.json'),
    cudns: loadItems<ClusterUserDefinedNetwork>('cudn', 'cluster-localnet-coverage.json'),
    nads: loadItems<NetworkAttachmentDefinition>('nad', 'cluster-localnet-coverage.json'),
};

const layer2Cudns = Array.from({ length: 6 }, (_, index): ClusterUserDefinedNetwork => ({
    apiVersion: 'k8s.ovn.org/v1',
    kind: 'ClusterUserDefinedNetwork',
    metadata: { name: `extra-${index}` },
    spec: { network: { topology: 'Layer2', layer2: { role: 'Secondary', subnets: [`10.${index}.0.0/24`] } } },
} as unknown as ClusterUserDefinedNetwork));
const LAYER2 = { dimension: 'type', value: 'secondary-layer2' };
const LAYER2_FOLDER = networkFolderId('type', 'secondary-layer2');
const LOCALNET_FOLDER = networkFolderId('type', 'secondary-localnet');

describe('OvnReconApp: a network folder opens the Networks tab narrowed to it (ovn-recon-4uo.6)', () => {
    let container: HTMLDivElement;
    let root: Root;
    let current: { pathname: string; search: string };

    const Probe: React.FC = () => {
        const location = useLocation();
        current = { pathname: location.pathname, search: location.search };
        return null;
    };

    beforeEach(() => {
        container = document.createElement('div');
        document.body.appendChild(container);
        root = createRoot(container);
        window.sessionStorage.clear();
        mockWatches.NodeNetworkState = coverage.nns;
        mockWatches.Node = coverage.nns.map((nns) => ({ metadata: { name: nns.metadata?.name, labels: {} } }));
        mockWatches.ClusterUserDefinedNetwork = [...coverage.cudns, ...layer2Cudns];
        mockWatches.UserDefinedNetwork = [];
        mockWatches.NetworkAttachmentDefinition = coverage.nads;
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
    const selectedTreeIds = (): string[] =>
        Array.from(container.querySelectorAll('[role="treeitem"][aria-selected="true"]')).map((item) => item.id);
    const currentFolders = (): string[] =>
        Array.from(container.querySelectorAll('[data-current-folder]'))
            .map((item) => item.getAttribute('data-testid')!.replace('explorer-tree-', ''));
    const tableNetworks = (): string[] =>
        Array.from(container.querySelectorAll('table[aria-label="Networks"] tbody tr[data-testid]'))
            .map((item) => item.getAttribute('data-testid')!.replace('overview-network-', ''));
    const activeTab = (): string | null =>
        container.querySelector('[data-testid="cluster-tabs"] .pf-m-current')?.textContent ?? null;

    /** What the folder view shows, wherever it was reached from. */
    const expectLayer2FolderView = () => {
        expect(activeTab()).toMatch(/^Networks/);
        expect(tableNetworks()).toEqual(layer2Cudns.map((cudn) => `cudn-${cudn.metadata?.name}`));
        expect(byTestId('networks-folder-filter')?.textContent).toBe('Type: Secondary · Layer2');
        // The folder is the selection, open, and so is Networks; nothing else is selected.
        expect(currentFolders()).toEqual([LAYER2_FOLDER]);
        expect(selectedTreeIds()).toEqual([]);
        expect(row(LAYER2_FOLDER).getAttribute('aria-expanded')).toBe('true');
        expect(row(NETWORKS_GROUP_ID).getAttribute('aria-expanded')).toBe('true');
        // Its row is drawn as a selected leaf's.
        expect(Array.from(container.querySelectorAll('style')).map((style) => style.textContent).join(''))
            .toContain(`li[id="${LAYER2_FOLDER}"] > .pf-v6-c-tree-view__content`);
    };

    it('goes to the Networks tab narrowed to a folder when its label is chosen', async () => {
        await render(overviewPath());
        await click(caret(NETWORKS_GROUP_ID));
        expect(row(LAYER2_FOLDER).getAttribute('aria-expanded')).toBe('false');
        await click(treeItem(LAYER2_FOLDER));
        expect(current).toEqual({ pathname: networksPath(), search: '?folder=type:secondary-layer2' });
        expectLayer2FolderView();
    });

    it('draws the same view from the URL alone, as on a reload', async () => {
        await render(networksFolderPath(LAYER2));
        expectLayer2FolderView();
    });

    it('opens and closes a folder from its caret or the arrow keys without going anywhere', async () => {
        await render(networksPath());
        await click(caret(NETWORKS_GROUP_ID));
        await click(caret(LOCALNET_FOLDER));
        expect(row(LOCALNET_FOLDER).getAttribute('aria-expanded')).toBe('true');
        expect(current.search).toBe('');

        const button = row(LOCALNET_FOLDER).querySelector<HTMLElement>('.pf-v6-c-tree-view__node')!;
        await act(async () => {
            button.focus();
            button.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true }));
        });
        await settle();
        expect(row(LOCALNET_FOLDER).getAttribute('aria-expanded')).toBe('false');
        expect(current).toEqual({ pathname: networksPath(), search: '' });
        expect(selectedTreeIds()).toEqual([CLUSTER_ITEM_ID]);
    });

    it('removes the folder filter from its label, back to every network with Cluster selected', async () => {
        await render(networksFolderPath(LAYER2));
        const all = mockWatches.ClusterUserDefinedNetwork.length;
        await click(byTestId('networks-folder-filter')!.querySelector('button'));
        expect(current).toEqual({ pathname: networksPath(), search: '' });
        expect(byTestId('networks-folder-filter')).toBeNull();
        expect(tableNetworks().filter((name) => name.startsWith('cudn-'))).toHaveLength(all);
        expect(selectedTreeIds()).toEqual([CLUSTER_ITEM_ID]);
        expect(currentFolders()).toEqual([]);
    });

    it.each([
        ['an unknown dimension', { dimension: 'colour', value: 'blue' }, 'colour: blue'],
        ['a folder no network is in', { dimension: 'type', value: 'primary-layer3' }, 'Type: primary-layer3'],
    ])('tolerates %s: Cluster is selected and the table offers to clear the filter', async (_label, folder, named) => {
        await render(networksFolderPath(folder));
        expect(selectedTreeIds()).toEqual([CLUSTER_ITEM_ID]);
        expect(currentFolders()).toEqual([]);
        expect(byTestId('networks-folder-filter')?.textContent).toBe(named);
        expect(byTestId('networks-filter-empty')?.textContent).toContain('No networks match the filters');
        await click(byTestId('networks-empty-clear-filters'));
        expect(current).toEqual({ pathname: networksPath(), search: '' });
        expect(byTestId('networks-filter-empty')).toBeNull();
        expect(tableNetworks().length).toBeGreaterThan(0);
    });

    it('keeps the table filters in the URL: read on load, written on change, kept beside the folder (ovn-recon-4uo)', async () => {
        await render(`${networksPath()}?kind=cudn&filter=extra-1`);
        expect(tableNetworks()).toEqual(['cudn-extra-1']);
        expect(container.querySelector<HTMLSelectElement>('select[aria-label="Filter by kind"]')!.value).toBe('cudn');
        expect(container.querySelector<HTMLInputElement>('[data-testid="networks-filter-text"] input')!.value).toBe('extra-1');

        // A change is written to the URL, with what was already there.
        await act(async () => {
            const element = container.querySelector<HTMLSelectElement>('select[aria-label="Filter by topology"]')!;
            Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')!.set!.call(element, 'Layer2');
            element.dispatchEvent(new Event('change', { bubbles: true }));
        });
        await settle();
        expect(current.search).toBe('?kind=cudn&topology=Layer2&filter=extra-1');
        expect(tableNetworks()).toEqual(['cudn-extra-1']);

        // Clear filters goes back to the plain tab.
        await click(byTestId('networks-clear-filters'));
        expect(current).toEqual({ pathname: networksPath(), search: '' });
    });

    it('keeps a filter beside a folder, and removing the folder keeps the filter (ovn-recon-4uo)', async () => {
        await render(`${networksFolderPath(LAYER2)}&filter=extra-2`);
        expect(tableNetworks()).toEqual(['cudn-extra-2']);
        expect(currentFolders()).toEqual([LAYER2_FOLDER]);
        await click(container.querySelector('[data-testid="networks-folder-filter"] button'));
        expect(current.search).toBe('?filter=extra-2');
    });
});