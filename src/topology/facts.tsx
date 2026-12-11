import * as React from 'react';
import { Button, ExpandableSection } from '@patternfly/react-core';

import {
    CopyValue, FactRow, FactRows, InferredLabel, InfoPopover, isCopyableAddress, ValueList, WideFactRow
} from '../components/drawerKit';
import { GatewayOwners, InterfaceSelector, KernelRouteTable } from '../components/KernelRouteTable';
import { ConsoleLink } from '../linkOut/LinkOut';
import { LinkTarget, resourceTarget } from '../linkOut/registry';
import { Fact, FactItem, FactTable, NodeViewModel, Provenance } from './types';

/**
 * The one renderer for drawer facts (ovn-recon-s3t.12).
 *
 * Every node kind used to carry its own DescriptionList JSX -- ~500 lines written
 * against `any`, none of it testable. Kinds now return Fact[] from a pure function
 * and this renders them all, so presentation decisions are made exactly once.
 */

/**
 * Type and State rows, shared by most kinds. When the kind maps to an API
 * resource, `typeHref` links the Type value to its api-resource reference page.
 */
export const baseFacts = (
    node: NodeViewModel,
    provenance: Provenance = 'observed',
    typeHref?: string
): Fact[] => [
    {
        label: 'Type',
        value: typeHref ? [{ text: node.subtitle, href: typeHref }] : node.subtitle,
        provenance
    },
    ...(node.state
        ? [{ label: 'State', value: node.state, provenance } as Fact]
        : [])
];

const subtle: React.CSSProperties = { color: 'var(--pf-t--global--text--color--subtle)' };

/** A single address gets a copy button; any other text renders as it is. */
const renderText = (text: string): React.ReactNode =>
    isCopyableAddress(text) ? <CopyValue value={text} /> : text;

const LINK_CLASS = 'pf-v6-c-button pf-m-link pf-m-inline';

/** Where a fact item links: all three forms go through the link-out registry. */
const itemTarget = (item: FactItem): LinkTarget | undefined => {
    if (item.target) return item.target;
    if (item.ref) return resourceTarget(item.ref);
    return item.href ? { type: 'path', path: item.href } : undefined;
};

/** Verbatim text behind an expander (FactItem.code); closed until opened. */
const CodeItem: React.FC<{ item: FactItem }> = ({ item }) => {
    const [open, setOpen] = React.useState(false);
    return (
        <ExpandableSection toggleText={item.text} isExpanded={open} onToggle={(_event, expanded) => setOpen(expanded)}>
            <pre
                data-testid="fact-item-code"
                style={{ fontSize: '0.85em', overflowX: 'auto', whiteSpace: 'pre', margin: 0 }}
            >
                {item.code}
            </pre>
            {item.detail && <div style={{ ...subtle, fontSize: '0.9em' }}>{item.detail}</div>}
        </ExpandableSection>
    );
};

const renderItem = (item: FactItem, hooks: FactRenderHooks) => {
    if (item.code !== undefined) return <CodeItem item={item} />;
    const target = itemTarget(item);
    // A node of this graph moves the selection; it needs no page of the console.
    const selectNode = item.node ? hooks.selectNode?.(item.node) : undefined;
    // No page for the target on this console: the text alone, as any other value.
    const main = selectNode
        ? <Button variant="link" isInline onClick={selectNode}>{item.text}</Button>
        : target
            ? <ConsoleLink target={target} className={LINK_CLASS}>{item.text}</ConsoleLink>
            : renderText(item.text);
    if (!item.detail) return main;
    return (
        <>
            {main}
            <div style={{ ...subtle, fontSize: '0.9em' }} data-testid="fact-item-detail">
                {isCopyableAddress(item.detail)
                    ? <CopyValue value={item.detail} />
                    : item.detail.startsWith('(') ? item.detail : <code>{item.detail}</code>}
            </div>
        </>
    );
};

/** A table value is an object; a list is an array; anything else is text. */
export const isFactTable = (value: Fact['value']): value is FactTable =>
    typeof value === 'object' && !Array.isArray(value);

/**
 * What a table-valued fact may need from the view drawing it. Optional: the
 * same facts render with plain names where nothing can be selected.
 */
export interface FactRenderHooks {
    selectInterface?: InterfaceSelector;
    /**
     * A FactItem's `node`, as a handler that selects it, or undefined when that
     * node cannot be selected here (not drawn, or the one already open).
     */
    selectNode?: (id: string) => (() => void) | undefined;
    /** Who holds a kernel route's gateway address. */
    gatewayOwners?: GatewayOwners;
}

const renderTable = (fact: Fact, table: FactTable, hooks: FactRenderHooks) => {
    switch (table.table) {
        case 'kernel-routes':
            // The physical drawer is narrow (ovn-recon-dp7.9 item 2): the
            // table keeps Destination, Gateway and Interface and folds the
            // rest into each row's expansion.
            return (
                <KernelRouteTable
                    routes={table.routes}
                    viaInterface={table.viaInterface}
                    selectInterface={hooks.selectInterface}
                    gatewayOwners={hooks.gatewayOwners}
                    ariaLabel={fact.label}
                    narrow
                />
            );
    }
};

