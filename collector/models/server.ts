/*
 * The derived-model sidecar (ovn-recon-khy.10.1): the plugin's own pure models, run
 * under Node in a second container of the collector pod. The Go collector gathers the
 * inputs and calls this over a Unix socket on a volume the two containers share; the
 * MCP tools, their authorization and provenance stay in Go.
 *
 * It computes and nothing else: no Kubernetes client, no credentials, no outbound
 * request, no listening TCP port. Every route is a pure function of its request body.
 *
 * This file is the bundle's one entry point (build.js). Whatever it imports from src/
 * must stay free of React and the console SDK; the build fails otherwise.
 *
 * To add a model: import it here, add a route to ROUTES, and bump CONTRACT only when
 * an existing route's request or response changes shape.
 */
import * as fs from 'node:fs';
import * as http from 'node:http';

import type { K8sResourceCommon } from '@openshift-console/dynamic-plugin-sdk';

import {
    buildCnoConfigModel,
    CNO_CONFIG_MAPS,
    CnoConfigInputs,
    CnoConfigMapId,
    CnoConfigModel,
    Source,
    sourceOf,
} from '../../src/components/cnoConfigModel';

/** The request and response shapes below. The Go client refuses a sidecar that reports another. */
export const CONTRACT = 1;

/** A request body larger than this is refused: the inputs of every route are a few objects. */
const MAX_BODY_BYTES = 8 * 1024 * 1024;

/** One object the collector tried to read: the object, or why there is none. */
export interface ReadResult {
    object?: unknown;
    /** `code` is the HTTP status of the failed read: 404 reads as absent, 401 and 403 as forbidden. */
    error?: { code?: number; message?: string };
}

export interface NetworkConfigRequest {
    operatorNetwork?: ReadResult;
    configNetwork?: ReadResult;
    clusterOperator?: ReadResult;
    featureGate?: ReadResult;
    infrastructure?: ReadResult;
    configMaps?: Partial<Record<CnoConfigMapId, ReadResult>>;
    /** The clock conditions are aged against, in milliseconds. Absent: now. */
    now?: number;
}

export interface NetworkConfigResponse {
    contract: number;
    model: CnoConfigModel;
}

/**
 * A read as the model's source, by the plugin's own rule (`sourceOf`). A read the
 * collector did not report at all is an error, never absent: absent is a statement
 * about the cluster.
 */
const sourceFrom = <T extends K8sResourceCommon>(read: ReadResult | undefined): Source<T> => {
    if (!read) return { status: 'error', message: 'The collector did not report this read' };
    return sourceOf<T>(read.object, true, read.error);
};

/**
 * The Network config tab's model from the nine objects the collector read. The lists
 * the tab also has (Nodes, RouteAdvertisements, VTEPs and the networks) are not read
 * by the collector: the model is told so, and says they could not be listed rather
 * than that none exist.
 */
export const networkConfigInputs = (request: NetworkConfigRequest): CnoConfigInputs => {
    const configMaps = {} as CnoConfigInputs['configMaps'];
    for (const id of Object.keys(CNO_CONFIG_MAPS) as CnoConfigMapId[]) {
        configMaps[id] = sourceFrom(request.configMaps?.[id]);
    }
    return {
        operatorNetwork: sourceFrom(request.operatorNetwork),
        configNetwork: sourceFrom(request.configNetwork),
        clusterOperator: sourceFrom(request.clusterOperator),
        featureGate: sourceFrom(request.featureGate),
        infrastructure: sourceFrom(request.infrastructure),
        configMaps,
        nodes: [],
        routeAdvertisements: undefined,
        vteps: undefined,
        unlisted: { nodes: true, nads: true, networks: true },
    };
};

export const networkConfig = (request: NetworkConfigRequest): NetworkConfigResponse => ({
    contract: CONTRACT,
    model: buildCnoConfigModel(networkConfigInputs(request), typeof request.now === 'number' ? request.now : Date.now()),
});

/** POST routes: a JSON body in, a JSON answer out. */
const ROUTES: Record<string, (body: never) => unknown> = {
    '/v1/network-config': networkConfig,
};

const send = (response: http.ServerResponse, status: number, body: unknown): void => {
    const text = JSON.stringify(body);
    response.writeHead(status, { 'content-type': 'application/json', 'content-length': Buffer.byteLength(text) });
    response.end(text);
};

const readBody = (request: http.IncomingMessage): Promise<string> => new Promise((resolve, reject) => {
    const chunks: Buffer[] = [];
    let size = 0;
    request.on('data', (chunk: Buffer) => {
        size += chunk.length;
        if (size > MAX_BODY_BYTES) {
            reject(new Error(`request body is over ${MAX_BODY_BYTES} bytes`));
            request.destroy();
            return;
        }
        chunks.push(chunk);
    });
    request.on('end', () => resolve(Buffer.concat(chunks).toString('utf8')));
    request.on('error', reject);
});

export const handle = async (request: http.IncomingMessage, response: http.ServerResponse): Promise<void> => {
    const path = (request.url ?? '').split('?')[0];
    if (request.method === 'GET' && path === '/healthz') {
        send(response, 200, { contract: CONTRACT, routes: Object.keys(ROUTES) });
        return;
    }
    const route = ROUTES[path];
    if (!route) {
        send(response, 404, { error: `no such route: ${path}` });
        return;
    }
    if (request.method !== 'POST') {
        send(response, 405, { error: `${path} takes POST` });
        return;
    }
    let body: unknown;
    try {
        body = JSON.parse(await readBody(request));
    } catch (error) {
        send(response, 400, { error: `the request body is not JSON: ${(error as Error).message}` });
        return;
    }
    if (body === null || typeof body !== 'object' || Array.isArray(body)) {
        send(response, 400, { error: 'the request body must be a JSON object' });
        return;
    }
    try {
        send(response, 200, route(body as never));
    } catch (error) {
        send(response, 500, { error: `the model failed: ${(error as Error).message}` });
    }
};

/** Listens on a Unix socket and nowhere else. */
export const serve = (socketPath: string): http.Server => {
    // A socket file left by a container that was killed would refuse the bind.
    fs.rmSync(socketPath, { force: true });
    const server = http.createServer((request, response) => {
        handle(request, response).catch((error) => send(response, 500, { error: String(error) }));
    });
    // The collector runs in another container and may run as another user: the
    // socket is created open to it, and its directory, a volume only this pod
    // mounts, is what keeps everyone else out.
    const umask = process.umask(0);
    server.listen(socketPath, () => {
        process.umask(umask);
        try {
            fs.chmodSync(socketPath, 0o666);
        } catch (error) {
            // Some volume types refuse chmod on a socket; the umask above already did the work.
            console.log(JSON.stringify({ msg: 'could not chmod the socket', error: (error as Error).message }));
        }
        console.log(JSON.stringify({ msg: 'derived-model sidecar listening', socket: socketPath, contract: CONTRACT }));
    });
    return server;
};

if (require.main === module) {
    const socketPath = process.env.MODELS_SOCKET;
    if (!socketPath) {
        console.error('MODELS_SOCKET is required: the path of the Unix socket to listen on');
        process.exit(2);
    }
    const server = serve(socketPath);
    const stop = () => server.close(() => process.exit(0));
    process.on('SIGTERM', stop);
    process.on('SIGINT', stop);
}
