import fs from 'fs';
import path from 'path';
import * as React from 'react';
import { createRoot, Root } from 'react-dom/client';
import { act } from 'react';

import { ClusterUserDefinedNetwork, NodeNetworkState } from '../types';
import { cudnNodeId } from '../topology/ids';
import NodeVisualization from './NodeVisualization';
import { TestRouter } from './testRouter';

/**
 * The detached view (ovn-recon-jdc.1): a NodeNetworkState that is not an object on
 * this cluster is drawn from its own contents. Nothing is watched, the collector is
 * never asked, there is no host select and nothing links to a console page. Each
 * check is paired with the live view doing the opposite, so it cannot pass vacuously.
 */

const mockWatch = jest.fn((resource: unknown) => {
    void resource;
    return [[], true, undefined];
});
jest.mock('@openshift-console/dynamic-plugin-sdk', () => ({
    useK8sWatchResource: (resource: unknown) => mockWatch(resource)
}));

const mockFetchOvsBondState = jest.fn((node: string) => {
    void node;
    return new Promise(() => undefined);
});
jest.mock('./collectorApi', () => ({
    ...jest.requireActual('./collectorApi'),
    fetchOvsBondState: (node: string) => mockFetchOvsBondState(node)
}));

const fixture = <T,>(...segments: string[]): T =>
    JSON.parse(fs.readFileSync(path.join(process.cwd(), 'test', 'fixtures', ...segments), 'utf-8')) as T;

describe('NodeVisualization detached', () => {
    let container: HTMLDivElement;
    let root: Root;

    beforeEach(() => {
        mockWatch.mockClear();
        mockFetchOvsBondState.mockClear();
        container = document.createElement('div');
        document.body.appendChild(container);
        root = createRoot(container);
    });

    afterEach(() => {
        act(() => root.unmount());
        container.remove();
    });

    const render = (props: React.ComponentProps<typeof NodeVisualization>, select?: string) => {
        act(() => {
            root.render(
                <TestRouter initialEntry={`/ovn-recon/somewhere${select ? `?select=${select}` : ''}`}>
                    <NodeVisualization {...props} />
                </TestRouter>
            );
        });
    };

    const graphNodes = () => container.querySelectorAll('g[role="button"]').length;
    const hostSelect = () => container.querySelector('[aria-label="Host selector"]');

    describe('reads', () => {
        const nns = fixture<NodeNetworkState>('nns', 'basic-host.json');

        it('watches nothing and has no host select', () => {
            render({ nns, detached: true });
            expect(graphNodes()).toBeGreaterThan(0);
            expect(mockWatch).toHaveBeenCalled();
            mockWatch.mock.calls.forEach(([resource]) => expect(resource).toBeNull());
            expect(hostSelect()).toBeNull();
        });

        it('the live view watches the NodeNetworkStates and offers the host select', () => {
            render({ nns });
            expect(mockWatch.mock.calls.some(([resource]) => resource !== null)).toBe(true);
            expect(hostSelect()).not.toBeNull();
        });
    });

    describe('the collector', () => {
        const nns = fixture<NodeNetworkState>('nns', 'ovs-bond-slb.json');

        it('is not asked, even with its gate passed on', () => {
            render({ nns, detached: true, collectorEnabled: true });
            expect(graphNodes()).toBeGreaterThan(0);
            expect(mockFetchOvsBondState).not.toHaveBeenCalled();
        });

        it('is asked by the live view', () => {
            render({ nns, collectorEnabled: true });
            expect(mockFetchOvsBondState).toHaveBeenCalledWith('worker-1');
        });
    });

    describe('links', () => {
        const input = {
            nns: fixture<NodeNetworkState>('nns', 'primary-cudn-vrf.json'),
            cudns: fixture<ClusterUserDefinedNetwork[]>('cudn', 'primary-cudn-vrf.json'),
        };
        const select = cudnNodeId('example-p-cudn');
        const drawer = () => container.querySelector('.pf-v6-c-drawer__panel');

        it('are plain text in the drawer, and the links footer is gone', () => {
            render({ ...input, detached: true }, select);
            expect(drawer()?.textContent).toContain('example-p-cudn');
            expect(container.querySelectorAll('a[href]')).toHaveLength(0);
            expect(container.querySelector('[data-testid="elsewhere-links"]')).toBeNull();
        });

        it('are links in the live view', () => {
            render(input, select);
            expect(drawer()?.textContent).toContain('example-p-cudn');
            expect(container.querySelectorAll('a[href]').length).toBeGreaterThan(0);
            expect(container.querySelector('[data-testid="elsewhere-links"]')).not.toBeNull();
        });
    });
});
