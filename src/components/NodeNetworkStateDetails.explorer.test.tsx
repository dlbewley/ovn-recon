import fs from 'fs';
import path from 'path';
import * as React from 'react';
import { createRoot, Root } from 'react-dom/client';
import { act } from 'react';

import { nodePhysicalPath, nodeRoutesPath, playgroundPath } from '../routes';
import { handoffTextOf, parsePlaygroundInput } from './nnsPlaygroundModel';
import { toolbarButton } from './viewToolbarTestUtils';
import { NodeNetworkState } from '../types';
import { collectorRouting } from './bgpTesting';
import { NodeNetworkStateBody, NodeRoutesBody } from './NodeNetworkStateDetails';
import type { NodeRoutingRuntime } from './nodeRouting';
import { LocationRecord, TestRouter } from './testRouter';

const loadNns = (name: string): NodeNetworkState =>
    JSON.parse(
        fs.readFileSync(path.join(process.cwd(), 'test', 'fixtures', 'nns', `${name}.json`), 'utf-8'),
    ) as NodeNetworkState;

let mockNns: NodeNetworkState | undefined;
const mockWatched: string[] = [];

jest.mock('@openshift-console/dynamic-plugin-sdk', () => ({
    // Like the console's, the title goes to the document head, not the page.
    DocumentTitle: () => null,
    useK8sWatchResource: (resource: { groupVersionKind: { kind: string }; isList?: boolean } | null) => {
        if (resource) mockWatched.push(`${resource.groupVersionKind.kind}${resource.isList ? '[]' : ''}`);
        return resource?.groupVersionKind.kind === 'NodeNetworkState' && !resource.isList
            ? [mockNns, true, undefined]
            : [resource?.isList ? [] : undefined, true, undefined];
    },
}));

jest.mock('./useOvnCollectorFeatureGate', () => ({
    useOvnCollectorFeatureGate: () => ({ enabled: true }),
}));

// What the collector read for the node (ovn-recon-az0.3); undefined is "no answer",
// which leaves the Routes tab on NodeNetworkState.
let mockRouting: NodeRoutingRuntime | undefined;
const mockUseNodeRouting = jest.fn<NodeRoutingRuntime | undefined, unknown[]>(() => mockRouting);
jest.mock('./useNodeRouting', () => ({
    useNodeRouting: (...args: unknown[]) => mockUseNodeRouting(...args),
}));

/**
 * The physical body in the explorer's node scope, and the Routes body that took
 * its main routing table (ovn-recon-gbr.5).
 */
