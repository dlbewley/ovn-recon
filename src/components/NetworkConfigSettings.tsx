import * as React from 'react';
import {
    Card, CardBody, CardTitle, Label, SearchInput, Switch, Toolbar, ToolbarContent, ToolbarItem,
} from '@patternfly/react-core';
import { Table, Tbody, Td, Th, Thead, Tr } from '@patternfly/react-table';
import { useLocation } from 'react-router';

import { ConsoleLink } from '../linkOut/LinkOut';
import { networkConfigAnchor } from '../routes';
import { ConfigRow, ConfigSection, SOURCE_LABELS } from './cnoConfigModel';
import FieldPath from './FieldPath';

/**
 * The settings on the Network config tab (ovn-recon-n7r.6): every section of the model
 * in one table, so the columns line up, narrowed by text or to what differs from the
 * platform default. The URL's hash names a setting (`clusterNetworkConfigPath(rowId)`):
 * it is scrolled to and marked, with the filters cleared so that it is there.
 */

const subtle: React.CSSProperties = { color: 'var(--pf-t--global--text--color--subtle)' };
const small: React.CSSProperties = { ...subtle, fontSize: 'var(--pf-t--global--font--size--sm)' };

const originLabel = (row: ConfigRow): { text: string; color: 'blue' | 'grey' | 'teal' } => {
    if (row.changed) return { text: 'Changed', color: 'blue' };
    if (row.origin === 'set') return { text: 'Set', color: 'grey' };
    if (row.origin === 'reported') return { text: 'Reported', color: 'teal' };
    return { text: row.origin === 'default' ? 'Default' : 'Not set', color: 'grey' };
};

/** The rows whose name, value, path or notes hold every word typed. */
export const filterSections = (sections: ConfigSection[], text: string, changedOnly: boolean): ConfigSection[] => {
    const words = text.toLowerCase().split(/\s+/).filter(Boolean);
    return sections
        .map((section) => ({
            ...section,
            rows: section.rows.filter((row) => {
                if (changedOnly && !row.changed) return false;
                const haystack = [section.title, row.label, row.value, row.sourcePath, row.note, row.immutable].join(' ').toLowerCase();
                return words.every((word) => haystack.includes(word));
            }),
        }))
        .filter((section) => section.rows.length > 0);
};

const SECTION_SOURCE: Record<string, string> = {
    'operator.openshift.io/v1/Network': SOURCE_LABELS.operator,
    'config.openshift.io/v1/Network': SOURCE_LABELS.config,
    'config.openshift.io/v1/FeatureGate': SOURCE_LABELS.featureGate,
};

const SettingRow: React.FC<{ row: ConfigRow; sectionSource?: string; target: boolean }> = ({ row, sectionSource, target }) => {
    const origin = originLabel(row);
    return (
        <Tr
            id={networkConfigAnchor(row.id)}
            data-testid={networkConfigAnchor(row.id)}
            data-changed={row.changed}
            aria-current={target || undefined}
            style={target ? { boxShadow: 'inset 4px 0 0 var(--pf-t--global--border--color--brand--default)' } : undefined}
        >
            <Td dataLabel="Setting">
                {row.label}
                <div style={small}>
                    {row.source !== sectionSource && <>{row.source}: </>}
                    <FieldPath path={row.sourcePath} />
                </div>
            </Td>
            <Td dataLabel="Value" style={{ overflowWrap: 'anywhere' }}>
                <span data-testid="network-config-value" style={row.changed ? { fontWeight: 'bold' } : undefined}>{row.value}</span>
                {row.note && <div style={small}>{row.note}</div>}
            </Td>
            <Td dataLabel="State">
                <Label isCompact color={origin.color} data-testid="network-config-origin">{origin.text}</Label>
                {row.immutable && (
                    <>
                        {' '}
                        <Label isCompact color="orange" data-testid="network-config-immutable">Immutable</Label>
                        <div style={small}>{row.immutable}</div>
                    </>
                )}
            </Td>
        </Tr>
    );
};

