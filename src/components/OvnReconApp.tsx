import * as React from 'react';
import { Link, Navigate, Route, Routes, useLocation, useNavigate } from 'react-router';
import {
    Button,
    Drawer,
    DrawerContext,
    DrawerPanelBody,
    DrawerPanelContent,
    EmptyState,
    EmptyStateBody,
    Flex,
    FlexItem,
    PageSection,
    Spinner,
    Title,
} from '@patternfly/react-core';
import { AngleDoubleLeftIcon, AngleDoubleRightIcon } from '@patternfly/react-icons';
import { DocumentTitle } from '@openshift-console/dynamic-plugin-sdk';

import {
    ExplorerView,
    networkPath,
    networksFolderPath,
    nodePhysicalPath,
    overviewPath,
    searchPath,
    HIDDEN_SHELL_ROUTES,
    SHELL_ROUTES,
    viewForLocation,
} from '../routes';
import { ClusterSearchInput, ClusterSearchRoute, useClusterSearch } from './ClusterSearch';
import { searchMarksOf } from './clusterSearchModel';
import {
    ClusterFindingsTab,
    ClusterLogicalTab,
    ClusterNetworkConfigTab,
    ClusterNetworksTab,
    ClusterNodesTab,
    ClusterScopeHeader,
    ClusterSearchTab,
} from './ClusterScope';
import CollectorStatus from './CollectorStatus';
import ExplorerTree from './ExplorerTree';
import NnsPlaygroundTree, { PlaygroundTreeState } from './NnsPlaygroundTree';
import { NetworkScopeBody, NetworkScopeHeader } from './NetworkScope';
import { NodeScopeBody, NodeScopeHeader } from './NodeScope';
import { treeNetworkOf } from './networksTableFilterModel';
import {
    ExplorerTreeItem,
    ExplorerTreeNetwork,
    ExplorerTreeNode,
    NETWORKS_GROUP_ID,
    NODES_GROUP_ID,
    effectiveNetworkGroupBy,
    selectedItemId,
} from './explorerTreeModel';
import {
    clampTreeWidth,
    NARROW_SHELL_WIDTH,
    readOpenGroups,
    TREE_DEFAULT_SIZE,
    TREE_MAX_SIZE,
    TREE_MIN_SIZE,
    writeOpenGroups,
} from './treePreferencesModel';
import { ExplorerData, useExplorerData } from './useExplorerData';
import { useTreePreferences } from './useTreePreferences';

/**
 * The OVN Recon explorer (ovn-recon-gbr.4): the one page the plugin registers. The
 * console mounts it at `/ovn-recon/*` (one non-exact `console.page/route`) and keeps
 * it mounted while the path beneath changes, so the tree, its filter and the cluster
 * watches outlive every hop inside OVN Recon. It is mounted afresh after a trip to
 * another console page, and twice on a cold page load (the console replaces its
 * whole frame once at startup), so nothing here is one-shot work on mount.
 *
 * Top to bottom: a title row (the page title, the collector's status and the cluster
 * search box), then an inline PatternFly Drawer whose resizable start panel holds the
 * tree and whose content is the selected scope. A round button on the divider
 * collapses the tree to a rail. The Cluster scope (Nodes, Networks, Findings, Logical
 * topology, Search results) is drawn here, and so are the node scope (`NodeScope`,
 * ovn-recon-gbr.5: Physical topology, Logical topology, Routes, Findings, and the
 * construct page) and the network scope (`NetworkScope`, ovn-recon-gbr.6: a header
 * over the network page's body). Findings (ovn-recon-gbr.7) are evaluated once in
 * `useExplorerData` and feed the tree's badges and the Findings tabs alike.
 *
 * The URL holds the selection and the tab (`viewForLocation`). The tree's width and
 * whether it is collapsed are kept per user in the console's user settings, and which
 * groups are open per browser tab (ovn-recon-gbr.9, `treePreferencesModel.ts`). On a
 * shell too narrow for tree, graph and drawer the tree starts collapsed.
 *
 * Keyboard: the collapse button, then the divider (arrow keys resize it, and the new
 * width is kept), then the tree's filter, switches and items, then the scope. Focus
 * moves to the button that undoes a collapse or an expand.
 */

