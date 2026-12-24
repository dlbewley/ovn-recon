/*
 * The plugin's findings engine and three derived models, run as a server would run
 * them: plain Node, inputs read as JSON, answers written as JSON (ovn-recon-khy.11).
 *
 *   node --import ./spike/node-models/loader.mjs spike/node-models/evaluate.ts
 *   node spike/node-models/dist/evaluate.cjs            (the esbuild bundle, see README)
 *
 * Flags: --json prints the whole answer; --bench prints timings and memory as JSON;
 * --once skips the warm passes (for cold start and memory); --scale=N repeats the
 * ten NodeNetworkStates N times under new node names, to time a larger cluster
 * (the checks are skipped, since the input is no longer the fixture).
 *
 * Every import below is the module the console plugin ships, unchanged. The inputs
 * are the fixtures the Jest suites read; the CHECKS at the end restate what those
 * suites assert for the same fixtures, so this exits 1 if Node gives another answer.
 * Run from the repository root.
 */
import * as fs from 'node:fs';
import * as path from 'node:path';
import { performance } from 'node:perf_hooks';
import { isDeepStrictEqual } from 'node:util';

const T0 = performance.now();

import { ALL_RULES, evaluateLogical, evaluatePhysical, LOGICAL_RULES, PHYSICAL_RULES } from '../../src/insights';
import type { ClusterNetworkInputs, Finding } from '../../src/insights';
import { buildGraphContext } from '../../src/topology/context';
import { buildCnoConfigModel } from '../../src/components/cnoConfigModel';
import type { CnoConfigInputs, Source } from '../../src/components/cnoConfigModel';
import { buildAddressBook, resolveAddress } from '../../src/components/addressBook';
import { classifyMasqueradeAddress, DEFAULT_MASQUERADE_SUBNETS, masqueradeIpsForNetworkId } from '../../src/components/masqueradeIps';
import type {
    ClusterUserDefinedNetwork, LogicalTopologySnapshot, NetworkAttachmentDefinition,
    NodeNetworkConfigurationEnactment, NodeNetworkState
} from '../../src/types';

const T_IMPORTED = performance.now();

const ROOT = process.cwd();
const readJson = <T,>(...segments: string[]): T =>
    JSON.parse(fs.readFileSync(path.join(ROOT, ...segments), 'utf-8')) as T;
const items = <T,>(...segments: string[]): T[] => {
    const data = readJson<T[] | { items: T[] }>('test', 'fixtures', ...segments);
    return Array.isArray(data) ? data : data.items;
};
const one = <T,>(...segments: string[]): T => readJson<T>('test', 'fixtures', ...segments);

const ok = <T,>(data: T | undefined): Source<T> => (data ? { status: 'ok', data } : { status: 'absent' });
const NOW = Date.parse('2026-02-01T00:00:00Z');

const cnoInputs = (file: string): CnoConfigInputs => {
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    const data = one<any>('network-config', file);
    return {
        operatorNetwork: ok(data.operatorNetwork),
        configNetwork: ok(data.configNetwork),
        clusterOperator: ok(data.clusterOperator),
        featureGate: ok(data.featureGate),
        infrastructure: ok(data.infrastructure),
        configMaps: {
            appliedCluster: ok(data.configMaps?.appliedCluster),
            mtu: ok(data.configMaps?.mtu),
            overrides: ok(data.configMaps?.overrides),
            gatewayMode: ok(data.configMaps?.gatewayMode)
        },
        nodes: [],
        routeAdvertisements: data.routeAdvertisements ?? [],
        vteps: []
    };
};

const ZONES = ['cnv-1', 'cnv-2', 'ctrl-1', 'default'];
const SCALE = Number(process.argv.find((arg) => arg.startsWith('--scale='))?.split('=')[1] ?? 1);
const ONCE = process.argv.includes('--once');

const scaled = (states: NodeNetworkState[]): NodeNetworkState[] => (SCALE === 1 ? states
    : Array.from({ length: SCALE }, (_, copy) => states.map((nns) => {
        const next = JSON.parse(JSON.stringify(nns)) as NodeNetworkState;
        if (copy > 0 && next.metadata) next.metadata.name = `${next.metadata.name}-copy${copy}`;
        return next;
    })).flat());

