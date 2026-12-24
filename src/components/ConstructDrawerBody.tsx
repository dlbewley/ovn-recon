import * as React from 'react';
import { Link } from 'react-router';
import {
    Button,
    DescriptionList,
    DescriptionListGroup,
    DescriptionListTerm,
    DescriptionListDescription,
    DrawerPanelBody,
    Label,
    Spinner,
    TextInput,
} from '@patternfly/react-core';
import { Table, Tbody, Td, Th, Thead, Tr } from '@patternfly/react-table';
import { CodeEditor, Language } from '@patternfly/react-code-editor';

import {
    ACLRow,
    LogicalDatabase,
    LogicalSwitchPortRow,
    PortGroupRow,
    SnapshotSection,
} from '../types';
import { networkResourceRef } from './logicalClassification';
import {
    GatewayPortPlacement,
    LadderConstruct,
    LadderModel,
    LadderPort,
    switchPortTypeLabel,
} from './logicalLadderModel';
import { edgeLabel, networkDisplayName, roleIcon, roleLabel } from './LogicalLadderView';
import { constructIdentifiers, constructIdentity } from './constructIdentity';
import {
    CopyValue,
    DrawerIdentity,
    FactRow,
    FactRows,
    IdentifiersSection,
    InfoPopover,
    isCopyableAddress,
    ValueList,
    WideFactRow,
} from './drawerKit';
import { configPayloadFor, ovnKindFor } from './ovnKindRegistry';
import {
    describeOwner,
    ownerLinkTarget,
    networkOfController,
    networkRoleResolverFor,
    NetworkRoleResolver,
    OvnOwner,
    ownerOf,
    ownerText,
} from './ovnOwner';
import {
    hasPolicySection,
    PolicyIndex,
    policyForPort,
    policyIndexFor,
    resolveMatchRefs,
    summarizeSwitchAcls,
    switchAclSummaryText,
    zoneRowFor,
} from './policyIndex';
import {
    attachmentSummaryText,
    hasServicesSection,
    LoadBalancerAttachment,
    loadBalancersFor,
    splitSummaryText,
    summarizeAttachment,
} from './serviceIndex';
import { useIsDarkTheme } from './useIsDarkTheme';
import { useOptionalSections } from './useOptionalSections';
import { isLauncherPodName, LauncherVm } from '../linkOut/launcherVm';
import { ConsoleLink, LinkOutProvider, PodLink, useLauncherVmLookup } from '../linkOut/LinkOut';
import { resourceTarget } from '../linkOut/registry';
import DrawerTabStrip from './DrawerTabStrip';
import { NatRuleTable, StaticRouteTable } from './RouterRuleTables';
import ServicesView, { Surface } from './ServiceTables';
import RuleTable, { RuleColumn } from './RuleTable';
import { DetailHref, OPEN_FULL_PAGE } from './constructDetailLinks';
import { portPolicyCounts } from './policyRows';
import { OptionalSectionsState } from './useOptionalSections';
import type { Finding } from '../insights/types';
import { FindingsSection } from '../insights/ui/FindingsViews';
import { visibleFindings } from '../insights/ui/useFindings';
import { constructFindings, useSectionFindings } from '../insights/ui/useLogicalFindings';

const MAX_LISTED_PORTS = 15;
/** ACLs listed for one port before a more-note: a pod under many
 * NetworkPolicies collects one ACL per policy rule, protocol and peer block. */
export const MAX_PORT_ACLS = 50;

export interface ConstructDrawerBodyProps {
    construct: LadderConstruct & { zones?: string[] };
    model: LadderModel;
    /** When set, node-bound constructs link to that node's logical view. */
    nodeHref?: (node: string) => string;
    /**
     * When set, seam constructs (external and localnet switches — the points
     * where the logical network meets br-ex / bridge mappings) link across to
     * the node's physical view.
     */
    physicalHref?: (node: string) => string;
    /** Node to use for seam links on constructs without a node of their own
     * (e.g. a Localnet switch viewed from a node's zone). */
    fallbackNode?: string;
    /**
     * Cluster view: how many node databases were merged. Lets the drawer say
     * "All nodes" for cluster-wide constructs instead of enumerating them.
     */
    totalNodes?: number;
    /** Move the ladder selection — makes Relationships entries navigable. */
    onSelectConstruct?: (uuid: string) => void;
    /**
     * One representative node's database, for the Config tab's raw NB rows.
     * Cluster view: the first zone the construct appears in.
     */
    database?: LogicalDatabase | null;
    /** The node `database` came from, shown as the Config tab's caption. */
    databaseNode?: string;
    /**
     * Resolve an SB chassis name (as NB rows carry it: a UUID string) to the
     * node it belongs to, from the Node annotation k8s.ovn.org/node-chassis-id.
     * Unresolved chassis render as their id.
     */
    nodeForChassis?: (chassisName: string) => string | undefined;
    /**
     * Changes when `database` is replaced by a newer collection (the
     * snapshot's generatedAt): the optional sections the drawer loads from
     * `databaseNode` are refetched in step with it.
     */
    sectionsRefreshKey?: string | number;
    /**
     * The construct's detail page (ovn-recon-e2b.8), for switches and routers:
     * the Overview opens with an "Open full page" link and each line that
     * stands for a row set links to its tab. Unset for bridge mappings.
     */
    detailHref?: DetailHref;
    /** Where the bodies render; the detail page lifts the drawer's caps. Default 'drawer'. */
    surface?: Surface;
    /** Detail page: the active tab's text filter (the q parameter). */
    query?: string;
    onQueryChange?: (value: string) => void;
    /** Detail page: the Logical_Switch_Port to expand and scroll to. */
    focusPort?: string;
    /** Detail page: a port row was expanded or collapsed. */
    onPortToggle?: (portName: string, expanded: boolean) => void;
    /**
     * The zone's logical findings (ovn-recon-7i6.3), from the page's snapshot. When
     * set, the drawer opens its Overview with the selected construct's findings,
     * adding those of the rules that read a section once the drawer has loaded it.
     * Unset (the cluster view) shows no findings section.
     */
    findings?: Finding[];
    /** The "Hide info findings" choice the page holds. */
    hideInfo?: boolean;
}

/**
 * The service plane as the drawer sees it for the selected construct:
 * `none` when the construct attaches no load balancer, `loading` while the
 * services section is on its way, `absent` when the collector did not
 * deliver it (an older collector, a failed table, a failed request), and
 * `ready` with the construct's load balancers resolved.
 */
export type ServicesState =
    | { status: 'none' }
    | { status: 'loading' }
    | { status: 'absent'; error?: string }
    | { status: 'ready'; attachment: LoadBalancerAttachment; database: LogicalDatabase };

/**
 * The policy plane as the drawer sees it for the selected construct: `none`
 * for anything but a switch (ACLs apply to switch ports), `loading` while the
 * policy section is on its way, `absent` when the collector did not deliver
 * it, and `ready` with the zone's indexes. `switchUuid` is the switch's uuid
 * in that zone's database, undefined when the zone does not hold the switch.
 */
export type PolicyState =
    | { status: 'none' }
    | { status: 'loading' }
    | { status: 'absent'; error?: string }
    | { status: 'ready'; index: PolicyIndex; database: LogicalDatabase; switchUuid?: string };

export type DrawerBodyProps = ConstructDrawerBodyProps & { services: ServicesState; policy: PolicyState };

const SEAM_ROLES = new Set(['external-switch', 'localnet-switch']);

