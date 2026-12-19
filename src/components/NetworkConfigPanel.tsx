import * as React from 'react';
import { Alert, Card, CardBody, CardTitle, ExpandableSection, Label, Spinner, Stack, StackItem } from '@patternfly/react-core';
import { Table, Tbody, Td, Th, Thead, Tr } from '@patternfly/react-table';
import { Link } from 'react-router';

import { ConsoleLink } from '../linkOut/LinkOut';
import { isNetworkConfigRef } from '../insights/cno';
import type { Finding } from '../insights/types';
import { FindingsSection } from '../insights/ui/FindingsViews';
import { resourceTarget } from '../linkOut/registry';
import { networkPath } from '../routes';
import AppliedSpecCard from './AppliedSpecCard';
import type { CnoConfigModel, ConditionRow, ConditionSeverity, SourceSummary } from './cnoConfigModel';
import type { MasqueradeFamilyLayout, MasqueradeLayout, MasqueradeLayoutNote, MasqueradeSubnetLayout } from './masqueradeLayoutModel';
import NetworkConfigCapabilities from './NetworkConfigCapabilities';
import NetworkConfigSettings from './NetworkConfigSettings';

/**
 * The Network config tab's body (ovn-recon-n7r.1): what needs attention first (sources
 * that could not be read, notices, the findings about these objects, a spec not applied,
 * conditions that are not as expected), then the capability checklist (n7r.2), the
 * settings as one table (`NetworkConfigSettings`, n7r.6) and the masquerade subnet's
 * capacity and address layout (n7r.4). Healthy conditions and the sources are folded at
 * the end. Read-only; it draws no page chrome, and every link to a console page goes
 * through the link-out registry.
 */

const subtle: React.CSSProperties = { color: 'var(--pf-t--global--text--color--subtle)' };
const small: React.CSSProperties = { ...subtle, fontSize: 'var(--pf-t--global--font--size--sm)' };

const code: React.CSSProperties = { fontSize: 'var(--pf-t--global--font--size--sm)', overflowWrap: 'anywhere' };

const LayoutNotes: React.FC<{ notes: MasqueradeLayoutNote[] }> = ({ notes }) => (
    <>
        {notes.map((note) => (note.severity === 'warning' ? (
            <div key={note.id} data-testid={`network-config-masquerade-note-${note.id}`}>
                <Label isCompact color="orange">Warning</Label> {note.text}
            </div>
        ) : (
            <div key={note.id} style={small} data-testid={`network-config-masquerade-note-${note.id}`}>{note.text}</div>
        )))}
    </>
);

const MasqueradeAddressLayout: React.FC<{ subnet: MasqueradeSubnetLayout }> = ({ subnet }) => {
    const [open, setOpen] = React.useState(false);
    return (
        <ExpandableSection
            toggleText={`Address layout of ${subnet.cidr}`}
            isExpanded={open}
            onToggle={(_event, expanded) => setOpen(expanded)}
            data-testid={`network-config-masquerade-layout-${subnet.cidr}`}
        >
            <Table variant="compact" aria-label={`Address layout of ${subnet.cidr}`}>
                <Thead>
                    <Tr>
                        <Th width={35}>Address</Th>
                        <Th>Used for</Th>
                    </Tr>
                </Thead>
                <Tbody>
                    {subnet.globals.map((global) => (
                        <Tr key={global.address}>
                            <Td dataLabel="Address"><code style={code}>{global.address}</code></Td>
                            <Td dataLabel="Used for">{global.label}</Td>
                        </Tr>
                    ))}
                    {subnet.networks.map((network) => (
                        <Tr key={network.networkId} data-testid={`network-config-masquerade-network-${network.networkId}`}>
                            <Td dataLabel="Address">
                                {network.gatewayRouter ? (
                                    <>
                                        <code style={code}>{network.gatewayRouter}</code>
                                        <span style={small}> gateway router</span>
                                        <br />
                                        <code style={code}>{network.managementPort}</code>
                                        <span style={small}> management port</span>
                                    </>
                                ) : <span style={subtle}>No room in this subnet</span>}
                            </Td>
                            <Td dataLabel="Used for">
                                {network.target ? <Link to={networkPath(network.target)}>{network.label}</Link> : network.label}
                                <div style={small}>Network ID {network.networkId}</div>
                            </Td>
                        </Tr>
                    ))}
                </Tbody>
            </Table>
            <div style={small}>
                {subnet.firstPair
                    ? `The addresses after the global ones are reserved up to the first network's pair, ${subnet.firstPair.gatewayRouter} `
                        + `and ${subnet.firstPair.managementPort}; each network ID takes the next two. `
                    : ''}
                {subnet.networks.length === 0 ? 'No primary network holds a pair. ' : ''}
                Derived from the network IDs; only primary networks are listed.
            </div>
        </ExpandableSection>
    );
};

