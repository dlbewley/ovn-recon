import fs from 'fs';
import path from 'path';
import * as React from 'react';
import { act } from 'react';
import { createRoot, Root } from 'react-dom/client';
import { MemoryRouter, Route, Routes } from 'react-router';

import { BASE_PATH, clusterNetworkConfigPath, overviewPath } from '../routes';
import OvnReconApp from './OvnReconApp';

/**
 * The Cluster scope's Network config tab and summary strip, drawn by the shell from
 * its own watches (ovn-recon-n7r.1): the cluster network configuration read with the
 * user's permissions, each source failing on its own.
 */

const fixture: Record<string, unknown> = JSON.parse(
    fs.readFileSync(path.join(process.cwd(), 'test', 'fixtures', 'network-config', 'default.json'), 'utf-8'),
);

interface MockWatched {
    groupVersionKind: { group?: string; kind: string };
    name?: string;
    namespace?: string;
    isList?: boolean;
}

// [data, loaded, error] by `group/kind/name`; anything else loads as empty.
const mockObjects: Record<string, [unknown, boolean, unknown]> = {};
const mockRequests: MockWatched[] = [];
// The user may read the named objects but list nothing, as with a role on these objects alone.
let mockListsForbidden = false;

jest.mock('@openshift-console/dynamic-plugin-sdk', () => ({
    DocumentTitle: ({ children }: { children: React.ReactNode }) => <span data-testid="document-title">{children}</span>,
    useK8sWatchResource: (resource: MockWatched) => {
        mockRequests.push(resource);
        if (resource.isList) return mockListsForbidden ? [[], true, { code: 403, message: 'forbidden' }] : [[], true, undefined];
        const { group = 'core', kind } = resource.groupVersionKind;
        return mockObjects[`${group}/${kind}/${resource.name}`] ?? [undefined, true, { code: 404, message: 'not found' }];
    },
}));

jest.mock('./useOvnCollectorFeatureGate', () => ({
    useOvnCollectorFeatureGate: () => ({ enabled: false, loaded: true, loadError: null, collectorDeployment: undefined }),
}));

const KEYS = {
    operatorNetwork: 'operator.openshift.io/Network/cluster',
    configNetwork: 'config.openshift.io/Network/cluster',
    clusterOperator: 'config.openshift.io/ClusterOperator/network',
    featureGate: 'config.openshift.io/FeatureGate/cluster',
    infrastructure: 'config.openshift.io/Infrastructure/cluster',
};

