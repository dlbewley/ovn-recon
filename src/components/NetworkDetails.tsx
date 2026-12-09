import * as React from 'react';
import { Link } from 'react-router';
import {
    Alert,
    Button,
    Card,
    CardBody,
    CardTitle,
    EmptyState,
    EmptyStateBody,
    Label,
    PageSection,
    Spinner,
} from '@patternfly/react-core';
import { Table, Tbody, Td, Th, Thead, Tr } from '@patternfly/react-table';
import { DocumentTitle, K8sResourceCommon, useK8sModel, useK8sWatchResource } from '@openshift-console/dynamic-plugin-sdk';

import { evaluatePhysical, findingsForNetwork } from '../insights';
import { useBgpSources } from './useBgpSources';
import type { ClusterNetworkInputs, Finding } from '../insights';


import { FactList, ProvenanceLabel } from '../topology/facts';
import {
    ClusterUserDefinedNetwork,
    NetworkAttachmentDefinition,
    NodeNetworkState,
    RouteAdvertisements,
    UserDefinedNetwork,
} from '../types';
import {
    buildPlacement,
    NetworkAddress,
    networkConditions,
    networkCreationFailure,
    NetworkInputs,
    NetworkMasqueradeContext,
    networkPath,
    NetworkRecord,
    networkSummaryFacts,
    NetworkWorkloads,
    Placement,
    PlacementRow,
    PlacementUplink,
    placementSummary,
    placementWorkloadsNote,
    placementWorkloadsText,
} from './networkPageModel';
import { clusterDefaultNetworkText, nodeNetworkStateUnavailableText } from './clusterDefaultNetwork';
import { networksPath, nodePhysicalPath } from '../routes';
import { networkDisplayName, networkNotFoundText, networkScopeState } from './networkScopeModel';
import { useNetworkWorkloads } from './useNetworkWorkloads';
import { useOvnCollectorFeatureGate } from './useOvnCollectorFeatureGate';
import { rememberedCollectorSnapshot } from './collectorApi';

/**
 * The network pages (ovn-recon-nfs.1, nfs.2): a list of every CUDN, UDN and NAD-only
 * network at /ovn-recon/networks, and one page per network with its spec summary and
 * a per-node placement matrix. One module serves all four routes and reads which one
 * from the path. Everything shown is worked out in networkPageModel.ts. The explorer
 * shell now draws these URLs itself (the Networks tab, and `NetworkExplorerBody` under
 * its network scope, ovn-recon-gbr.6), so the default export is no longer routed; it
 * goes with ovn-recon-gbr.10.
 */

const GVK = {
    nns: { group: 'nmstate.io', version: 'v1beta1', kind: 'NodeNetworkState' },
    cudn: { group: 'k8s.ovn.org', version: 'v1', kind: 'ClusterUserDefinedNetwork' },
    udn: { group: 'k8s.ovn.org', version: 'v1', kind: 'UserDefinedNetwork' },
    nad: { group: 'k8s.cni.cncf.io', version: 'v1', kind: 'NetworkAttachmentDefinition' },
    ra: { group: 'k8s.ovn.org', version: 'v1', kind: 'RouteAdvertisements' },
};

type Gvk = (typeof GVK)[keyof typeof GVK];

const EMPTY: unknown[] = [];

const subtle: React.CSSProperties = { color: 'var(--pf-t--global--text--color--subtle)' };

const KIND_LABEL: Record<NetworkRecord['kind'], string> = {
    cudn: 'ClusterUserDefinedNetwork',
    udn: 'UserDefinedNetwork',
    nad: 'NetworkAttachmentDefinition',
};

/** The Summary's term column: wide enough for its longest term on one line. */
const SUMMARY_TERM_WIDTH = '16rem';

export interface Watched<T> {
    data: T[];
    loaded: boolean;
    /** False when the cluster does not serve the kind. */
    available: boolean;
    error?: string;
}

/**
 * A list watch gated on its model: a kind the cluster does not serve (nmstate not
 * installed, an OVN-Kubernetes without UDNs) is not watched at all, and reads as empty
 * and loaded once the model lookup settles.
 */