const renderValue = (fact: Fact, hooks: FactRenderHooks) => {
    if (isFactTable(fact.value)) {
        return fact.value.routes.length === 0
            ? <span style={subtle}>{fact.emptyText}</span>
            : renderTable(fact, fact.value, hooks);
    }
    if (typeof fact.value === 'string') {
        return fact.ref
            ? <ConsoleLink target={resourceTarget(fact.ref)} className={LINK_CLASS}>{fact.value}</ConsoleLink>
            : renderText(fact.value);
    }
    if (fact.value.length === 0) {
        return <span style={subtle}>{fact.emptyText}</span>;
    }
    // One item is a value, not a one-item bullet list (ovn-recon-dp7.1).
    return <ValueList items={fact.value.map((item) => renderItem(item, hooks))} />;
};

/**
 * An inferred value must say so: the chip flags the claim and the info button
 * beside it names the rule that produced it, turning a heuristic from a
 * liability into a feature. Observed and declared values stay unadorned --
 * chips everywhere would say nothing. Shared with the Relationships tab and
 * the network pages so facts and edges wear the same mark.
 */
export const ProvenanceLabel: React.FC<{ provenance: Provenance; hint?: string; subject?: string }> = ({
    provenance,
    hint,
    subject = 'this inference'
}) => (
    provenance === 'inferred'
        ? (
            <>
                <InferredLabel />
                {hint && <InfoPopover subject={subject} hint={hint} header="Inferred" />}
            </>
        )
        : null
);

/** Facts with no value are the builder's way of saying "not applicable here". */
const isRenderable = (fact: Fact): boolean => {
    if (typeof fact.value === 'string') return fact.value.length > 0;
    const size = isFactTable(fact.value) ? fact.value.routes.length : fact.value.length;
    return size > 0 || Boolean(fact.emptyText);
};

/**
 * One line per fact (ovn-recon-dp7.1): a horizontal description list with a
 * fixed term width, the hint behind an info button. A table-valued fact
 * takes the full width under its term. Facts that name a `section` are drawn
 * as a titled list of their own after the main one (the VRF's BGP, ovn-recon-az0.2).
 */
const FactRowsOf: React.FC<{ facts: Fact[]; ariaLabel: string; termWidth?: string; hooks: FactRenderHooks }> = ({
    facts, ariaLabel, termWidth, hooks
}) => (
    <FactRows ariaLabel={ariaLabel} termWidth={termWidth}>
        {facts.map((fact) => {
            const Row = isFactTable(fact.value) && fact.value.routes.length > 0 ? WideFactRow : FactRow;
            return (
                <Row
                    key={fact.label}
                    term={fact.label}
                    hint={fact.hint}
                    inferred={fact.provenance === 'inferred'}
                >
                    {renderValue(fact, hooks)}
                </Row>
            );
        })}
    </FactRows>
);

/** Consecutive facts of one section, in order; the unnamed run is the main list. */
const sectionsOf = (facts: Fact[]): { section?: string; facts: Fact[] }[] => {
    const runs: { section?: string; facts: Fact[] }[] = [];
    facts.forEach((fact) => {
        const last = runs[runs.length - 1];
        if (last && last.section === fact.section) last.facts.push(fact);
        else runs.push({ section: fact.section, facts: [fact] });
    });
    return runs;
};

const SECTION_TITLE_STYLE: React.CSSProperties = {
    fontSize: 'var(--pf-t--global--font--size--body--default)',
    fontWeight: 'var(--pf-t--global--font--weight--body--bold)' as React.CSSProperties['fontWeight'],
    margin: 'var(--pf-t--global--spacer--md) 0 var(--pf-t--global--spacer--sm)',
};

export const FactList: React.FC<{ facts: Fact[]; termWidth?: string } & FactRenderHooks> = ({ facts, termWidth, ...hooks }) => {
    const runs = sectionsOf(facts.filter(isRenderable));
    // No section anywhere: the one list, as every kind drew before sections existed.
    if (runs.every((run) => !run.section)) {
        return <FactRowsOf facts={runs.flatMap((run) => run.facts)} ariaLabel="Facts" termWidth={termWidth} hooks={hooks} />;
    }
    return (
        <>
            {runs.map((run, index) => (run.section
                ? (
                    <section key={`${run.section}-${index}`} aria-label={run.section} data-testid="fact-section">
                        <h4 style={SECTION_TITLE_STYLE}>{run.section}</h4>
                        <FactRowsOf facts={run.facts} ariaLabel={run.section} termWidth={termWidth} hooks={hooks} />
                    </section>
                )
                : <FactRowsOf key={`facts-${index}`} facts={run.facts} ariaLabel="Facts" termWidth={termWidth} hooks={hooks} />
            ))}
        </>
    );
};
