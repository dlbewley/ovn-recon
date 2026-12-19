import * as React from 'react';
import { Link, useLocation, useNavigate } from 'react-router';
import { Flex, FlexItem, Label, PageSection, Spinner, Title } from '@patternfly/react-core';
import { DocumentTitle } from '@openshift-console/dynamic-plugin-sdk';

import FindingsPanel from '../insights/ui/FindingsPanel';
import {
    ClusterTab,
    clusterFindingsPath,
    clusterLogicalPath,
    clusterNetworkConfigPath,
    networksPath,
    networksTabPath,
    parseNetworksTabQuery,
    overviewPath,
    searchPath,
} from '../routes';
import { NetworksTableFilters, NO_FILTERS } from './networksTableFilterModel';
import { unreadNetworksText, unreadNodeStatesText } from './listReads';
import { ClusterSearchResultsPanel, ClusterSearchState } from './ClusterSearch';
import NetworkConfigPanel from './NetworkConfigPanel';
import FilteredNetworksTable from './FilteredNetworksTable';
import NodesTable from './NodesTable';
import ScopeTabs, { ScopeTab } from './ScopeTabs';
import { ExplorerData, statedFindingCount } from './useExplorerData';

/**
 * The Cluster scope of the explorer (ovn-recon-gbr.4), its landing selection: a
 * header, tabs that are links, and one body per tab. Everything is drawn from the
 * shell's data (`useExplorerData`); only the logical topology, which reads the
 * collector itself, is loaded when its tab is opened.
 */

const ClusterLogicalTopologyBody = React.lazy(() => import('./ClusterLogicalTopologyDetails')
    .then((module) => ({ default: module.ClusterLogicalTopologyBody })));

const subtle: React.CSSProperties = { color: 'var(--pf-t--global--text--color--subtle)' };

const plural = (count: number, noun: string): string => `${count} ${noun}${count === 1 ? '' : 's'}`;

export interface ClusterScopeHeaderProps {
    tab: ClusterTab;
    data: ExplorerData;
    /** The open search, if any: the Search results tab shows while there is one, and links to it. */
    query?: string;
}

/**
 * The scope's header and its tabs (`ScopeTabs`, links to their own URLs). The
 * Search results tab is there while a search is open, on any tab, until it is cleared; the Logical topology
 * tab only while the collector is on (or its URL is open).
 */
export const ClusterScopeHeader: React.FC<ClusterScopeHeaderProps> = ({ tab, data, query }) => {
    const tabs: ScopeTab[] = [
        { key: 'nodes', title: 'Nodes', path: overviewPath(), count: data.nodesRead.known ? data.summaries.length : undefined },
        { key: 'networks', title: 'Networks', path: networksPath(), count: data.networksRead.known ? data.networkRows.length : undefined },
        // After Networks, ahead of Findings, while the collector is on (or its URL is open).
        ...(data.showLogical || tab === 'logical'
            ? [{ key: 'logical', title: 'Logical topology', path: clusterLogicalPath() }]
            : []),
        { key: 'findings', title: 'Findings', path: clusterFindingsPath(), count: statedFindingCount(data, data.findings.length) },
        { key: 'config', title: 'Network config', path: clusterNetworkConfigPath() },
    ];
    // Open until the search is cleared, so a followed result can come back to it (ovn-recon-gbr.8).
    if (tab === 'search' || query) tabs.push({ key: 'search', title: 'Search results', path: searchPath(query ?? '') });

    return (
        <PageSection padding={{ default: 'noPadding' }} style={{ paddingInline: 'var(--pf-t--global--spacer--lg)', paddingBlockStart: 'var(--pf-t--global--spacer--md)' }}>
            <Flex alignItems={{ default: 'alignItemsBaseline' }} spaceItems={{ default: 'spaceItemsMd' }}>
                <FlexItem><Title headingLevel="h2" size="xl">Cluster</Title></FlexItem>
                <FlexItem>
                    <span style={subtle}>
                        Physical and logical network topology
                        {data.nodesRead.known && ` across ${plural(data.summaries.length, 'node')}`}
                    </span>
                </FlexItem>
            </Flex>
            {data.networkConfigModel.summary.length > 0 && (
                // The cluster network configuration in one line; each chip opens its setting on the Network config tab.
                <Flex
                    spaceItems={{ default: 'spaceItemsSm' }}
                    style={{ marginBlockStart: 'var(--pf-t--global--spacer--sm)' }}
                    data-testid="cluster-network-summary"
                >
                    {data.networkConfigModel.summary.map((chip) => (
                        <FlexItem key={chip.id}>
                            <Link to={clusterNetworkConfigPath(chip.rowId)} data-testid={`cluster-network-summary-${chip.id}`}>
                                <Label isCompact variant="outline">{chip.label}: {chip.value}</Label>
                            </Link>
                        </FlexItem>
                    ))}
                </Flex>
            )}
            <ScopeTabs tabs={tabs} active={tab} aria-label="Cluster views" testIdPrefix="cluster-tab" />
        </PageSection>
    );
};

