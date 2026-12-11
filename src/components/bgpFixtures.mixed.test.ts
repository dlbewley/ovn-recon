/* eslint-disable @typescript-eslint/no-explicit-any */
import * as fs from 'fs';
import * as path from 'path';

import { loadMixedFrrCapture, loadMixedNns, loadMixedVtysh, MIXED_VRF_NAMES } from './bgpTesting';

/**
 * The mixed capture (ovn-recon-az0.13) checked against itself: the objects agree with
 * each other and nothing from the real cluster is left in the files. The model's
 * verdicts on these shapes are deliberately not asserted here.
 */

const FILES = [
    ['frr', 'mixed-vrf-lite-leaked-evpn.json'],
    ['frr', 'mixed-vrf-lite-leaked-evpn.vtysh.json'],
    ['nns', 'bgp-mixed-vrfs.json'],
];

// The real values are assembled from parts so that this file does not contain them.
const dots = (...octets: string[]) => octets.join('\\.');
const FORBIDDEN: Array<[string, RegExp]> = [
    ['real node name', new RegExp(['rod', 'erika'].join(''), 'i')],
    ['real node-name prefix of generated names', new RegExp(['rod', 'erika', '-'].join(''), 'i')],
    ['lab host name', new RegExp(['frr', 'stitch'].join('-'), 'i')],
    ['admin user', new RegExp(['ocp', 'admin'].join(''), 'i')],
    ['lab label', new RegExp(['ocp', 'network', 'demos'].join('-'), 'i')],
    ['real pod name', new RegExp(['2rx', 't7'].join(''))],
    ['real vxlan suffix', new RegExp(['bec79', 'cb6'].join(''))],
    ['real node network', new RegExp(`${dots('192', '168', '3')}\\.`)],
    ['real peer network', new RegExp(`${dots('10', '99')}\\.`)],
];

// Any MAC address must be a locally administered fake: 02:00:00:00:00:xx.
const MAC_PATTERN = new RegExp(`\\b(?:[0-9a-f]{2}:){5}[0-9a-f]{2}\\b`, 'gi');
const FAKE_MAC = new RegExp(['^02', '00', '00', '00', '00', '[0-9a-f]{2}$'].join(':'), 'i');
// The one other MAC-shaped value: the IEEE bridge group address a linux-bridge reports as group-addr.
// It is a protocol constant, not a host.
const BRIDGE_GROUP_ADDRESS = ['01', '80', 'c2', '00', '00', '00'].join(':');

// Untyped on purpose: the fixtures carry fields (targetVRF, raw, evpn) the plugin's types do not name.
const capture: Record<string, any[]> = loadMixedFrrCapture() as any;
const isGenerated = (c: any): boolean => Boolean(c.metadata?.labels?.['k8s.ovn.org/route-advertisements']);
const isMetallb = (c: any): boolean => c.metadata.name.startsWith('metallb-');
const generated: any[] = capture.frrConfigurations.filter(isGenerated);
const metallb: any[] = capture.frrConfigurations.filter((c: any) => !isGenerated(c) && isMetallb(c));
const sources: any[] = capture.frrConfigurations.filter((c: any) => !isGenerated(c) && !isMetallb(c));
const nns: any = loadMixedNns();
const NODE = nns.metadata!.name!;

const routersOf = (config: any): any[] => config.spec.bgp.routers;
const generatedFor = (ra: string): any => generated.find((c) => c.metadata!.labels!['k8s.ovn.org/route-advertisements'] === ra)!;

describe('mixed capture: object counts', () => {
    it('holds six of each kind', () => {
        expect(capture.routeAdvertisements.map((r) => r.metadata!.name).sort()).toEqual([...MIXED_VRF_NAMES].sort());
        expect(capture.clusterUserDefinedNetworks).toHaveLength(6);
        expect(capture.networkAttachmentDefinitions).toHaveLength(6);
        expect(generated).toHaveLength(6);
        expect(sources).toHaveLength(6);
        expect(metallb).toHaveLength(1);
        expect(capture.bgpSessionStates).toHaveLength(6);
        expect(capture.vteps).toHaveLength(1);
    });
});

