import * as yaml from 'js-yaml';

import type {
    ClusterUserDefinedNetwork,
    NetworkAttachmentDefinition,
    NodeNetworkState,
    UserDefinedNetwork,
} from '../types';

/**
 * Pasted text to NodeNetworkStates, for the NNS playground (ovn-recon-jdc.2). Pure.
 *
 * The playground draws the physical graph of whatever is pasted, with no cluster
 * behind it, so this is the only gate between hand-edited text and the graph model.
 * It accepts what a person is likely to hold: one NodeNetworkState, a List from
 * `oc get nns -o yaml`, several documents, or the bare state `nmstatectl show`
 * prints. JSON needs no path of its own, since JSON is YAML.
 *
 * The shape check stops at what the graph model assumes (buildGraphContext and the
 * selectors index `interfaces` and read each interface's name and type without
 * looking), so an edit that nmstate would refuse but the model can draw is let
 * through. It is not a schema validation.
 *
 * The same text may carry the networks drawn on a node (ovn-recon-jdc.5):
 * ClusterUserDefinedNetwork, UserDefinedNetwork and NetworkAttachmentDefinition, as
 * further documents or as items of the same List (`oc get nns,cudn,udn,net-attach-def
 * -A -o yaml` is one paste). They are returned beside the nodes and belong to every
 * node pasted with them; a network alone, with no NodeNetworkState, draws nothing.
 */

/** The networks found in the text, each list in document order. */
export interface PlaygroundNetworks {
    cudns: ClusterUserDefinedNetwork[];
    udns: UserDefinedNetwork[];
    nads: NetworkAttachmentDefinition[];
}

export const NO_NETWORKS: PlaygroundNetworks = { cudns: [], udns: [], nads: [] };

export const networkCount = (networks: PlaygroundNetworks): number =>
    networks.cudns.length + networks.udns.length + networks.nads.length;

export interface PlaygroundNode {
    /** metadata.name, or a made-up stable name ("pasted-node", "pasted-node-2", ...) when the document has none. */
    name: string;
    nns: NodeNetworkState;
}

export type PlaygroundParse =
    | {
        ok: true;
        /** One per NodeNetworkState found, in document order. Empty for blank input. */
        nodes: PlaygroundNode[];
        /** The networks pasted beside them; all empty when the text holds none. */
        networks: PlaygroundNetworks;
        /** One short sentence per document that was ignored. */
        notes: string[];
    }
    | {
        ok: false;
        /** One readable sentence. */
        error: string;
        /** 1-based line in the pasted text, when known. */
        line?: number;
    };

const NNS_KIND = 'NodeNetworkState';
const NNS_API_VERSION = 'nmstate.io/v1beta1';
/** The name given to a state that carries none; later ones get -2, -3. */
const MADE_UP_NAME = 'pasted-node';

/** The network kinds read, and the list each goes to. */
const NETWORK_KINDS: Record<string, keyof PlaygroundNetworks> = {
    ClusterUserDefinedNetwork: 'cudns',
    UserDefinedNetwork: 'udns',
    NetworkAttachmentDefinition: 'nads',
};

type Mapping = Record<string, unknown>;

const isMapping = (value: unknown): value is Mapping =>
    typeof value === 'object' && value !== null && !Array.isArray(value);

/** A key left empty in YAML (`routes:`) reads null; it is treated as left out. */
const isAbsent = (value: unknown): boolean => value === undefined || value === null;

const describe = (value: unknown): string => {
    if (value === null || value === undefined) return 'nothing';
    if (Array.isArray(value)) return 'a list';
    if (typeof value === 'object') return 'a mapping';
    if (typeof value === 'string') return 'text';
    return `a ${typeof value}`;
};

/** A shape problem. Thrown inside the walk and turned into `ok: false` at the top. */
class ShapeError extends Error {}

const nameOf = (doc: Mapping): string | undefined => {
    const name = isMapping(doc.metadata) ? doc.metadata.name : undefined;
    return typeof name === 'string' && name.trim() !== '' ? name : undefined;
};

/**
 * Throws on what would make the graph model throw or draw nonsense. `prefix` is
 * where the state sits in what the user pasted (empty for bare nmstate state), so
 * the path in the sentence can be found in their text.
 */