const useGatedList = <T extends K8sResourceCommon>(gvk: Gvk): Watched<T> => {
    const [model, inFlight] = useK8sModel(gvk);
    const resource = React.useMemo(
        () => (model ? { groupVersionKind: gvk, isList: true } : null),
        [model, gvk],
    );
    const [data, loaded, error] = useK8sWatchResource<T[]>(resource);
    const available = Boolean(model);
    const settled = !inFlight && (!model || loaded || Boolean(error));
    const message = error ? ((error as Error).message || String(error)) : undefined;
    // One object per change, so the memoised findings and placement below are not
    // recomputed on every render.
    return React.useMemo(() => ({
        data: data ?? (EMPTY as T[]),
        loaded: settled,
        available,
        error: message,
    }), [data, settled, available, message]);
};

const StatusConditions: React.FC<{ record: NetworkRecord }> = ({ record }) => {
    const conditions = networkConditions(record);
    if (conditions.length === 0) return null;
    return (
        <Table aria-label="Status conditions" variant="compact" data-testid="network-conditions">
            <Thead>
                <Tr>
                    <Th>Condition</Th>
                    <Th>Status</Th>
                    <Th>Reason</Th>
                    <Th>Message</Th>
                </Tr>
            </Thead>
            <Tbody>
                {conditions.map((condition) => (
                    <Tr key={condition.type}>
                        <Td dataLabel="Condition">{condition.type}</Td>
                        <Td dataLabel="Status">{condition.status}</Td>
                        <Td dataLabel="Reason">{condition.reason ?? ''}</Td>
                        <Td dataLabel="Message">{condition.message ?? ''}</Td>
                    </Tr>
                ))}
            </Tbody>
        </Table>
    );
};

/**
 * A network-scope finding, as the findings engine wrote it. A plain rendering until the
 * shared finding component of ovn-recon-7i6.1 exists.
 */
const NetworkFinding: React.FC<{ finding: Finding }> = ({ finding }) => (
    <Alert
        variant={finding.severity === 'warning' ? 'warning' : 'info'}
        isInline
        title={finding.summary}
        data-testid={`network-finding-${finding.ruleId}`}
        className="pf-v6-u-mb-sm"
    >
        <ul className="pf-v6-c-list">
            {finding.evidence.map((evidence) => (
                <li key={evidence.fact}>
                    {evidence.fact}
                    {evidence.inferred && <ProvenanceLabel provenance="inferred" hint={evidence.inferred} />}
                </li>
            ))}
        </ul>
        <p className="pf-v6-u-mt-sm">{finding.remedy.text}</p>
    </Alert>
);

/**
 * A network OVN-Kubernetes did not create, said first: until NetworkCreated turns True
 * the rest of the page describes a spec, not a network.
 */
const CreationFailure: React.FC<{ record: NetworkRecord }> = ({ record }) => {
    const failure = networkCreationFailure(record);
    if (!failure) return null;
    return (
        <Alert
            variant="danger"
            isInline
            title={`This network was not created${failure.reason ? `: ${failure.reason}` : ''}`}
            data-testid="network-not-created"
            className="pf-v6-u-mb-sm"
        >
            <p>{failure.message || 'The NetworkCreated condition is False and gives no message.'}</p>
        </Alert>
    );
};

const uplinkText = (uplink: PlacementUplink): string =>
    [
        `${uplink.name} (${uplink.type})`,
        uplink.state,
        uplink.mtu ? `MTU ${uplink.mtu}` : undefined,
    ].filter(Boolean).join(', ');

const Uplinks: React.FC<{ uplinks: PlacementUplink[] }> = ({ uplinks }) => {
    if (uplinks.length === 0) return <span style={subtle}>-</span>;
    return (
        <>
            {uplinks.map((uplink) => (
                <div key={uplink.name}>
                    {uplinkText(uplink)}
                    {uplink.lldp && (
                        <div style={subtle}>LLDP: {uplink.lldp.join('; ')}</div>
                    )}
                </div>
            ))}
        </>
    );
};