export { TREE_DEFAULT_SIZE, TREE_MAX_SIZE, TREE_MIN_SIZE };
export const TREE_PANEL_ID = 'ovn-recon-explorer-tree';
const RAIL_SIZE = '48px';
/** How far one arrow key moves the divider: PatternFly's 5 px takes 48 presses to cross the range. */
const RESIZE_STEP = 16;
/** Keyboard resizing writes the width once the keys have rested this long, not per press. */
const KEY_RESIZE_SAVE_MS = 400;
const RESIZE_KEYS = new Set(['ArrowLeft', 'ArrowRight', 'ArrowUp', 'ArrowDown']);
/** Half the round collapse button, so it sits astride the divider. */
const TOGGLE_HALF = 14;
/** Where the divider is drawn: the middle of the panel's splitter, from the container's start. */
const dividerOffset = (container: HTMLElement, panel: HTMLElement): number | null => {
    const splitter = panel.querySelector<HTMLElement>('[role="separator"]');
    const box = (splitter ?? panel).getBoundingClientRect();
    if (box.width === 0) return null;
    const edge = splitter ? box.left + box.width / 2 : box.right;
    return edge - container.getBoundingClientRect().left;
};

/**
 * The NodeNetworkState playground (ovn-recon-jdc.3), hidden: served at a path nothing
 * links to, and loaded only when that path is opened.
 */
const NnsPlayground = React.lazy(() => import('./NnsPlayground'));

// --- Small parts --------------------------------------------------------------------

const Loading: React.FC = () => (
    <PageSection>
        <Spinner size="lg" aria-label="Loading" />
    </PageSection>
);

const NotFound: React.FC = () => {
    const location = useLocation();
    return (
        <PageSection>
            <DocumentTitle>OVN Recon - Page not found</DocumentTitle>
            <EmptyState titleText="Page not found" headingLevel="h2" data-testid="explorer-not-found">
                <EmptyStateBody>
                    OVN Recon has no page at <code>{location.pathname}</code>.{' '}
                    <Link to={overviewPath()}>Go to the cluster</Link>.
                </EmptyStateBody>
            </EmptyState>
        </PageSection>
    );
};

/** `/ovn-recon` and `/ovn-recon/node-network-state`: the Nodes tab, or an old `?q=` search link. */
const ClusterIndex: React.FC<{ view: ExplorerView | null; data: ExplorerData }> = ({ view, data }) => {
    if (view?.scope === 'cluster' && view.tab === 'search') {
        return <Navigate to={searchPath(view.params.q ?? '')} replace />;
    }
    return <ClusterNodesTab data={data} />;
};

/**
 * PatternFly's DrawerContent, with the panel first in the document. Its own puts the
 * panel after the content and moves a start panel to the left with CSS `order`, so
 * keyboard focus and a screen reader reached the tree only after the whole scope.
 * Here the DOM order is the visual one: title row, collapse button, divider, tree,
 * scope. The content keeps the context's ref, which the panel measures to resize.
 */
const TreeFirstDrawerContent: React.FC<{ panelContent: React.ReactNode; children: React.ReactNode }> = ({
    panelContent,
    children,
}) => {
    const { drawerContentRef } = React.useContext(DrawerContext);
    return (
        <div className="pf-v6-c-drawer__main">
            {panelContent}
            {/* minWidth 0: a wide table scrolls inside the content, never shifting the tree out of view. */}
            <div className="pf-v6-c-drawer__content" ref={drawerContentRef as React.RefObject<HTMLDivElement>} style={{ minWidth: 0 }}>
                {children}
            </div>
        </div>
    );
};

/** Where the tree's divider is, followed while it is dragged; the fallback until it is measured. */
const useDividerOffset = (
    container: React.RefObject<HTMLDivElement>,
    active: boolean,
    fallback: string,
): number => {
    const [width, setWidth] = React.useState<number>(() => parseInt(fallback, 10));
    React.useLayoutEffect(() => {
        if (!active) return undefined;
        const host = container.current;
        const panel = host?.querySelector<HTMLElement>(`#${TREE_PANEL_ID}`);
        if (!host || !panel) return undefined;
        const measure = () => {
            const offset = dividerOffset(host, panel);
            if (offset !== null) setWidth(offset);
        };
        measure();
        if (typeof ResizeObserver === 'undefined') return undefined;
        const observer = new ResizeObserver(measure);
        observer.observe(panel);
        return () => observer.disconnect();
    }, [container, active]);
    return width;
};