const NetworkConfigSettings: React.FC<{ sections: ConfigSection[] }> = ({ sections }) => {
    const [text, setText] = React.useState('');
    const [changedOnly, setChangedOnly] = React.useState(false);
    const { hash, key } = useLocation();
    const pending = React.useRef<string | null>(null);

    // `key` too: the same chip pressed again goes back to its setting.
    React.useEffect(() => {
        if (!hash) return;
        pending.current = hash.slice(1);
        setText('');
        setChangedOnly(false);
    }, [hash, key]);

    // After every render until the row is there: the filters may have hidden it, or its
    // source may not have answered yet.
    React.useEffect(() => {
        const row = pending.current ? document.getElementById(pending.current) : null;
        if (!row) return;
        pending.current = null;
        row.scrollIntoView?.({ block: 'center' });
    });

    const rows = sections.flatMap((section) => section.rows);
    const changed = rows.filter((row) => row.changed).length;
    const shown = filterSections(sections, text, changedOnly);
    const shownCount = shown.reduce((total, section) => total + section.rows.length, 0);

    return (
        <Card data-testid="network-config-settings">
            <CardTitle>Settings</CardTitle>
            <CardBody>
                <Toolbar inset={{ default: 'insetNone' }}>
                    <ToolbarContent>
                        <ToolbarItem>
                            <SearchInput
                                aria-label="Filter settings"
                                placeholder="Filter by name, value or path"
                                value={text}
                                onChange={(_event, value) => setText(value)}
                                onClear={() => setText('')}
                                style={{ minWidth: '20rem' }}
                            />
                        </ToolbarItem>
                        <ToolbarItem alignSelf="center">
                            <Switch
                                id="network-config-changed-only"
                                label={`Changed from the default only (${changed})`}
                                isChecked={changedOnly}
                                onChange={(_event, checked) => setChangedOnly(checked)}
                            />
                        </ToolbarItem>
                        <ToolbarItem alignSelf="center">
                            <span style={subtle} role="status" data-testid="network-config-count">
                                {shownCount === rows.length ? `${rows.length} settings` : `${shownCount} of ${rows.length} settings`}
                            </span>
                        </ToolbarItem>
                    </ToolbarContent>
                </Toolbar>
                {shown.length === 0 ? (
                    <p style={subtle} data-testid="network-config-no-settings">
                        {changedOnly && changed === 0 ? 'No setting that could be read differs from its platform default.' : 'No setting matches.'}
                    </p>
                ) : (
                    <Table variant="compact" aria-label="Settings">
                        <Thead>
                            <Tr>
                                <Th width={40}>Setting</Th>
                                <Th width={35}>Value</Th>
                                <Th>State</Th>
                            </Tr>
                        </Thead>
                        {shown.map((section) => (
                            <Tbody key={section.id} data-testid={`network-config-section-${section.id}`}>
                                <Tr style={{ backgroundColor: 'var(--pf-t--global--background--color--secondary--default)' }}>
                                    <Th colSpan={3} scope="rowgroup">
                                        <strong>{section.title}</strong>
                                        <span style={{ ...small, fontWeight: 'normal', marginInlineStart: 'var(--pf-t--global--spacer--md)' }}>
                                            <ConsoleLink target={{ type: 'api-resource', kind: section.docs }} hideWhenAbsent />
                                        </span>
                                    </Th>
                                </Tr>
                                {section.rows.map((row) => (
                                    <SettingRow
                                        key={row.id}
                                        row={row}
                                        sectionSource={SECTION_SOURCE[`${section.docs.apiVersion}/${section.docs.kind}`]}
                                        target={hash === `#${networkConfigAnchor(row.id)}`}
                                    />
                                ))}
                            </Tbody>
                        ))}
                    </Table>
                )}
            </CardBody>
        </Card>
    );
};

export default NetworkConfigSettings;
