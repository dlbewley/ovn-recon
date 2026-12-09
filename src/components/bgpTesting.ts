import * as fs from 'fs';
import * as path from 'path';

import type { GraphContextInput } from '../topology/context';
import type {
    BGPSessionState,
    ClusterUserDefinedNetwork,
    FRRConfiguration,
    NetworkAttachmentDefinition,
    NodeNetworkState,
    RouteAdvertisements,
    UserDefinedNetwork,
} from '../types';
import type { BgpSources } from './bgpModel';
import type { SourceStatus } from './cnoConfigModel';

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
