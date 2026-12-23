import * as fs from 'fs';
import * as path from 'path';

import { parseRawEvpnVnis } from '../components/bgpModel';
import { mixedNodeInput, MixedNodeOptions } from '../components/bgpTesting';
import { NodeRoutingRuntime, nodeRoutingRuntime } from '../components/nodeRouting';
import type { FrrBgpResponse } from '../types';
import { vrfBgpInContext } from './bgp';
import { vrfBgpFacts } from './bgpFacts';
import { buildGraphContext } from './context';
import { vrfEvpnFacts, vrfEvpnInContext } from './evpn';
import { nodeKindRegistry } from './registry';
import type { Fact, FactItem } from './types';

/**
 * The VRF drawer's EVPN section (ovn-recon-az0.8), over the mixed capture: purple-net
 * is an EVPN MAC-VRF (VNI 300, route target 64513:300, VTEP purple-net-vtep at
 * 192.0.2.99 on br-ex); the other five VRFs are not EVPN.
 */

const of = (vrfName: string, options: MixedNodeOptions = {}) => {
    const ctx = buildGraphContext(mixedNodeInput(options));
    const vrf = ctx.interfaces.find((iface) => iface.name === vrfName)!;
    const bgp = vrfBgpInContext(vrf, ctx);
    const evpn = vrfEvpnInContext(vrf, ctx);
    return { ctx, vrf, bgp, evpn, facts: vrfEvpnFacts(evpn, bgp), bgpFacts: vrfBgpFacts(bgp, undefined, evpn) };
};
const byLabel = (facts: Fact[], label: string): Fact | undefined => facts.find((fact) => fact.label === label);
const items = (fact: Fact | undefined): FactItem[] => fact?.value as FactItem[];

/** The capture with the raw stanza naming another VNI or route target. */
const rawOf = (vni: number, target: string): MixedNodeOptions['vary'] => (capture) => {
    capture.frrConfigurations.forEach((config) => {
        const raw = config.spec?.raw;
        if (raw?.rawConfig) raw.rawConfig = raw.rawConfig.replace(/vni 300/, `vni ${vni}`).replace(/64513:300/g, target);
    });
};

describe('parseRawEvpnVnis', () => {
    it('reads vni and route-target lines under address-family l2vpn evpn, and nothing else', () => {
        expect(parseRawEvpnVnis([
            'router bgp 64512',
            ' address-family ipv4 unicast',
            '  vni 1',
            ' exit-address-family',
            ' address-family l2vpn evpn',
            '  neighbor 192.0.2.160 activate',
            '  advertise-all-vni',
            '  vni 300',
            '   route-target import 64513:300',
            '   route-target export 64513:301',
            '  exit-vni',
            '  vni 400',
            '   route-target both 64513:400',
            '  exit-vni',
            ' exit-address-family',
        ].join('\n'))).toEqual([
            { vni: 300, importTargets: ['64513:300'], exportTargets: ['64513:301'] },
            { vni: 400, importTargets: ['64513:400'], exportTargets: ['64513:400'] },
        ]);
        expect(parseRawEvpnVnis(undefined)).toEqual([]);
    });
});