describe('the Network config tab, drawn by the shell', () => {
    let container: HTMLDivElement;
    let root: Root;

    beforeEach(() => {
        container = document.createElement('div');
        document.body.appendChild(container);
        root = createRoot(container);
        Object.keys(mockObjects).forEach((key) => delete mockObjects[key]);
        mockRequests.length = 0;
        mockListsForbidden = false;
        Object.entries(KEYS).forEach(([id, key]) => { mockObjects[key] = [fixture[id], true, undefined]; });
        global.fetch = jest.fn().mockRejectedValue(new Error('no collector in this test')) as unknown as typeof fetch;
    });

    afterEach(() => {
        act(() => root.unmount());
        container.remove();
        jest.restoreAllMocks();
    });

    const render = async (initialEntry: string) => {
        await act(async () => {
            root.render(
                <MemoryRouter initialEntries={[initialEntry]}>
                    <Routes>
                        <Route path={`${BASE_PATH}/*`} element={<OvnReconApp />} />
                    </Routes>
                </MemoryRouter>,
            );
        });
        await act(async () => { await new Promise((resolve) => setTimeout(resolve, 0)); });
    };

    const byTestId = (id: string): HTMLElement | null => container.querySelector(`[data-testid="${id}"]`);
    const row = (id: string) => byTestId(`network-config-row-${id}`);
    const text = (element: Element | null | undefined): string => element?.textContent ?? '';

    it('offers the tab on every cluster view, with the configuration in one line above', async () => {
        await render(overviewPath());
        const tab = byTestId('cluster-tab-config');
        expect(text(tab)).toBe('Network config');
        expect(tab?.querySelector('a')?.getAttribute('href') ?? tab?.getAttribute('href')).toBe(clusterNetworkConfigPath());
        const chips = [...byTestId('cluster-network-summary')!.querySelectorAll('a')];
        expect(chips.map(text)).toEqual([
            'Network type: OVNKubernetes', 'Gateway mode: Shared', 'Transport: Geneve', 'MTU: 1400', 'IPsec: Disabled', 'Routing: None',
        ]);
        // Each chip opens its own setting, and the setting is there to be opened.
        expect(chips.map((chip) => chip.getAttribute('href'))).toEqual([
            'network-type', 'routing-via-host', 'transport', 'cluster-mtu', 'ipsec-mode', 'route-advertisements',
        ].map((id) => clusterNetworkConfigPath(id)));
        await act(async () => { chips[1].dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true })); });
        expect(row('routing-via-host')!.getAttribute('aria-current')).toBe('true');
        chips.forEach((chip) => expect(document.getElementById(chip.getAttribute('href')!.split('#')[1])).not.toBeNull());
    });

    it('draws the grouped settings, each set or left to its default, with its source', async () => {
        await render(clusterNetworkConfigPath());
        expect(text(byTestId('document-title'))).toBe('OVN Recon - Network config');
        expect([...container.querySelectorAll('[data-testid^="network-config-section-"]')].map((section) => section.getAttribute('data-testid'))).toEqual([
            'addressing', 'overlay', 'gateway', 'routing', 'security', 'multi-network', 'other', 'cluster-config', 'operator', 'feature-gates',
        ].map((id) => `network-config-section-${id}`));

        const advertisements = row('route-advertisements')!;
        expect(text(advertisements.querySelector('[data-testid="network-config-value"]'))).toBe('Disabled');
        expect(text(advertisements.querySelector('[data-testid="network-config-origin"]'))).toBe('Default');
        expect(text(advertisements)).toContain('spec.defaultNetwork.ovnKubernetesConfig.routeAdvertisements');

        expect(text(row('network-type')!.querySelector('[data-testid="network-config-origin"]'))).toBe('Set');
        expect(text(row('transport')!.querySelector('[data-testid="network-config-immutable"]'))).toBe('Immutable');
        expect(row('ip-forwarding')!.querySelector('[data-testid="network-config-immutable"]')).toBeNull();
        expect(byTestId('network-config-missing')).toBeNull();
    });

    it('draws the capability checklist first, each prerequisite met or not with what was read', async () => {
        await render(clusterNetworkConfigPath());
        const panel = byTestId('network-config')!;
        const cards = [...panel.querySelectorAll('[data-testid="network-config-capabilities"], [data-testid^="network-config-section-"]')];
        expect(cards[0].getAttribute('data-testid')).toBe('network-config-capabilities');
        expect([...panel.querySelectorAll('tbody[data-testid^="network-config-capability-"]')]
            .map((element) => element.getAttribute('data-testid')!.replace('network-config-capability-', ''))).toEqual([
            'route-advertisements', 'evpn', 'no-overlay', 'uplink-optional', 'multi-network-policy', 'ipsec', 'hybrid-overlay',
        ]);

        const evpn = byTestId('network-config-capability-evpn')!;
        expect(evpn.getAttribute('data-status')).toBe('not-ready');
        expect(text(evpn.querySelector('[data-testid="network-config-capability-status"]'))).toBe('2 of 6 prerequisites met');
        const forwarding = evpn.querySelector('[data-testid="network-config-prerequisite-ip-forwarding-global"]')!;
        expect(forwarding.getAttribute('data-state')).toBe('unmet');
        expect(text(forwarding)).toContain('Not met');
        expect(text(forwarding)).toContain('Restricted');
        expect(text(forwarding)).toContain('spec.defaultNetwork.ovnKubernetesConfig.gatewayConfig.ipForwarding');
        // What is missing is said without opening the row; what is met is not.
        const missing = text(evpn.querySelector('[data-testid="network-config-capability-missing"]'));
        expect(missing).toContain('IP forwarding is Global (now: Restricted)');
        expect(missing).not.toContain('bare metal');
        expect(evpn.querySelector('[data-testid="network-config-prerequisite-platform-bare-metal"]')!.getAttribute('data-state')).toBe('met');
        expect(text(byTestId('network-config-capability-no-overlay'))).toContain('Feature gate NoOverlayMode is enabled');
        // Lists load as empty here: no RouteAdvertisements, and VTEPs listed with none.
        expect(text(byTestId('network-config-capability-route-advertisements'))).toContain('No RouteAdvertisements resources exist');
        expect(text(evpn)).toContain('No VTEP resources exist');
    });

    it('does not say that none exist of what the user may not list', async () => {
        mockListsForbidden = true;
        await render(clusterNetworkConfigPath());
        const tab = text(byTestId('network-config'));
        expect(tab).toContain('RouteAdvertisements could not be listed');
        expect(tab).toContain('VTEPs could not be listed');
        expect(tab).toContain('whether one does is not known');
        expect(tab).not.toContain('No RouteAdvertisements resources exist');
        expect(tab).not.toContain('none exists yet');
        expect(tab).not.toContain('No network ID is in use');
        expect(tab).not.toContain('No node reports its subnet');
        expect(text(row('mtu') ?? row('cluster-mtu'))).toContain('1400');
    });

    it('links each section to its API reference and each source to its console page', async () => {
        await render(clusterNetworkConfigPath());
        expect(byTestId('network-config-section-gateway')!.querySelector('a')?.getAttribute('href'))
            .toBe('/api-resource/cluster/operator.openshift.io~v1~Network/');
        expect(byTestId('network-config-source-operatorNetwork')!.querySelector('a')?.getAttribute('href'))
            .toBe('/k8s/cluster/operator.openshift.io~v1~Network/cluster');
        expect(byTestId('network-config-source-clusterOperator')!.querySelector('a')?.getAttribute('href'))
            .toBe('/k8s/cluster/config.openshift.io~v1~ClusterOperator/network');
        // An optional ConfigMap that is not there is ordinary, and not a link.
        const overrides = byTestId('network-config-source-configMap:overrides')!;
        expect(text(overrides)).toContain('Not present');
        expect(overrides.querySelector('a')).toBeNull();
    });

    it('shows the operator conditions, a degraded one first', async () => {
        const operator = JSON.parse(JSON.stringify(fixture.clusterOperator));
        operator.status.conditions[0] = { type: 'Degraded', status: 'True', reason: 'RolloutHung', message: 'DaemonSet is not making progress' };
        mockObjects[KEYS.clusterOperator] = [operator, true, undefined];
        await render(clusterNetworkConfigPath());
        const rows = [...byTestId('network-config-conditions')!.querySelectorAll('tbody tr')];
        expect(rows).toHaveLength(10);
        expect(rows[0].getAttribute('data-severity')).toBe('danger');
        const toggle = byTestId('network-config-conditions')!.querySelector('button')!;
        expect(text(toggle)).toBe('1 of 10 conditions need attention');
        expect(toggle.getAttribute('aria-expanded')).toBe('true');
        const order = [...byTestId('network-config')!.querySelectorAll('[data-testid]')].map((element) => element.getAttribute('data-testid'));
        expect(order.indexOf('network-config-conditions')).toBeLessThan(order.indexOf('network-config-capabilities'));
        expect(text(rows[0])).toContain('RolloutHung');
    });

    it('folds healthy conditions and the sources away at the end', async () => {
        await render(clusterNetworkConfigPath());
        const toggleOf = (id: string) => byTestId(id)!.querySelector('button')!;
        expect(text(toggleOf('network-config-conditions'))).toBe('All 10 conditions are as expected');
        expect(toggleOf('network-config-conditions').getAttribute('aria-expanded')).toBe('false');
        expect(text(toggleOf('network-config-sources'))).toBe('5 read, 4 not present');
        const order = [...byTestId('network-config')!.querySelectorAll('[data-testid]')].map((element) => element.getAttribute('data-testid'));
        expect(order.indexOf('network-config-conditions')).toBeGreaterThan(order.indexOf('network-config-settings'));
    });

    it('names a source the user may not read and still draws the rest', async () => {
        mockObjects[KEYS.operatorNetwork] = [undefined, false, { code: 403, message: 'networks.operator.openshift.io "cluster" is forbidden' }];
        await render(clusterNetworkConfigPath());
        expect(text(byTestId('network-config-missing'))).toContain('Network operator configuration (Network cluster): not visible to you');
        expect(byTestId('network-config-section-gateway')).toBeNull();
        expect(byTestId('network-config-section-cluster-config')).not.toBeNull();
        expect(byTestId('network-config-source-operatorNetwork')!.getAttribute('data-status')).toBe('forbidden');
        expect(container.querySelector('[aria-label="Loading the cluster network configuration"]')).toBeNull();
    });

    it('lists the fields the operator has not applied, beside what it last applied (ovn-recon-n7r.5)', async () => {
        const spec = JSON.parse(JSON.stringify((fixture.operatorNetwork as { spec: Record<string, unknown> }).spec));
        mockObjects['core/ConfigMap/applied-cluster'] = [{ data: { applied: JSON.stringify(spec) } }, true, undefined];
        await render(clusterNetworkConfigPath());
        expect(byTestId('network-config-applied')).toBeNull();
        expect(text(row('applied-configuration'))).toContain('Matches the spec');

        act(() => root.unmount());
        root = createRoot(container);
        spec.serviceNetwork = ['172.31.0.0/16'];
        mockObjects['core/ConfigMap/applied-cluster'] = [{ data: { applied: JSON.stringify(spec) } }, true, undefined];
        await render(clusterNetworkConfigPath());
        expect(byTestId('network-config-notice-applied-differs')).not.toBeNull();
        const differences = [...container.querySelectorAll('[data-testid="network-config-applied-difference"]')];
        expect(differences.map((difference) => [...difference.querySelectorAll('td')].map(text))).toEqual([
            ['spec.serviceNetwork[0]', '172.30.0.0/16', '172.31.0.0/16'],
        ]);
    });

    it('waits with a spinner only until a source answers', async () => {
        Object.values(KEYS).forEach((key) => { mockObjects[key] = [undefined, false, undefined]; });
        ['applied-cluster', 'mtu', 'ovn-kubernetes-config-overrides', 'gateway-mode-config'].forEach((name) => {
            mockObjects[`core/ConfigMap/${name}`] = [undefined, false, undefined];
        });
        await render(clusterNetworkConfigPath());
        expect(container.querySelector('[aria-label="Loading the cluster network configuration"]')).not.toBeNull();
        expect(byTestId('cluster-network-summary')).toBeNull();
    });

    it('reads each object by name with a watch of its own, the ConfigMaps in the operator namespace', async () => {
        await render(clusterNetworkConfigPath());
        const single = mockRequests.filter((request) => !request.isList && request.name);
        const keys = new Set(single.map((request) => `${request.groupVersionKind.group ?? 'core'}/${request.groupVersionKind.kind}/${request.namespace ?? ''}/${request.name}`));
        expect(keys).toEqual(new Set([
            'operator.openshift.io/Network//cluster',
            'config.openshift.io/Network//cluster',
            'config.openshift.io/ClusterOperator//network',
            'config.openshift.io/FeatureGate//cluster',
            'config.openshift.io/Infrastructure//cluster',
            'core/ConfigMap/openshift-network-operator/applied-cluster',
            'core/ConfigMap/openshift-network-operator/mtu',
            'core/ConfigMap/openshift-network-operator/ovn-kubernetes-config-overrides',
            'core/ConfigMap/openshift-network-operator/gateway-mode-config',
        ]));
    });
});