/** Everything one evaluation reads, as a server would hold it after its lists and fetches. */
const loadInputs = () => ({
    coverage: {
        cudns: items<ClusterUserDefinedNetwork>('cudn', 'cluster-localnet-coverage.json'),
        nads: items<NetworkAttachmentDefinition>('nad', 'cluster-localnet-coverage.json'),
        nodeNetworkStates: scaled(items<NodeNetworkState>('nns', 'cluster-localnet-coverage.json'))
    },
    evpn: {
        nns: one<NodeNetworkState>('nns', 'evpn-vxlan.json'),
        cudns: items<ClusterUserDefinedNetwork>('cudn', 'evpn-vxlan.json'),
        nads: items<NetworkAttachmentDefinition>('nad', 'evpn-vxlan.json')
    },
    cnv: {
        nns: one<NodeNetworkState>('nns', 'primary-cudn-vrf.json'),
        cudns: items<ClusterUserDefinedNetwork>('cudn', 'primary-cudn-vrf.json'),
        enactments: items<NodeNetworkConfigurationEnactment>('nnce', 'primary-cudn-vrf.json')
    },
    snapshots: ZONES.map((zone) => readJson<LogicalTopologySnapshot>('collector', 'fixtures', 'snapshots', `${zone}.json`)),
    cno: Object.fromEntries(['default.json', 'ocp-4.22-capture.json', 'ocp-5.0-capture.json']
        .map((file) => [file, cnoInputs(file)]))
});

type Inputs = ReturnType<typeof loadInputs>;

const brief = (finding: Finding): string =>
    `${finding.ruleId} ${finding.subject.kind === 'k8s' ? finding.subject.ref.name : ''}`.trim();

/** One cluster's worth: the answers the derived tools of ovn-recon-khy.10 would be cut from. */
const evaluate = (inputs: Inputs) => {
    const { coverage, evpn, cnv, snapshots } = inputs;

    // get_network_config: the Cluster Network Operator model, per fixture.
    const cno = Object.fromEntries(Object.entries(inputs.cno).map(([file, sources]) => {
        const model = buildCnoConfigModel(sources, NOW);
        return [file, { sources, model }];
    }));

    // get_findings, physical half, for the ten-node capture: network rules once, node
    // rules per node, with the 4.22 network configuration and the zone databases the
    // shell would hold, so the cno-* and masquerade-* rules have their inputs too.
    const zoneDatabases = snapshots.filter((s) => s.database).map((s) => ({ node: s.metadata.nodeName, database: s.database! }));
    const cluster: ClusterNetworkInputs = {
        cudns: coverage.cudns, udns: [], nads: coverage.nads, nodeNetworkStates: coverage.nodeNetworkStates
    };
    const graphs = coverage.nodeNetworkStates.map((nns) =>
        buildGraphContext({ nns, cudns: coverage.cudns, nads: coverage.nads }));
    const coverageFindings = evaluatePhysical.cluster(cluster, graphs);
    const fullCluster: ClusterNetworkInputs = { ...cluster, zoneDatabases, networkConfig: cno['ocp-4.22-capture.json'] };
    const fullFindings = evaluatePhysical.cluster(fullCluster, graphs);

    const evpnFindings = evaluatePhysical({
        domain: 'physical',
        node: buildGraphContext({ nns: evpn.nns, cudns: evpn.cudns, nads: evpn.nads }),
        cluster: { cudns: evpn.cudns, udns: [], nads: evpn.nads, nodeNetworkStates: [evpn.nns] }
    });
    const cnvFindings = evaluatePhysical({
        domain: 'physical',
        node: buildGraphContext({ nns: cnv.nns, cudns: cnv.cudns, enactments: cnv.enactments }),
        cluster: { cudns: cnv.cudns, udns: [], nads: [], nodeNetworkStates: [cnv.nns] }
    });

    // get_findings, logical half: one zone at a time.
    // (Keyed by fixture name: the `default` fixture carries no node name.)
    const logical = Object.fromEntries(snapshots.map((snapshot, index) => [
        ZONES[index],
        evaluateLogical({ domain: 'logical', nodeName: snapshot.metadata.nodeName, snapshot, pods: [], now: 0 })
    ]));

    // The address book over every zone and every NodeNetworkState held.
    const book = buildAddressBook({
        zones: zoneDatabases,
        nodeNetworkStates: coverage.nodeNetworkStates,
        networks: { cudns: coverage.cudns, udns: [], nads: coverage.nads }
    });

    return {
        rules: { all: ALL_RULES.length, physical: PHYSICAL_RULES.length, logical: LOGICAL_RULES.length },
        nodes: graphs.length,
        zones: zoneDatabases.length,
        coverageFindings,
        fullFindings,
        evpnFindings,
        cnvFindings,
        logical,
        cno,
        addressBook: { ips: book.byIp.size, macs: book.byMac.size, book }
    };
};