const TabBody: React.FC<{ title: string; children: React.ReactNode }> = ({ title, children }) => (
    <>
        <DocumentTitle>{title}</DocumentTitle>
        <PageSection isFilled>{children}</PageSection>
    </>
);

/** Nodes: the table, and the landing view. */
export const ClusterNodesTab: React.FC<{ data: ExplorerData }> = ({ data }) => (
    <TabBody title="OVN Recon">
        <NodesTable
            summaries={data.summaries}
            roles={data.roles}
            findingCounts={data.findingCounts}
            loaded={data.nodeNetworkStatesLoaded && data.collector.gateLoaded}
            error={data.nodeNetworkStatesError}
            showLogical={data.showLogical}
        />
    </TabBody>
);

/**
 * Networks: every network, findings first, with what the networks page listed, and
 * filters (ovn-recon-4uo.6). A tree folder on the URL (`?folder=`) narrows it to that
 * folder's networks; removing the filter goes to the plain tab. A label folder
 * (`?folder=label:<value>`, ovn-recon-4uo.4) is read with the viewer's own label key,
 * `labelKey`, from the shell's tree preferences: the URL does not carry the key, so it
 * means the same only to a viewer grouping by the same key.
 */
export const ClusterNetworksTab: React.FC<{ data: ExplorerData; labelKey?: string }> = ({ data, labelKey }) => {
    const location = useLocation();
    const navigate = useNavigate();
    // The folder and every filter live in the URL (ovn-recon-4uo): a reload, the back
    // button and a shared link keep them. A change replaces the history entry, so
    // typing in the filter does not leave an entry per letter.
    const query = React.useMemo(() => parseNetworksTabQuery(location.search), [location.search]);
    const folder = query.folder ?? undefined;
    const filters = React.useMemo<NetworksTableFilters>(() => ({
        kind: query.kind ?? NO_FILTERS.kind,
        role: query.role ?? NO_FILTERS.role,
        topology: query.topology ?? NO_FILTERS.topology,
        text: query.text ?? NO_FILTERS.text,
        findings: query.findings ?? NO_FILTERS.findings,
    }), [query]);
    return (
        <TabBody title="OVN Recon - Networks">
            <p style={subtle}>
                Every ClusterUserDefinedNetwork, UserDefinedNetwork, and NetworkAttachmentDefinition that neither of
                them generated.
            </p>
            <FilteredNetworksTable
                rows={data.networkRows}
                loaded={data.networksLoaded}
                inputs={data.networkInputs}
                folder={folder}
                filters={filters}
                onFiltersChange={(next) => navigate(networksTabPath({ folder, ...next }), { replace: true })}
                onClearFolder={() => navigate(networksTabPath({ ...filters }))}
                onClearAll={() => navigate(networksTabPath())}
                labelKey={labelKey}
                unread={unreadNetworksText(data.reads)}
            />
        </TabBody>
    );
};

/**
 * Findings: every finding grouped by rule, each linked to its subject, as the
 * overview's findings card listed them once opened (ovn-recon-gbr.7). A node's own are
 * on its Findings tab; a network's on its page.
 */
export const ClusterFindingsTab: React.FC<{ data: ExplorerData }> = ({ data }) => (
    <TabBody title="OVN Recon - Findings">
        <FindingsPanel
            idPrefix="cluster"
            findings={data.findings}
            allFindings={data.allFindings}
            hideInfo={data.hideInfo}
            onHideInfoChange={data.setHideInfo}
            nodeNames={data.nodeNames}
            loaded={data.nodeNetworkStatesSettled}
            unavailable={[
                data.nodeNetworkStatesError && `${unreadNodeStatesText(data.reads)}, so node findings are unknown.`,
                data.unreadFindingInputs,
            ].filter(Boolean).join(' ') || undefined}
        />
    </TabBody>
);

/**
 * Network config: the Cluster Network Operator's settings, what is set and what is left
 * to the platform default, and the operator's conditions (ovn-recon-n7r.1). Read-only.
 */
export const ClusterNetworkConfigTab: React.FC<{ data: ExplorerData }> = ({ data }) => (
    <TabBody title="OVN Recon - Network config">
        <NetworkConfigPanel model={data.networkConfigModel} findings={data.findings} />
    </TabBody>
);

/** Logical topology: the cluster ladder, behind the collector gate as its page was. */
export const ClusterLogicalTab: React.FC = () => (
    <>
        <DocumentTitle>OVN Recon - Cluster Logical Topology</DocumentTitle>
        <React.Suspense fallback={<PageSection><Spinner size="lg" aria-label="Loading the logical topology" /></PageSection>}>
            {/* Its "Filter by host" select stays: it narrows this view, which the tree does not. */}
            <ClusterLogicalTopologyBody />
        </React.Suspense>
    </>
);

/** Search results: temporary, until search gets its own place (ovn-recon-gbr.8). */
export const ClusterSearchTab: React.FC<{ search: ClusterSearchState }> = ({ search }) => (
    <TabBody title={search.submitted ? `OVN Recon - Search: ${search.submitted}` : 'OVN Recon - Search'}>
        <ClusterSearchResultsPanel search={search} />
    </TabBody>
);