const checkState = (state: unknown, prefix: string, owner: string): void => {
    const at = (path: string) => `${owner}${path.startsWith('[') ? prefix.replace(/\.$/, '') : prefix}${path}`;
    if (!isMapping(state)) {
        // Only reachable for a wrapped NodeNetworkState: bare state is a mapping by detection.
        throw new ShapeError(isAbsent(state)
            ? `${owner}${prefix.replace(/\.$/, '')} is missing, so there is nothing to draw.`
            : `${owner}${prefix.replace(/\.$/, '')} must be a mapping, not ${describe(state)}.`);
    }

    const interfaces = state.interfaces;
    if (isAbsent(interfaces)) {
        throw new ShapeError(`${at('interfaces')} is missing; it must be a list (an empty one is fine).`);
    }
    if (!Array.isArray(interfaces)) {
        throw new ShapeError(`${at('interfaces')} must be a list, not ${describe(interfaces)}.`);
    }
    interfaces.forEach((iface: unknown, index) => {
        const path = at(`interfaces[${index}]`);
        if (!isMapping(iface)) {
            throw new ShapeError(`${path} must be a mapping, not ${describe(iface)}.`);
        }
        if (isAbsent(iface.name)) {
            throw new ShapeError(`${path}.name is missing; every interface needs a name.`);
        }
        if (typeof iface.name !== 'string') {
            throw new ShapeError(`${path}.name must be a string, not ${describe(iface.name)}.`);
        }
        if (!isAbsent(iface.type) && typeof iface.type !== 'string') {
            throw new ShapeError(`${path}.type must be a string, not ${describe(iface.type)}.`);
        }
    });

    const mustBeList = (value: unknown, path: string) => {
        if (!isAbsent(value) && !Array.isArray(value)) {
            throw new ShapeError(`${at(path)} must be a list, not ${describe(value)}.`);
        }
    };
    // The route readers take `routes` as a list or as { running, config }, and also
    // the flattened `routes.running` / `routes.config` keys some exports carry.
    const routes = state.routes;
    if (isMapping(routes)) {
        mustBeList(routes.running, 'routes.running');
        mustBeList(routes.config, 'routes.config');
    } else if (!isAbsent(routes) && !Array.isArray(routes)) {
        throw new ShapeError(`${at('routes')} must be a mapping with running and config lists, not ${describe(routes)}.`);
    }
    mustBeList(state['routes.running'], '["routes.running"]');
    mustBeList(state['routes.config'], '["routes.config"]');

    const ovn = state.ovn;
    if (isMapping(ovn)) {
        mustBeList(ovn['bridge-mappings'], 'ovn["bridge-mappings"]');
    } else if (!isAbsent(ovn)) {
        throw new ShapeError(`${at('ovn')} must be a mapping, not ${describe(ovn)}.`);
    }
};

/**
 * A network must have a name (the graph keys its nodes by it), and what the selectors
 * read without looking must be the right shape: `spec` a mapping, a CUDN's
 * `spec.network` a mapping, a NetworkAttachmentDefinition's `spec.config` text.
 */
const checkNetwork = (doc: Mapping, kind: string, where: string): void => {
    const given = nameOf(doc);
    if (!given) throw new ShapeError(`${where}: the ${kind} has no metadata.name; every network needs a name.`);
    const owner = `${kind} "${given}": `;
    for (const key of ['metadata', 'spec', 'status']) {
        if (!isAbsent(doc[key]) && !isMapping(doc[key])) {
            throw new ShapeError(`${owner}${key} must be a mapping, not ${describe(doc[key])}.`);
        }
    }
    const spec = isMapping(doc.spec) ? doc.spec : {};
    if (kind === 'NetworkAttachmentDefinition' && !isAbsent(spec.config) && typeof spec.config !== 'string') {
        throw new ShapeError(`${owner}spec.config must be text (the CNI configuration as a JSON string), not ${describe(spec.config)}.`);
    }
    if (kind === 'ClusterUserDefinedNetwork' && !isAbsent(spec.network) && !isMapping(spec.network)) {
        throw new ShapeError(`${owner}spec.network must be a mapping, not ${describe(spec.network)}.`);
    }
};

interface Found {
    /** The name the document gave, if any. */
    given?: string;
    nns: Mapping;
}

