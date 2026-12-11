import { mixedNodeInput, MixedNodeOptions } from '../components/bgpTesting';
import { physicalContext } from './testing';
import type { Finding, PhysicalRule } from './types';

/*
 * Test helpers for the BGP rules of ovn-recon-az0.11, over the mixed capture: worker-1
 * with four VRF-lite VRFs (red-net has no uplink and its session is Active), a leaked
 * one (green-net) and an EVPN one (purple-net, VNI 300, route target 64513:300). Not
 * imported by any shipped module.
 */

export const NODE = { metadata: { name: 'worker-1', labels: { 'kubernetes.io/hostname': 'worker-1', zone: 'a' } } };

export type Varied = MixedNodeOptions & { sources?: 'forbidden' | 'absent'; nodes?: unknown[] | null };

export const run = (rule: PhysicalRule, { sources, nodes, ...options }: Varied = {}): Finding[] => {
    const input = mixedNodeInput(options);
    if (sources) input.bgp = { ...input.bgp, frrConfigurations: { status: sources } };
    return rule.evaluate(physicalContext(input, nodes === null ? {} : { nodes: (nodes ?? [NODE]) as never }));
};
export const subjects = (findings: Finding[]): string[] =>
    findings.map((finding) => (finding.subject.kind === 'graph-node' ? finding.subject.graphNodeId : ''));
export const facts = (finding: Finding): string[] => finding.evidence.map((evidence) => evidence.fact);

export const withoutGenerated = (routeAdvertisement: string): MixedNodeOptions['vary'] => (capture) => {
    capture.frrConfigurations = capture.frrConfigurations
        .filter((config) => config.metadata?.labels?.['k8s.ovn.org/route-advertisements'] !== routeAdvertisement);
};
export const rawOf = (vni: number, target: string): MixedNodeOptions['vary'] => (capture) => {
    capture.frrConfigurations.forEach((config) => {
        const raw = config.spec?.raw;
        if (raw?.rawConfig) raw.rawConfig = raw.rawConfig.replace(/vni 300/, `vni ${vni}`).replace(/64513:300/g, target);
    });
};
