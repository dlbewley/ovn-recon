import * as React from 'react';
import { Link } from 'react-router';
import { Label } from '@patternfly/react-core';
import { Table, Tbody, Td, Th, Thead, ThProps, Tr } from '@patternfly/react-table';

import { describeCounts, SeverityCountsInline } from '../insights/ui/FindingsViews';
import { NetworkInputs, networkSummaryFacts } from './networkPageModel';
import { NETWORK_KIND_COLOR, NETWORK_KIND_TITLE } from './networkScopeModel';
import {
    FIRST_DIRECTION,
    NetworkSort,
    NetworkSortKey,
    networkRowLabel,
    nextNetworkSort,
    sortNetworkRows,
} from './networksTableSortModel';
import { NETWORK_KIND_LABEL, OverviewNetworkRow } from './overviewModel';

const CARRIES_COLUMN = 'Physical network or subnets';

interface NetworkColumn {
    title: string;
    key: NetworkSortKey;
    /**
     * Kind, topology and role have no sort button: the filters above the table narrow
     * by them, and three more buttons made the table wider than the scope at 1440 px.
     */
    sortable: boolean;
}

const NETWORK_COLUMNS: NetworkColumn[] = [
    { title: 'Name', key: 'name', sortable: true },
    { title: 'Kind', key: 'kind', sortable: false },
    { title: 'Topology', key: 'topology', sortable: false },
    { title: 'Role', key: 'role', sortable: false },
    { title: 'Nodes wired', key: 'wired', sortable: true },
    { title: 'Findings', key: 'findings', sortable: true },
];
const CARRIES: NetworkColumn = { title: CARRIES_COLUMN, key: 'carries', sortable: true };

/** What the network carries, as the networks page listed it: its physical network, bridge or subnets. */
const carries = (row: OverviewNetworkRow, inputs: NetworkInputs): string => {
    const value = row.record.physicalNetworkName ?? row.record.bridge
        ?? networkSummaryFacts(row.record, inputs).find((fact) => fact.label === 'Subnets')?.value;
    return typeof value === 'string' ? value : '';
};

const isPrimary = (role: string): boolean => role.toLowerCase() === 'primary';

const networkLabel = networkRowLabel;

/**
 * A sortable header costs 44 px beside its title in PatternFly, which pushed the table past the scope's width at 1440 px with the tree open. The sort icon
 * sits closer to its title here, and a short title sets its column's width.
 */
const SORT_SPACING = {
    '--pf-v6-c-table__sort-indicator--MarginInlineStart': 'var(--pf-t--global--spacer--xs)',
    '--pf-v6-c-table__sort--MinWidth': '0',
} as React.CSSProperties;

const NO_BREAK: React.CSSProperties = { whiteSpace: 'nowrap' };

const networkTestId = (row: OverviewNetworkRow): string =>
    [row.record.kind, row.record.namespace, row.record.name].filter(Boolean).join('-');

export interface NetworksTableProps {
    /** The rows to draw, in order. A host that caps the list hands over the capped rows. */
    rows: OverviewNetworkRow[];
    /** The CUDN, UDN and NAD watches have each settled: loaded, or failed. */
    loaded: boolean;
    /**
     * Add the "Physical network or subnets" column, read from these: the full list
     * on the explorer's Networks tab (ovn-recon-gbr.4) keeps what the networks page
     * showed.
     */
    inputs?: NetworkInputs;
    /** Which network kinds could not be listed, as a sentence: the rows are then not every network. */
    unread?: string;
}

/**
 * The networks table (ovn-recon-nfs.6): CUDN, UDN and NAD-only networks with the
 * nodes each is wired on and what was found about it, each row opening its network
 * page. Lifted out of the overview (ovn-recon-gbr.3) so a host other than the
 * overview page can draw it.
 */