const MasqueradeFamilyRows: React.FC<{ family: MasqueradeFamilyLayout }> = ({ family }) => (
    <>
        {family.subnets.map((subnet, index) => (
            <Tr key={subnet.cidr} data-testid={`network-config-masquerade-${family.name.toLowerCase()}`} data-source={subnet.source}>
                <Td dataLabel="Family">{family.name}</Td>
                <Td dataLabel="Subnet in effect">
                    <span data-testid="network-config-masquerade-subnet">{subnet.cidr}</span>
                    {subnet.nodes > 0 && <div style={small}>Reported by {subnet.nodes} node{subnet.nodes === 1 ? '' : 's'}</div>}
                    {index === 0 && <LayoutNotes notes={family.notes} />}
                </Td>
                <Td dataLabel="Source">
                    <div style={small}>{subnet.sourceText}</div>
                    {subnet.sourcePath && <code style={code}>{subnet.sourcePath}</code>}
                </Td>
                <Td dataLabel="Capacity">
                    <span data-testid="network-config-masquerade-capacity">{subnet.capacityText}</span>
                    <LayoutNotes notes={subnet.notes} />
                    <MasqueradeAddressLayout subnet={subnet} />
                </Td>
            </Tr>
        ))}
    </>
);

const MasqueradeCard: React.FC<{ masquerade: MasqueradeLayout }> = ({ masquerade }) => (
    <Card data-testid="network-config-masquerade">
        <CardTitle>Masquerade subnet</CardTitle>
        <CardBody>
            <p style={{ ...subtle, marginBlockEnd: 'var(--pf-t--global--spacer--md)' }}>
                Link-local addresses every node reserves: a few global ones, then a gateway router and a management port
                address for each network, placed by its network ID.
            </p>
            <Table variant="compact" aria-label="Masquerade subnet">
                <Thead>
                    <Tr>
                        <Th width={10}>Family</Th>
                        <Th width={25}>Subnet in effect</Th>
                        <Th width={25}>Source</Th>
                        <Th>Capacity and layout</Th>
                    </Tr>
                </Thead>
                <Tbody>
                    {masquerade.families.map((family) => <MasqueradeFamilyRows key={family.family} family={family} />)}
                </Tbody>
            </Table>
            <div data-testid="network-config-masquerade-usage" style={{ marginBlockStart: 'var(--pf-t--global--spacer--sm)' }}>
                {masquerade.usageText}.
            </div>
            <div data-testid="network-config-masquerade-immutable">
                <Label isCompact color="orange">Immutable</Label> {masquerade.immutableText}
            </div>
        </CardBody>
    </Card>
);

const CONDITION_COLOR: Record<ConditionSeverity, 'red' | 'orange' | 'blue' | 'grey'> = {
    danger: 'red',
    warning: 'orange',
    info: 'blue',
    none: 'grey',
};

/** The sources whose absence leaves rows out: named, never a spinner that does not end. */
const missingSources = (sources: SourceSummary[]): SourceSummary[] =>
    sources.filter((source) => !source.optional && source.status !== 'ok' && source.status !== 'loading');

/** Whether any condition asks for attention; the card then leads the tab, open. */
const needsAttention = (conditions: ConditionRow[]): boolean => conditions.some((condition) => condition.severity !== 'none');

