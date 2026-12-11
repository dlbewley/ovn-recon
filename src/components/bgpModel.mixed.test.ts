import { buildGraphContext } from '../topology/context';
import { vrfBgpInContext } from '../topology/bgp';
import { vrfBgpFacts } from '../topology/bgpFacts';
import type { Fact, FactItem } from '../topology/types';
import { bgpSessionNotEstablished } from '../insights/rules/bgpSessionNotEstablished';
import { physicalContext } from '../insights/testing';
import { isEvpnNetwork, networkBgpSummary } from './bgpModel';
import { mixedNodeInput, MixedNodeOptions } from './bgpTesting';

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
