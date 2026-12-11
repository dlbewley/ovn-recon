import { buildGraphContext } from '../topology/context';
import { vrfBgpInContext } from '../topology/bgp';
import { vrfBgpFacts } from '../topology/bgpFacts';
import type { Fact, FactItem } from '../topology/types';
import {
    networkBgpSummary, NO_BGP_SOURCES, routeAdvertisementsForNetwork, vrfBgp, vrfNamesOfNetwork,
} from './bgpModel';
import { ADVERTISED_VRF, BGP_NODE, bgpNodeInput, BgpNodeOptions, bgpSourcesOf, loadFrrCapture, PLAIN_VRF } from './bgpTesting';

/**
 * BGP tied to a VRF on a node (ovn-recon-az0.2), from the capture in
 * test/fixtures/frr/: mp5-udn-vrf is advertised over an Established session,
 * example-p-cudn is not advertised at all.
 */

const NETWORK = { kind: 'cudn' as const, name: 'cudn-10-65-0-0-24' };

const bgpOf = (vrfName: string, options: BgpNodeOptions = {}) => {
    const ctx = buildGraphContext(bgpNodeInput(options));
    return vrfBgpInContext(ctx.interfaces.find((iface) => iface.name === vrfName)!, ctx);
};

const byLabel = (facts: Fact[], label: string): Fact | undefined => facts.find((fact) => fact.label === label);
const texts = (fact: Fact | undefined): string[] => (fact?.value as FactItem[]).map((item) => item.text);

describe('routeAdvertisementsForNetwork', () => {
    it('reads the NAD annotation OVN-Kubernetes wrote, as a JSON list', () => {
        const input = bgpNodeInput();
        expect(routeAdvertisementsForNetwork(NETWORK, input)).toEqual([expect.objectContaining({
            name: 'default', accepted: true, basis: 'nad-annotation',
            nad: { namespace: 'demo-cudn-bgp', name: 'cudn-10-65-0-0-24' },
        })]);
    });

    it('falls back to the networkSelectors for a CUDN whose NADs carry no annotation', () => {
        const input = bgpNodeInput();
        input.nads.forEach((nad) => delete nad.metadata!.annotations!['k8s.ovn.org/route-advertisements']);
        expect(routeAdvertisementsForNetwork(NETWORK, input)).toEqual([
            expect.objectContaining({ name: 'default', basis: 'network-selector' }),
        ]);
    });

    it('does not tie a RouteAdvertisements to a network because their names are equal', () => {
        const input = bgpNodeInput();
        input.routeAdvertisements.push({
            apiVersion: 'k8s.ovn.org/v1', kind: 'RouteAdvertisements', metadata: { name: PLAIN_VRF }, spec: {},
        });
        expect(routeAdvertisementsForNetwork({ kind: 'cudn', name: PLAIN_VRF }, input)).toEqual([]);
        expect(vrfBgp({ vrfName: PLAIN_VRF, node: BGP_NODE, network: { kind: 'cudn', name: PLAIN_VRF } }, input, input.bgp))
            .toBeUndefined();
    });

    it('ignores an annotation that is not a JSON list', () => {
        const input = bgpNodeInput();
        input.nads[0].metadata!.annotations!['k8s.ovn.org/route-advertisements'] = 'default';
        input.routeAdvertisements = [];
        expect(routeAdvertisementsForNetwork(NETWORK, input)).toEqual([]);
    });
});