describe('node physical views in the explorer', () => {
    let container: HTMLDivElement;
    let root: Root;
    let locations: LocationRecord[];
    const current = () => locations[locations.length - 1];

    beforeEach(() => {
        container = document.createElement('div');
        document.body.appendChild(container);
        root = createRoot(container);
        locations = [];
        mockWatched.length = 0;
        mockNns = loadNns('primary-cudn-vrf');
        mockRouting = undefined;
        mockUseNodeRouting.mockClear();
    });

    afterEach(() => {
        act(() => root.unmount());
        container.remove();
    });

    const render = (entry: string, element: React.ReactElement) => act(() => root.render(
        <TestRouter initialEntry={entry} onLocation={(record) => locations.push(record)}>
            {element}
        </TestRouter>,
    ));

    describe('NodeNetworkStateBody inExplorer', () => {
        it('draws the graph alone: no heading, breadcrumb, cross-links, routing table, host select or card', () => {
            render(nodePhysicalPath('worker-1'), <NodeNetworkStateBody name="worker-1" inExplorer />);
            expect(container.querySelector('[data-testid="node-physical-body"]')).not.toBeNull();
            expect(container.querySelector('[data-testid="node-visualization-plain"]')).not.toBeNull();
            expect(container.querySelectorAll('h1')).toHaveLength(0);
            expect(container.querySelector('.pf-v6-c-breadcrumb')).toBeNull();
            expect(container.textContent).not.toContain('View logical OVN topology');
            expect(container.querySelector('[data-testid="main-routing-table"]')).toBeNull();
            expect(container.querySelector('[aria-label="Host selector"]')).toBeNull();
            expect(container.textContent).not.toContain('OVN Recon - Network Topology');
            // The graph itself is there: its interfaces are drawn.
            expect(container.textContent).toContain('br-ex');
        });

        it('opens the playground with a copy of the node, from More actions (ovn-recon-jdc.6)', async () => {
            render(nodePhysicalPath('worker-1'), <NodeNetworkStateBody name="worker-1" inExplorer />);
            await act(async () => toolbarButton(container, 'More actions')!.click());
            const item = document.querySelector<HTMLElement>('[data-testid="view-action-open-in-playground"]');
            expect(item?.textContent).toContain('Open in playground');
            await act(async () => (item?.querySelector('button') ?? item)!.click());

            expect(current().pathname).toBe(playgroundPath());
            // The text rides in the location's state, never the URL.
            expect(current().search).toBe('');
            const text = handoffTextOf(current().location.state);
            expect(text).toContain('kind: NodeNetworkState');
            expect(text).not.toContain('managedFields');
            const parsed = parsePlaygroundInput(text ?? '');
            expect(parsed.ok && parsed.nodes.map((node) => node.name)).toEqual([mockNns?.metadata?.name]);
        });

        it('offers the playground only in the explorer', () => {
            render(nodePhysicalPath('worker-1'), <NodeNetworkStateBody name="worker-1" />);
            expect(toolbarButton(container, 'More actions')).toBeNull();
        });

        it('leaves the routed page as it was', () => {
            render(nodePhysicalPath('worker-1'), <NodeNetworkStateBody name="worker-1" />);
            expect(container.querySelector('h1')?.textContent).toBe('Node Network Topology: worker-1');
            expect(container.querySelector('[data-testid="main-routing-table"]')).not.toBeNull();
            expect(container.textContent).toContain('OVN Recon - Network Topology');
        });
    });

    describe('NodeRoutesBody', () => {
        const interfaceButtons = () => Array.from(container.querySelectorAll('td[data-label="Interface"] button'));

        it('lists the main routing table, open, with no graph', () => {
            render(nodeRoutesPath('worker-1'), <NodeRoutesBody name="worker-1" />);
            const body = container.querySelector('[data-testid="node-routes-body"]')!;
            expect(body.querySelector('table[aria-label="Main routing table"]')).not.toBeNull();
            expect(body.querySelectorAll('tbody tr').length).toBeGreaterThan(0);
            expect(container.querySelector('[data-testid="node-visualization-plain"]')).toBeNull();
        });

        it('says which routes NodeNetworkState cannot list (ovn-recon-az0.2)', () => {
            render(nodeRoutesPath('worker-1'), <NodeRoutesBody name="worker-1" />);
            expect(container.querySelector('[data-testid="routes-not-listed-note"]')?.textContent).toBe(
                'Routes installed by a routing daemon (BGP, for one) and the connected routes the kernel adds for each '
                + 'interface address are not listed: nmstate does not report them.');
        });

        // ovn-recon-az0.3: NodeNetworkState is augmented, not replaced.
        describe('with the collector\'s kernel table', () => {
            const cell = (row: Element, column: string) => (row.querySelector(`td[data-label="${column}"]`)?.textContent ?? '').trim();
            const rows = () => Array.from(container.querySelectorAll('[data-testid="node-routes-body"] tbody tr'));

            it('asks for the node\'s routing with the collector gate on, handing over NodeNetworkState\'s routes', () => {
                render(nodeRoutesPath('worker-1'), <NodeRoutesBody name="worker-1" />);
                const [node, enabled, nnsRoutes] = mockUseNodeRouting.mock.calls[mockUseNodeRouting.mock.calls.length - 1];
                expect(node).toBe('worker-1');
                expect(enabled).toBe(true);
                expect((nnsRoutes as unknown[]).length).toBeGreaterThan(0);
            });

            it('draws the kernel\'s main table: the BGP route, its peer, a Protocol column, and no nmstate note', () => {
                mockNns = loadNns('bgp-two-primary-vrfs');
                mockRouting = collectorRouting();
                const widths = jest.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(1200);
                render(nodeRoutesPath('worker-1'), <NodeRoutesBody name="worker-1" />);
                widths.mockRestore();
                const bgp = rows().find((row) => cell(row, 'Destination').startsWith('10.254.254.0/24'));
                expect(bgp).toBeDefined();
                expect(cell(bgp!, 'Protocol')).toBe('bgp');
                expect(bgp!.querySelector('[data-testid="kernel-route-learned-from"]')?.textContent)
                    .toBe('learned from 192.0.2.1 (AS 65001), AS path 65001');
                // The main table only: the VRF's copy of the route stays in the VRF's drawer.
                expect(rows().filter((row) => cell(row, 'Destination').startsWith('10.254.254.0/24'))).toHaveLength(1);
                expect(container.querySelector('[data-testid="routes-not-listed-note"]')).toBeNull();
                expect(container.querySelector('[data-testid="routes-from-kernel-note"]')?.textContent)
                    .toContain('Read from the node\'s kernel by the collector');
            });

            it('keeps NodeNetworkState\'s table and says why when the collector could not be read', () => {
                mockRouting = { routesProblem: 'Collector does not report kernel routes: it is older than this plugin' };
                render(nodeRoutesPath('worker-1'), <NodeRoutesBody name="worker-1" />);
                expect(container.querySelector('[data-testid="routes-from-kernel-note"]')).toBeNull();
                expect(container.querySelector('[data-testid="routes-not-listed-note"]')?.textContent).toContain(
                    'nmstate does not report them. The collector\'s kernel table would list them: '
                    + 'Collector does not report kernel routes: it is older than this plugin.');
                expect(rows().length).toBeGreaterThan(0);
            });
        });

        it('opens the Physical tab with a drawn interface selected', () => {
            render(nodeRoutesPath('worker-1'), <NodeRoutesBody name="worker-1" />);
            const brEx = interfaceButtons().find((button) => button.textContent === 'br-ex');
            expect(brEx).toBeDefined();
            act(() => (brEx as HTMLButtonElement).click());
            expect(current().pathname).toBe(nodePhysicalPath('worker-1'));
            expect(current().search).toMatch(/^\?select=/);
            expect(current().navigationType).toBe('PUSH');
        });

        it('moves Metric, Source and MTU into the rows when its width is short of the full table', () => {
            const widths = jest.spyOn(HTMLElement.prototype, 'clientWidth', 'get');
            widths.mockReturnValue(780);
            render(nodeRoutesPath('worker-1'), <NodeRoutesBody name="worker-1" />);
            const headers = () => Array.from(container.querySelectorAll('[data-testid="node-routes-body"] thead th'))
                .map((th) => th.textContent?.trim()).filter(Boolean);
            expect(headers()).not.toContain('Metric');
            expect(headers()).not.toContain('MTU');
            expect(headers()).toEqual(expect.arrayContaining(['Destination', 'Gateway', 'Interface']));

            widths.mockReturnValue(1000);
            act(() => root.unmount());
            root = createRoot(container);
            render(nodeRoutesPath('worker-1'), <NodeRoutesBody name="worker-1" />);
            // Source is a column only when some route has one; this capture's have none.
            expect(headers()).toEqual(expect.arrayContaining(['Destination', 'Gateway', 'Interface', 'Metric', 'MTU']));
            widths.mockRestore();
        });

        it('says so when the node has no NodeNetworkState', () => {
            mockNns = undefined;
            render(nodeRoutesPath('nope'), <NodeRoutesBody name="nope" />);
            expect(container.textContent).toContain('There is no NodeNetworkState named nope');
        });
    });
});
