// Loads the plugin's TypeScript under plain Node, with no bundler and no Jest
// (ovn-recon-khy.11). Import this before anything under src/:
//
//   node --import ./spike/node-models/loader.mjs spike/node-models/evaluate.ts
//
// Two synchronous hooks (module.registerHooks, Node 22.15+):
//   resolve: the source writes `from './registry'`; Node wants an extension.
//   load:    .ts and .tsx are transpiled one file at a time with the TypeScript
//            already in devDependencies (ts.transpileModule: no type check, no
//            project, the same per-file mode ts-jest and ts-loader use).
//
// SPIKE_STUB_SDK=1 replaces @openshift-console/dynamic-plugin-sdk with an object of
// no-op functions, as the Jest suites' mocks do: the SDK ships ES modules with
// directory imports that only a bundler can load. It changes nothing under src/.
// SPIKE_NATIVE=1 leaves .ts to Node's own type stripping instead, to show what
// that mode cannot load. SPIKE_TRACE=<file> writes every module loaded.
import { registerHooks, createRequire } from 'node:module';
import { existsSync, readFileSync, statSync, writeFileSync } from 'node:fs';
import { dirname, join, resolve as resolvePath } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const require = createRequire(import.meta.url);
const NATIVE = process.env.SPIKE_NATIVE === '1';
const ts = NATIVE ? undefined : require('typescript');

const EXTENSIONS = ['.ts', '.tsx'];
const STUB_SDK = process.env.SPIKE_STUB_SDK === '1';
const SDK = /^@openshift-console\/dynamic-plugin-sdk(\/|$)/;
const STYLE = /\.(css|scss|sass|less|svg|png)$/;

export const loaded = [];
export const stats = { transpiled: 0, transpileMs: 0 };

const withExtension = (base) => {
    if (existsSync(base) && statSync(base).isFile()) return base;
    for (const ext of EXTENSIONS) if (existsSync(base + ext)) return base + ext;
    for (const ext of EXTENSIONS) if (existsSync(join(base, 'index' + ext))) return join(base, 'index' + ext);
    return undefined;
};

registerHooks({
    resolve(specifier, context, nextResolve) {
        if (STYLE.test(specifier)) {
            return { url: 'spike-empty:' + specifier, format: 'commonjs', shortCircuit: true };
        }
        if (STUB_SDK && SDK.test(specifier)) {
            return { url: 'spike-sdk-stub:' + specifier, format: 'commonjs', shortCircuit: true };
        }
        if (/^(\.\.?\/|\/)/.test(specifier) && context.parentURL?.startsWith('file:')) {
            const parent = fileURLToPath(context.parentURL);
            if (!parent.includes('/node_modules/')) {
                const file = withExtension(resolvePath(dirname(parent), specifier));
                if (file) return { url: pathToFileURL(file).href, shortCircuit: true };
            }
        }
        return nextResolve(specifier, context);
    },
    load(url, context, nextLoad) {
        if (url.startsWith('spike-empty:')) {
            loaded.push(url);
            return { format: 'commonjs', source: 'module.exports = {};', shortCircuit: true };
        }
        if (url.startsWith('spike-sdk-stub:')) {
            loaded.push(url);
            return {
                format: 'commonjs',
                source: 'module.exports = new Proxy({}, { get: (_, key) => (key === "__esModule" ? true : () => undefined) });',
                shortCircuit: true
            };
        }
        if (url.startsWith('file:') && !url.includes('/node_modules/')) loaded.push(url);
        if (!NATIVE && /\.tsx?$/.test(url) && !url.includes('/node_modules/')) {
            const file = fileURLToPath(url);
            const started = performance.now();
            const { outputText } = ts.transpileModule(readFileSync(file, 'utf8'), {
                fileName: file,
                compilerOptions: {
                    module: ts.ModuleKind.CommonJS,
                    target: ts.ScriptTarget.ES2022,
                    jsx: ts.JsxEmit.ReactJSX,
                    esModuleInterop: true,
                    isolatedModules: true,
                    sourceMap: false
                }
            });
            stats.transpiled += 1;
            stats.transpileMs += performance.now() - started;
            return { format: 'commonjs', source: outputText, shortCircuit: true };
        }
        return nextLoad(url, context);
    }
});

if (process.env.SPIKE_TRACE) {
    process.on('exit', () => writeFileSync(process.env.SPIKE_TRACE, loaded.join('\n') + '\n'));
}