const T_READY = performance.now();
const inputs = loadInputs();
const T_LOADED = performance.now();
const answer = evaluate(inputs);
const T_FIRST = performance.now();

// A second, warm pass over freshly parsed inputs: the evaluator caches by object
// identity, so new objects are what a refresh costs once the JIT has seen the code.
const warm: number[] = [];
for (let i = 0; i < (ONCE ? 0 : 20); i += 1) {
    const again = loadInputs();
    const started = performance.now();
    evaluate(again);
    warm.push(performance.now() - started);
}
warm.sort((a, b) => a - b);

// One full-size node: the ten-node capture is trimmed to what its rules read, so time
// a whole NodeNetworkState (the CNV worker) through buildGraphContext and the node rules.
const perNode: number[] = [];
for (let i = 0; i < (ONCE ? 0 : 20); i += 1) {
    const nns = JSON.parse(JSON.stringify(inputs.cnv.nns)) as NodeNetworkState;
    const started = performance.now();
    evaluatePhysical.node(buildGraphContext({ nns, cudns: inputs.cnv.cudns, enactments: inputs.cnv.enactments }));
    perNode.push(performance.now() - started);
}
perNode.sort((a, b) => a - b);

// --- What the Jest suites assert for the same fixtures ---------------------------

const failures: string[] = [];
let checksRun = 0;
const check = (name: string, actual: unknown, expected: unknown): void => {
    checksRun += 1;
    if (!isDeepStrictEqual(actual, expected)) {
        failures.push(`${name}\n    expected ${JSON.stringify(expected)}\n    got      ${JSON.stringify(actual)}`);
    }
};
const rowOf = (file: string, id: string) =>
    answer.cno[file].model.sections.flatMap((section) => section.rows).find((row) => row.id === id);

// src/insights/evaluate.test.ts
check('ten-node capture: three unmapped networks and nothing else', answer.coverageFindings.map(brief),
    ['localnet-unmapped vlan-333', 'localnet-unmapped vlan-333-again', 'localnet-unmapped vlan-999']);
check('EVPN worker: nothing', answer.evpnFindings, []);
check('CNV worker with its enactments: nothing', answer.cnvFindings, []);
// src/insights/evaluateLogical.test.ts
check('zone captures as taken: nothing', ZONES.map((zone) => answer.logical[zone]?.length), [0, 0, 0, 0]);
// src/components/cnoConfigModel.capture.test.ts
const capture = answer.cno['ocp-4.22-capture.json'].model;
check('4.22 capture: summary', capture.summary.map(({ id, value }) => [id, value]), [
    ['network-type', 'OVNKubernetes'], ['gateway-mode', 'Local'], ['transport', 'Geneve'],
    ['mtu', '1400'], ['ipsec', 'Disabled'], ['routing', 'FRR + route advertisements']
]);
check('4.22 capture: no notices', capture.notices, []);
check('4.22 capture: applied matches', capture.applied, { status: 'match', differences: [], text: 'Matches the spec' });
check('4.22 capture: host MTU', [rowOf('ocp-4.22-capture.json', 'host-mtu')?.value, rowOf('ocp-4.22-capture.json', 'host-mtu')?.source],
    ['1500', 'ConfigMap mtu']);
check('4.22 capture: uplink gate', rowOf('ocp-4.22-capture.json', 'gate-OVNKubernetesUplinkMode')?.value, 'Not listed in this release');
check('4.22 capture: operator version', rowOf('ocp-4.22-capture.json', 'cluster-operator-version')?.value, '4.22.22');
check('4.22 capture: capabilities ready',
    capture.capabilities.filter((c) => c.status === 'ready').map((c) => c.id).sort(),
    ['evpn', 'multi-network-policy', 'route-advertisements']);
