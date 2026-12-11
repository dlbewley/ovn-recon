import { buildGraphContext } from '../topology/context';
import { vrfBgpInContext } from '../topology/bgp';
import { vrfBgpFacts } from '../topology/bgpFacts';
import type { Fact, FactItem } from '../topology/types';
import { bgpSessionNotEstablished } from '../insights/rules/bgpSessionNotEstablished';
import { physicalContext } from '../insights/testing';
import type { BgpAdvertisedRoute, FrrBgpResponse } from '../types';
import { isEvpnNetwork, networkBgpSummary, vrfBgp } from './bgpModel';
import { MIXED_VRF_NAMES, mixedNodeInput, MixedNodeOptions } from './bgpTesting';
import type { NodeRoutingRuntime } from './nodeRouting';

/**
 * The BGP model over the mixed capture (ovn-recon-az0.13): VRF-lite, leaked and EVPN
 * side by side on worker-1. The EVPN network's generated FRRConfiguration names no
 * VRF; it is tied to the network by its RouteAdvertisements label (ovn-recon-az0.7).
 */

const EVPN_PEER = '192.0.2.160';

const bgpOf = (vrfName: string, options: MixedNodeOptions = {}) => {
    const ctx = buildGraphContext(mixedNodeInput(options));
    return vrfBgpInContext(ctx.interfaces.find((iface) => iface.name === vrfName)!, ctx);
};

const findingSubjects = (options: MixedNodeOptions = {}): string[] =>
    bgpSessionNotEstablished.evaluate(physicalContext(mixedNodeInput(options)))
        .map((finding) => (finding.subject.kind === 'graph-node' ? finding.subject.graphNodeId : ''));

const byLabel = (facts: Fact[], label: string): Fact | undefined => facts.find((fact) => fact.label === label);
const texts = (fact: Fact | undefined): string[] => (fact?.value as FactItem[]).map((item) => item.text);

describe('an EVPN network\'s VRF (ovn-recon-az0.7)', () => {
    it('knows the network is carried over EVPN', () => {
        const input = mixedNodeInput();
        expect(isEvpnNetwork({ kind: 'cudn', name: 'purple-net' }, input)).toBe(true);
        expect(isEvpnNetwork({ kind: 'cudn', name: 'green-net' }, input)).toBe(false);
    });

    it('is tied to the configuration generated for its RouteAdvertisements, though no router names the VRF', () => {
        const bgp = bgpOf('purple-net')!;
        expect(bgp.advertised).toBe(true);
        expect(bgp.evpn).toBe(true);
        expect(bgp.leaked).toBe(false);
        expect(bgp.generated.map((entry) => entry.routeAdvertisement)).toEqual(['purple-net']);
        expect(bgp.localAsn).toBe(64512);
    });

    it('takes the peer from the default-VRF router and its session from the default VRF', () => {
        const bgp = bgpOf('purple-net')!;
        expect(bgp.peers.map((peer) => [peer.address, peer.asn, peer.sessionVrf, peer.bgpStatus]))
            .toEqual([[EVPN_PEER, 64513, undefined, 'Established']]);
        expect(bgp.health).toBe('established');
    });

    it('keeps the VTEP prefix apart from the network\'s own', () => {
        const bgp = bgpOf('purple-net')!;
        expect(bgp.prefixes).toEqual([]);
        expect(bgp.underlayPrefixes).toEqual(['192.0.2.99/32']);
    });

    it('is down when that session is not Established, and the finding fires', () => {
        const options = { session: { peer: EVPN_PEER, bgpStatus: 'Connect' } };
        expect(bgpOf('purple-net', options)!.health).toBe('down');
        expect(findingSubjects(options)).toContain('vrf:purple-net');
    });

    it('is not-configured without a configuration generated for its RouteAdvertisements', () => {
        const bgp = bgpOf('purple-net', {
            vary: (capture) => {
                capture.frrConfigurations = capture.frrConfigurations
                    .filter((config) => config.metadata?.labels?.['k8s.ovn.org/route-advertisements'] !== 'purple-net');
            },
        })!;
        expect(bgp.advertised).toBe(false);
        expect(bgp.health).toBe('not-configured');
    });

    it('does not take another network\'s default-VRF configuration for its own', () => {
        // green-net's configuration also has a default-VRF router; only the label ties one to purple-net.
        const bgp = bgpOf('purple-net')!;
        expect(bgp.peers.map((peer) => peer.address)).not.toContain('192.0.2.1');
    });

    it('says EVPN, not leaked, in the drawer', () => {
        const facts = vrfBgpFacts(bgpOf('purple-net'));
        expect(byLabel(facts, 'Status')?.value).toBe('Advertised over BGP; every session is Established');
        expect(byLabel(facts, 'Session VRF')?.value).toMatch(/default VRF, not in purple-net: this network is carried over EVPN/);
        expect(texts(byLabel(facts, 'Underlay Prefixes'))).toEqual(['192.0.2.99/32']);
        expect(byLabel(facts, 'Prefixes Advertised')).toBeUndefined();
    });

    it('is summarised on the network as advertised over EVPN', () => {
        const input = mixedNodeInput();
        expect(networkBgpSummary({ kind: 'cudn', name: 'purple-net' }, input, input.bgp)!.text).toBe(
            'Advertised over EVPN by RouteAdvertisements purple-net to peer 192.0.2.160 (AS 64513): 1 of 1 node established.');
    });
});

