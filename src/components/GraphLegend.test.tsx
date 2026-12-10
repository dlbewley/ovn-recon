import fs from 'fs';
import path from 'path';
import * as React from 'react';
import { createRoot, Root } from 'react-dom/client';
import { act } from 'react';

import { buildGraphContext } from '../topology/context';
import { BGP_BADGE_LEGEND, bgpHealthsOfTone, NODE_TYPES } from '../topology/descriptors';
import { EDGE_KIND_STYLES, PROVENANCE_STYLES } from '../topology/edgeStyles';
import { BADGE_TONE_COLOR, STATUS_STYLE } from '../topology/palette';
import { ClusterUserDefinedNetwork, LogicalDatabase, LogicalTopologySnapshot, NodeNetworkState } from '../types';
import { LegendButton, LogicalLegend, PhysicalLegend } from './GraphLegend';
import { buildLadderModel } from './logicalLadderModel';
import { LADDER_EDGE_STYLES, ROLE_DESCRIPTIONS } from './LogicalLadderView';
import { buildTopologyEdges } from './nodeVisualizationModel';

import cnv1 from '../../collector/fixtures/snapshots/cnv-1.json';

/**
 * The legends are generated from the registries the canvas draws from
 * (ovn-recon-nt4.2). These hold them to it: every registered kind has its row, and
 * every kind the models actually produce from real captures is registered.
 */
const fixture = <T,>(...segments: string[]): T =>
    JSON.parse(fs.readFileSync(path.join(process.cwd(), 'test', 'fixtures', ...segments), 'utf-8')) as T;

const ALL_LANES = { showHiddenColumns: true, showNads: true, showLldp: true };

