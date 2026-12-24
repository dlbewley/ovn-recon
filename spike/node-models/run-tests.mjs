// Runs the plugin's own Jest test files under plain Node: no Jest runner, no
// ts-jest, no jsdom, no jest.setup.js (ovn-recon-khy.11).
//
//   node --import ./spike/node-models/loader.mjs spike/node-models/run-tests.mjs [--json] [file ...]
//
// The assertions are the ones the repository already keeps, unchanged. Only the
// harness is replaced: describe/it/beforeEach here are thirty lines, and `expect`
// is the standalone `expect` package Jest itself uses (already in node_modules).
// There is no `jest` object: a suite that calls jest.mock or jest.fn fails here
// and is reported, which is the point: it says the suite needs more than Node.
//
// With no files given it runs every *.test.ts (never .tsx) under src/insights,
// src/topology and the derived models named in MODEL_TESTS.
import { createRequire } from 'node:module';
import { readdirSync } from 'node:fs';
import { join, relative, resolve } from 'node:path';

const require = createRequire(import.meta.url);
const { expect } = require('expect');

const ROOT = process.cwd();

const MODEL_TESTS = [
    'addressBook', 'masqueradeIps', 'masqueradeLayoutModel', 'cnoConfigModel', 'cnoConfigModel.capture',
    'cnoAppliedModel', 'networkPageModel', 'networkScopeModel', 'bgpModel', 'nodeVisualizationSelectors',
    'nodeVisualizationModel', 'nodeVisualization.primaryCudnVrf', 'nodeVisualizationLayout', 'kernelRoutes',
    'nodeRouting', 'clusterSearchModel'
];

const testsIn = (dir) => {
    const out = [];
    for (const entry of readdirSync(join(ROOT, dir), { withFileTypes: true })) {
        if (entry.isDirectory()) { if (entry.name !== 'ui') out.push(...testsIn(join(dir, entry.name))); }
        else if (entry.name.endsWith('.test.ts')) out.push(join(dir, entry.name));
    }
    return out;
};

const defaultFiles = () => {
    const present = new Set(readdirSync(join(ROOT, 'src/components')));
    return [
        ...testsIn('src/insights'),
        ...testsIn('src/topology'),
        ...MODEL_TESTS.filter((name) => present.has(`${name}.test.ts`)).map((name) => `src/components/${name}.test.ts`)
    ].sort();
};

// --- the harness ---------------------------------------------------------------

let suite;
const newSuite = (name, parent) => ({ name, parent, tests: [], suites: [], before: [], after: [], beforeAll: [], afterAll: [] });

const title = (template, row, index) => {
    const values = Array.isArray(row) ? [...row] : [row];
    return template.replace(/%[sdipjo#]/g, (token) => {
        if (token === '%#') return String(index);
        const value = values.shift();
        return typeof value === 'string' ? value : JSON.stringify(value);
    });
};
const withEach = (fn) => Object.assign(fn, {
    each: (rows) => (template, body) => rows.forEach((row, index) =>
        fn(title(template, row, index), () => body(...(Array.isArray(row) ? row : [row]))))
});

globalThis.describe = withEach((name, body) => {
    const parent = suite;
    suite = newSuite(name, parent);
    parent.suites.push(suite);
    body();
    suite = parent;
});
globalThis.it = globalThis.test = withEach((name, body) => suite.tests.push({ name, body }));
globalThis.it.skip = globalThis.test.skip = globalThis.describe.skip = () => undefined;
globalThis.beforeEach = (fn) => suite.before.push(fn);
globalThis.afterEach = (fn) => suite.after.push(fn);
globalThis.beforeAll = (fn) => suite.beforeAll.push(fn);
globalThis.afterAll = (fn) => suite.afterAll.push(fn);
globalThis.expect = expect;

const chain = (s, key) => (s ? [...chain(s.parent, key), ...s[key]] : []);
const path = (s) => (s && s.parent ? [...path(s.parent), s.name] : []);

const runSuite = async (s, results) => {
    for (const fn of s.beforeAll) await fn();
    for (const t of s.tests) {
        const name = [...path(s), t.name].join(' > ');
        try {
            for (const fn of chain(s, 'before')) await fn();
            await t.body();
            for (const fn of chain(s, 'after').reverse()) await fn();
            results.push({ name, ok: true });
        } catch (error) {
            results.push({ name, ok: false, error: String(error?.message ?? error).split('\n').slice(0, 6).join('\n') });
        }
    }
    for (const child of s.suites) await runSuite(child, results);
    for (const fn of s.afterAll) await fn();
};

// --- run -------------------------------------------------------------------------

const args = process.argv.slice(2);
const asJson = args.includes('--json');
const files = args.filter((a) => !a.startsWith('--'));
const report = [];

for (const file of files.length ? files : defaultFiles()) {
    suite = newSuite(file);
    const top = suite;
    const results = [];
    let loadError;
    try {
        require(resolve(ROOT, file));
        await runSuite(top, results);
    } catch (error) {
        loadError = String(error?.message ?? error).split('\n')[0];
    }
    report.push({ file: relative(ROOT, resolve(ROOT, file)), loadError, results });
}

const passed = report.reduce((n, r) => n + r.results.filter((t) => t.ok).length, 0);
const failed = report.reduce((n, r) => n + r.results.filter((t) => !t.ok).length, 0);
const unloaded = report.filter((r) => r.loadError);

if (asJson) {
    console.log(JSON.stringify({ files: report.length, passed, failed, unloaded: unloaded.length, report }, null, 2));
} else {
    for (const r of report) {
        const bad = r.results.filter((t) => !t.ok);
        const mark = r.loadError ? 'LOAD' : bad.length ? 'FAIL' : 'ok  ';
        console.log(`${mark} ${r.file}  ${r.results.length - bad.length}/${r.results.length}`);
        if (r.loadError) console.log(`       ${r.loadError}`);
        for (const t of bad) console.log(`       x ${t.name}\n         ${t.error.replace(/\n/g, '\n         ')}`);
    }
    console.log(`\n${report.length} files: ${passed} passed, ${failed} failed, ${unloaded.length} did not load`);
}
process.exitCode = failed || unloaded.length ? 1 : 0;
