import * as React from 'react';
import { Link } from 'react-router';
import { Label, TreeView, TreeViewDataItem } from '@patternfly/react-core';

import { nodePhysicalPath, overviewPath } from '../routes';

/**
 * The tree while the NodeNetworkState playground is open (ovn-recon-jdc.4): the nodes
 * found in the pasted text, never the cluster's. The page reports them to the shell,
 * which draws this in place of the explorer's tree; choosing one draws its graph.
 * Networks pasted beside them (ovn-recon-jdc.5) are listed under the nodes: they are
 * drawn on every node, so choosing one changes nothing.
 *
 * A label at the top says this is the playground's tree, so the groups are plainly
 * Nodes and Networks (ovn-recon-jdc.6). It links back to the cluster, and to the live
 * node when the one drawn has the name of a node on this cluster; it never names the
 * playground's own path.
 */

export interface PlaygroundTreeNode {
    name: string;
    /** How many interfaces the document lists for the node. */
    interfaces: number;
}

/** A network pasted beside the nodes; listed, not a place to go. */
export interface PlaygroundTreeNetwork {
    kind: 'CUDN' | 'UDN' | 'NAD';
    name: string;
    namespace?: string;
}

export interface PlaygroundTreeState {
    nodes: PlaygroundTreeNode[];
    /** Absent reads as none. */
    networks?: PlaygroundTreeNetwork[];
    /** The node whose graph is drawn; null while nothing is. */
    selected: string | null;
    onSelect: (name: string) => void;
}

const GROUP_ID = 'pasted-nodes';
const NETWORKS_GROUP_ID = 'pasted-networks';
const nodeId = (name: string): string => `pasted-node:${name}`;

const subtle: React.CSSProperties = {
    color: 'var(--pf-t--global--text--color--subtle)',
    marginInlineStart: 'var(--pf-t--global--spacer--sm)',
    flex: '0 0 auto',
};

const NO_TREE_NETWORKS: PlaygroundTreeNetwork[] = [];

const BADGE_PROPS = { isRead: true, screenReaderText: 'in the editor' };

interface NnsPlaygroundTreeProps {
    state: PlaygroundTreeState;
    /** The names of this cluster's nodes, for the link to the live one. */
    clusterNodes?: ReadonlySet<string>;
}

const NnsPlaygroundTree: React.FC<NnsPlaygroundTreeProps> = ({ state, clusterNodes }) => {
    const { nodes, selected, onSelect } = state;
    const networks = state.networks ?? NO_TREE_NETWORKS;
    const data = React.useMemo<TreeViewDataItem[]>(() => [{
        id: GROUP_ID,
        name: 'Nodes',
        defaultExpanded: true,
        hasBadge: true,
        customBadgeContent: nodes.length,
        badgeProps: BADGE_PROPS,
        children: nodes.map((node) => ({
            id: nodeId(node.name),
            name: (
                <span
                    data-testid={`playground-tree-${node.name}`}
                    title={node.name}
                    style={{ display: 'flex', alignItems: 'baseline', minWidth: 0, whiteSpace: 'nowrap' }}
                >
                    <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', flex: '0 1 auto' }}>{node.name}</span>
                    <span style={subtle}>
                        {node.interfaces} {node.interfaces === 1 ? 'interface' : 'interfaces'}
                    </span>
                </span>
            ),
        })),
    }, ...(networks.length === 0 ? [] : [{
        id: NETWORKS_GROUP_ID,
        name: 'Networks',
        defaultExpanded: true,
        hasBadge: true,
        customBadgeContent: networks.length,
        badgeProps: BADGE_PROPS,
        children: networks.map((network, index) => {
            const label = network.namespace ? `${network.namespace}/${network.name}` : network.name;
            return {
                id: `pasted-network:${index}`,
                name: (
                    <span
                        data-testid={`playground-tree-network-${network.kind}-${label}`}
                        title={`${label} (${network.kind}), drawn on each node in the editor`}
                        style={{ display: 'flex', alignItems: 'baseline', minWidth: 0, whiteSpace: 'nowrap' }}
                    >
                        <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', flex: '0 1 auto' }}>{label}</span>
                        <span style={subtle}>{network.kind}</span>
                    </span>
                ),
            };
        }),
    }])], [nodes, networks]);
    const active = React.useMemo(
        () => (selected === null ? [] : [{ id: nodeId(selected), name: selected }]),
        [selected],
    );

    return (
        <nav aria-label="Playground: nodes and networks in the editor" data-testid="playground-tree">
            <div
                data-testid="playground-tree-banner"
                style={{
                    display: 'flex',
                    flexWrap: 'wrap',
                    alignItems: 'center',
                    gap: 'var(--pf-t--global--spacer--sm)',
                    marginBlockEnd: 'var(--pf-t--global--spacer--sm)',
                }}
            >
                <Label color="purple" isCompact>Playground</Label>
                <span>From the editor, not this cluster</span>
            </div>
            <p style={{ marginBlockEnd: 'var(--pf-t--global--spacer--md)' }}>
                <Link to={overviewPath()} data-testid="playground-tree-back">Back to the cluster</Link>
            </p>
            {nodes.length === 0 ? (
                <p data-testid="playground-tree-empty">No nodes in the editor yet.</p>
            ) : (
                <TreeView
                    aria-label="Nodes in the pasted text"
                    data={data}
                    activeItems={active}
                    variant="default"
                    onSelect={(_event, item) => {
                        const node = nodes.find((candidate) => nodeId(candidate.name) === String(item.id));
                        if (node) onSelect(node.name);
                    }}
                />
            )}
            {selected !== null && clusterNodes?.has(selected) && (
                <p style={{ marginBlockStart: 'var(--pf-t--global--spacer--md)' }}>
                    <Link to={nodePhysicalPath(selected)} data-testid="playground-tree-live-node">
                        View the live node {selected}
                    </Link>
                </p>
            )}
        </nav>
    );
};

export default NnsPlaygroundTree;
