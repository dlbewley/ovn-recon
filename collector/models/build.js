/*
 * Bundles the derived-model sidecar (server.ts and everything it imports from src/)
 * into one CommonJS file with no node_modules beside it (ovn-recon-khy.10.1).
 *
 *   node collector/models/build.js [--outdir DIR]     # default collector/models/dist
 *
 * The build fails when the bundle holds anything a server must not: React,
 * PatternFly, react-router, the console SDK, a stylesheet or an asset. A model that
 * starts importing one of those (often through a helper that sits beside a hook) is
 * caught here, with the import chain that reached it, instead of in the pod.
 */
const fs = require('node:fs');
const path = require('node:path');

const ROOT = path.resolve(__dirname, '..', '..');
const ENTRY = path.join(__dirname, 'server.ts');
const BUNDLE = 'models.cjs';

/** Packages and file types that must not reach the bundle. */
const FORBIDDEN = [
    { what: 'React', test: /(^|\/)node_modules\/(react|react-dom|scheduler)\// },
    { what: 'react-router', test: /(^|\/)node_modules\/(react-router|react-router-dom|@remix-run\/router)\// },
    { what: 'PatternFly', test: /(^|\/)node_modules\/@patternfly\// },
    { what: 'the console SDK', test: /(^|\/)node_modules\/@openshift-console\// },
    { what: 'a stylesheet or asset', test: /\.(css|scss|sass|less|svg|png|jpg|jpeg|gif|woff2?|ttf|eot)$/ },
    { what: 'a React component file', test: /\.(tsx|jsx)$/ },
];

/**
 * What in an esbuild metafile's inputs a server must not carry, each with the chain
 * of imports from the entry that reaches it.
 */
const forbiddenInputs = (metafile) => {
    const inputs = metafile.inputs ?? {};
    const importedBy = {};
    for (const [file, input] of Object.entries(inputs)) {
        for (const imported of input.imports ?? []) {
            if (!imported.external && !(imported.path in importedBy)) importedBy[imported.path] = file;
        }
    }
    const chainTo = (file) => {
        const chain = [file];
        const seen = new Set(chain);
        while (importedBy[chain[0]] && !seen.has(importedBy[chain[0]])) {
            chain.unshift(importedBy[chain[0]]);
            seen.add(chain[0]);
        }
        return chain;
    };
    const problems = [];
    for (const file of Object.keys(inputs).sort()) {
        const rule = FORBIDDEN.find(({ test }) => test.test(file));
        if (rule) problems.push({ file, what: rule.what, chain: chainTo(file) });
    }
    return problems;
};

const build = async ({ outdir = path.join(__dirname, 'dist') } = {}) => {
    const esbuild = require('esbuild');
    fs.mkdirSync(outdir, { recursive: true });
    const outfile = path.join(outdir, BUNDLE);
    const result = await esbuild.build({
        absWorkingDir: ROOT,
        entryPoints: [ENTRY],
        bundle: true,
        platform: 'node',
        format: 'cjs',
        target: 'node22',
        outfile,
        metafile: true,
        legalComments: 'none',
        logLevel: 'warning',
        define: { 'process.env.NODE_ENV': '"production"' },
    });
    const problems = forbiddenInputs(result.metafile);
    if (problems.length > 0) {
        fs.rmSync(outfile, { force: true });
        const lines = problems.map(({ what, chain }) => `  ${what}: ${chain.join(' -> ')}`);
        throw new Error(`the sidecar bundle reaches what a server must not carry:\n${lines.join('\n')}\n`
            + 'Move the pure code the model needs into a .ts file with no such import.');
    }
    const inputs = Object.keys(result.metafile.inputs).sort();
    fs.writeFileSync(path.join(outdir, 'inputs.json'), `${JSON.stringify(inputs, null, 2)}\n`);
    return { outfile, inputs, bytes: fs.statSync(outfile).size };
};

module.exports = { build, forbiddenInputs, BUNDLE };

if (require.main === module) {
    const at = process.argv.indexOf('--outdir');
    build(at > 0 ? { outdir: path.resolve(process.argv[at + 1]) } : {}).then(({ outfile, inputs, bytes }) => {
        console.log(`${path.relative(process.cwd(), outfile)}: ${inputs.length} modules, ${bytes} bytes`);
    }).catch((error) => {
        console.error(error.message);
        process.exit(1);
    });
}
