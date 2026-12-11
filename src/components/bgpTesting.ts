import * as fs from 'fs';
import * as path from 'path';

import type { GraphContextInput } from '../topology/context';
import type {
    BGPSessionState,
    ClusterUserDefinedNetwork,
    FrrBgpResponse,
    FRRConfiguration,
    HostRoutesResponse,
    NetworkAttachmentDefinition,
    NodeNetworkState,
    RouteAdvertisements,
    UserDefinedNetwork,
    Vtep,
} from '../types';
import type { BgpSources } from './bgpModel';
import type { SourceStatus } from './cnoConfigModel';
import { NodeRoutingRuntime, nodeRoutingRuntime } from './nodeRouting';
import { getRunningRoutes } from './nodeVisualizationSelectors';

/*
 * Test helpers for BGP in the physical view (ovn-recon-az0.2). Not imported by any
 * shipped module.
 *
 * The node is worker-1 of test/fixtures/nns/bgp-two-primary-vrfs.json: two Primary
 * networks' VRFs, `mp5-udn-vrf` (CUDN cudn-10-65-0-0-24, advertised by
 * RouteAdvertisements `default` to 192.0.2.1 over an Established session in the
 * default VRF) and `example-p-cudn` (advertised by nothing). The BGP half is the
 * capture in test/fixtures/frr/advertised-primary-cudn.json.
 */

const read = <T>(...segments: string[]): T =>
    JSON.parse(fs.readFileSync(path.join(process.cwd(), 'test', 'fixtures', ...segments), 'utf-8')) as T;

interface FrrCapture {
    routeAdvertisements: RouteAdvertisements[];
    clusterUserDefinedNetworks: ClusterUserDefinedNetwork[];
    networkAttachmentDefinitions: NetworkAttachmentDefinition[];
    frrConfigurations: FRRConfiguration[];
    bgpSessionStates: BGPSessionState[];
}

export const ADVERTISED_VRF = 'mp5-udn-vrf';
export const PLAIN_VRF = 'example-p-cudn';
export const BGP_NODE = 'worker-1';

/** A fresh copy of the capture, for a test to vary. */
export const loadFrrCapture = (): FrrCapture => read<FrrCapture>('frr', 'advertised-primary-cudn.json');

export const bgpSourcesOf = (
    capture: Pick<FrrCapture, 'frrConfigurations' | 'bgpSessionStates'>,
    status: { frrConfigurations?: SourceStatus; bgpSessionStates?: SourceStatus } = {},
): BgpSources => {
    const source = <T>(wanted: SourceStatus | undefined, data: T[]) =>
        (wanted && wanted !== 'ok'
            ? { status: wanted, ...(wanted === 'forbidden' ? { message: 'forbidden' } : {}) }
            : { status: 'ok' as const, data });
    return {
        frrConfigurations: source(status.frrConfigurations, capture.frrConfigurations),
        bgpSessionStates: source(status.bgpSessionStates, capture.bgpSessionStates),
    };
};

export interface BgpNodeOptions {
    /** worker-1's session state, in place of Established. */
    bgpStatus?: string;
    bfdStatus?: string;
    frrConfigurations?: SourceStatus;
    bgpSessionStates?: SourceStatus;
    /** Change the capture before the context is built. */
    vary?: (capture: FrrCapture) => void;
}

/** Everything buildGraphContext and NodeVisualization need for worker-1, the capture's BGP included. */
export const bgpNodeInput = (options: BgpNodeOptions = {}): GraphContextInput & {
    cudns: ClusterUserDefinedNetwork[]; udns: UserDefinedNetwork[]; nads: NetworkAttachmentDefinition[];
    routeAdvertisements: RouteAdvertisements[]; bgp: BgpSources;
} => {
    const capture = loadFrrCapture();
    capture.bgpSessionStates.filter((session) => session.status?.node === BGP_NODE).forEach((session) => {
        if (options.bgpStatus) session.status!.bgpStatus = options.bgpStatus;
        if (options.bfdStatus) session.status!.bfdStatus = options.bfdStatus;
    });
    options.vary?.(capture);
    return {
        nns: read<NodeNetworkState>('nns', 'bgp-two-primary-vrfs.json'),
        cudns: [
            ...read<ClusterUserDefinedNetwork[]>('cudn', 'primary-cudn-vrf.json'),
            ...capture.clusterUserDefinedNetworks,
        ],
        udns: [],
        nads: capture.networkAttachmentDefinitions,
        routeAdvertisements: capture.routeAdvertisements,
        bgp: bgpSourcesOf(capture, options),
    };
};

