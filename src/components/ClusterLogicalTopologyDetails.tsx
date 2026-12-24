import * as React from 'react';
import { K8sResourceCommon, useK8sWatchResource } from '@openshift-console/dynamic-plugin-sdk';

import {
    PageSection,
    Title,
    EmptyState,
    EmptyStateBody,
    Card,
    CardTitle,
    CardBody,
    Drawer,
    DrawerContent,
    DrawerPanelContent,
    DrawerHead,
    DrawerActions,
    DrawerCloseButton,
    FormSelect,
    FormSelectOption,
    ToolbarItem,
    Alert,
    AlertGroup,
} from '@patternfly/react-core';

import { ClusterLogicalTopology } from '../types';
import { useOvnCollectorFeatureGate } from './useOvnCollectorFeatureGate';
import { CollectorFailure, describeCollectorFailure, fetchClusterTopology, rememberedClusterTopology } from './collectorApi';
import { assemblingTitle, CollectorFailureDetails, CollectorLoadingState } from './collectorViewStates';
import { mergeZones } from './logicalClusterModel';
import { aggregateId } from './logicalLadderLayout';
import ConstructDrawerBody, { LOGICAL_DRAWER_WIDTH } from './ConstructDrawerBody';
import { useLadderViewport } from './useLadderViewport';
import ViewToolbar from './ViewToolbar';
import { LogicalLegend } from './GraphLegend';
import LogicalLadderView, {
    LadderSearch,
    ladderSearchMatches,
    networkDisplayName,
    roleIcon,
    roleLabel,
} from './LogicalLadderView';
import SnapshotStatusLine, { summarizeOvnZones } from './SnapshotStatusLine';
import { useChassisNodeNames } from './useChassisNodeNames';
import { freshnessFromAge, oldestSnapshotAgeMs } from './snapshotFreshness';
import { constructSelectValue, findConstructBySelectValue } from './selectParam';
import { useSelectionDeepLink } from './useSelectParam';
import { detailHrefFor, detailZoneFor } from './constructDetailLinks';
import { nodeLogicalPath, nodePhysicalPath } from '../routes';

// Aggregate collection probes every zone, so refresh less eagerly than the
// per-node view.
const REFRESH_INTERVAL_MS = 60000;

export interface ClusterLogicalTopologyBodyProps {
    /**
     * What the host puts above the view, drawn once the collector gate has let the
     * view through. The routed page passes its document title, breadcrumb and
     * heading; a host with a header of its own passes nothing.
     */
    header?: React.ReactNode;
    /**
     * Leave the "Filter by host" select out of the toolbar, for a host that has its
     * own way to choose a node. The view then always merges every zone.
     */
    hideHostSelect?: boolean;
}

/**
 * The logical OVN topology merged across node zones: the ladder, its toolbar and its
 * drawer, and the states of the collector gate. Everything the routed page shows
 * below its own header. It reads and writes `?select=` on whatever page hosts it.
 */
