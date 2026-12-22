import fs from 'fs';
import path from 'path';

import { buildGraphContext } from './context';
import { descriptorFor } from './descriptors';
import { groupBridgePorts, nodeKindRegistry } from './registry';
import { buildNodeViewModel } from './viewModel';
import { Fact, KernelRoutesTable, NodeKind } from './types';
import { buildKernelRouteTables, routeTablesVia } from '../components/kernelRoutes';
import {
    ClusterUserDefinedNetwork, NodeNetworkConfigurationEnactment, NodeNetworkState, RouteAdvertisements
} from '../types';

/**
 * Unit tests for the per-kind facts() builders (ovn-recon-s3t.12).
 *
 * The point of the Fact model is that this file can exist: drawer content used
 * to be JSX closed over `any`, assertable only by rendering the component.
 * These tests pin the CONTRACT the acceptance names -- every heuristic-derived
 * value is marked inferred and carries a hint naming its rule.
 */
const fixture = <T,>(...segments: string[]): T =>
    JSON.parse(fs.readFileSync(path.join(process.cwd(), 'test', 'fixtures', ...segments), 'utf-8')) as T;

const nns = fixture<NodeNetworkState>('nns', 'primary-cudn-vrf.json');
const cudns = fixture<ClusterUserDefinedNetwork[]>('cudn', 'primary-cudn-vrf.json');

// A RouteAdvertisements whose name equals the VRF's. That used to tie the two
// together; nothing in OVN-Kubernetes does, so it must say nothing about the VRF.
const routeAdvertisements: RouteAdvertisements[] = [
    { apiVersion: 'k8s.ovn.org/v1', kind: 'RouteAdvertisements', metadata: { name: 'example-p-cudn' }, spec: {} } as RouteAdvertisements
];

const ctx = buildGraphContext({ nns, cudns, routeAdvertisements });

const factsFor = (kind: NodeKind, item: unknown, type = kind): Fact[] => {
    const node = buildNodeViewModel(item, descriptorFor(type as never)!, ctx);
    return nodeKindRegistry[kind].facts!(node, ctx);
};

const byLabel = (facts: Fact[], label: string): Fact => {
    const fact = facts.find((f) => f.label === label);
    if (!fact) throw new Error(`no fact labelled "${label}". Present: ${facts.map((f) => f.label).join(', ')}`);
    return fact;
};

