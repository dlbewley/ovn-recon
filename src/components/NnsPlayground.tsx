import * as React from 'react';
import {
    Alert,
    Button,
    EmptyState,
    EmptyStateBody,
    Flex,
    FlexItem,
    FormSelect,
    FormSelectOption,
    Label,
    PageSection,
    Title,
} from '@patternfly/react-core';
import { CodeEditor, Language } from '@patternfly/react-code-editor';
import { DocumentTitle } from '@openshift-console/dynamic-plugin-sdk';
import { useLocation } from 'react-router';

import NodeVisualization from './NodeVisualization';
import {
    handoffTextOf,
    NO_NETWORKS,
    parsePlaygroundInput,
    PlaygroundNetworks,
    PlaygroundNode,
    PlaygroundParse,
} from './nnsPlaygroundModel';
import { PLAYGROUND_EXAMPLE } from './nnsPlaygroundExample';
import { useIsDarkTheme } from './useIsDarkTheme';
import type { PlaygroundTreeNetwork, PlaygroundTreeState } from './NnsPlaygroundTree';

/**
 * The NodeNetworkState playground (ovn-recon-jdc.3): paste a NodeNetworkState as YAML
 * or JSON, edit it, and see the physical graph the text describes. Hidden for now:
 * the shell serves it at a path nothing links to.
 *
 * The graph is `NodeVisualization` in its detached mode (ovn-recon-jdc.1), so it is
 * drawn from the text alone: nothing is watched, the collector is not asked, and the
 * drawer links nowhere. The text is held in component state and nowhere else; it is
 * not stored and not sent. The graph says what the document says, never what nmstate
 * would do with it.
 *
 * After its first use (ovn-recon-jdc.4): the text redraws the graph as it is typed and
 * a status beside the editor says so; the divider between editor and graph drags, and
 * takes arrow keys; and the page reports the pasted nodes to the shell (`onTree`),
 * which lists them in the tree in place of the cluster's.
 *
 * The text may also hold the networks (ovn-recon-jdc.5): ClusterUserDefinedNetworks,
 * UserDefinedNetworks and NetworkAttachmentDefinitions pasted beside the nodes are
 * drawn on every pasted node, as the live view draws the cluster's on each node.
 */

/** How long the text rests before it is parsed, so typing does not redraw per key. */
export const PARSE_DELAY_MS = 300;

/** The editor's share of the width: where it starts, and how far the divider goes. */
export const EDITOR_SHARE = { initial: 0.34, min: 0.15, max: 0.75, step: 0.02 };
const clampShare = (share: number): number => Math.min(EDITOR_SHARE.max, Math.max(EDITOR_SHARE.min, share));
const DIVIDER_WIDTH = 9;

const EMPTY: PlaygroundParse = { ok: true, nodes: [], networks: NO_NETWORKS, notes: [] };

const treeNetworksOf = (networks: PlaygroundNetworks): PlaygroundTreeNetwork[] => [
    ...networks.cudns.map((network) => ({ kind: 'CUDN' as const, name: network.metadata?.name ?? '' })),
    ...networks.udns.map((network) => ({
        kind: 'UDN' as const, name: network.metadata?.name ?? '', namespace: network.metadata?.namespace,
    })),
    ...networks.nads.map((network) => ({
        kind: 'NAD' as const, name: network.metadata?.name ?? '', namespace: network.metadata?.namespace,
    })),
];

/**
 * A render error in the graph stays in the graph's half; the editor keeps working.
 * The next text that parses (`attempt`) gets a fresh try, and a graph that draws is
 * never remounted by an edit, so its zoom and selection survive typing.
 */
class GraphErrorBoundary extends React.Component<
    { attempt: number; children: React.ReactNode },
    { error: Error | null }
> {
    state: { error: Error | null } = { error: null };

    static getDerivedStateFromError(error: Error) {
        return { error };
    }

    componentDidUpdate(previous: { attempt: number }) {
        if (this.state.error && previous.attempt !== this.props.attempt) {
            this.setState({ error: null });
        }
    }

    render() {
        if (this.state.error) {
            return (
                <Alert variant="danger" isInline title="This NodeNetworkState could not be drawn" data-testid="playground-draw-error">
                    {this.state.error.message}
                </Alert>
            );
        }
        return this.props.children;
    }
}

interface NnsPlaygroundProps {
    /** Told the pasted nodes and which is drawn, and null when the page goes away. */
    onTree?: (tree: PlaygroundTreeState | null) => void;
}

