import * as React from 'react';
import { createRoot, Root } from 'react-dom/client';
import { act } from 'react';

import { ADVERTISED_VRF, bgpNodeInput, BgpNodeOptions, PLAIN_VRF } from './bgpTesting';
import NodeVisualization from './NodeVisualization';
import { TestRouter } from './testRouter';

/**
 * BGP in the physical view (ovn-recon-az0.2), rendered from the capture in
 * test/fixtures/frr/: the advertised VRF wears a badge and its drawer has a BGP
 * section; the VRF nothing advertises has neither.
 */

jest.mock('@openshift-console/dynamic-plugin-sdk', () => ({
    useK8sWatchResource: () => [[], true, undefined]
}));

describe('NodeVisualization BGP', () => {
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

    const render = (options: BgpNodeOptions = {}, select?: string) => {
        const entry = `/ovn-recon/node-network-state/worker-1${select ? `?select=vrf:${select}` : ''}`;
        act(() => {
            root.render(
                <TestRouter initialEntry={entry}>
                    <NodeVisualization {...bgpNodeInput(options)} />
                </TestRouter>
            );
        });
    };

    const node = (name: string) => Array.from(container.querySelectorAll<SVGGElement>('g[role="button"]'))
        .find((g) => g.getAttribute('aria-label')?.startsWith(`${name} `));
    const badgeOf = (name: string) => node(name)?.querySelector('[data-testid="node-badge"]') ?? null;
    const bgpSection = () => container.querySelector('section[aria-label="BGP"]');
    const row = (label: string) => Array.from(bgpSection()?.querySelectorAll('dt') ?? [])
        .find((term) => term.textContent?.trim().startsWith(label))?.parentElement;

    describe('the badge', () => {
        it('is on the advertised VRF, green while its session is Established, and not on the other', () => {
            render();
            expect(node(ADVERTISED_VRF)).toBeDefined();
            expect(node(PLAIN_VRF)).toBeDefined();
            expect(badgeOf(ADVERTISED_VRF)?.getAttribute('data-tone')).toBe('success');
            expect(badgeOf(ADVERTISED_VRF)?.textContent).toContain('BGP');
            expect(node(ADVERTISED_VRF)?.getAttribute('aria-label'))
                .toContain('Advertised over BGP; every session is Established');
            expect(badgeOf(PLAIN_VRF)).toBeNull();
            expect(container.querySelectorAll('[data-testid="node-badge"]')).toHaveLength(1);
        });

        it('warns when the session is not Established, and the VRF carries the finding', () => {
            render({ bgpStatus: 'Connect' });
            expect(badgeOf(ADVERTISED_VRF)?.getAttribute('data-tone')).toBe('warning');
            expect(node(ADVERTISED_VRF)?.getAttribute('aria-label')).toMatch(/a session is not Established, 1 warning$/);
            expect(node(ADVERTISED_VRF)?.querySelector('[data-testid="findings-badge"]')).not.toBeNull();
        });

        it('falls back to "selected by a RouteAdvertisements" when the watches are forbidden', () => {
            render({ bgpStatus: 'Connect', frrConfigurations: 'forbidden', bgpSessionStates: 'forbidden' });
            expect(badgeOf(ADVERTISED_VRF)?.getAttribute('data-tone')).toBe('neutral');
            expect(node(ADVERTISED_VRF)?.getAttribute('aria-label'))
                .toContain('Selected by a RouteAdvertisements; BGP session state is not visible');
            // What cannot be seen is never a finding.
            expect(container.querySelector('[data-testid="findings-badge"]')).toBeNull();
            expect(badgeOf(PLAIN_VRF)).toBeNull();
        });
    });

    describe('the drawer', () => {
        it('has a BGP section on the advertised VRF, with links to what it was read from', () => {
            render({}, ADVERTISED_VRF);
            expect(bgpSection()).not.toBeNull();
            expect(bgpSection()!.querySelector('h4')?.textContent).toBe('BGP');
            expect(row('Local ASN')?.textContent).toContain('65002');
            expect(row('Prefixes Advertised')?.textContent).toContain('10.65.0.0/24');
            expect(row('Peers')?.textContent).toContain('192.0.2.1 (AS 65001): Established');
            expect(row('Peers')?.textContent).not.toContain('BFD');
            expect(row('Session VRF')?.textContent).toContain('runs in the default VRF');

            const hrefs = Array.from(bgpSection()!.querySelectorAll('a')).map((a) => a.getAttribute('href'));
            expect(hrefs).toEqual(expect.arrayContaining([
                '/k8s/cluster/k8s.ovn.org~v1~RouteAdvertisements/default',
                '/k8s/ns/openshift-frr-k8s/frrk8s.metallb.io~v1beta1~FRRConfiguration/edge-router',
                '/k8s/ns/openshift-frr-k8s/frrk8s.metallb.io~v1beta1~FRRConfiguration/ovnk-generated-7hmsh',
                // The node's frr-k8s pod, on its Terminal tab.
                '/k8s/ns/openshift-frr-k8s/core~v1~Pod/frr-k8s-aaaaa/terminal',
            ]));
        });

        it('has none on the VRF nothing advertises', () => {
            render({}, PLAIN_VRF);
            expect(container.querySelector('[aria-label="Facts"]')).not.toBeNull();
            expect(bgpSection()).toBeNull();
        });

        it('says session state is not visible when the watches are forbidden', () => {
            render({ frrConfigurations: 'forbidden', bgpSessionStates: 'forbidden' }, ADVERTISED_VRF);
            expect(row('Session State')?.textContent).toContain('Not visible. You may not read FRRConfiguration');
            expect(row('Route Advertisements')?.textContent).toContain('default');
            expect(row('Peers')).toBeUndefined();
        });

        it('notes which routes the VRF\'s table cannot list', () => {
            render({}, ADVERTISED_VRF);
            expect(container.textContent).toContain(
                'Routes installed by a routing daemon (BGP, for one) and the connected routes the kernel adds');
        });
    });
});