describe('a VRF on a node', () => {
    it('finds the advertised VRF through its network and the node\'s generated FRRConfiguration', () => {
        const bgp = bgpOf(ADVERTISED_VRF)!;
        expect(bgp.network).toEqual(NETWORK);
        expect(bgp.advertised).toBe(true);
        expect(bgp.health).toBe('established');
        expect(bgp.localAsn).toBe(65002);
        expect(bgp.prefixes).toEqual(['10.65.0.0/24']);
        expect(bgp.generated).toEqual([expect.objectContaining({
            name: 'ovnk-generated-7hmsh', namespace: 'openshift-frr-k8s', routeAdvertisement: 'default', source: 'edge-router',
        })]);
        expect(bgp.frrPod).toEqual({ namespace: 'openshift-frr-k8s', name: 'frr-k8s-aaaaa' });
    });

    it('takes the peers from the router that imports the VRF, and the session from that router\'s VRF', () => {
        const bgp = bgpOf(ADVERTISED_VRF)!;
        expect(bgp.peers).toEqual([expect.objectContaining({
            address: '192.0.2.1', asn: 65001, prefixes: ['10.65.0.0/24'], sessionVrf: undefined,
            bgpStatus: 'Established', bfdStatus: undefined, config: 'ovnk-generated-7hmsh',
        })]);
        expect(bgp.peers[0].session?.metadata?.name).toBe('worker-1-lbmvn');
        // The session runs in the default VRF: the network's routes are leaked there.
        expect(bgp.leaked).toBe(true);
    });

    it('says nothing for the VRF of a network no RouteAdvertisements advertises', () => {
        expect(bgpOf(PLAIN_VRF)).toBeUndefined();
    });

    it('reads a VRF-lite router, whose neighbours sit in the VRF itself', () => {
        const bgp = bgpOf(ADVERTISED_VRF, {
            vary: (capture) => {
                capture.frrConfigurations.filter((config) => config.metadata?.name?.startsWith('ovnk-generated-'))
                    .forEach((config) => {
                        const [leaking, own] = config.spec!.bgp!.routers!;
                        config.spec!.bgp!.routers = [{ ...own, prefixes: leaking.prefixes, neighbors: leaking.neighbors, imports: [] }];
                    });
                capture.bgpSessionStates.forEach((session) => { session.status!.vrf = ADVERTISED_VRF; });
            },
        })!;
        expect(bgp.leaked).toBe(false);
        expect(bgp.peers[0]).toEqual(expect.objectContaining({ sessionVrf: ADVERTISED_VRF, bgpStatus: 'Established' }));
        expect(bgp.health).toBe('established');
    });

    it('narrows a shared router\'s prefixes to the network\'s own subnets', () => {
        const bgp = bgpOf(ADVERTISED_VRF, {
            vary: (capture) => capture.frrConfigurations.forEach((config) => {
                const router = config.spec?.bgp?.routers?.[0];
                if (!router?.neighbors) return;
                router.prefixes = ['10.65.0.0/24', '10.66.0.0/24'];
                router.neighbors[0].toAdvertise = { allowed: { mode: 'all' } };
            }),
        })!;
        expect(bgp.prefixes).toEqual(['10.65.0.0/24']);
    });

    it.each([
        ['Connect', undefined, 'down'],
        ['Idle', undefined, 'down'],
        ['Established', 'down', 'down'],
        ['Established', 'up', 'established'],
    ])('with bgpStatus %s and bfdStatus %s is %s', (bgpStatus, bfdStatus, health) => {
        expect(bgpOf(ADVERTISED_VRF, { bgpStatus, bfdStatus })!.health).toBe(health);
    });

    it('is unknown when the peer has no BGPSessionState', () => {
        const bgp = bgpOf(ADVERTISED_VRF, { vary: (capture) => { capture.bgpSessionStates = []; } })!;
        expect(bgp.health).toBe('unknown');
        expect(bgp.frrPod).toBeUndefined();
    });

    it('is not-configured when no generated FRRConfiguration of this node names the VRF', () => {
        const bgp = bgpOf(ADVERTISED_VRF, {
            vary: (capture) => {
                capture.frrConfigurations = capture.frrConfigurations
                    .filter((config) => config.spec?.nodeSelector?.matchLabels?.['kubernetes.io/hostname'] !== BGP_NODE);
            },
        })!;
        expect(bgp.advertised).toBe(false);
        expect(bgp.health).toBe('not-configured');
        expect(bgp.peers).toEqual([]);
    });
});

describe('degrading (ovn-recon-az0.2 item 4)', () => {
    it.each(['forbidden', 'absent', 'loading', 'error'] as const)(
        'falls back to "selected by a RouteAdvertisements" when FRRConfigurations are %s', (status) => {
            const bgp = bgpOf(ADVERTISED_VRF, { frrConfigurations: status, bgpSessionStates: status })!;
            expect(bgp.health).toBe('not-visible');
            expect(bgp.advertised).toBe(false);
            expect(bgp.routeAdvertisements.map((entry) => entry.name)).toEqual(['default']);
            expect(bgpOf(PLAIN_VRF, { frrConfigurations: status, bgpSessionStates: status })).toBeUndefined();
        });

    it('keeps the peers and says the sessions are not visible when only BGPSessionStates are forbidden', () => {
        const bgp = bgpOf(ADVERTISED_VRF, { bgpSessionStates: 'forbidden' })!;
        expect(bgp.advertised).toBe(true);
        expect(bgp.health).toBe('not-visible');
        expect(bgp.peers).toEqual([expect.objectContaining({ address: '192.0.2.1', session: undefined })]);
    });

    it('treats a view that watches no FRR-K8s as not visible', () => {
        const input = bgpNodeInput();
        expect(vrfBgp({ vrfName: ADVERTISED_VRF, node: BGP_NODE, network: NETWORK }, input, NO_BGP_SOURCES)!.health)
            .toBe('not-visible');
        expect(vrfBgp({ vrfName: ADVERTISED_VRF, node: BGP_NODE, network: NETWORK }, input)!.health).toBe('not-visible');
    });
});