/**
 * The second capture (ovn-recon-az0.13): three shapes side by side on worker-1, an
 * OpenShift 5 cluster: VRF-lite (blue, red, orange, black), leaked with EgressIP
 * (green) and an EVPN MAC-VRF (purple). Fixture checks only; see
 * test/fixtures/frr/README.md.
 */
/* eslint-disable @typescript-eslint/no-explicit-any */
export interface MixedFrrCapture extends FrrCapture {
    vteps: Array<Record<string, any>>;
}

export const MIXED_VRF_NAMES = ['blue-net', 'red-net', 'orange-net', 'black-net', 'green-net', 'purple-net'];

export const loadMixedFrrCapture = (): MixedFrrCapture => read<MixedFrrCapture>('frr', 'mixed-vrf-lite-leaked-evpn.json');
export const loadMixedVtysh = (): Record<string, any> => read<Record<string, any>>('frr', 'mixed-vrf-lite-leaked-evpn.vtysh.json');
export const loadMixedNns = (): NodeNetworkState => read<NodeNetworkState>('nns', 'bgp-mixed-vrfs.json');
/* eslint-enable @typescript-eslint/no-explicit-any */

export interface MixedNodeOptions {
    /** The state of the session to this peer, in place of the captured one. */
    session?: { peer: string; bgpStatus: string };
    vary?: (capture: MixedFrrCapture) => void;
}

/** buildGraphContext's input for worker-1 of the mixed capture (ovn-recon-az0.7). */
export const mixedNodeInput = (options: MixedNodeOptions = {}): GraphContextInput & {
    cudns: ClusterUserDefinedNetwork[]; udns: UserDefinedNetwork[]; nads: NetworkAttachmentDefinition[];
    routeAdvertisements: RouteAdvertisements[]; bgp: BgpSources;
} => {
    const capture = loadMixedFrrCapture();
    capture.bgpSessionStates.forEach((entry) => {
        if (options.session && entry.status?.peer === options.session.peer) entry.status.bgpStatus = options.session.bgpStatus;
    });
    options.vary?.(capture);
    return {
        nns: loadMixedNns(),
        vteps: capture.vteps as Vtep[],
        cudns: capture.clusterUserDefinedNetworks,
        udns: [],
        nads: capture.networkAttachmentDefinitions,
        routeAdvertisements: capture.routeAdvertisements,
        bgp: bgpSourcesOf(capture),
    };
};

const readCollectorFixture = <T>(...segments: string[]): T =>
    JSON.parse(fs.readFileSync(path.join(process.cwd(), 'collector', 'fixtures', ...segments), 'utf-8')) as T;

/**
 * What the collector answers for the same node (ovn-recon-az0.4), from the fixtures
 * it ships: its kernel routes and FRR's BGP state, taken with the capture above. The
 * 10.254.254.0/24 the peer advertises is a `bgp` route in the main table and in
 * mp5-udn-vrf's table 2109; NodeNetworkState lists neither.
 */
export const loadHostRoutes = (): HostRoutesResponse => readCollectorFixture<HostRoutesResponse>('host-routes', 'cnv-1.json');
export const loadFrrBgp = (): FrrBgpResponse => readCollectorFixture<FrrBgpResponse>('frr-bgp', 'cnv-1.json');

/** The node's routing as the views read it (ovn-recon-az0.3), both answers live. */
export const collectorRouting = (): NodeRoutingRuntime => nodeRoutingRuntime(
    { hostRoutes: loadHostRoutes(), bgp: loadFrrBgp() },
    getRunningRoutes(read<NodeNetworkState>('nns', 'bgp-two-primary-vrfs.json')),
);
