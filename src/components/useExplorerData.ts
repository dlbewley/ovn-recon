import * as React from 'react';

import { clusterMtuOf } from '../insights/cno';
import type { SeverityCounts } from '../insights/selectors';
import type { ClusterNetworkConfig, Finding } from '../insights/types';
import { useClusterFindings, useHeldZoneDatabases, useHideInfoFindings, visibleFindings } from '../insights/ui/useFindings';
import { rememberedCollectorSnapshot } from './collectorApi';
import { buildCnoConfigModel, CnoConfigInputs, CnoConfigModel } from './cnoConfigModel';
import { CountRead, isUnread, networksRead, nodesRead, unreadFindingInputsText } from './listReads';
import type { NetworkInputs } from './networkPageModel';
import { findingCountsByNode, NodeSummary, nodeRole, OverviewNetworkRow, overviewNetworkRows, summarizeNode } from './overviewModel';
import { ClusterWatches, useClusterWatches } from './useClusterWatches';

/**
 * What the explorer shell reads, once for every view it draws (ovn-recon-gbr.4): the
 * cluster-wide watches (`useClusterWatches`), and everything the tree
 * and the Cluster tabs derive from them, findings included, so the tree, the tabs and
 * the tables cannot disagree. The node, network and logical bodies the scopes load
 * still make their own watches; the console shares a watch between hooks that ask
 * for the same list.
 */
export interface ExplorerData extends ClusterWatches {
    /** One per NodeNetworkState, by name. */
    summaries: NodeSummary[];
    nodeNames: string[];
    /** Each node's role by name, from the Node list. */
    roles: ReadonlyMap<string, string>;
    /** Every finding, before the info filter. */
    allFindings: Finding[];
    /** The findings shown: info ones hidden when the user says so. */
    findings: Finding[];
    hideInfo: boolean;
    setHideInfo: (hide: boolean) => void;
    findingCounts: ReadonlyMap<string, SeverityCounts>;
    networkInputs: NetworkInputs;
    /** Every network, findings first. */
    networkRows: OverviewNetworkRow[];
    /** The cluster network configuration, for the summary strip and the Network config tab (ovn-recon-n7r.1). */
    networkConfigModel: CnoConfigModel;
    /** The NodeNetworkState watch has settled: loaded, or failed. */
    nodeNetworkStatesSettled: boolean;
    /** Whether the nodes, and the networks, can be counted, and what to say if not (ovn-recon-apq). */
    nodesRead: CountRead;
    networksRead: CountRead;
    /**
     * What the findings could not be checked against besides NodeNetworkStates, as a
     * sentence; undefined when every input answered.
     */
    unreadFindingInputs?: string;
    /** The collector gate is known and on: the logical views are offered. */
    showLogical: boolean;
}

/**
 * A count of findings to state: one above 0 always, since those were found, but 0 only
 * when everything the rules read was readable (ovn-recon-apq).
 */
export const statedFindingCount = (
    data: Pick<ExplorerData, 'nodeNetworkStatesSettled' | 'nodeNetworkStatesError' | 'unreadFindingInputs'>,
    count: number,
): number | undefined => {
    if (!data.nodeNetworkStatesSettled) return undefined;
    return count > 0 || (!data.nodeNetworkStatesError && !data.unreadFindingInputs) ? count : undefined;
};