describe('mixed capture: generated FRRConfigurations', () => {
    it.each(MIXED_VRF_NAMES)('%s: label, annotation, node selector and RouteAdvertisements agree', (name) => {
        const config = generatedFor(name);
        expect(config).toBeDefined();
        const [raName, sourceName, node] = config.metadata!.annotations!['k8s.ovn.org/route-advertisements'].split('/');
        expect(raName).toBe(name);
        expect(config.metadata!.labels!['k8s.ovn.org/route-advertisements']).toBe(raName);
        expect(node).toBe(NODE);
        expect(config.spec.nodeSelector).toEqual({ matchLabels: { 'kubernetes.io/hostname': NODE } });

        const ra = capture.routeAdvertisements.find((r) => r.metadata!.name === raName)!;
        expect(ra).toBeDefined();
        // The RouteAdvertisements' selector picks the user's source configuration.
        const source = sources.find((c) => c.metadata!.name === sourceName)!;
        expect(source).toBeDefined();
        Object.entries(ra.spec!.frrConfigurationSelector!.matchLabels!).forEach(([key, value]) => {
            expect(source.metadata!.labels![key]).toBe(value);
        });
        // The network it advertises carries the RouteAdvertisements in its NADs.
        const nad = capture.networkAttachmentDefinitions.find((n) => n.metadata!.name === name)!;
        expect(JSON.parse(nad.metadata!.annotations!['k8s.ovn.org/route-advertisements'])).toEqual([raName]);
    });

    it('names the node of the NodeNetworkState', () => {
        expect(NODE).toBe('worker-1');
    });
});

describe('mixed capture: NADs and CUDNs', () => {
    const cudnOf = (name: string): any => capture.clusterUserDefinedNetworks.find((c) => c.metadata!.name === name)!;
    const nadConfig = (name: string): any => JSON.parse(
        capture.networkAttachmentDefinitions.find((n) => n.metadata!.name === name)!.spec!.config as string);
    const subnetsOf = (cudn: any): string[] => {
        const layer = cudn.spec.network.layer2 ?? cudn.spec.network.layer3;
        return layer.subnets.map((s: any) => (typeof s === 'string' ? s : s.cidr));
    };

    it.each(MIXED_VRF_NAMES)('%s: the NAD config parses and agrees with the CUDN', (name) => {
        const cudn = cudnOf(name);
        const config = nadConfig(name);
        expect(config.topology).toBe(cudn.spec.network.topology.toLowerCase());
        expect(config.role).toBe('primary');
        expect(config.name).toBe(`cluster_udn_${name}`);
        const nad = capture.networkAttachmentDefinitions.find((n) => n.metadata!.name === name)!;
        expect(config.netAttachDefName).toBe(`${nad.metadata!.namespace}/${name}`);
        const layer = cudn.spec.network.layer2 ?? cudn.spec.network.layer3;
        if (cudn.spec.network.topology === 'Layer3') {
            // The NAD writes a Layer3 subnet as "<cidr>/<hostSubnet>".
            expect(config.subnets).toBe(layer.subnets.map((s: any) => `${s.cidr}/${s.hostSubnet}`).join(','));
        } else {
            expect(config.subnets).toBe(subnetsOf(cudn).join(','));
        }
    });

    it('has two Layer3 and four Layer2 networks, with a network ID and tunnel keys on each NAD', () => {
        const topologies = MIXED_VRF_NAMES.map((name) => nadConfig(name).topology);
        expect(topologies.filter((t) => t === 'layer3').sort()).toEqual(['layer3', 'layer3']);
        expect(topologies.filter((t) => t === 'layer2')).toHaveLength(4);
        const ids = capture.networkAttachmentDefinitions.map((n) => n.metadata!.annotations!['k8s.ovn.org/network-id']);
        expect(new Set(ids).size).toBe(6);
        capture.networkAttachmentDefinitions.forEach((n) => {
            expect(() => JSON.parse(n.metadata!.annotations!['k8s.ovn.org/tunnel-keys'])).not.toThrow();
        });
    });

    it('purple: the NAD\'s evpn block carries the CUDN\'s VTEP, VNI and route target, and the raw stanza agrees', () => {
        const cudn = cudnOf('purple-net');
        const config = nadConfig('purple-net');
        expect(config.transport).toBe('evpn');
        expect(config.evpn.vtep).toBe(cudn.spec.network.evpn.vtep);
        expect(config.evpn.macVRF.vni).toBe(cudn.spec.network.evpn.macVRF.vni);
        expect(config.evpn.macVRF.routeTarget).toBe(cudn.spec.network.evpn.macVRF.routeTarget);
        expect(typeof config.evpn.macVRF.vid).toBe('number');
        expect(config.mtu).toBe(cudn.spec.network.layer2.mtu);
        expect(config.reservedSubnets).toBe(cudn.spec.network.layer2.reservedSubnets.join(','));
        const raw: string = generatedFor('purple-net').spec.raw!.rawConfig!;
        expect(raw).toMatch(new RegExp(`^\\s*vni ${config.evpn.macVRF.vni}$`, 'm'));
        expect(raw).toContain(`route-target import ${config.evpn.macVRF.routeTarget}`);
        expect(raw).toContain(`route-target export ${config.evpn.macVRF.routeTarget}`);
    });
});