/** Short form of a chassis id for display when no Node claims it. */
const shortChassis = (chassisName: string): string =>
    chassisName.length > 12 ? `${chassisName.slice(0, 8)}…` : chassisName;

const ChassisName: React.FC<{
    chassisName: string;
    nodeForChassis?: (chassisName: string) => string | undefined;
    nodeHref?: (node: string) => string;
}> = ({ chassisName, nodeForChassis, nodeHref }) => {
    const node = nodeForChassis?.(chassisName);
    if (!node) {
        return <code title={chassisName}>{shortChassis(chassisName)}</code>;
    }
    return nodeHref ? (
        <Link to={nodeHref(node)} title={chassisName}>{node}</Link>
    ) : (
        <span title={chassisName}>{node}</span>
    );
};

/**
 * Where a distributed gateway port lives: the chassis northd reports as
 * hosting it, and the Gateway_Chassis candidates when there is more than
 * one or the hosting chassis is not the preferred candidate.
 */
const GatewayPortList: React.FC<{
    placements: GatewayPortPlacement[];
    nodeForChassis?: (chassisName: string) => string | undefined;
    nodeHref?: (node: string) => string;
}> = ({ placements, nodeForChassis, nodeHref }) => (
    <>
        {placements.map((placement) => {
            const preferred = placement.candidates[0]?.chassisName;
            const showCandidates =
                placement.candidates.length > 1 ||
                (placement.hostingChassis != null && preferred != null && preferred !== placement.hostingChassis);
            return (
                <div key={placement.port} className="pf-u-mb-xs">
                    <code>{placement.port}</code>{' '}
                    {placement.hostingChassis ? (
                        <>
                            hosted on{' '}
                            <ChassisName
                                chassisName={placement.hostingChassis}
                                nodeForChassis={nodeForChassis}
                                nodeHref={nodeHref}
                            />
                        </>
                    ) : (
                        <Label isCompact color="yellow">Not hosted</Label>
                    )}
                    {showCandidates && (
                        <div style={{ color: 'var(--pf-t--global--text--color--subtle)' }}>
                            candidates:{' '}
                            {placement.candidates.map((candidate, index) => (
                                <React.Fragment key={candidate.chassisName}>
                                    {index > 0 ? ', ' : ''}
                                    <ChassisName
                                        chassisName={candidate.chassisName}
                                        nodeForChassis={nodeForChassis}
                                        nodeHref={nodeHref}
                                    />
                                    {` (priority ${candidate.priority})`}
                                </React.Fragment>
                            ))}
                        </div>
                    )}
                </div>
            );
        })}
    </>
);

const NOT_COLLECTED = 'rows not collected yet';

/** "22 direct · 2 groups" for load balancer references on a router or switch. */
const loadBalancerSummary = (direct: number, groups: number): string => {
    const parts: string[] = [];
    if (direct > 0) parts.push(`${direct} direct`);
    if (groups > 0) parts.push(`${groups} group${groups === 1 ? '' : 's'}`);
    return parts.join(' · ');
};

const WorkloadPortList: React.FC<{ construct: LadderConstruct }> = ({ construct }) => {
    const [filter, setFilter] = React.useState('');
    const query = filter.trim().toLowerCase();
    const matches = query === ''
        ? construct.podPorts
        : construct.podPorts.filter((port) => port.name.toLowerCase().includes(query));
    const shown = matches.slice(0, MAX_LISTED_PORTS);

    return (
        <>
            {construct.podPorts.length > MAX_LISTED_PORTS && (
                <TextInput
                    aria-label="Filter workload ports"
                    type="search"
                    placeholder={`Filter ${construct.podPorts.length} ports`}
                    value={filter}
                    onChange={(_event, value) => setFilter(value)}
                    className="pf-u-mb-sm"
                />
            )}
            {shown.map((port) => (
                <div key={port.name}>
                    {port.namespace && port.pod ? (
                        <PodLink namespace={port.namespace} pod={port.pod} />
                    ) : (
                        <code>{port.name}</code>
                    )}
                </div>
            ))}
            {matches.length > shown.length && (
                <div>… and {matches.length - shown.length} more match</div>
            )}
            {matches.length === 0 && <div>No ports match.</div>}
        </>
    );
};

export const SUBTLE_TEXT: React.CSSProperties = { color: 'var(--pf-t--global--text--color--subtle)' };

/**
 * The Overview's "Load balancers" value. With the services section at hand
 * it reads as the Services tab's summary: load balancers here and
 * cluster-wide, plus the VIPs whose Service has no endpoints, with the
 * direct and per-group counts as a tooltip; without it the bare reference
 * counts remain.
 */
const LoadBalancerOverview: React.FC<{ construct: LadderConstruct; services: ServicesState }> = ({
    construct,
    services,
}) => {
    if (services.status !== 'ready') {
        return (
            <>
                {loadBalancerSummary(construct.loadBalancerCount, construct.loadBalancerGroupCount)}{' '}
                <span style={SUBTLE_TEXT}>
                    ({services.status === 'loading' ? 'loading…' : NOT_COLLECTED})
                </span>
                {services.status === 'absent' && services.error && (
                    <InfoPopover subject="the load balancer rows" hint={services.error} />
                )}
            </>
        );
    }
    return (
        <>
            <span data-testid="load-balancer-split">{splitSummaryText(services.attachment)}</span>
            <InfoPopover
                subject="the load balancer counts"
                hint={attachmentSummaryText(summarizeAttachment(services.attachment))}
            />
        </>
    );
};

/**
 * The Overview's "ACLs" value on a switch. With the policy section at hand:
 * the ACLs set on the switch itself and the ones that reach its ports through
 * port groups. Without it the bare reference count of the switch's own acls
 * column remains, with a spinner while the section loads and the error when
 * the request failed.
 */
const AclOverview: React.FC<{ construct: LadderConstruct; policy: PolicyState }> = ({ construct, policy }) => {
    // Ready without a switchUuid: the zone at hand does not hold this switch,
    // so only the reference count is known.
    if (policy.status === 'ready' && policy.switchUuid) {
        const summary = summarizeSwitchAcls(policy.index.aclsBySwitch.get(policy.switchUuid));
        return <>{switchAclSummaryText(summary)}</>;
    }
    return (
        <>
            {construct.aclCount}{' '}
            <span style={SUBTLE_TEXT}>({NOT_COLLECTED})</span>
            {policy.status === 'loading' && <> <Spinner size="sm" aria-label="Loading ACLs" /></>}
            {policy.status === 'absent' && policy.error && (
                <div style={SUBTLE_TEXT} data-testid="policy-error">Policy rows failed to load: {policy.error}</div>
            )}
        </>
    );
};

/** Whether the Overview shows an ACLs line: the switch has ACLs of its own,
 * or its ports collect some through port groups. */
const hasAclLine = (construct: LadderConstruct, policy: PolicyState): boolean => {
    if (construct.aclCount > 0) return true;
    if (policy.status !== 'ready' || !policy.switchUuid) return false;
    return (policy.index.aclsBySwitch.get(policy.switchUuid)?.all.length ?? 0) > 0;
};

/** A summary line's term, linked to its detail tab when the page exists. */
const tabTerm = (href: string | undefined, text: string): React.ReactNode =>
    href ? <Link to={href}>{text}</Link> : text;

