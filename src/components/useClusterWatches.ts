import { K8sResourceCommon, useK8sWatchResource } from '@openshift-console/dynamic-plugin-sdk';
import * as React from 'react';

import { getLocalnetNetworks } from '../insights/network';
import {
    ClusterUserDefinedNetwork,
    MultiNetworkPolicy,
    NetworkAttachmentDefinition,
    NetworkAttachmentsResponse,
    NodeNetworkConfigurationEnactment,
    NodeNetworkState,
    RouteAdvertisements,
    UserDefinedNetwork,
    Vtep,
} from '../types';
import { CollectorState, useCollectorState } from './CollectorStatus';
import type { BgpSources } from './bgpModel';
import { ClusterReads, listStatusOf } from './listReads';
import { useBgpSources } from './useBgpSources';
import { useCollectorAttachments } from './useCollectorAttachments';
import { NetworkConfigSources, useNetworkConfigSources } from './useNetworkConfigSources';

/**
 * The explorer's cluster-wide watches (ovn-recon-gbr.10; formerly the overview page's
 * `useOverviewData`): every NodeNetworkState, Node, CUDN, UDN, NAD,
 * RouteAdvertisements, NodeNetworkConfigurationEnactment, VTEP and
 * MultiNetworkPolicy, the cluster network
 * configuration's sources (`useNetworkConfigSources`, ovn-recon-n7r.1), FRR-K8s'
 * FRRConfigurations and BGPSessionStates (`useBgpSources`, ovn-recon-az0.2), and the
 * collector's state. `useExplorerData` builds the tree, the tables and the findings from them,
 * once, for the whole shell.
 */

/** Stable empties: a fresh `[]` per render would re-evaluate every finding. */
const NO_NODES: K8sResourceCommon[] = [];
const NO_CUDNS: ClusterUserDefinedNetwork[] = [];
const NO_UDNS: UserDefinedNetwork[] = [];
const NO_NADS: NetworkAttachmentDefinition[] = [];
const NO_ROUTE_ADVERTISEMENTS: RouteAdvertisements[] = [];
const NO_ENACTMENTS: NodeNetworkConfigurationEnactment[] = [];

const listOr = <T,>(list: T[] | undefined | null, empty: T[]): T[] => (Array.isArray(list) ? list : empty);

export interface ClusterWatches {
    /** Every node's NodeNetworkState; undefined or null while loading, refused or absent. */
    nodeNetworkStates: NodeNetworkState[] | undefined | null;
    nodeNetworkStatesLoaded: boolean;
    /** Why NodeNetworkState could not be read, when it could not. */
    nodeNetworkStatesError?: string;
    nodes: K8sResourceCommon[];
    cudns: ClusterUserDefinedNetwork[];
    udns: UserDefinedNetwork[];
    nads: NetworkAttachmentDefinition[];
    routeAdvertisements: RouteAdvertisements[];
    enactments: NodeNetworkConfigurationEnactment[];
    /** Every VTEP (EVPN); undefined where the kind is not served or may not be listed. */
    vteps: Vtep[] | undefined;
    /**
     * Every MultiNetworkPolicy, for cno-mnp-disabled (ovn-recon-n7r.3); undefined until
     * loaded, and where the kind is not served or may not be listed.
     */
    multiNetworkPolicies: MultiNetworkPolicy[] | undefined;
    /** The CUDN, UDN and NAD watches have each settled: loaded, or failed. */
    networksLoaded: boolean;
    /** The Cluster Network Operator's configuration and what goes with it, each source on its own. */
    networkConfig: NetworkConfigSources;
    /** FRR-K8s (ovn-recon-az0.2): FRRConfigurations and BGPSessionStates, each a source on its own. */
    bgp: BgpSources;
    /** Whether each list above was read: one that was refused is empty too (ovn-recon-apq). */
    reads: ClusterReads;
    collector: CollectorState;
    /**
     * The collector's pod counts per NAD and node, for the workload-on-unmapped-node
     * finding (ovn-recon-7i6.2). Asked for only with the collector on and a Localnet
     * network to check; undefined otherwise and until the first answer.
     */
    attachments?: NetworkAttachmentsResponse;
}

const errorText = (error: unknown): string | undefined => {
    if (!error) return undefined;
    return (error instanceof Error ? error.message : (error as { message?: string }).message) || String(error);
};

