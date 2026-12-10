import * as React from 'react';

import { describeCollectorFailure, fetchFrrBgpState, fetchHostRoutes } from './collectorApi';
import { NodeRoutingAnswers, NodeRoutingRuntime, nodeRoutingRuntime } from './nodeRouting';
import type { NnsRoute } from './nodeVisualizationSelectors';

/**
 * One node's kernel routes and BGP runtime state from the collector (ovn-recon-az0.3),
 * or undefined until either answers. Asked only with the collector gate on, when the
 * view mounts or the node changes; nothing is remembered (runtime state moves), as
 * for the OVS bond state. The two requests are independent: one failing leaves the
 * other's answer standing, and its one-line reason is kept for the view to show.
 *
 * `nnsRoutes` are the node's NodeNetworkState routes, laid under the collector's so
 * each keeps the MTU nmstate reports.
 */
export const useNodeRouting = (
    nodeName: string, enabled: boolean, nnsRoutes?: NnsRoute[],
): NodeRoutingRuntime | undefined => {
    const [state, setState] = React.useState<{ key: string; answers: NodeRoutingAnswers } | undefined>(undefined);
    const key = enabled && nodeName ? nodeName : '';

    React.useEffect(() => {
        if (!key) return undefined;
        let cancelled = false;
        const merge = (answer: NodeRoutingAnswers) => {
            if (cancelled) return;
            setState((previous) => ({ key, answers: { ...(previous?.key === key ? previous.answers : {}), ...answer } }));
        };
        fetchHostRoutes(key)
            .then((hostRoutes) => merge({ hostRoutes }))
            .catch((error: unknown) => merge({ hostRoutesError: describeCollectorFailure(error).summary }));
        fetchFrrBgpState(key)
            .then((bgp) => merge({ bgp }))
            .catch((error: unknown) => merge({ bgpError: describeCollectorFailure(error).summary }));
        return () => {
            cancelled = true;
        };
    }, [key]);

    const answers = key && state?.key === key ? state.answers : undefined;
    return React.useMemo(
        () => (answers ? nodeRoutingRuntime(answers, nnsRoutes) : undefined),
        [answers, nnsRoutes],
    );
};
