import fs from 'fs';
import path from 'path';
import * as yaml from 'js-yaml';

import { buildGraphContext } from '../topology/context';
import type { NodeNetworkState } from '../types';
import {
    handoffTextOf,
    networkCount,
    NO_NETWORKS,
    parsePlaygroundInput,
    PlaygroundParse,
    playgroundTextOf,
} from './nnsPlaygroundModel';

const FIXTURE_DIR = path.resolve(__dirname, '../../test/fixtures/nns');

/** Some fixtures named .json hold YAML, so every one is read as YAML, as the model reads it. */
const load = (text: string): unknown => yaml.load(text, { schema: yaml.CORE_SCHEMA });

/** Every fixture that is one NodeNetworkState (cluster-localnet-coverage.json is a List). */
const fixtures = fs.readdirSync(FIXTURE_DIR)
    .filter((file) => file.endsWith('.json'))
    .map((file) => {
        const text = fs.readFileSync(path.join(FIXTURE_DIR, file), 'utf8');
        return { file, text, object: load(text) as NodeNetworkState };
    })
    .filter(({ object }) => object?.kind === 'NodeNetworkState');

const listFixture = fs.readFileSync(path.join(FIXTURE_DIR, 'cluster-localnet-coverage.json'), 'utf8');

const okOf = (result: PlaygroundParse) => {
    if (!result.ok) throw new Error(`expected ok, got: ${result.error}`);
    return result;
};
const errorOf = (result: PlaygroundParse) => {
    if (result.ok) throw new Error('expected an error');
    return result;
};

const nns = (name: string | undefined, currentState: unknown = { interfaces: [] }) => ({
    apiVersion: 'nmstate.io/v1beta1',
    kind: 'NodeNetworkState',
    metadata: name === undefined ? {} : { name },
    status: { currentState },
});
const parseObject = (object: unknown) => parsePlaygroundInput(JSON.stringify(object));