export const OverviewBody: React.FC<DrawerBodyProps> = ({
    construct,
    nodeHref,
    physicalHref,
    fallbackNode,
    totalNodes,
    database,
    databaseNode,
    nodeForChassis,
    services,
    policy,
    detailHref,
    surface = 'drawer',
}) => {
    const seamNode = SEAM_ROLES.has(construct.role) ? construct.node ?? fallbackNode : undefined;
    const routerPortNameByUuid = React.useMemo(
        () => new Map((database?.logicalRouterPorts ?? []).map((port) => [port.uuid, port.name])),
        [database],
    );
    const gatewayPortName = (uuid: string) => routerPortNameByUuid.get(uuid);
    const hasLoadBalancers = construct.loadBalancerCount > 0 || construct.loadBalancerGroupCount > 0;
    const routesHref = detailHref?.('routes');
    const natTerm = `NAT rules (${construct.natRules.length})`;
    const routesTerm = `Static routes (${construct.staticRouteRules.length})`;
    const workloadTerm = `Workload ports (${construct.podPortCount})`;

    // Role, network, node and admin state are the identity header's
    // (ovn-recon-dp7.1); the OVN name and UUID fold into Identifiers. The
    // detail page has a header of its own without the admin state, so it
    // keeps that line.
    return (
        <>
        {detailHref && surface === 'drawer' && (
            <div className="pf-u-mb-md" data-testid="open-details">
                <Link to={detailHref()}>{OPEN_FULL_PAGE}</Link>
            </div>
        )}
        <FactRows ariaLabel="Overview">
            {surface === 'page' && construct.enabled !== undefined && (
                <FactRow term="Admin state">
                    {construct.enabled
                        ? <Label isCompact status="success">Enabled</Label>
                        : <Label isCompact status="danger">Disabled</Label>}
                </FactRow>
            )}
            {physicalHref && seamNode && (
                <FactRow term="Physical topology">
                    <Link to={physicalHref(seamNode)}>
                        {construct.role === 'localnet-switch'
                            ? `Bridge mapping on ${seamNode}`
                            : `br-ex on ${seamNode}`}
                    </Link>
                </FactRow>
            )}
            {construct.zones && construct.zones.length > 0 && (totalNodes ?? 0) > 1 && (
                <FactRow term="Present on nodes">
                    {construct.zones.length === totalNodes
                        ? `All nodes (${totalNodes})`
                        : [...construct.zones].sort().join(', ')}
                </FactRow>
            )}
            {construct.gatewayPorts.length > 0 && (
                <FactRow term="Gateway ports">
                    <GatewayPortList
                        placements={construct.gatewayPorts}
                        nodeForChassis={nodeForChassis}
                        nodeHref={nodeHref}
                    />
                </FactRow>
            )}
            {construct.bridge && (
                <FactRow term="OVS bridge"><code>{construct.bridge}</code></FactRow>
            )}
            {construct.subnet && (
                <FactRow term="Subnet">
                    {isCopyableAddress(construct.subnet) ? <CopyValue value={construct.subnet} /> : construct.subnet}
                </FactRow>
            )}
            {construct.managementPort && (
                <FactRow term="Management port"><code>{construct.managementPort}</code></FactRow>
            )}
            {construct.remotePeers.length > 0 && (
                <FactRow term="Tunnels to">{construct.remotePeers.join(', ')}</FactRow>
            )}
            {construct.localnetPorts.length > 0 && (
                <FactRow term="Localnet ports">
                    <ValueList items={construct.localnetPorts.map((port) => <code key={port}>{port}</code>)} />
                </FactRow>
            )}
            {construct.policyCount > 0 && (
                <FactRow term={tabTerm(routesHref, 'Routing policies')} termText="Routing policies">
                    {construct.policyCount}{' '}
                    <span style={SUBTLE_TEXT}>({NOT_COLLECTED})</span>
                </FactRow>
            )}
            {hasAclLine(construct, policy) && (
                <FactRow term={tabTerm(detailHref?.('policy'), 'ACLs')} termText="ACLs">
                    <AclOverview construct={construct} policy={policy} />
                </FactRow>
            )}
            {hasLoadBalancers && (
                <FactRow term={tabTerm(detailHref?.('services'), 'Load balancers')} termText="Load balancers">
                    <LoadBalancerOverview construct={construct} services={services} />
                </FactRow>
            )}
            {construct.qosRuleCount > 0 && (
                <FactRow term="QoS rules">
                    {construct.qosRuleCount}{' '}
                    <span style={SUBTLE_TEXT}>({NOT_COLLECTED})</span>
                </FactRow>
            )}
            {construct.natRules.length > 0 && (
                <WideFactRow term={tabTerm(routesHref, natTerm)} termText={natTerm}>
                    <NatRuleTable
                        nats={construct.natRules}
                        database={database}
                        databaseNode={databaseNode}
                        network={construct.network}
                        routerName={construct.name}
                        gatewayPortName={gatewayPortName}
                        openAll={routesHref ? { href: routesHref, count: construct.natRules.length } : undefined}
                    />
                </WideFactRow>
            )}
            {construct.staticRouteRules.length > 0 && (
                <WideFactRow term={tabTerm(routesHref, routesTerm)} termText={routesTerm}>
                    <StaticRouteTable
                        routes={construct.staticRouteRules}
                        routerName={construct.name}
                        database={database}
                        nodeHref={nodeHref}
                        openAll={routesHref ? { href: routesHref, count: construct.staticRouteRules.length } : undefined}
                    />
                </WideFactRow>
            )}
            {construct.podPortCount > 0 && (
                <WideFactRow term={tabTerm(detailHref?.('ports'), workloadTerm)} termText={workloadTerm}>
                    <WorkloadPortList construct={construct} />
                </WideFactRow>
            )}
        </FactRows>
        <IdentifiersSection identifiers={constructIdentifiers(construct)} />
        </>
    );
};

const EDGE_ROLE_TITLES: Record<string, string> = {
    join: 'Join',
    external: 'External',
    gateway: 'Gateway',
    tunnel: 'Tunnel',
    interconnect: 'Interconnect',
    localnet: 'Localnet',
    link: 'Link',
};

/**
 * The construct's connections as navigation, mirroring the physical drawer's
 * Relationships tab: each peer is a link that moves the ladder selection,
 * annotated with the edge's role and addresses.
 */
export const RelationshipsBody: React.FC<ConstructDrawerBodyProps> = ({ construct, model, onSelectConstruct }) => {
    const connections = model.edges
        .filter((edge) => edge.source === construct.uuid || edge.target === construct.uuid)
        .map((edge) => {
            const otherUuid = edge.source === construct.uuid ? edge.target : edge.source;
            const other = model.constructByUuid.get(otherUuid);
            return {
                id: edge.id,
                otherUuid,
                label: other ? `${roleLabel(other.role)} (${other.name})` : otherUuid,
                role: EDGE_ROLE_TITLES[edge.role] ?? edge.role,
                addresses: edgeLabel(edge),
                navigable: Boolean(other),
            };
        });

    if (connections.length === 0) {
        return <div>No connections recorded for this construct.</div>;
    }
    return (
        <ul className="pf-v6-c-list" style={{ listStyle: 'none', paddingLeft: 0 }}>
            {connections.map((connection) => (
                <li key={connection.id} className="pf-u-mb-sm">
                    {connection.navigable && onSelectConstruct ? (
                        <Button
                            variant="link"
                            isInline
                            onClick={() => onSelectConstruct(connection.otherUuid)}
                        >
                            {connection.label}
                        </Button>
                    ) : (
                        connection.label
                    )}
                    <div style={{ color: 'var(--pf-t--global--text--color--subtle)' }}>
                        {connection.role}
                        {connection.addresses ? <> — <code>{connection.addresses}</code></> : null}
                    </div>
                </li>
            ))}
        </ul>
    );
};