/** A table that matters only when something is wrong: closed until asked for, unless `open`. */
const Fold: React.FC<{ text: string; open: boolean; children: React.ReactNode }> = ({ text, open, children }) => {
    const [expanded, setExpanded] = React.useState(open);
    return (
        <ExpandableSection toggleText={text} isExpanded={expanded} onToggle={(_event, next) => setExpanded(next)}>
            {children}
        </ExpandableSection>
    );
};

const ConditionsCard: React.FC<{ conditions: ConditionRow[] }> = ({ conditions }) => {
    const attention = conditions.filter((condition) => condition.severity !== 'none').length;
    return (
        <Card data-testid="network-config-conditions">
            <CardTitle>Operator conditions</CardTitle>
            <CardBody>
                <Fold
                    text={attention > 0 ? `${attention} of ${conditions.length} conditions need attention` : `All ${conditions.length} conditions are as expected`}
                    open={attention > 0}
                >
                    <Table variant="compact" aria-label="Operator conditions">
                        <Thead>
                            <Tr>
                                <Th>Source</Th>
                                <Th>Condition</Th>
                                <Th>Status</Th>
                                <Th>Reason</Th>
                                <Th>Message</Th>
                                <Th>Since</Th>
                            </Tr>
                        </Thead>
                        <Tbody>
                            {conditions.map((condition) => (
                                <Tr key={condition.id} data-testid={`network-config-condition-${condition.type}`} data-severity={condition.severity}>
                                    <Td dataLabel="Source">{condition.source}</Td>
                                    <Td dataLabel="Condition">{condition.type}</Td>
                                    <Td dataLabel="Status">
                                        <Label isCompact color={CONDITION_COLOR[condition.severity]}>{condition.status}</Label>
                                        {condition.note && <div style={small}>{condition.note}</div>}
                                    </Td>
                                    <Td dataLabel="Reason">{condition.reason}</Td>
                                    <Td dataLabel="Message" style={{ overflowWrap: 'anywhere' }}>{condition.message}</Td>
                                    <Td dataLabel="Since">{condition.lastTransitionTime ? new Date(condition.lastTransitionTime).toLocaleString() : ''}</Td>
                                </Tr>
                            ))}
                        </Tbody>
                    </Table>
                </Fold>
            </CardBody>
        </Card>
    );
};

const SOURCE_COUNTS: [SourceSummary['status'], string][] = [
    ['ok', 'read'], ['loading', 'loading'], ['forbidden', 'not visible to you'], ['error', 'could not be read'], ['absent', 'not present'],
];

/** "7 read, 2 not present": the sources in one line. */
const sourceCounts = (sources: SourceSummary[]): string => SOURCE_COUNTS
    .map(([status, text]) => [sources.filter((source) => source.status === status).length, text] as const)
    .filter(([count]) => count > 0)
    .map(([count, text]) => `${count} ${text}`)
    .join(', ');

const SourcesCard: React.FC<{ sources: SourceSummary[] }> = ({ sources }) => (
    <Card data-testid="network-config-sources">
        <CardTitle>Sources</CardTitle>
        <CardBody>
            <p style={subtle}>Read with your own permissions; nothing here is changed by OVN Recon.</p>
            <Fold text={sourceCounts(sources)} open={missingSources(sources).length > 0}>
                <Table variant="compact" aria-label="Sources">
                    <Thead>
                        <Tr>
                            <Th>Source</Th>
                            <Th>Resource</Th>
                            <Th>State</Th>
                        </Tr>
                    </Thead>
                    <Tbody>
                        {sources.map((source) => (
                            <Tr key={source.id} data-testid={`network-config-source-${source.id}`} data-status={source.status}>
                                <Td dataLabel="Source">{source.label}</Td>
                                <Td dataLabel="Resource">
                                    {source.status === 'ok' ? (
                                        <ConsoleLink target={resourceTarget(source.resource)}>
                                            {source.resource.kind} {source.resource.namespace ? `${source.resource.namespace}/` : ''}{source.resource.name}
                                        </ConsoleLink>
                                    ) : (
                                        <>{source.resource.kind} {source.resource.namespace ? `${source.resource.namespace}/` : ''}{source.resource.name}</>
                                    )}
                                    <div style={small}>{source.resource.apiVersion}</div>
                                </Td>
                                <Td dataLabel="State">
                                    {source.text}
                                    {source.optional && <span style={subtle}> (optional)</span>}
                                    {source.message && <div style={small}>{source.message}</div>}
                                </Td>
                            </Tr>
                        ))}
                    </Tbody>
                </Table>
            </Fold>
        </CardBody>
    </Card>
);

