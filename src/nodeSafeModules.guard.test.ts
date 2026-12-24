import fs from 'fs';
import path from 'path';
import * as ts from 'typescript';

/**
 * Guard for ovn-recon-khy.10.3: the modules listed in src/nodeSafeModules.json run
 * under plain Node beside the collector (decision ovn-recon-khy.11), so nothing they
 * import, at any depth, may be React, a .tsx file, PatternFly or the console SDK.
 * The SDK does not even load there: it ships ES modules only a bundler resolves.
 *
 * Only imports that survive compilation count. A per-file compiler (ts-jest,
 * ts-loader, esbuild) drops an import whose names are used only as types, whether or
 * not it is written `import type`, so each file is transpiled and the imports are
 * read from the output, as spike/node-models/graph.mjs does.
 *
 * When this fails, move the pure function the model needs into a .ts file of its own
 * (as baseFacts.ts and selectParam.ts were) rather than importing the component file.
 */

const ROOT = process.cwd();
const LIST = path.join(ROOT, 'src', 'nodeSafeModules.json');
const MODULES: string[] = JSON.parse(fs.readFileSync(LIST, 'utf8')).modules;

/** Why a package may not be imported, or undefined when it may. */
export const forbiddenPackage = (specifier: string): string | undefined => {
    if (/^react($|[/-])/.test(specifier)) return 'React';
    if (specifier.startsWith('@openshift-console/') || specifier.startsWith('@console/')) return 'the console SDK';
    if (specifier.startsWith('@patternfly/')) return 'PatternFly';
    return undefined;
};

const EXTENSIONS = ['.ts', '.tsx', '.js', '.json'];

const resolveLocal = (from: string, specifier: string): string | undefined => {
    const base = path.resolve(path.dirname(from), specifier);
    if (fs.existsSync(base) && fs.statSync(base).isFile()) return base;
    return [...EXTENSIONS.map((ext) => base + ext), ...EXTENSIONS.map((ext) => path.join(base, `index${ext}`))]
        .find((candidate) => fs.existsSync(candidate));
};

const importCache = new Map<string, string[]>();

/** The module specifiers one file still imports once compiled. */
const runtimeImports = (file: string): string[] => {
    const cached = importCache.get(file);
    if (cached) return cached;
    const { outputText } = ts.transpileModule(fs.readFileSync(file, 'utf8'), {
        fileName: file,
        compilerOptions: {
            module: ts.ModuleKind.ESNext,
            target: ts.ScriptTarget.ES2022,
            jsx: ts.JsxEmit.ReactJSX,
            isolatedModules: true,
        },
    });
    const imports = ts.preProcessFile(outputText, true, true).importedFiles.map((imported) => imported.fileName);
    importCache.set(file, imports);
    return imports;
};

const relative = (file: string): string => path.relative(ROOT, file).split(path.sep).join('/');

/** Every forbidden thing reachable from one module, each with the import chain that reaches it. */
export const violationsOf = (entry: string): string[] => {
    const start = path.resolve(ROOT, entry);
    const via = new Map<string, string | undefined>([[start, undefined]]);
    const queue = [start];
    const found: string[] = [];
    const chainTo = (file: string): string => {
        const chain: string[] = [];
        for (let at: string | undefined = file; at; at = via.get(at)) chain.unshift(relative(at));
        return chain.join(' -> ');
    };
    while (queue.length > 0) {
        const file = queue.shift() as string;
        if (file.endsWith('.json')) continue;
        if (file.endsWith('.tsx')) {
            found.push(`${chainTo(file)}: a .tsx file`);
            continue;
        }
        for (const specifier of runtimeImports(file)) {
            if (specifier.startsWith('.')) {
                const target = resolveLocal(file, specifier);
                if (!target) found.push(`${chainTo(file)}: imports ${specifier}, which does not resolve`);
                else if (!via.has(target)) {
                    via.set(target, file);
                    queue.push(target);
                }
                continue;
            }
            const reason = forbiddenPackage(specifier);
            if (reason) found.push(`${chainTo(file)}: imports ${specifier} (${reason})`);
        }
    }
    return found;
};

describe('modules that run under Node stay free of React and the console SDK (ovn-recon-khy.10.3)', () => {
    it('lists modules that exist, each once', () => {
        expect(MODULES.length).toBeGreaterThan(0);
        expect(new Set(MODULES).size).toBe(MODULES.length);
        expect(MODULES.filter((module) => !fs.existsSync(path.join(ROOT, module)))).toEqual([]);
    });

    it.each(MODULES)('%s reaches no React, .tsx, PatternFly or console SDK import', (module) => {
        expect(violationsOf(module)).toEqual([]);
    });

    it('catches what it is meant to catch', () => {
        // The React renderer of drawer facts, and the hook half of the select parameter.
        expect(violationsOf('src/topology/facts.tsx')).toEqual(['src/topology/facts.tsx: a .tsx file']);
        expect(violationsOf('src/components/useSelectParam.ts')).toEqual(
            expect.arrayContaining([
                'src/components/useSelectParam.ts: imports react (React)',
                'src/components/useSelectParam.ts: imports react-router (React)',
            ]),
        );
        // The graph model is not on the list: it still takes NODE_TYPES from descriptors.tsx.
        expect(violationsOf('src/components/nodeVisualizationModel.ts')).toContain(
            'src/components/nodeVisualizationModel.ts -> src/topology/descriptors.tsx: a .tsx file',
        );
        expect(forbiddenPackage('@openshift-console/dynamic-plugin-sdk')).toBe('the console SDK');
        expect(forbiddenPackage('@patternfly/react-core')).toBe('PatternFly');
        expect(forbiddenPackage('react-dom/client')).toBe('React');
        expect(forbiddenPackage('reactive-thing')).toBeUndefined();
    });
});