/**
 * The construct's raw northbound rows, assembled by the OVN kind registry —
 * the logical equivalent of the physical drawer's Config (YAML) tab. When no
 * database is at hand the model's own view of the construct is shown instead,
 * labeled as derived.
 */
export const ConfigBody: React.FC<DrawerBodyProps> = ({
    construct,
    database,
    databaseNode,
    services,
    policy,
    surface = 'drawer',
}) => {
    const isDarkTheme = useIsDarkTheme();
    // The same node's database with the optional sections, once they have
    // arrived, so the raw rows include the load balancer and ACL rows the
    // construct references.
    const configDatabase =
        services.status === 'ready'
            ? services.database
            : policy.status === 'ready'
                ? policy.database
                : database ?? null;
    // The page shows every port row; the drawer inlines the first 100.
    const { source, payload } = configPayloadFor(
        construct,
        configDatabase,
        surface === 'page' ? { maxPorts: Infinity } : undefined,
    );
    const caption =
        source === 'nb-rows'
            ? `${ovnKindFor(construct).table} rows${databaseNode ? ` from node ${databaseNode}` : ''}`
            : 'As modeled by OVN Recon (raw rows unavailable)';
    return (
        <>
            <div className="pf-u-mb-sm" style={{ color: 'var(--pf-t--global--text--color--subtle)' }}>
                {caption}
            </div>
            <CodeEditor
                isDarkTheme={isDarkTheme}
                isReadOnly
                isDownloadEnabled
                code={JSON.stringify(payload, null, 2)}
                language={Language.json}
                height={surface === 'page' ? 'max(400px, calc(100vh - 420px))' : '400px'}
            />
        </>
    );
};

export const ACTION_COLORS: Record<string, 'green' | 'red' | 'grey'> = {
    allow: 'green',
    'allow-related': 'green',
    'allow-stateless': 'green',
    drop: 'red',
    reject: 'red',
};

export const DIRECTION_HINTS: Record<string, string> = {
    'from-lport': 'Traffic leaving the port (egress from the workload)',
    'to-lport': 'Traffic towards the port (ingress to the workload)',
};

/** The network a row's controller serves, linked to its UDN/CUDN when it has one. */
export const OwnerNetwork: React.FC<{ owner?: OvnOwner }> = ({ owner }) => {
    const network = networkOfController(owner?.controller);
    if (network === undefined) {
        return owner?.controller ? <code>{owner.controller}</code> : <span style={SUBTLE_TEXT}>—</span>;
    }
    const ref = networkResourceRef(network);
    return <ConsoleLink target={ref && resourceTarget(ref)}>{networkDisplayName(network)}</ConsoleLink>;
};

/**
 * The owner of a port group or ACL: its name as a link when it stands for a
 * Kubernetes object, as text otherwise. A NetworkPolicy-typed owner on a
 * network whose role is unknown in this zone is named without a link, since
 * it may be a MultiNetworkPolicy.
 */
export const OwnerName: React.FC<{ owner?: OvnOwner; roleOf: NetworkRoleResolver }> = ({ owner, roleOf }) => {
    const description = describeOwner(owner, roleOf);
    if (!description.name) return <span style={SUBTLE_TEXT}>—</span>;
    if (description.target) {
        return <ConsoleLink target={ownerLinkTarget(description.target)}>{description.name}</ConsoleLink>;
    }
    return (
        <span>
            {description.name}
            {description.kindUnresolved && (
                <InfoPopover
                    subject={`the owner ${description.name}`}
                    hint="NetworkPolicy or MultiNetworkPolicy: the network role is unknown in this zone"
                />
            )}
        </span>
    );
};

/** The per-type external_ids worth a glance next to an owner: the policy
 * direction and the rule kind (defaultDeny, arpAllow, AllowInterNode, ...). */
export const ownerQualifiers = (owner?: OvnOwner): string =>
    [owner?.extra.direction, owner?.extra.type].filter(Boolean).join(' · ');

/** What an `@name` or `$name` in a match stands for, one line per reference. */
export const MatchReferences: React.FC<{ acl: ACLRow; index: PolicyIndex; roleOf: NetworkRoleResolver }> = ({
    acl,
    index,
    roleOf,
}) => {
    const refs = resolveMatchRefs(index, acl);
    if (refs.portGroups.length === 0 && refs.addressSets.length === 0) return null;
    const label = (row: { externalIds?: Record<string, string> }) =>
        ownerText(describeOwner(ownerOf(row.externalIds), roleOf));
    return (
        <div style={SUBTLE_TEXT}>
            {refs.portGroups.map((ref) => (
                <div key={`@${ref.name}`}>
                    <code>@{ref.name}</code> {ref.row ? label(ref.row) : 'unresolved port group'}
                </div>
            ))}
            {refs.addressSets.map((ref) => (
                <div key={`$${ref.name}`}>
                    <code>${ref.name}</code>{' '}
                    {ref.row
                        ? `${label(ref.row)} (${ref.row.addresses.length} address${ref.row.addresses.length === 1 ? '' : 'es'})`
                        : 'unresolved address set'}
                </div>
            ))}
        </div>
    );
};

const PortGroupTable: React.FC<{ groups: PortGroupRow[]; index: PolicyIndex; roleOf: NetworkRoleResolver }> = ({
    groups,
    index,
    roleOf,
}) => (
    <DrawerTableWrap>
    <Table aria-label="Port groups" variant="compact" borders={false} style={DRAWER_TABLE_STYLE}>
        <Thead>
            <Tr>
                <Th modifier="wrap">Owner type</Th>
                <Th modifier="wrap">Owner</Th>
                <Th modifier="wrap">Network</Th>
                <Th modifier="wrap">ACLs</Th>
            </Tr>
        </Thead>
        <Tbody>
            {groups.map((group) => {
                const owner = ownerOf(group.externalIds);
                const qualifiers = ownerQualifiers(owner);
                return (
                    <Tr key={group.uuid} data-testid={`port-group-${group.uuid}`}>
                        <Td dataLabel="Owner type" modifier="wrap">{describeOwner(owner, roleOf).kind}</Td>
                        <Td dataLabel="Owner" modifier="breakWord">
                            <span title={`@${group.name}`}><OwnerName owner={owner} roleOf={roleOf} /></span>
                            {qualifiers && <span style={SUBTLE_TEXT}> ({qualifiers})</span>}
                        </Td>
                        <Td dataLabel="Network" modifier="wrap"><OwnerNetwork owner={owner} /></Td>
                        <Td dataLabel="ACLs">{index.aclsByPortGroup.get(group.uuid)?.length ?? 0}</Td>
                    </Tr>
                );
            })}
        </Tbody>
    </Table>
    </DrawerTableWrap>
);

/**
 * The policy on one port, in the Ports tab's expanded row: the port groups it
 * is a member of and the ACLs that apply to it (those of its groups plus the
 * ones set on the switch), in evaluation order per direction. Bounded by the
 * port, not by the cluster; the full tables belong to the construct detail
 * page.
 */
