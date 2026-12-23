import * as React from 'react';
import { TreeView, TreeViewDataItem } from '@patternfly/react-core';

/**
 * The tree while the NodeNetworkState playground is open (ovn-recon-jdc.4): the nodes
 * found in the pasted text, never the cluster's. The page reports them to the shell,
 * which draws this in place of the explorer's tree; choosing one draws its graph.
 * It holds no link and names no path: the page stays hidden.
 */

export interface PlaygroundTreeNode {
    name: string;
    /** How many interfaces the document lists for the node. */
    interfaces: number;
}

export interface PlaygroundTreeState {
    nodes: PlaygroundTreeNode[];
    /** The node whose graph is drawn; null while nothing is. */
    selected: string | null;
    onSelect: (name: string) => void;
}

const GROUP_ID = 'pasted-nodes';
const nodeId = (name: string): string => `pasted-node:${name}`;

const subtle: React.CSSProperties = {
    color: 'var(--pf-t--global--text--color--subtle)',
    marginInlineStart: 'var(--pf-t--global--spacer--sm)',
    flex: '0 0 auto',
};

const BADGE_PROPS = { isRead: true, screenReaderText: 'pasted' };

const NnsPlaygroundTree: React.FC<{ state: PlaygroundTreeState }> = ({ state }) => {
    const { nodes, selected, onSelect } = state;
    const data = React.useMemo<TreeViewDataItem[]>(() => [{
        id: GROUP_ID,
        name: 'Pasted nodes',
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
    }], [nodes]);
    const active = React.useMemo(
        () => (selected === null ? [] : [{ id: nodeId(selected), name: selected }]),
        [selected],
    );

    return (
        <nav aria-label="Pasted nodes" data-testid="playground-tree">
            <p style={{ color: 'var(--pf-t--global--text--color--subtle)', marginBlockEnd: 'var(--pf-t--global--spacer--sm)' }}>
                From the pasted text, not this cluster.
            </p>
            {nodes.length === 0 ? (
                <p data-testid="playground-tree-empty">No nodes yet.</p>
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
        </nav>
    );
};

export default NnsPlaygroundTree;
