import * as React from 'react';
import {
    HelperText,
    HelperTextItem,
    MenuToggle,
    MenuToggleElement,
    Select,
    SelectList,
    SelectOption,
    SearchInput,
    Switch,
    TextInput,
    TreeView,
    TreeViewDataItem,
} from '@patternfly/react-core';
import { SearchIcon } from '@patternfly/react-icons';

import type { SeverityCounts } from '../insights/selectors';
import { describeCounts, SeverityIcon } from '../insights/ui/FindingsViews';
import {
    buildExplorerTree,
    ExplorerTreeItem,
    ExplorerTreeNetwork,
    ExplorerTreeNode,
    flattenTree,
    NETWORK_GROUP_BY_OPTIONS,
    NetworkGroupBy,
    effectiveNetworkGroupBy,
    isValidLabelKey,
    treeHasFindings,
    treeHasMatches,
} from './explorerTreeModel';
import type { CountRead } from './listReads';

/**
 * The explorer's tree (ovn-recon-gbr.4): a name filter over a PatternFly TreeView of
 * Cluster, Nodes and Networks. Draws `explorerTreeModel`; what selecting an item
 * does, and which groups are open, are the shell's, so they survive the tree being
 * collapsed to its rail and drawn again.
 *
 * Findings (ovn-recon-gbr.7): an item with findings ends in its worst severity's icon
 * and how many it has; "With findings only" is offered while anything has findings.
 * Search (ovn-recon-gbr.8): an item holding results of the open search ends in a
 * search icon and how many; "Search matches only" is offered while any does.
 * Folders (ovn-recon-4uo.1): a network folder is a group inside Networks, drawn and
 * toggled as Nodes and Networks are (`onGroupToggle` with the folder's id).
 * A folder is also a place to go (ovn-recon-4uo.6): its caret, and the arrow keys, open
 * and close it; its label (a click, Enter or Space) is chosen (`onSelectItem`), which
 * opens the Networks tab narrowed to it. PatternFly marks only leaves as selected
 * unless every node is selectable, which would stop Nodes and Networks opening from
 * their labels, so the selected folder is marked here (`data-current-folder`, and a
 * style rule for its row).
 * "Label…" (ovn-recon-4uo.4) asks for the label key in a small input right under the
 * menu, committed on blur or Enter (each commit is a user-settings write, so never per
 * keystroke). The label is only read: nothing here or in the model writes it.
 */

/** Shrinks to an ellipsis rather than pushing the badge out of the row. */
const shrinkable: React.CSSProperties = {
    minWidth: 0,
    overflow: 'hidden',
    textOverflow: 'ellipsis',
    whiteSpace: 'nowrap',
};

const subtle: React.CSSProperties = {
    ...shrinkable,
    color: 'var(--pf-t--global--text--color--subtle)',
    marginInlineStart: 'var(--pf-t--global--spacer--sm)',
    fontSize: 'var(--pf-t--global--font--size--sm)',
    // The role or kind starts at no width and takes only the room left over, so it
    // gives way first; the name shrinks only when it and the marks alone do not fit.
    // (Shrinking both by share would cut a name that fits by a fraction of a pixel,
    // which is enough to draw its ellipsis.)
    flex: '1 1 0px',
    maxWidth: 'max-content',
};

/**
 * One line per item, at any tree width: the row's text box may shrink (PatternFly
 * sizes it to its content), so a long name or role ends in an ellipsis and a
 * findings badge stays in view. At the default 240 px "ctrl-1 control plane" alone
 * fills the row.
 */
