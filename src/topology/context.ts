import {
    extractLldpNeighbors, getCudnAssociatedNamespaces, getKnownVtepNames, getOvsBonds, parseNodeVteps,
    LldpNeighborNode, OvsBond
} from '../components/nodeVisualizationSelectors';
import type { BgpSources } from '../components/bgpModel';
import type { NodeRoutingRuntime } from '../components/nodeRouting';
import { masqueradeSubnets, MasqueradeSubnet, NODE_MASQUERADE_SUBNET_ANNOTATION } from '../components/masqueradeIps';
import { AttachmentNode, IntegrationBridgeNode } from './types';
import {
    ClusterUserDefinedNetwork,
    Interface,
    NetworkAttachmentDefinition,
    NodeNetworkConfigurationEnactment,
    LogicalTopologyWarning,
    NodeNetworkState,
    OvnBridgeMapping,
    OvsBondRuntime,
    RouteAdvertisements,
    SriovNetworkNodeState,
    UserDefinedNetwork,
    Vtep
} from '../types';

/**
 * Everything the topology model needs to resolve a node or an edge.
 *
 * This exists to break the reason the model used to live inside the component: the
 * per-kind renderers closed over `cudns`, `nads`, `routeAdvertisements`, `interfaces`
 * and `nns` as component props, so nothing could be lifted out or tested. Passing the
 * dependency explicitly is what makes the rest of the epic possible.
 */
export interface GraphContext {
    nns: NodeNetworkState;
    interfaces: Interface[];
    bridgeMappings: OvnBridgeMapping[];
    cudns: ClusterUserDefinedNetwork[];
    udns: UserDefinedNetwork[];
    nads: NetworkAttachmentDefinition[];
    routeAdvertisements: RouteAdvertisements[];
    /**
     * This node's NodeNetworkConfigurationEnactments -- the record of which
     * NNCP configured what. Empty when the nmstate operator is absent or the
     * NNS was imported from elsewhere, in which case no origin can be claimed.
     */
    enactments: NodeNetworkConfigurationEnactment[];
    /**
     * Every other node's enactments (ovn-recon-y4r), read only to name a policy that
     * configures the same interface elsewhere when none claims it here. Empty where
     * the caller does not draw a drawer (findings).
     */
    otherNodeEnactments: NodeNetworkConfigurationEnactment[];
    /**
     * The cluster's VTEP resources (ovn-recon-s3t.53). Empty before EVPN, when the
     * reader may not list them, and for an imported NNS.
     */
    vteps: Vtep[];
    /**
     * The address OVN-Kubernetes discovered for each VTEP on THIS node, from the
     * Node's k8s.ovn.org/vteps annotation, keyed by VTEP name. Empty when the Node
     * was not read or carries no annotation.
     */
    nodeVteps: Record<string, string[]>;
    /**
     * Every VTEP name known from any source -- VTEP resources, CUDN specs, the Node
     * annotation. A device is matched to a VTEP by deriving the device name each of
     * these would produce.
     */
    vtepNames: string[];
    /**
     * This node's masquerade subnets (ovn-recon-2n6.4), per address family: what
     * the Node's k8s.ovn.org/node-masquerade-subnet annotation says, else
     * OVN-Kubernetes' defaults. The drawer labels br-ex's masquerade address and
     * reads a VRF's management-port route against them.
     */
    masqueradeSubnets: MasqueradeSubnet[];
    /**
     * This node's SriovNetworkNodeState (ovn-recon-s3t.66): which VFs of each PF are
     * carved for which device-plugin resource, and what driver each VF is bound to.
     * Undefined without the SR-IOV Network Operator, when the reader may not get it,
     * and for an imported NNS; the SR-IOV picture then rests on NodeNetworkState alone.
     */
    sriovNodeState?: SriovNetworkNodeState;
    /**
     * The cluster network MTU and the encapsulation the node's uplinks carry on top of
     * it (ovn-recon-n7r.3), from the Cluster Network Operator, for mtu-exceeds-uplink.
     * Undefined where the caller does not read the network configuration.
     */
    clusterMtu?: ClusterMtu;
    /**
     * FRR-K8s as the caller watches it (ovn-recon-az0.2): FRRConfigurations and
     * BGPSessionStates, each a source that may be forbidden or absent on its own.
     * Undefined where the caller does not watch them (an imported NNS); a VRF's BGP
     * then rests on the RouteAdvertisements alone.
     */
    bgp?: BgpSources;
    /**
     * Names of interfaces that are declared bridges. Needed to resolve the case where
     * an ovs-interface shares its name with the bridge it belongs to; without it the
     * two collide on a single id.
     */
    explicitBridgeNames: Set<string>;
    /** Names appearing as some interface's controller or master. */
    controllerNames: Set<string>;
    /** LLDP neighbours parsed out of the interfaces. */
    lldpNeighbors: LldpNeighborNode[];
    /**
     * The OVS integration bridge, when its ports reveal it. nmstate reports no
     * br-int interface -- the bridge exists only as its ports' controller value.
     */
    integrationBridge?: IntegrationBridgeNode;
    /**
     * Bonds that live inside an OVS bridge (ovn-recon-1tw.1), read once from each
     * ovs-bridge's bridge.port link-aggregation. nmstate reports no interface for
     * them, so the edges, drawers and findings all read this list instead of
     * walking bridge.port themselves.
     */
    ovsBonds: OvsBond[];
    /**
     * What OVS is doing with this node's OVS bonds (ovn-recon-1tw.7), from the
     * collector's `ovs-appctl bond/show`. Not built by buildGraphContext: the
     * physical view fetches it (useOvsBondState) only with the collector on and a
     * bond on the node, and lays it over the context it built, so facts() stays a
     * pure function of the context. Undefined with the collector off, for a node
     * without OVS bonds, and until the first answer; the drawer then says only
     * where to read the state, as it did before.
     */
    ovsBondRuntime?: OvsBondRuntimeState;
    /**
     * The node's kernel routes and FRR's BGP state as the collector read them
     * (ovn-recon-az0.3), laid over the context the same way: fetched by the physical
     * view (useNodeRouting) with the collector on, never built here. Where it holds
     * live routes the drawers' route tables read those in place of NodeNetworkState's
     * (routesInContext); where it holds BGP state the VRF drawer adds what was sent
     * and learned. Undefined with the collector off and until the first answer.
     */
    nodeRouting?: NodeRoutingRuntime;
    /**
     * Synthetic nodes for the namespaces attached to each network. Derived rather than
     * reported: CUDN namespaces are scraped from a status condition message, and each
     * UDN implies one attachment for the NAD its controller creates.
     */
    attachmentNodes: AttachmentNode[];
}

