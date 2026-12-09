import type { BgpSources } from './bgpModel';
import { renderHook } from './testHookHarness';

const mockFlags: Record<string, boolean | undefined> = {};
const mockWatch = jest.fn();

jest.mock('@openshift-console/dynamic-plugin-sdk', () => ({
    useFlag: (flag: string) => mockFlags[flag],
    useK8sWatchResource: (resource: unknown) => mockWatch(resource),
}));

// jest.setup.js replaces the hook for every suite; this one tests the real thing.
const { useBgpSources, FRR_CONFIGURATION_FLAG, BGP_SESSION_STATE_FLAG } = jest.requireActual('./useBgpSources') as {
    useBgpSources: () => BgpSources;
    FRR_CONFIGURATION_FLAG: string;
    BGP_SESSION_STATE_FLAG: string;
};

const kindOf = (resource: { groupVersionKind: { kind: string } } | null) => resource?.groupVersionKind.kind;

describe('useBgpSources (ovn-recon-az0.2)', () => {
    beforeEach(() => {
        mockWatch.mockReset();
        mockWatch.mockReturnValue([undefined, false, undefined]);
        Object.keys(mockFlags).forEach((key) => delete mockFlags[key]);
    });

    it('is loading, and watches nothing, until the console says whether the kinds are served', () => {
        expect(renderHook(useBgpSources)).toEqual({
            frrConfigurations: { status: 'loading' },
            bgpSessionStates: { status: 'loading' },
        });
        expect(mockWatch.mock.calls.every(([resource]) => resource === null)).toBe(true);
    });

    it('is absent, and watches nothing, where FRR-K8s is not served', () => {
        mockFlags[FRR_CONFIGURATION_FLAG] = false;
        mockFlags[BGP_SESSION_STATE_FLAG] = false;
        expect(renderHook(useBgpSources)).toEqual({
            frrConfigurations: { status: 'absent' },
            bgpSessionStates: { status: 'absent' },
        });
        expect(mockWatch.mock.calls.every(([resource]) => resource === null)).toBe(true);
    });

    it('watches both lists in openshift-frr-k8s and lets each settle on its own', () => {
        mockFlags[FRR_CONFIGURATION_FLAG] = true;
        mockFlags[BGP_SESSION_STATE_FLAG] = true;
        const configs = [{ metadata: { name: 'edge-router' } }];
        mockWatch.mockImplementation((resource) => (kindOf(resource) === 'FRRConfiguration'
            ? [configs, true, undefined]
            : [undefined, false, { code: 403, message: 'bgpsessionstates is forbidden' }]));

        expect(renderHook(useBgpSources)).toEqual({
            frrConfigurations: { status: 'ok', data: configs },
            bgpSessionStates: { status: 'forbidden', message: 'bgpsessionstates is forbidden' },
        });
        expect(mockWatch).toHaveBeenCalledWith({
            groupVersionKind: { group: 'frrk8s.metallb.io', version: 'v1beta1', kind: 'BGPSessionState' },
            namespace: 'openshift-frr-k8s', namespaced: true, isList: true,
        });
    });

    it('reads an empty list as an answer, and a kind older clusters lack as absent on its own', () => {
        mockFlags[FRR_CONFIGURATION_FLAG] = true;
        mockFlags[BGP_SESSION_STATE_FLAG] = false;
        mockWatch.mockImplementation((resource) => (resource ? [[], true, undefined] : [undefined, false, undefined]));
        expect(renderHook(useBgpSources)).toEqual({
            frrConfigurations: { status: 'ok', data: [] },
            bgpSessionStates: { status: 'absent' },
        });
    });
});
