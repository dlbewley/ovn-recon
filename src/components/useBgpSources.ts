import * as React from 'react';
import { K8sResourceCommon, useFlag, useK8sWatchResource } from '@openshift-console/dynamic-plugin-sdk';

import type { BGPSessionState, FRRConfiguration } from '../types';
import { BgpSources, FRR_NAMESPACE } from './bgpModel';
import { Source, sourceOf } from './cnoConfigModel';

/**
 * The FRR-K8s watches behind BGP in the physical view (ovn-recon-az0.2):
 * FRRConfiguration and BGPSessionState in openshift-frr-k8s, with the console user's
 * own token. Each is a source that settles on its own, as the Network config tab's
 * are: a plain user may list neither (`forbidden`), and where FRR is not a routing
 * provider the kinds are not served (`absent`), which the console says through the
 * OVN_RECON_CRD_* flags before anything is asked. BGPSessionState arrived in 4.19, so
 * one may be absent while the other is not. No collector request.
 */

export const FRR_CONFIGURATION_FLAG = 'OVN_RECON_CRD_FRR_CONFIGURATION';
export const BGP_SESSION_STATE_FLAG = 'OVN_RECON_CRD_BGP_SESSION_STATE';

const GROUP = 'frrk8s.metallb.io';
const VERSION = 'v1beta1';

/**
 * One list watch as a source. `served` is the CRD flag: undefined while discovery
 * has not answered (loading), false where the kind is not served (absent, and nothing
 * is watched). An empty list is an answer, not an absence.
 */
export const listSourceOf = <T extends K8sResourceCommon>(
    served: boolean | undefined, data: unknown, loaded: boolean, error: unknown,
): Source<T[]> => {
    if (served === undefined) return { status: 'loading' };
    if (!served) return { status: 'absent' };
    if (error || !loaded) return sourceOf<T>(undefined, loaded, error) as unknown as Source<T[]>;
    return { status: 'ok', data: Array.isArray(data) ? data as T[] : [] };
};

const useListSource = <T extends K8sResourceCommon>(flag: string, kind: string): Source<T[]> => {
    const served = useFlag(flag) as boolean | undefined;
    // A null resource watches nothing: no request for a kind that is not served.
    const [data, loaded, error] = useK8sWatchResource<T[]>(served
        ? { groupVersionKind: { group: GROUP, version: VERSION, kind }, namespace: FRR_NAMESPACE, namespaced: true, isList: true }
        : null);
    return React.useMemo(() => listSourceOf<T>(served, data, loaded, error), [served, data, loaded, error]);
};

export const useBgpSources = (): BgpSources => {
    const frrConfigurations = useListSource<FRRConfiguration>(FRR_CONFIGURATION_FLAG, 'FRRConfiguration');
    const bgpSessionStates = useListSource<BGPSessionState>(BGP_SESSION_STATE_FLAG, 'BGPSessionState');
    return React.useMemo(() => ({ frrConfigurations, bgpSessionStates }), [frrConfigurations, bgpSessionStates]);
};