const StatusCell: React.FC<{ row: PlacementRow }> = ({ row }) => (
    <>
        <Label isCompact color={row.status === 'wired' ? 'green' : 'grey'}>
            {row.status === 'wired' ? 'Wired' : 'Not wired'}
        </Label>
        <div style={subtle}>{row.reason}</div>
    </>
);

const ViewLinks: React.FC<{ row: PlacementRow; showLogical: boolean }> = ({ row, showLogical }) => (
    <>
        <Link to={row.physicalPath}>Physical</Link>
        {showLogical && (
            <>
                {' · '}
                <Link to={row.logicalPath}>Logical</Link>
            </>
        )}
        {row.gatewayRouter && (
            <>
                {' · '}
                <Link
                    to={row.gatewayRouter.path}
                    title={`${row.gatewayRouter.name}: Routes and NAT`}
                    data-testid={`placement-gateway-router-${row.node}`}
                >
                    Gateway router
                </Link>
            </>
        )}
    </>
);

/** The pods and VMs attached on this node; "unknown" when they could not be read. */
const AttachedCell: React.FC<{ row: PlacementRow }> = ({ row }) => {
    const text = row.workloads && placementWorkloadsText(row.workloads);
    return (
        <span
            data-testid={`placement-attached-${row.node}`}
            style={row.workloads?.state === 'known' ? undefined : subtle}
        >
            {text ?? 'Loading...'}
        </span>
    );
};

/** Where the Attached counts came from, and the way to ask for a count of every pod. */
const AttachedNote: React.FC<{
    workloads: NetworkWorkloads;
    nodes: string[];
    requestCount?: () => void;
}> = ({ workloads, nodes, requestCount }) => {
    const note = placementWorkloadsNote(workloads, nodes);
    const onRequest = workloads.state === 'on-request';
    if (!note && !onRequest) return null;
    return (
        <p className="pf-v6-u-mt-sm" style={subtle} data-testid="placement-attached-note">
            {onRequest
                ? 'Attached workloads: any namespace can use this network, so counting them lists every pod in the cluster.'
                : `Attached workloads: ${note}`}
            {requestCount && (
                <>
                    {' '}
                    <Button variant="link" isInline onClick={requestCount} data-testid="placement-count-pods">
                        {onRequest ? 'Count pods' : 'Count again'}
                    </Button>
                </>
            )}
        </p>
    );
};

interface Column {
    title: string;
    render: (row: PlacementRow) => React.ReactNode;
    /** A short name kept on one line: beside the explorer's tree, `br-vmdata` would break at its hyphen. */
    nowrap?: boolean;
}

const placementColumns = (
    placement: Placement,
    vlan: string | undefined,
    showLogical: boolean,
    showAttached: boolean,
): Column[] => {
    // The node itself: in the explorer this selects the node in the tree.
    const node: Column = {
        title: 'Node',
        nowrap: true,
        render: (row) => <Link to={nodePhysicalPath(row.node)} data-testid={`placement-node-${row.node}`}>{row.node}</Link>,
    };
    const status: Column = { title: 'Status', render: (row) => <StatusCell row={row} /> };
    const views: Column = { title: 'Views', render: (row) => <ViewLinks row={row} showLogical={showLogical} /> };
    const bridge: Column = {
        title: 'Bridge',
        nowrap: true,
        render: (row) => (row.bridge ? row.bridge.name : <span style={subtle}>-</span>),
    };
    const uplinks: Column = { title: 'Uplinks', render: (row) => <Uplinks uplinks={row.uplinks} /> };
    const attached: Column[] = showAttached
        ? [{ title: 'Attached', nowrap: true, render: (row) => <AttachedCell row={row} /> }]
        : [];
    switch (placement.mode) {
        case 'localnet':
            return [
                node, status, bridge, uplinks,
                { title: 'VLAN', nowrap: true, render: () => vlan ?? <span style={subtle}>none</span> },
                ...attached,
                views,
            ];
        case 'primary':
            return [
                node, status,
                {
                    title: 'VRF',
                    render: (row) => (row.vrf
                        ? (
                            <>
                                <span title={row.vrf.hint}>{row.vrf.name}</span>
                                {row.vrf.state && <span style={subtle}> ({row.vrf.state})</span>}
                                <ProvenanceLabel provenance={row.vrf.provenance} hint={row.vrf.hint} />
                            </>
                        )
                        : <span style={subtle}>-</span>),
                },
                {
                    title: 'Management port',
                    render: (row) => (row.vrf && row.vrf.managementPorts.length > 0
                        ? (
                            <>
                                {row.vrf.managementPorts.map((port) => port.name).join(', ')}
                                <ProvenanceLabel
                                    provenance="inferred"
                                    hint="The VRF's ports that are also ports of br-int and named ovn-k8s-mp*, in NodeNetworkState."
                                />
                            </>
                        )
                        : <span style={subtle}>-</span>),
                },
                ...attached,
                views,
            ];
        case 'bridge':
            return [node, status, bridge, uplinks, ...attached, views];
        default:
            return [node, ...attached, views];
    }
};