const NetworksTable: React.FC<NetworksTableProps> = ({ rows: unsorted, loaded, inputs, unread }) => {
    const columns = inputs
        ? [...NETWORK_COLUMNS.slice(0, 4), CARRIES, ...NETWORK_COLUMNS.slice(4)]
        : NETWORK_COLUMNS;
    // Unsorted is the order handed over (findings first); a header's third click returns to it.
    const [sort, setSort] = React.useState<NetworkSort | null>(null);
    const rows = React.useMemo(
        () => sortNetworkRows(unsorted, sort, inputs ? (row) => carries(row, inputs) : undefined),
        [unsorted, sort, inputs],
    );
    const sortParams = (column: NetworkColumn, index: number): ThProps['sort'] => (!column.sortable ? undefined : {
        columnIndex: index,
        sortBy: {
            ...(sort ? { index: columns.findIndex((candidate) => candidate.key === sort.key), direction: sort.direction } : {}),
            defaultDirection: FIRST_DIRECTION[column.key],
        },
        onSort: () => setSort((current) => nextNetworkSort(current, column.key)),
    });
    return (
        <Table aria-label="Networks" variant="compact" style={SORT_SPACING}>
            <Thead>
                {/* nowrap: a compact table otherwise cuts "Nodes wired" short with room to spare. */}
                <Tr>
                    {columns.map((column, index) => (
                        <Th
                            key={column.key}
                            // The long title may wrap onto a second line, no further.
                            modifier={column.key === 'carries' ? 'wrap' : 'nowrap'}
                            {...(column.key === 'carries' ? { style: { minWidth: '10rem' } } : {})}
                            sort={sortParams(column, index)}
                        >
                            {column.title}
                        </Th>
                    ))}
                </Tr>
            </Thead>
            <Tbody>
                {loaded && rows.map((row) => (
                    <Tr key={row.key} data-testid={`overview-network-${networkTestId(row)}`}>
                        <Td dataLabel="Name">
                            {/* A name that must wrap breaks after its namespace, never inside either part. */}
                            <Link to={row.path}>
                                {row.record.namespace && <span style={NO_BREAK}>{`${row.record.namespace}/`}</span>}
                                {row.record.namespace && <wbr />}
                                <span style={NO_BREAK}>{row.record.name}</span>
                            </Link>
                            {row.notCreated && (
                                <Label
                                    isCompact
                                    status="danger"
                                    style={{ marginInlineStart: 'var(--pf-t--global--spacer--sm)' }}
                                    data-testid="overview-network-not-created"
                                >
                                    Not created
                                </Label>
                            )}
                        </Td>
                        {/* Kind and role as pills, so each column scans by colour; topology stays text. */}
                        <Td dataLabel="Kind">
                            <Label isCompact color={NETWORK_KIND_COLOR[row.record.kind]} title={NETWORK_KIND_TITLE[row.record.kind]}>
                                {NETWORK_KIND_LABEL[row.record.kind]}
                            </Label>
                        </Td>
                        <Td dataLabel="Topology">{row.record.topology}</Td>
                        <Td dataLabel="Role">
                            {row.record.role && (
                                // Primary filled, Secondary outlined: the few primary networks stand out.
                                <Label
                                    isCompact
                                    color={isPrimary(row.record.role) ? 'purple' : 'grey'}
                                    variant={isPrimary(row.record.role) ? 'filled' : 'outline'}
                                >
                                    {row.record.role}
                                </Label>
                            )}
                        </Td>
                        {inputs && <Td dataLabel={CARRIES_COLUMN}>{carries(row, inputs)}</Td>}
                        <Td dataLabel="Nodes wired">
                            {row.wired ? `${row.wired.wired} of ${row.wired.total}` : '-'}
                        </Td>
                        <Td dataLabel="Findings" data-testid={`overview-network-findings-${networkTestId(row)}`}>
                            {row.findings.total > 0 && (
                                <Link to={row.path} aria-label={`${describeCounts(row.findings)} on ${networkLabel(row)}`}>
                                    <SeverityCountsInline counts={row.findings} />
                                </Link>
                            )}
                        </Td>
                    </Tr>
                ))}
                {!loaded && <Tr><Td colSpan={columns.length}>Loading...</Td></Tr>}
                {loaded && unread && (
                    <Tr><Td colSpan={columns.length} data-testid="networks-unread">{unread}</Td></Tr>
                )}
                {loaded && !unread && rows.length === 0 && (
                    <Tr><Td colSpan={columns.length}>No networks found.</Td></Tr>
                )}
            </Tbody>
        </Table>
    );
};

export default NetworksTable;
