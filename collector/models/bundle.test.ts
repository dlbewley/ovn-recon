/** @jest-environment node */
import { ChildProcess, spawn } from 'node:child_process';
import * as fs from 'node:fs';
import * as http from 'node:http';
import * as os from 'node:os';
import * as path from 'node:path';

import { buildCnoConfigModel, CNO_CONFIG_MAPS, CnoConfigMapId } from '../../src/components/cnoConfigModel';
import { CONTRACT, networkConfigInputs, NetworkConfigRequest, ReadResult } from './server';

/*
 * The derived-model sidecar (ovn-recon-khy.10.1), as it ships: the bundle is built
 * here with build.js, run as its own Node process on a Unix socket, and asked for
 * the model of each network configuration fixture. Its answer must be what the
 * plugin's own module, compiled by ts-jest as for the Network config tab, gives for
 * the same inputs.
 */

// eslint-disable-next-line @typescript-eslint/no-require-imports
const { build, forbiddenInputs } = require('./build.js') as {
    build: (options: { outdir: string }) => Promise<{ outfile: string; inputs: string[] }>;
    forbiddenInputs: (metafile: unknown) => { file: string; what: string; chain: string[] }[];
};

const FIXTURES = path.join(process.cwd(), 'test', 'fixtures', 'network-config');
const NOW = Date.parse('2026-12-01T00:00:00Z');

interface Fixture {
    operatorNetwork?: unknown;
    configNetwork?: unknown;
    clusterOperator?: unknown;
    featureGate?: unknown;
    infrastructure?: unknown;
    configMaps?: Partial<Record<CnoConfigMapId, unknown>>;
}

const NOT_FOUND = { error: { code: 404, message: 'not found' } };
const read = (object: unknown): ReadResult => (object ? { object } : NOT_FOUND);

/** What the collector sends for a fixture: each object it holds, and a 404 for each it does not. */
const requestOf = (fixture: Fixture, change: Partial<NetworkConfigRequest> = {}): NetworkConfigRequest => ({
    operatorNetwork: read(fixture.operatorNetwork),
    configNetwork: read(fixture.configNetwork),
    clusterOperator: read(fixture.clusterOperator),
    featureGate: read(fixture.featureGate),
    infrastructure: read(fixture.infrastructure),
    configMaps: Object.fromEntries(
        (Object.keys(CNO_CONFIG_MAPS) as CnoConfigMapId[]).map((id) => [id, read(fixture.configMaps?.[id])]),
    ),
    now: NOW,
    ...change,
});

const fixtureNames = fs.readdirSync(FIXTURES).filter((name) => name.endsWith('.json')).sort();
const fixture = (name: string): Fixture => JSON.parse(fs.readFileSync(path.join(FIXTURES, name), 'utf-8'));

/** As the answer crosses the socket: undefined members dropped. */
const overTheWire = <T,>(value: T): T => JSON.parse(JSON.stringify(value));

