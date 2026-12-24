// Import graph of the plugin's findings engine and derived models (ovn-recon-khy.11).
//
//   node spike/node-models/graph.mjs            # table per entry point
//   node spike/node-models/graph.mjs --json     # the same as JSON
//
// Walks the imports that survive compilation (see importsOf). Uses the TypeScript
// compiler API already in devDependencies; adds nothing.
import { createRequire } from 'node:module';
import { existsSync, readFileSync, statSync } from 'node:fs';
import { dirname, join, relative, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const require = createRequire(import.meta.url);
const ts = require('typescript');

export const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '../..');

export const ENTRY_POINTS = [
    'src/insights/index.ts',
    'src/components/addressBook.ts',
    'src/components/masqueradeIps.ts',
    'src/components/masqueradeLayoutModel.ts',
    'src/components/networkPageModel.ts',
    'src/components/networkScopeModel.ts',
    'src/components/cnoConfigModel.ts',
    'src/components/cnoAppliedModel.ts',
    'src/components/bgpModel.ts',
    'src/components/nodeVisualizationSelectors.ts',
    'src/components/nodeVisualizationModel.ts',
    'src/topology/context.ts',
    'src/components/clusterSearchModel.ts'
];

const EXTENSIONS = ['.ts', '.tsx', '.js', '.json'];

const resolveLocal = (from, specifier) => {
    const base = resolve(dirname(from), specifier);
    if (existsSync(base) && statSync(base).isFile()) return base;
    for (const ext of EXTENSIONS) if (existsSync(base + ext)) return base + ext;
    for (const ext of EXTENSIONS) if (existsSync(join(base, 'index' + ext))) return join(base, 'index' + ext);
    return undefined;
};

/**
 * The imports of one file that survive compilation. A per-file compiler (ts-loader,
 * ts-jest, esbuild, ts.transpileModule) drops an import whose names are used only as
 * types, whether or not it is written `import type`; so the file is transpiled and
 * the imports are read from the output. `unmarked` counts the dropped ones that are
 * not written `import type`: Node's own type stripping keeps those and loads them.
 */
const importsOf = (file) => {
    const text = readFileSync(file, 'utf8');
    const source = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true);
    const { outputText } = ts.transpileModule(text, {
        fileName: file,
        compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022, jsx: ts.JsxEmit.ReactJSX, isolatedModules: true }
    });
    const runtime = ts.preProcessFile(outputText, true, true).importedFiles.map((f) => f.fileName)
        .filter((specifier) => !specifier.startsWith('react/jsx'));
    const kept = new Set(runtime);
    let unmarked = 0;
    for (const statement of source.statements) {
        if (!ts.isImportDeclaration(statement) || statement.importClause?.isTypeOnly) continue;
        if (!kept.has(statement.moduleSpecifier.text)) unmarked += 1;
    }
    return { runtime, unmarked, source };
};

// Globals that exist in a browser and not (or not usefully) in Node.
const BROWSER_GLOBALS = ['window', 'document', 'sessionStorage', 'localStorage', 'navigator', 'fetch', 'location'];

const browserGlobalsUsed = (source) => {
    const used = new Set();
    // A local of the same name (`const location = useLocation()`) is not the global.
    const locals = new Set();
    const declare = (node) => {
        if ((ts.isVariableDeclaration(node) || ts.isParameter(node) || ts.isBindingElement(node))
            && ts.isIdentifier(node.name)) locals.add(node.name.text);
        ts.forEachChild(node, declare);
    };
    declare(source);
    const visit = (node) => {
        if (ts.isIdentifier(node) && BROWSER_GLOBALS.includes(node.text)) {
            const parent = node.parent;
            const isMemberName = ts.isPropertyAccessExpression(parent) && parent.name === node;
            const isDeclaredName = (ts.isPropertyAssignment(parent) || ts.isPropertySignature(parent)
                || ts.isParameter(parent) || ts.isVariableDeclaration(parent) || ts.isBindingElement(parent)
                || ts.isPropertyDeclaration(parent) || ts.isShorthandPropertyAssignment(parent)
                || ts.isMethodSignature(parent) || ts.isMethodDeclaration(parent)) && parent.name === node;
            const inType = (() => {
                for (let n = node.parent; n; n = n.parent) if (ts.isTypeNode(n)) return true;
                return false;
            })();
            if (!isMemberName && !isDeclaredName && !inType && !locals.has(node.text)) used.add(node.text);
        }
        ts.forEachChild(node, visit);
    };
    visit(source);
    return [...used];
};

