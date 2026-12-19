import { NO_BGP_SOURCES } from './bgpModel';
import type { SourceStatus } from './cnoConfigModel';
import {
    ClusterReads,
    listStatusOf,
    networksRead,
    nodesRead,
    unreadFindingInputsText,
    unreadNetworksText,
} from './listReads';
import type { NetworkConfigSources } from './useNetworkConfigSources';

const reads = (overrides: Partial<ClusterReads> = {}): ClusterReads => ({
    nodeNetworkStates: 'ok',
    nodes: 'ok',
    cudns: 'ok',
    udns: 'ok',
    nads: 'ok',
    routeAdvertisements: 'ok',
    enactments: 'ok',
    vteps: 'ok',
    multiNetworkPolicies: 'ok',
    ...overrides,
});

const config = (status: SourceStatus, overrides: SourceStatus = 'absent'): NetworkConfigSources => ({
    operatorNetwork: { status },
    configNetwork: { status: 'ok' },
    clusterOperator: { status: 'ok' },
    featureGate: { status: 'ok' },
    infrastructure: { status: 'ok' },
    configMaps: {
        appliedCluster: { status: 'absent' },
        mtu: { status: 'absent' },
        overrides: { status: overrides },
        gatewayMode: { status: 'absent' },
    },
});

describe('listReads (ovn-recon-apq)', () => {
    it('tells a refused list from a failed one, a kind not served, one loading and an answer', () => {
        expect(listStatusOf(false, { code: 403, message: 'forbidden' })).toBe('forbidden');
        expect(listStatusOf(false, new Error('timeout'))).toBe('error');
        expect(listStatusOf(false, { code: 404, message: 'not found' })).toBe('absent');
        expect(listStatusOf(true, new Error('Model does not exist'))).toBe('absent');
        expect(listStatusOf(false, undefined)).toBe('loading');
        expect(listStatusOf(true, undefined)).toBe('ok');
    });

    it('counts nodes only from NodeNetworkStates that answered', () => {
        expect(nodesRead(reads())).toEqual({ known: true });
        expect(nodesRead(reads({ nodeNetworkStates: 'loading' }))).toEqual({ known: false });
        expect(nodesRead(reads({ nodeNetworkStates: 'forbidden' }))).toEqual({ known: false, note: 'not visible to you' });
        expect(nodesRead(reads({ nodeNetworkStates: 'error' }))).toEqual({ known: false, note: 'could not be read' });
        expect(nodesRead(reads({ nodeNetworkStates: 'absent' }))).toEqual({ known: false, note: 'no NodeNetworkState' });
    });

    it('counts networks once every kind answered, a kind not served as none', () => {
        expect(networksRead(reads({ udns: 'absent' }))).toEqual({ known: true });
        expect(networksRead(reads({ udns: 'loading' }))).toEqual({ known: false });
        expect(networksRead(reads({ udns: 'forbidden' }))).toEqual({ known: false, note: 'some not visible to you' });
        expect(networksRead(reads({ cudns: 'error', udns: 'error', nads: 'error' })))
            .toEqual({ known: false, note: 'could not be read' });
    });

    it('names the network kinds it is missing', () => {
        expect(unreadNetworksText(reads())).toBeUndefined();
        expect(unreadNetworksText(reads({ cudns: 'forbidden', udns: 'forbidden', nads: 'error' }))).toBe(
            'ClusterUserDefinedNetworks and UserDefinedNetworks are not visible to you; '
            + 'NetworkAttachmentDefinitions could not be read.',
        );
    });

    it('names what findings could not be checked against; a kind or ConfigMap that is absent is no gap', () => {
        const text = (list: ClusterReads, sources = config('ok'), bgp = NO_BGP_SOURCES) =>
            unreadFindingInputsText(list, bgp, sources);
        expect(text(reads({ vteps: 'absent', multiNetworkPolicies: 'absent' }))).toBeUndefined();
        expect(text(reads({ nodes: 'forbidden' }))).toBe('Nodes are not visible to you, so findings that need them may be missing.');
        expect(text(reads(), config('forbidden', 'error')))
            .toBe('The cluster network settings are not visible to you, so findings that need them may be missing.');
        expect(text(reads(), config('ok'), { ...NO_BGP_SOURCES, bgpSessionStates: { status: 'error' } }))
            .toBe('BGPSessionStates could not be read, so findings that need them may be missing.');
    });
});