const NnsPlayground: React.FC<NnsPlaygroundProps> = ({ onTree }) => {
    const isDarkTheme = useIsDarkTheme();
    // A node's "Open in playground" hands its documents over in the location's state
    // (ovn-recon-jdc.6): the editor starts with them, and Back and Forward keep them.
    const handed = handoffTextOf(useLocation().state);
    const [text, setText] = React.useState(handed ?? '');
    // The text the graph was last asked to draw: anything else is still waiting.
    const [readText, setReadText] = React.useState('');
    const [parse, setParse] = React.useState<PlaygroundParse>(EMPTY);
    // The nodes of the last text that parsed: a half-typed edit keeps its graph.
    const [nodes, setNodes] = React.useState<PlaygroundNode[]>([]);
    const [networks, setNetworks] = React.useState<PlaygroundNetworks>(NO_NETWORKS);
    const [selectedName, setSelectedName] = React.useState<string>('');
    // Counts the texts that parsed, so a graph that failed to draw is retried on the next one.
    const [revision, setRevision] = React.useState(0);

    const apply = React.useCallback((next: string) => {
        const result = parsePlaygroundInput(next);
        setReadText(next);
        setParse(result);
        if (result.ok) {
            setNodes(result.nodes);
            setNetworks(result.networks);
            setRevision((count) => count + 1);
        }
    }, []);

    React.useEffect(() => {
        const timer = window.setTimeout(() => apply(text), PARSE_DELAY_MS);
        return () => window.clearTimeout(timer);
    }, [text, apply]);

    // What was handed over is drawn at once, as the example is.
    const drewHandoff = React.useRef(false);
    React.useEffect(() => {
        if (drewHandoff.current || !handed) return;
        drewHandoff.current = true;
        apply(handed);
    }, [handed, apply]);

    const loadExample = () => {
        setText(PLAYGROUND_EXAMPLE);
        // A button press is not typing: no reason to wait.
        apply(PLAYGROUND_EXAMPLE);
    };

    const selected = nodes.find((node) => node.name === selectedName) ?? nodes[0];
    const stale = !parse.ok && nodes.length > 0;
    const waiting = text !== readText;

    // The shell's tree lists what was pasted; it is handed back when the page goes.
    const selectedNodeName = selected?.name ?? null;
    React.useEffect(() => {
        onTree?.({
            nodes: nodes.map((node) => ({
                name: node.name,
                interfaces: node.nns.status?.currentState?.interfaces?.length ?? 0,
            })),
            networks: treeNetworksOf(networks),
            selected: selectedNodeName,
            onSelect: setSelectedName,
        });
    }, [onTree, nodes, networks, selectedNodeName]);
    React.useEffect(() => () => onTree?.(null), [onTree]);

    // --- The divider between editor and graph: dragged, or moved with the arrow keys.
    const split = React.useRef<HTMLDivElement>(null);
    const [share, setShare] = React.useState(EDITOR_SHARE.initial);
    const [dragging, setDragging] = React.useState(false);
    const dragTo = (clientX: number) => {
        const box = split.current?.getBoundingClientRect();
        if (!box || box.width === 0) return;
        setShare(clampShare((clientX - box.left) / box.width));
    };
    const onDividerKey = (event: React.KeyboardEvent<HTMLDivElement>) => {
        const next = event.key === 'ArrowLeft' ? share - EDITOR_SHARE.step
            : event.key === 'ArrowRight' ? share + EDITOR_SHARE.step
                : event.key === 'Home' ? EDITOR_SHARE.min
                    : event.key === 'End' ? EDITOR_SHARE.max
                        : null;
        if (next === null) return;
        event.preventDefault();
        setShare(clampShare(next));
    };

    const status = text.trim() === '' ? null
        : waiting ? { text: 'Reading…', color: 'grey' as const }
            : !parse.ok ? { text: 'Not readable', color: 'red' as const }
                : nodes.length === 0 ? { text: 'Nothing to draw', color: 'grey' as const }
                    : { text: 'Graph up to date', color: 'green' as const };

    return (
        <>
            <DocumentTitle>OVN Recon - NodeNetworkState playground</DocumentTitle>
            <PageSection data-testid="nns-playground">
                <Flex alignItems={{ default: 'alignItemsCenter' }} spaceItems={{ default: 'spaceItemsMd' }}>
                    <FlexItem grow={{ default: 'grow' }}>
                        <Title headingLevel="h2">NodeNetworkState playground</Title>
                    </FlexItem>
                    {nodes.length > 1 && (
                        <FlexItem>
                            <FormSelect
                                value={selected?.name ?? ''}
                                onChange={(_event, value) => setSelectedName(value)}
                                aria-label="Pasted node"
                                style={{ minWidth: '200px' }}
                            >
                                {nodes.map((node) => (
                                    <FormSelectOption key={node.name} value={node.name} label={node.name} />
                                ))}
                            </FormSelect>
                        </FlexItem>
                    )}
                    <FlexItem>
                        <Button variant="secondary" onClick={loadExample}>Load example</Button>
                    </FlexItem>
                </Flex>
                <p style={{ color: 'var(--pf-t--global--text--color--subtle)', marginTop: 'var(--pf-t--global--spacer--sm)' }}>
                    Paste a NodeNetworkState as YAML or JSON (one, a List, or the output of nmstatectl show) and
                    edit it. ClusterUserDefinedNetworks, UserDefinedNetworks and NetworkAttachmentDefinitions in
                    the same text, as further documents or List items, are drawn on the node. The graph is drawn
                    from this text alone: nothing is read from the cluster for it, and the text is not stored or
                    sent anywhere.
                </p>
            </PageSection>
            <PageSection isFilled padding={{ default: 'noPadding' }}>
                <div
                    ref={split}
                    style={{ display: 'flex', alignItems: 'stretch', minHeight: '70vh', ...(dragging ? { userSelect: 'none' } : {}) }}
                >
                    <div
                        data-testid="playground-editor"
                        style={{
                            flex: `0 0 calc(${(share * 100).toFixed(2)}% - ${DIVIDER_WIDTH}px)`,
                            minWidth: 0,
                            display: 'flex',
                            flexDirection: 'column',
                        }}
                    >
                        <Flex
                            alignItems={{ default: 'alignItemsCenter' }}
                            spaceItems={{ default: 'spaceItemsSm' }}
                            flexWrap={{ default: 'nowrap' }}
                            style={{ padding: 'var(--pf-t--global--spacer--xs) var(--pf-t--global--spacer--md)' }}
                            data-testid="playground-status"
                            aria-live="polite"
                        >
                            <FlexItem style={{ color: 'var(--pf-t--global--text--color--subtle)', minWidth: 0 }}>
                                Edits redraw the graph as you type.
                            </FlexItem>
                            {status && (
                                <FlexItem>
                                    <Label isCompact color={status.color}>{status.text}</Label>
                                </FlexItem>
                            )}
                        </Flex>
                        {!parse.ok && (
                            <Alert
                                variant="danger"
                                isInline
                                isPlain
                                title={parse.error}
                                data-testid="playground-error"
                                style={{ padding: 'var(--pf-t--global--spacer--sm) var(--pf-t--global--spacer--md)' }}
                            >
                                {stale && 'The graph shows the last text that could be read.'}
                            </Alert>
                        )}
                        {parse.ok && parse.notes.length > 0 && (
                            <Alert
                                variant="info"
                                isInline
                                isPlain
                                title={parse.notes.join(' ')}
                                data-testid="playground-notes"
                                style={{ padding: 'var(--pf-t--global--spacer--sm) var(--pf-t--global--spacer--md)' }}
                            />
                        )}
                        <div style={{ flex: 1, minHeight: '60vh' }}>
                            <CodeEditor
                                isDarkTheme={isDarkTheme}
                                isLineNumbersVisible
                                code={text}
                                onChange={(value) => setText(value ?? '')}
                                language={Language.yaml}
                                height="100%"
                                style={{ height: '100%' }}
                            />
                        </div>
                    </div>
                    <div
                        role="separator"
                        aria-orientation="vertical"
                        aria-label="Resize the editor"
                        aria-valuemin={Math.round(EDITOR_SHARE.min * 100)}
                        aria-valuemax={Math.round(EDITOR_SHARE.max * 100)}
                        aria-valuenow={Math.round(share * 100)}
                        tabIndex={0}
                        title="Drag to resize; double-click to reset"
                        data-testid="playground-divider"
                        onPointerDown={(event) => {
                            event.preventDefault();
                            event.currentTarget.setPointerCapture?.(event.pointerId);
                            event.currentTarget.focus();
                            setDragging(true);
                        }}
                        onPointerMove={(event) => { if (dragging) dragTo(event.clientX); }}
                        onPointerUp={(event) => {
                            event.currentTarget.releasePointerCapture?.(event.pointerId);
                            setDragging(false);
                        }}
                        onPointerCancel={() => setDragging(false)}
                        onDoubleClick={() => setShare(EDITOR_SHARE.initial)}
                        onKeyDown={onDividerKey}
                        style={{
                            flex: `0 0 ${DIVIDER_WIDTH}px`,
                            cursor: 'col-resize',
                            touchAction: 'none',
                            display: 'flex',
                            justifyContent: 'center',
                            backgroundColor: dragging ? 'var(--pf-t--global--background--color--action--plain--hover)' : undefined,
                        }}
                    >
                        <div
                            style={{
                                width: dragging ? '2px' : '1px',
                                backgroundColor: dragging
                                    ? 'var(--pf-t--global--border--color--clicked)'
                                    : 'var(--pf-t--global--border--color--default)',
                            }}
                        />
                    </div>
                    <div style={{ flex: 1, minWidth: 0 }} data-testid="playground-graph">
                        {selected ? (
                            <GraphErrorBoundary key={selected.name} attempt={revision}>
                                <NodeVisualization
                                    key={selected.name}
                                    nns={selected.nns}
                                    cudns={networks.cudns}
                                    udns={networks.udns}
                                    nads={networks.nads}
                                    detached
                                    plain
                                />
                            </GraphErrorBoundary>
                        ) : (
                            <EmptyState titleText="Nothing to draw yet" headingLevel="h3" data-testid="playground-empty">
                                <EmptyStateBody>
                                    Paste a NodeNetworkState into the editor, or load the example.
                                </EmptyStateBody>
                            </EmptyState>
                        )}
                    </div>
                </div>
            </PageSection>
        </>
    );
};

export default NnsPlayground;
