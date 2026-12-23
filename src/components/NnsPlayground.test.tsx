import fs from 'fs';
import path from 'path';
import * as React from 'react';
import { createRoot, Root } from 'react-dom/client';
import { act } from 'react';
import * as yaml from 'js-yaml';

import NnsPlayground, { EDITOR_SHARE, PARSE_DELAY_MS } from './NnsPlayground';
import type { PlaygroundTreeState } from './NnsPlaygroundTree';
import { TestRouter } from './testRouter';

/**
 * The NodeNetworkState playground (ovn-recon-jdc.3): text in, physical graph out,
 * and nothing read from the cluster on the way. The editor is stood in for by a
 * textarea, since monaco does not run under jsdom.
 */

const mockWatch = jest.fn((resource: unknown) => {
    void resource;
    return [[], true, undefined];
});
jest.mock('@openshift-console/dynamic-plugin-sdk', () => ({
    DocumentTitle: () => null,
    useK8sWatchResource: (resource: unknown) => mockWatch(resource),
}));

jest.mock('@patternfly/react-code-editor', () => ({
    CodeEditor: ({ code, onChange }: { code: string; onChange: (value: string) => void }) => (
        <textarea data-testid="code-editor" value={code} onChange={(event) => onChange(event.target.value)} />
    ),
    Language: { yaml: 'yaml' },
}));

const mockFetch = jest.fn();
const onTree = jest.fn<void, [PlaygroundTreeState | null]>();
const lastTree = (): PlaygroundTreeState | null => onTree.mock.calls[onTree.mock.calls.length - 1]?.[0] ?? null;

const fixtureText = (name: string): string =>
    fs.readFileSync(path.join(process.cwd(), 'test', 'fixtures', 'nns', name), 'utf-8');