describe('nnsPlaygroundModel (ovn-recon-jdc.2)', () => {
    it('finds the single-NodeNetworkState fixtures', () => {
        expect(fixtures.length).toBeGreaterThanOrEqual(10);
    });

    describe.each(fixtures)('fixture $file', ({ text, object }) => {
        const forms: [string, string][] = [
            ['as committed', text],
            ['as JSON', JSON.stringify(object, null, 2)],
            ['as YAML', yaml.dump(object)],
        ];
        it.each(forms)('parses %s to the one node, unchanged', (_form, input) => {
            const result = okOf(parsePlaygroundInput(input));
            expect(result.notes).toEqual([]);
            expect(result.nodes).toHaveLength(1);
            expect(result.nodes[0].name).toBe(object.metadata?.name);
            expect(result.nodes[0].nns).toEqual(object);
        });

        it('is drawn by the graph model without throwing', () => {
            const [node] = okOf(parsePlaygroundInput(text)).nodes;
            expect(() => buildGraphContext({ nns: node.nns })).not.toThrow();
            expect(buildGraphContext({ nns: node.nns }).interfaces)
                .toHaveLength(object.status?.currentState?.interfaces.length ?? 0);
        });
    });

    describe('what is accepted', () => {
        it('reads blank input as no nodes', () => {
            expect(parsePlaygroundInput('')).toEqual({ ok: true, nodes: [], networks: NO_NETWORKS, notes: [] });
            expect(parsePlaygroundInput('  \n\t\n')).toEqual({ ok: true, nodes: [], networks: NO_NETWORKS, notes: [] });
            expect(parsePlaygroundInput('# nothing yet\n---\n---\n')).toEqual({ ok: true, nodes: [], networks: NO_NETWORKS, notes: [] });
        });

        it('reads each item of a List, in order', () => {
            const list = load(listFixture) as { items: NodeNetworkState[] };
            const result = okOf(parsePlaygroundInput(listFixture));
            expect(result.nodes.map((node) => node.name)).toEqual(list.items.map((item) => item.metadata?.name));
            expect(result.nodes.map((node) => node.nns)).toEqual(list.items);
            expect(result.notes).toEqual([]);
            result.nodes.forEach((node) => expect(() => buildGraphContext({ nns: node.nns })).not.toThrow());
        });

        it('reads a NodeNetworkStateList whose items carry no kind', () => {
            const bare: Record<string, unknown> = { ...nns('worker-0') };
            delete bare.kind;
            const result = okOf(parseObject({ kind: 'NodeNetworkStateList', items: [bare, nns('worker-1')] }));
            expect(result.nodes.map((node) => node.name)).toEqual(['worker-0', 'worker-1']);
            expect(result.nodes[0].nns.kind).toBe('NodeNetworkState');
        });

        it('notes a List item of another kind', () => {
            const result = okOf(parseObject({
                kind: 'List',
                items: [nns('worker-0'), { kind: 'Node', metadata: { name: 'worker-0' } }],
            }));
            expect(result.nodes.map((node) => node.name)).toEqual(['worker-0']);
            expect(result.notes).toEqual(['Ignored a Node named "worker-0": it is not a kind the graph reads.']);
        });

        it('reads several documents and skips empty ones', () => {
            const text = ['---', yaml.dump(nns('a')), '---', '---', yaml.dump(nns('b')), '---', '~', ''].join('\n');
            const result = okOf(parsePlaygroundInput(text));
            expect(result.nodes.map((node) => node.name)).toEqual(['a', 'b']);
            expect(result.notes).toEqual([]);
        });

        it('reads a JSON array of NodeNetworkStates', () => {
            expect(okOf(parseObject([nns('a'), nns('b')])).nodes.map((node) => node.name)).toEqual(['a', 'b']);
        });

        it('wraps bare nmstate state', () => {
            const state = {
                'dns-resolver': { running: {} },
                routes: { running: [{ destination: '0.0.0.0/0', 'next-hop-interface': 'br-ex' }], config: [] },
                interfaces: [{ name: 'br-ex', type: 'ovs-bridge', state: 'up' }],
                ovn: { 'bridge-mappings': [{ localnet: 'physnet', bridge: 'br-ex' }] },
            };
            const result = okOf(parsePlaygroundInput(yaml.dump(state)));
            expect(result.nodes).toEqual([{
                name: 'pasted-node',
                nns: {
                    apiVersion: 'nmstate.io/v1beta1',
                    kind: 'NodeNetworkState',
                    metadata: { name: 'pasted-node' },
                    status: { currentState: state },
                },
            }]);
            const context = buildGraphContext({ nns: result.nodes[0].nns });
            expect(context.interfaces).toHaveLength(1);
            expect(context.bridgeMappings).toHaveLength(1);
        });

        it('accepts an empty interfaces list and empty optional keys', () => {
            expect(okOf(parseObject(nns('empty'))).nodes).toHaveLength(1);
            const text = 'interfaces: []\nroutes:\novn:\n';
            expect(okOf(parsePlaygroundInput(text)).nodes[0].name).toBe('pasted-node');
            expect(okOf(parsePlaygroundInput('interfaces: []\nroutes:\n  running:\n  config: []\n')).nodes).toHaveLength(1);
        });

        it('leaves a timestamp a string', () => {
            const text = 'kind: NodeNetworkState\nmetadata:\n  name: a\n  creationTimestamp: 2025-12-11T18:45:52Z\n'
                + 'status:\n  currentState:\n    interfaces: []\n';
            expect(okOf(parsePlaygroundInput(text)).nodes[0].nns.metadata?.creationTimestamp).toBe('2025-12-11T18:45:52Z');
        });
    });

    describe('names', () => {
        it('suffixes a name held twice and sets it on the object', () => {
            const result = okOf(parseObject({ kind: 'List', items: [nns('a'), nns('a'), nns('a')] }));
            expect(result.nodes.map((node) => node.name)).toEqual(['a', 'a-2', 'a-3']);
            expect(result.nodes.map((node) => node.nns.metadata?.name)).toEqual(['a', 'a-2', 'a-3']);
        });

        it('never hands a suffixed name to a node when a document already holds it', () => {
            const result = okOf(parseObject([nns('a'), nns('a'), nns('a-2')]));
            expect(result.nodes.map((node) => node.name)).toEqual(['a', 'a-3', 'a-2']);
        });

        it('makes up a name where there is none, on the object too', () => {
            const result = okOf(parseObject([
                nns(undefined), { interfaces: [] }, nns(''), { ...nns('x'), metadata: undefined }, nns('pasted-node'),
            ]));
            expect(result.nodes.map((node) => node.name))
                .toEqual(['pasted-node-2', 'pasted-node-3', 'pasted-node-4', 'pasted-node-5', 'pasted-node']);
            result.nodes.forEach((node) => expect(node.nns.metadata?.name).toBe(node.name));
        });

        it('keeps names apart when YAML aliases share one metadata', () => {
            const text = [
                'kind: List',
                'items:',
                '- kind: NodeNetworkState',
                '  metadata: &m {name: a}',
                '  status: &s {currentState: {interfaces: []}}',
                '- kind: NodeNetworkState',
                '  metadata: *m',
                '  status: *s',
            ].join('\n');
            const result = okOf(parsePlaygroundInput(text));
            expect(result.nodes.map((node) => node.nns.metadata?.name)).toEqual(['a', 'a-2']);
        });

        it('gives the same answer on every call', () => {
            const text = JSON.stringify([nns('a'), nns('a'), { interfaces: [] }]);
            expect(parsePlaygroundInput(text)).toEqual(parsePlaygroundInput(text));
        });
    });

    describe('other kinds', () => {
        const pod = { kind: 'Pod', metadata: { name: 'foo' } };

        it('ignores another kind beside a NodeNetworkState, with a note', () => {
            const text = [yaml.dump(pod), yaml.dump(nns('a')), yaml.dump({ kind: 'Node' })].join('---\n');
            const result = okOf(parsePlaygroundInput(text));
            expect(result.nodes.map((node) => node.name)).toEqual(['a']);
            expect(result.notes).toEqual([
                'Ignored a Pod named "foo": it is not a kind the graph reads.',
                'Ignored a Node: it is not a kind the graph reads.',
            ]);
        });

        it('says what was found when no document is a NodeNetworkState', () => {
            const text = [yaml.dump(pod), yaml.dump({ kind: 'Node' }), yaml.dump({ kind: 'Node' })].join('---\n');
            expect(errorOf(parsePlaygroundInput(text))).toEqual({
                ok: false,
                error: 'No NodeNetworkState found: the text holds a Pod, a Node (2).',
            });
        });

        it('says so for an empty List, a mapping that is neither, and plain text', () => {
            expect(errorOf(parseObject({ kind: 'List', items: [] })).error)
                .toBe('No NodeNetworkState found: the list has no items.');
            expect(errorOf(parseObject({ hello: 'world' })).error)
                .toBe('No NodeNetworkState found: the text holds a document with no kind and no interfaces list.');
            expect(errorOf(parsePlaygroundInput('hello world')).error)
                .toBe('The text is text, not a NodeNetworkState: paste YAML or JSON.');
        });
    });

    describe('syntax errors', () => {
        it('gives the 1-based line of a YAML error', () => {
            const text = 'kind: NodeNetworkState\nmetadata:\n  name: a\n   bad: indent\n';
            const result = errorOf(parsePlaygroundInput(text));
            expect(result.line).toBe(4);
            expect(result.error).toMatch(/^Not valid YAML or JSON: .+ \(line 4\)\.$/);
        });

        it('gives the line of a JSON error, counted across documents', () => {
            const result = errorOf(parsePlaygroundInput('{\n  "kind": "NodeNetworkState",\n  "metadata": {"name": "a" "b"}\n}'));
            expect(result.line).toBe(3);
            const later = errorOf(parsePlaygroundInput(`${yaml.dump(nns('a'))}---\nkind: [unclosed\nfoo: bar\n`));
            expect(later.line).toBeGreaterThan(yaml.dump(nns('a')).split('\n').length);
        });
    });

    describe('shape errors', () => {
        const iface = (extra: object = {}) => ({ name: 'eth0', type: 'ethernet', state: 'up', ...extra });
        const cases: [string, unknown, string][] = [
            ['currentState missing', { ...nns('a'), status: {} },
                'NodeNetworkState "a": status.currentState is missing, so there is nothing to draw.'],
            ['status missing', { kind: 'NodeNetworkState' },
                'status.currentState is missing, so there is nothing to draw.'],
            ['status not a mapping', { ...nns('a'), status: 'ok' },
                'NodeNetworkState "a": status must be a mapping, not text.'],
            ['currentState not a mapping', nns('a', []),
                'NodeNetworkState "a": status.currentState must be a mapping, not a list.'],
            ['interfaces missing', nns('a', { routes: {} }),
                'NodeNetworkState "a": status.currentState.interfaces is missing; it must be a list (an empty one is fine).'],
            ['interfaces not a list', nns('a', { interfaces: { eth0: {} } }),
                'NodeNetworkState "a": status.currentState.interfaces must be a list, not a mapping.'],
            ['an interface not a mapping', nns('a', { interfaces: [iface(), 'eth1'] }),
                'NodeNetworkState "a": status.currentState.interfaces[1] must be a mapping, not text.'],
            ['an interface that is null', nns('a', { interfaces: [null] }),
                'NodeNetworkState "a": status.currentState.interfaces[0] must be a mapping, not nothing.'],
            ['name missing', nns('a', { interfaces: [iface(), iface(), iface(), { type: 'ethernet' }] }),
                'NodeNetworkState "a": status.currentState.interfaces[3].name is missing; every interface needs a name.'],
            ['name not a string', nns(undefined, { interfaces: [iface(), iface(), iface(), iface({ name: 3 })] }),
                'status.currentState.interfaces[3].name must be a string, not a number.'],
            ['type not a string', nns('a', { interfaces: [iface({ type: ['vlan'] })] }),
                'NodeNetworkState "a": status.currentState.interfaces[0].type must be a string, not a list.'],
            ['routes.running not a list', nns('a', { interfaces: [], routes: { running: {} } }),
                'NodeNetworkState "a": status.currentState.routes.running must be a list, not a mapping.'],
            ['routes.config not a list', nns('a', { interfaces: [], routes: { running: [], config: 'none' } }),
                'NodeNetworkState "a": status.currentState.routes.config must be a list, not text.'],
            ['routes a scalar', nns('a', { interfaces: [], routes: true }),
                'NodeNetworkState "a": status.currentState.routes must be a mapping with running and config lists, not a boolean.'],
            ['flattened routes.running not a list', nns('a', { interfaces: [], 'routes.running': {} }),
                'NodeNetworkState "a": status.currentState["routes.running"] must be a list, not a mapping.'],
            ['bridge-mappings not a list', nns('a', { interfaces: [], ovn: { 'bridge-mappings': { physnet: 'br-ex' } } }),
                'NodeNetworkState "a": status.currentState.ovn["bridge-mappings"] must be a list, not a mapping.'],
            ['ovn not a mapping', nns('a', { interfaces: [], ovn: [] }),
                'NodeNetworkState "a": status.currentState.ovn must be a mapping, not a list.'],
            ['bare state, interfaces not a list', { interfaces: 'eth0' },
                'interfaces must be a list, not text.'],
            ['bare state, name not a string', { interfaces: [{ name: { first: 'eth0' } }] },
                'interfaces[0].name must be a string, not a mapping.'],
            ['kind not a string', { kind: 7 },
                'The text: kind must be a string, not a number.'],
            ['List items not a list', { kind: 'List', items: 'none' },
                'The text: items of the List must be a list, not text.'],
            ['a List item not a mapping', { kind: 'List', items: ['a'] },
                'The text: items[0] must be a mapping, not text.'],
        ];

        it.each(cases)('%s', (_name, input, sentence) => {
            expect(parseObject(input)).toEqual({ ok: false, error: sentence });
        });

        it('names the node of a bad item in a List, and fails the whole paste', () => {
            const result = errorOf(parseObject({
                kind: 'List',
                items: [nns('good'), nns('bad', { interfaces: [{ type: 'bond' }] })],
            }));
            expect(result.error).toBe(
                'NodeNetworkState "bad": status.currentState.interfaces[0].name is missing; every interface needs a name.');
            expect(result.line).toBeUndefined();
        });

        it('lets through what the graph model tolerates', () => {
            const state = {
                interfaces: [{ name: 'eth0' }, { name: 'br0', type: 'made-up', bridge: 'nonsense', lldp: 4 }],
                routes: [{ destination: '10.0.0.0/8' }, 'junk'],
                ovn: { 'bridge-mappings': [] },
            };
            const [node] = okOf(parseObject(nns('odd', state))).nodes;
            expect(() => buildGraphContext({ nns: node.nns })).not.toThrow();
        });
    });
    describe('networks beside the nodes (ovn-recon-jdc.5)', () => {
        const fixture = <T>(dir: string, file: string): T[] =>
            (JSON.parse(fs.readFileSync(path.resolve(__dirname, '../../test/fixtures', dir, file), 'utf8')) as { items: T[] }).items;
        const cudns = fixture<Record<string, unknown>>('cudn', 'cluster-localnet-coverage.json');
        const nads = fixture<Record<string, unknown>>('nad', 'cluster-localnet-coverage.json');
        const udn = {
            apiVersion: 'k8s.ovn.org/v1',
            kind: 'UserDefinedNetwork',
            metadata: { name: 'blue', namespace: 'demo' },
            spec: { topology: 'Layer2', layer2: { role: 'Primary', subnets: ['10.10.0.0/24'] } },
        };

        it('reads CUDNs, UDNs and NADs from further documents, in order, with no note', () => {
            const text = [nns('a'), cudns[0], udn, nads[0], cudns[1]].map((doc) => yaml.dump(doc)).join('---\n');
            const result = okOf(parsePlaygroundInput(text));
            expect(result.nodes.map((node) => node.name)).toEqual(['a']);
            expect(result.networks.cudns).toEqual([cudns[0], cudns[1]]);
            expect(result.networks.udns).toEqual([udn]);
            expect(result.networks.nads).toEqual([nads[0]]);
            expect(networkCount(result.networks)).toBe(4);
            expect(result.notes).toEqual([]);
        });

        it('reads them from one List of mixed kinds, as oc get with several kinds prints', () => {
            const result = okOf(parseObject({ apiVersion: 'v1', kind: 'List', items: [...cudns, nns('a'), ...nads, nns('b')] }));
            expect(result.nodes.map((node) => node.name)).toEqual(['a', 'b']);
            expect(result.networks.cudns).toHaveLength(cudns.length);
            expect(result.networks.nads).toHaveLength(nads.length);
        });

        it('reads a typed list whose items carry no kind', () => {
            const items = cudns.map((item) => {
                const { kind, ...rest } = item;
                void kind;
                return rest;
            });
            const text = [yaml.dump(nns('a')), yaml.dump({ kind: 'ClusterUserDefinedNetworkList', items })].join('---\n');
            const result = okOf(parsePlaygroundInput(text));
            expect(result.networks.cudns.map((cudn) => cudn.metadata?.name)).toEqual(cudns.map((cudn) => (cudn.metadata as { name: string }).name));
            expect(result.networks.cudns.every((cudn) => cudn.kind === 'ClusterUserDefinedNetwork')).toBe(true);
        });

        it('has no networks for a node alone', () => {
            expect(okOf(parseObject(nns('a'))).networks).toEqual({ cudns: [], udns: [], nads: [] });
        });

        it('says a network alone needs a node', () => {
            expect(errorOf(parsePlaygroundInput(yaml.dump(cudns[0]))).error).toBe(
                'No NodeNetworkState found: the text holds 1 network, and a network is drawn on a node. '
                + 'Add the NodeNetworkState of a node.',
            );
            expect(errorOf(parseObject({ kind: 'List', items: [cudns[0], nads[0]] })).error).toContain('holds 2 networks');
        });

        it.each([
            ['no name', { kind: 'ClusterUserDefinedNetwork', metadata: {} }, 'the ClusterUserDefinedNetwork has no metadata.name'],
            ['a spec that is a list', { kind: 'UserDefinedNetwork', metadata: { name: 'x' }, spec: [] }, 'UserDefinedNetwork "x": spec must be a mapping, not a list.'],
            ['a CUDN network that is text', { kind: 'ClusterUserDefinedNetwork', metadata: { name: 'x' }, spec: { network: 'Localnet' } }, 'ClusterUserDefinedNetwork "x": spec.network must be a mapping, not text.'],
            ['a NAD config that is a mapping', { kind: 'NetworkAttachmentDefinition', metadata: { name: 'x' }, spec: { config: { type: 'bridge' } } }, 'NetworkAttachmentDefinition "x": spec.config must be text'],
        ])('refuses a network with %s', (_name, network, message) => {
            const result = errorOf(parseObject({ kind: 'List', items: [nns('a'), network] }));
            expect(result.error).toContain(message);
        });

        it('lets a NAD whose config is not JSON through: the graph reads it as it reads a live one', () => {
            const nad = { kind: 'NetworkAttachmentDefinition', metadata: { name: 'x', namespace: 'd' }, spec: { config: 'not json' } };
            expect(okOf(parseObject({ kind: 'List', items: [nns('a'), nad] })).networks.nads).toHaveLength(1);
        });
    });

    describe('the text handed over from a node (ovn-recon-jdc.6)', () => {
        const items = <T>(dir: string): T[] => (JSON.parse(
            fs.readFileSync(path.resolve(__dirname, '../../test/fixtures', dir, 'cluster-localnet-coverage.json'), 'utf8'),
        ) as { items: T[] }).items;

        it('reads back as the same node and networks, the node first', () => {
            const [node] = items<NodeNetworkState>('nns');
            const networks = { cudns: items<never>('cudn'), udns: [], nads: items<never>('nad') };
            const text = playgroundTextOf(node, networks);
            expect(text.startsWith('apiVersion: nmstate.io/v1beta1\nkind: NodeNetworkState\n')).toBe(true);
            const result = okOf(parsePlaygroundInput(text));
            expect(result.nodes).toEqual([{ name: node.metadata?.name, nns: node }]);
            expect(result.networks).toEqual(networks);
            expect(result.notes).toEqual([]);
        });

        it('states the type a watched list item lacks, and leaves managedFields out', () => {
            const bare = { metadata: { name: 'n', managedFields: [{ manager: 'x' }] }, status: { currentState: { interfaces: [] } } };
            const text = playgroundTextOf(bare as NodeNetworkState);
            expect(text).toContain('kind: NodeNetworkState');
            expect(text).not.toContain('managedFields');
            expect(okOf(parsePlaygroundInput(text)).nodes[0].name).toBe('n');
        });

        it('takes the text from location state, and nothing else', () => {
            expect(handoffTextOf({ playgroundText: 'a: 1' })).toBe('a: 1');
            expect(handoffTextOf({ playgroundText: '  ' })).toBeUndefined();
            expect(handoffTextOf({ playgroundText: 3 })).toBeUndefined();
            expect(handoffTextOf(null)).toBeUndefined();
            expect(handoffTextOf('text')).toBeUndefined();
        });
    });
});