// --- The shell ----------------------------------------------------------------------

const OvnReconApp: React.FC = () => {
    const location = useLocation();
    const navigate = useNavigate();
    const view = React.useMemo(
        () => viewForLocation({ pathname: location.pathname, search: location.search }),
        [location.pathname, location.search],
    );
    const data = useExplorerData();
    const onSearchTab = view?.scope === 'cluster' && view.tab === 'search';

    // Search lives at its own path, never as `?q=` on whatever page is open (the
    // construct page reads `?q=` as its own filter). Once open it stays open while
    // the user follows a result elsewhere (ovn-recon-gbr.8): the Search results tab,
    // the box and the tree's marks keep it until the box is cleared. It is component
    // state, so a trip to another console page closes it; Back reopens it from its URL.
    const urlSearch = onSearchTab ? (view.params.q ?? '').trim() : null;
    const [openSearch, setOpenSearch] = React.useState(urlSearch ?? '');
    React.useEffect(() => {
        if (urlSearch !== null) setOpenSearch(urlSearch);
    }, [urlSearch]);
    const [matchesOnly, setMatchesOnly] = React.useState(false);
    const searchRoute = React.useMemo<ClusterSearchRoute>(() => ({
        submitted: urlSearch ?? openSearch,
        go: (text: string) => {
            if (text !== '') {
                navigate(searchPath(text));
                return;
            }
            setOpenSearch('');
            setMatchesOnly(false);
            if (onSearchTab) navigate(overviewPath());
        },
    }), [urlSearch, openSearch, onSearchTab, navigate]);
    const searchNetworks = React.useMemo(
        () => ({ cudns: data.cudns, udns: data.udns, nads: data.nads }),
        [data.cudns, data.udns, data.nads],
    );
    const search = useClusterSearch({
        nodeNetworkStates: data.nodeNetworkStates ?? undefined,
        nodes: data.nodes,
        networks: searchNetworks,
        stateLoaded: data.nodeNetworkStatesSettled,
        stateError: data.nodeNetworkStatesError,
        collectorEnabled: data.collector.enabled,
        gateLoaded: data.collector.gateLoaded,
        gateError: data.collector.gateError,
        route: searchRoute,
    });
    // The marks are the answer to the search that is open, never the last one's
    // while the next is under way.
    const marks = React.useMemo(() => {
        const current = search.results && search.query
            && search.results.query.kind === search.query.kind && search.results.query.value === search.query.value;
        return searchMarksOf(current ? search.results : null);
    }, [search.results, search.query]);

    // --- The tree's state: kept here so it outlives the tree being collapsed. Width
    // and collapse are the user's stored preference; this mount may override the
    // collapse (a narrow shell starts collapsed) until the user toggles it.
    const [preferences, setPreferences] = useTreePreferences();
    const [collapsedHere, setCollapsedHere] = React.useState<boolean | null>(null);
    const [narrow, setNarrow] = React.useState(false);
    const collapsed = collapsedHere ?? (narrow || preferences.collapsed);
    const treeSize = preferences.width;
    const [filter, setFilter] = React.useState('');
    const [openGroups, setOpenGroups] = React.useState<ReadonlySet<string>>(() => readOpenGroups([NODES_GROUP_ID]));
    React.useEffect(() => writeOpenGroups(openGroups), [openGroups]);
    // Groups whose "Show N more" was chosen: the Networks group's own list, or a folder.
    const [uncapped, setUncapped] = React.useState<ReadonlySet<string>>(() => new Set());
    const [findingsOnly, setFindingsOnly] = React.useState(false);
    // While the hidden playground is open it says what it was given, and the tree
    // lists that in place of the cluster (ovn-recon-jdc.4); null on every other page.
    const [pastedTree, setPastedTree] = React.useState<PlaygroundTreeState | null>(null);
    const clusterNodeNames = React.useMemo(
        () => new Set(data.summaries.map((summary) => summary.name)),
        [data.summaries],
    );

    // A group that holds the selection is open, and stays open once the selection moves.
    React.useEffect(() => {
        const group = view?.scope === 'node' ? NODES_GROUP_ID : view?.scope === 'network' ? NETWORKS_GROUP_ID : null;
        if (group) setOpenGroups((open) => (open.has(group) ? open : new Set([...open, group])));
    }, [view?.scope]);

    const toggleGroup = React.useCallback((groupId: string, open: boolean) => {
        setOpenGroups((current) => {
            if (current.has(groupId) === open) return current;
            const next = new Set(current);
            if (open) next.add(groupId);
            else next.delete(groupId);
            return next;
        });
    }, []);

    const treeNodes = React.useMemo<ExplorerTreeNode[]>(
        () => data.summaries.map((summary) => ({
            name: summary.name,
            role: data.roles.get(summary.name) ?? '',
            findings: data.findingCounts.get(summary.name),
            matches: marks.nodes.get(summary.name),
        })),
        [data.summaries, data.roles, data.findingCounts, marks],
    );
    // Badges are the tables' own counts (ovn-recon-gbr.7): one evaluation, in the shell.
    // What the tree's folders are made from (ovn-recon-4uo.1), read as the Networks
    // tab's folder filter reads it (`treeNetworkOf`, ovn-recon-4uo.6).
    const treeNetworks = React.useMemo<ExplorerTreeNetwork[]>(
        () => data.networkRows.map((row) => treeNetworkOf(row, marks.networks.get(row.key))),
        [data.networkRows, marks],
    );
    // A folder on the Networks tab's URL is the selection while the tree draws it (ovn-recon-4uo.6).
    const labelKey = preferences.networkLabelKey;
    const selectedId = selectedItemId(view, {
        groupBy: effectiveNetworkGroupBy(preferences.networkGroupBy, treeNetworks.length, { labelKey }),
        networks: treeNetworks,
        labelKey,
    });

    const selectItem = (item: ExplorerTreeItem) => {
        if (item.kind === 'more') {
            const group = item.moreOf ?? NETWORKS_GROUP_ID;
            setUncapped((current) => new Set([...current, group]));
        } else if (item.id !== selectedId) {
            // Selecting what is already selected stays on its tab.
            if (item.kind === 'cluster') navigate(overviewPath());
            else if (item.kind === 'node' && item.node) navigate(nodePhysicalPath(item.node));
            else if (item.kind === 'network' && item.network) navigate(networkPath(item.network));
            else if (item.kind === 'group' && item.folder) {
                // A folder is the Networks tab narrowed to it; it and Networks stay open after.
                toggleGroup(NETWORKS_GROUP_ID, true);
                toggleGroup(item.id, true);
                navigate(networksFolderPath(item.folder));
            }
        }
    };

    // --- Collapse and expand, moving focus to the button that undoes it.
    const container = React.useRef<HTMLDivElement>(null);
    const collapseButton = React.useRef<HTMLButtonElement>(null);
    const expandButton = React.useRef<HTMLButtonElement>(null);
    const toggled = React.useRef(false);
    React.useEffect(() => {
        if (!toggled.current) return;
        toggled.current = false;
        (collapsed ? expandButton : collapseButton).current?.focus();
    }, [collapsed]);
    const setTreeCollapsed = (value: boolean) => {
        toggled.current = true;
        setCollapsedHere(value);
        setPreferences({ collapsed: value });
    };
    // Measured once per mount, before the first paint: a narrow shell starts collapsed.
    // (jsdom measures nothing, so a width of 0 is no answer.)
    React.useLayoutEffect(() => {
        const width = container.current?.getBoundingClientRect().width ?? 0;
        if (width > 0 && width < NARROW_SHELL_WIDTH) setNarrow(true);
    }, []);

    const saveWidth = React.useCallback((width: number) => {
        const next = clampTreeWidth(width);
        if (next !== preferences.width) setPreferences({ width: next });
    }, [preferences.width, setPreferences]);
    // PatternFly reports a drag when it ends, but arrow keys on the divider only on
    // Enter or Escape; keep what the keys did once they rest.
    const keyResizeTimer = React.useRef<ReturnType<typeof setTimeout>>();
    React.useEffect(() => () => clearTimeout(keyResizeTimer.current), []);
    const onPanelKeyUp = (event: React.KeyboardEvent<HTMLDivElement>) => {
        const target = event.target as HTMLElement;
        if (!RESIZE_KEYS.has(event.key) || target.getAttribute('role') !== 'separator') return;
        const panelElement = event.currentTarget;
        clearTimeout(keyResizeTimer.current);
        keyResizeTimer.current = setTimeout(() => saveWidth(panelElement.getBoundingClientRect().width), KEY_RESIZE_SAVE_MS);
    };
    const dividerAt = useDividerOffset(container, !collapsed, treeSize);

    // The node routes all draw the node scope; the URL says which tab.
    const nodeBody = view?.scope === 'node' ? <NodeScopeBody view={view} data={data} /> : <NotFound />;
    const networkBody = view?.scope === 'network' ? <NetworkScopeBody view={view} data={data} /> : <NotFound />;

    const panel = collapsed ? (
        <DrawerPanelContent
            id={TREE_PANEL_ID}
            defaultSize={RAIL_SIZE}
            minSize={RAIL_SIZE}
            maxSize={RAIL_SIZE}
            data-testid="explorer-rail"
        >
            <Flex justifyContent={{ default: 'justifyContentCenter' }} style={{ paddingBlockStart: 'var(--pf-t--global--spacer--sm)' }}>
                <Button
                    ref={expandButton}
                    variant="plain"
                    aria-label="Expand the tree"
                    aria-expanded={false}
                    aria-controls={TREE_PANEL_ID}
                    icon={<AngleDoubleRightIcon />}
                    onClick={() => setTreeCollapsed(false)}
                    data-testid="explorer-tree-expand"
                />
            </Flex>
        </DrawerPanelContent>
    ) : (
        <DrawerPanelContent
            id={TREE_PANEL_ID}
            isResizable
            defaultSize={treeSize}
            minSize={TREE_MIN_SIZE}
            maxSize={TREE_MAX_SIZE}
            increment={RESIZE_STEP}
            resizeAriaLabel="Resize the tree"
            onResize={(_event, width) => {
                clearTimeout(keyResizeTimer.current);
                saveWidth(width);
            }}
            onKeyUp={onPanelKeyUp}
            data-testid="explorer-tree-panel"
        >
            <DrawerPanelBody>
                {pastedTree ? <NnsPlaygroundTree state={pastedTree} clusterNodes={clusterNodeNames} /> : (
                <ExplorerTree
                    nodes={treeNodes}
                    networks={treeNetworks}
                    nodesRead={data.nodesRead}
                    networksRead={data.networksRead}
                    selectedId={selectedId}
                    filter={filter}
                    onFilterChange={setFilter}
                    openGroups={openGroups}
                    onGroupToggle={toggleGroup}
                    uncapped={uncapped}
                    groupBy={preferences.networkGroupBy}
                    onGroupByChange={(networkGroupBy) => setPreferences({ networkGroupBy })}
                    labelKey={labelKey}
                    onLabelKeyChange={(networkLabelKey) => setPreferences({ networkLabelKey })}
                    findingsOnly={findingsOnly}
                    onFindingsOnlyChange={setFindingsOnly}
                    matchesOnly={matchesOnly}
                    onMatchesOnlyChange={setMatchesOnly}
                    onSelectItem={selectItem}
                />
                )}
            </DrawerPanelBody>
        </DrawerPanelContent>
    );

    return (
        <div data-testid="ovn-recon-explorer">
            <PageSection
                padding={{ default: 'noPadding' }}
                style={{ padding: 'var(--pf-t--global--spacer--md) var(--pf-t--global--spacer--lg)' }}
                data-testid="explorer-title-row"
            >
                <Flex
                    alignItems={{ default: 'alignItemsCenter' }}
                    spaceItems={{ default: 'spaceItemsLg' }}
                    rowGap={{ default: 'rowGapSm' }}
                >
                    <FlexItem><Title headingLevel="h1">OVN Recon</Title></FlexItem>
                    {/* The status may wrap within itself; the search box keeps its place on the line. */}
                    <FlexItem data-testid="explorer-collector-status" style={{ flex: '1 1 auto', minWidth: 0 }}>
                        <CollectorStatus collector={data.collector} />
                    </FlexItem>
                    <FlexItem style={{ flex: '0 1 22rem', minWidth: '14rem' }} data-testid="explorer-search">
                        <ClusterSearchInput search={search} placeholder="Find an IP, CIDR, MAC or name" />
                    </FlexItem>
                </Flex>
            </PageSection>

            <div ref={container} style={{ position: 'relative' }}>
                {!collapsed && (
                    <Button
                        ref={collapseButton}
                        variant="plain"
                        aria-label="Collapse the tree"
                        aria-expanded
                        aria-controls={TREE_PANEL_ID}
                        icon={<AngleDoubleLeftIcon />}
                        onClick={() => setTreeCollapsed(true)}
                        data-testid="explorer-tree-collapse"
                        style={{
                            position: 'absolute',
                            insetBlockStart: 'var(--pf-t--global--spacer--md)',
                            insetInlineStart: `${dividerAt - TOGGLE_HALF}px`,
                            zIndex: 'var(--pf-t--global--z-index--md)',
                            width: `${TOGGLE_HALF * 2}px`,
                            minWidth: `${TOGGLE_HALF * 2}px`,
                            height: `${TOGGLE_HALF * 2}px`,
                            padding: 0,
                            justifyContent: 'center',
                            borderRadius: '50%',
                            border: '1px solid var(--pf-t--global--border--color--default)',
                            backgroundColor: 'var(--pf-t--global--background--color--primary--default)',
                        }}
                    />
                )}
                <Drawer isExpanded isInline position="start">
                    <TreeFirstDrawerContent panelContent={panel}>
                        {view?.scope === 'cluster' && (
                            <ClusterScopeHeader tab={view.tab} data={data} query={searchRoute.submitted} />
                        )}
                        {view?.scope === 'node' && <NodeScopeHeader view={view} data={data} />}
                        {view?.scope === 'network' && <NetworkScopeHeader view={view} data={data} />}
                        <React.Suspense fallback={<Loading />}>
                            <Routes>
                                <Route index element={<ClusterIndex view={view} data={data} />} />
                                <Route path={SHELL_ROUTES.nodesAlias} element={<ClusterIndex view={view} data={data} />} />
                                <Route path={SHELL_ROUTES.networks} element={<ClusterNetworksTab data={data} labelKey={labelKey} />} />
                                <Route path={SHELL_ROUTES.findings} element={<ClusterFindingsTab data={data} />} />
                                <Route path={SHELL_ROUTES.networkConfig} element={<ClusterNetworkConfigTab data={data} />} />
                                <Route path={SHELL_ROUTES.clusterLogical} element={<ClusterLogicalTab />} />
                                <Route path={SHELL_ROUTES.search} element={<ClusterSearchTab search={search} />} />
                                <Route path={SHELL_ROUTES.nodePhysical} element={nodeBody} />
                                <Route path={SHELL_ROUTES.nodeRoutes} element={nodeBody} />
                                <Route path={SHELL_ROUTES.nodeFindings} element={nodeBody} />
                                <Route path={SHELL_ROUTES.nodeLogical} element={nodeBody} />
                                <Route path={SHELL_ROUTES.construct} element={nodeBody} />
                                <Route path={SHELL_ROUTES.cudn} element={networkBody} />
                                <Route path={SHELL_ROUTES.udn} element={networkBody} />
                                <Route path={SHELL_ROUTES.nad} element={networkBody} />
                                <Route path={HIDDEN_SHELL_ROUTES.playground} element={<NnsPlayground onTree={setPastedTree} />} />
                                <Route path="*" element={<NotFound />} />
                            </Routes>
                        </React.Suspense>
                    </TreeFirstDrawerContent>
                </Drawer>
            </div>
        </div>
    );
};

export default OvnReconApp;