/**
 * The rules that say what a notice says, with evidence and a remedy: their finding is
 * drawn in place of the notice. With info findings hidden, the notice stays.
 */
const NOTICE_RULE: Record<string, string> = {
    migration: 'cno-migration-in-progress',
    'management-state': 'cno-operator-unhealthy',
    'unsupported-overrides': 'cno-unsupported-overrides',
    'overrides-configmap': 'cno-unsupported-overrides',
};

const NO_FINDINGS: Finding[] = [];

const NetworkConfigPanel: React.FC<{
    model: CnoConfigModel;
    /** The cluster's findings; those about the objects this tab draws are shown on it. */
    findings?: Finding[];
}> = ({ model, findings = NO_FINDINGS }) => {
    if (model.loading) return <Spinner size="lg" aria-label="Loading the cluster network configuration" />;
    const missing = missingSources(model.sources);
    // What an ordinary user sees: none of these objects is readable without a cluster role,
    // and on 5.0 cluster-reader covers all of them but the operator's Network.
    const nothingRead = model.sections.length === 0;
    const own = findings.filter(({ subject }) => subject.kind === 'k8s' && isNetworkConfigRef(subject.ref));
    const notices = model.notices.filter((notice) => !own.some((finding) => finding.ruleId === NOTICE_RULE[notice.id]));
    const attention = needsAttention(model.conditions);
    const conditions = model.conditions.length > 0 && (
        // Keyed by place: a condition that turns bad opens the card it moves.
        <StackItem key={attention ? 'conditions-first' : 'conditions-last'}><ConditionsCard conditions={model.conditions} /></StackItem>
    );
    return (
        <Stack hasGutter data-testid="network-config">
            {missing.length > 0 && (
                <StackItem>
                    <Alert
                        isInline
                        variant="warning"
                        title={nothingRead ? 'The cluster network configuration could not be read' : 'Some of the configuration could not be read'}
                        data-testid="network-config-missing"
                    >
                        <ul>
                            {missing.map((source) => (
                                <li key={source.id}>
                                    {source.label} ({source.resource.kind} {source.resource.name}): {source.text.toLowerCase()}
                                </li>
                            ))}
                        </ul>
                        {nothingRead
                            ? missing.some((source) => source.status === 'forbidden')
                                && 'It is read with your own permissions. The cluster-reader role shows part of it; the operator\'s settings need read access to networks.operator.openshift.io.'
                            : 'The rest is shown below.'}
                    </Alert>
                </StackItem>
            )}
            {notices.map((notice) => (
                <StackItem key={notice.id}>
                    <Alert isInline variant={notice.severity} title={notice.title} data-testid={`network-config-notice-${notice.id}`}>
                        {notice.body}
                    </Alert>
                </StackItem>
            ))}
            {own.length > 0 && <StackItem data-testid="network-config-findings"><FindingsSection findings={own} /></StackItem>}
            {model.applied.status === 'differs' && <StackItem><AppliedSpecCard comparison={model.applied} /></StackItem>}
            {attention && conditions}
            {model.capabilities.length > 0 && <StackItem><NetworkConfigCapabilities capabilities={model.capabilities} /></StackItem>}
            {model.sections.length > 0 && <StackItem><NetworkConfigSettings sections={model.sections} /></StackItem>}
            {model.masquerade.families.length > 0 && <StackItem><MasqueradeCard masquerade={model.masquerade} /></StackItem>}
            {!attention && conditions}
            <StackItem><SourcesCard sources={model.sources} /></StackItem>
        </Stack>
    );
};

export default NetworkConfigPanel;