/** Everything the shell reads: the watches the plugin already makes, and the collector. */
export const useClusterWatches = (): ClusterWatches => {
    const [nodeNetworkStates, nnsLoaded, nnsError] = useK8sWatchResource<NodeNetworkState[]>({
        groupVersionKind: { group: 'nmstate.io', version: 'v1beta1', kind: 'NodeNetworkState' },
        isList: true,
    });
    const [nodes, nodesLoaded, nodesError] = useK8sWatchResource<K8sResourceCommon[]>({
        groupVersionKind: { version: 'v1', kind: 'Node' },
        isList: true,
    });
    const [cudns, cudnsLoaded, cudnsError] = useK8sWatchResource<ClusterUserDefinedNetwork[]>({
        groupVersionKind: { group: 'k8s.ovn.org', version: 'v1', kind: 'ClusterUserDefinedNetwork' },
        isList: true,
    });
    const [udns, udnsLoaded, udnsError] = useK8sWatchResource<UserDefinedNetwork[]>({
        groupVersionKind: { group: 'k8s.ovn.org', version: 'v1', kind: 'UserDefinedNetwork' },
        isList: true,
    });
    const [nads, nadsLoaded, nadsError] = useK8sWatchResource<NetworkAttachmentDefinition[]>({
        groupVersionKind: { group: 'k8s.cni.cncf.io', version: 'v1', kind: 'NetworkAttachmentDefinition' },
        isList: true,
    });
    const [routeAdvertisements, routeAdvertisementsLoaded, routeAdvertisementsError] = useK8sWatchResource<RouteAdvertisements[]>({
        groupVersionKind: { group: 'k8s.ovn.org', version: 'v1', kind: 'RouteAdvertisements' },
        isList: true,
    });
    // The per-node record of which NNCP configured what, for the findings that read it
    // (bond-degraded, nnce-failing), as the node page watches it. Without nmstate, or
    // without permission, the watch yields nothing and those rules stay quiet.
    const [enactments, enactmentsLoaded, enactmentsError] = useK8sWatchResource<NodeNetworkConfigurationEnactment[]>({
        groupVersionKind: { group: 'nmstate.io', version: 'v1beta1', kind: 'NodeNetworkConfigurationEnactment' },
        isList: true,
    });
    // For the capability checklist (ovn-recon-n7r.2). The kind arrived with EVPN: without
    // it, or without permission, the watch errors and the checklist says it is unknown.
    const [vteps, vtepsLoaded, vtepsError] = useK8sWatchResource<Vtep[]>({
        groupVersionKind: { group: 'k8s.ovn.org', version: 'v1', kind: 'VTEP' },
        isList: true,
    });
    // For cno-mnp-disabled (ovn-recon-n7r.3): policies the operator configuration may
    // leave unenforced. Without the kind, or without permission, the watch errors and
    // the rule reports only what the NADs show.
    const [multiNetworkPolicies, mnpsLoaded, mnpsError] = useK8sWatchResource<MultiNetworkPolicy[]>({
        groupVersionKind: { group: 'k8s.cni.cncf.io', version: 'v1beta1', kind: 'MultiNetworkPolicy' },
        isList: true,
    });
    const networkConfig = useNetworkConfigSources();
    const bgp = useBgpSources();
    const collector = useCollectorState();

    const reads = React.useMemo<ClusterReads>(() => ({
        nodeNetworkStates: listStatusOf(nnsLoaded, nnsError),
        nodes: listStatusOf(nodesLoaded, nodesError),
        cudns: listStatusOf(cudnsLoaded, cudnsError),
        udns: listStatusOf(udnsLoaded, udnsError),
        nads: listStatusOf(nadsLoaded, nadsError),
        routeAdvertisements: listStatusOf(routeAdvertisementsLoaded, routeAdvertisementsError),
        enactments: listStatusOf(enactmentsLoaded, enactmentsError),
        vteps: listStatusOf(vtepsLoaded, vtepsError),
        multiNetworkPolicies: listStatusOf(mnpsLoaded, mnpsError),
    }), [
        nnsLoaded, nnsError,
        nodesLoaded, nodesError,
        cudnsLoaded, cudnsError,
        udnsLoaded, udnsError,
        nadsLoaded, nadsError,
        routeAdvertisementsLoaded, routeAdvertisementsError,
        enactmentsLoaded, enactmentsError,
        vtepsLoaded, vtepsError,
        mnpsLoaded, mnpsError,
    ]);

    // Counts, not pods: a few KB from the snapshots the collector already holds. Only a
    // Localnet network can have a workload where its mapping is missing, so a cluster
    // with none asks nothing.
    const cudnList = listOr(cudns, NO_CUDNS);
    const nadList = listOr(nads, NO_NADS);
    const hasLocalnet = React.useMemo(() => getLocalnetNetworks(cudnList, nadList).length > 0, [cudnList, nadList]);
    const counted = useCollectorAttachments(collector.gateLoaded && collector.enabled && hasLocalnet);
    const attachments = hasLocalnet && collector.gateLoaded && collector.enabled && counted.state === 'ready'
        ? counted.response
        : undefined;

    return {
        nodeNetworkStates,
        nodeNetworkStatesLoaded: nnsLoaded,
        nodeNetworkStatesError: errorText(nnsError),
        nodes: listOr(nodes, NO_NODES),
        cudns: cudnList,
        udns: listOr(udns, NO_UDNS),
        nads: nadList,
        routeAdvertisements: listOr(routeAdvertisements, NO_ROUTE_ADVERTISEMENTS),
        enactments: listOr(enactments, NO_ENACTMENTS),
        vteps: vtepsLoaded && !vtepsError && Array.isArray(vteps) ? vteps : undefined,
        multiNetworkPolicies: mnpsLoaded && !mnpsError && Array.isArray(multiNetworkPolicies) ? multiNetworkPolicies : undefined,
        // A kind the cluster does not serve, or one the user may not list, has settled
        // too: the table then lists what the other kinds hold.
        networksLoaded: (cudnsLoaded || Boolean(cudnsError))
            && (udnsLoaded || Boolean(udnsError))
            && (nadsLoaded || Boolean(nadsError)),
        networkConfig,
        bgp,
        reads,
        collector,
        ...(attachments ? { attachments } : {}),
    };
};
