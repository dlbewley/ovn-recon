import type {
    ClusterUserDefinedNetwork,
    NetworkAttachmentDefinition,
    UserDefinedNetwork,
} from '../types';
import type { NetworkInputs } from './networkPageModel';

/*
 * Test helper: a deterministic cluster of hundreds of networks, for the explorer tree's
 * grouping and scaling work (ovn-recon-4uo.7). Not imported by any shipped module.
 *
 * No randomness: every field is index arithmetic, so two calls return deep-equal inputs.
 *
 * With the default count (300) it holds 100 CUDNs, 120 UDNs and 80 standalone NADs
 * (a fifth of the CUDNs also have a generated NAD in one namespace, which `listNetworks`
 * folds into its CUDN). Namespaces are `team-ns-00` .. `team-ns-44`; Localnet networks
 * (CUDNs and NADs) use `physnet-0` .. `physnet-5`; about a third of the networks carry
 * the label `example.com/team` with one of eight values (`TEAM_VALUES`).
 */

export const TEAM_LABEL = 'example.com/team';
export const TEAM_VALUES = [
    'payments', 'search', 'ml-platform', 'storage', 'edge', 'billing', 'identity', 'observability',
] as const;
export const NAMESPACE_COUNT = 45;
export const PHYSICAL_NETWORK_COUNT = 6;

const OVN_API = 'k8s.ovn.org/v1';
const NAD_API = 'k8s.cni.cncf.io/v1';

const namespaceFor = (i: number): string => `team-ns-${String(i % NAMESPACE_COUNT).padStart(2, '0')}`;
const physnetFor = (i: number): string => `physnet-${i % PHYSICAL_NETWORK_COUNT}`;

/** Every third network, by its overall index, with a team value that cycles through eight. */
const labelsFor = (i: number): Record<string, string> | undefined =>
    i % 3 === 0 ? { [TEAM_LABEL]: TEAM_VALUES[(i / 3) % TEAM_VALUES.length] } : undefined;

const TOPOLOGIES = ['Layer2', 'Layer3', 'Localnet'] as const;
const ROLES = ['Primary', 'Secondary'] as const;

/** Subnet for index i, unique across 4 octets of room. */
const subnetFor = (i: number): string => `10.${Math.floor(i / 250) + 1}.${i % 250}.0/24`;

const createdCondition = (message: string) => ({
    type: 'NetworkCreated',
    status: 'True',
    reason: 'NetworkAttachmentDefinitionCreated',
    message,
});

const cudnAt = (i: number, n: number): ClusterUserDefinedNetwork => {
    const topology = TOPOLOGIES[i % 3];
    // Localnet is Secondary only; the others alternate.
    const role = topology === 'Localnet' ? 'Secondary' : ROLES[Math.floor(i / 3) % 2];
    const name = `cudn-${String(i).padStart(3, '0')}`;
    const network: NonNullable<ClusterUserDefinedNetwork['spec']>['network'] = topology === 'Localnet'
        ? { topology, localnet: { physicalNetworkName: physnetFor(Math.floor(i / 3)), role } }
        : topology === 'Layer2'
            ? { topology, layer2: { role, subnets: [subnetFor(n)] } }
            : { topology, layer3: { role, subnets: [{ cidr: `10.${100 + (n % 100)}.0.0/16`, hostSubnet: 24 }] } };
    return {
        apiVersion: OVN_API,
        kind: 'ClusterUserDefinedNetwork',
        metadata: { name, labels: labelsFor(n) },
        spec: {
            namespaceSelector: { matchLabels: { [`network/${name}`]: '' } },
            network,
        },
        status: { conditions: [createdCondition(`NetworkAttachmentDefinition has been created in following namespaces: [${namespaceFor(i)}]`)] },
    } as ClusterUserDefinedNetwork;
};