const TREE_ROW_STYLE = '[data-testid="explorer-tree"] .pf-v6-c-tree-view__node-text { min-width: 0; overflow: hidden; }'
    // Tighter than PatternFly's own: half the padding either side of a caret (which is
    // also what each level indents by) and at the end of a row. A network folder sits
    // two levels in and ends in a findings mark and a count, which at 240 px left
    // "Secondary · Localnet" 60 px of the 130 it needs; this gives a folder 48 px back
    // and a network inside it 64 (ovn-recon-4uo).
    + ' [data-testid="explorer-tree"] .pf-v6-c-tree-view {'
    + ' --pf-v6-c-tree-view__node-toggle--PaddingInlineStart: var(--pf-t--global--spacer--sm);'
    + ' --pf-v6-c-tree-view__node-toggle--PaddingInlineEnd: var(--pf-t--global--spacer--sm);'
    + ' --pf-v6-c-tree-view__node--PaddingInlineEnd: var(--pf-t--global--spacer--sm); }';

/**
 * A folder's name is never cut: where it still does not fit (a long namespace, a
 * narrow tree) it wraps onto a second line. There are few folders, and two cut to
 * "Second…" cannot be told apart; a network's row stays one line.
 */
const wrapping: React.CSSProperties = { minWidth: 0, whiteSpace: 'normal', overflowWrap: 'anywhere' };

/**
 * The selected folder's row drawn as a selected leaf's is (PatternFly's pf-m-current),
 * found by the id PatternFly gives its list item (the item's id).
 */
const currentFolderStyle = (id: string): string => {
    const row = `[data-testid="explorer-tree"] li[id="${id.replace(/["\\]/g, '\\$&')}"] > .pf-v6-c-tree-view__content`;
    return `${row} { --pf-v6-c-tree-view__content--BackgroundColor: var(--pf-v6-c-tree-view__node--m-current--BackgroundColor); }`
        + ` ${row} > .pf-v6-c-tree-view__node {`
        + ' --pf-v6-c-tree-view__node--Color: var(--pf-v6-c-tree-view__node--m-current--Color);'
        + ' --pf-v6-c-tree-view__node--BorderWidth: var(--pf-v6-c-tree-view__node--m-current--BorderWidth); }';
};

/** The caret of a group's row: a click there opens or closes the group, never selects it. */
const TOGGLE_SELECTOR = '.pf-v6-c-tree-view__node-toggle';
const ARROW_KEYS = new Set(['ArrowLeft', 'ArrowRight']);

/**
 * An item's findings: the worst severity's icon and the total, read out in full. Kept
 * to an icon and a number so it fits beside a name and its role at the tree's width.
 */
const FindingsBadge: React.FC<{ id: string; counts: SeverityCounts }> = ({ id, counts }) => {
    const label = describeCounts(counts);
    return (
        <span
            data-testid={`explorer-tree-findings-${id}`}
            title={label}
            style={{
                flex: 'none',
                marginInlineStart: 'var(--pf-t--global--spacer--sm)',
                fontSize: 'var(--pf-t--global--font--size--sm)',
                ...(counts.warning > 0 ? {} : { color: 'var(--pf-t--global--text--color--subtle)' }),
            }}
        >
            <SeverityIcon severity={counts.warning > 0 ? 'warning' : 'info'} />
            <span aria-hidden> {counts.total}</span>
            <span className="pf-v6-screen-reader">{`, ${label}`}</span>
        </span>
    );
};

/** An item's search results: a search icon and the count, read out in full. */
const MatchesMark: React.FC<{ id: string; count: number }> = ({ id, count }) => {
    const label = `${count} search ${count === 1 ? 'match' : 'matches'}`;
    return (
        <span
            data-testid={`explorer-tree-matches-${id}`}
            title={label}
            style={{
                flex: 'none',
                marginInlineStart: 'var(--pf-t--global--spacer--sm)',
                fontSize: 'var(--pf-t--global--font--size--sm)',
                color: 'var(--pf-t--global--text--color--link--default)',
            }}
        >
            <SearchIcon />
            <span aria-hidden> {count}</span>
            <span className="pf-v6-screen-reader">{`, ${label}`}</span>
        </span>
    );
};