/** The derived half, for a host that gathers the watches itself (and for tests). */
export const useExplorerModel = (data: ClusterWatches): ExplorerData => {
    const {
        nodeNetworkStates,
        nodeNetworkStatesLoaded: nnsLoaded,
        nodeNetworkStatesError: nnsError,
        nodes,
        cudns,
        udns,
        nads,
        routeAdvertisements,
        enactments,
        vteps,
        multiNetworkPolicies,
        networkConfig,
        bgp,
        reads,
        collector,
        attachments,
    } = data;

    // The zone databases this tab already holds (the cluster ladder's aggregate, a node's
    // logical view), for the masquerade rules (ovn-recon-2n6.5). No request is made for
    // them: a snapshot loaded meanwhile is read when the shell next renders, at the
    // latest on the collector status poll.
    const collectorOn = collector.gateLoaded && collector.enabled;
    const nodeNamesForZones = React.useMemo(
        () => (collectorOn ? nodes.map((node) => node.metadata?.name).filter((name): name is string => Boolean(name)) : []),
        [collectorOn, nodes],
    );
    const zoneDatabases = useHeldZoneDatabases(nodeNamesForZones, rememberedCollectorSnapshot);

    // The network configuration is modelled once: the Network config tab draws the
    // model, and the cno-* rules (ovn-recon-n7r.3) read the same model and sources.
    // A refused list is empty too: the model is told which, so it does not say none exist.
    const networkConfigInputs = React.useMemo<CnoConfigInputs>(
        () => ({
            ...networkConfig,
            nodes,
            routeAdvertisements: isUnread(reads.routeAdvertisements) || reads.routeAdvertisements === 'absent' ? undefined : routeAdvertisements,
            vteps,
            nads,
            cudns,
            udns,
            unlisted: {
                nodes: isUnread(reads.nodes),
                nads: isUnread(reads.nads),
                networks: isUnread(reads.cudns) || isUnread(reads.udns),
            },
        }),
        [networkConfig, nodes, routeAdvertisements, vteps, nads, cudns, udns, reads],
    );
    const networkConfigModel = React.useMemo(() => buildCnoConfigModel(networkConfigInputs), [networkConfigInputs]);
    const networkConfigForFindings = React.useMemo<ClusterNetworkConfig>(
        () => ({ sources: networkConfigInputs, model: networkConfigModel }),
        [networkConfigInputs, networkConfigModel],
    );
    const clusterMtu = React.useMemo(() => clusterMtuOf(networkConfigInputs), [networkConfigInputs]);

    const allFindings = useClusterFindings({
        nodeNetworkStates,
        nodeNetworkStatesLoaded: nnsLoaded && !nnsError,
        cudns,
        udns,
        nads,
        enactments,
        nodes,
        zoneDatabases,
        networkConfig: networkConfigForFindings,
        clusterMtu,
        multiNetworkPolicies,
        attachments,
        routeAdvertisements,
        bgp,
    });
    const [hideInfo, setHideInfo] = useHideInfoFindings();
    const findings = React.useMemo(() => visibleFindings(allFindings, hideInfo), [allFindings, hideInfo]);
    const findingCounts = React.useMemo(() => findingCountsByNode(findings), [findings]);

    const summaries = React.useMemo(
        () => (nodeNetworkStates ?? []).map(summarizeNode).sort((a, b) => a.name.localeCompare(b.name)),
        [nodeNetworkStates],
    );
    const nodeNames = React.useMemo(() => summaries.map((summary) => summary.name), [summaries]);
    const roles = React.useMemo(() => {
        const byName = new Map<string, string>();
        for (const node of nodes) {
            if (node.metadata?.name) byName.set(node.metadata.name, nodeRole(node));
        }
        return byName;
    }, [nodes]);

    const networkInputs = React.useMemo<NetworkInputs>(
        () => ({ cudns, udns, nads, routeAdvertisements, bgp }),
        [cudns, udns, nads, routeAdvertisements, bgp],
    );
    const networkRows = React.useMemo(
        () => overviewNetworkRows(
            networkInputs,
            nnsLoaded && !nnsError && Array.isArray(nodeNetworkStates) ? nodeNetworkStates : undefined,
            findings,
        ),
        [networkInputs, nodeNetworkStates, nnsLoaded, nnsError, findings],
    );

    // Kept the same object while nothing settles, so the tree is not rebuilt each render.
    const nodeCount = React.useMemo(() => nodesRead(reads), [reads]);
    const networkCount = React.useMemo(() => networksRead(reads), [reads]);

    return {
        ...data,
        summaries,
        nodeNames,
        roles,
        allFindings,
        findings,
        hideInfo,
        setHideInfo,
        findingCounts,
        networkInputs,
        networkRows,
        networkConfigModel,
        nodeNetworkStatesSettled: nnsLoaded || Boolean(nnsError),
        nodesRead: nodeCount,
        networksRead: networkCount,
        unreadFindingInputs: unreadFindingInputsText(reads, bgp, networkConfig),
        showLogical: collector.gateLoaded && collector.enabled,
    };
};

/** The watches and everything derived from them. */
export const useExplorerData = (): ExplorerData => useExplorerModel(useClusterWatches());