describe('the EVPN network\'s VRF', () => {
    it('reads the VNI, route target and VLAN of its MAC-VRF', () => {
        expect(of('purple-net').evpn!.vrfs).toEqual([{ kind: 'MAC-VRF', vni: 300, routeTarget: '64513:300', vid: 3 }]);
        expect(items(byLabel(of('purple-net').facts, 'EVPN VRFs'))).toEqual([
            { text: 'MAC-VRF VNI 300 (RT 64513:300)', detail: 'VLAN 3 on the EVPN bridge' },
        ]);
    });

    it('names the VTEP, its address on the node, the interface holding it and its devices', () => {
        const { evpn, facts } = of('purple-net');
        expect(evpn).toEqual(expect.objectContaining({
            vtepName: 'purple-net-vtep', address: '192.0.2.99', addressBasis: 'vxlan-local', holder: 'br-ex',
            vxlan: 'evx4.bec79cb6', bridge: 'evbr.bec79cb6',
        }));
        expect(items(byLabel(facts, 'VTEP'))).toEqual([
            {
                text: 'purple-net-vtep',
                ref: { apiVersion: 'k8s.ovn.org/v1', kind: 'VTEP', name: 'purple-net-vtep' },
                detail: 'Accepted; mode Unmanaged; CIDRs 192.0.2.99/32'
            },
            { text: 'Address on this node: 192.0.2.99', detail: 'held by br-ex', node: 'iface:br-ex' },
            { text: 'VXLAN device: evx4.bec79cb6', node: 'iface:evx4.bec79cb6' },
            { text: 'EVPN bridge: evbr.bec79cb6', node: 'iface:evbr.bec79cb6' },
        ]);
    });

    it('links the SVI the VRF holds and shows its state', () => {
        expect(items(byLabel(of('purple-net').facts, 'SVI'))).toEqual([
            { text: 'svl2-purple-net', node: 'iface:svl2-purple-net', detail: 'state down; VLAN 3' },
        ]);
    });

    it('says the raw stanza matches the network', () => {
        expect(items(byLabel(of('purple-net').facts, 'FRR EVPN Configuration'))).toEqual([
            { text: 'vni 300, route-target import 64513:300, export 64513:300', detail: 'Matches the network\'s MAC-VRF' },
        ]);
    });

    it('says they disagree when the raw stanza names another VNI', () => {
        const fact = byLabel(of('purple-net', { vary: rawOf(301, '64513:300') }).facts, 'FRR EVPN Configuration');
        expect(items(fact)).toEqual([
            {
                text: 'vni 301, route-target import 64513:300, export 64513:300',
                detail: '⚠ Disagrees with the network, which declares MAC-VRF VNI 300'
            },
            { text: 'MAC-VRF VNI 300 is not in the raw configuration', detail: '⚠ The network declares it' },
        ]);
    });

    it('says so when only the route target differs', () => {
        const fact = byLabel(of('purple-net', { vary: rawOf(300, '64513:999') }).facts, 'FRR EVPN Configuration');
        expect(items(fact)[0].detail).toBe('⚠ VNI matches the network\'s MAC-VRF, but its route target is 64513:300');
    });

    it('marks the configured /32 as the VTEP\'s address', () => {
        expect(items(byLabel(of('purple-net').bgpFacts, 'Underlay Prefixes'))).toEqual([
            { text: '192.0.2.99/32', detail: '(VTEP address (underlay) of purple-net-vtep, held by br-ex)' },
        ]);
    });

    it('says the EVPN routes themselves are not listed', () => {
        expect(byLabel(of('purple-net').facts, 'Transport')?.value).toMatch(/advertised as EVPN routes .* not listed here/);
    });

    it('still describes the network without the FRR sources, leaving the raw comparison out', () => {
        const ctx = buildGraphContext({ ...mixedNodeInput(), bgp: undefined });
        const vrf = ctx.interfaces.find((iface) => iface.name === 'purple-net')!;
        const facts = vrfEvpnFacts(vrfEvpnInContext(vrf, ctx), vrfBgpInContext(vrf, ctx));
        expect(facts.map((fact) => fact.label)).toEqual(['Transport', 'EVPN VRFs', 'VTEP', 'SVI']);
    });

    it('draws the section in the VRF drawer after BGP', () => {
        const { ctx, vrf } = of('purple-net');
        const sections = nodeKindRegistry.vrf.facts!({ raw: vrf } as never, ctx)
            .map((fact) => fact.section).filter(Boolean);
        expect([...new Set(sections)]).toEqual(['BGP', 'EVPN']);
    });
});

/**
 * What FRR reports (ovn-recon-az0.12): the collector's answer for the same node, built
 * from the two vtysh answers kept beside the capture.
 */
interface VtyshPeer {
    remoteAs: number; localAs: number; state: string; peerUptimeMsec: number;
    pfxRcd: number; pfxSnt: number; connectionsDropped: number;
}
interface VtyshVni {
    vni: number; type: string; vxlanIf: string; tenantVrf: string;
    numMacs: number; numArpNd: number; remoteVteps: string[];
}
const vtysh = JSON.parse(fs.readFileSync(
    path.join(__dirname, '../../test/fixtures/frr/mixed-vrf-lite-leaked-evpn.vtysh.json'), 'utf8',
)) as {
    'show bgp l2vpn evpn summary json': { as: number; peers: Record<string, VtyshPeer> };
    'show evpn vni json': Record<string, VtyshVni>;
};

const frrAnswer = (vary: (answer: FrrBgpResponse) => void = () => undefined): FrrBgpResponse => {
    const summary = vtysh['show bgp l2vpn evpn summary json'];
    const answer: FrrBgpResponse = {
        metadata: { schemaVersion: 'v1alpha1', generatedAt: '2026-12-10T20:00:00Z', sourceHealth: 'healthy', nodeName: 'worker-1' },
        warnings: [],
        available: true,
        vrfs: [{
            name: 'default',
            localAs: summary.as,
            routes: [],
            totalRoutes: 0,
            peers: Object.entries(summary.peers).map(([address, peer]) => ({
                address,
                addressFamily: 'l2VpnEvpn',
                remoteAs: peer.remoteAs,
                localAs: peer.localAs,
                state: peer.state,
                uptimeMs: peer.peerUptimeMsec,
                prefixesReceived: peer.pfxRcd,
                prefixesSent: peer.pfxSnt,
                connectionsDropped: peer.connectionsDropped,
                advertised: [],
            })),
        }],
        evpnVnis: Object.values(vtysh['show evpn vni json']).map((vni) => ({
            vni: vni.vni,
            type: vni.type,
            vxlanInterface: vni.vxlanIf,
            tenantVrf: vni.tenantVrf,
            macs: vni.numMacs,
            arpNd: vni.numArpNd,
            remoteVteps: vni.remoteVteps,
        })),
    };
    vary(answer);
    return answer;
};