export interface ExplorerTreeProps {
    nodes: ExplorerTreeNode[];
    networks: ExplorerTreeNetwork[];
    /** Whether each group can be counted, and what to say if not. */
    nodesRead?: CountRead;
    networksRead?: CountRead;
    /** The selected item's id, from the URL. */
    selectedId: string | null;
    filter: string;
    onFilterChange: (filter: string) => void;
    openGroups: ReadonlySet<string>;
    onGroupToggle: (groupId: string, open: boolean) => void;
    /** Groups whose "Show N more" was chosen: the Networks group, or a folder (its id). */
    uncapped: ReadonlySet<string>;
    /** What the user chose to group networks by: folders, or 'none' for the flat list. */
    groupBy: NetworkGroupBy;
    /** The user chose another grouping (ovn-recon-4uo.2). */
    onGroupByChange: (groupBy: NetworkGroupBy) => void;
    /** The label key "Label…" groups by (ovn-recon-4uo.4); unset until the user names one. */
    labelKey?: string;
    /** The user committed a label key: a valid one, or undefined for an empty or invalid one. */
    onLabelKeyChange: (labelKey: string | undefined) => void;
    /** "With findings only" is on. */
    findingsOnly: boolean;
    onFindingsOnlyChange: (on: boolean) => void;
    /** "Search matches only" is on. */
    matchesOnly: boolean;
    onMatchesOnlyChange: (on: boolean) => void;
    /** A leaf was chosen: Cluster, a node, a network, or "Show N more". */
    onSelectItem: (item: ExplorerTreeItem) => void;
}

export const LABEL_KEY_EMPTY_HELP = 'Enter a label key to group by.';
export const LABEL_KEY_INVALID_HELP = 'Not a valid label key.';

/**
 * The label key for "Label…" (ovn-recon-4uo.4). A draft while typing; committed on blur
 * or Enter, trimmed when valid, else as no key (the tree is then flat). The draft
 * follows the stored key only when that changes from elsewhere (it loads, or another
 * tab writes it), so committing an invalid key does not wipe what the user typed.
 */
const LabelKeyInput: React.FC<{ labelKey?: string; onCommit: (labelKey: string | undefined) => void }> = ({
    labelKey,
    onCommit,
}) => {
    const [draft, setDraft] = React.useState(labelKey ?? '');
    const committed = React.useRef(labelKey);
    React.useEffect(() => {
        if (labelKey === committed.current) return;
        committed.current = labelKey;
        setDraft(labelKey ?? '');
    }, [labelKey]);
    const trimmed = draft.trim();
    const valid = isValidLabelKey(trimmed);
    const commit = () => {
        const next = valid ? trimmed : undefined;
        if (next === committed.current) return;
        committed.current = next;
        onCommit(next);
    };
    return (
        <div style={{ marginBlockStart: 'var(--pf-t--global--spacer--sm)' }} data-testid="explorer-tree-label-key-field">
            <TextInput
                id="explorer-tree-label-key"
                data-testid="explorer-tree-label-key"
                aria-label="Label key"
                aria-describedby={valid ? undefined : 'explorer-tree-label-key-help'}
                placeholder="Label key, e.g. example.com/folder"
                value={draft}
                validated={valid || trimmed === '' ? 'default' : 'error'}
                onChange={(_event, value) => setDraft(value)}
                onBlur={commit}
                onKeyDown={(event) => {
                    if (event.key === 'Enter') commit();
                }}
            />
            {!valid && (
                <HelperText id="explorer-tree-label-key-help" data-testid="explorer-tree-label-key-help">
                    <HelperTextItem variant={trimmed === '' ? 'default' : 'error'}>
                        {trimmed === '' ? LABEL_KEY_EMPTY_HELP : LABEL_KEY_INVALID_HELP}
                    </HelperTextItem>
                </HelperText>
            )}
        </div>
    );
};

/** One object for every group, so PatternFly's memoised rows see no change. */
const GROUP_BADGE_PROPS = { isRead: true, screenReaderText: 'shown' };