/**
 * The collector's answer for a node's OVS bonds, as the drawer reads it
 * (ovn-recon-1tw.7): the bonds keyed by name, which OVS keeps unique per node
 * (bond/show names bonds, not bridges; a bond is matched to ctx.ovsBonds by name),
 * with the answer's provenance; or the one-line reason the request failed.
 */
export type OvsBondRuntimeState =
    | {
        byBond: Map<string, OvsBondRuntime>;
        nodeName: string;
        generatedAt: string;
        /** "ok", or "degraded" when the live probe failed and a fixture (or nothing) was served. */
        sourceHealth: string;
        warnings: LogicalTopologyWarning[];
    }
    | { error: string };

/**
 * The cluster network MTU as the Cluster Network Operator reports it, with where it
 * was read, and the bytes of encapsulation each uplink must carry on top of it.
 */
export interface ClusterMtu {
    value: number;
    /** The object the MTU was read from (shaped as an insights K8sRef). */
    source: { group: string; version: string; kind: string; name: string };
    path: string;
    overhead: number;
    /** Why the overhead is what it is, in words. */
    overheadBasis: string;
}

/** Namespaces attached to each CUDN, plus one node per UDN. */
const buildAttachmentNodes = (
    cudns: ClusterUserDefinedNetwork[],
    udns: UserDefinedNetwork[]
): AttachmentNode[] => {
    const nodes: AttachmentNode[] = [];
    cudns.forEach((cudn) => {
        const namespaces = getCudnAssociatedNamespaces(cudn);
        if (namespaces.length > 0) {
            nodes.push({
                name: cudn.metadata?.name || '',
                type: 'attachment',
                namespaces,
                cudn: cudn.metadata?.name || ''
            });
        }
    });
    udns.forEach((udn) => {
        const name = udn.metadata?.name || '';
        if (!name) return;
        const namespace = udn.metadata?.namespace || 'default';
        nodes.push({
            name, type: 'attachment', namespaces: [namespace], udn: { namespace, name }
        });
    });
    return nodes;
};

