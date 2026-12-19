import * as React from 'react';
import { createRoot, Root } from 'react-dom/client';
import { act } from 'react';

import type { SeverityCounts } from '../insights/selectors';
import { ClusterLogicalTopology, CollectorStatusResponse, LogicalTopologySnapshot } from '../types';
import { CollectorFailure, statusFromAggregate } from './collectorApi';
import CollectorStatus, { CollectorState, collectorIsWarming, useCollectorState, warmUpProgress } from './CollectorStatus';
import NetworksTable from './NetworksTable';
import NodesTable, { NodesTableProps } from './NodesTable';
import { NodeSummary, OverviewNetworkRow } from './overviewModel';
import { TestRouter } from './testRouter';

import cnv1 from '../../collector/fixtures/snapshots/cnv-1.json';

/**
 * The overview's nodes table, networks table and collector line as components of
 * their own (ovn-recon-gbr.3): each draws from its props with no overview page, card
 * or title around it. What they show inside the overview is held by the overview's
 * own suites, which this change left as they were.
 */

// jest.mock factories may only close over identifiers prefixed `mock`.
const mockGate: { enabled: boolean; loaded: boolean; loadError: unknown } = { enabled: true, loaded: true, loadError: null };

jest.mock('./useOvnCollectorFeatureGate', () => ({
    useOvnCollectorFeatureGate: () => ({ ...mockGate }),
}));

const counts = (overrides: Partial<SeverityCounts>): SeverityCounts => ({
    warning: 0, info: 0, total: 0, ...overrides,
} as SeverityCounts);

const summary = (name: string, overrides: Partial<NodeSummary> = {}): NodeSummary => ({
    name,
    interfacesUp: 3,
    interfacesTotal: 5,
    bridges: ['br-ex'],
    bridgeMappings: 1,
    lldpNeighbors: 0,
    ...overrides,
});

const networkRow = (name: string, overrides: Partial<OverviewNetworkRow> = {}): OverviewNetworkRow => ({
    key: `cudn//${name}`,
    record: { kind: 'cudn', name, topology: 'Localnet', role: 'Secondary' } as OverviewNetworkRow['record'],
    path: `/ovn-recon/networks/cudn/${name}`,
    wired: { wired: 2, total: 3 },
    notCreated: false,
    findings: counts({}),
    ...overrides,
});

const topology = (warnings: ClusterLogicalTopology['warnings'] = []): ClusterLogicalTopology => {
    const snapshot: LogicalTopologySnapshot = {
        ...(cnv1 as unknown as LogicalTopologySnapshot),
        metadata: { ...(cnv1 as unknown as LogicalTopologySnapshot).metadata, generatedAt: new Date().toISOString() },
    };
    return {
        metadata: { schemaVersion: '2', generatedAt: new Date().toISOString(), sourceHealth: 'healthy' },
        snapshots: [snapshot, snapshot],
        warnings,
    };
};

/** The status a collector answers GET /status with (ovn-recon-1zx), from the fixture. */
const collectorStatus = (warnings: ClusterLogicalTopology['warnings'] = []): CollectorStatusResponse =>
    statusFromAggregate(topology(warnings));

const collectorState = (overrides: Partial<CollectorState> = {}): CollectorState => ({
    enabled: true, gateLoaded: true, status: collectorStatus(), error: '', loading: false, ...overrides,
});