/** The model's item as TreeView data; `id` carries everything back to the model. */
const toTreeData = (item: ExplorerTreeItem, selectedId: string | null): TreeViewDataItem => ({
    id: item.id,
    name: (
        // One line per item: a role or kind wrapping under the name doubles the row.
        <span
            data-testid={`explorer-tree-${item.id}`}
            {...(item.folder && item.id === selectedId ? { 'data-current-folder': true, 'aria-current': true } : {})}
            title={item.detail ? `${item.label} (${item.detail})` : item.label}
            style={{ display: 'flex', alignItems: 'baseline', minWidth: 0, whiteSpace: 'nowrap' }}
        >
            <span style={{ ...(item.folder ? wrapping : shrinkable), flex: '0 1 auto' }}>
                {item.kind === 'more' ? <em>{item.label}</em> : item.label}
            </span>
            {item.detail && <span style={subtle}>{item.detail}</span>}
            {item.findings && <FindingsBadge id={item.id} counts={item.findings} />}
            {item.matches ? <MatchesMark id={item.id} count={item.matches} /> : null}
        </span>
    ),
    ...(item.children ? {
        children: item.children.map((child) => toTreeData(child, selectedId)),
        defaultExpanded: item.expanded,
        // No badge at all for an unknown count: PatternFly would count the children itself.
        hasBadge: item.count !== undefined,
        customBadgeContent: item.count,
        // Read as "Nodes, 10 shown": the count is what the filter and switches leave.
        badgeProps: GROUP_BADGE_PROPS,
    } : {}),
});