export interface GraphContextInput {
    nns: NodeNetworkState;
    cudns?: ClusterUserDefinedNetwork[];
    udns?: UserDefinedNetwork[];
    nads?: NetworkAttachmentDefinition[];
    routeAdvertisements?: RouteAdvertisements[];
    enactments?: NodeNetworkConfigurationEnactment[];
    otherNodeEnactments?: NodeNetworkConfigurationEnactment[];
    vteps?: Vtep[];
    /** The raw k8s.ovn.org/vteps annotation off this node's Node object. */
    nodeVtepsAnnotation?: string;
    /** The raw k8s.ovn.org/node-masquerade-subnet annotation off this node's Node object. */
    nodeMasqueradeSubnetAnnotation?: string;
    /** This node's SriovNetworkNodeState, when the SR-IOV Network Operator is present. */
    sriovNodeState?: SriovNetworkNodeState;
    /** The cluster network MTU, for mtu-exceeds-uplink (ovn-recon-n7r.3). */
    clusterMtu?: ClusterMtu;
    /** The FRR-K8s sources (useBgpSources), for a VRF's BGP badge, drawer section and finding. */
    bgp?: BgpSources;
}

const BRIDGE_TYPES = ['linux-bridge', 'ovs-bridge', 'openvswitch'];

/** OVN-Kubernetes's integration bridge has one fixed name. */
const INTEGRATION_BRIDGE_NAME = 'br-int';

const buildIntegrationBridge = (interfaces: Interface[]): IntegrationBridgeNode | undefined => {
    const ports = interfaces.filter(
        (iface) => (iface.controller || iface.master) === INTEGRATION_BRIDGE_NAME);
    return ports.length > 0 ? { name: INTEGRATION_BRIDGE_NAME, ports } : undefined;
};

export const buildGraphContext = ({
    nns,
    cudns = [],
    udns = [],
    nads = [],
    routeAdvertisements = [],
    enactments = [],
    otherNodeEnactments = [],
    vteps = [],
    nodeVtepsAnnotation,
    nodeMasqueradeSubnetAnnotation,
    sriovNodeState,
    clusterMtu,
    bgp
}: GraphContextInput): GraphContext => {
    const interfaces: Interface[] = nns?.status?.currentState?.interfaces ?? [];
    const nodeVteps = parseNodeVteps(nodeVtepsAnnotation);

    return {
        nns,
        interfaces,
        bridgeMappings: nns?.status?.currentState?.ovn?.['bridge-mappings'] ?? [],
        cudns,
        udns,
        nads,
        routeAdvertisements,
        enactments,
        otherNodeEnactments,
        vteps,
        nodeVteps,
        vtepNames: getKnownVtepNames(vteps, cudns, nodeVteps),
        masqueradeSubnets: masqueradeSubnets({
            nodes: nodeMasqueradeSubnetAnnotation
                ? [{ metadata: { annotations: { [NODE_MASQUERADE_SUBNET_ANNOTATION]: nodeMasqueradeSubnetAnnotation } } }]
                : [],
        }),
        sriovNodeState,
        ...(clusterMtu ? { clusterMtu } : {}),
        ...(bgp ? { bgp } : {}),
        explicitBridgeNames: new Set(
            interfaces.filter((i) => BRIDGE_TYPES.includes(i.type)).map((i) => i.name)
        ),
        controllerNames: new Set(
            interfaces
                .map((i) => i.controller || i.master)
                .filter((name): name is string => Boolean(name))
        ),
        lldpNeighbors: extractLldpNeighbors(interfaces),
        integrationBridge: buildIntegrationBridge(interfaces),
        ovsBonds: getOvsBonds(interfaces),
        attachmentNodes: buildAttachmentNodes(cudns, udns)
    };
};