describe('the VRF drawer\'s BGP section', () => {
    it('lists the ASN, prefixes, peers, the leak, the configurations and the FRR pod', () => {
        const facts = vrfBgpFacts(bgpOf(ADVERTISED_VRF));
        expect(facts.every((fact) => fact.section === 'BGP')).toBe(true);
        expect(byLabel(facts, 'Status')?.value).toBe('Advertised over BGP; every session is Established');
        expect(byLabel(facts, 'Local ASN')?.value).toBe('65002');
        expect(texts(byLabel(facts, 'Prefixes Advertised'))).toEqual(['10.65.0.0/24']);
        // BFD is N/A in the capture, so it is left out.
        expect(texts(byLabel(facts, 'Peers'))).toEqual(['192.0.2.1 (AS 65001): Established']);
        expect(byLabel(facts, 'Session VRF')?.value).toContain('runs in the default VRF');
        expect(byLabel(facts, 'Route Advertisements')?.value).toEqual([{
            text: 'default', detail: '(Accepted; advertises PodNetwork; targetVRF not set)',
            ref: { apiVersion: 'k8s.ovn.org/v1', kind: 'RouteAdvertisements', name: 'default' },
        }]);
        expect(byLabel(facts, 'FRRConfiguration')?.value).toEqual([
            {
                text: 'edge-router', detail: '(source)',
                ref: { apiVersion: 'frrk8s.metallb.io/v1beta1', kind: 'FRRConfiguration', namespace: 'openshift-frr-k8s', name: 'edge-router' },
            },
            {
                text: 'ovnk-generated-7hmsh', detail: '(generated for this node)',
                ref: { apiVersion: 'frrk8s.metallb.io/v1beta1', kind: 'FRRConfiguration', namespace: 'openshift-frr-k8s', name: 'ovnk-generated-7hmsh' },
            },
        ]);
        expect(byLabel(facts, 'FRR Pod')?.value).toEqual([{
            text: 'frr-k8s-aaaaa', target: { type: 'pod-terminal', namespace: 'openshift-frr-k8s', name: 'frr-k8s-aaaaa' },
        }]);
        expect(byLabel(facts, 'Session State')).toBeUndefined();
    });

    it('shows BFD when the neighbour has a profile', () => {
        const facts = vrfBgpFacts(bgpOf(ADVERTISED_VRF, { bfdStatus: 'up' }));
        expect(texts(byLabel(facts, 'Peers'))).toEqual(['192.0.2.1 (AS 65001): Established, BFD up']);
    });

    it('says session state is not visible when the watches are forbidden', () => {
        const facts = vrfBgpFacts(bgpOf(ADVERTISED_VRF, { frrConfigurations: 'forbidden', bgpSessionStates: 'forbidden' }));
        expect(byLabel(facts, 'Status')?.value).toBe('Selected by a RouteAdvertisements; BGP session state is not visible');
        expect(byLabel(facts, 'Session State')?.value).toBe(
            'Not visible. You may not read FRRConfiguration in openshift-frr-k8s. '
            + 'You may not read BGPSessionState in openshift-frr-k8s.');
        expect(texts(byLabel(facts, 'Route Advertisements'))).toEqual(['default']);
        expect(byLabel(facts, 'Peers')).toBeUndefined();
        expect(byLabel(facts, 'FRR Pod')).toBeUndefined();
    });

    it('has nothing for an unadvertised VRF', () => {
        expect(vrfBgpFacts(bgpOf(PLAIN_VRF))).toEqual([]);
    });
});

describe('networkBgpSummary', () => {
    it('names the VRFs a network may have without a NodeNetworkState', () => {
        expect(vrfNamesOfNetwork(NETWORK, bgpNodeInput())).toEqual(['mp5-udn-vrf']);
        expect(vrfNamesOfNetwork({ kind: 'cudn', name: PLAIN_VRF }, bgpNodeInput())).toEqual([PLAIN_VRF]);
    });

    it('says who advertises the network, to whom, and on how many nodes it is established', () => {
        const input = bgpNodeInput();
        const summary = networkBgpSummary(NETWORK, input, input.bgp)!;
        expect(summary.nodes).toEqual(['master-1', 'worker-1', 'worker-2']);
        expect(summary.text).toBe(
            'Advertised by RouteAdvertisements default to peer 192.0.2.1 (AS 65001): 3 of 3 nodes established.');
    });

    it('counts a node whose session is not Established out', () => {
        const input = bgpNodeInput({ bgpStatus: 'Connect' });
        expect(networkBgpSummary(NETWORK, input, input.bgp)!.text).toMatch(/: 2 of 3 nodes established\.$/);
    });

    it('degrades with the sources', () => {
        const input = bgpNodeInput();
        const capture = loadFrrCapture();
        expect(networkBgpSummary(NETWORK, input, bgpSourcesOf(capture, { bgpSessionStates: 'forbidden' }))!.text).toBe(
            'Advertised by RouteAdvertisements default to peer 192.0.2.1 (AS 65001) from 3 nodes; session state is not visible.');
        expect(networkBgpSummary(NETWORK, input, NO_BGP_SOURCES)!.text).toBe(
            'Advertised by RouteAdvertisements default; BGP configuration and session state are not visible.');
    });

    it('is absent for a network nothing advertises', () => {
        const input = bgpNodeInput();
        expect(networkBgpSummary({ kind: 'cudn', name: PLAIN_VRF }, input, input.bgp)).toBeUndefined();
    });
});