describe('the unicast shapes of the same capture', () => {
    it('reads each VRF-lite VRF from its own router and session', () => {
        const states = ['blue-net', 'red-net', 'orange-net', 'black-net'].map((name) => {
            const bgp = bgpOf(name)!;
            return [name, bgp.evpn, bgp.leaked, bgp.peers.map((peer) => peer.sessionVrf), bgp.health];
        });
        expect(states).toEqual([
            ['blue-net', false, false, ['blue-net'], 'established'],
            ['red-net', false, false, ['red-net'], 'down'],
            ['orange-net', false, false, ['orange-net'], 'established'],
            ['black-net', false, false, ['black-net'], 'established'],
        ]);
    });

    it('reads the leaked network as leaked, with the peer of the importing router', () => {
        const bgp = bgpOf('green-net')!;
        expect([bgp.evpn, bgp.leaked, bgp.health]).toEqual([false, true, 'established']);
        expect(bgp.peers.map((peer) => peer.address)).toEqual(['192.0.2.1']);
        expect(bgp.underlayPrefixes).toEqual([]);
    });

    it('fires the session finding for the VRF-lite VRF whose session is Active, and no other', () => {
        expect(findingSubjects()).toEqual(['vrf:red-net']);
    });
});

describe('the leaked network\'s EgressIPs (ovn-recon-az0.9)', () => {
    const GREEN_EGRESS_IPS = ['192.0.2.230/32', '192.0.2.231/32'];

    /** FRR's answer for worker-1, advertising to the leaked network's peer what `advertised` lists. */
    const runtimeAdvertising = (advertised: string[]): NodeRoutingRuntime => ({
        bgp: {
            metadata: {} as FrrBgpResponse['metadata'],
            warnings: [],
            available: true,
            vrfs: [{
                name: 'default',
                peers: [{
                    address: '192.0.2.1', addressFamily: 'ipv4Unicast', remoteAs: 64510, localAs: 64512,
                    state: 'Established', advertised: advertised.map((prefix) => ({ prefix } as BgpAdvertisedRoute)),
                }],
                routes: [],
                totalRoutes: 0,
            }],
        },
    });

    it('keeps them apart from the network\'s own prefix', () => {
        const bgp = bgpOf('green-net')!;
        expect(bgp.prefixes).toEqual(['10.56.4.0/24']);
        expect(bgp.egressIps).toEqual(GREEN_EGRESS_IPS.map((prefix) => ({
            prefix, interface: 'br-ex', routeAdvertisement: 'green-net', sharedWith: [],
        })));
        expect(bgp.peers.map((peer) => [peer.address, peer.prefixes, peer.egressIpPrefixes]))
            .toEqual([['192.0.2.1', ['10.56.4.0/24'], GREEN_EGRESS_IPS]]);
    });

    it('are claimed by no other VRF', () => {
        MIXED_VRF_NAMES.filter((name) => name !== 'green-net').forEach((name) => {
            expect([name, bgpOf(name)!.egressIps]).toEqual([name, []]);
        });
    });

    it('leave the other VRFs\' prefixes as they were', () => {
        expect(['blue-net', 'red-net', 'orange-net', 'black-net', 'purple-net'].map((name) => bgpOf(name)!.prefixes))
            .toEqual([['10.56.0.0/23'], ['10.56.2.0/23'], ['10.56.8.0/24'], ['10.56.10.0/23'], []]);
    });

    it('do not take the MetalLB FRRConfiguration\'s prefixes on the same router and peer', () => {
        const bgp = bgpOf('green-net')!;
        const all = [...bgp.prefixes, ...bgp.egressIps.map((entry) => entry.prefix)];
        expect(all).not.toContain('10.56.6.0/24');
        expect(all).not.toContain('10.56.7.0/24');
        expect(bgp.generated.map((entry) => entry.name)).not.toContain('metallb-worker-1');
    });

    it('are not told apart when the RouteAdvertisements does not advertise EgressIP', () => {
        const bgp = bgpOf('green-net', {
            vary: (capture) => {
                capture.routeAdvertisements.find((ra) => ra.metadata?.name === 'green-net')!.spec!.advertisements = ['PodNetwork'];
            },
        })!;
        expect(bgp.egressIps).toEqual([]);
        expect(bgp.prefixes).toEqual(['10.56.4.0/24']);
    });

    it('are not told apart without the node\'s host interfaces', () => {
        const input = mixedNodeInput();
        const bgp = vrfBgp({ vrfName: 'green-net', node: 'worker-1', network: { kind: 'cudn', name: 'green-net' } }, input, input.bgp)!;
        expect(bgp.egressIps).toEqual([]);
        expect(bgp.prefixes).toEqual(['10.56.4.0/24']);
    });

    it('say so when the RouteAdvertisements also advertises another network', () => {
        const bgp = bgpOf('green-net', {
            vary: (capture) => {
                const nad = capture.networkAttachmentDefinitions.find((entry) => entry.metadata?.name === 'blue-net')!;
                nad.metadata!.annotations!['k8s.ovn.org/route-advertisements'] = '["blue-net","green-net"]';
            },
        })!;
        expect(bgp.egressIps.map((entry) => entry.sharedWith)).toEqual([['blue-net'], ['blue-net']]);
        expect(texts(byLabel(vrfBgpFacts(bgp), 'EgressIP Prefixes'))).toEqual(GREEN_EGRESS_IPS);
        expect((byLabel(vrfBgpFacts(bgp), 'EgressIP Prefixes')?.value as FactItem[])[0].detail)
            .toMatch(/RouteAdvertisements green-net also advertises blue-net, so which network's EgressIP this is cannot be told/);
    });

    it('have their own row in the drawer', () => {
        const facts = vrfBgpFacts(bgpOf('green-net'));
        expect(texts(byLabel(facts, 'Prefixes Advertised'))).toEqual(['10.56.4.0/24']);
        const row = byLabel(facts, 'EgressIP Prefixes')!;
        expect(row.provenance).toBe('inferred');
        expect(row.hint).toMatch(/advertises EgressIP/);
        expect((row.value as FactItem[]).map((item) => [item.text, item.detail]))
            .toEqual(GREEN_EGRESS_IPS.map((prefix) => [prefix, '(on br-ex\'s subnet)']));
        expect(byLabel(vrfBgpFacts(bgpOf('blue-net')), 'EgressIP Prefixes')).toBeUndefined();
        expect(byLabel(vrfBgpFacts(bgpOf('purple-net')), 'EgressIP Prefixes')).toBeUndefined();
    });

    it('are checked against what FRR sent, as the network\'s prefixes are', () => {
        const facts = vrfBgpFacts(bgpOf('green-net'), runtimeAdvertising(['10.56.4.0/24', '192.0.2.230/32']));
        expect((byLabel(facts, 'Prefixes Sent')?.value as FactItem[]).map((item) => [item.text, item.detail])).toEqual([
            ['10.56.4.0/24', '(sent to 192.0.2.1)'],
            ['192.0.2.230/32', '(EgressIP; sent to 192.0.2.1)'],
            ['192.0.2.231/32', '(EgressIP; not sent to any peer)'],
        ]);
    });

    it('leave the network summary as it was', () => {
        const input = mixedNodeInput();
        expect(networkBgpSummary({ kind: 'cudn', name: 'green-net' }, input, input.bgp)!.text).toBe(
            'Advertised by RouteAdvertisements green-net to peer 192.0.2.1 (AS 64510): 1 of 1 node established.');
    });
});

describe('the rest of the generated configuration in the drawer (ovn-recon-az0.10)', () => {
    const factsOf = (vrfName: string, options: MixedNodeOptions = {}) => vrfBgpFacts(bgpOf(vrfName, options));
    const details = (fact: Fact | undefined): (string | undefined)[] => (fact?.value as FactItem[]).map((item) => item.detail);

    it('shows the import of the default VRF into the leaked network\'s VRF', () => {
        expect(bgpOf('green-net')!.importsInto).toEqual(['default']);
        expect(byLabel(factsOf('green-net'), 'Routes Imported')?.value).toBe(
            'The routes of the default VRF are imported into green-net (import vrf): '
            + 'this is how what the peer advertises reaches this VRF.');
    });

    it.each(['blue-net', 'red-net', 'orange-net', 'black-net', 'purple-net'])('%s imports nothing', (name) => {
        expect(bgpOf(name)!.importsInto).toEqual([]);
        expect(byLabel(factsOf(name), 'Routes Imported')).toBeUndefined();
    });

    it('shows targetVRF beside each RouteAdvertisements, as written', () => {
        expect(details(byLabel(factsOf('blue-net'), 'Route Advertisements')))
            .toEqual(['(Accepted; advertises PodNetwork; targetVRF auto)']);
        expect(details(byLabel(factsOf('green-net'), 'Route Advertisements')))
            .toEqual(['(Accepted; advertises PodNetwork, EgressIP; targetVRF not set)']);
        expect(details(byLabel(factsOf('purple-net'), 'Route Advertisements')))
            .toEqual(['(Accepted; advertises PodNetwork; targetVRF auto)']);
    });

    it('shows what each peer may teach the router', () => {
        expect(texts(byLabel(factsOf('blue-net'), 'Accepted From Peers'))).toEqual(['198.51.100.1: all routes']);
        expect(texts(byLabel(factsOf('green-net'), 'Accepted From Peers'))).toEqual(['192.0.2.1: all routes']);
        expect(texts(byLabel(factsOf('purple-net'), 'Accepted From Peers')))
            .toEqual(['192.0.2.160: 192.0.2.99/32 (ge 32, le 32)']);
    });

    it('says nothing is accepted from a neighbour with no toReceive', () => {
        const facts = factsOf('blue-net', {
            vary: (capture) => capture.frrConfigurations.forEach((config) => (config.spec?.bgp?.routers ?? [])
                .forEach((router) => (router.neighbors ?? []).forEach((neighbor) => { delete neighbor.toReceive; }))),
        });
        expect(texts(byLabel(facts, 'Accepted From Peers'))).toEqual(['198.51.100.1: nothing']);
    });

    it('carries the raw configuration verbatim, for an expander', () => {
        const [item] = byLabel(factsOf('blue-net'), 'Raw Configuration')?.value as FactItem[];
        expect(item.text).toMatch(/^ovnk-generated-\S+: 6 lines$/);
        expect(item.code).toBe([
            'router bgp 64512 vrf blue-net',
            ' address-family ipv4 unicast',
            '  neighbor 198.51.100.1 allowas-in origin',
            ' exit-address-family',
            'exit',
            '!',
        ].join('\n'));
    });

    it('has no raw configuration row for a configuration without one', () => {
        const facts = factsOf('blue-net', {
            vary: (capture) => capture.frrConfigurations.forEach((config) => { if (config.spec?.raw) delete config.spec.raw; }),
        });
        expect(byLabel(facts, 'Raw Configuration')).toBeUndefined();
    });
});