describe('the overview\'s parts on their own (ovn-recon-gbr.3)', () => {
    let container: HTMLDivElement;
    let root: Root;

    beforeEach(() => {
        container = document.createElement('div');
        document.body.appendChild(container);
        root = createRoot(container);
        mockGate.enabled = true;
        mockGate.loaded = true;
        mockGate.loadError = null;
    });

    afterEach(() => {
        act(() => root.unmount());
        container.remove();
        jest.restoreAllMocks();
    });

    const render = async (element: React.ReactElement) => {
        await act(async () => {
            root.render(<TestRouter initialEntry="/a/host/page">{element}</TestRouter>);
        });
    };

    const expectNoCardOrTitle = () => {
        expect(container.querySelector('.pf-v6-c-card')).toBeNull();
        expect(container.querySelector('h1')).toBeNull();
        expect(container.querySelector('nav[aria-label="Breadcrumb"]')).toBeNull();
    };

    describe('NodesTable', () => {
        const nodesProps = (overrides: Partial<NodesTableProps> = {}): NodesTableProps => ({
            summaries: [
                summary('control-0', { bridges: ['br-ex', 'br-vmdata'], bridgeMappings: 2, lldpNeighbors: 2 }),
                summary('worker-0'),
                summary('worker-1'),
            ],
            roles: new Map([['control-0', 'control plane'], ['worker-0', 'worker']]),
            findingCounts: new Map([['worker-0', counts({ warning: 2, total: 2 })]]),
            loaded: true,
            showLogical: true,
            ...overrides,
        });

        const rowNames = () => Array.from(container.querySelectorAll('[data-testid^="overview-node-"]'))
            .map((row) => row.querySelector('td')!.textContent);
        const cells = (name: string) =>
            Array.from(container.querySelectorAll(`[data-testid="overview-node-${name}"] td`)).map((td) => td.textContent);
        const filter = () => container.querySelector<HTMLInputElement>('input[aria-label="Filter nodes by name"]')!;
        const type = async (value: string) => {
            await act(async () => {
                const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set;
                setter?.call(filter(), value);
                filter().dispatchEvent(new Event('input', { bubbles: true }));
            });
        };

        it('draws its toolbar and one row per node, with no card or title around it', async () => {
            await render(<NodesTable {...nodesProps()} />);

            expectNoCardOrTitle();
            expect(rowNames()).toEqual(['control-0', 'worker-0', 'worker-1']);
            expect(cells('control-0')).toEqual([
                'control-0', 'control plane', '', '3 up / 5', 'br-ex, br-vmdata', '2', '2', 'Physical · Logical · NNS',
            ]);
            // A node the Node list does not name has no role, not a wrong one.
            expect(cells('worker-1')[1]).toBe('');
            expect(container.textContent).toContain('3 nodes with NodeNetworkState');
            expect(container.querySelector('[data-testid="overview-fleet-summary"]')!.textContent)
                .toBe('4 bridge mappings across 2 bridges · 1 node reports LLDP neighbors');
        });

        it('links each node to its views, and its findings count to the node page', async () => {
            await render(<NodesTable {...nodesProps()} />);

            const row = container.querySelector('[data-testid="overview-node-worker-0"]')!;
            expect(Array.from(row.querySelectorAll('td:last-child a')).map((anchor) => anchor.getAttribute('href'))).toEqual([
                '/ovn-recon/node-network-state/worker-0',
                '/ovn-recon/ovn/worker-0',
                '/k8s/cluster/nmstate.io~v1beta1~NodeNetworkState/worker-0',
            ]);
            const findings = container.querySelector('[data-testid="overview-findings-worker-0"] a')!;
            expect(findings.getAttribute('href')).toBe('/ovn-recon/node-network-state/worker-0');
            expect(findings.getAttribute('aria-label')).toBe('2 warnings on worker-0');
            expect(container.querySelector('[data-testid="overview-findings-worker-1"] a')).toBeNull();
        });

        it('offers no logical view while the collector is off', async () => {
            await render(<NodesTable {...nodesProps({ showLogical: false })} />);
            expect(cells('worker-0')[7]).toBe('Physical · NNS');
        });

        it('narrows the rows by name with its own filter', async () => {
            await render(<NodesTable {...nodesProps()} />);

            await type('WORK');
            expect(rowNames()).toEqual(['worker-0', 'worker-1']);
            expect(container.textContent).toContain('2 of 3 nodes with NodeNetworkState');

            await type('nope');
            expect(rowNames()).toEqual([]);
            expect(container.querySelector('tbody')!.textContent).toBe('No nodes match.');
        });

        it('says what it is waiting for, what failed, and when there is nothing', async () => {
            await render(<NodesTable {...nodesProps({ loaded: false })} />);
            expect(container.querySelector('tbody')!.textContent).toBe('Loading...');

            await render(<NodesTable {...nodesProps({ summaries: [], loaded: false, error: 'forbidden' })} />);
            expect(container.querySelector('tbody')!.textContent).toBe('Error loading NodeNetworkStates: forbidden');
            // Nothing was counted, so no totals are stated (ovn-recon-apq).
            expect(container.querySelector('[data-testid="overview-fleet-summary"]')).toBeNull();
            expect(container.textContent).not.toContain('with NodeNetworkState');

            await render(<NodesTable {...nodesProps({ summaries: [] })} />);
            expect(container.querySelector('tbody')!.textContent).toBe('No NodeNetworkState resources found.');
        });
    });

    describe('NetworksTable', () => {
        const rowNames = () => Array.from(container.querySelectorAll('[data-testid^="overview-network-cudn-"]'))
            .map((row) => row.querySelector('td')!.textContent);

        it('draws the rows it is handed, with no card or title around it', async () => {
            const rows = [
                networkRow('vlan-10', { findings: counts({ warning: 1, total: 1 }) }),
                networkRow('vlan-20', { wired: undefined }),
            ];
            await render(<NetworksTable rows={rows} loaded />);

            expectNoCardOrTitle();
            expect(rowNames()).toEqual(['vlan-10', 'vlan-20']);
            const cells = (name: string) =>
                Array.from(container.querySelectorAll(`[data-testid="overview-network-cudn-${name}"] td`)).map((td) => td.textContent);
            expect(cells('vlan-10').slice(0, 5)).toEqual(['vlan-10', 'CUDN', 'Localnet', 'Secondary', '2 of 3']);
            expect(cells('vlan-20')).toEqual(['vlan-20', 'CUDN', 'Localnet', 'Secondary', '-', '']);
            const findings = container.querySelector('[data-testid="overview-network-findings-cudn-vlan-10"] a')!;
            expect(findings.getAttribute('href')).toBe('/ovn-recon/networks/cudn/vlan-10');
            expect(findings.getAttribute('aria-label')).toBe('1 warning on vlan-10');
        });

        it('does not cap the list: that is the host\'s choice', async () => {
            const rows = Array.from({ length: 14 }, (_unused, index) => networkRow(`net-${String(index).padStart(2, '0')}`));
            await render(<NetworksTable rows={rows} loaded />);
            expect(rowNames()).toHaveLength(14);
        });

        it('marks a network that was not created', async () => {
            await render(<NetworksTable rows={[networkRow('vlan-10', { notCreated: true })]} loaded />);
            expect(container.querySelector('[data-testid="overview-network-not-created"]')!.textContent).toBe('Not created');
        });

        it('says when it is loading and when there are no networks', async () => {
            await render(<NetworksTable rows={[networkRow('vlan-10')]} loaded={false} />);
            expect(container.querySelector('tbody')!.textContent).toBe('Loading...');

            await render(<NetworksTable rows={[]} loaded />);
            expect(container.querySelector('tbody')!.textContent).toBe('No networks found.');
        });
    });

    describe('CollectorStatus', () => {
        const buttonTexts = () => Array.from(container.querySelectorAll('button')).map((button) => button.textContent);
        const openDetails = async (): Promise<string> => {
            const button = Array.from(container.querySelectorAll('button'))
                .find((candidate) => candidate.textContent === 'Collector details')!;
            await act(async () => {
                button.click();
                await new Promise((resolve) => setTimeout(resolve, 0));
            });
            // PatternFly mounts the popover in document.body.
            return document.querySelector('[data-testid="overview-collector-details"]')?.textContent ?? '';
        };

        it('is one line with its details popover, and nothing of the overview around it', async () => {
            await render(<CollectorStatus collector={collectorState()} />);

            expectNoCardOrTitle();
            expect(container.textContent).toContain('Assembled from 2 nodes');
            expect(container.textContent).not.toContain('Cluster logical topology');
            expect(container.querySelector('a')).toBeNull();
            expect(buttonTexts()).toEqual(['Collector details']);

            const details = await openDetails();
            expect(details).toContain('Node databases2');
            expect(details).toContain('Refreshedevery 60 seconds');
        });

        it('puts a host\'s label first and its action last', async () => {
            await render(
                <CollectorStatus
                    collector={collectorState()}
                    label={<strong data-testid="host-label">Collector</strong>}
                    action={<a href="/somewhere" data-testid="host-action">Open</a>}
                />,
            );

            const items = Array.from(container.querySelectorAll('.pf-v6-l-flex')[0].children);
            expect(items[0].querySelector('[data-testid="host-label"]')).not.toBeNull();
            expect(items[items.length - 1].querySelector('[data-testid="host-action"]')).not.toBeNull();
            expect(container.textContent).toContain('Assembled from 2 nodes');
        });

        it('says when the gate is unknown, the collector is off, or it does not answer', async () => {
            await render(<CollectorStatus collector={collectorState({ gateLoaded: false, enabled: false, status: null })} />);
            expect(container.textContent).toBe('Loading...');
            expect(buttonTexts()).toEqual([]);

            await render(<CollectorStatus collector={collectorState({ enabled: false, status: null })} />);
            expect(container.textContent).toContain('Collector not enabled');
            expect(await openDetails()).toContain('spec.collector.enabled');
        });

        it('says the settings could not be read, not that the collector is off (ovn-recon-qll)', async () => {
            const Probe: React.FC = () => <CollectorStatus collector={useCollectorState()} />;
            mockGate.enabled = false;
            mockGate.loadError = Object.assign(new Error('ovnrecons.recon.bewley.net is forbidden'), { code: 403 });
            await render(<Probe />);
            expect(container.textContent).toContain('You don\'t have permission to see the collector\'s settings');
            expect(container.textContent).not.toContain('Loading');
            expect(container.textContent).not.toContain('not enabled');
            expect(await openDetails()).toContain('reads the OvnRecon resource');

            mockGate.loadError = new Error('timed out');
            await render(<Probe />);
            expect(container.textContent).toContain('The collector\'s settings could not be read');
        });

        it('names an unreachable collector and counts its warnings', async () => {
            await render(<CollectorStatus collector={collectorState({ status: null, error: 'HTTP 503' })} />);
            expect(container.textContent).toContain('Collector is not answering');

            await render(
                <CollectorStatus
                    collector={collectorState({ status: collectorStatus([{ code: 'A', message: 'one' }, { code: 'B', message: 'two' }]) })}
                />,
            );
            expect(container.textContent).toContain('2 collector warnings');
        });

        it('tells a user without permission what is missing, not that the collector is down (ovn-recon-49x)', async () => {
            const summary = 'You need permission to get nodes to see live OVN data';
            await render(
                <CollectorStatus
                    collector={collectorState({
                        status: null,
                        error: summary,
                        failure: { summary, status: 403, attempts: [], message: summary, denied: true },
                        deployment: { namespace: 'recon', name: 'mine-collector' },
                    })}
                />,
            );
            expect(container.textContent).toContain(summary);
            expect(container.textContent).not.toContain('not answering');
            expect(await openDetails()).toContain('a cluster administrator can grant that');
            // Nothing is broken, so nothing points at the Deployment.
            expect(document.querySelector('[data-testid="collector-links"]')).toBeNull();
        });

        // ovn-recon-nt4.4: the states a collector restart walks through.
        describe('through a collector restart (ovn-recon-nt4.4)', () => {
            const unreachable: CollectorFailure = {
                summary: 'Collector is not answering (HTTP 502)',
                status: 502,
                attempts: ['/api/plugins/ovn-recon/api/v1/snapshots -> HTTP 502', '/api/proxy/x -> HTTP 404'],
                message: 'Collector request failed. Attempts: ...',
            };
            const deployment = { namespace: 'recon', name: 'mine-collector' };
            const detailsElement = () => document.querySelector('[data-testid="overview-collector-details"]')!;

            it('waits for the first answer, with a spinner while it is asked', async () => {
                await render(<CollectorStatus collector={collectorState({ status: null, loading: true })} />);
                expect(container.textContent).toContain('Waiting for the collector');
                expect(container.textContent).not.toContain('Freshness unknown');
                expect(container.querySelector('[role="progressbar"]')).not.toBeNull();
                expect(await openDetails()).toContain('Waiting for the collector\'s first answer');
            });

            it('says it is not answering in one line, with links and the routes behind Details', async () => {
                await render(
                    <CollectorStatus collector={collectorState({ status: null, error: unreachable.message, failure: unreachable, deployment })} />,
                );
                expect(container.textContent).toContain('Collector is not answering (HTTP 502)');
                expect(container.textContent).not.toContain('/api/');
                expect(container.textContent).not.toContain('Waiting for the collector');

                const details = await openDetails();
                expect(details).toContain('Collector is not answering (HTTP 502)');
                expect(Array.from(detailsElement().querySelectorAll('a')).map((link) => link.getAttribute('href'))).toEqual([
                    '/k8s/ns/recon/apps~v1~Deployment/mine-collector',
                    '/k8s/ns/recon/apps~v1~Deployment/mine-collector/pods',
                    '/k8s/ns/recon/apps~v1~Deployment/mine-collector/events',
                ]);
                const section = detailsElement().querySelector('[data-testid="collector-failure-details"]')!;
                const toggle = section.querySelector('button')!;
                expect(toggle.getAttribute('aria-expanded')).toBe('false');
                await act(async () => { toggle.click(); });
                expect(toggle.getAttribute('aria-expanded')).toBe('true');
                expect(Array.from(section.querySelectorAll('li')).map((item) => item.textContent)).toEqual(unreachable.attempts);
            });

            it('leaves the links out until it knows where the collector runs', async () => {
                await render(<CollectorStatus collector={collectorState({ status: null, failure: unreachable, error: 'x' })} />);
                await openDetails();
                expect(detailsElement().querySelector('[data-testid="collector-links"]')).toBeNull();
                expect(detailsElement().querySelector('[data-testid="collector-failure-details"]')).not.toBeNull();
            });

            it('keeps the last aggregate on the line beside a refresh that failed', async () => {
                await render(<CollectorStatus collector={collectorState({ failure: unreachable, error: 'x', deployment })} />);
                expect(container.textContent).toContain('Assembled from 2 nodes');
                expect(container.textContent).toContain('Collector is not answering (HTTP 502)');
                const details = await openDetails();
                expect(details).toContain('Last refresh failed');
                expect(detailsElement().querySelectorAll('[data-testid="collector-links"] a')).toHaveLength(3);
            });

            it('says the cache is warming while any zone carries COLLECTOR_WARMING', async () => {
                const warm = collectorStatus();
                warm.zones = warm.zones.map((zone, index) => (index === 0
                    ? { ...zone, warnings: [...zone.warnings, { code: 'COLLECTOR_WARMING', message: 'warming' }] }
                    : zone));
                expect(collectorIsWarming(warm)).toBe(true);
                expect(collectorIsWarming(collectorStatus())).toBe(false);
                expect(collectorIsWarming(null)).toBe(false);

                await render(<CollectorStatus collector={collectorState({ status: warm })} />);
                expect(container.textContent).toContain('Warming cache');
                expect(container.textContent).toContain('Assembled from 2 nodes');
                expect(await openDetails()).toContain('Warming after start-up');

                await render(<CollectorStatus collector={collectorState()} />);
                expect(container.textContent).not.toContain('Warming cache');
            });

            it('counts the warm-up\'s nodes when the collector reports them (ovn-recon-1zx)', async () => {
                const warming = { ...collectorStatus(), warmUp: { nodes: 3, done: 1 } };
                expect(collectorIsWarming(warming)).toBe(true);
                expect(warmUpProgress(warming)).toBe('1 of 3 nodes');
                // Before the sweep has listed the nodes it reports none.
                expect(warmUpProgress({ ...warming, warmUp: { nodes: 0, done: 0 } })).toBe('');

                await render(<CollectorStatus collector={collectorState({ status: warming })} />);
                expect(container.textContent).toContain('Warming cache: 1 of 3 nodes');
                expect(await openDetails()).toContain('Warming after start-up (1 of 3 nodes collected)');
            });

            it('reads the OVN version from the status', async () => {
                await render(<CollectorStatus collector={collectorState()} />);
                const version = collectorStatus().zones[0].ovnVersion;
                expect(version).toBeTruthy();
                expect(await openDetails()).toContain(version!.split('-')[0]);
            });
        });
    });

    describe('useCollectorState', () => {
        const Probe: React.FC<{ onState: (state: CollectorState) => void }> = ({ onState }) => {
            const state = useCollectorState();
            onState(state);
            return null;
        };

        const settle = async () => {
            await act(async () => {
                await new Promise((resolve) => setTimeout(resolve, 0));
            });
        };

        it('asks the collector for its status, not the aggregate, while the gate is on (ovn-recon-1zx)', async () => {
            const payload = collectorStatus();
            global.fetch = jest.fn().mockResolvedValue({ ok: true, json: async () => payload }) as unknown as typeof fetch;
            const states: CollectorState[] = [];

            await render(<Probe onState={(state) => states.push(state)} />);
            await settle();

            const last = states[states.length - 1];
            expect(last).toMatchObject({ enabled: true, gateLoaded: true, error: '', loading: false });
            expect(last.status).toBe(payload);
            const urls = (global.fetch as jest.Mock).mock.calls.map(([url]) => url as string);
            expect(urls).toEqual(['/api/plugins/ovn-recon/api/v1/status']);
        });

        it('never asks a disabled collector', async () => {
            mockGate.enabled = false;
            global.fetch = jest.fn() as unknown as typeof fetch;
            const states: CollectorState[] = [];

            await render(<Probe onState={(state) => states.push(state)} />);
            await settle();

            expect(global.fetch).not.toHaveBeenCalled();
            expect(states[states.length - 1]).toMatchObject({ enabled: false, gateLoaded: true, status: null });
        });

        it('records a failure with the status of the likeliest route', async () => {
            global.fetch = jest.fn().mockImplementation(async (url: string) => ({
                ok: false,
                status: url.startsWith('/api/plugins/ovn-recon/api/v1') ? 502 : 404,
            })) as unknown as typeof fetch;
            const states: CollectorState[] = [];

            await render(<Probe onState={(state) => states.push(state)} />);
            await settle();

            const last = states[states.length - 1];
            expect(last.status).toBeNull();
            expect(last.failure?.summary).toBe('Collector is not answering (HTTP 502)');
            expect(last.failure?.attempts).toHaveLength(4);
            expect(last.error).toContain('Collector request failed');
        });

        it('drops the status it painted once the collector refuses the user (ovn-recon-49x)', async () => {
            const payload = collectorStatus();
            global.fetch = jest.fn().mockResolvedValue({ ok: true, json: async () => payload }) as unknown as typeof fetch;
            await render(<Probe onState={() => undefined} />);
            await settle();
            act(() => root.unmount());
            root = createRoot(container);

            global.fetch = jest.fn().mockResolvedValue({
                ok: false, status: 403, text: async () => 'ovn-recon collector: permission to get nodes in the cluster is required',
            }) as unknown as typeof fetch;
            const states: CollectorState[] = [];
            await render(<Probe onState={(state) => states.push(state)} />);
            await settle();

            expect(states[0].status).toBe(payload);
            const last = states[states.length - 1];
            expect(last.status).toBeNull();
            expect(last.failure).toMatchObject({ denied: true, status: 403 });
        });

        it('paints the status this tab last received before asking again (ovn-recon-nt4.4)', async () => {
            const payload = collectorStatus();
            global.fetch = jest.fn().mockResolvedValue({ ok: true, json: async () => payload }) as unknown as typeof fetch;
            await render(<Probe onState={() => undefined} />);
            await settle();
            act(() => root.unmount());
            root = createRoot(container);

            global.fetch = jest.fn(() => new Promise(() => undefined)) as unknown as typeof fetch;
            const states: CollectorState[] = [];
            await render(<Probe onState={(state) => states.push(state)} />);

            expect(states[0].status).toBe(payload);
            expect(states[states.length - 1]).toMatchObject({ status: payload, loading: true });
        });
    });
});