const PortPolicy: React.FC<{
    port: LadderPort;
    policy: PolicyState;
    databaseNode?: string;
    detailHref?: DetailHref;
}> = ({ port, policy, databaseNode, detailHref }) => {
    if (policy.status === 'none') return null;
    if (policy.status !== 'ready') {
        return (
            <div className="pf-u-mt-sm" data-testid="port-policy">
                <strong>Port groups:</strong>{' '}
                <span style={SUBTLE_TEXT}>not collected yet</span>
                {policy.status === 'loading' && <> <Spinner size="sm" aria-label="Loading port groups" /></>}
                {policy.status === 'absent' && policy.error && (
                    <div style={SUBTLE_TEXT}>Policy rows failed to load: {policy.error}</div>
                )}
            </div>
        );
    }

    const { index, database } = policy;
    const zonePort = zoneRowFor(database.logicalSwitchPorts, port);
    if (!zonePort) {
        // Cluster view: the port lives in another node's zone, and a zone's
        // port groups list only its own ports.
        return (
            <div className="pf-u-mt-sm" data-testid="port-policy">
                <strong>Port groups:</strong>{' '}
                <span style={SUBTLE_TEXT}>
                    this port is not in {databaseNode ? `node ${databaseNode}'s` : 'this'} zone; open its
                    node's view to see its port groups and ACLs
                </span>
            </div>
        );
    }

    const roleOf = networkRoleResolverFor(database);
    const { groups, acls } = policyForPort(index, zonePort.uuid);
    const shown = acls.slice(0, MAX_PORT_ACLS);
    const showTier = new Set(acls.map((applied) => applied.acl.tier)).size > 1;

    return (
        <div className="pf-u-mt-md" data-testid="port-policy">
            <div><strong>Port groups ({groups.length})</strong></div>
            {groups.length === 0 ? (
                <div style={SUBTLE_TEXT}>This port is in no port group.</div>
            ) : (
                <PortGroupTable groups={groups} index={index} roleOf={roleOf} />
            )}
            <div className="pf-u-mt-sm">
                <strong>ACLs that apply ({acls.length})</strong>
                {detailHref && acls.length > 0 && (
                    <>
                        {' '}
                        <Link to={detailHref('policy', { port: port.name })} data-testid="port-acls-link">
                            ACLs for this port
                        </Link>
                    </>
                )}
            </div>
            {acls.length === 0 ? (
                <div style={SUBTLE_TEXT}>No ACL applies to this port.</div>
            ) : (
                <DrawerTableWrap>
                <Table aria-label="ACLs that apply to the port" variant="compact" borders={false} style={DRAWER_TABLE_STYLE}>
                    <Thead>
                        <Tr>
                            <Th modifier="wrap">Priority</Th>
                            <Th modifier="wrap">Direction</Th>
                            <Th modifier="wrap">Action</Th>
                            <Th modifier="wrap">Owner</Th>
                            <Th modifier="wrap">Match</Th>
                        </Tr>
                    </Thead>
                    <Tbody>
                        {shown.map(({ acl, group }) => {
                            const owner = ownerOf(acl.externalIds);
                            const description = describeOwner(owner, roleOf);
                            const qualifiers = ownerQualifiers(owner);
                            return (
                                <Tr key={acl.uuid} data-testid={`port-acl-${acl.uuid}`}>
                                    <Td dataLabel="Priority">
                                        {acl.priority}
                                        {showTier && <div style={SUBTLE_TEXT}>tier {acl.tier}</div>}
                                    </Td>
                                    <Td dataLabel="Direction" modifier="wrap">
                                        <span>
                                            {acl.direction}
                                            {DIRECTION_HINTS[acl.direction] && (
                                                <InfoPopover subject={acl.direction} hint={DIRECTION_HINTS[acl.direction]} />
                                            )}
                                        </span>
                                    </Td>
                                    <Td dataLabel="Action">
                                        <Label isCompact color={ACTION_COLORS[acl.action] ?? 'grey'}>{acl.action}</Label>
                                    </Td>
                                    <Td dataLabel="Owner" modifier="breakWord">
                                        <span title={acl.name}>
                                            {description.kind} <OwnerName owner={owner} roleOf={roleOf} />
                                        </span>
                                        {qualifiers && <div style={SUBTLE_TEXT}>{qualifiers}</div>}
                                        {!group && <div style={SUBTLE_TEXT}>set on the switch</div>}
                                    </Td>
                                    <Td dataLabel="Match" modifier="breakWord">
                                        <code style={WRAP_ANYWHERE}>{acl.match}</code>
                                        <MatchReferences acl={acl} index={index} roleOf={roleOf} />
                                    </Td>
                                </Tr>
                            );
                        })}
                    </Tbody>
                </Table>
                </DrawerTableWrap>
            )}
            {acls.length > shown.length && (
                <div data-testid="port-acl-cap">… and {acls.length - shown.length} more</div>
            )}
        </div>
    );
};

/** Long identifiers (MACs, IPs, OVN names, matches) break anywhere rather
 * than widen the drawer. */
export const WRAP_ANYWHERE: React.CSSProperties = { overflowWrap: 'anywhere' };

/**
 * A drawer table's scroll boundary: any width the cells still cannot give up
 * scrolls here, inside the drawer body, instead of widening the panel and
 * pushing the page sideways (ovn-recon-dp7.5).
 */
const DrawerTableWrap: React.FC<{ children: React.ReactNode }> = ({ children }) => (
    <div className="ovn-drawer-table-wrap" style={{ maxWidth: '100%', minWidth: 0, overflowX: 'auto' }}>
        {children}
    </div>
);

/**
 * Drawer tables run in a few hundred pixels; PatternFly's default 16px/24px
 * cell insets alone cost a five-column ACL table 200px. Halving them keeps
 * the tables, and the port's policy nested in an expanded row, inside the
 * drawer (ovn-recon-dp7.5).
 */
const DRAWER_TABLE_STYLE = {
    '--pf-v6-c-table--cell--Padding--base': 'var(--pf-t--global--spacer--sm)',
    '--pf-v6-c-table--cell--first-last-child--PaddingInline': 'var(--pf-t--global--spacer--xs)',
} as React.CSSProperties;

/** One `<code>` entry per line, or a dash when the set is empty. */
const CodeLines: React.FC<{ items?: string[] }> = ({ items }) =>
    items && items.length > 0 ? (
        <>
            {items.map((item, index) => <div key={`${index}:${item}`}><code style={WRAP_ANYWHERE}>{item}</code></div>)}
        </>
    ) : (
        <span style={{ color: 'var(--pf-t--global--text--color--subtle)' }}>—</span>
    );

const PortName: React.FC<{ port: LadderPort }> = ({ port }) =>
    port.namespace && port.pod ? (
        <PodLink namespace={port.namespace} pod={port.pod} title={port.name}>
            {port.namespace}/<wbr />{port.pod}
        </PodLink>
    ) : (
        <code>{port.name}</code>
    );

/**
 * Port types whose `up` ovn-northd leaves false whether or not the port works: no chassis
 * binds a localnet or localport port, and northd sets `up` only from a chassis binding
 * (ovn-recon-khy.16; the collector's MCP tools apply the same rule in `port_state.go`).
 */
const UP_NEVER_SET_TYPES = new Set(['localnet', 'localport']);

const NO_UP_STATE_TITLE = 'OVN reports no up state for this port type: no chassis binds it. '
    + 'This is not a fault. A localnet port works on a node whose bridge mappings hold its physical network.';

