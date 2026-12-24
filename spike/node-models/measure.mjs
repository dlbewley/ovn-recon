// Cold start, memory and evaluation time of evaluate.ts (ovn-recon-khy.11).
//
//   node spike/node-models/measure.mjs
//
// Each figure is the median of RUNS fresh processes. "wall" is spawn to exit, which
// includes reading the fixtures and one evaluation; subtract the "empty" row to see
// what the program adds to starting Node at all. Run build.sh first for the bundle rows.
import { spawnSync } from 'node:child_process';
import { existsSync, statSync } from 'node:fs';
import { gzipSync } from 'node:zlib';
import { readFileSync } from 'node:fs';

const RUNS = 15;
const HERE = 'spike/node-models';
const median = (values) => [...values].sort((a, b) => a - b)[Math.floor(values.length / 2)];

const run = (args, env = {}) => {
    const started = process.hrtime.bigint();
    const out = spawnSync(process.execPath, args, { encoding: 'utf8', env: { ...process.env, ...env } });
    const wall = Number(process.hrtime.bigint() - started) / 1e6;
    if (out.status !== 0) throw new Error(`${args.join(' ')} exited ${out.status}\n${out.stderr}`);
    return { wall, bench: out.stdout.trim().startsWith('{') ? JSON.parse(out.stdout) : {} };
};

const measure = (label, args) => {
    const runs = Array.from({ length: RUNS }, () => run(args));
    const pick = (key) => median(runs.map((r) => r.bench[key] ?? 0));
    return {
        label,
        wallMs: Math.round(median(runs.map((r) => r.wall))),
        importMs: pick('msToImported'),
        firstEvaluationMs: pick('msFirstEvaluation'),
        rssMb: pick('rssMb'),
        heapUsedMb: pick('heapUsedMb')
    };
};

const rows = [measure('empty: node -e 0', ['-e', '0'])];
rows.push(measure('transpile on load (loader.mjs)', ['--import', `./${HERE}/loader.mjs`, `${HERE}/evaluate.ts`, '--bench', '--once']));
for (const file of ['evaluate.cjs', 'evaluate.min.cjs']) {
    const path = `${HERE}/dist/${file}`;
    if (existsSync(path)) rows.push(measure(`bundle ${file}`, [path, '--bench', '--once']));
}
console.table(rows);

const warm = [1, 10, 50].map((scale) => {
    const path = existsSync(`${HERE}/dist/evaluate.cjs`) ? [`${HERE}/dist/evaluate.cjs`] : ['--import', `./${HERE}/loader.mjs`, `${HERE}/evaluate.ts`];
    const { bench } = run([...path, '--bench', `--scale=${scale}`]);
    return { nodes: bench.nodesEvaluated, firstMs: bench.msFirstEvaluation, warmMedianMs: bench.msWarmEvaluationMedian, warmMaxMs: bench.msWarmEvaluationMax, rssMb: bench.rssMb };
});
console.log('One evaluation (findings, three config models, address book), by cluster size:');
console.table(warm);

for (const file of ['evaluate.cjs', 'evaluate.min.cjs']) {
    const path = `${HERE}/dist/${file}`;
    if (!existsSync(path)) continue;
    console.log(`${file}: ${statSync(path).size} bytes, ${gzipSync(readFileSync(path)).length} gzipped`);
}
console.log(`Node ${process.version}`);