const noPlacementText = (record: NetworkRecord): string =>
    `This page checks nothing node-local for ${record.clusterDefault
        ? 'the cluster default network'
        : `a ${[record.role, record.topology].filter(Boolean).join(' ')} network`}; `
    + 'the links open each node\'s views.';

const PlacementCard: React.FC<{
    record: NetworkRecord;
    inputs: NetworkInputs;
    nns: Watched<NodeNetworkState>;
    vlan: string | undefined;
    showLogical: boolean;
    zones: NetworkMasqueradeContext['zones'];
}> = ({ record, inputs, nns, vlan, showLogical, zones }) => {
    // Counted only while the table is on screen. The cluster default network is left out:
    // nearly every pod is on it, so a count would say little and cost the most.
    const tableShown = nns.available && nns.loaded && !nns.error && nns.data.length > 0;
    const showAttached = !record.clusterDefault;
    const { workloads, requestCount } = useNetworkWorkloads(record, inputs, tableShown && showAttached);
    const placement = React.useMemo(
        () => buildPlacement(record, nns.data, inputs, showAttached ? workloads : undefined, {
            collectorEnabled: showLogical,
            zones,
        }),
        [record, nns.data, inputs, showAttached, workloads, showLogical, zones],
    );
    let body: React.ReactNode;
    if (!nns.available) {
        body = (
            <p data-testid="placement-unavailable">{nodeNetworkStateUnavailableText(record)}</p>
        );
    } else if (!nns.loaded) {
        body = <p>Loading NodeNetworkStates...</p>;
    } else if (nns.error) {
        body = <p>Error loading NodeNetworkStates: {nns.error}</p>;
    } else if (placement.rows.length === 0) {
        body = <p data-testid="placement-unavailable">No node reports a NodeNetworkState.</p>;
    } else {
        const columns = placementColumns(placement, vlan, showLogical, showAttached);
        const summary = placementSummary(placement);
        body = (
            <>
                <p data-testid="placement-summary">
                    {summary ? `${summary}.` : noPlacementText(record)}
                </p>
                <Table aria-label="Placement by node" variant="compact">
                    <Thead>
                        <Tr>{columns.map((column) => <Th key={column.title}>{column.title}</Th>)}</Tr>
                    </Thead>
                    <Tbody>
                        {placement.rows.map((row) => (
                            <Tr key={row.node} data-testid={`placement-${row.node}`}>
                                {columns.map((column) => (
                                    <Td key={column.title} dataLabel={column.title} modifier={column.nowrap ? 'nowrap' : undefined}>
                                        {column.render(row)}
                                    </Td>
                                ))}
                            </Tr>
                        ))}
                    </Tbody>
                </Table>
                {showAttached && (
                    <AttachedNote
                        workloads={workloads}
                        nodes={placement.rows.map((row) => row.node)}
                        requestCount={requestCount}
                    />
                )}
            </>
        );
    }
    return (
        <Card data-testid="network-placement">
            <CardTitle>Placement by node</CardTitle>
            <CardBody>{body}</CardBody>
        </Card>
    );
};

