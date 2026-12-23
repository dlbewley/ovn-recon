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
    PageSection,
    Title,
} from '@patternfly/react-core';
import { CodeEditor, Language } from '@patternfly/react-code-editor';
import { DocumentTitle } from '@openshift-console/dynamic-plugin-sdk';

import NodeVisualization from './NodeVisualization';
import { parsePlaygroundInput, PlaygroundNode, PlaygroundParse } from './nnsPlaygroundModel';
import { PLAYGROUND_EXAMPLE } from './nnsPlaygroundExample';
import { useIsDarkTheme } from './useIsDarkTheme';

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
 */

/** How long the text rests before it is parsed, so typing does not redraw per key. */
export const PARSE_DELAY_MS = 300;

const EMPTY: PlaygroundParse = { ok: true, nodes: [], notes: [] };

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

const NnsPlayground: React.FC = () => {
    const isDarkTheme = useIsDarkTheme();
    const [text, setText] = React.useState('');
    const [parse, setParse] = React.useState<PlaygroundParse>(EMPTY);
    // The nodes of the last text that parsed: a half-typed edit keeps its graph.
    const [nodes, setNodes] = React.useState<PlaygroundNode[]>([]);
    const [selectedName, setSelectedName] = React.useState<string>('');
    // Counts the texts that parsed, so a graph that failed to draw is retried on the next one.
    const [revision, setRevision] = React.useState(0);

    const apply = React.useCallback((next: string) => {
        const result = parsePlaygroundInput(next);
        setParse(result);
        if (result.ok) {
            setNodes(result.nodes);
            setRevision((count) => count + 1);
        }
    }, []);

    React.useEffect(() => {
        const timer = window.setTimeout(() => apply(text), PARSE_DELAY_MS);
        return () => window.clearTimeout(timer);
    }, [text, apply]);

    const loadExample = () => {
        setText(PLAYGROUND_EXAMPLE);
        // A button press is not typing: no reason to wait.
        apply(PLAYGROUND_EXAMPLE);
    };

    const selected = nodes.find((node) => node.name === selectedName) ?? nodes[0];
    const stale = !parse.ok && nodes.length > 0;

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
                    edit it. The graph is drawn from this text alone: nothing is read from the cluster for it,
                    and the text is not stored or sent anywhere.
                </p>
            </PageSection>
            <PageSection isFilled padding={{ default: 'noPadding' }}>
                <div style={{ display: 'flex', alignItems: 'stretch', minHeight: '70vh' }}>
                    <div
                        style={{
                            flex: '0 0 34%',
                            minWidth: '280px',
                            display: 'flex',
                            flexDirection: 'column',
                            borderRight: '1px solid var(--pf-t--global--border--color--default)',
                        }}
                    >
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
                    <div style={{ flex: 1, minWidth: 0 }} data-testid="playground-graph">
                        {selected ? (
                            <GraphErrorBoundary key={selected.name} attempt={revision}>
                                <NodeVisualization key={selected.name} nns={selected.nns} detached plain />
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
