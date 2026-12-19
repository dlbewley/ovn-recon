import { manyNetworks } from './manyNetworksTesting';
import { networkRowLabel, nextNetworkSort, sortNetworkRows } from './networksTableSortModel';
import { OverviewNetworkRow, overviewNetworkRows } from './overviewModel';

const base = overviewNetworkRows(manyNetworks(60), undefined, []);
/** Some rows with findings and a wired count, so every column has something to sort. */
const rows: OverviewNetworkRow[] = base.map((row, index) => ({
    ...row,
    ...(index % 7 === 0 ? { findings: { warning: index % 14 === 0 ? 1 : 0, info: 2, total: index % 14 === 0 ? 3 : 2 } } : {}),
    ...(index % 3 === 0 ? { wired: { wired: index % 10, total: 10 } } : {}),
}));
const labels = (sorted: OverviewNetworkRow[]) => sorted.map(networkRowLabel);

describe('networksTableSortModel (ovn-recon-4uo)', () => {
    it('keeps the order handed over when there is no sort', () => {
        expect(sortNetworkRows(rows, null)).toBe(rows);
    });

    it('cycles a header through its first direction, the other one, then no sort', () => {
        const first = nextNetworkSort(null, 'name');
        expect(first).toEqual({ key: 'name', direction: 'asc' });
        const second = nextNetworkSort(first, 'name');
        expect(second).toEqual({ key: 'name', direction: 'desc' });
        expect(nextNetworkSort(second, 'name')).toBeNull();
        // Findings and nodes wired start with the most.
        expect(nextNetworkSort(null, 'findings')).toEqual({ key: 'findings', direction: 'desc' });
        expect(nextNetworkSort(null, 'wired')).toEqual({ key: 'wired', direction: 'desc' });
        // Another column starts over.
        expect(nextNetworkSort(second, 'kind')).toEqual({ key: 'kind', direction: 'asc' });
    });

    it('sorts names as text with numbers in order, both ways, without changing the input', () => {
        const before = [...rows];
        const asc = labels(sortNetworkRows(rows, { key: 'name', direction: 'asc' }));
        expect(asc).toEqual([...asc].sort((a, b) => a.localeCompare(b, undefined, { numeric: true, sensitivity: 'base' })));
        expect(labels(sortNetworkRows(rows, { key: 'name', direction: 'desc' }))).toEqual([...asc].reverse());
        expect(rows).toEqual(before);
    });

    it('sorts kinds CUDN, UDN, NAD, each by name', () => {
        const sorted = sortNetworkRows(rows, { key: 'kind', direction: 'asc' });
        const kinds = sorted.map((row) => row.record.kind);
        expect(kinds).toEqual([...kinds].sort((a, b) => ['cudn', 'udn', 'nad'].indexOf(a) - ['cudn', 'udn', 'nad'].indexOf(b)));
        const cudns = labels(sorted.filter((row) => row.record.kind === 'cudn'));
        expect(cudns).toEqual([...cudns].sort((a, b) => a.localeCompare(b, undefined, { numeric: true })));
    });

    it('lists a row with nothing in the column last in either direction', () => {
        (['asc', 'desc'] as const).forEach((direction) => {
            const roles = sortNetworkRows(rows, { key: 'role', direction }).map((row) => row.record.role);
            const firstEmpty = roles.findIndex((role) => !role);
            expect(firstEmpty).toBeGreaterThan(0);
            expect(roles.slice(firstEmpty).every((role) => !role)).toBe(true);

            const wired = sortNetworkRows(rows, { key: 'wired', direction }).map((row) => row.wired?.wired);
            const firstUnknown = wired.indexOf(undefined);
            expect(wired.slice(firstUnknown).every((count) => count === undefined)).toBe(true);
        });
    });

    it('sorts nodes wired by the count', () => {
        const wired = sortNetworkRows(rows, { key: 'wired', direction: 'desc' })
            .map((row) => row.wired?.wired).filter((count): count is number => count !== undefined);
        expect(wired).toEqual([...wired].sort((a, b) => b - a));
    });

    it('sorts findings with warnings ahead of any number of info findings', () => {
        const sorted = sortNetworkRows(rows, { key: 'findings', direction: 'desc' });
        const withFindings = sorted.filter((row) => row.findings.total > 0);
        expect(sorted.slice(0, withFindings.length)).toEqual(withFindings);
        const warnings = withFindings.map((row) => row.findings.warning);
        expect(warnings).toEqual([...warnings].sort((a, b) => b - a));
    });

    it('sorts the physical network or subnets column by what the table reads for it', () => {
        const carriesOf = (row: OverviewNetworkRow) => row.record.physicalNetworkName ?? '';
        const sorted = sortNetworkRows(rows, { key: 'carries', direction: 'asc' }, carriesOf).map(carriesOf);
        const named = sorted.filter((name) => name !== '');
        expect(named.length).toBeGreaterThan(0);
        expect(sorted.slice(0, named.length)).toEqual([...named].sort((a, b) => a.localeCompare(b, undefined, { numeric: true })));
    });
});
