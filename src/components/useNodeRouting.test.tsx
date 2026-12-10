import * as React from 'react';
import { createRoot, Root } from 'react-dom/client';
import { act } from 'react';

import { loadFrrBgp, loadHostRoutes } from './bgpTesting';
import { CollectorEndpointMissingError } from './collectorApi';
import type { NodeRoutingRuntime } from './nodeRouting';
import { useNodeRouting } from './useNodeRouting';

// jest.setup.js stubs the hook for every other suite.
jest.unmock('./useNodeRouting');

const mockFetchHostRoutes = jest.fn();
const mockFetchFrrBgpState = jest.fn();
jest.mock('./collectorApi', () => ({
    ...jest.requireActual('./collectorApi'),
    fetchHostRoutes: (...args: unknown[]) => mockFetchHostRoutes(...args),
    fetchFrrBgpState: (...args: unknown[]) => mockFetchFrrBgpState(...args),
}));

/** The hook that asks the collector for a node's kernel routes and BGP state (ovn-recon-az0.3). */
describe('useNodeRouting', () => {
    let container: HTMLDivElement;
    let root: Root;
    let seen: (NodeRoutingRuntime | undefined)[];

    const Probe: React.FC<{ node: string; enabled: boolean }> = ({ node, enabled }) => {
        seen.push(useNodeRouting(node, enabled));
        return null;
    };
    const render = (node: string, enabled: boolean) => act(async () => root.render(<Probe node={node} enabled={enabled} />));
    const last = () => seen[seen.length - 1];

    beforeEach(() => {
        mockFetchHostRoutes.mockReset().mockResolvedValue(loadHostRoutes());
        mockFetchFrrBgpState.mockReset().mockResolvedValue(loadFrrBgp());
        seen = [];
        container = document.createElement('div');
        document.body.appendChild(container);
        root = createRoot(container);
    });

    afterEach(() => {
        act(() => root.unmount());
        container.remove();
    });

    it('asks nothing with the collector off', async () => {
        await render('worker-1', false);
        expect(mockFetchHostRoutes).not.toHaveBeenCalled();
        expect(mockFetchFrrBgpState).not.toHaveBeenCalled();
        expect(last()).toBeUndefined();
    });

    it('asks both routes for the node, once, and returns the live table and BGP state', async () => {
        await render('worker-1', true);
        expect(mockFetchHostRoutes.mock.calls).toEqual([['worker-1']]);
        expect(mockFetchFrrBgpState.mock.calls).toEqual([['worker-1']]);
        expect(seen[0]).toBeUndefined();
        expect(last()?.routes?.some((route) => route.protocol === 'bgp' && route.learnedFrom?.peer === '192.0.2.1')).toBe(true);
        expect(last()?.bgp?.available).toBe(true);
    });

    it('keeps one answer when the other request fails, with the failure as one line', async () => {
        mockFetchFrrBgpState.mockRejectedValue(new CollectorEndpointMissingError('BGP runtime state', []));
        await render('worker-1', true);
        expect(last()?.routes).toBeDefined();
        expect(last()?.bgp).toBeUndefined();
        expect(last()?.bgpProblem).toBe('Collector does not report BGP runtime state: it is older than this plugin');
    });

    it('asks again for another node and shows nothing of the first meanwhile', async () => {
        await render('worker-1', true);
        let answer: (value: unknown) => void = () => undefined;
        mockFetchHostRoutes.mockReturnValue(new Promise((resolve) => { answer = resolve; }));
        mockFetchFrrBgpState.mockReturnValue(new Promise(() => undefined));
        await render('worker-2', true);
        expect(mockFetchHostRoutes).toHaveBeenLastCalledWith('worker-2');
        expect(last()).toBeUndefined();
        await act(async () => answer(loadHostRoutes()));
        expect(last()?.routes).toBeDefined();
    });
});
