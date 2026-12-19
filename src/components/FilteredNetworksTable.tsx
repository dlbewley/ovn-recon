import * as React from 'react';
import {
    Button,
    EmptyState,
    EmptyStateActions,
    EmptyStateBody,
    EmptyStateFooter,
    FormSelect,
    FormSelectOption,
    Label,
    Toolbar,
    ToolbarContent,
    ToolbarGroup,
    ToolbarItem,
} from '@patternfly/react-core';
import { SearchIcon } from '@patternfly/react-icons';

import type { NetworkFolderRef } from '../routes';
import type { NetworkInputs } from './networkPageModel';
import {
    ANY,
    anyFilterOn,
    FilterOption,
    filterNetworkRows,
    filterOptionsOf,
    folderFilterLabel,
    NetworksTableFilters,
    NO_FILTERS,
} from './networksTableFilterModel';
import NetworksTable from './NetworksTable';
import type { OverviewNetworkRow } from './overviewModel';

/**
 * The Networks tab's table with its filters (ovn-recon-4uo.6): selects for kind, role
 * and topology, kept here (they last while the tab is open), and the tree folder the
 * URL names, drawn as a label whose close button removes it (`onClearFolder`, which
 * goes to the plain Networks tab). When the filters leave nothing, an empty state
 * offers to clear them all. The rows' findings are the shell's, read and never
 * evaluated again.
 */

export interface FilteredNetworksTableProps {
    rows: OverviewNetworkRow[];
    loaded: boolean;
    inputs?: NetworkInputs;
    /** The tree folder the URL narrows the table to, if any. */
    folder?: NetworkFolderRef | null;
    /** Remove the folder filter. */
    onClearFolder?: () => void;
    /**
     * The label key the viewer groups networks by (ovn-recon-4uo.4), from their tree
     * preferences: what a `label:<value>` folder is read with.
     */
    labelKey?: string;
    /** Which network kinds could not be read, as NetworksTable says it (ovn-recon-apq). */
    unread?: string;
}

const FilterSelect: React.FC<{
    id: string;
    label: string;
    anyLabel: string;
    value: string;
    options: FilterOption[];
    onChange: (value: string) => void;
}> = ({ id, label, anyLabel, value, options, onChange }) => (
    <ToolbarItem>
        <FormSelect
            id={id}
            aria-label={label}
            value={value}
            onChange={(_event, next) => onChange(next)}
            style={{ minWidth: '9rem' }}
        >
            <FormSelectOption value={ANY} label={anyLabel} />
            {options.map((option) => <FormSelectOption key={option.value} value={option.value} label={option.label} />)}
        </FormSelect>
    </ToolbarItem>
);

const FilteredNetworksTable: React.FC<FilteredNetworksTableProps> = ({
    rows, loaded, inputs, folder, onClearFolder, labelKey, unread,
}) => {
    const [filters, setFilters] = React.useState<NetworksTableFilters>(NO_FILTERS);
    const options = React.useMemo(() => filterOptionsOf(rows), [rows]);
    const shown = React.useMemo(
        () => filterNetworkRows(rows, filters, folder, { labelKey }),
        [rows, filters, folder, labelKey],
    );
    const folderLabel = React.useMemo(
        () => (folder ? folderFilterLabel(folder, rows, { labelKey }) : undefined),
        [folder, rows, labelKey],
    );
    const filtering = anyFilterOn(filters) || Boolean(folder);
    const set = (key: keyof NetworksTableFilters) => (value: string) => setFilters((current) => ({ ...current, [key]: value }));
    const clearAll = () => {
        setFilters(NO_FILTERS);
        if (folder) onClearFolder?.();
    };

    return (
        <>
            {/* Room between the tab's description and the filters, which otherwise touch. */}
            <Toolbar
                inset={{ default: 'insetNone' }}
                data-testid="networks-toolbar"
                style={{ marginBlockStart: 'var(--pf-t--global--spacer--md)' }}
            >
                <ToolbarContent>
                    <ToolbarGroup variant="filter-group">
                        <FilterSelect
                            id="networks-filter-kind"
                            label="Filter by kind"
                            anyLabel="All kinds"
                            value={filters.kind}
                            options={options.kind}
                            onChange={set('kind')}
                        />
                        <FilterSelect
                            id="networks-filter-role"
                            label="Filter by role"
                            anyLabel="All roles"
                            value={filters.role}
                            options={options.role}
                            onChange={set('role')}
                        />
                        <FilterSelect
                            id="networks-filter-topology"
                            label="Filter by topology"
                            anyLabel="All topologies"
                            value={filters.topology}
                            options={options.topology}
                            onChange={set('topology')}
                        />
                    </ToolbarGroup>
                    {folder && folderLabel && (
                        <ToolbarItem alignSelf="center">
                            <Label
                                color="blue"
                                onClose={onClearFolder}
                                closeBtnAriaLabel={`Remove the folder filter ${folderLabel}`}
                                data-testid="networks-folder-filter"
                            >
                                {folderLabel}
                            </Label>
                        </ToolbarItem>
                    )}
                    {filtering && (
                        <ToolbarItem>
                            <Button variant="link" isInline onClick={clearAll} data-testid="networks-clear-filters">
                                Clear filters
                            </Button>
                        </ToolbarItem>
                    )}
                    {filtering && loaded && (
                        <ToolbarItem align={{ default: 'alignEnd' }} alignSelf="center" data-testid="networks-filter-count">
                            {`${shown.length} of ${rows.length} networks`}
                        </ToolbarItem>
                    )}
                </ToolbarContent>
            </Toolbar>
            {loaded && filtering && shown.length === 0 && !unread ? (
                <EmptyState
                    titleText="No networks match the filters"
                    headingLevel="h3"
                    icon={SearchIcon}
                    variant="sm"
                    data-testid="networks-filter-empty"
                >
                    <EmptyStateBody>
                        {folder && !anyFilterOn(filters)
                            ? `No network is in the folder ${folderLabel}.`
                            : 'No network has every value chosen.'}
                    </EmptyStateBody>
                    <EmptyStateFooter>
                        <EmptyStateActions>
                            <Button variant="link" onClick={clearAll} data-testid="networks-empty-clear-filters">
                                Clear filters
                            </Button>
                        </EmptyStateActions>
                    </EmptyStateFooter>
                </EmptyState>
            ) : (
                <NetworksTable rows={shown} loaded={loaded} inputs={inputs} unread={unread} />
            )}
        </>
    );
};

export default FilteredNetworksTable;
