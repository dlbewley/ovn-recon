import * as React from 'react';
import { act } from 'react';
import { createRoot, Root } from 'react-dom/client';

import { networkPath } from '../routes';
import FilteredNetworksTable, { FilteredNetworksTableProps } from './FilteredNetworksTable';
import type { NetworkRecord } from './networkPageModel';
import {
    ANY,
    filterNetworkRows,
    filterOptionsOf,
    folderFilterLabel,
    NO_FILTERS,
    NO_ROLE,
    treeNetworkOf,
    WITH_FINDINGS,
    WITH_WARNINGS,
    anyFilterOn,
} from './networksTableFilterModel';
import type { OverviewNetworkRow } from './overviewModel';
import { TestRouter } from './testRouter';

/**
 * The Networks tab's filters (ovn-recon-4uo.6): kind, role and topology selects that
 * work on their own, the tree folder as a removable label, and an empty state that
 * clears them all.
 */

const OVN = 'ovn-k8s-cni-overlay';
const NO_FINDINGS = { warning: 0, info: 0, total: 0 };

const row = (record: Partial<NetworkRecord> & Pick<NetworkRecord, 'kind' | 'name' | 'topology'>): OverviewNetworkRow => ({
    key: `${record.kind}/${record.namespace ?? ''}/${record.name}`,
    record: record as NetworkRecord,
    path: networkPath(record),
    notCreated: false,
    findings: NO_FINDINGS,
});

const ROWS: OverviewNetworkRow[] = [
    row({ kind: 'cudn', name: 'vlan-10', topology: 'Localnet', role: 'Secondary' }),
    row({ kind: 'cudn', name: 'blue', topology: 'Layer2', role: 'Primary' }),
    row({ kind: 'udn', namespace: 'team', name: 'green', topology: 'Layer3', role: 'Primary' }),
    row({ kind: 'nad', namespace: 'team', name: 'l2-no-role', topology: 'Layer2', cniType: OVN }),
    row({ kind: 'nad', namespace: 'team', name: 'bridge', topology: 'bridge', cniType: 'bridge' }),
];

const names = (rows: OverviewNetworkRow[]) => rows.map((candidate) => candidate.record.name);

describe('networksTableFilterModel', () => {
    it('filters by text in the name or namespace, each on its own, whatever the case', () => {
        expect(names(filterNetworkRows(ROWS, { ...NO_FILTERS, text: 'VLAN' }))).toEqual(['vlan-10']);
        expect(names(filterNetworkRows(ROWS, { ...NO_FILTERS, text: ' team ' }))).toEqual(['green', 'l2-no-role', 'bridge']);
        expect(names(filterNetworkRows(ROWS, { ...NO_FILTERS, text: 'team/gr' }))).toEqual(['green']);
        // Not across fields other than namespace/name, and not the kind or topology.
        expect(names(filterNetworkRows(ROWS, { ...NO_FILTERS, text: 'greenteam' }))).toEqual([]);
        expect(names(filterNetworkRows(ROWS, { ...NO_FILTERS, text: 'layer2' }))).toEqual([]);
        expect(anyFilterOn({ ...NO_FILTERS, text: '  ' })).toBe(false);
        expect(anyFilterOn({ ...NO_FILTERS, text: 'x' })).toBe(true);
    });

    it('filters by findings: any at all, or at least one warning', () => {
        const withFindings = ROWS.map((candidate, index) => ({
            ...candidate,
            findings: index === 0 ? { warning: 1, info: 0, total: 1 } : index === 1 ? { warning: 0, info: 2, total: 2 } : candidate.findings,
        }));
        expect(names(filterNetworkRows(withFindings, { ...NO_FILTERS, findings: WITH_FINDINGS }))).toEqual(['vlan-10', 'blue']);
        expect(names(filterNetworkRows(withFindings, { ...NO_FILTERS, findings: WITH_WARNINGS }))).toEqual(['vlan-10']);
        // With a text filter too, both must hold.
        expect(names(filterNetworkRows(withFindings, { ...NO_FILTERS, findings: WITH_FINDINGS, text: 'blu' }))).toEqual(['blue']);
        expect(anyFilterOn({ ...NO_FILTERS, findings: WITH_FINDINGS })).toBe(true);
    });

    it('offers only the values present, kinds in their own order and an unstated role last', () => {
        const options = filterOptionsOf(ROWS);
        expect(options.kind.map((option) => option.label)).toEqual(['CUDN', 'UDN', 'NAD']);
        expect(options.role).toEqual([
            { value: 'Primary', label: 'Primary' },
            { value: 'Secondary', label: 'Secondary' },
            { value: NO_ROLE, label: 'Not stated' },
        ]);
        expect(options.topology.map((option) => option.value)).toEqual(['bridge', 'Layer2', 'Layer3', 'Localnet']);
        expect(filterOptionsOf(ROWS.slice(0, 2)).kind.map((option) => option.value)).toEqual(['cudn']);
    });

    it('keeps the rows every filter on agrees with, in their order', () => {
        expect(names(filterNetworkRows(ROWS, NO_FILTERS))).toEqual(names(ROWS));
        expect(names(filterNetworkRows(ROWS, { ...NO_FILTERS, kind: 'nad' }))).toEqual(['l2-no-role', 'bridge']);
        expect(names(filterNetworkRows(ROWS, { ...NO_FILTERS, role: NO_ROLE }))).toEqual(['l2-no-role', 'bridge']);
        expect(names(filterNetworkRows(ROWS, { ...NO_FILTERS, kind: 'cudn', role: 'Primary' }))).toEqual(['blue']);
        expect(names(filterNetworkRows(ROWS, { ...NO_FILTERS, kind: 'udn', topology: 'Localnet' }))).toEqual([]);
    });

    it('narrows to a folder exactly as the tree files networks in it', () => {
        // A NAD stating no role is Secondary to the tree, so in Secondary · Layer2 with no Role shown.
        const folder = { dimension: 'type', value: 'secondary-layer2' };
        expect(names(filterNetworkRows(ROWS, NO_FILTERS, folder))).toEqual(['l2-no-role']);
        expect(names(filterNetworkRows(ROWS, NO_FILTERS, { dimension: 'type', value: 'other-cni' }))).toEqual(['bridge']);
        expect(filterNetworkRows(ROWS, NO_FILTERS, { dimension: 'nope', value: 'x' })).toEqual([]);
        expect(folderFilterLabel(folder, ROWS)).toBe('Type: Secondary · Layer2');
        expect(folderFilterLabel({ dimension: 'type', value: 'primary-localnet' }, ROWS)).toBe('Type: primary-localnet');
        expect(folderFilterLabel({ dimension: 'nope', value: 'x' }, ROWS)).toBe('nope: x');
    });

    it('reads a row as the tree does: its address, findings and the fields folders use', () => {
        expect(treeNetworkOf(ROWS[2], 2)).toEqual({
            kind: 'udn', namespace: 'team', name: 'green', findings: NO_FINDINGS, matches: 2,
            topology: 'Layer3', role: 'Primary', cniType: undefined, clusterDefault: undefined, physicalNetworkName: undefined,
        });
        expect(treeNetworkOf(ROWS[0])).not.toHaveProperty('namespace');
    });
});

