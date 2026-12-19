import type { OverviewNetworkRow } from './overviewModel';

/**
 * Sorting the Networks table (ovn-recon-4uo). Pure. With no sort the rows keep the
 * order they were handed over in (findings first), and a header returns to it on its
 * third click: its own first direction, the other one, then none.
 *
 * A row with nothing in the sorted column (no role, "-" nodes wired) is listed last in
 * either direction, and ties fall back to the name, then to the order handed over.
 */

export type NetworkSortKey = 'name' | 'kind' | 'topology' | 'role' | 'carries' | 'wired' | 'findings';
export type SortDirection = 'asc' | 'desc';

export interface NetworkSort {
    key: NetworkSortKey;
    direction: SortDirection;
}

/** The direction a header's first click sorts in: most findings and most nodes first. */
export const FIRST_DIRECTION: Record<NetworkSortKey, SortDirection> = {
    name: 'asc',
    kind: 'asc',
    topology: 'asc',
    role: 'asc',
    carries: 'asc',
    wired: 'desc',
    findings: 'desc',
};

/** What a click on a header leaves: first direction, the other, then no sort. */
export const nextNetworkSort = (current: NetworkSort | null, key: NetworkSortKey): NetworkSort | null => {
    const first = FIRST_DIRECTION[key];
    if (!current || current.key !== key) return { key, direction: first };
    return current.direction === first ? { key, direction: first === 'asc' ? 'desc' : 'asc' } : null;
};

/** The name as the table draws it: `namespace/name` for a UDN or NAD. */
export const networkRowLabel = (row: OverviewNetworkRow): string =>
    (row.record.namespace ? `${row.record.namespace}/${row.record.name}` : row.record.name);

const KIND_RANK: Record<OverviewNetworkRow['record']['kind'], number> = { cudn: 0, udn: 1, nad: 2 };

const text = (a: string, b: string): number => a.localeCompare(b, undefined, { numeric: true, sensitivity: 'base' });

/** A row's value in a column; undefined or '' is "nothing there", listed last. */
type Value = string | number | undefined;

const valueOf = (row: OverviewNetworkRow, key: NetworkSortKey, carriesOf: (row: OverviewNetworkRow) => string): Value => {
    switch (key) {
        case 'name': return networkRowLabel(row);
        case 'kind': return KIND_RANK[row.record.kind];
        case 'topology': return row.record.topology;
        case 'role': return row.record.role;
        case 'carries': return carriesOf(row);
        case 'wired': return row.wired?.wired;
        // Warnings outrank any number of info findings.
        case 'findings': return row.findings.total > 0 ? row.findings.warning * 1e6 + row.findings.total : undefined;
        default: return undefined;
    }
};

/**
 * The rows in the sorted order, a copy; the same array when there is no sort.
 * `carriesOf` reads the "Physical network or subnets" cell, which the table works out.
 */
export const sortNetworkRows = (
    rows: OverviewNetworkRow[],
    sort: NetworkSort | null,
    carriesOf: (row: OverviewNetworkRow) => string = () => '',
): OverviewNetworkRow[] => {
    if (!sort) return rows;
    const sign = sort.direction === 'asc' ? 1 : -1;
    return rows
        .map((row, index) => ({ row, index, value: valueOf(row, sort.key, carriesOf) }))
        .sort((a, b) => {
            const emptyA = a.value === undefined || a.value === '';
            const emptyB = b.value === undefined || b.value === '';
            if (emptyA !== emptyB) return emptyA ? 1 : -1;
            const byValue = emptyA ? 0 : typeof a.value === 'number' && typeof b.value === 'number'
                ? a.value - b.value
                : text(String(a.value), String(b.value));
            return sign * byValue || text(networkRowLabel(a.row), networkRowLabel(b.row)) || a.index - b.index;
        })
        .map((entry) => entry.row);
};