const classifyPackage = (specifier) => {
    if (/^react($|\/|-)/.test(specifier)) return 'react';
    if (specifier.startsWith('@patternfly/')) return 'patternfly';
    if (specifier.startsWith('@openshift-console/') || specifier.startsWith('@console/')) return 'console-sdk';
    if (/i18n/.test(specifier)) return 'i18n';
    if (/\.(css|scss|svg|png)$/.test(specifier)) return 'asset';
    if (specifier.startsWith('node:')) return 'node-builtin';
    return 'package';
};

/** Walk the runtime graph from one entry. */
export const walk = (entry) => {
    const start = resolve(ROOT, entry);
    const files = new Map(); // abs -> { via, packages, globals, lines, jsx }
    const queue = [[start, undefined]];
    while (queue.length) {
        const [file, via] = queue.shift();
        if (files.has(file)) continue;
        if (file.endsWith('.json')) { files.set(file, { via, packages: [], globals: [], lines: 0, unmarked: 0 }); continue; }
        const { runtime, unmarked, source } = importsOf(file);
        const packages = [];
        for (const specifier of runtime) {
            if (specifier.startsWith('.')) {
                const target = resolveLocal(file, specifier);
                if (target) queue.push([target, file]);
                else packages.push({ specifier, kind: 'unresolved' });
            } else {
                packages.push({ specifier, kind: classifyPackage(specifier) });
            }
        }
        files.set(file, {
            via,
            packages,
            globals: browserGlobalsUsed(source),
            lines: source.getLineAndCharacterOfPosition(source.end).line + 1,
            unmarked
        });
    }
    return files;
};

const rel = (file) => relative(ROOT, file);

const chainTo = (files, file) => {
    const chain = [];
    for (let at = file; at; at = files.get(at).via) chain.unshift(rel(at));
    return chain;
};

export const report = (entry) => {
    const files = walk(entry);
    const impure = [];
    let lines = 0;
    let unmarked = 0;
    for (const [file, info] of files) {
        lines += info.lines;
        unmarked += info.unmarked;
        const flags = [
            ...info.packages.map((p) => `${p.kind}:${p.specifier}`),
            ...info.globals.map((g) => `global:${g}`),
            ...(file.endsWith('.tsx') ? ['jsx'] : [])
        ];
        if (flags.length) impure.push({ file: rel(file), flags, chain: chainTo(files, file) });
    }
    return { entry, files: files.size, lines, unmarked, impure, all: [...files.keys()].map(rel).sort() };
};

if (process.argv[1] === fileURLToPath(import.meta.url)) {
    const reports = ENTRY_POINTS.map(report);
    if (process.argv.includes('--json')) {
        console.log(JSON.stringify(reports, null, 2));
    } else {
        const union = new Set();
        for (const r of reports) {
            r.all.forEach((f) => union.add(f));
            console.log(`\n${r.entry}: ${r.files} files, ${r.lines} lines, ${r.impure.length ? 'NOT CLEAN' : 'clean'}`
                + ` (${r.unmarked} type-only imports not written \`import type\`)`);
            for (const item of r.impure) {
                console.log(`  ${item.file}: ${item.flags.join(', ')}`);
                console.log(`    via ${item.chain.join(' -> ')}`);
            }
        }
        console.log(`\nUnion of all entry points: ${union.size} files`);
        if (process.argv.includes('--files')) [...union].sort().forEach((f) => console.log('  ' + f));
    }
}
