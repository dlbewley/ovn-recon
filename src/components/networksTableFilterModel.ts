import type { NetworkFolderRef } from '../routes';
import {
    ExplorerTreeNetwork,
    findNetworkFolder,
    inNetworkFolder,
    isNetworkDimension,
    NETWORK_DIMENSIONS,
    NetworkFolderContext,
} from './explorerTreeModel';
import { NetworkInputs, NetworkKind, networkSummaryFacts } from './networkPageModel';
import { NETWORK_KIND_LABEL, OverviewNetworkRow } from './overviewModel';

/**
 * The Networks tab's filters (ovn-recon-4uo.6), as data. Pure.
 *
 * Two kinds of filter narrow the table. A tree folder, from the URL's `?folder=`: the
 * table keeps exactly the networks the tree files in that folder, because both read
 * the same fields through `treeNetworkOf` and the same `NETWORK_DIMENSIONS[...].folderOf`.
 * And kind, role and topology, the low-cardinality fields that make poor folders, each
 * offering only the values present, plus free text and whether the network has
 * findings (ovn-recon-4uo). All of them must hold. Every one is kept in the URL
 * (`networksTabPath`), so a reload or a shared link keeps the view.
 */

/**
 * A network row as the explorer tree sees it: its address, its findings (the row's,
 * from the shell's one evaluation) and the fields folders are made from, as the record
 * spells them. The shell builds the tree's networks with it and the table filters by
 * folder with it, so the two cannot disagree.
 */
export const treeNetworkOf = (row: OverviewNetworkRow, matches?: number): ExplorerTreeNetwork => {
    const { record, findings } = row;
    const grouping = {
        topology: record.topology,
        role: record.role,
        cniType: record.cniType,
        clusterDefault: record.clusterDefault,
        physicalNetworkName: record.physicalNetworkName,
        labels: record.resource?.metadata?.labels,
    };
    return record.namespace === undefined
        ? { kind: record.kind, name: record.name, findings, matches, ...grouping }
        : { kind: record.kind, namespace: record.namespace, name: record.name, findings, matches, ...grouping };
};

/** "Any": the filter is off. */
export const ANY = '';
/** The role filter's value for a network that states no role (its Role cell is empty). */
export const NO_ROLE = '-';

/** The findings filter's values: any finding at all, or at least one warning. */
export const WITH_FINDINGS = 'any';
export const WITH_WARNINGS = 'warning';

export interface NetworksTableFilters {
    kind: string;
    role: string;
    topology: string;
    /** Free text: part of the name, namespace, or what the network carries. */
    text: string;
    /** `WITH_FINDINGS`, `WITH_WARNINGS`, or `ANY`. */
    findings: string;
}

export const NO_FILTERS: NetworksTableFilters = { kind: ANY, role: ANY, topology: ANY, text: '', findings: ANY };

/** The findings filter's options, fixed: it does not depend on the rows. */
export const FINDINGS_FILTER_OPTIONS: { value: string; label: string }[] = [
    { value: WITH_FINDINGS, label: 'With findings' },
    { value: WITH_WARNINGS, label: 'With warnings' },
];

/** What the network carries, as the table's column reads: its physical network, bridge or subnets. */
export const networkCarries = (row: OverviewNetworkRow, inputs: NetworkInputs): string => {
    const value = row.record.physicalNetworkName ?? row.record.bridge
        ?? networkSummaryFacts(row.record, inputs).find((fact) => fact.label === 'Subnets')?.value;
    return typeof value === 'string' ? value : '';
};

export interface FilterOption {
    value: string;
    label: string;
}

export interface NetworksFilterOptions {
    kind: FilterOption[];
    role: FilterOption[];
    topology: FilterOption[];
}

const KIND_ORDER: NetworkKind[] = ['cudn', 'udn', 'nad'];

const byLabel = (a: FilterOption, b: FilterOption): number => a.label.localeCompare(b.label);

/** The values each filter offers: only those some row has. */
export const filterOptionsOf = (rows: OverviewNetworkRow[]): NetworksFilterOptions => {
    const kinds = new Set(rows.map((row) => row.record.kind));
    const roles = new Set(rows.map((row) => row.record.role || NO_ROLE));
    const topologies = new Set(rows.map((row) => row.record.topology).filter(Boolean));
    return {
        kind: KIND_ORDER.filter((kind) => kinds.has(kind)).map((kind) => ({ value: kind, label: NETWORK_KIND_LABEL[kind] })),
        role: [...roles]
            .map((role) => ({ value: role, label: role === NO_ROLE ? 'Not stated' : role }))
            .sort((a, b) => Number(a.value === NO_ROLE) - Number(b.value === NO_ROLE) || byLabel(a, b)),
        topology: [...topologies].map((topology) => ({ value: topology, label: topology })).sort(byLabel),
    };
};

export const anyFilterOn = (filters: NetworksTableFilters): boolean =>
    filters.kind !== ANY || filters.role !== ANY || filters.topology !== ANY
    || filters.text.trim() !== '' || filters.findings !== ANY;

const hasFindings = (row: OverviewNetworkRow, filter: string): boolean => {
    if (filter === ANY) return true;
    if (filter === WITH_WARNINGS) return row.findings.warning > 0;
    // Any other value on the URL is read as "with findings" rather than matching nothing.
    return row.findings.total > 0;
};

/**
 * The rows every filter on keeps, in their order; a folder narrows to its own networks.
 * The text is a case-insensitive substring of the name, the namespace or, with
 * `inputs`, what the network carries (the "Physical network or subnets" cell), each
 * matched on its own.
 */
export const filterNetworkRows = (
    rows: OverviewNetworkRow[],
    filters: NetworksTableFilters,
    folder?: NetworkFolderRef | null,
    context: NetworkFolderContext = {},
    inputs?: NetworkInputs,
): OverviewNetworkRow[] => {
    const needle = filters.text.trim().toLowerCase();
    const named = (row: OverviewNetworkRow): boolean => needle === '' || [
        row.record.name,
        row.record.namespace ?? '',
        row.record.namespace ? `${row.record.namespace}/${row.record.name}` : '',
        inputs ? networkCarries(row, inputs) : '',
    ].some((value) => value.toLowerCase().includes(needle));
    return rows.filter((row) => (
        (filters.kind === ANY || row.record.kind === filters.kind)
        && (filters.role === ANY || (row.record.role || NO_ROLE) === filters.role)
        && (filters.topology === ANY || row.record.topology === filters.topology)
        && hasFindings(row, filters.findings)
        && (!folder || inNetworkFolder(folder, treeNetworkOf(row), context))
        && named(row)
    ));
};

/**
 * What the folder filter's label says: "Type: Secondary · Localnet", or for a label
 * folder the key, "example.com/team: payments". A folder no network is in, or of a
 * dimension the tree does not have (or that this viewer cannot make: a label folder
 * with no key set), is named as the URL spells it, so the user can see what is being
 * asked for and remove it.
 */
export const folderFilterLabel = (
    folder: NetworkFolderRef,
    rows: OverviewNetworkRow[],
    context: NetworkFolderContext = {},
): string => {
    const found = findNetworkFolder(folder, rows.map((row) => treeNetworkOf(row)), context);
    const known = isNetworkDimension(folder.dimension) ? NETWORK_DIMENSIONS[folder.dimension] : undefined;
    const dimension = (known && (known.filterLabel ? known.filterLabel(context) : known.label)) ?? folder.dimension;
    return `${dimension}: ${found ? found.folder.label : folder.value}`;
};