/** northd's binding state plus an explicit administrative disable. */
const PortState: React.FC<{ row: LogicalSwitchPortRow }> = ({ row }) => {
    const noUpState = UP_NEVER_SET_TYPES.has(row.type ?? '');
    return (
    <>
        {noUpState && (
            <span title={NO_UP_STATE_TITLE} style={{ color: 'var(--pf-t--global--text--color--subtle)' }}>Not applicable</span>
        )}
        {!noUpState && row.up === true && <Label isCompact color="green">Up</Label>}
        {!noUpState && row.up === false && <Label isCompact color="grey">Down</Label>}
        {!noUpState && row.up === undefined && <span style={{ color: 'var(--pf-t--global--text--color--subtle)' }}>—</span>}
        {row.enabled === false && <> <Label isCompact color="red">Disabled</Label></>}
    </>
    );
};

/**
 * The first thing an expanded port shows: one line per fact, term left and
 * value right, so the policy below starts within the first screen. Port
 * security and the requested chassis live here rather than as table columns,
 * which kept the table wider than the drawer (ovn-recon-dp7.5).
 */
const PortSummary: React.FC<{
    port: LadderPort;
    row: LogicalSwitchPortRow;
    nodeForChassis?: (chassis: string) => string | undefined;
    nodeHref?: (node: string) => string;
}> = ({ port, row, nodeForChassis, nodeHref }) => {
    const requestedChassis = row.options?.['requested-chassis'];
    return (
        <DescriptionList isHorizontal isCompact isFluid data-testid="port-summary" aria-label="Port summary">
            <DescriptionListGroup>
                <DescriptionListTerm>Addresses</DescriptionListTerm>
                <DescriptionListDescription><CodeLines items={row.addresses} /></DescriptionListDescription>
            </DescriptionListGroup>
            <DescriptionListGroup>
                <DescriptionListTerm>Port security</DescriptionListTerm>
                <DescriptionListDescription><CodeLines items={row.portSecurity} /></DescriptionListDescription>
            </DescriptionListGroup>
            <DescriptionListGroup>
                <DescriptionListTerm>State</DescriptionListTerm>
                <DescriptionListDescription><PortState row={row} /></DescriptionListDescription>
            </DescriptionListGroup>
            <DescriptionListGroup>
                <DescriptionListTerm>Requested chassis</DescriptionListTerm>
                <DescriptionListDescription>
                    {requestedChassis ? (
                        <ChassisName chassisName={requestedChassis} nodeForChassis={nodeForChassis} nodeHref={nodeHref} />
                    ) : (
                        <span style={SUBTLE_TEXT}>—</span>
                    )}
                </DescriptionListDescription>
            </DescriptionListGroup>
            {port.namespace && port.pod && (
                <DescriptionListGroup>
                    <DescriptionListTerm>OVN name</DescriptionListTerm>
                    <DescriptionListDescription><code style={WRAP_ANYWHERE}>{port.name}</code></DescriptionListDescription>
                </DescriptionListGroup>
            )}
        </DescriptionList>
    );
};

/** The port's raw NB row, folded away until asked for: it answers "what did
 * OVN store?", not "what applies to this pod?" (ovn-recon-dp7.5). */
const RawPortRow: React.FC<{ uuid: string; row: LogicalSwitchPortRow }> = ({ uuid, row }) => {
    const isDarkTheme = useIsDarkTheme();
    const [isOpen, setIsOpen] = React.useState(false);
    const rawJson = JSON.stringify(row, null, 2);
    const editorHeight = `${Math.min(400, 24 + rawJson.split('\n').length * 19)}px`;
    return (
        <div className="pf-u-mt-sm" data-testid="port-raw">
            <Button
                variant="link"
                isInline
                aria-expanded={isOpen}
                aria-controls={`port-raw-${uuid}`}
                onClick={() => setIsOpen((open) => !open)}
            >
                {isOpen ? 'Hide raw row' : 'Show raw row'}
            </Button>
            {isOpen && (
                <div id={`port-raw-${uuid}`} className="pf-u-mt-sm">
                    <CodeEditor
                        isDarkTheme={isDarkTheme}
                        isReadOnly
                        code={rawJson}
                        language={Language.json}
                        height={editorHeight}
                    />
                </div>
            )}
        </div>
    );
};

const MAC_ADDRESS = /^[0-9a-f]{2}(:[0-9a-f]{2}){5}$/i;

/**
 * What the table row shows of a port's addresses: the IPs, one per line,
 * without the leading MAC that every entry repeats (the expanded summary
 * keeps the full entries). Keywords such as "router" or "unknown" pass
 * through as they are.
 */
export const rowAddresses = (addresses?: string[]): string[] =>
    (addresses ?? []).flatMap((entry) => {
        const [first, ...rest] = entry.trim().split(/\s+/);
        return MAC_ADDRESS.test(first) && rest.length > 0 ? rest : [entry];
    });

const vmText = (vm: LauncherVm): string => `${vm.namespace}/${vm.name}`;

const portMatches = (port: LadderPort, query: string, vm?: LauncherVm): boolean => {
    if (port.name.toLowerCase().includes(query)) return true;
    if (port.namespace && port.pod && `${port.namespace}/${port.pod}`.toLowerCase().includes(query)) return true;
    if (vm && `vm ${vmText(vm)}`.toLowerCase().includes(query)) return true;
    return (port.row.addresses ?? []).some((address) => address.toLowerCase().includes(query));
};

/** Rows per page of the Ports table on the detail page. */
const PAGE_ROWS = 50;
const PAGE_ROW_CHOICES = [20, 50, 100];

/**
 * Every Logical_Switch_Port on a switch as a filterable table, each row
 * expandable to the port's summary, policy and raw NB row. Ports stay in the
 * drawer: they are not ladder constructs and do not move the ladder selection
 * (e2b.4 decision 3). Keyed by construct uuid from the parent so expansion and
 * filters reset when a different construct is selected. On the detail page
 * the same table runs at full width, paginated, with its filter in the URL.
 */