describe('mixed capture: the MetalLB-created FRRConfiguration', () => {
    const [config] = metallb;

    it('is not marked as generated by OVN-Kubernetes', () => {
        expect(config.metadata.name).toBe(`metallb-${NODE}`);
        expect(config.metadata.labels?.['k8s.ovn.org/route-advertisements']).toBeUndefined();
        expect(config.metadata.annotations?.['k8s.ovn.org/route-advertisements']).toBeUndefined();
        expect(config.metadata.name.startsWith('ovnk-generated-')).toBe(false);
        expect(config.spec.nodeSelector).toEqual({ matchLabels: { 'kubernetes.io/hostname': NODE } });
    });

    it('is a default-VRF router whose peer is also a neighbour of a generated default-VRF router', () => {
        const [router, ...rest] = routersOf(config);
        expect(rest).toHaveLength(0);
        expect(router.vrf).toBeUndefined();
        const [peer] = router.neighbors;
        expect(router.neighbors).toHaveLength(1);
        const generatedDefault = generated.flatMap((c) => routersOf(c))
            .filter((r) => r.vrf === undefined && (r.neighbors ?? []).some((n: any) => n.address === peer.address));
        expect(generatedDefault.length).toBeGreaterThan(0);
        // Its own prefixes are not any generated router's.
        const generatedPrefixes = generated.flatMap((c) => routersOf(c)).flatMap((r) => r.prefixes ?? []);
        router.prefixes.forEach((prefix: string) => expect(generatedPrefixes).not.toContain(prefix));
    });
});

describe('mixed capture: BGPSessionStates', () => {
    const neighbours = generated.flatMap((config) => routersOf(config).flatMap((router) =>
        (router.neighbors ?? []).map((neighbour: any) => ({ vrf: router.vrf ?? '', peer: neighbour.address }))));

    it('has one neighbour per session', () => {
        expect(neighbours).toHaveLength(capture.bgpSessionStates.length);
    });

    it.each([0, 1, 2, 3, 4, 5])('session %i matches a neighbour of a generated router', (index) => {
        const session = capture.bgpSessionStates[index];
        const labels = session.metadata!.labels!;
        expect(session.status!.node).toBe(NODE);
        expect(labels['frrk8s.metallb.io/node']).toBe(NODE);
        expect(labels['frrk8s.metallb.io/peer']).toBe(session.status!.peer);
        expect(session.metadata!.name!.startsWith(`${NODE}-`)).toBe(true);
        expect(neighbours).toContainEqual({ vrf: labels['frrk8s.metallb.io/vrf'], peer: session.status!.peer });
    });

    it('is Established everywhere but red-net, whose session is Active', () => {
        const byVrf = Object.fromEntries(capture.bgpSessionStates.map((s) => [
            s.metadata!.labels!['frrk8s.metallb.io/vrf'] || `default:${s.status!.peer}`, s.status!.bgpStatus,
        ]));
        expect(byVrf['red-net']).toBe('Active');
        expect(Object.entries(byVrf).filter(([, state]) => state !== 'Established').map(([key]) => key)).toEqual(['red-net']);
        expect(Object.keys(byVrf).filter((key) => key.startsWith('default:'))).toHaveLength(2);
    });
});