/** The NAD a CUDN generates in one namespace: owner reference and `cluster_udn_` name. */
const generatedNadFor = (cudn: ClusterUserDefinedNetwork, i: number): NetworkAttachmentDefinition => {
    const name = cudn.metadata?.name || '';
    const namespace = namespaceFor(i);
    const network = cudn.spec?.network;
    const topology = (network?.topology || '').toLowerCase();
    const role = (network?.localnet?.role ?? network?.layer2?.role ?? network?.layer3?.role ?? 'Secondary').toLowerCase();
    const config: Record<string, unknown> = {
        cniVersion: '1.1.0',
        mtu: 1500,
        name: `cluster_udn_${name}`,
        netAttachDefName: `${namespace}/${name}`,
        role,
        topology,
        type: 'ovn-k8s-cni-overlay',
    };
    if (network?.localnet) config.physicalNetworkName = network.localnet.physicalNetworkName;
    return {
        apiVersion: NAD_API,
        kind: 'NetworkAttachmentDefinition',
        metadata: {
            name,
            namespace,
            ownerReferences: [{ apiVersion: OVN_API, kind: 'ClusterUserDefinedNetwork', name }],
        },
        spec: { config: JSON.stringify(config) },
    } as NetworkAttachmentDefinition;
};

const udnAt = (i: number, n: number): UserDefinedNetwork => {
    // UDNs are Layer2 or Layer3 only; four combinations cycle.
    const topology = i % 2 === 0 ? 'Layer2' : 'Layer3';
    const role = ROLES[Math.floor(i / 2) % 2];
    const name = `udn-${String(i).padStart(3, '0')}`;
    const namespace = namespaceFor(i * 7 + 3);
    return {
        apiVersion: OVN_API,
        kind: 'UserDefinedNetwork',
        metadata: { name, namespace, labels: labelsFor(n) },
        spec: topology === 'Layer2'
            ? { topology, layer2: { role, subnets: [subnetFor(n)] } }
            : { topology, layer3: { role, subnets: [{ cidr: `10.${100 + (n % 100)}.0.0/16`, hostSubnet: 24 }] } },
        status: { conditions: [createdCondition(`NetworkAttachmentDefinition has been created`)] },
    } as UserDefinedNetwork;
};

/**
 * Standalone NADs: 50 OVN (Layer2, Layer3, Localnet in turn, Primary and Secondary),
 * the rest bridge and macvlan CNIs.
 */
const nadAt = (i: number, n: number): NetworkAttachmentDefinition => {
    const name = `nad-${String(i).padStart(3, '0')}`;
    const namespace = namespaceFor(i * 11 + 5);
    let config: Record<string, unknown>;
    if (i % 8 === 6) {
        config = { cniVersion: '0.3.1', name, type: 'bridge', bridge: `br-${i % 7}`, ipam: {} };
    } else if (i % 8 === 7) {
        config = { cniVersion: '0.3.1', name, type: 'macvlan', master: `ens${(i % 4) + 1}`, mode: 'bridge', ipam: {} };
    } else {
        const topology = TOPOLOGIES[i % 3];
        const role = topology === 'Localnet' ? 'secondary' : ROLES[Math.floor(i / 3) % 2].toLowerCase();
        config = {
            cniVersion: '1.1.0',
            mtu: 1500,
            name: `${namespace}_${name}`,
            netAttachDefName: `${namespace}/${name}`,
            role,
            topology: topology.toLowerCase(),
            type: 'ovn-k8s-cni-overlay',
        };
        if (topology === 'Localnet') config.physicalNetworkName = physnetFor(i);
        else config.subnets = subnetFor(n);
    }
    return {
        apiVersion: NAD_API,
        kind: 'NetworkAttachmentDefinition',
        metadata: { name, namespace, labels: labelsFor(n) },
        spec: { config: JSON.stringify(config) },
    } as NetworkAttachmentDefinition;
};

/**
 * About `count` networks as the watched lists a network page reads: roughly a third CUDNs,
 * 40% UDNs and the rest standalone NADs, plus the NADs a fifth of the CUDNs generate.
 */
export const manyNetworks = (count = 300): NetworkInputs => {
    const cudnCount = Math.round(count / 3);
    const udnCount = Math.round(count * 0.4);
    const nadCount = Math.max(0, count - cudnCount - udnCount);

    const cudns: ClusterUserDefinedNetwork[] = [];
    const udns: UserDefinedNetwork[] = [];
    const nads: NetworkAttachmentDefinition[] = [];
    // `n` is the overall index across kinds, which spreads the team label evenly.
    for (let i = 0; i < cudnCount; i++) {
        const cudn = cudnAt(i, i);
        cudns.push(cudn);
        if (i % 5 === 0) nads.push(generatedNadFor(cudn, i));
    }
    for (let i = 0; i < udnCount; i++) udns.push(udnAt(i, cudnCount + i));
    for (let i = 0; i < nadCount; i++) nads.push(nadAt(i, cudnCount + udnCount + i));

    return { cudns, udns, nads, routeAdvertisements: [] };
};
