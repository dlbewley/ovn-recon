import * as React from 'react';
import { Card, CardBody, CardTitle, Label } from '@patternfly/react-core';
import { ExpandableRowContent, Table, Tbody, Td, Th, Thead, Tr } from '@patternfly/react-table';

import type { Capability, CapabilityStatus, PrerequisiteState } from './cnoConfigModel';
import FieldPath from './FieldPath';

/**
 * The capability checklist of the Network config tab (ovn-recon-n7r.2), a row per
 * feature (n7r.6): whether its prerequisites are met and, where they are not, which and
 * what the cluster has instead. A row opens to every prerequisite with its source.
 */

const subtle: React.CSSProperties = { color: 'var(--pf-t--global--text--color--subtle)' };
const small: React.CSSProperties = { ...subtle, fontSize: 'var(--pf-t--global--font--size--sm)' };

const CAPABILITY_COLOR: Record<CapabilityStatus, 'green' | 'grey' | 'blue'> = {
    ready: 'green',
    'not-ready': 'grey',
    unknown: 'blue',
};

const PREREQUISITE: Record<PrerequisiteState, { text: string; color: 'green' | 'orange' | 'blue' }> = {
    met: { text: 'Met', color: 'green' },
    unmet: { text: 'Not met', color: 'orange' },
    unknown: { text: 'Unknown', color: 'blue' },
};

/** What stands in the way, a line each; for a ready feature, what is known of its use. */
const CapabilitySummary: React.FC<{ capability: Capability }> = ({ capability }) => {
    const missing = capability.prerequisites.filter((prerequisite) => prerequisite.state !== 'met');
    if (missing.length === 0) return <>{capability.notes.map((note) => <div key={note} style={small}>{note}</div>)}</>;
    return (
        <ul data-testid="network-config-capability-missing" style={{ listStyle: 'none', margin: 0, padding: 0 }}>
            {missing.map((prerequisite) => (
                <li key={prerequisite.id}>
                    {prerequisite.label} <span style={small}>(now: {prerequisite.actual})</span>
                </li>
            ))}
        </ul>
    );
};

const CapabilityRows: React.FC<{ capability: Capability; rowIndex: number }> = ({ capability, rowIndex }) => {
    const [open, setOpen] = React.useState(false);
    // A ready feature's notes are already in its row.
    const notes = capability.status === 'ready' ? [] : capability.notes;
    return (
        <Tbody isExpanded={open} data-testid={`network-config-capability-${capability.id}`} data-status={capability.status}>
            <Tr>
                <Td
                    expand={{
                        rowIndex,
                        isExpanded: open,
                        onToggle: () => setOpen(!open),
                        expandId: `network-config-capability-${capability.id}`,
                    }}
                />
                <Td dataLabel="Feature"><strong>{capability.label}</strong></Td>
                <Td dataLabel="State">
                    <Label isCompact color={CAPABILITY_COLOR[capability.status]} data-testid="network-config-capability-status">
                        {capability.statusText}
                    </Label>
                </Td>
                <Td dataLabel="Still needed, or in use"><CapabilitySummary capability={capability} /></Td>
            </Tr>
            <Tr isExpanded={open}>
                <Td />
                <Td colSpan={3}>
                    <ExpandableRowContent>
                        <Table variant="compact" borders={false} aria-label={`${capability.label} prerequisites`}>
                            <Thead>
                                <Tr>
                                    <Th width={10}>State</Th>
                                    <Th width={30}>Prerequisite</Th>
                                    <Th width={20}>Actual</Th>
                                    <Th>Source</Th>
                                </Tr>
                            </Thead>
                            <Tbody>
                                {capability.prerequisites.map((prerequisite) => (
                                    <Tr key={prerequisite.id} data-testid={`network-config-prerequisite-${prerequisite.id}`} data-state={prerequisite.state}>
                                        <Td dataLabel="State">
                                            <Label isCompact color={PREREQUISITE[prerequisite.state].color}>{PREREQUISITE[prerequisite.state].text}</Label>
                                        </Td>
                                        <Td dataLabel="Prerequisite">{prerequisite.label}</Td>
                                        <Td dataLabel="Actual" style={{ overflowWrap: 'anywhere' }}>{prerequisite.actual}</Td>
                                        <Td dataLabel="Source">
                                            <div style={small}>{prerequisite.source}</div>
                                            <FieldPath path={prerequisite.sourcePath} />
                                        </Td>
                                    </Tr>
                                ))}
                            </Tbody>
                        </Table>
                        {notes.map((note) => <div key={note} style={small}>{note}</div>)}
                    </ExpandableRowContent>
                </Td>
            </Tr>
        </Tbody>
    );
};

const NetworkConfigCapabilities: React.FC<{ capabilities: Capability[] }> = ({ capabilities }) => (
    <Card data-testid="network-config-capabilities">
        <CardTitle>Capabilities</CardTitle>
        <CardBody>
            <p style={subtle}>What each advanced feature needs from this configuration, and whether it is there.</p>
            <Table variant="compact" aria-label="Capabilities">
                <Thead>
                    <Tr>
                        <Th screenReaderText="Show prerequisites" />
                        <Th width={30}>Feature</Th>
                        <Th width={20}>State</Th>
                        <Th>Still needed, or in use</Th>
                    </Tr>
                </Thead>
                {capabilities.map((capability, index) => <CapabilityRows key={capability.id} capability={capability} rowIndex={index} />)}
            </Table>
        </CardBody>
    </Card>
);

export default NetworkConfigCapabilities;