describe('graph legends', () => {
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

    const entries = () => Array.from(container.querySelectorAll('[data-legend-entry]'))
        .map((element) => element.getAttribute('data-legend-entry'));

    describe('physical', () => {
        beforeEach(() => act(() => root.render(<PhysicalLegend />)));

        it('has a row for every node kind in the descriptor table, with its accent and icon', () => {
            NODE_TYPES.forEach((descriptor) => {
                const row = container.querySelector(`[data-legend-entry="node:${descriptor.type}"]`);
                expect(row).not.toBeNull();
                expect(row!.textContent).toContain(descriptor.legend.label);
                expect(row!.querySelector('svg')).not.toBeNull();
                expect(row!.querySelector('[data-swatch-accent]')?.getAttribute('data-swatch-accent')).toBe(descriptor.color);
            });
        });

        it('gives each node kind\'s swatch its accent stripe on the left (ovn-recon-nt4.14)', () => {
            const swatch = container.querySelector<HTMLElement>(`[data-legend-entry="node:${NODE_TYPES[0].type}"] [data-swatch-accent]`)!;
            expect(swatch.style.borderLeftWidth).toBe('4px');
            expect(swatch.style.borderLeftStyle).toBe('solid');
            expect(swatch.style.borderTopWidth).toBe('1px');
        });

        it('has a row for every edge kind, every provenance and every state', () => {
            const expected = [
                ...Object.keys(EDGE_KIND_STYLES).map((kind) => `edge:${kind}`),
                ...Object.keys(PROVENANCE_STYLES).map((provenance) => `provenance:${provenance}`),
                ...Object.keys(STATUS_STYLE).map((status) => `status:${status}`),
                'findings-badge',
                'bgp-badge',
                'bgp-badge:success',
                'bgp-badge:warning',
                'bgp-badge:neutral',
            ];
            expect(entries()).toEqual(expect.arrayContaining(expected));
        });

        it('draws each edge kind with the dash the canvas uses', () => {
            Object.entries(EDGE_KIND_STYLES).forEach(([kind, style]) => {
                const line = container.querySelector(`[data-legend-entry="edge:${kind}"] line`)!;
                expect(line.getAttribute('stroke-dasharray')).toBe(style.dashArray ?? null);
            });
        });

        it('shows the inferred chip and the real findings badge', () => {
            const inferred = container.querySelector('[data-legend-entry="provenance:inferred"]')!;
            expect(inferred.querySelector('.pf-v6-c-label')?.textContent).toBe('inferred');
            const badge = container.querySelector('[data-legend-entry="findings-badge"] [data-testid="findings-badge"]');
            expect(badge?.getAttribute('aria-label')).toBe('1 warning, 1 info finding');
        });

        it('has a row per BGP badge colour, drawn in it and covering every health (ovn-recon-az0.6)', () => {
            expect(BGP_BADGE_LEGEND.map((row) => row.tone).sort()).toEqual(Object.keys(BADGE_TONE_COLOR).sort());
            BGP_BADGE_LEGEND.forEach(({ tone, covers, label }) => {
                // The legend's claim about a tone is the set of healths the badge draws it for.
                expect([...covers].sort()).toEqual(bgpHealthsOfTone(tone).sort());
                const row = container.querySelector(`[data-legend-entry="bgp-badge:${tone}"]`)!;
                expect(row.querySelector('strong')?.textContent).toBe(label);
                expect(row.querySelector('circle')?.getAttribute('fill')).toBe(BADGE_TONE_COLOR[tone]);
            });
            // Grey must not read as a failure.
            expect(container.querySelector('[data-legend-entry="bgp-badge:neutral"]')?.textContent).toContain('not a session down');
        });

        it('lists the OVS bond in the bridges\' purple, apart from the kernel bond (ovn-recon-1tw.2)', () => {
            const row = container.querySelector('[data-legend-entry="node:ovs-bond"]')!;
            expect(row.textContent).toBe('OVS bondA port of an OVS bridge that aggregates NICs. No kernel device.');
            const accent = (type: string) => container
                .querySelector(`[data-legend-entry="node:${type}"] [data-swatch-accent]`)?.getAttribute('data-swatch-accent');
            expect(accent('ovs-bond')).toBe(accent('bridge'));
            expect(accent('ovs-bond')).not.toBe(accent('bond'));
        });

        it('covers every edge kind the model draws from the captured nodes', () => {
            const drawn = new Set<string>();
            ['primary-cudn-vrf', 'bonded-lldp', 'evpn-vxlan', 'sriov', 'kernel-routes', 'ovs-bond-slb'].forEach((name) => {
                const cudnFile = path.join(process.cwd(), 'test', 'fixtures', 'cudn', `${name}.json`);
                const ctx = buildGraphContext({
                    nns: fixture<NodeNetworkState>('nns', `${name}.json`),
                    cudns: fs.existsSync(cudnFile) ? fixture<ClusterUserDefinedNetwork[]>('cudn', `${name}.json`) : []
                });
                buildTopologyEdges(ctx, ALL_LANES).edges.forEach((edge) => {
                    drawn.add(`edge:${edge.kind}`);
                    drawn.add(`provenance:${edge.provenance}`);
                });
            });
            expect(drawn.size).toBeGreaterThan(4);
            expect(entries()).toEqual(expect.arrayContaining(Array.from(drawn)));
        });
    });

    describe('logical', () => {
        beforeEach(() => act(() => root.render(<LogicalLegend />)));

        it('has a row for every construct role and ladder edge kind', () => {
            const expected = [
                ...Object.keys(ROLE_DESCRIPTIONS).map((role) => `role:${role}`),
                ...Object.keys(LADDER_EDGE_STYLES).map((kind) => `ladder-edge:${kind}`),
                'band:default',
                'band:others',
            ];
            expect(entries()).toEqual(expect.arrayContaining(expected));
        });

        it('covers every role and edge kind in a captured zone', () => {
            const model = buildLadderModel((cnv1 as unknown as LogicalTopologySnapshot).database as LogicalDatabase);
            const drawn = new Set<string>([
                ...model.constructs.map((construct) => `role:${construct.role}`),
                ...model.edges.map((edge) => `ladder-edge:${edge.kind}`),
            ]);
            expect(entries()).toEqual(expect.arrayContaining(Array.from(drawn)));
        });

        it('draws every construct swatch with all four sides (ovn-recon-nt4.14)', () => {
            const swatches = Array.from(container.querySelectorAll<HTMLElement>('[data-legend-entry^="role:"] [data-swatch-accent]'));
            expect(swatches.length).toBe(Object.keys(ROLE_DESCRIPTIONS).length);
            swatches.forEach((swatch) => {
                ['Left', 'Right', 'Top', 'Bottom'].forEach((side) => {
                    const style = swatch.style as unknown as Record<string, string>;
                    expect(style[`border${side}Style`]).toBe('solid');
                    expect(style[`border${side}Width`]).toBe('1.5px');
                });
            });
        });

        it('draws router peering dashed, as the ladder does', () => {
            const line = container.querySelector('[data-legend-entry="ladder-edge:router-peer"] line')!;
            expect(line.getAttribute('stroke-dasharray')).toBe(LADDER_EDGE_STYLES['router-peer'].dashArray);
        });
    });

    it('opens from the toolbar button and closes again', () => {
        act(() => root.render(<LegendButton><PhysicalLegend /></LegendButton>));
        expect(document.querySelector('[data-testid="physical-legend"]')).toBeNull();
        const button = Array.from(container.querySelectorAll('button')).find((b) => b.textContent === 'Legend')!;
        act(() => { button.click(); });
        expect(document.querySelector('[data-testid="physical-legend"]')).not.toBeNull();
        act(() => { button.click(); });
    });
});
