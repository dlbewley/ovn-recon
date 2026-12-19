import fs from 'fs';
import path from 'path';
import * as React from 'react';
import { act } from 'react';
import { createRoot, Root } from 'react-dom/client';
import { MemoryRouter } from 'react-router';

import { operatorNetworkRef } from '../insights/cno';
import type { Finding } from '../insights/types';
import { clusterNetworkConfigPath, networkConfigAnchor } from '../routes';
import { buildCnoConfigModel, CnoConfigInputs, CnoConfigModel, NO_CNO_CONFIG_INPUTS, Source } from './cnoConfigModel';
import NetworkConfigPanel from './NetworkConfigPanel';

/**
 * The Network config tab against a sanitised capture of a real OpenShift 5.0.3 cluster
 * (ovn-recon-n7r.6): what it changed from the defaults, the filters, the link to one
 * setting, and the findings about the configuration.
 */

const capture = JSON.parse(
    fs.readFileSync(path.join(process.cwd(), 'test', 'fixtures', 'network-config', 'ocp-5.0-capture.json'), 'utf-8'),
);
const ok = <T,>(data: T): Source<T> => ({ status: 'ok', data });
const ABSENT: Source<never> = { status: 'absent' };

const modelOf = (extra: Partial<CnoConfigInputs> = {}): CnoConfigModel => buildCnoConfigModel({
    ...NO_CNO_CONFIG_INPUTS,
    operatorNetwork: ok(capture.operatorNetwork),
    configNetwork: ok(capture.configNetwork),
    clusterOperator: ok(capture.clusterOperator),
    featureGate: ok(capture.featureGate),
    infrastructure: ok(capture.infrastructure),
    configMaps: { appliedCluster: ok(capture.configMaps.appliedCluster), mtu: ok(capture.configMaps.mtu), overrides: ABSENT, gatewayMode: ABSENT },
    routeAdvertisements: capture.routeAdvertisements,
    vteps: [],
    ...extra,
}, Date.parse('2026-02-01T00:00:00Z'));

const CHANGED = ['routing-via-host', 'ip-forwarding', 'routing-providers', 'route-advertisements', 'use-multi-network-policy'];

describe('the Network config tab on a captured 5.0 cluster', () => {
    let container: HTMLDivElement;
    let root: Root;

    beforeEach(() => {
        container = document.createElement('div');
        document.body.appendChild(container);
        root = createRoot(container);
    });

    afterEach(() => {
        act(() => root.unmount());
        container.remove();
    });

    const render = (entry = clusterNetworkConfigPath(), model = modelOf(), findings: Finding[] = []) => act(() => root.render(
        <MemoryRouter initialEntries={[entry]}>
            <NetworkConfigPanel model={model} findings={findings} />
        </MemoryRouter>,
    ));
    const byId = (id: string) => container.querySelector<HTMLElement>(`[data-testid="${id}"]`);
    const rowIds = () => [...container.querySelectorAll('[data-testid^="network-config-row-"]')]
        .map((row) => row.getAttribute('data-testid')!.replace('network-config-row-', ''));
    const type = (value: string) => {
        const input = container.querySelector<HTMLInputElement>('input[aria-label="Filter settings"]')!;
        act(() => {
            Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, value);
            input.dispatchEvent(new Event('input', { bubbles: true }));
        });
    };
    const changedOnly = () => act(() => container.querySelector<HTMLInputElement>('#network-config-changed-only')!.click());

    it('reads the release: EVPN ready with its gate, and no uplink mode to be had', () => {
        const capabilities = Object.fromEntries(modelOf().capabilities.map((capability) => [capability.id, capability]));
        expect(capabilities.evpn).toMatchObject({ status: 'ready' });
        expect(capabilities.evpn.prerequisites[0]).toMatchObject({ id: 'gate-EVPN', state: 'met', actual: 'Enabled' });
        expect(capabilities['uplink-optional'].statusText).toBe('Not offered by this release');
        expect(capabilities['route-advertisements'].notes).toEqual([
            '2 RouteAdvertisements resources, 1 accepted',
            'RouteAdvertisements example-2 is not accepted: configuration pending: no networks selected',
        ]);
        expect(modelOf().applied.status).toBe('match');
    });

    it('narrows to what differs from the platform default, not what the operator wrote back', () => {
        render();
        expect(rowIds()).toContain('geneve-port');
        changedOnly();
        expect(rowIds()).toEqual(CHANGED);
        expect(byId('network-config-count')?.textContent).toMatch(/^5 of \d+ settings$/);
        expect(byId('network-config-row-ip-forwarding')?.textContent).toContain('Changed');
    });

    it('filters by every word, in the name, value or path', () => {
        render();
        type('gatewayconfig global');
        expect(rowIds()).toEqual(['ip-forwarding']);
        type('no such setting');
        expect(rowIds()).toEqual([]);
        expect(byId('network-config-no-settings')?.textContent).toBe('No setting matches.');
    });

    it('opens on the setting its URL names, scrolled to and marked', () => {
        const scrolled: string[] = [];
        Element.prototype.scrollIntoView = function scroll(this: Element) { scrolled.push(this.id); };
        try {
            render(clusterNetworkConfigPath('transport'));
            expect(scrolled).toEqual([networkConfigAnchor('transport')]);
            expect(byId('network-config-row-transport')?.getAttribute('aria-current')).toBe('true');
            type('transport');
            expect(scrolled).toHaveLength(1);
        } finally {
            delete (Element.prototype as Partial<Element>).scrollIntoView;
        }
    });

    it('says what it takes to see it when nothing may be read', () => {
        const forbidden: Source<never> = { status: 'forbidden', message: 'forbidden' };
        render(undefined, modelOf({
            operatorNetwork: forbidden, configNetwork: forbidden, clusterOperator: forbidden, featureGate: forbidden, infrastructure: forbidden,
            configMaps: { appliedCluster: forbidden, mtu: forbidden, overrides: forbidden, gatewayMode: forbidden },
            routeAdvertisements: [],
        }));
        const alert = byId('network-config-missing')!.textContent;
        expect(alert).toContain('The cluster network configuration could not be read');
        expect(alert).toContain('read access to networks.operator.openshift.io');
        expect(alert).not.toContain('The rest is shown below');
        expect(byId('network-config-settings')).toBeNull();
    });

    it('draws the findings about the configuration, in place of the notice that says the same', () => {
        const operatorNetwork = JSON.parse(JSON.stringify(capture.operatorNetwork));
        operatorNetwork.spec.unsupportedConfigOverrides = { a: 1 };
        const model = modelOf({ operatorNetwork: ok(operatorNetwork) });
        render(undefined, model);
        expect(byId('network-config-notice-unsupported-overrides')).not.toBeNull();
        expect(byId('network-config-findings')).toBeNull();

        const finding = (ruleId: string, ref: typeof operatorNetworkRef): Finding => ({
            key: ruleId, ruleId, severity: 'warning', subject: { kind: 'k8s', ref }, scope: {}, summary: `${ruleId} fired`,
            evidence: [], remedy: { text: 'Fix it.', target: ref },
        } as Finding);
        render(undefined, model, [
            finding('cno-unsupported-overrides', operatorNetworkRef),
            finding('network-not-created', { group: 'k8s.ovn.org', version: 'v1', kind: 'ClusterUserDefinedNetwork', name: 'blue' }),
        ]);
        expect(byId('network-config-notice-unsupported-overrides')).toBeNull();
        expect(byId('network-config-findings')?.textContent).toContain('cno-unsupported-overrides fired');
        expect(byId('network-config-findings')?.textContent).not.toContain('network-not-created');
    });
});