describe('facts builders', () => {
    const vrf = ctx.interfaces.find((i) => i.type === 'vrf')!;
    const vlan = ctx.interfaces.find((i) => i.type === 'vlan')!;
    const bridge = ctx.interfaces.find((i) => i.name === 'br-vmdata' && i.type === 'ovs-bridge')!;
    const cudn = ctx.cudns.find((c) => c.metadata?.name === 'machinenet')!;

    describe('every kind marks its heuristics inferred, with a hint naming the rule', () => {
        it('VRF: br-int ports come from set intersection', () => {
            const fact = byLabel(factsFor('vrf', vrf), 'br-int Ports');
            expect(fact.provenance).toBe('inferred');
            expect(fact.hint).toContain('intersection');
            expect(fact.value).toEqual([{ text: 'ovn-k8s-mp3 10.1.2.2/24' }]);
        });

        it('VRF: a RouteAdvertisements that merely shares its name is not tied to it (ovn-recon-az0.2)', () => {
            const facts = factsFor('vrf', vrf);
            expect(facts.some((f) => f.label === 'Route Advertisement' || f.label === 'Route Advertisements')).toBe(false);
            expect(facts.some((f) => f.label === 'Matched CUDNs')).toBe(false);
            expect(facts.some((f) => f.section === 'BGP')).toBe(false);
        });

        it('VRF: says which routes its table cannot list', () => {
            expect(byLabel(factsFor('vrf', vrf), 'Not Listed').value).toContain('nmstate does not report them');
        });

        it('CUDN: the namespaceSelector is the declared rule beside the inferred outcome', () => {
            const facts = factsFor('cudn', cudn);
            const selector = byLabel(facts, 'Namespace Selector');
            expect(selector.provenance).toBe('declared');
            expect(selector.value).toEqual([{
                text: 'network/machine=',
                href: '/api-resource/cluster/core~v1~Namespace/instances?label=network%2Fmachine%3D'
            }]);
            expect(selector.hint).toContain('namespaceSelector');
            // The declared rule reads directly above its outcome.
            expect(facts.findIndex((f) => f.label === 'Namespace Selector'))
                .toBe(facts.findIndex((f) => f.label === 'Namespaces') - 1);
        });

        it('CUDN: namespaces are scraped out of a condition message', () => {
            const fact = byLabel(factsFor('cudn', cudn), 'Namespaces');
            expect(fact.provenance).toBe('inferred');
            expect(fact.hint).toContain('condition message');
            expect(fact.value).toEqual([{
                text: 'demo-mirror',
                ref: {
                    apiVersion: 'k8s.cni.cncf.io/v1', kind: 'NetworkAttachmentDefinition',
                    name: 'machinenet', namespace: 'demo-mirror'
                }
            }]);
        });

        it('NAD: an unparseable config falls back to pattern extraction', () => {
            const nad = {
                metadata: { name: 'vm-net', namespace: 'ns1' },
                // Trailing comma: invalid JSON, so only the regex fallback can read it.
                spec: { config: '{"type": "cnv-bridge", "bridge": "br-vmdata",}' }
            };
            const facts = factsFor('nad', nad);
            const bridgeFact = byLabel(facts, 'Bridge');
            expect(bridgeFact.provenance).toBe('inferred');
            expect(bridgeFact.hint).toContain('did not parse');
            expect(bridgeFact.value).toEqual([{ text: 'br-vmdata' }]);
            expect(byLabel(facts, 'CNI Type').provenance).toBe('inferred');
        });

        it('NAD: a parseable config is declared, not inferred', () => {
            const nad = {
                metadata: { name: 'vm-net', namespace: 'ns1' },
                spec: { config: '{"type": "cnv-bridge", "bridge": "br-vmdata", "name": "vmnet"}' }
            };
            const facts = factsFor('nad', nad);
            expect(byLabel(facts, 'Bridge').provenance).toBe('declared');
            expect(byLabel(facts, 'CNI Type').value).toBe('cnv-bridge');
            expect(byLabel(facts, 'Network Name').value).toBe('vmnet');
        });
    });

    describe('observed values stay observed', () => {
        it('interface facts read straight off NNS', () => {
            const facts = factsFor('interface', vlan, 'vlan' as NodeKind);
            expect(byLabel(facts, 'Type').provenance).toBe('observed');
            const vlanFact = byLabel(facts, 'VLAN');
            expect(vlanFact.provenance).toBe('observed');
            expect(vlanFact.value).toEqual([{ text: 'Base: ens224' }, { text: 'ID: 456' }]);
        });

        it('a bridge groups its ports by role (ovn-recon-dp7.1)', () => {
            const fact = byLabel(factsFor('interface', bridge, 'bridge' as NodeKind), 'Uplink');
            expect(fact.provenance).toBe('observed');
            expect((fact.value as { text: string }[]).map((v) => v.text)).toContain('ens224');
        });

        it('VRF routes are a kernel route table of the VRF\'s own table', () => {
            const fact = byLabel(factsFor('vrf', vrf), 'Routes');
            expect(fact.provenance).toBe('observed');
            const value = fact.value as KernelRoutesTable;
            expect(value.table).toBe('kernel-routes');
            expect(value.viaInterface).toBeUndefined();
            expect(value.routes.map((route) => route.destination).sort())
                .toEqual(['0.0.0.0/0', '169.254.0.16/32', '169.254.0.3/32', '172.30.0.0/16']);
            expect(value.routes.find((route) => route.destination === '0.0.0.0/0')).toMatchObject({
                nextHopAddress: '192.0.2.1', nextHopInterface: 'br-ex', tableId: 5775
            });
        });

        it('a bridge lists the routes leaving through it, from every table', () => {
            const brEx = ctx.interfaces.find((i) => i.name === 'br-ex' && i.type === 'ovs-bridge')!;
            const fact = byLabel(factsFor('interface', brEx, 'bridge' as NodeKind), 'Routes via this interface');
            expect(fact.provenance).toBe('observed');
            expect(fact.hint).toContain('next-hop-interface is br-ex');
            const value = fact.value as KernelRoutesTable;
            expect(value).toMatchObject({ table: 'kernel-routes', viaInterface: 'br-ex' });
            const tables = routeTablesVia(buildKernelRouteTables(value.routes), 'br-ex');
            expect(tables.map((table) => table.tableId)).toEqual([254, 5775]);
        });

        it('an interface no route leaves through has no routes fact', () => {
            const facts = factsFor('interface', vlan, 'vlan' as NodeKind);
            expect(facts.some((f) => f.label === 'Routes via this interface')).toBe(false);
        });
    });

    describe('Configured By: which NNCP made this (ovn-recon-s3t.34)', () => {
        const enactments = fixture<NodeNetworkConfigurationEnactment[]>('nnce', 'primary-cudn-vrf.json');
        const nncpCtx = buildGraphContext({ nns, cudns, enactments });
        const nncpFactsFor = (kind: NodeKind, item: unknown, type = kind): Fact[] => {
            const node = buildNodeViewModel(item, descriptorFor(type as never)!, nncpCtx);
            return nodeKindRegistry[kind].facts!(node, nncpCtx);
        };

        it('a claimed interface links to its policy, observed off the enactment', () => {
            const iface = nncpCtx.interfaces.find((i) => i.name === 'ens224.456')!;
            const fact = byLabel(nncpFactsFor('interface', iface, 'vlan' as NodeKind), 'Configured By');
            expect(fact.provenance).toBe('observed');
            expect(fact.value).toEqual([{
                text: 'storage-vlan',
                ref: { apiVersion: 'nmstate.io/v1', kind: 'NodeNetworkConfigurationPolicy', name: 'storage-vlan' }
            }]);
        });

        it('a claimed bridge mapping links to its policy', () => {
            const mapping = nncpCtx.bridgeMappings.find((m) => m.localnet === 'physnet-vmdata')!;
            const fact = byLabel(nncpFactsFor('ovn-mapping', mapping), 'Configured By');
            expect(fact.provenance).toBe('observed');
            expect((fact.value as { text: string }[]).map((v) => v.text)).toEqual(['br-vmdata']);
        });

        it('an unclaimed NIC names no origin: the device is there without a policy (ovn-recon-y4r)', () => {
            const iface = nncpCtx.interfaces.find((i) => i.name === 'ens192')!;
            const fact = byLabel(nncpFactsFor('interface', iface, 'physical' as NodeKind), 'Configured By');
            expect(fact.provenance).toBe('inferred');
            expect(fact.value).toBe('No current policy');
            expect(fact.hint).toContain('The device itself does not come from a policy');
            expect(fact.hint).not.toContain('absent');
        });

        it('the VRF of a Primary network is OVN-Kubernetes\' own', () => {
            const vrfIface = nncpCtx.interfaces.find((i) => i.type === 'vrf')!;
            const fact = byLabel(nncpFactsFor('vrf', vrfIface), 'Configured By');
            expect(fact.value).toBe('No policy — managed by OVN-Kubernetes');
        });

        it('a policy that is not Available shows its condition, not just its name', () => {
            const failing = JSON.parse(JSON.stringify(enactments)) as NodeNetworkConfigurationEnactment[];
            failing[1].status!.conditions = [
                { type: 'Available', status: 'False' },
                { type: 'Failing', status: 'True', reason: 'FailedToConfigure' }
            ];
            const failCtx = buildGraphContext({ nns, cudns, enactments: failing });
            const iface = failCtx.interfaces.find((i) => i.name === 'ens224.456')!;
            const node = buildNodeViewModel(iface, descriptorFor('vlan')!, failCtx);
            const fact = byLabel(nodeKindRegistry.interface.facts!(node, failCtx), 'Configured By');
            expect((fact.value as { text: string }[])[0].text).toBe('storage-vlan — Failing');
        });

        it('two policies claiming one interface both show, flagged as overlap', () => {
            const overlapping = [
                ...enactments,
                {
                    apiVersion: 'nmstate.io/v1beta1',
                    kind: 'NodeNetworkConfigurationEnactment',
                    metadata: {
                        name: 'worker-1.storage-vlan-copy',
                        labels: { 'nmstate.io/node': 'worker-1', 'nmstate.io/policy': 'storage-vlan-copy' }
                    },
                    status: {
                        desiredState: { interfaces: [{ name: 'ens224.456', type: 'vlan' }] },
                        conditions: [{ type: 'Available', status: 'True' }]
                    }
                } as NodeNetworkConfigurationEnactment
            ];
            const overlapCtx = buildGraphContext({ nns, cudns, enactments: overlapping });
            const iface = overlapCtx.interfaces.find((i) => i.name === 'ens224.456')!;
            const node = buildNodeViewModel(iface, descriptorFor('vlan')!, overlapCtx);
            const fact = byLabel(nodeKindRegistry.interface.facts!(node, overlapCtx), 'Configured By');
            const texts = (fact.value as { text: string }[]).map((v) => v.text);
            expect(texts).toContain('storage-vlan');
            expect(texts).toContain('storage-vlan-copy');
            expect(texts.some((t) => t.includes('more than one policy'))).toBe(true);
        });

        it('with no enactments at all, nothing is claimed either way', () => {
            // ctx (module scope) has none: imported NNS, or no nmstate operator.
            const iface = ctx.interfaces.find((i) => i.name === 'ens192')!;
            const facts = factsFor('interface', iface, 'physical' as NodeKind);
            expect(facts.some((f) => f.label === 'Configured By')).toBe(false);
        });
    });

    describe('a VRF serves its Primary network (ovn-recon-s3t.28)', () => {
        it('links the VRF to the same-name Primary CUDN, matched by subnet and name', () => {
            const facts = factsFor('vrf', vrf);
            const serves = byLabel(facts, 'Serves Primary Network');
            expect(serves.provenance).toBe('inferred');
            expect(serves.hint).toContain('side effect');
            expect(serves.hint).toContain('subnet and name');
            expect(serves.value).toEqual([{
                text: 'example-p-cudn (ClusterUserDefinedNetwork)',
                ref: { apiVersion: 'k8s.ovn.org/v1', kind: 'ClusterUserDefinedNetwork', name: 'example-p-cudn' }
            }]);
        });

        it('shows no State row and no BGP section without a RouteAdvertisement', () => {
            const bare = buildGraphContext({ nns, cudns });
            const bareVrf = bare.interfaces.find((i) => i.type === 'vrf')!;
            const node = buildNodeViewModel(bareVrf, descriptorFor('vrf')!, bare);
            const facts = nodeKindRegistry.vrf.facts!(node, bare);

            expect(facts.some((f) => f.label === 'State')).toBe(false);
            expect(facts.some((f) => f.section === 'BGP')).toBe(false);
            expect(facts.some((f) => f.label === 'Serves Primary Network')).toBe(true);
        });
    });

    describe('findPrimaryNetworkForVrf', () => {
        const { findPrimaryNetworkForVrf } = jest.requireActual('../components/nodeVisualizationSelectors');
        const primaryLayer2 = (name: string, subnets: string[]) => ({
            metadata: { name },
            spec: { network: { topology: 'Layer2', layer2: { role: 'Primary', subnets } } }
        });

        it('survives a network name longer than the 15-character interface limit', () => {
            const long = primaryLayer2('a-very-long-network-name', ['192.0.2.0/24']);
            const shortVrf = { name: 'a-very-long-net', type: 'vrf' };
            const match = findPrimaryNetworkForVrf(shortVrf, [long], [], []);
            expect(match).toMatchObject({ kind: 'cudn', name: 'a-very-long-network-name', signals: ['name'] });
        });

        it('never matches Localnet or Secondary networks, whatever their name', () => {
            const localnet = {
                metadata: { name: 'vrfname' },
                spec: { network: { topology: 'Localnet', localnet: { physicalNetworkName: 'p', role: 'Secondary' } } }
            };
            const secondary = {
                metadata: { name: 'vrfname' },
                spec: { network: { topology: 'Layer2', layer2: { role: 'Secondary', subnets: ['10.0.0.0/24'] } } }
            };
            expect(findPrimaryNetworkForVrf({ name: 'vrfname', type: 'vrf' }, [localnet, secondary], [], []))
                .toBeUndefined();
        });

        it('never matches on subnet alone: UDN/CUDN subnets are not unique', () => {
            // Networks map to OVS switches behind OVN routers that NAT
            // overlapping ranges apart, so subnet containment cannot identify
            // a network by itself.
            const otherName = primaryLayer2('some-other-network', ['10.1.2.0/24']);
            const brIntPort = {
                name: 'ovn-k8s-mp9', type: 'ovs-interface', controller: 'br-int',
                ipv4: { address: [{ ip: '10.1.2.2', 'prefix-length': 24 }] }
            };
            const vrfIface = { name: 'unrelated-vrf', type: 'vrf', vrf: { port: ['ovn-k8s-mp9'] } };
            expect(findPrimaryNetworkForVrf(vrfIface, [otherName], [], [brIntPort])).toBeUndefined();
        });

        it('breaks a truncated-prefix tie with the subnet signal', () => {
            const contender = primaryLayer2('shared-prefix-xx-one', ['192.0.2.0/24']);
            const winner = primaryLayer2('shared-prefix-xx-two', ['10.1.2.0/24']);
            const brIntPort = {
                name: 'ovn-k8s-mp9', type: 'ovs-interface', controller: 'br-int',
                ipv4: { address: [{ ip: '10.1.2.2', 'prefix-length': 24 }] }
            };
            const vrfIface = { name: 'shared-prefix-x', type: 'vrf', vrf: { port: ['ovn-k8s-mp9'] } };
            expect(findPrimaryNetworkForVrf(vrfIface, [contender, winner], [], [brIntPort]))
                .toMatchObject({ name: 'shared-prefix-xx-two', signals: ['subnet', 'name'] });
        });

        it('matches a Primary UDN too', () => {
            const udn = {
                metadata: { name: 'blue', namespace: 'ns1' },
                spec: { topology: 'Layer3', layer3: { role: 'Primary', subnets: ['10.9.0.0/16'] } }
            };
            expect(findPrimaryNetworkForVrf({ name: 'blue', type: 'vrf' }, [], [udn], []))
                .toMatchObject({ kind: 'udn', name: 'blue', namespace: 'ns1', signals: ['name'] });
        });
    });

    describe('Type rows link to the API resource reference (ovn-recon-s3t.39)', () => {
        it('names the CUDN kind alone, without the topology prefix', () => {
            expect(byLabel(factsFor('cudn', cudn), 'Type').value).toEqual([{
                text: 'ClusterUserDefinedNetwork',
                href: '/api-resource/cluster/k8s.ovn.org~v1~ClusterUserDefinedNetwork/'
            }]);
        });

        it('links interface-family kinds to NodeNetworkState, their data source', () => {
            const typeFact = byLabel(factsFor('interface', vlan, 'vlan' as NodeKind), 'Type');
            expect(typeFact.value).toEqual([{
                text: 'vlan',
                href: '/api-resource/cluster/nmstate.io~v1beta1~NodeNetworkState/'
            }]);
        });
    });

    describe('the synthesized integration bridge (ovn-recon-s3t.46)', () => {
        it('is derived from the ports declaring it as controller', () => {
            expect(ctx.integrationBridge?.name).toBe('br-int');
            expect(ctx.integrationBridge?.ports.map((p) => p.name).sort()).toEqual([
                'br-int', 'ovn-k8s-mp0', 'ovn-k8s-mp3',
                'patch-br-int-to-br-ex_cluster_udn_example.p.cudn_worker-1',
                'patch-br-int-to-br-ex_worker-1',
                'patch-br-int-to-cluster_udn_vlan.1924_ovn_localnet_port'
            ]);
        });

        it('shows management ports with addresses and their network association', () => {
            const facts = factsFor('integration-bridge', ctx.integrationBridge!);
            const management = byLabel(facts, 'Management Ports');
            expect(management.provenance).toBe('observed');
            expect((management.value as { text: string }[]).map((v) => v.text)).toEqual([
                'ovn-k8s-mp0 10.131.0.2/23 — default network',
                'ovn-k8s-mp3 10.1.2.2/24 — VRF example-p-cudn'
            ]);
        });

        it('pairs each patch port with its provider bridge', () => {
            const facts = factsFor('integration-bridge', ctx.integrationBridge!);
            const patches = byLabel(facts, 'Patch Ports');
            const texts = (patches.value as { text: string }[]).map((v) => v.text);
            // Two to br-ex (default network and the Primary CUDN's gateway), one to
            // br-vmdata for the localnet network.
            expect(texts).toHaveLength(3);
            expect(texts.filter((t) => t.startsWith('br-ex: '))).toHaveLength(2);
            texts.filter((t) => t.startsWith('br-ex: '))
                .forEach((text) => expect(text).toMatch(/^br-ex: patch-br-int-to-.+ ↔ patch-br-ex.+/));
            expect(texts.filter((t) => t.startsWith('br-vmdata: '))).toEqual([
                'br-vmdata: patch-br-int-to-cluster_udn_vlan.1924_ovn_localnet_port'
                + ' ↔ patch-cluster_udn_vlan.1924_ovn_localnet_port-to-br-int'
            ]);
        });

        it('shows the internal port as an attribute, per the s3t.26 rule', () => {
            const facts = factsFor('integration-bridge', ctx.integrationBridge!);
            expect(byLabel(facts, 'Internal Port').value).toBe('br-int (no address)');
            expect(byLabel(facts, 'Type').hint).toContain('derived from their controller fields');
        });
    });

    describe('the mapping kind has no State fact', () => {
        it('shows its bridge under a Bridge label instead', () => {
            const mapping = ctx.bridgeMappings.find((m) => m.localnet === 'physnet')!;
            const facts = factsFor('ovn-mapping', mapping);
            expect(byLabel(facts, 'Bridge').value).toBe('br-ex');
            expect(facts.some((f) => f.label === 'State')).toBe(false);
        });
    });

    it('every fact marked inferred carries a hint naming its rule', () => {
        const allFacts = [
            ...factsFor('vrf', vrf),
            ...factsFor('cudn', cudn),
            ...factsFor('interface', vlan, 'vlan' as NodeKind)
        ];
        allFacts
            .filter((fact) => fact.provenance === 'inferred')
            .forEach((fact) => expect(fact.hint?.length ?? 0).toBeGreaterThan(10));
    });

    describe('bridge ports by role (ovn-recon-dp7.1, dp7.9 item 5)', () => {
        const brEx = ctx.interfaces.find((i) => i.name === 'br-ex' && i.type === 'ovs-bridge')!;
        const brExFacts = () => factsFor('interface', brEx, 'bridge' as NodeKind);
        const items = (fact: Fact) => fact.value as { text: string; detail?: string; ref?: unknown }[];

        it('keeps every port reachable, each in exactly one group', () => {
            const groups = groupBridgePorts(brEx, ctx);
            const grouped = [
                ...groups.uplinks,
                ...groups.internal,
                ...groups.patches.map((port) => port.portName),
                ...groups.other
            ];
            expect(grouped.sort()).toEqual([
                'br-ex', 'ens192', 'patch-br-ex_cluster_udn_example.p.cudn_worker-1-to-br-int', 'patch-br-ex_worker-1-to-br-int'
            ]);
            expect(new Set(grouped).size).toBe(grouped.length);
        });

        it('names the uplink and the internal port with its addresses', () => {
            const facts = brExFacts();
            expect(items(byLabel(facts, 'Uplink'))).toEqual([{ text: 'ens192' }]);
            const internal = items(byLabel(facts, 'Internal Port'));
            expect(internal).toHaveLength(1);
            expect(internal[0].text).toBe('br-ex');
            expect(internal[0].detail).toContain('192.0.2.72');
            expect(facts.some((fact) => fact.label === 'Ports')).toBe(false);
            expect(facts.some((fact) => fact.label === 'Other Ports')).toBe(true);
            expect(items(byLabel(facts, 'Other Ports'))).toEqual([]);
        });

        it('labels each patch port with the network it serves, inferred from its name, keeping the raw name', () => {
            const patches = byLabel(brExFacts(), 'Patch Ports');
            expect(patches.provenance).toBe('inferred');
            expect(patches.hint).toContain('Read out of the patch port names');
            expect(items(patches)).toEqual([
                {
                    text: 'CUDN example-p-cudn',
                    ref: { apiVersion: 'k8s.ovn.org/v1', kind: 'ClusterUserDefinedNetwork', name: 'example-p-cudn' },
                    detail: 'patch-br-ex_cluster_udn_example.p.cudn_worker-1-to-br-int'
                },
                { text: 'cluster default network', detail: 'patch-br-ex_worker-1-to-br-int' }
            ]);
        });

        it('lists the bridge mappings that name the bridge', () => {
            expect(items(byLabel(brExFacts(), 'Physical Networks'))).toEqual([{ text: 'physnet' }]);
            const vmdata = factsFor('interface', bridge, 'bridge' as NodeKind);
            expect(items(byLabel(vmdata, 'Physical Networks'))).toEqual([{ text: 'physnet-vmdata' }]);
            expect(items(byLabel(vmdata, 'Patch Ports'))[0]).toMatchObject({
                text: 'CUDN vlan-1924 (localnet)',
                detail: 'patch-cluster_udn_vlan.1924_ovn_localnet_port-to-br-int'
            });
        });
    });

    /**
     * An NNCP can give an OVS bridge an internal interface not named after it
     * (ovn-recon-1tw.6). The interfaces are the shape a 4.22 NodeNetworkState
     * reported for br-vmdata with a balance-slb bond, built here rather than
     * read from a fixture so the grouping rule is pinned on its own.
     */
    describe('internal ports not named after their bridge (ovn-recon-1tw.6)', () => {
        const nnsWith = (interfaces: unknown[]): NodeNetworkState => ({
            apiVersion: 'nmstate.io/v1beta1',
            kind: 'NodeNetworkState',
            metadata: { name: 'worker-1' },
            status: { currentState: { interfaces } }
        } as unknown as NodeNetworkState);
        const bridgeFacts = (interfaces: unknown[], bridgeName: string) => {
            const localCtx = buildGraphContext({ nns: nnsWith(interfaces) });
            const bridge = localCtx.interfaces.find((i) => i.name === bridgeName && i.type === 'ovs-bridge')!;
            const node = buildNodeViewModel(bridge, descriptorFor('bridge' as never)!, localCtx);
            return {
                groups: groupBridgePorts(bridge, localCtx),
                facts: nodeKindRegistry.interface.facts!(node, localCtx)
            };
        };
        const items = (fact: Fact) => fact.value as { text: string; detail?: string }[];
        const brVmdata = (extra: unknown[] = [], extraPorts: unknown[] = []) => [
            {
                name: 'br-vmdata',
                type: 'ovs-bridge',
                state: 'up',
                bridge: {
                    options: { stp: { enabled: false }, rstp: false },
                    port: [
                        { name: 'ovs-br1' },
                        ...extraPorts,
                        {
                            name: 'bond1',
                            'link-aggregation': { mode: 'balance-slb', port: [{ name: 'ens161' }, { name: 'ens256' }] }
                        }
                    ]
                }
            },
            { name: 'ovs-br1', type: 'ovs-interface', state: 'up', controller: 'br-vmdata', mtu: 1500, ipv4: { enabled: false } },
            { name: 'ens161', type: 'ethernet', state: 'up', controller: 'br-vmdata' },
            { name: 'ens256', type: 'ethernet', state: 'up', controller: 'br-vmdata' },
            ...extra
        ];

        it('lists ovs-br1 on br-vmdata under Internal Port, not Other Ports', () => {
            const { groups, facts } = bridgeFacts(brVmdata(), 'br-vmdata');
            expect(groups.internal).toEqual(['ovs-br1']);
            expect(groups.other).not.toContain('ovs-br1');
            expect(items(byLabel(facts, 'Internal Port'))).toEqual([{ text: 'ovs-br1', detail: '(no address)' }]);
            expect(items(byLabel(facts, 'Other Ports')).map((item) => item.text)).not.toContain('ovs-br1');
            expect(facts.some((fact) => fact.label === 'Internal Ports')).toBe(false);
        });

        it('keeps the port named after the bridge as its internal port, with the address of the ovs-interface', () => {
            const { groups, facts } = bridgeFacts([
                {
                    name: 'br-ex',
                    type: 'ovs-bridge',
                    state: 'up',
                    bridge: { port: [{ name: 'br-ex' }, { name: 'ens192' }] }
                },
                {
                    name: 'br-ex',
                    type: 'ovs-interface',
                    state: 'up',
                    controller: 'br-ex',
                    ipv4: { enabled: true, address: [{ ip: '192.0.2.72', 'prefix-length': 24 }] }
                },
                { name: 'ens192', type: 'ethernet', state: 'up', controller: 'br-ex' }
            ], 'br-ex');
            expect(groups.internal).toEqual(['br-ex']);
            expect(groups.uplinks).toEqual(['ens192']);
            expect(items(byLabel(facts, 'Internal Port'))).toEqual([{ text: 'br-ex', detail: '192.0.2.72/24' }]);
        });

        it('says Internal Ports for a bridge with two, each with its addresses, the bridge\'s own first', () => {
            const { groups, facts } = bridgeFacts(brVmdata([
                {
                    name: 'ovs-br2',
                    type: 'ovs-interface',
                    state: 'up',
                    controller: 'br-vmdata',
                    ipv4: { enabled: true, address: [{ ip: '198.51.100.5', 'prefix-length': 24 }] }
                },
                { name: 'br-vmdata', type: 'ovs-interface', state: 'up', controller: 'br-vmdata', ipv4: { enabled: false } }
            ], [{ name: 'ovs-br2' }, { name: 'br-vmdata' }]), 'br-vmdata');
            expect(groups.internal).toEqual(['br-vmdata', 'ovs-br1', 'ovs-br2']);
            expect(facts.some((fact) => fact.label === 'Internal Port')).toBe(false);
            expect(items(byLabel(facts, 'Internal Ports'))).toEqual([
                { text: 'br-vmdata', detail: '(no address)' },
                { text: 'ovs-br1', detail: '(no address)' },
                { text: 'ovs-br2', detail: '198.51.100.5/24' }
            ]);
        });

        it('leaves patch ports in their own group, recognised or not', () => {
            const { groups, facts } = bridgeFacts(brVmdata([
                {
                    name: 'patch-cluster_udn_vlan.1924_ovn_localnet_port-to-br-int',
                    type: 'ovs-interface',
                    state: 'ignore',
                    controller: 'br-vmdata',
                    patch: { peer: 'patch-br-int-to-cluster_udn_vlan.1924_ovn_localnet_port' }
                },
                // A patch peer whose name is not one OVN gives a network: not a
                // network patch port, and not an internal port either.
                { name: 'to-elsewhere', type: 'ovs-interface', state: 'up', controller: 'br-vmdata', patch: { peer: 'from-elsewhere' } }
            ]), 'br-vmdata');
            expect(groups.patches.map((port) => port.portName)).toEqual([
                'patch-cluster_udn_vlan.1924_ovn_localnet_port-to-br-int'
            ]);
            expect(groups.internal).toEqual(['ovs-br1']);
            expect(groups.other).toContain('to-elsewhere');
            expect(items(byLabel(facts, 'Patch Ports')).map((item) => item.detail)).toEqual([
                'patch-cluster_udn_vlan.1924_ovn_localnet_port-to-br-int'
            ]);
        });

        it('groups both bridges of the ovs-bond-slb capture as the bead\'s acceptance names', () => {
            const captured = fixture<NodeNetworkState>('nns', 'ovs-bond-slb.json').status!.currentState!.interfaces;
            const vmdata = bridgeFacts(captured, 'br-vmdata');
            expect(vmdata.groups.internal).toEqual(['ovs-br1']);
            expect(vmdata.groups.other).not.toContain('ovs-br1');
            const brEx = bridgeFacts(captured, 'br-ex');
            expect(brEx.groups.internal).toEqual(['br-ex']);
            expect(items(byLabel(brEx.facts, 'Internal Port'))).toEqual([
                { text: 'br-ex', detail: '192.0.2.101/24, 169.254.0.2/17 (Host masquerade: source for host-to-service traffic)' }
            ]);
            expect(brEx.groups.patches.map((port) => port.portName)).toEqual(['patch-br-ex_worker-1-to-br-int']);
        });
    });

    /**
     * An OVS bond is reported only as a bridge.port entry with link-aggregation,
     * its members only as `controller: <bridge>` (ovn-recon-1tw.3). The bridge's
     * drawer names the bond as its uplink in place of the members, and each
     * member's drawer names its bond.
     */
    describe('OVS bonds in the bridge and member drawers (ovn-recon-1tw.3)', () => {
        const captured = fixture<NodeNetworkState>('nns', 'ovs-bond-slb.json');
        const nnsWith = (interfaces: unknown[]): NodeNetworkState => ({
            apiVersion: 'nmstate.io/v1beta1',
            kind: 'NodeNetworkState',
            metadata: { name: 'worker-1' },
            status: { currentState: { interfaces } }
        } as unknown as NodeNetworkState);
        const drawer = (source: NodeNetworkState, name: string, type: string) => {
            const localCtx = buildGraphContext({ nns: source });
            const raw = localCtx.interfaces.find((i) => i.name === name && i.type === type)!;
            const descriptor = type === 'ovs-bridge' ? 'bridge' : 'physical';
            const node = buildNodeViewModel(raw, descriptorFor(descriptor as never)!, localCtx);
            return {
                groups: type === 'ovs-bridge' ? groupBridgePorts(raw, localCtx) : undefined,
                facts: nodeKindRegistry.interface.facts!(node, localCtx)
            };
        };
        const items = (fact: Fact) => fact.value as { text: string; detail?: string; ref?: unknown; node?: string }[];
        const allNames = (groups: ReturnType<typeof groupBridgePorts>) => [
            ...groups.uplinks,
            ...groups.bonds.flatMap((bond) => [bond.name, ...bond.members.map((member) => member.name)]),
            ...groups.internal,
            ...groups.patches.map((port) => port.portName),
            ...groups.other
        ];

        it('lists bond1 as br-vmdata\'s uplink with its mode and members, not ens161 and ens256 one by one', () => {
            const { facts } = drawer(captured, 'br-vmdata', 'ovs-bridge');
            const uplink = byLabel(facts, 'Uplink');
            expect(items(uplink)).toEqual([{
                text: 'bond1', detail: 'OVS bond, balance-slb: ens161, ens256', node: 'ovs-bond:br-vmdata/bond1'
            }]);
            expect(uplink.provenance).toBe('observed');
            expect(uplink.hint).toContain('br-vmdata\'s bridge.port');
            expect(uplink.hint).toContain('ovs-appctl bond/show');
            // It links to the bond's own node (ovn-recon-1tw.2), not to a console page.
            expect(items(uplink)[0].ref).toBeUndefined();
        });

        it('keeps bond1 out of Other Ports and ovs-br1 under Internal Port, each port in exactly one group', () => {
            const { groups, facts } = drawer(captured, 'br-vmdata', 'ovs-bridge');
            expect(groups!.uplinks).toEqual([]);
            expect(groups!.bonds.map((bond) => bond.name)).toEqual(['bond1']);
            expect(groups!.internal).toEqual(['ovs-br1']);
            expect(groups!.other).toEqual([]);
            expect(items(byLabel(facts, 'Other Ports'))).toEqual([]);
            expect(items(byLabel(facts, 'Internal Port'))).toEqual([{ text: 'ovs-br1', detail: '(no address)' }]);
            const grouped = allNames(groups!);
            expect([...grouped].sort()).toEqual(['bond1', 'ens161', 'ens256', 'ovs-br1']);
            expect(new Set(grouped).size).toBe(grouped.length);
        });

        it('leaves br-ex\'s uplink as the VLAN over the kernel bond, with no hint', () => {
            const { groups, facts } = drawer(captured, 'br-ex', 'ovs-bridge');
            expect(groups!.bonds).toEqual([]);
            expect(items(byLabel(facts, 'Uplink'))).toEqual([{ text: 'bond0.1926' }]);
            expect(byLabel(facts, 'Uplink').hint).toBeUndefined();
        });

        it('leaves a bridge with a plain NIC uplink as it was', () => {
            const plain = drawer(nns, 'br-ex', 'ovs-bridge');
            expect(plain.groups!.bonds).toEqual([]);
            expect(items(byLabel(plain.facts, 'Uplink'))).toEqual([{ text: 'ens192' }]);
            expect(byLabel(plain.facts, 'Uplink').hint).toBeUndefined();
        });

        it('names bond1 and br-vmdata in ens161\'s drawer, saying where that was read', () => {
            const { facts } = drawer(captured, 'ens161', 'ethernet');
            const bond = byLabel(facts, 'Bond');
            expect(items(bond)).toEqual([{
                text: 'Member of OVS bond bond1 on br-vmdata (balance-slb)', node: 'ovs-bond:br-vmdata/bond1'
            }]);
            expect(bond.provenance).toBe('observed');
            expect(bond.hint).toBe('Read from br-vmdata\'s bridge.port entry bond1, whose link-aggregation.port lists '
                + 'ens161. ens161 itself reports only controller: br-vmdata.');
        });

        it('gives a kernel bond member no OVS bond row', () => {
            const { facts } = drawer(captured, 'ens192', 'ethernet');
            expect(facts.some((fact) => fact.label === 'Bond')).toBe(false);
        });

        const vmdata = (members: unknown[], extra: unknown[] = []) => nnsWith([
            {
                name: 'br-vmdata',
                type: 'ovs-bridge',
                state: 'up',
                bridge: {
                    port: [
                        { name: 'ovs-br1' },
                        { name: 'bond1', 'link-aggregation': { mode: 'balance-slb', port: members } }
                    ]
                }
            },
            { name: 'ovs-br1', type: 'ovs-interface', state: 'up', controller: 'br-vmdata' },
            ...extra
        ]);

        it('marks a member NodeNetworkState does not list', () => {
            const source = vmdata([{ name: 'ens161' }, { name: 'ens256' }], [
                { name: 'ens161', type: 'ethernet', state: 'up', controller: 'br-vmdata' }
            ]);
            const { groups, facts } = drawer(source, 'br-vmdata', 'ovs-bridge');
            expect(items(byLabel(facts, 'Uplink'))).toEqual([
                { text: 'bond1', detail: 'OVS bond, balance-slb: ens161, ens256 (not in NNS)', node: 'ovs-bond:br-vmdata/bond1' }
            ]);
            expect(groups!.other).toEqual([]);
        });

        it('does not explain an OVS bond member\'s changed MAC as a kernel bond\'s shared address', () => {
            const source = vmdata([{ name: 'ens161' }], [{
                name: 'ens161',
                type: 'ethernet',
                state: 'up',
                controller: 'br-vmdata',
                'mac-address': '02:00:00:00:00:01',
                'permanent-mac-address': '00:50:56:B4:1B:27'
            }]);
            const hint = byLabel(drawer(source, 'ens161', 'ethernet').facts, 'Permanent MAC').hint!;
            expect(hint).toContain('member of OVS bond bond1, which does not change its members\' addresses');
            expect(hint).not.toContain('shared address');
        });
    });

    /**
     * A policy that enslaves a NIC only by naming it as an OVS bond member
     * (ovn-recon-1tw.8). Seen live: ens161's drawer said 'No policy' although the
     * br-vmdata policy put it in bond1, because the lookup read only the policy's
     * top-level interfaces. The enactment below is that policy's desired state.
     */
    describe('Configured By for a NIC a policy names only as an OVS bond member (ovn-recon-1tw.8)', () => {
        const captured = fixture<NodeNetworkState>('nns', 'ovs-bond-slb.json');
        const brVmdataPolicy = {
            apiVersion: 'nmstate.io/v1beta1',
            kind: 'NodeNetworkConfigurationEnactment',
            metadata: {
                name: 'worker-1.br-vmdata',
                labels: { 'nmstate.io/node': 'worker-1', 'nmstate.io/policy': 'br-vmdata' }
            },
            status: {
                desiredState: {
                    interfaces: [
                        {
                            name: 'br-vmdata',
                            type: 'ovs-bridge',
                            state: 'up',
                            bridge: {
                                port: [
                                    { name: 'ovs-br1' },
                                    {
                                        name: 'bond1',
                                        'link-aggregation': {
                                            mode: 'balance-slb',
                                            port: [{ name: 'ens161' }, { name: 'ens256' }]
                                        }
                                    }
                                ]
                            }
                        },
                        { name: 'ovs-br1', type: 'ovs-interface', state: 'up' }
                    ]
                },
                conditions: [{ type: 'Available', status: 'True' }]
            }
        } as unknown as NodeNetworkConfigurationEnactment;
        const configuredBy = (name: string, enactments: NodeNetworkConfigurationEnactment[]) => {
            const localCtx = buildGraphContext({ nns: captured, enactments });
            const iface = localCtx.interfaces.find((i) => i.name === name && i.type !== 'ovs-bridge')!;
            const kind = iface.type === 'ethernet' ? 'physical' : 'bridge-port';
            const node = buildNodeViewModel(iface, descriptorFor(kind as never)!, localCtx);
            return byLabel(nodeKindRegistry.interface.facts!(node, localCtx), 'Configured By');
        };

        it('credits the policy for ens161, observed, saying it is named as a member of bond1', () => {
            const fact = configuredBy('ens161', [brVmdataPolicy]);
            expect(fact.provenance).toBe('observed');
            expect((fact.value as { text: string }[]).map((item) => item.text)).toEqual(['br-vmdata']);
            expect(fact.hint).toContain('br-vmdata names it as a member of OVS bond bond1 in br-vmdata\'s bridge.port');
        });

        it('keeps the plain hint for an interface the policy lists itself', () => {
            const fact = configuredBy('ovs-br1', [brVmdataPolicy]);
            expect((fact.value as { text: string }[]).map((item) => item.text)).toEqual(['br-vmdata']);
            expect(fact.hint).toBe('This node\'s enactment for the policy lists it in the applied desiredState.');
        });

        it('still names no policy for a NIC no policy names, bonded or not', () => {
            const fact = configuredBy('ens192', [brVmdataPolicy]);
            expect(fact.provenance).toBe('inferred');
            expect(fact.value).toBe('No current policy');
        });
    });

    /**
     * An enactment goes away with its policy and nmstate leaves the interface behind,
     * so no claim is no evidence of who made it (ovn-recon-y4r). Seen live: a Linux
     * bridge whose policy was deleted read 'created by the installer or OVN-Kubernetes'.
     */
    describe('Configured By for what no current policy claims (ovn-recon-y4r)', () => {
        const enactmentOf = (node: string, policy: string, desiredState: object) => ({
            apiVersion: 'nmstate.io/v1beta1',
            kind: 'NodeNetworkConfigurationEnactment',
            metadata: { name: `${node}.${policy}`, labels: { 'nmstate.io/node': node, 'nmstate.io/policy': policy } },
            status: { desiredState, conditions: [{ type: 'Available', status: 'True' }] }
        }) as unknown as NodeNetworkConfigurationEnactment;
        // Makes the node one nmstate manages, without claiming anything looked at here.
        const unrelated = enactmentOf('worker-1', 'unrelated', { interfaces: [{ name: 'dummy9', type: 'dummy' }] });
        const mirrorOn = (node: string, state = 'up') =>
            enactmentOf(node, 'mirror', { interfaces: [{ name: 'br-mirror', type: 'linux-bridge', state }] });

        // br-ex rides bond0.50, a VLAN on bond0, which enslaves enp194s0f0np0; and a
        // Linux bridge br-mirror stands beside it. bond0 is also br-vmdata's port.
        const captured = fixture<NodeNetworkState>('nns', 'sriov.json');
        const configuredBy = (
            find: { name: string; type: string }, kind: string,
            otherNodeEnactments: NodeNetworkConfigurationEnactment[] = [], state = captured
        ) => {
            const localCtx = buildGraphContext({ nns: state, enactments: [unrelated], otherNodeEnactments });
            const iface = localCtx.interfaces.find((i) => i.name === find.name && i.type === find.type)!;
            const node = buildNodeViewModel(iface, descriptorFor(kind as never)!, localCtx);
            return byLabel(nodeKindRegistry[node.kind].facts!(node, localCtx), 'Configured By');
        };
        const mirror = { name: 'br-mirror', type: 'linux-bridge' };

        it('a Linux bridge says it may be left over, how, and how to remove it', () => {
            const fact = configuredBy(mirror, 'bridge');
            expect(fact.provenance).toBe('inferred');
            expect(fact.value).toBe('No current policy');
            expect(fact.hint).toContain('nmstate leaves the configuration in place when the policy is deleted');
            expect(fact.hint).toContain('state: absent');
            expect(fact.hint).not.toContain('OVN-Kubernetes');
            expect(fact.hint).not.toContain('not configured through an NNCP');
        });

        it('names and links a policy that configures it on other nodes, counting them', () => {
            const fact = configuredBy(mirror, 'bridge', [mirrorOn('worker-2'), mirrorOn('worker-3')]);
            expect(fact.provenance).toBe('inferred');
            expect(fact.value).toEqual([
                { text: 'No current policy' },
                {
                    text: 'mirror',
                    ref: { apiVersion: 'nmstate.io/v1', kind: 'NodeNetworkConfigurationPolicy', name: 'mirror' },
                    detail: 'configures the same name on 2 other nodes, not on this one'
                }
            ]);
        });

        it('does not name a policy that removes it on other nodes', () => {
            expect(configuredBy(mirror, 'bridge', [mirrorOn('worker-2', 'absent')]).value).toBe('No current policy');
        });

        it.each([
            [{ name: 'br-ex', type: 'ovs-bridge' }, 'bridge'],
            [{ name: 'ovn-k8s-mp0', type: 'ovs-interface' }, 'bridge-port']
        ])('%o is OVN-Kubernetes\' own', (find, kind) => {
            const fact = configuredBy(find, kind);
            expect(fact.value).toBe('No policy — managed by OVN-Kubernetes');
            expect(fact.provenance).toBe('inferred');
            expect(fact.hint).not.toContain('absent');
        });

        it('br-int is OVN-Kubernetes\' own, though nmstate reports no such bridge', () => {
            const localCtx = buildGraphContext({ nns: captured, enactments: [unrelated] });
            const node = buildNodeViewModel(localCtx.integrationBridge, descriptorFor('integration-bridge' as never)!, localCtx);
            expect(byLabel(nodeKindRegistry['integration-bridge'].facts!(node, localCtx), 'Configured By').value)
                .toBe('No policy — managed by OVN-Kubernetes');
        });

        it.each([
            [{ name: 'bond0.50', type: 'vlan' }, 'vlan'],
            [{ name: 'bond0', type: 'bond' }, 'bond']
        ])('%o, which br-ex rides on, is never advised for removal', (find, kind) => {
            const fact = configuredBy(find, kind);
            expect(fact.value).toBe('No current policy');
            expect(fact.hint).toContain('br-ex reaches the network through it');
            expect(fact.hint).not.toContain('absent');
        });

        it('a VRF is OVN-Kubernetes\' own only when something shows it', () => {
            const withVrfs = JSON.parse(JSON.stringify(captured)) as NodeNetworkState;
            withVrfs.status!.currentState!.interfaces!.push(
                { name: 'mp9-udn-vrf', type: 'vrf', state: 'up', vrf: { port: [], 'route-table-id': 9 } } as never,
                { name: 'blue', type: 'vrf', state: 'up', vrf: { port: ['enp65s0f1'], 'route-table-id': 10 } } as never
            );
            expect(configuredBy({ name: 'mp9-udn-vrf', type: 'vrf' }, 'vrf', [], withVrfs).value)
                .toBe('No policy — managed by OVN-Kubernetes');
            expect(configuredBy({ name: 'blue', type: 'vrf' }, 'vrf', [], withVrfs).value).toBe('No current policy');
        });

        it('tells the default physnet mapping from a user\'s', () => {
            const localCtx = buildGraphContext({
                nns: captured, enactments: [unrelated],
                otherNodeEnactments: [enactmentOf('worker-2', 'vmdata', {
                    ovn: { 'bridge-mappings': [{ localnet: 'physnet-vmdata', bridge: 'br-vmdata' }] }
                })]
            });
            const mappingFact = (localnet: string) => {
                const mapping = localCtx.bridgeMappings.find((m) => m.localnet === localnet)!;
                const node = buildNodeViewModel(mapping, descriptorFor('ovn-mapping')!, localCtx);
                return byLabel(nodeKindRegistry['ovn-mapping'].facts!(node, localCtx), 'Configured By');
            };
            expect(mappingFact('physnet').value).toBe('No policy — managed by OVN-Kubernetes');
            const user = mappingFact('physnet-vmdata');
            expect((user.value as { text: string }[]).map((item) => item.text)).toEqual(['No current policy', 'vmdata']);
            expect(user.hint).toContain('sets the bridge mapping to state: absent');
        });
    });
});