export const PortsBody: React.FC<DrawerBodyProps> = ({
    construct,
    database,
    databaseNode,
    nodeForChassis,
    nodeHref,
    policy,
    detailHref,
    surface = 'drawer',
    query,
    onQueryChange,
    focusPort,
    onPortToggle,
}) => {
    const isPage = surface === 'page';

    // Raw rows come from the representative node's database (cluster view:
    // the first zone the construct appears in, the Config tab's rule), falling
    // back to the row the model carried for ports that zone does not hold.
    const rawRowFor = React.useMemo(() => {
        const byUuid = new Map((database?.logicalSwitchPorts ?? []).map((row) => [row.uuid, row]));
        const byName = new Map((database?.logicalSwitchPorts ?? []).map((row) => [row.name, row]));
        return (port: LadderPort): LogicalSwitchPortRow =>
            byUuid.get(port.uuid) ?? byName.get(port.name) ?? port.row;
    }, [database]);

    const portByUuid = React.useMemo(
        () => new Map(construct.ports.map((port) => [port.uuid, port])),
        [construct.ports],
    );
    const focusKey = focusPort ? construct.ports.find((port) => port.name === focusPort)?.uuid : undefined;

    // A row reads as its VM once that is known, so the filter and the sort follow.
    const vmOf = useLauncherVmLookup(construct.ports.some((port) => isLauncherPodName(port.pod)));
    const vmOfPort = (port: LadderPort) => vmOf(port.namespace, port.pod);

    // Four columns fit the default drawer; port security and the requested
    // chassis are in the expanded row's summary (ovn-recon-dp7.5).
    const columns: RuleColumn<LadderPort>[] = [
        {
            key: 'name',
            title: 'Name',
            cell: (port) => <PortName port={port} />,
            sortValue: (port) => {
                const vm = vmOfPort(port);
                if (vm) return vmText(vm);
                return port.namespace && port.pod ? `${port.namespace}/${port.pod}` : port.name;
            },
            headerModifier: 'wrap',
            modifier: 'breakWord',
        },
        {
            key: 'type',
            title: 'Type',
            cell: (port) => switchPortTypeLabel(port.row),
            sortValue: (port) => switchPortTypeLabel(port.row),
            headerModifier: 'wrap',
            modifier: 'fitContent',
        },
        {
            key: 'addresses',
            title: 'Addresses',
            cell: (port) => <CodeLines items={rowAddresses(port.row.addresses)} />,
            headerModifier: 'wrap',
            modifier: 'fitContent',
        },
        {
            key: 'up',
            title: 'Up',
            cell: (port) => <PortState row={port.row} />,
            headerModifier: 'wrap',
            modifier: 'fitContent',
        },
    ];

    // On the page, with the policy section at hand: how many port groups and
    // ACLs each port has in this zone (decision 9). Absent otherwise.
    if (isPage && policy.status === 'ready') {
        const { index, database: policyDatabase } = policy;
        const countsFor = (port: LadderPort) => {
            const zonePort = zoneRowFor(policyDatabase.logicalSwitchPorts, port);
            return zonePort ? portPolicyCounts(index, zonePort.uuid) : undefined;
        };
        columns.push(
            {
                key: 'groups',
                title: 'Port groups',
                cell: (port) => countsFor(port)?.groups ?? <span style={SUBTLE_TEXT}>—</span>,
                sortValue: (port) => countsFor(port)?.groups ?? -1,
                headerModifier: 'wrap',
                modifier: 'fitContent',
            },
            {
                key: 'acls',
                title: 'ACLs',
                cell: (port) => countsFor(port)?.acls ?? <span style={SUBTLE_TEXT}>—</span>,
                sortValue: (port) => countsFor(port)?.acls ?? -1,
                headerModifier: 'wrap',
                modifier: 'fitContent',
            },
        );
    }

    const caption = (shown: number, total: number) => {
        const parts: React.ReactNode[] = [];
        if (shown < total) parts.push(`${shown} of ${total} ports`);
        if (databaseNode) parts.push(`Logical_Switch_Port rows from node ${databaseNode}`);
        const fullPage = !isPage && detailHref ? <Link to={detailHref('ports')}>{OPEN_FULL_PAGE}</Link> : null;
        if (parts.length === 0 && !fullPage) return null;
        return (
            <span style={SUBTLE_TEXT}>
                {parts.join(' · ')}
                {fullPage && (
                    <>
                        {parts.length > 0 ? ' · ' : ''}
                        {fullPage}
                    </>
                )}
            </span>
        );
    };

    return (
        <RuleTable<LadderPort>
            ariaLabel="Switch ports"
            columns={columns}
            rows={construct.ports}
            rowKey={(port) => port.uuid}
            rowTestId={(uuid) => `port-row-${uuid}`}
            filter={{
                ariaLabel: 'Filter ports',
                placeholder: (total) => `Filter ${total} ports`,
                matches: (port, text) => portMatches(port, text, vmOfPort(port)),
                value: query,
                onChange: onQueryChange,
            }}
            facets={[
                {
                    key: 'type',
                    ariaLabel: 'Filter by port type',
                    allLabel: (total) => `All types (${total})`,
                    valueOf: (port) => switchPortTypeLabel(port.row),
                },
            ]}
            summary={({ shown, total }) => caption(shown, total)}
            emptyMessage={{ none: 'No ports on this switch.', noMatch: 'No ports match.' }}
            tableStyle={isPage ? undefined : DRAWER_TABLE_STYLE}
            pageSize={isPage ? PAGE_ROWS : undefined}
            perPageOptions={isPage ? PAGE_ROW_CHOICES : undefined}
            focusKey={isPage ? focusKey : undefined}
            onToggleRow={(uuid, expanded) => {
                const port = portByUuid.get(uuid);
                if (port) onPortToggle?.(port.name, expanded);
            }}
            expandedContent={(port) => (
                // Summary, then policy, then the raw row on request: the order
                // answers "what applies to this pod?" first (ovn-recon-dp7.5).
                // Zero width plus a full minimum: the details fill the row but
                // add nothing to the table's own minimum width, so nested
                // tables cannot widen it.
                <div style={{ width: 0, minWidth: '100%' }}>
                    <PortSummary port={port} row={port.row} nodeForChassis={nodeForChassis} nodeHref={nodeHref} />
                    <PortPolicy port={port} policy={policy} databaseNode={databaseNode} detailHref={detailHref} />
                    <RawPortRow uuid={port.uuid} row={rawRowFor(port)} />
                </div>
            )}
        />
    );
};

/**
 * The Services tab: the load balancers a switch or router sees, one row per
 * Service, split into what is set on this node and what is shared
 * cluster-wide (ServiceTables.tsx, ovn-recon-dp7.6). Keyed by construct uuid
 * from the parent so filters, sections and expansion reset on a different
 * construct.
 */
export const ServicesBody: React.FC<DrawerBodyProps> = ({
    services,
    databaseNode,
    surface = 'drawer',
    query,
    onQueryChange,
}) => {
    if (services.status !== 'ready') {
        return services.status === 'loading' ? (
            <div><Spinner size="md" aria-label="Loading services" /> Loading services…</div>
        ) : (
            <div style={SUBTLE_TEXT}>Load balancer rows were not collected for this node.</div>
        );
    }

    const summary = summarizeAttachment(services.attachment);
    if (summary.total === 0) {
        return (
            <>
                <div data-testid="services-empty">{attachmentSummaryText(summary)}.</div>
                <div className="pf-u-mt-sm" style={SUBTLE_TEXT}>
                    No Service VIP is programmed here, so workloads behind this construct do not reach
                    ClusterIP Services through it.
                </div>
            </>
        );
    }

    return (
        <ServicesView
            attachment={services.attachment}
            database={services.database}
            databaseNode={databaseNode}
            surface={surface}
            query={query}
            onQueryChange={onQueryChange}
        />
    );
};

/**
 * The logical pages' default drawer width. A switch shows five tabs (about
 * 430px of tab strip) and the Ports table; a third of the page at 1400px
 * leaves about 340px, which overflowed the strip into scroll arrows. Half
 * fits both; the drawer stays resizable (ovn-recon-dp7.5).
 */
export const LOGICAL_DRAWER_WIDTH = 'width_50' as const;

type ConstructTabId = 'overview' | 'relationships' | 'ports' | 'services' | 'config';

const CONSTRUCT_TABS: ReadonlyArray<{ id: ConstructTabId; title: string }> = [
    { id: 'overview', title: 'Overview' },
    { id: 'relationships', title: 'Relationships' },
    { id: 'ports', title: 'Ports' },
    { id: 'services', title: 'Services' },
    { id: 'config', title: 'Config' },
];

/** Only switches carry Logical_Switch_Ports; routers keep three tabs (LRPs
 * are out of scope for the Ports tab). */
export const hasPortsTab = (construct: LadderConstruct): boolean =>
    ovnKindFor(construct).table === 'Logical_Switch';

/** A switch or router that attaches a load balancer or a load balancer
 * group, even an empty one: the constructs the Services tab is about. */
export const hasLoadBalancerAttachment = (construct: LadderConstruct): boolean =>
    (construct.kind === 'router' || construct.kind === 'switch') &&
    construct.loadBalancerCount + construct.loadBalancerGroupCount > 0;

/** A switch: the construct whose ports port groups and ACLs apply to. */
export const hasPolicyAttachment = (construct: LadderConstruct): boolean => hasPortsTab(construct);

