import { LadderConstruct, LadderModel } from './logicalLadderModel';

/**
 * Deep-linkable selection for the three graph pages (ovn-recon-s3t.16).
 *
 * One query parameter, `select`, carries whatever the page's drawer is showing:
 *
 *   physical view      select=<canonical node id>   e.g. select=vrf:blue, select=udn:ns1/blue
 *   both ladder views  select=KIND:NAME             e.g. select=switch:join, select=router:GR_node-1
 *
 * KIND on the ladder is LadderConstruct.kind (switch, router, or physnet for a
 * bridge mapping) and NAME the OVN row name, the same pair the construct detail
 * page uses in its route (ovn-recon-e2b.8, decision 8).
 *
 * The parameter is written with replace, never push, so the Back button leaves
 * the page instead of stepping back through selections, and it is removed when
 * the drawer closes. Every other query parameter is kept exactly as it was.
 *
 * This file is the pure half: the value's encoding and parsing, with no React
 * (ovn-recon-khy.10.3), so routes.ts and the models that build links load under
 * plain Node. The hook that keeps a page in step is useSelectParam.ts.
 */

export const SELECT_PARAM = 'select';

const decodeComponent = (value: string): string => {
    try {
        return decodeURIComponent(value.replace(/\+/g, ' '));
    } catch {
        return value;
    }
};

/** The select value in a search string, or null when absent or empty. */
export const readSelectParam = (search: string): string | null =>
    new URLSearchParams(search).get(SELECT_PARAM) || null;

/**
 * Percent-encode a select value, leaving `:` and `/` readable: both are legal in
 * a query (RFC 3986 section 3.4) and they are the separators of every id we write.
 */
export const encodeSelectValue = (value: string): string =>
    encodeURIComponent(value).replace(/%3A/gi, ':').replace(/%2F/gi, '/');

/**
 * The search string with select set to value, or removed when value is null.
 * Other parameters keep their order and their exact encoding, and an existing
 * select keeps its position; works on the raw pairs rather than through
 * URLSearchParams, which would re-encode everything it touches.
 */
export const withSelectParam = (search: string, value: string | null): string => {
    const pairs = search.replace(/^\?/, '').split('&').filter(Boolean);
    const isSelect = (pair: string) => decodeComponent(pair.split('=')[0]) === SELECT_PARAM;
    const position = pairs.findIndex(isSelect);
    const kept = pairs.filter((pair) => !isSelect(pair));
    if (value !== null) {
        const pair = `${SELECT_PARAM}=${encodeSelectValue(value)}`;
        // Every pair before the first select survives the filter, so the index
        // is the same in the filtered list.
        if (position >= 0) kept.splice(position, 0, pair);
        else kept.push(pair);
    }
    return kept.length > 0 ? `?${kept.join('&')}` : '';
};

/* Ladder selection values: KIND:NAME. */

const LADDER_KINDS: ReadonlySet<string> = new Set<LadderConstruct['kind']>(['switch', 'router', 'physnet']);

/** The select value for a ladder construct. */
export const constructSelectValue = (construct: Pick<LadderConstruct, 'kind' | 'name'>): string =>
    `${construct.kind}:${construct.name}`;

/** Split a KIND:NAME value; null for an unknown kind or an empty name. */
export const parseConstructSelectValue = (
    value: string,
): { kind: LadderConstruct['kind']; name: string } | null => {
    const separator = value.indexOf(':');
    if (separator <= 0) return null;
    const kind = value.slice(0, separator);
    const name = value.slice(separator + 1);
    if (!LADDER_KINDS.has(kind) || name === '') return null;
    return { kind: kind as LadderConstruct['kind'], name };
};

/**
 * The construct a KIND:NAME value names. When two constructs share a kind and
 * name (two networks with the same bridge-mapping name on the cluster page),
 * the first in model order wins.
 */
export const findConstructBySelectValue = (model: LadderModel, value: string): LadderConstruct | null => {
    const parsed = parseConstructSelectValue(value);
    if (!parsed) return null;
    return model.constructs.find(
        (construct) => construct.kind === parsed.kind && construct.name === parsed.name,
    ) ?? null;
};