const displayName = (record: { name: string; namespace?: string }): string =>
    (record.namespace ? `${record.namespace}/${record.name}` : record.name);

/** The "Generated by" line of a NAD or UDN that a CUDN or UDN produced. */
const NetworkOwner: React.FC<{ record: NetworkRecord }> = ({ record }) => (record.owner ? (
    <p className="pf-v6-u-mt-sm" data-testid="network-owner">
        Generated by {KIND_LABEL[record.owner.kind]}{' '}
        <Link to={networkPath(record.owner)}>{displayName(record.owner)}</Link>
        {record.owner.inferred && <ProvenanceLabel provenance="inferred" hint={record.owner.inferred} />}
    </p>
) : null);

/** What the cluster default network is, whether or not NodeNetworkState is served. */
const ClusterDefaultDescription: React.FC<{ inputs: NetworkInputs }> = ({ inputs }) => {
    const text = React.useMemo(() => clusterDefaultNetworkText(inputs), [inputs]);
    return <p className="pf-v6-u-mb-md" data-testid="cluster-default-description">{text}</p>;
};

export interface NetworkBodyProps {
    record: NetworkRecord;
    inputs: NetworkInputs;
    nns: Watched<NodeNetworkState>;
    showLogical: boolean;
    /** The shell's Nodes, read for their masquerade subnet; the defaults stand in without them. */
    nodes?: K8sResourceCommon[];
}

/**
 * The zone snapshots this browser tab already remembers for the given nodes, with the
 * collector gate on; a degraded one is the collector's sample data and is left out. No
 * request is made for them (the physical drawer's rule).
 */
const rememberedZones = (nodes: string[], collectorEnabled: boolean): NetworkMasqueradeContext['zones'] => {
    if (!collectorEnabled) return [];
    return nodes.flatMap((node) => {
        const snapshot = rememberedCollectorSnapshot(node);
        if (!snapshot?.database || snapshot.metadata?.sourceHealth === 'degraded') return [];
        return [{ node, database: snapshot.database }];
    });
};

/**
 * One network's findings, summary and placement by node: everything on a network page
 * below its header. The explorer's network scope (NetworkExplorerBody), the unrouted
 * page (NetworkPage) and the console's CUDN, UDN and NAD details tabs
 * (NetworkOvnReconTab, ovn-recon-zdt.1) all render this; there is no second copy.
 */
export const NetworkBody: React.FC<NetworkBodyProps> = ({ record, inputs, nns, showLogical, nodes }) => {
    const nodeNames = React.useMemo(() => nns.data.map((state) => state.metadata?.name || '').filter(Boolean), [nns.data]);
    const zones = React.useMemo(() => rememberedZones(nodeNames, showLogical), [nodeNames, showLogical]);
    const facts = React.useMemo(
        () => networkSummaryFacts(record, inputs, { nodes, zones }),
        [record, inputs, nodes, zones],
    );
    const vlan = facts.find((fact) => fact.label === 'VLAN')?.value;

    // Network-scope findings about this network. NodeNetworkStates are handed over only
    // once loaded: until then localnet-unmapped stays quiet rather than guessing.
    const cluster = React.useMemo<ClusterNetworkInputs>(() => ({
        cudns: inputs.cudns,
        udns: inputs.udns,
        nads: inputs.nads,
        nodeNetworkStates: nns.available && nns.loaded && !nns.error ? nns.data : undefined,
    }), [inputs, nns]);
    const findings = React.useMemo(
        () => findingsForNetwork(evaluatePhysical.network(cluster), record.ref),
        [cluster, record.ref],
    );

    const notCreated = Boolean(networkCreationFailure(record));

    return (
        <>
            {(notCreated || findings.length > 0) && (
                <PageSection>
                    <CreationFailure record={record} />
                    {findings.length > 0 && (
                        <div data-testid="network-findings">
                            {findings.map((finding) => <NetworkFinding key={finding.key} finding={finding} />)}
                        </div>
                    )}
                </PageSection>
            )}
            <PageSection>
                <Card data-testid="network-summary">
                    <CardTitle>Summary</CardTitle>
                    <CardBody>
                        {record.clusterDefault && <ClusterDefaultDescription inputs={inputs} />}
                        <FactList facts={facts} termWidth={SUMMARY_TERM_WIDTH} />
                        <div className="pf-v6-u-mt-md"><StatusConditions record={record} /></div>
                    </CardBody>
                </Card>
            </PageSection>
            <PageSection isFilled>
                <PlacementCard
                    record={record}
                    inputs={inputs}
                    nns={nns}
                    vlan={typeof vlan === 'string' ? vlan : undefined}
                    showLogical={showLogical}
                    zones={zones}
                />
            </PageSection>
        </>
    );
};