describe('the derived-model sidecar bundle', () => {
    let dir: string;
    let socket: string;
    let child: ChildProcess;
    let inputs: string[];

    const call = (method: string, route: string, body?: unknown): Promise<{ status: number; body: any }> =>
        new Promise((resolve, reject) => {
            const request = http.request({ socketPath: socket, path: route, method }, (response) => {
                const chunks: Buffer[] = [];
                response.on('data', (chunk) => chunks.push(chunk));
                response.on('end', () => resolve({
                    status: response.statusCode ?? 0,
                    body: JSON.parse(Buffer.concat(chunks).toString('utf8')),
                }));
            });
            request.on('error', reject);
            if (body !== undefined) request.write(typeof body === 'string' ? body : JSON.stringify(body));
            request.end();
        });

    beforeAll(async () => {
        dir = fs.mkdtempSync(path.join(os.tmpdir(), 'ovn-recon-models-'));
        socket = path.join(dir, 'models.sock');
        const built = await build({ outdir: dir });
        inputs = built.inputs;
        child = spawn(process.execPath, [built.outfile], { env: { MODELS_SOCKET: socket }, stdio: ['ignore', 'pipe', 'inherit'] });
        await new Promise<void>((resolve, reject) => {
            child.once('error', reject);
            child.once('exit', (code) => reject(new Error(`the sidecar exited with ${code} before listening`)));
            child.stdout?.once('data', () => resolve());
        });
    }, 60_000);

    afterAll(async () => {
        if (child) {
            child.removeAllListeners('exit');
            const exited = new Promise<void>((resolve) => child.once('exit', () => resolve()));
            child.kill();
            await exited;
            child.stdout?.destroy();
        }
        fs.rmSync(dir, { recursive: true, force: true });
    });

    it('holds only pure modules: no React, PatternFly, router, console SDK or component file', () => {
        expect(inputs).toContain('src/components/cnoConfigModel.ts');
        expect(inputs).toContain('src/components/cnoAppliedModel.ts');
        expect(inputs.filter((file) => file.includes('node_modules') || /\.(tsx|jsx|css)$/.test(file))).toEqual([]);
    });

    it('says what it serves', async () => {
        expect(await call('GET', '/healthz')).toEqual({ status: 200, body: { contract: CONTRACT, routes: ['/v1/network-config'] } });
    });

    it.each(fixtureNames)('gives %s the model the Network config tab is drawn from', async (name) => {
        const request = requestOf(fixture(name));
        const expected = buildCnoConfigModel(networkConfigInputs(request), NOW);
        // The fixture is a whole cluster: its settings and checklist are there to compare.
        expect(expected.sections.length).toBeGreaterThan(5);
        expect(expected.capabilities.length).toBeGreaterThan(3);

        const answer = await call('POST', '/v1/network-config', request);
        expect(answer.status).toBe(200);
        expect(answer.body.contract).toBe(CONTRACT);
        expect(answer.body.model).toEqual(overTheWire(expected));
    });

    it('names a source that could not be read, and never reads it as a default', async () => {
        const refused = { error: { code: 403, message: 'networks.operator.openshift.io "cluster" is forbidden' } };
        const answer = await call('POST', '/v1/network-config', requestOf(fixture('default.json'), { operatorNetwork: refused }));
        const model = answer.body.model;
        expect(model.sources.find((source: { id: string }) => source.id === 'operatorNetwork')).toMatchObject({
            status: 'forbidden', message: refused.error.message,
        });
        // No operator configuration: no checklist, and no setting drawn from it as a default.
        expect(model.capabilities).toEqual([]);
        expect(model.sections.flatMap((section: { rows: { id: string }[] }) => section.rows).map((row: { id: string }) => row.id))
            .not.toContain('ipsec-mode');
    });

    it('reads a source the collector did not report as an error, not as absent', async () => {
        const request = requestOf(fixture('default.json'));
        delete request.featureGate;
        const answer = await call('POST', '/v1/network-config', request);
        expect(answer.body.model.sources.find((source: { id: string }) => source.id === 'featureGate').status).toBe('error');
    });

    it('says the lists it is not given could not be listed, rather than that none exist', async () => {
        const answer = await call('POST', '/v1/network-config', requestOf(fixture('ocp-5.0-capture.json')));
        const notes = answer.body.model.capabilities.flatMap((capability: { notes: string[] }) => capability.notes).join('\n');
        expect(notes).toContain('RouteAdvertisements could not be listed');
        expect(notes).not.toContain('No RouteAdvertisements resources exist');
        expect(notes).not.toContain('No VTEP resources exist');
    });

    it('refuses what is not a route, not POST or not JSON', async () => {
        expect((await call('POST', '/v1/nothing', {})).status).toBe(404);
        expect((await call('GET', '/v1/network-config')).status).toBe(405);
        expect((await call('POST', '/v1/network-config', '{not json')).status).toBe(400);
        expect((await call('POST', '/v1/network-config', '[]')).status).toBe(400);
    });
});

describe('the bundle guard', () => {
    const metafile = (extra: Record<string, { imports: { path: string }[] }>) => ({
        inputs: {
            'collector/models/server.ts': { imports: [{ path: 'src/components/someModel.ts' }] },
            'src/components/someModel.ts': { imports: Object.keys(extra).slice(0, 1).map((file) => ({ path: file })) },
            ...extra,
        },
    });

    it('passes a bundle of plain modules', () => {
        expect(forbiddenInputs(metafile({ 'src/components/pure.ts': { imports: [] } }))).toEqual([]);
    });

    it('fails on React, with the chain of imports that reached it', () => {
        const problems = forbiddenInputs(metafile({
            'src/components/useSelectParam.ts': { imports: [{ path: 'node_modules/react/index.js' }] },
            'node_modules/react/index.js': { imports: [] },
        }));
        expect(problems).toEqual([{
            file: 'node_modules/react/index.js',
            what: 'React',
            chain: ['collector/models/server.ts', 'src/components/someModel.ts', 'src/components/useSelectParam.ts', 'node_modules/react/index.js'],
        }]);
    });

    it.each([
        ['node_modules/@openshift-console/dynamic-plugin-sdk/lib/api/core-api.js', 'the console SDK'],
        ['node_modules/@patternfly/react-core/dist/esm/index.js', 'PatternFly'],
        ['node_modules/react-router/dist/index.js', 'react-router'],
        ['src/topology/facts.tsx', 'a React component file'],
        ['src/components/graph.css', 'a stylesheet or asset'],
    ])('fails on %s', (file, what) => {
        expect(forbiddenInputs(metafile({ [file]: { imports: [] } })).map((problem) => problem.what)).toEqual([what]);
    });
});
