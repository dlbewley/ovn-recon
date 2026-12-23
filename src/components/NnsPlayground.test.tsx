import fs from 'fs';
import path from 'path';
import * as React from 'react';
import { createRoot, Root } from 'react-dom/client';
import { act } from 'react';
import * as yaml from 'js-yaml';

import NnsPlayground, { PARSE_DELAY_MS } from './NnsPlayground';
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
        global.fetch = mockFetch as unknown as typeof fetch;
        container = document.createElement('div');
        document.body.appendChild(container);
        root = createRoot(container);
        act(() => {
            root.render(<TestRouter initialEntry="/ovn-recon/playground"><NnsPlayground /></TestRouter>);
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

    it('has no picker for one node', () => {
        type(fixtureText('basic-host.json'));
        expect(container.querySelector('[aria-label="Pasted node"]')).toBeNull();
    });
});