/**
 * The tab's header: the link to the full network page, and the owner of a generated
 * network. The host page already shows the name, kind and the console's own fields.
 */
export const NetworkTabHeader: React.FC<{ record: NetworkRecord }> = ({ record }) => (
    <PageSection>
        <Link to={networkPath(record)} data-testid="ovn-recon-tab-network-link">
            Open this network in OVN Recon
        </Link>
        <NetworkOwner record={record} />
    </PageSection>
);

export interface NetworkData {
    inputs: NetworkInputs;
    /** True once every network kind has loaded or is known to be absent. */
    loaded: boolean;
    nns: Watched<NodeNetworkState>;
    showLogical: boolean;
}

/** The watches every network view reads, each gated on the cluster serving its kind. */
export const useNetworkData = (): NetworkData => {
    const { enabled: collectorEnabled, loaded: gateLoaded } = useOvnCollectorFeatureGate();

    const nns = useGatedList<NodeNetworkState>(GVK.nns);
    const cudns = useGatedList<ClusterUserDefinedNetwork>(GVK.cudn);
    const udns = useGatedList<UserDefinedNetwork>(GVK.udn);
    const nads = useGatedList<NetworkAttachmentDefinition>(GVK.nad);
    const ras = useGatedList<RouteAdvertisements>(GVK.ra);
    // FRR-K8s, for the summary's BGP line (ovn-recon-az0.2); each source degrades alone.
    const bgp = useBgpSources();

    const inputs = React.useMemo<NetworkInputs>(() => ({
        cudns: cudns.data,
        udns: udns.data,
        nads: nads.data,
        routeAdvertisements: ras.data,
        bgp,
    }), [cudns.data, udns.data, nads.data, ras.data, bgp]);
    const loaded = cudns.loaded && udns.loaded && nads.loaded && ras.loaded;
    const showLogical = gateLoaded && collectorEnabled;
    return { inputs, loaded, nns, showLogical };
};

/**
 * The network page in the explorer's network scope (ovn-recon-gbr.6): under the
 * shell's network header, so no breadcrumb and no page heading; the shell's title row
 * owns the only `h1`. It sets the document title, as the routed page did, and says
 * when the URL names a network nobody can see rather than loading for good
 * (ovn-recon-nt4.13).
 */
export const NetworkExplorerBody: React.FC<{ address: NetworkAddress; nodes?: K8sResourceCommon[] }> = ({ address, nodes }) => {
    const { inputs, loaded, nns, showLogical } = useNetworkData();
    const state = React.useMemo(() => networkScopeState(address, inputs, loaded), [address, inputs, loaded]);
    const title = <DocumentTitle>{`OVN Recon - ${networkDisplayName(address)}`}</DocumentTitle>;
    if (state.status === 'loading') {
        return (
            <>
                {title}
                <PageSection><Spinner size="lg" aria-label="Loading the network" /></PageSection>
            </>
        );
    }
    if (state.status === 'missing') {
        return (
            <>
                {title}
                <PageSection>
                    <EmptyState titleText="Network not found" headingLevel="h3" data-testid="network-not-found">
                        <EmptyStateBody>
                            {networkNotFoundText(address)} <Link to={networksPath()}>See every network</Link>.
                        </EmptyStateBody>
                    </EmptyState>
                </PageSection>
            </>
        );
    }
    return (
        <>
            {title}
            <NetworkBody record={state.record} inputs={inputs} nns={nns} showLogical={showLogical} nodes={nodes} />
        </>
    );
};
