import fs from 'fs';
import path from 'path';
import * as React from 'react';
import { createRoot, Root } from 'react-dom/client';
import { act } from 'react';

import { NodeNetworkState } from '../types';
import { NodeNetworkStateBody } from './NodeNetworkStateDetails';
import { TestRouter } from './testRouter';

const mockNns = JSON.parse(
    fs.readFileSync(path.join(process.cwd(), 'test', 'fixtures', 'nns', 'sriov.json'), 'utf-8'),
) as NodeNetworkState;

const enactment = (node: string, policy: string, interfaceName: string) => ({
    metadata: { name: `${node}.${policy}`, labels: { 'nmstate.io/node': node, 'nmstate.io/policy': policy } },
    status: { desiredState: { interfaces: [{ name: interfaceName, state: 'up' }] } },
});
const mockEnactments = [
    enactment('worker-1', 'unrelated', 'dummy9'),
    enactment('worker-2', 'mirror', 'br-mirror'),
];

jest.mock('@openshift-console/dynamic-plugin-sdk', () => ({
    DocumentTitle: ({ children }: { children: React.ReactNode }) => <>{children}</>,
    useK8sWatchResource: (resource: { groupVersionKind: { kind: string }; isList?: boolean } | null) => {
        const kind = resource?.groupVersionKind.kind;
        if (kind === 'NodeNetworkState' && !resource?.isList) return [mockNns, true, undefined];
        if (kind === 'NodeNetworkConfigurationEnactment') return [mockEnactments, true, undefined];
        return [resource?.isList ? [] : undefined, true, undefined];
    },
}));

jest.mock('./useOvnCollectorFeatureGate', () => ({
    useOvnCollectorFeatureGate: () => ({ enabled: false }),
}));

/** The page splits the enactments it watches into this node's and the others' (ovn-recon-y4r). */
describe('Configured By on the node page', () => {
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

    it.each([false, true])('names the policy another node still has for an orphaned bridge (inExplorer %s)', (inExplorer) => {
        act(() => root.render(
            <TestRouter initialEntry="/ovn-recon/node-network-state/worker-1?select=iface:br-mirror">
                <NodeNetworkStateBody name="worker-1" inExplorer={inExplorer} />
            </TestRouter>
        ));
        const panel = container.querySelector('.pf-v6-c-drawer__panel')!;
        expect(panel.textContent).toContain('No current policy');
        expect(panel.textContent).toContain('on 1 other node, not on this one');
        const link = Array.from(panel.querySelectorAll('a')).find((a) => a.textContent === 'mirror');
        expect(link?.getAttribute('href')).toBe('/k8s/cluster/nmstate.io~v1~NodeNetworkConfigurationPolicy/mirror');
    });
});