/** The optional snapshot sections the drawer renders. They travel in one
 * request, so hopping between a switch and a router refetches nothing. */
const DRAWER_SECTIONS: readonly SnapshotSection[] = ['policy', 'services'];
const NO_SECTIONS: readonly SnapshotSection[] = [];

/**
 * Resolve the construct's load balancers from the services section and the
 * zone's policy indexes from the policy section. The ladder pages fetch
 * without sections, so they normally arrive through a second request to the
 * node `database` came from (the representative zone on the cluster view),
 * issued when a construct that needs one is selected; a database that already
 * carries a section is used as is.
 */
const useDrawerSections = ({
    construct,
    database,
    databaseNode,
    sectionsRefreshKey,
}: ConstructDrawerBodyProps): { services: ServicesState; policy: PolicyState } => {
    const wantsServices = hasLoadBalancerAttachment(construct);
    const wantsPolicy = hasPolicyAttachment(construct);
    const carriedServices = hasServicesSection(database) ? database : undefined;
    const carriedPolicy = hasPolicySection(database) ? database : undefined;
    const needsFetch = (wantsServices && !carriedServices) || (wantsPolicy && !carriedPolicy);
    const fetched = useOptionalSections(
        needsFetch ? databaseNode : undefined,
        needsFetch ? DRAWER_SECTIONS : NO_SECTIONS,
        sectionsRefreshKey,
    );
    return useSectionStates(construct, database, fetched, { services: wantsServices, policy: wantsPolicy });
};

/**
 * The services and policy states for a construct, from a database that may
 * already carry the sections (`carried`) and the result of a section request
 * (`fetched`). Shared by the drawer and the construct detail page, which
 * requests the sections per tab.
 */
export const useSectionStates = (
    construct: LadderConstruct,
    carried: LogicalDatabase | null | undefined,
    fetched: OptionalSectionsState,
    wants: { services: boolean; policy: boolean },
): { services: ServicesState; policy: PolicyState } => {
    const servicesDatabase = (hasServicesSection(carried) ? carried : undefined) ?? fetched.database;
    const policyDatabase = (hasPolicySection(carried) ? carried : undefined) ?? fetched.database;
    const wantsServices = wants.services;
    const wantsPolicy = wants.policy;

    const services = React.useMemo<ServicesState>(() => {
        if (!wantsServices) return { status: 'none' };
        const attachment = loadBalancersFor(construct, servicesDatabase);
        if (attachment && servicesDatabase) return { status: 'ready', attachment, database: servicesDatabase };
        if (fetched.loading) return { status: 'loading' };
        return { status: 'absent', error: fetched.error };
    }, [wantsServices, construct, servicesDatabase, fetched.loading, fetched.error]);

    const policy = React.useMemo<PolicyState>(() => {
        if (!wantsPolicy) return { status: 'none' };
        if (hasPolicySection(policyDatabase)) {
            return {
                status: 'ready',
                index: policyIndexFor(policyDatabase),
                database: policyDatabase,
                switchUuid: zoneRowFor(policyDatabase.logicalSwitches, construct)?.uuid,
            };
        }
        if (fetched.loading) return { status: 'loading' };
        return { status: 'absent', error: fetched.error };
    }, [wantsPolicy, construct, policyDatabase, fetched.loading, fetched.error]);

    return { services, policy };
};

/**
 * The selected construct's findings: the page's, plus the section rules' over the
 * policy section the drawer loaded (a ladder snapshot carries no sections).
 * Undefined when the page passes no findings.
 */
export const useDrawerFindings = (
    { findings, hideInfo, construct, databaseNode }: Pick<ConstructDrawerBodyProps, 'findings' | 'hideInfo' | 'construct' | 'databaseNode'>,
    policy: PolicyState,
): Finding[] | undefined => {
    const sectionFindings = useSectionFindings(
        findings !== undefined && policy.status === 'ready' ? policy.database : undefined,
        databaseNode,
    );
    return React.useMemo(
        () => (findings === undefined
            ? undefined
            : visibleFindings(constructFindings([findings, sectionFindings], construct, databaseNode), Boolean(hideInfo))),
        [findings, sectionFindings, construct, databaseNode, hideInfo],
    );
};

/**
 * Rendered directly under the page's DrawerHead. The tab strip sits flush
 * against the panel edges and only the tab content is padded, the same
 * structure as the physical drawer (ovn-recon-mow); wrapping the whole thing
 * in a padded body inset the strip and made the two drawers read differently.
 */
const ConstructDrawerBody: React.FC<ConstructDrawerBodyProps & {
    /**
     * The identity header (ovn-recon-dp7.1): the name, kind, state and
     * context chips, above the tabs. Default on; a page whose DrawerHead
     * renders the same DrawerIdentity turns it off.
     */
    showIdentity?: boolean;
}> = ({ showIdentity = true, ...props }) => {
    // The active tab survives selection changes — hopping between constructs
    // via the Relationships tab must keep you on Relationships, matching the
    // physical drawer. A freshly opened drawer starts at Overview because the
    // component mounts anew (the pages unmount it when nothing is selected).
    const [activeTab, setActiveTab] = React.useState<ConstructTabId>('overview');
    const { services, policy } = useDrawerSections(props);
    // Hopping from a switch's Ports tab to a router (via Relationships) lands
    // on Overview; the stored choice is kept so a hop back to a switch returns
    // to Ports. The Services tab follows the same rule: it shows on a switch
    // or router that attaches load balancers, once the services section is
    // loading or loaded, and not at all when the collector did not deliver it.
    const showPorts = hasPortsTab(props.construct);
    const showServices = services.status === 'ready' || services.status === 'loading';
    const tabs = CONSTRUCT_TABS.filter(
        (tab) => (tab.id !== 'ports' || showPorts) && (tab.id !== 'services' || showServices),
    );
    const effectiveTab: ConstructTabId =
        (activeTab === 'ports' && !showPorts) || (activeTab === 'services' && !showServices) ? 'overview' : activeTab;
    const bodyProps: DrawerBodyProps = { ...props, services, policy };
    const findings = useDrawerFindings(props, policy);

    // One read of what the console has loaded, shared by every link below
    // (ovn-recon-zdt.4): owners, networks, pods and Services all resolve
    // through the link-out registry.
    return (
        <LinkOutProvider>
            {showIdentity && (
                <div className="pf-u-px-lg pf-u-pb-sm" data-testid="construct-identity">
                    <DrawerIdentity
                        headingLevel="h3"
                        icon={roleIcon(props.construct.role)}
                        {...constructIdentity(props.construct, props.nodeHref)}
                    />
                </div>
            )}
            <DrawerTabStrip<ConstructTabId>
                tabs={tabs}
                activeKey={effectiveTab}
                onSelect={setActiveTab}
                aria-label="Construct details"
            />
            <DrawerPanelBody>
                {effectiveTab === 'overview' && (
                    <>
                        {findings && <FindingsSection findings={findings} />}
                        <OverviewBody {...bodyProps} />
                    </>
                )}
                {effectiveTab === 'relationships' && <RelationshipsBody {...props} />}
                {effectiveTab === 'ports' && <PortsBody key={props.construct.uuid} {...bodyProps} />}
                {effectiveTab === 'services' && <ServicesBody key={props.construct.uuid} {...bodyProps} />}
                {effectiveTab === 'config' && <ConfigBody {...bodyProps} />}
            </DrawerPanelBody>
        </LinkOutProvider>
    );
};

export default ConstructDrawerBody;