describe('mixed capture: the three shapes', () => {
    it('VRF-lite: one router per network, in its own VRF, with one peer', () => {
        ['blue-net', 'red-net', 'orange-net', 'black-net'].forEach((name) => {
            const routers = routersOf(generatedFor(name));
            expect(routers).toHaveLength(1);
            expect(routers[0].vrf).toBe(name);
            expect(routers[0].neighbors).toHaveLength(1);
            expect(routers[0].imports).toBeUndefined();
            expect(capture.routeAdvertisements.find((r) => r.metadata!.name === name)!.spec!.targetVRF).toBe('auto');
        });
    });

    it('leaked with EgressIP: a default router importing the VRF and a reverse-import router', () => {
        const ra = capture.routeAdvertisements.find((r) => r.metadata!.name === 'green-net')!;
        expect(ra.spec!.targetVRF).toBe('');
        expect(ra.spec!.advertisements).toEqual(['PodNetwork', 'EgressIP']);
        const [forward, reverse] = routersOf(generatedFor('green-net'));
        expect(forward.vrf).toBeUndefined();
        expect(forward.imports).toEqual([{ vrf: 'green-net' }]);
        expect(forward.prefixes).toHaveLength(3);
        expect(forward.prefixes.filter((prefix: string) => prefix.endsWith('/32'))).toHaveLength(2);
        expect(reverse.vrf).toBe('green-net');
        expect(reverse.imports).toEqual([{ vrf: 'default' }]);
        expect(reverse.neighbors).toBeUndefined();
    });

    it('EVPN: the VTEP /32 is the only prefix of the default router', () => {
        const [router, ...rest] = routersOf(generatedFor('purple-net'));
        expect(rest).toHaveLength(0);
        expect(router.vrf).toBeUndefined();
        expect(router.imports).toBeUndefined();
        const vtep = capture.vteps[0];
        expect(vtep.spec.cidrs).toHaveLength(1);
        expect(router.prefixes).toEqual(vtep.spec.cidrs);
        const cudn = capture.clusterUserDefinedNetworks.find((c) => c.metadata!.name === 'purple-net')! as any;
        expect(cudn.spec.network.transport).toBe('EVPN');
        expect(cudn.spec.network.evpn.vtep).toBe(vtep.metadata.name);
    });

    it('EVPN: the raw stanza carries the CUDN\'s VNI and route target', () => {
        const cudn = capture.clusterUserDefinedNetworks.find((c) => c.metadata!.name === 'purple-net')! as any;
        const { vni, routeTarget } = cudn.spec.network.evpn.macVRF;
        const raw: string = generatedFor('purple-net').spec.raw!.rawConfig!;
        expect(raw).toContain('address-family l2vpn evpn');
        expect(raw).toContain('advertise-all-vni');
        expect(raw).toMatch(new RegExp(`^\\s*vni ${vni}$`, 'm'));
        expect(raw).toContain(`route-target import ${routeTarget}`);
        expect(raw).toContain(`route-target export ${routeTarget}`);
    });
});

describe('mixed vtysh answers', () => {
    const vtysh = loadMixedVtysh();

    it('answers the two EVPN commands about the same VNI, VRF and peer', () => {
        expect(Object.keys(vtysh).sort()).toEqual(['show bgp l2vpn evpn summary json', 'show evpn vni json']);
        const cudn = capture.clusterUserDefinedNetworks.find((c) => c.metadata!.name === 'purple-net')! as any;
        const vni = vtysh['show evpn vni json'][String(cudn.spec.network.evpn.macVRF.vni)];
        expect(vni.tenantVrf).toBe('purple-net');
        const peer = capture.bgpSessionStates.find((s) => s.metadata!.labels!['frrk8s.metallb.io/vrf'] === ''
            && s.status!.peer === vni.remoteVteps[0])!;
        expect(peer).toBeDefined();
        expect(Object.keys(vtysh['show bgp l2vpn evpn summary json'].peers)).toEqual([peer.status!.peer]);
        expect(vni.vxlanIf).toMatch(/^evx4\.0{8}$/);
    });
});