export const ClusterLogicalTopologyBody: React.FC<ClusterLogicalTopologyBodyProps> = ({
    header,
    hideHostSelect = false,
}) => {
    const { enabled, loaded: gateLoaded, loadError: gateError } = useOvnCollectorFeatureGate();

    // The last aggregate this browser tab received paints first, and the refresh
    // replaces it (ovn-recon-nt4.4): a cold collector takes 10 to 18 seconds.
    const [topology, setTopology] = React.useState<ClusterLogicalTopology | null>(rememberedClusterTopology);
    const [isLoading, setIsLoading] = React.useState<boolean>(false);
    const [fetchError, setFetchError] = React.useState<CollectorFailure | null>(null);
    // How many node snapshots the first aggregate waits on, for the loading state.
    const [nodes] = useK8sWatchResource<K8sResourceCommon[]>({
        groupVersionKind: { version: 'v1', kind: 'Node' },
        isList: true,
    });
    const nodeCount = Array.isArray(nodes) ? nodes.length : 0;
    const [search, setSearch] = React.useState<string>('');
    const [hostFilter, setHostFilter] = React.useState<string>('all');
    const [networkFilter, setNetworkFilter] = React.useState<string>('all');
    const [selectedUuid, setSelectedUuid] = React.useState<string | null>(null);
    // Pan, zoom and reveal against the canvas left beside the inline drawer
    // (ovn-recon-dp7.7).
    const viewport = useLadderViewport({ selectedUuid, minZoom: 0.3 });
    const [expandedGroups, setExpandedGroups] = React.useState<ReadonlySet<string>>(new Set());

    const loadTopology = React.useCallback(async () => {
        if (!enabled) return;
        setIsLoading(true);
        setFetchError(null);
        try {
            const payload = await fetchClusterTopology();
            setTopology(payload);
        } catch (error) {
            // Keep the last-good topology rendered: a transient failure (a
            // collector pod handoff, a proxy blip) must not blank the view.
            const failure = describeCollectorFailure(error);
            if (failure.denied) setTopology(null);
            setFetchError(failure);
        } finally {
            setIsLoading(false);
        }
    }, [enabled]);

    React.useEffect(() => {
        if (!enabled) return;
        loadTopology();
        const timer = window.setInterval(() => {
            loadTopology();
        }, REFRESH_INTERVAL_MS);
        return () => {
            window.clearInterval(timer);
        };
    }, [enabled, loadTopology]);

    const hosts = React.useMemo(
        () =>
            [...new Set((topology?.snapshots ?? []).map((snapshot) => snapshot.metadata.nodeName))]
                .filter(Boolean)
                .sort(),
        [topology],
    );

    // A host selection narrows the merge to that node's zone: node-bound
    // constructs collapse to that node's single instances, and shared
    // constructs render as that zone sees them — the single-node perspective.
    const visibleSnapshots = React.useMemo(() => {
        if (!topology) return null;
        return hostFilter === 'all'
            ? topology.snapshots
            : topology.snapshots.filter((snapshot) => snapshot.metadata.nodeName === hostFilter);
    }, [topology, hostFilter]);

    const model = React.useMemo(
        () => (visibleSnapshots ? mergeZones(visibleSnapshots) : null),
        [visibleSnapshots],
    );

    // OVN version and chassis catch-up across the zones on view, from each
    // zone's NB_Global row.
    const ovnSummary = React.useMemo(
        () => summarizeOvnZones((visibleSnapshots ?? []).map((snapshot) => snapshot.database?.nbGlobal)),
        [visibleSnapshots],
    );

    // Gateway port placement in the drawer names chassis by SB chassis id;
    // Nodes carry the mapping back to node names.
    const nodeForChassis = useChassisNodeNames();

    const selectHost = React.useCallback((host: string) => {
        setHostFilter(host);
        // The previous selection and expansion state reference constructs
        // that may not exist in the narrowed model.
        setSelectedUuid(null);
        setExpandedGroups(new Set());
    }, []);

    // Re-render the age text periodically so it doesn't freeze between the
    // 60s refetches.
    const [ageTick, setAgeTick] = React.useState(0);
    React.useEffect(() => {
        const timer = window.setInterval(() => setAgeTick((tick) => tick + 1), 30000);
        return () => window.clearInterval(timer);
    }, []);

    // Freshness comes from the zone snapshots themselves — the aggregate
    // envelope's generatedAt is stamped at assembly time on every request,
    // so it always reads "just now" and says nothing. The view is only as
    // fresh as the stalest zone it is showing.
    const ageMs = React.useMemo(
        () =>
            visibleSnapshots
                ? oldestSnapshotAgeMs(visibleSnapshots.map((snapshot) => snapshot.metadata?.generatedAt))
                : null,
        // ageTick is a deliberate extra dependency: it forces the age to
        // recompute between refetches.
        [visibleSnapshots, ageTick],
    );
    const freshness = freshnessFromAge(ageMs);

    const selectedConstruct = React.useMemo(
        () => (model && selectedUuid ? model.constructByUuid.get(selectedUuid) ?? null : null),
        [model, selectedUuid],
    );

    // Relationships-tab navigation: selecting a construct that sits inside a
    // collapsed aggregate also expands its group, a network filter hiding the
    // target follows it, and the view is asked to reveal it (the page pans on
    // the reported position — mirroring the physical view, where only drawer
    // navigation moves the viewport).
    const [revealRequest, setRevealRequest] = React.useState<{ uuid: string; nonce: number }>();
    const selectConstructFromDrawer = React.useCallback((uuid: string) => {
        const target = model?.constructByUuid.get(uuid);
        if (target) {
            setExpandedGroups((current) =>
                new Set(current).add(aggregateId(target.network, target.tier, target.role)));
            setNetworkFilter((current) => (current !== 'all' && current !== target.network ? target.network : current));
        }
        setSelectedUuid(uuid);
        setRevealRequest((current) => ({ uuid, nonce: (current?.nonce ?? 0) + 1 }));
    }, [model]);

    // select=KIND:NAME in the URL (ovn-recon-s3t.16): restored through the
    // same path as drawer navigation, written back on every selection change.
    // Two networks can share a bridge-mapping name; the first match wins.
    useSelectionDeepLink({
        selected: selectedConstruct,
        encode: constructSelectValue,
        resolve: (value) => (model ? findConstructBySelectValue(model, value) : null),
        apply: (construct) => selectConstructFromDrawer(construct.uuid),
    });

    const searchMatches = React.useMemo(
        () => (model ? ladderSearchMatches(model, networkFilter, search) : []),
        [model, networkFilter, search],
    );

    // The Config tab's raw rows come from one representative zone: the zone
    // whose uuid survived the merge (zones[0]).
    const drawerDatabase = React.useMemo(() => {
        if (!selectedConstruct || !topology) return null;
        const zone = selectedConstruct.zones?.[0];
        const snapshot = topology.snapshots.find((candidate) => candidate.metadata.nodeName === zone);
        return snapshot?.database
            ? { node: zone, database: snapshot.database, generatedAt: snapshot.metadata?.generatedAt }
            : null;
    }, [selectedConstruct, topology]);

    const snapshotJson = React.useMemo(() => {
        if (!topology) return null;
        if (hostFilter !== 'all') {
            const snapshot = topology.snapshots.find(
                (candidate) => candidate.metadata.nodeName === hostFilter);
            return snapshot
                ? { label: `${hostFilter} cached snapshot`, filename: `${hostFilter}-snapshot.json`, payload: snapshot }
                : null;
        }
        return {
            label: 'Cluster logical topology (all nodes)',
            filename: 'cluster-logical-topology.json',
            payload: topology,
        };
    }, [topology, hostFilter]);

    const toggleAggregate = React.useCallback((aggregateIdValue: string) => {
        setExpandedGroups((current) => {
            const next = new Set(current);
            if (next.has(aggregateIdValue)) {
                next.delete(aggregateIdValue);
            } else {
                next.add(aggregateIdValue);
            }
            return next;
        });
    }, []);

    if (!gateLoaded) {
        return <PageSection><Title headingLevel="h1">Loading...</Title></PageSection>;
    }

    if (gateError) {
        return (
            <PageSection>
                <Title headingLevel="h1">Error</Title>
                <p>{gateError.message}</p>
            </PageSection>
        );
    }

    if (!enabled) {
        return (
            <PageSection>
                <EmptyState>
                    <Title headingLevel="h4" size="lg">Logical OVN view is disabled</Title>
                    <EmptyStateBody>
                        Enable the <code>ovn-collector</code> feature gate in OvnRecon to access this view.
                    </EmptyStateBody>
                </EmptyState>
            </PageSection>
        );
    }

    return (
        <>
            {header}
            <PageSection isFilled>
                <Drawer isExpanded={selectedConstruct != null} isInline>
                    <DrawerContent
                        panelContent={(
                            <DrawerPanelContent isResizable widths={{ default: LOGICAL_DRAWER_WIDTH }} minSize="320px">
                                {selectedConstruct && model && (
                                    <>
                                        <DrawerHead>
                                            <Title headingLevel="h2">
                                                {roleIcon(selectedConstruct.role)}{' '}
                                                {roleLabel(selectedConstruct.role)}
                                                {selectedConstruct.node ? ` · ${selectedConstruct.node}` : ''}
                                            </Title>
                                            <DrawerActions>
                                                <DrawerCloseButton onClick={() => setSelectedUuid(null)} />
                                            </DrawerActions>
                                        </DrawerHead>
                                        <ConstructDrawerBody
                                            construct={selectedConstruct}
                                            model={model}
                                            totalNodes={model.zoneCount}
                                            nodeHref={(node) => nodeLogicalPath(node)}
                                            physicalHref={(node) => nodePhysicalPath(node)}
                                            onSelectConstruct={selectConstructFromDrawer}
                                            database={drawerDatabase?.database}
                                            databaseNode={drawerDatabase?.node}
                                            sectionsRefreshKey={drawerDatabase?.generatedAt}
                                            nodeForChassis={nodeForChassis}
                                            detailHref={detailHrefFor(detailZoneFor(selectedConstruct), selectedConstruct)}
                                        />
                                    </>
                                )}
                            </DrawerPanelContent>
                        )}
                    >
                        <Card>
                            <CardTitle>Cluster Topology</CardTitle>
                            <CardBody>
                                <AlertGroup isToast={false}>
                                    {fetchError && (
                                        <Alert variant="warning" isInline title={fetchError.summary}>
                                            {topology
                                                ? 'Showing the last loaded topology; refresh retries automatically.'
                                                : fetchError.status === 404
                                                    ? 'The aggregate endpoint requires an ovn-collector image with snapshot contract v2.'
                                                    : !fetchError.denied && 'Refresh retries automatically.'}
                                            {!fetchError.denied && <CollectorFailureDetails failure={fetchError} />}
                                        </Alert>
                                    )}
                                    {topology && topology.warnings.length > 0 && (
                                        <Alert
                                            variant="warning"
                                            isInline
                                            isExpandable
                                            title={`${topology.warnings.length} collector warning${topology.warnings.length === 1 ? '' : 's'}`}
                                        >
                                            {topology.warnings.map((warning) => (
                                                <div key={`${warning.code}:${warning.message}`}>
                                                    {warning.code}: {warning.message}
                                                </div>
                                            ))}
                                        </Alert>
                                    )}
                                </AlertGroup>

                                <div className="pf-u-mt-md">
                                    <ViewToolbar
                                        label="Cluster logical topology view"
                                        filters={(
                                            <>
                                                <ToolbarItem>
                                                    <LadderSearch
                                                        value={search}
                                                        onChange={setSearch}
                                                        matches={searchMatches}
                                                        selectedUuid={selectedUuid}
                                                        onReveal={selectConstructFromDrawer}
                                                    />
                                                </ToolbarItem>
                                                {!hideHostSelect && (
                                                    <ToolbarItem>
                                                        <FormSelect
                                                            aria-label="Filter by host"
                                                            style={{ minWidth: '10rem' }}
                                                            value={hostFilter}
                                                            onChange={(_event, value) => selectHost(value)}
                                                        >
                                                            <FormSelectOption value="all" label="All hosts" />
                                                            {hosts.map((host) => (
                                                                <FormSelectOption key={host} value={host} label={host} />
                                                            ))}
                                                        </FormSelect>
                                                    </ToolbarItem>
                                                )}
                                                <ToolbarItem>
                                                    <FormSelect
                                                        aria-label="Filter by network"
                                                        value={networkFilter}
                                                        onChange={(_event, value) => setNetworkFilter(value)}
                                                    >
                                                        <FormSelectOption value="all" label="All networks" />
                                                        {model?.networks.map((network) => (
                                                            <FormSelectOption
                                                                key={network}
                                                                value={network}
                                                                label={networkDisplayName(network)}
                                                            />
                                                        ))}
                                                    </FormSelect>
                                                </ToolbarItem>
                                            </>
                                        )}
                                        zoom={{ onZoomOut: viewport.zoomOut, onZoomIn: viewport.zoomIn, onReset: viewport.resetView }}
                                        legend={<LogicalLegend />}
                                        refresh={{ onRefresh: () => loadTopology(), isLoading }}
                                        json={snapshotJson ?? undefined}
                                        status={topology && model ? (
                                            <SnapshotStatusLine
                                                freshness={freshness}
                                                ageMs={ageMs}
                                                ageQualifier={(visibleSnapshots?.length ?? 0) > 1 ? 'oldest node ' : undefined}
                                                zoneCount={model.zoneCount}
                                                sourceHealth={topology.metadata.sourceHealth}
                                                ovn={ovnSummary}
                                                isLoading={isLoading}
                                            />
                                        ) : undefined}
                                    />
                                </div>

                                <div
                                    {...viewport.canvasProps}
                                    className="pf-u-mt-md"
                                    data-testid="ladder-canvas"
                                    style={{ height: 'max(560px, calc(100vh - 340px))', border: '1px solid var(--pf-t--global--border--color--default)', overflow: 'hidden', cursor: viewport.isDragging ? 'grabbing' : 'grab' }}
                                >
                                    {!topology && !fetchError && (
                                        <CollectorLoadingState title={assemblingTitle(nodeCount)}>
                                            The collector reads each node&apos;s OVN databases; with a cold cache
                                            this can take several seconds.
                                        </CollectorLoadingState>
                                    )}
                                    {model && (
                                        <div data-testid="ladder-content" style={{ transform: viewport.contentTransform, transformOrigin: '0 0' }}>
                                            <LogicalLadderView
                                                model={model}
                                                selectedUuid={selectedUuid}
                                                onSelect={setSelectedUuid}
                                                networkFilter={networkFilter}
                                                search={search}
                                                expandedGroupIds={expandedGroups}
                                                onAggregateToggle={toggleAggregate}
                                                onNetworkSelect={setNetworkFilter}
                                                revealRequest={revealRequest}
                                                onRevealBox={viewport.onRevealBox}
                                                onSelectedBox={viewport.onSelectedBox}
                                            />
                                        </div>
                                    )}
                                </div>
                            </CardBody>
                        </Card>
                    </DrawerContent>
                </Drawer>
            </PageSection>
        </>
    );
};