interface Walk {
    found: Found[];
    networks: PlaygroundNetworks;
    notes: string[];
    /** Kinds ignored, counted, for the sentence when nothing can be drawn. */
    ignored: Map<string, number>;
}

const ignore = (walk: Walk, what: string, name?: string) => {
    walk.ignored.set(what, (walk.ignored.get(what) ?? 0) + 1);
    walk.notes.push(`Ignored ${what}${name ? ` named "${name}"` : ''}: it is not a kind the graph reads.`);
};

const article = (word: string): string => (/^[aeiou]/i.test(word) ? 'an' : 'a');

/** `where` says which document or item this is, for a sentence about something unnamed. */
const visit = (doc: unknown, where: string, walk: Walk): void => {
    if (isAbsent(doc)) return;
    if (Array.isArray(doc)) {
        // A JSON array of objects, as `jq '.items'` leaves it.
        doc.forEach((item: unknown, index) => visit(item, `${where}[${index}]`, walk));
        return;
    }
    if (!isMapping(doc)) {
        throw new ShapeError(`${where} is ${describe(doc)}, not a ${NNS_KIND}: paste YAML or JSON.`);
    }

    const kind = doc.kind;
    if (isAbsent(kind)) {
        if ('interfaces' in doc) {
            // Bare nmstate state. Checked where it sits, so paths read as pasted.
            checkState(doc, '', '');
            walk.found.push({
                nns: {
                    apiVersion: NNS_API_VERSION,
                    kind: NNS_KIND,
                    metadata: {},
                    status: { currentState: doc },
                },
            });
            return;
        }
        ignore(walk, 'a document with no kind and no interfaces list', nameOf(doc));
        return;
    }
    if (typeof kind !== 'string') {
        throw new ShapeError(`${where}: kind must be a string, not ${describe(kind)}.`);
    }

    if (kind === NNS_KIND) {
        const given = nameOf(doc);
        const owner = given ? `${NNS_KIND} "${given}": ` : '';
        if (!isAbsent(doc.status) && !isMapping(doc.status)) {
            throw new ShapeError(`${owner}status must be a mapping, not ${describe(doc.status)}.`);
        }
        checkState(isMapping(doc.status) ? doc.status.currentState : undefined, 'status.currentState.', owner);
        walk.found.push({ given, nns: doc });
        return;
    }

    const networkList = NETWORK_KINDS[kind];
    if (networkList) {
        checkNetwork(doc, kind, where);
        (walk.networks[networkList] as unknown[]).push(doc);
        return;
    }

    if (kind.endsWith('List') && 'items' in doc) {
        const items = doc.items;
        if (isAbsent(items)) return;
        if (!Array.isArray(items)) {
            throw new ShapeError(`${where}: items of the ${kind} must be a list, not ${describe(items)}.`);
        }
        items.forEach((item: unknown, index) => {
            if (!isMapping(item)) {
                throw new ShapeError(`${where}: items[${index}] must be a mapping, not ${describe(item)}.`);
            }
            // The API server leaves kind off the items of a typed list.
            const typed = kind !== 'List' && isAbsent(item.kind)
                ? { ...item, kind: kind.slice(0, -'List'.length) }
                : item;
            visit(typed, `${where} items[${index}]`, walk);
        });
        return;
    }

    ignore(walk, `${article(kind)} ${kind}`, nameOf(doc));
};

/**
 * Names unique across the nodes. A name a document gave is kept for its first
 * holder and never handed to another node as a suffixed name; later holders and
 * unnamed states get -2, -3.
 */
const named = (found: Found[]): PlaygroundNode[] => {
    const taken = new Set(found.map((entry) => entry.given).filter((name): name is string => Boolean(name)));
    const used = new Set<string>();
    return found.map(({ given, nns }) => {
        const base = given ?? MADE_UP_NAME;
        let name = base;
        if (used.has(name) || (!given && taken.has(name))) {
            let n = 2;
            while (used.has(`${base}-${n}`) || taken.has(`${base}-${n}`)) n += 1;
            name = `${base}-${n}`;
        }
        used.add(name);
        if (name === given) return { name, nns: nns as NodeNetworkState };
        // Copied, not written in place: YAML aliases can make two items share one metadata.
        const metadata = isMapping(nns.metadata) ? nns.metadata : {};
        return { name, nns: { ...nns, metadata: { ...metadata, name } } as NodeNetworkState };
    });
};

