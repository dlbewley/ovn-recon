import fs from 'fs';
import path from 'path';
import * as ts from 'typescript';

/**
 * Guard for ovn-recon-s3t.18: no raw `<a>` in src. A raw anchor to a console page
 * reloads the whole console; a `target="_blank"` one opens a tab where every other
 * console link does not. Link to a console object with ConsoleLink, and to a page of
 * the plugin with react-router's Link. Test files are exempt.
 */

const SRC = path.join(process.cwd(), 'src');

/** The anchors that leave the console, by file and the expression in their href. */
const EXTERNAL = ['insights/ui/FindingsViews.tsx: {finding.docsUrl}'];

const sourceFiles = (dir: string): string[] =>
    fs.readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
        const full = path.join(dir, entry.name);
        if (entry.isDirectory()) return sourceFiles(full);
        return entry.name.endsWith('.tsx') && !entry.name.endsWith('.test.tsx') ? [full] : [];
    });

/** The href of every `<a>` element in a file, as written. */
const rawAnchors = (text: string): string[] => {
    const source = ts.createSourceFile('file.tsx', text, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
    const found: string[] = [];
    const visit = (node: ts.Node) => {
        if ((ts.isJsxOpeningElement(node) || ts.isJsxSelfClosingElement(node)) && node.tagName.getText() === 'a') {
            const href = node.attributes.properties.find(
                (property): property is ts.JsxAttribute => ts.isJsxAttribute(property) && property.name.getText() === 'href',
            );
            found.push(href?.initializer?.getText() ?? '(no href)');
        }
        ts.forEachChild(node, visit);
    };
    visit(source);
    return found;
};

describe('links to console pages go through the link-out registry (ovn-recon-s3t.18)', () => {
    it('has no raw anchor but the ones that leave the console', () => {
        const anchors = sourceFiles(SRC).flatMap((file) =>
            rawAnchors(fs.readFileSync(file, 'utf-8')).map((href) => `${path.relative(SRC, file)}: ${href}`));
        expect(anchors).toEqual(EXTERNAL);
    });

    it('sees an anchor however it is written', () => {
        expect(rawAnchors('const a = <><a href={to(x)} target="_blank">x</a><a href="/k8s/cluster" /><Link to="/a">y</Link></>;'))
            .toEqual(['{to(x)}', '"/k8s/cluster"']);
    });
});
