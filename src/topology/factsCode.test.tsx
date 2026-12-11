import * as React from 'react';
import { createRoot, Root } from 'react-dom/client';
import { act } from 'react';
import { MemoryRouter } from 'react-router';

import { FactList } from './facts';
import type { Fact } from './types';

/** A FactItem with `code` is an expander over the text as written (ovn-recon-az0.10). */
describe('a fact item with code', () => {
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

    const RAW = 'router bgp 64512\n address-family ipv4 unicast\nexit';
    const facts: Fact[] = [{
        label: 'Raw Configuration',
        value: [{ text: 'ovnk-generated-abcde: 3 lines', code: RAW }],
        provenance: 'declared',
    }];

    it('is closed until its toggle is pressed, then shows the text verbatim', () => {
        act(() => root.render(<MemoryRouter><FactList facts={facts} /></MemoryRouter>));
        const toggle = Array.from(container.querySelectorAll('button'))
            .find((button) => button.textContent?.includes('ovnk-generated-abcde: 3 lines'))!;
        expect(toggle).toBeDefined();
        expect(toggle.getAttribute('aria-expanded')).toBe('false');

        act(() => toggle.click());
        expect(toggle.getAttribute('aria-expanded')).toBe('true');
        expect(container.querySelector('[data-testid="fact-item-code"]')?.textContent).toBe(RAW);
    });
});
