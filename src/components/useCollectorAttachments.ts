import * as React from 'react';

import type { NetworkAttachmentsResponse } from '../types';
import { fetchNetworkAttachments, isCollectorDenial, rememberedNetworkAttachments } from './collectorApi';

const COLLECTOR_REFRESH_MS = 60000;

export type CollectorAttachments =
    | { state: 'loading' }
    | { state: 'failed' }
    | { state: 'ready'; response: NetworkAttachmentsResponse };

/**
 * The collector's attachment counts (GET /api/v1/attachments, ovn-recon-nfs.4),
 * refreshed while wanted. The last good answer stands through a failed refresh, so a
 * collector restart does not turn the Attached column into a pod watch. Two callers
 * share a request already in flight (collectorApi), and a new one starts from what the
 * tab last received: the network page's Attached column, and the shell for the
 * workload-on-unmapped-node finding (ovn-recon-7i6.2).
 */
export const useCollectorAttachments = (enabled: boolean): CollectorAttachments => {
    const [response, setResponse] = React.useState(rememberedNetworkAttachments);
    const [failed, setFailed] = React.useState(false);
    React.useEffect(() => {
        if (!enabled) return undefined;
        let current = true;
        const load = () => {
            fetchNetworkAttachments()
                .then((next) => {
                    if (!current) return;
                    setResponse(next);
                    setFailed(false);
                })
                .catch((error: unknown) => {
                    if (!current) return;
                    if (isCollectorDenial(error)) setResponse(null);
                    setFailed(true);
                });
        };
        load();
        const timer = window.setInterval(load, COLLECTOR_REFRESH_MS);
        return () => {
            current = false;
            window.clearInterval(timer);
        };
    }, [enabled]);
    if (response) return { state: 'ready', response };
    return failed ? { state: 'failed' } : { state: 'loading' };
};