// src/components/addressBook.test.ts
check('address book: a pod address resolves to its pod',
    resolveAddress(answer.addressBook.book, '10.131.1.172').map((o) => [o.kind, o.label, o.node, o.network]),
    [['pod', 'openshift-mtv/forklift-volume-populator-controller-6d5f776884-cllnz', 'cnv-1', 'default']]);
check('address book: the same pod by MAC in any spelling',
    resolveAddress(answer.addressBook.book, '0A-58-0A-83-01-AC').map((o) => o.label),
    ['openshift-mtv/forklift-volume-populator-controller-6d5f776884-cllnz']);
// src/components/masqueradeIps.test.ts
check('masquerade: the pair of network ID 3 in the default IPv4 subnet', masqueradeIpsForNetworkId(3)[0],
    { networkId: 3, family: 4, subnet: '169.254.0.0/17', gatewayRouter: '169.254.0.15', managementPort: '169.254.0.16' });
check('masquerade: offset 2 is the host', classifyMasqueradeAddress('169.254.0.2', DEFAULT_MASQUERADE_SUBNETS),
    { role: 'host', offset: 2, subnet: '169.254.0.0/17', family: 4 });

// --- Report ----------------------------------------------------------------------

const memory = process.memoryUsage();
const bench = {
    node: process.version,
    msToImported: +(T_IMPORTED - T0).toFixed(1),
    msLoadInputs: +(T_LOADED - T_READY).toFixed(1),
    msFirstEvaluation: +(T_FIRST - T_LOADED).toFixed(1),
    nodesEvaluated: answer.nodes,
    msWarmEvaluationMedian: warm.length ? +warm[Math.floor(warm.length / 2)].toFixed(1) : undefined,
    msWarmEvaluationMax: warm.length ? +warm[warm.length - 1].toFixed(1) : undefined,
    msPerFullSizeNodeMedian: perNode.length ? +perNode[Math.floor(perNode.length / 2)].toFixed(2) : undefined,
    msProcessUptime: +(process.uptime() * 1000).toFixed(0),
    rssMb: +(memory.rss / 1048576).toFixed(1),
    heapUsedMb: +(memory.heapUsed / 1048576).toFixed(1)
};

const countByRule = (findings: Finding[]) =>
    findings.reduce<Record<string, number>>((acc, f) => ({ ...acc, [f.ruleId]: (acc[f.ruleId] ?? 0) + 1 }), {});

const summary = {
    rules: answer.rules,
    inputs: { nodes: answer.nodes, zones: answer.zones, cudns: inputs.coverage.cudns.length, nads: inputs.coverage.nads.length },
    physicalFindings: {
        'ten-node capture, as the Jest test feeds it': countByRule(answer.coverageFindings),
        'ten-node capture plus zone databases and the 4.22 network configuration': countByRule(answer.fullFindings),
        'EVPN worker': countByRule(answer.evpnFindings),
        'CNV worker': countByRule(answer.cnvFindings)
    },
    logicalFindings: Object.fromEntries(Object.entries(answer.logical).map(([zone, findings]) => [zone, findings.length])),
    networkConfig: Object.fromEntries(Object.entries(answer.cno).map(([file, { model }]) => [file, {
        summary: Object.fromEntries(model.summary.map(({ id, value }) => [id, value])),
        rows: model.sections.reduce((n, section) => n + section.rows.length, 0),
        capabilities: Object.fromEntries(model.capabilities.map((c) => [c.id, c.status])),
        notices: model.notices.length
    }])),
    addressBook: { ips: answer.addressBook.ips, macs: answer.addressBook.macs },
    checks: { run: checksRun, failed: failures.length }
};

if (process.argv.includes('--bench')) {
    console.log(JSON.stringify(bench));
} else if (process.argv.includes('--json')) {
    console.log(JSON.stringify({ summary, findings: answer.fullFindings }, null, 2));
} else {
    console.log(JSON.stringify(summary, null, 2));
    console.log(JSON.stringify(bench, null, 2));
}
if (SCALE !== 1) {
    // Not the fixture any more: nothing to compare with.
} else if (failures.length) {
    console.error(`\n${failures.length} check(s) differ from what the Jest suites assert:\n  ${failures.join('\n  ')}`);
    process.exitCode = 1;
}