describe('mixed NodeNetworkState', () => {
    const interfaces = nns.status!.currentState!.interfaces as any[];
    const routes = nns.status!.currentState!.routes!.running as any[];
    const vrfOf = (name: string): any => interfaces.find((i) => i.name === name && i.type === 'vrf');
    const networkId = (name: string): string =>
        capture.networkAttachmentDefinitions.find((n) => n.metadata!.name === name)!.metadata!.annotations!['k8s.ovn.org/network-id'];
    const addressesOf = (iface: any): string[] => (iface.ipv4?.address ?? []).map((a: any) => `${a.ip}/${a['prefix-length']}`);

    it.each(MIXED_VRF_NAMES)('%s: a VRF interface listing its ovn-k8s-mp port, with a route-table-id', (name) => {
        const vrf = vrfOf(name);
        expect(vrf).toBeDefined();
        expect(vrf.vrf.port).toContain(`ovn-k8s-mp${networkId(name)}`);
        expect(typeof vrf.vrf['route-table-id']).toBe('number');
        expect(interfaces.some((i) => i.name === `ovn-k8s-mp${networkId(name)}`)).toBe(true);
    });

    it('keeps only routes in the six VRFs\' tables', () => {
        const tables = MIXED_VRF_NAMES.map((name) => vrfOf(name).vrf['route-table-id']);
        expect(new Set(tables).size).toBe(6);
        expect(routes.length).toBeGreaterThan(0);
        routes.forEach((route) => expect(tables).toContain(route['table-id']));
        MIXED_VRF_NAMES.forEach((name) => {
            const own = routes.filter((r) => r['vrf-name'] === name);
            expect(own.length).toBeGreaterThan(0);
            own.forEach((route) => expect(route['table-id']).toBe(vrfOf(name).vrf['route-table-id']));
        });
    });

    it('br-ex carries the VTEP address and both EgressIP /32s, and the vxlan\'s local is the VTEP address', () => {
        const vtepAddress: string = capture.vteps[0].spec.cidrs[0].split('/')[0];
        const [forward] = routersOf(generatedFor('green-net'));
        const egressIps: string[] = forward.prefixes.filter((prefix: string) => prefix.endsWith('/32'));
        expect(egressIps).toHaveLength(2);
        const brEx = interfaces.find((i) => i.name === 'br-ex' && i.type === 'ovs-interface');
        expect(brEx).toBeDefined();
        const held = addressesOf(brEx);
        expect(brEx.ipv4.address.map((a: any) => a.ip)).toContain(vtepAddress);
        egressIps.forEach((prefix) => expect(held).toContain(prefix));
        const vxlan = interfaces.find((i) => i.type === 'vxlan');
        expect(vxlan).toBeDefined();
        expect(vxlan.vxlan.local).toBe(vtepAddress);
        expect(vxlan.name).toMatch(/^evx4\.0{8}$/);
        expect(vxlan.controller).toMatch(/\.0{8}$/);
        expect(interfaces.some((i) => i.name === 'br-ex' && i.type === 'ovs-bridge')).toBe(true);
    });

    it('every port a colour VRF lists is an interface; all but the management port are controlled by that VRF', () => {
        MIXED_VRF_NAMES.forEach((name) => {
            const ports: string[] = vrfOf(name).vrf.port;
            expect(ports.length).toBeGreaterThan(0);
            ports.forEach((port) => {
                const iface = interfaces.find((i) => i.name === port);
                expect({ vrf: name, port, found: iface !== undefined }).toEqual({ vrf: name, port, found: true });
                // The management port belongs to br-int as an OVS port; the VLAN uplink and the SVI to the VRF.
                expect(iface.controller).toBe(port.startsWith('ovn-k8s-mp') ? 'br-int' : name);
            });
        });
    });

    it('each VRF-lite uplink is a VLAN on bond0 whose /30 holds the peer of that network\'s generated object', () => {
        const ipv4 = (address: string): number => address.split('.').reduce((acc, octet) => acc * 256 + Number(octet), 0);
        const inside = (cidr: string, address: string): boolean => {
            const [network, length] = cidr.split('/');
            const size = 2 ** (32 - Number(length));
            return Math.floor(ipv4(address) / size) === Math.floor(ipv4(network) / size);
        };
        const uplinks = ['blue-net', 'red-net', 'orange-net', 'black-net'].flatMap((name) => {
            const port = (vrfOf(name).vrf.port as string[]).find((p) => /^bond0\.\d+$/.test(p));
            return port ? [{ name, uplink: interfaces.find((i) => i.name === port) }] : [];
        });
        expect(uplinks).toHaveLength(3);
        uplinks.forEach(({ name, uplink }) => {
            expect(uplink.type).toBe('vlan');
            expect(uplink.vlan['base-iface']).toBe('bond0');
            expect(uplink.name).toBe(`bond0.${uplink.vlan.id}`);
            expect(uplink.ipv4.address).toHaveLength(1);
            const [{ ip, 'prefix-length': length }] = uplink.ipv4.address;
            expect(length).toBe(30);
            const [router] = routersOf(generatedFor(name));
            const peer: string = router.neighbors[0].address;
            expect(inside(`${ip}/${length}`, peer)).toBe(true);
            expect(peer).not.toBe(ip);
        });
        expect(interfaces.find((i) => i.name === 'bond0')?.type).toBe('bond');
    });

    it('purple: the SVI is a VLAN on the vxlan\'s bridge, its ID is the NAD\'s vid, and the bridge lists the vxlan', () => {
        const config = JSON.parse(
            capture.networkAttachmentDefinitions.find((n) => n.metadata!.name === 'purple-net')!.spec!.config as string);
        const svi = interfaces.find((i) => i.type === 'vlan' && i.controller === 'purple-net');
        expect(svi).toBeDefined();
        expect(vrfOf('purple-net').vrf.port).toContain(svi.name);
        expect(svi.vlan.id).toBe(config.evpn.macVRF.vid);
        const vxlan = interfaces.find((i) => i.type === 'vxlan');
        expect(svi.vlan['base-iface']).toBe(vxlan.controller);
        const bridge = interfaces.find((i) => i.name === vxlan.controller);
        expect(bridge.type).toBe('linux-bridge');
        expect(bridge.bridge.port.map((p: any) => p.name)).toContain(vxlan.name);
    });

    it('exactly one VRF-lite VRF lacks a VLAN uplink port, and its session is the one that is not Established', () => {
        const vrfLite = ['blue-net', 'red-net', 'orange-net', 'black-net'];
        const withoutUplink = vrfLite.filter((name) => !vrfOf(name).vrf.port.some((port: string) => /^[a-z0-9]+\.\d+$/.test(port)));
        expect(withoutUplink).toHaveLength(1);
        const notEstablished = capture.bgpSessionStates
            .filter((s) => s.status!.bgpStatus !== 'Established')
            .map((s) => s.metadata!.labels!['frrk8s.metallb.io/vrf']);
        expect(notEstablished).toEqual(withoutUplink);
    });
});

describe('sanitisation', () => {
    it.each(FILES.map((segments) => [segments.join('/'), segments]))('%s holds nothing of the real cluster', (_label, segments) => {
        const text = fs.readFileSync(path.join(process.cwd(), 'test', 'fixtures', ...(segments as string[])), 'utf-8');
        FORBIDDEN.forEach(([what, pattern]) => {
            expect({ what, found: pattern.test(text) }).toEqual({ what, found: false });
        });
        const realMacs = (text.match(MAC_PATTERN) ?? [])
            .filter((mac) => !FAKE_MAC.test(mac) && mac.toLowerCase() !== BRIDGE_GROUP_ADDRESS);
        expect({ what: 'MAC address outside 02:00:00:00:00:xx', found: realMacs }).toEqual({ what: 'MAC address outside 02:00:00:00:00:xx', found: [] });
    });
});