const nothingFound = (walk: Walk): string => {
    const networks = networkCount(walk.networks);
    if (networks > 0) {
        return `No ${NNS_KIND} found: the text holds ${networks} ${networks === 1 ? 'network' : 'networks'}, `
            + 'and a network is drawn on a node. Add the NodeNetworkState of a node.';
    }
    if (walk.ignored.size === 0) return `No ${NNS_KIND} found: the list has no items.`;
    const kinds = Array.from(walk.ignored, ([what, count]) => (count > 1 ? `${what} (${count})` : what));
    return `No ${NNS_KIND} found: the text holds ${kinds.join(', ')}.`;
};

/**
 * What a page hands the playground through the router's location state, so a node's
 * documents are in the editor when it opens. Never in the URL.
 */
export interface PlaygroundHandoff {
    playgroundText: string;
}

export const handoffTextOf = (state: unknown): string | undefined => {
    const text = isMapping(state) ? state.playgroundText : undefined;
    return typeof text === 'string' && text.trim() !== '' ? text : undefined;
};

/** A watched object as a document to read and edit: its type stated, the server's bookkeeping left out. */
const asDocument = (object: object, apiVersion: string, kind: string): Mapping => {
    const { apiVersion: givenVersion, kind: givenKind, metadata, ...rest } = object as Mapping;
    const { managedFields, ...kept } = isMapping(metadata) ? metadata : {};
    void managedFields;
    return { apiVersion: givenVersion ?? apiVersion, kind: givenKind ?? kind, metadata: kept, ...rest };
};

/**
 * The text for one node of this cluster and the networks drawn on it: one YAML
 * document each, the node first, as `parsePlaygroundInput` reads them back.
 */
export const playgroundTextOf = (nns: NodeNetworkState, networks: PlaygroundNetworks = NO_NETWORKS): string => [
    asDocument(nns, NNS_API_VERSION, NNS_KIND),
    ...networks.cudns.map((network) => asDocument(network, 'k8s.ovn.org/v1', 'ClusterUserDefinedNetwork')),
    ...networks.udns.map((network) => asDocument(network, 'k8s.ovn.org/v1', 'UserDefinedNetwork')),
    ...networks.nads.map((network) => asDocument(network, 'k8s.cni.cncf.io/v1', 'NetworkAttachmentDefinition')),
].map((doc) => yaml.dump(doc, { schema: yaml.CORE_SCHEMA, noRefs: true, lineWidth: -1 })).join('---\n');

export const parsePlaygroundInput = (text: string): PlaygroundParse => {
    if (text.trim() === '') return { ok: true, nodes: [], networks: NO_NETWORKS, notes: [] };

    let documents: unknown[];
    try {
        // The core schema, not the default: it leaves a timestamp a string, as the
        // API serves it, so what is parsed can go back into the editor unchanged.
        documents = yaml.loadAll(text, undefined, { schema: yaml.CORE_SCHEMA });
    } catch (error) {
        if (error instanceof yaml.YAMLException) {
            const line = typeof error.mark?.line === 'number' ? error.mark.line + 1 : undefined;
            const reason = error.reason || 'it could not be read';
            return {
                ok: false,
                error: `Not valid YAML or JSON: ${reason}${line ? ` (line ${line})` : ''}.`,
                ...(line ? { line } : {}),
            };
        }
        throw error;
    }

    const present = documents.filter((doc) => !isAbsent(doc));
    // Comments and separators only.
    if (present.length === 0) return { ok: true, nodes: [], networks: NO_NETWORKS, notes: [] };

    const walk: Walk = { found: [], networks: { cudns: [], udns: [], nads: [] }, notes: [], ignored: new Map() };
    try {
        present.forEach((doc, index) => visit(doc, present.length > 1 ? `Document ${index + 1}` : 'The text', walk));
    } catch (error) {
        if (error instanceof ShapeError) return { ok: false, error: error.message };
        throw error;
    }

    if (walk.found.length === 0) return { ok: false, error: nothingFound(walk) };
    return { ok: true, nodes: named(walk.found), networks: walk.networks, notes: walk.notes };
};
