import fs from 'fs';
import path from 'path';

import { BASE_PATH, HIDDEN_SHELL_ROUTES, SHELL_ROUTES, viewForLocation } from './routes';

/**
 * Guard for ovn-recon-jdc.3: an unadvertised route stays unadvertised. The
 * NodeNetworkState playground is served by the shell at a path with no tab, tree
 * item, README row or extension. Since ovn-recon-jdc.6 it has one way in, the
 * "Open in playground" item of a node's Physical topology "More actions" menu
 * (`NodeNetworkStateDetails.tsx`). Advertising it further is a decision, made by
 * moving its entry to SHELL_ROUTES and giving it a place in the shell; until then
 * anything that names it outside the files listed here fails.
 */

const root = process.cwd();
const SRC = path.join(root, 'src');

/** The only shipped files that may name a hidden route or the playground's modules. */
const ALLOWED = new Set([
    'src/routes.ts',
    'src/components/OvnReconApp.tsx',
    // The one way in: a node's "Open in playground" action.
    'src/components/NodeNetworkStateDetails.tsx',
    'src/components/NnsPlayground.tsx',
    'src/components/NnsPlaygroundTree.tsx',
    'src/components/nnsPlaygroundModel.ts',
    'src/components/nnsPlaygroundExample.ts',
]);

const NAMES = /HIDDEN_SHELL_ROUTES|playgroundPath|NnsPlayground|nnsPlayground|playground/i;

const isTestFile = (file: string): boolean => /\.test\.[jt]sx?$/.test(file);

const sourceFiles = (dir: string): string[] =>
    fs.readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
        const full = path.join(dir, entry.name);
        if (entry.isDirectory()) return entry.name === '__snapshots__' ? [] : sourceFiles(full);
        return /\.[jt]sx?$/.test(entry.name) ? [full] : [];
    });

describe('hidden routes stay hidden (ovn-recon-jdc.3)', () => {
    it('is linked from one place only: a node body builds its path once', () => {
        const linkers = sourceFiles(SRC)
            .filter((file) => !isTestFile(file))
            .map((file) => path.relative(root, file).split(path.sep).join('/'))
            .filter((file) => file !== 'src/routes.ts')
            .filter((file) => /playgroundPath/.test(fs.readFileSync(path.join(root, file), 'utf-8')));
        expect(linkers).toEqual(['src/components/NodeNetworkStateDetails.tsx']);
        const body = fs.readFileSync(path.join(root, linkers[0]), 'utf-8');
        expect(body.match(/playgroundPath\(\)/g)).toHaveLength(1);
    });

    it('is named by no shipped file but the route table, the shell, its way in and its own modules', () => {
        const offenders = sourceFiles(SRC)
            .filter((file) => !isTestFile(file))
            .map((file) => path.relative(root, file).split(path.sep).join('/'))
            .filter((file) => !ALLOWED.has(file))
            .filter((file) => NAMES.test(fs.readFileSync(path.join(root, file), 'utf-8')));
        expect(offenders).toEqual([]);
    });

    it('is in no extension, exposed module or README', () => {
        for (const file of ['console-extensions.json', 'package.json', 'README.md']) {
            expect(fs.readFileSync(path.join(root, file), 'utf-8')).not.toMatch(/playground/i);
        }
    });

    it('is not a scope of the shell: no header, no tab, no tree selection', () => {
        const visible = new Set<string>(Object.values(SHELL_ROUTES));
        for (const pattern of Object.values(HIDDEN_SHELL_ROUTES)) {
            expect(visible.has(pattern)).toBe(false);
            expect(viewForLocation({ pathname: `${BASE_PATH}/${pattern}`, search: '' })).toBeNull();
        }
    });

    it('lets the shell name it only as a route', () => {
        const shell = fs.readFileSync(path.join(SRC, 'components', 'OvnReconApp.tsx'), 'utf-8');
        // One import, one lazy load, one <Route>; never a <Link>, a tab or a tree item.
        // The tree it draws while the page is open is the page's own report (`onTree`),
        // so the shell still never asks whether the playground is where the user is.
        expect(shell.match(/HIDDEN_SHELL_ROUTES/g)).toHaveLength(2);
        expect(shell).toContain(
            '<Route path={HIDDEN_SHELL_ROUTES.playground} element={<NnsPlayground onTree={setPastedTree} />} />',
        );
        expect(shell).not.toMatch(/playgroundPath/);
    });
});