describe('NnsPlayground', () => {
    let container: HTMLDivElement;
    let root: Root;
    const realFetch = global.fetch;

    beforeEach(() => {
        jest.useFakeTimers();
        mockWatch.mockClear();
        mockFetch.mockReset();
        onTree.mockClear();
        global.fetch = mockFetch as unknown as typeof fetch;
        container = document.createElement('div');
        document.body.appendChild(container);
        root = createRoot(container);
        act(() => {
            root.render(<TestRouter initialEntry="/ovn-recon/playground"><NnsPlayground onTree={onTree} /></TestRouter>);
        });
    });

    afterEach(() => {
        act(() => root.unmount());
        container.remove();
        global.fetch = realFetch;
        jest.useRealTimers();
    });

    const byTestId = (id: string) => container.querySelector<HTMLElement>(`[data-testid="${id}"]`);
    const editor = () => byTestId('code-editor') as HTMLTextAreaElement;
    const graphNodeNames = () => Array.from(container.querySelectorAll('g[role="button"]'))
        .map((g) => g.getAttribute('aria-label') ?? '');
    const has = (name: string) => graphNodeNames().some((label) => label.startsWith(`${name} `));

    /** Type into the editor as React sees it, then let the parse delay pass. */
    const type = (text: string, wait = true) => {
        const setter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')?.set;
        act(() => {
            setter?.call(editor(), text);
            editor().dispatchEvent(new Event('input', { bubbles: true }));
        });
        if (wait) act(() => { jest.advanceTimersByTime(PARSE_DELAY_MS); });
    };

    const button = (label: string) => Array.from(container.querySelectorAll('button'))
        .find((candidate) => candidate.textContent?.trim() === label);

    it('starts empty, with nothing drawn and no error', () => {
        act(() => { jest.advanceTimersByTime(PARSE_DELAY_MS); });
        expect(byTestId('playground-empty')).not.toBeNull();
        expect(byTestId('playground-error')).toBeNull();
        expect(graphNodeNames()).toEqual([]);
    });

    it('draws the example at once, from the text alone', () => {
        act(() => button('Load example')?.click());
        expect(editor().value).toContain('name: example-node');
        expect(byTestId('playground-empty')).toBeNull();
        ['eno1', 'eno2', 'bond0', 'br-ex', 'eno3.100', 'br-vm', 'physnet-vm'].forEach((name) => {
            expect(has(name)).toBe(true);
        });
        // Nothing watched, nothing fetched, nothing linked.
        mockWatch.mock.calls.forEach(([resource]) => expect(resource).toBeNull());
        expect(mockFetch).not.toHaveBeenCalled();
        expect(container.querySelector('[aria-label="Host selector"]')).toBeNull();
        expect(container.querySelectorAll('a[href]')).toHaveLength(0);
    });

    it('draws pasted JSON only once typing rests', () => {
        type(fixtureText('basic-host.json'), false);
        expect(graphNodeNames()).toEqual([]);
        act(() => { jest.advanceTimersByTime(PARSE_DELAY_MS); });
        expect(has('eno1')).toBe(true);
        expect(has('br-ex')).toBe(true);
    });

    it('redraws on an edit', () => {
        act(() => button('Load example')?.click());
        expect(has('eno9')).toBe(false);
        type(editor().value.replace(/eno2/g, 'eno9'));
        expect(has('eno9')).toBe(true);
        expect(has('eno2')).toBe(false);
    });

    it('keeps the last graph while the text is broken, and names the line', () => {
        act(() => button('Load example')?.click());
        type(`${editor().value}\n  broken: [unclosed\n`);
        const error = byTestId('playground-error');
        expect(error?.textContent).toMatch(/\(line \d+\)/);
        expect(error?.textContent).toContain('The graph shows the last text that could be read.');
        expect(has('bond0')).toBe(true);

        type(editor().value.replace('\n  broken: [unclosed\n', ''));
        expect(byTestId('playground-error')).toBeNull();
    });

    it('reports text that is not a NodeNetworkState without drawing', () => {
        type('kind: ConfigMap\nmetadata:\n  name: nope\n');
        expect(byTestId('playground-error')).not.toBeNull();
        expect(byTestId('playground-error')?.textContent).not.toContain('last text');
        expect(byTestId('playground-empty')).not.toBeNull();
    });

    it('offers a picker when several nodes are pasted', () => {
        const a = JSON.parse(fixtureText('basic-host.json'));
        const b = JSON.parse(fixtureText('ovs-bond-slb.json'));
        type(yaml.dump({ apiVersion: 'v1', kind: 'List', items: [a, b] }));
        const picker = container.querySelector<HTMLSelectElement>('[aria-label="Pasted node"]');
        expect(Array.from(picker?.options ?? []).map((option) => option.value)).toEqual(['worker-basic', 'worker-1']);
        expect(has('eno1')).toBe(true);

        act(() => {
            picker!.value = 'worker-1';
            picker!.dispatchEvent(new Event('change', { bubbles: true }));
        });
        expect(has('eno1')).toBe(false);
        expect(graphNodeNames().length).toBeGreaterThan(0);
    });

    it('says that edits redraw, and where the text stands', () => {
        const status = () => byTestId('playground-status')?.textContent ?? '';
        expect(status()).toBe('Edits redraw the graph as you type.');
        act(() => button('Load example')?.click());
        expect(status()).toContain('Graph up to date');
        type(`${editor().value}\n# a comment`, false);
        expect(status()).toContain('Reading…');
        act(() => { jest.advanceTimersByTime(PARSE_DELAY_MS); });
        expect(status()).toContain('Graph up to date');
        type('interfaces: [unclosed');
        expect(status()).toContain('Not readable');
    });

    it('reports the pasted nodes for the tree, and draws the one chosen there', () => {
        expect(lastTree()).toMatchObject({ nodes: [], selected: null });
        const a = JSON.parse(fixtureText('basic-host.json'));
        const b = JSON.parse(fixtureText('ovs-bond-slb.json'));
        type(yaml.dump({ apiVersion: 'v1', kind: 'List', items: [a, b] }));
        expect(lastTree()?.nodes.map((node) => node.name)).toEqual(['worker-basic', 'worker-1']);
        expect(lastTree()?.nodes[0].interfaces).toBe(a.status.currentState.interfaces.length);
        expect(lastTree()?.selected).toBe('worker-basic');
        expect(has('eno1')).toBe(true);

        act(() => lastTree()?.onSelect('worker-1'));
        expect(lastTree()?.selected).toBe('worker-1');
        expect(has('eno1')).toBe(false);

        act(() => root.render(<div />));
        expect(lastTree()).toBeNull();
    });

    it('resizes the editor from the divider, by key and by drag', () => {
        const divider = byTestId('playground-divider')!;
        const now = () => Number(divider.getAttribute('aria-valuenow'));
        const key = (name: string) => act(() => {
            divider.dispatchEvent(new KeyboardEvent('keydown', { key: name, bubbles: true }));
        });
        expect(divider.getAttribute('role')).toBe('separator');
        expect(now()).toBe(Math.round(EDITOR_SHARE.initial * 100));
        key('ArrowRight');
        expect(now()).toBe(Math.round((EDITOR_SHARE.initial + EDITOR_SHARE.step) * 100));
        expect(byTestId('playground-editor')?.style.flex).toContain('36%');
        key('Home');
        expect(now()).toBe(Math.round(EDITOR_SHARE.min * 100));
        key('ArrowLeft');
        expect(now()).toBe(Math.round(EDITOR_SHARE.min * 100));
        key('End');
        expect(now()).toBe(Math.round(EDITOR_SHARE.max * 100));

        // A drag follows the pointer across the split's width.
        const split = divider.parentElement!;
        split.getBoundingClientRect = () => ({ left: 100, width: 1000 } as DOMRect);
        const pointer = (name: string, clientX: number) => act(() => {
            const event = new MouseEvent(name, { bubbles: true, clientX });
            divider.dispatchEvent(event);
        });
        pointer('pointerdown', 850);
        pointer('pointermove', 600);
        expect(now()).toBe(50);
        pointer('pointerup', 600);
        pointer('pointermove', 300);
        expect(now()).toBe(50);
        act(() => { divider.dispatchEvent(new MouseEvent('dblclick', { bubbles: true })); });
        expect(now()).toBe(Math.round(EDITOR_SHARE.initial * 100));
    });

    it('draws the networks pasted beside a node, and lists them for the tree (ovn-recon-jdc.5)', () => {
        act(() => button('Load example')?.click());
        // The example's CUDN rides the node's physnet-vm mapping.
        expect(has('vm-network')).toBe(true);
        expect(lastTree()?.networks).toEqual([{ kind: 'CUDN', name: 'vm-network' }]);
        mockWatch.mock.calls.forEach(([resource]) => expect(resource).toBeNull());
        expect(mockFetch).not.toHaveBeenCalled();
        expect(container.querySelectorAll('a[href]')).toHaveLength(0);

        // Taking the network out of the text takes it out of the graph and the tree.
        type(editor().value.split('\n---\n')[0]);
        expect(has('vm-network')).toBe(false);
        expect(has('physnet-vm')).toBe(true);
        expect(lastTree()?.networks).toEqual([]);
    });

    it('draws a pasted List of a node with its CUDNs and NADs', () => {
        const items = (dir: string) => JSON.parse(
            fs.readFileSync(path.join(process.cwd(), 'test', 'fixtures', dir, 'cluster-localnet-coverage.json'), 'utf-8'),
        ).items;
        const [node] = items('nns');
        type(JSON.stringify({ apiVersion: 'v1', kind: 'List', items: [node, ...items('cudn'), ...items('nad')] }));
        expect(byTestId('playground-error')).toBeNull();
        const kinds = (lastTree()?.networks ?? []).map((network) => network.kind);
        expect(kinds.filter((kind) => kind === 'CUDN')).toHaveLength(items('cudn').length);
        expect(kinds.filter((kind) => kind === 'NAD')).toHaveLength(items('nad').length);
        // More is drawn with the networks than without them.
        const withNetworks = graphNodeNames().length;
        type(JSON.stringify(node));
        expect(graphNodeNames().length).toBeLessThan(withNetworks);
    });

    it('starts with what a node handed over, drawn at once (ovn-recon-jdc.6)', () => {
        act(() => root.unmount());
        root = createRoot(container);
        const playgroundText = fixtureText('basic-host.json');
        act(() => {
            root.render(
                <TestRouter initialEntry={{ pathname: '/ovn-recon/playground', state: { playgroundText } }}>
                    <NnsPlayground onTree={onTree} />
                </TestRouter>,
            );
        });
        expect(editor().value).toBe(playgroundText);
        expect(has('eno1')).toBe(true);
        expect(lastTree()?.selected).toBe('worker-basic');
        expect(byTestId('playground-status')?.textContent).toContain('Graph up to date');
    });

    it('has no picker for one node', () => {
        type(fixtureText('basic-host.json'));
        expect(container.querySelector('[aria-label="Pasted node"]')).toBeNull();
    });
});