describe('FilteredNetworksTable', () => {
    let container: HTMLDivElement;
    let root: Root;

    beforeEach(() => {
        container = document.createElement('div');
        document.body.appendChild(container);
        root = createRoot(container);
    });

    afterEach(() => {
        act(() => root.unmount());
        container.remove();
    });

    const render = async (props: Partial<FilteredNetworksTableProps> = {}) => {
        await act(async () => {
            root.render(
                <TestRouter>
                    <FilteredNetworksTable rows={ROWS} loaded {...props} />
                </TestRouter>,
            );
        });
    };

    const byTestId = (id: string): HTMLElement | null => container.querySelector<HTMLElement>(`[data-testid="${id}"]`);
    const shown = (): string[] => Array.from(container.querySelectorAll('tbody tr[data-testid]'))
        .map((item) => item.getAttribute('data-testid')!.replace('overview-network-', ''));
    const select = (label: string): HTMLSelectElement => container.querySelector<HTMLSelectElement>(`select[aria-label="${label}"]`)!;
    const choose = async (label: string, value: string) => {
        await act(async () => {
            const element = select(label);
            Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')!.set!.call(element, value);
            element.dispatchEvent(new Event('change', { bubbles: true }));
        });
    };
    const click = async (element: Element | null) => {
        expect(element).not.toBeNull();
        await act(async () => {
            (element as HTMLElement).click();
        });
    };
    const ALL = ['cudn-vlan-10', 'cudn-blue', 'udn-team-green', 'nad-team-l2-no-role', 'nad-team-bridge'];

    it('lists every network, with no filter label or clear button, until a filter is chosen', async () => {
        await render();
        expect(shown()).toEqual(ALL);
        expect(byTestId('networks-folder-filter')).toBeNull();
        expect(byTestId('networks-clear-filters')).toBeNull();
        expect(Array.from(select('Filter by kind').options).map((option) => option.textContent)).toEqual(['All kinds', 'CUDN', 'UDN', 'NAD']);
    });

    it('sorts by a header: its first direction, the other, then back to the order handed over', async () => {
        await render();
        const header = (title: string): HTMLElement => Array.from(container.querySelectorAll<HTMLElement>('thead th'))
            .find((th) => th.textContent?.trim() === title)!;
        const sortButton = (title: string) => header(title).querySelector('button');
        const sorted = [...ALL].sort((a, b) => a.replace(/^[a-z]+-/, '').localeCompare(b.replace(/^[a-z]+-/, '')));

        await click(sortButton('Name'));
        expect(header('Name').getAttribute('aria-sort')).toBe('ascending');
        expect(shown().map((id) => id.replace(/^[a-z]+-/, ''))).toEqual(sorted.map((id) => id.replace(/^[a-z]+-/, '')));
        await click(sortButton('Name'));
        expect(header('Name').getAttribute('aria-sort')).toBe('descending');
        await click(sortButton('Name'));
        expect(header('Name').getAttribute('aria-sort') ?? 'none').toBe('none');
        expect(shown()).toEqual(ALL);

        // A sort holds while a filter narrows the rows.
        await click(sortButton('Name'));
        await click(sortButton('Name'));
        await choose('Filter by role', 'Primary');
        expect(shown()).toEqual(['udn-team-green', 'cudn-blue']);
        // Kind, role and topology are filtered, not sorted.
        ['Kind', 'Topology', 'Role'].forEach((title) => expect(sortButton(title)).toBeNull());
    });

    it('filters by text as it is typed, keeping its own state when the host keeps none', async () => {
        await render();
        const input = container.querySelector<HTMLInputElement>('[data-testid="networks-filter-text"] input')!;
        expect(input.getAttribute('aria-label')).toBe('Filter networks by name, namespace, physical network or subnet');
        await act(async () => {
            Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, 'team');
            input.dispatchEvent(new Event('input', { bubbles: true }));
        });
        expect(shown()).toEqual(['udn-team-green', 'nad-team-l2-no-role', 'nad-team-bridge']);
        expect(byTestId('networks-filter-count')?.textContent).toBe('3 of 5 networks');
        await click(byTestId('networks-clear-filters'));
        expect(shown()).toEqual(ALL);
    });

    it('hands changes to a host that keeps the filters, and shows a value no network has', async () => {
        const onFiltersChange = jest.fn();
        const onClearAll = jest.fn();
        await render({ filters: { ...NO_FILTERS, kind: 'mystery' }, onFiltersChange, onClearAll });
        expect(shown()).toEqual([]);
        expect(select('Filter by kind').value).toBe('mystery');
        await choose('Filter by findings', WITH_WARNINGS);
        expect(onFiltersChange).toHaveBeenCalledWith({ ...NO_FILTERS, kind: 'mystery', findings: WITH_WARNINGS });
        await click(byTestId('networks-empty-clear-filters'));
        expect(onClearAll).toHaveBeenCalledTimes(1);
    });

    it('filters by kind on its own', async () => {
        await render();
        await choose('Filter by kind', 'udn');
        expect(shown()).toEqual(['udn-team-green']);
        expect(byTestId('networks-filter-count')?.textContent).toBe('1 of 5 networks');
    });

    it('filters by role on its own, a network stating none included', async () => {
        await render();
        await choose('Filter by role', 'Primary');
        expect(shown()).toEqual(['cudn-blue', 'udn-team-green']);
        await choose('Filter by role', NO_ROLE);
        expect(shown()).toEqual(['nad-team-l2-no-role', 'nad-team-bridge']);
    });

    it('filters by topology on its own, and the three together', async () => {
        await render();
        await choose('Filter by topology', 'Layer2');
        expect(shown()).toEqual(['cudn-blue', 'nad-team-l2-no-role']);
        await choose('Filter by kind', 'cudn');
        expect(shown()).toEqual(['cudn-blue']);
    });

    it('shows the folder as a label whose close button removes it', async () => {
        const onClearFolder = jest.fn();
        await render({ folder: { dimension: 'type', value: 'secondary-layer2' }, onClearFolder });
        expect(shown()).toEqual(['nad-team-l2-no-role']);
        const label = byTestId('networks-folder-filter')!;
        expect(label.textContent).toBe('Type: Secondary · Layer2');
        const close = label.querySelector('button')!;
        expect(close.getAttribute('aria-label')).toBe('Remove the folder filter Type: Secondary · Layer2');
        await click(close);
        expect(onClearFolder).toHaveBeenCalledTimes(1);
    });

    it('says when the filters match nothing, and clears them all, the folder too', async () => {
        const onClearFolder = jest.fn();
        await render({ folder: { dimension: 'type', value: 'secondary-localnet' }, onClearFolder });
        expect(shown()).toEqual(['cudn-vlan-10']);
        await choose('Filter by kind', 'nad');
        expect(container.querySelector('table')).toBeNull();
        expect(byTestId('networks-filter-empty')?.textContent).toContain('No networks match the filters');
        await click(byTestId('networks-empty-clear-filters'));
        expect(onClearFolder).toHaveBeenCalledTimes(1);
        expect(select('Filter by kind').value).toBe(ANY);
    });

    it('clears the selects alone when no folder is on', async () => {
        const onClearFolder = jest.fn();
        await render({ onClearFolder });
        await choose('Filter by topology', 'Localnet');
        await choose('Filter by role', 'Primary');
        expect(byTestId('networks-filter-empty')).not.toBeNull();
        await click(byTestId('networks-clear-filters'));
        expect(shown()).toEqual(ALL);
        expect(onClearFolder).not.toHaveBeenCalled();
    });

    it('keeps the table\'s own loading row while the networks load', async () => {
        await render({ loaded: false, folder: { dimension: 'type', value: 'secondary-layer2' } });
        expect(byTestId('networks-filter-empty')).toBeNull();
        expect(container.querySelector('tbody')?.textContent).toBe('Loading...');
    });
});