const ExplorerTree: React.FC<ExplorerTreeProps> = ({
    nodes,
    networks,
    nodesRead,
    networksRead,
    selectedId,
    filter,
    onFilterChange,
    openGroups,
    onGroupToggle,
    uncapped,
    groupBy,
    onGroupByChange,
    labelKey,
    onLabelKeyChange,
    findingsOnly,
    onFindingsOnlyChange,
    matchesOnly,
    onMatchesOnlyChange,
    onSelectItem,
}) => {
    // Folders of one or two networks are noise on a lab cluster: with no more networks than the
    // tree lists unfolded, it stays flat whatever is chosen. The control still shows the choice.
    // "Label…" with no valid key is flat too.
    const effectiveGroupBy = effectiveNetworkGroupBy(groupBy, networks.length, { labelKey });
    const items = React.useMemo(
        () => buildExplorerTree({
            nodes, networks, nodesRead, networksRead, filter, openGroups, uncapped, groupBy: effectiveGroupBy, labelKey, selectedId,
            findingsOnly, matchesOnly,
        }),
        [nodes, networks, nodesRead, networksRead, filter, openGroups, uncapped, effectiveGroupBy, labelKey, selectedId,
            findingsOnly, matchesOnly],
    );
    const offerFindingsOnly = React.useMemo(() => treeHasFindings(nodes, networks), [nodes, networks]);
    const offerMatchesOnly = React.useMemo(() => treeHasMatches(nodes, networks), [nodes, networks]);
    const byId = React.useMemo(() => new Map(flattenTree(items).map((item) => [item.id, item])), [items]);
    const data = React.useMemo(() => items.map((item) => toTreeData(item, selectedId)), [items, selectedId]);
    const active = React.useMemo(
        () => (selectedId && byId.has(selectedId) ? [{ id: selectedId, name: '' }] : []),
        [selectedId, byId],
    );

    const [groupByOpen, setGroupByOpen] = React.useState(false);
    const groupByLabel = NETWORK_GROUP_BY_OPTIONS.find((option) => option.value === groupBy)?.label ?? groupBy;
    const currentFolder = selectedId && byId.get(selectedId)?.folder ? selectedId : null;
    // The key behind a click PatternFly makes itself: an arrow opens or closes a folder.
    const lastKey = React.useRef<string | null>(null);

    return (
        // A landmark, so a screen reader can jump between the tree and the scope.
        <nav
            aria-label="OVN Recon explorer"
            data-testid="explorer-tree"
            onKeyDownCapture={(event) => {
                lastKey.current = event.key;
            }}
        >
            <style>{TREE_ROW_STYLE}</style>
            {currentFolder && <style>{currentFolderStyle(currentFolder)}</style>}
            <SearchInput
                aria-label="Filter the tree by name, namespace or type"
                placeholder="Filter by name, namespace or type"
                value={filter}
                onChange={(_event, value) => onFilterChange(value)}
                onClear={() => onFilterChange('')}
            />
            <div style={{ marginBlockStart: 'var(--pf-t--global--spacer--sm)' }}>
                <Select
                    id="explorer-tree-group-by-menu"
                    isOpen={groupByOpen}
                    selected={groupBy}
                    onSelect={(_event, value) => {
                        onGroupByChange(value as NetworkGroupBy);
                        setGroupByOpen(false);
                    }}
                    onOpenChange={setGroupByOpen}
                    toggle={(toggleRef: React.Ref<MenuToggleElement>) => (
                        <MenuToggle
                            ref={toggleRef}
                            id="explorer-tree-group-by"
                            data-testid="explorer-tree-group-by"
                            aria-label="Group networks by"
                            isExpanded={groupByOpen}
                            isFullWidth
                            onClick={() => setGroupByOpen((open) => !open)}
                        >
                            {`Group by: ${groupByLabel}`}
                        </MenuToggle>
                    )}
                >
                    <SelectList aria-label="Group networks by">
                        {NETWORK_GROUP_BY_OPTIONS.map((option) => (
                            <SelectOption
                                key={option.value}
                                value={option.value}
                                id={`explorer-tree-group-by-${option.value}`}
                                isSelected={option.value === groupBy}
                            >
                                {option.label}
                            </SelectOption>
                        ))}
                    </SelectList>
                </Select>
            </div>
            {groupBy === 'label' && <LabelKeyInput labelKey={labelKey} onCommit={onLabelKeyChange} />}
            {offerFindingsOnly && (
                <div style={{ marginBlockStart: 'var(--pf-t--global--spacer--sm)' }}>
                    <Switch
                        id="explorer-tree-findings-only"
                        label="With findings only"
                        isChecked={findingsOnly}
                        onChange={(_event, checked) => onFindingsOnlyChange(checked)}
                    />
                </div>
            )}
            {offerMatchesOnly && (
                <div style={{ marginBlockStart: 'var(--pf-t--global--spacer--sm)' }}>
                    <Switch
                        id="explorer-tree-matches-only"
                        label="Search matches only"
                        isChecked={matchesOnly}
                        onChange={(_event, checked) => onMatchesOnlyChange(checked)}
                    />
                </div>
            )}
            <TreeView
                aria-label="Cluster, nodes and networks"
                data={data}
                activeItems={active}
                variant="default"
                onSelect={(event, treeItem) => {
                    const item = byId.get(String(treeItem.id));
                    const key = lastKey.current;
                    lastKey.current = null;
                    if (!item) return;
                    if (item.kind !== 'group') {
                        onSelectItem(item);
                        return;
                    }
                    // Nodes and Networks open and close; they are not places to go.
                    if (!item.folder) return;
                    // A folder's caret, or an arrow key, opens and closes it as any group.
                    const onCaret = (event.target as Element | null)?.closest?.(TOGGLE_SELECTOR);
                    const byArrow = event.detail === 0 && key !== null && ARROW_KEYS.has(key);
                    if (onCaret || byArrow) return;
                    // Its label goes there, and leaves it as it is (the selection opens it).
                    event.preventDefault();
                    onSelectItem(item);
                }}
                onExpand={(_event, treeItem) => onGroupToggle(String(treeItem.id), true)}
                onCollapse={(_event, treeItem) => onGroupToggle(String(treeItem.id), false)}
            />
        </nav>
    );
};

export default ExplorerTree;