const runtimeFactsOf = (vrfName: string, runtime: NodeRoutingRuntime | undefined) => {
    const { evpn, bgp } = of(vrfName);
    return vrfEvpnFacts(evpn, bgp, runtime);
};
const live = (vary?: (answer: FrrBgpResponse) => void) => nodeRoutingRuntime({ bgp: frrAnswer(vary) });

describe('the EVPN network\'s VRF with the collector\'s read of FRR', () => {
    it('shows the l2vpn evpn session with what FRR counted', () => {
        const sessions = items(byLabel(runtimeFactsOf('purple-net', live()), 'EVPN Sessions'));
        expect(sessions).toEqual([{
            text: '192.0.2.160 (AS 64513): Established',
            detail: 'up 1h 41m, sent 6, received 1, dropped 0 times',
        }]);
    });

    it('shows the VNI whose tenant VRF is this VRF, with its counts and remote VTEPs', () => {
        const fact = byLabel(runtimeFactsOf('purple-net', live()), 'VNIs in FRR');
        expect(fact?.section).toBe('EVPN');
        expect(fact?.provenance).toBe('observed');
        expect(items(fact)).toEqual([{
            text: 'VNI 300 (L2): 2 MACs, 5 ARP/ND entries, remote VTEP 192.0.2.160',
            detail: 'on evx4.bec79cb6',
            node: 'iface:evx4.bec79cb6',
        }]);
    });

    it('ties a VNI to the VRF by tenantVrf, not by number', () => {
        const other = live((answer) => { answer.evpnVnis![0].tenantVrf = 'someone-else'; });
        const fact = byLabel(runtimeFactsOf('purple-net', other), 'VNIs in FRR');
        expect(items(fact)).toEqual([]);
        expect(fact?.emptyText).toBe('FRR reports no VNI for this VRF.');
    });

    it('marks a VNI the network does not declare, and one no other VTEP has joined', () => {
        const odd = live((answer) => { answer.evpnVnis![0].vni = 999; answer.evpnVnis![0].remoteVteps = []; });
        expect(items(byLabel(runtimeFactsOf('purple-net', odd), 'VNIs in FRR'))[0]).toMatchObject({
            text: 'VNI 999 (L2): 2 MACs, 5 ARP/ND entries, ⚠ no remote VTEP',
            detail: 'on evx4.bec79cb6; ⚠ the network declares no VRF with this VNI',
        });
    });

    it('takes a VNI with no tenant VRF by its number', () => {
        const bare = live((answer) => { delete answer.evpnVnis![0].tenantVrf; });
        expect(items(byLabel(runtimeFactsOf('purple-net', bare), 'VNIs in FRR'))).toHaveLength(1);
    });

    it('claims nothing about VNIs when the answer has no list', () => {
        const older = live((answer) => { delete answer.evpnVnis; });
        const facts = runtimeFactsOf('purple-net', older);
        expect(byLabel(facts, 'VNIs in FRR')).toBeUndefined();
        expect(byLabel(facts, 'EVPN Sessions')).toBeDefined();
    });

    it('says the EVPN state was not read when the collector could not run the commands', () => {
        const unread = live((answer) => {
            delete answer.evpnVnis;
            answer.vrfs[0].peers = [];
            answer.warnings = [{ code: 'EVPN_STATE_UNAVAILABLE', message: 'EVPN peers and VNIs could not be read: exit 1' }];
        });
        expect(byLabel(runtimeFactsOf('purple-net', unread), 'EVPN Runtime')?.value)
            .toBe('Not read. EVPN peers and VNIs could not be read: exit 1.');
    });

    it('says why when the BGP read failed', () => {
        const failed: NodeRoutingRuntime = { bgpProblem: 'Collector is not answering (HTTP 502)' };
        expect(byLabel(runtimeFactsOf('purple-net', failed), 'EVPN Runtime')?.value)
            .toBe('Not read. Collector is not answering (HTTP 502).');
    });

    it('keeps its present rows, and adds none, with the collector off', () => {
        const without = runtimeFactsOf('purple-net', undefined);
        expect(without).toEqual(of('purple-net').facts);
        expect(without.map((fact) => fact.label)).toEqual(['Transport', 'EVPN VRFs', 'VTEP', 'SVI', 'FRR EVPN Configuration']);
        expect(runtimeFactsOf('purple-net', live()).slice(0, without.length)).toEqual(without);
        // A node whose FRR was read and is not live adds nothing either.
        expect(runtimeFactsOf('purple-net', {})).toEqual(without);
    });

    it('adds nothing to a VRF whose network is not EVPN', () => {
        expect(runtimeFactsOf('red-net', live())).toEqual([]);
    });
});

describe('a VRF whose network is not EVPN', () => {
    it.each(['blue-net', 'red-net', 'orange-net', 'black-net', 'green-net'])('%s has no EVPN rows', (name) => {
        const { evpn, facts } = of(name);
        expect(evpn).toBeUndefined();
        expect(facts).toEqual([]);
    });
});
