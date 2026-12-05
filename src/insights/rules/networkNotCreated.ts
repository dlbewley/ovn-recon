import type { ClusterUserDefinedNetwork, UserDefinedNetwork } from '../../types';
import { cudnRef, makeFinding, udnRef } from '../refs';
import type { Finding, K8sRef, PhysicalRule } from '../types';

interface Condition {
    type?: string;
    status?: string;
    reason?: string;
    message?: string;
}

const CONDITIONS_PATH = 'status.conditions';

/** The NetworkCreated condition when it is False; True, Unknown and absent are not failures. */
const creationFailure = (network: ClusterUserDefinedNetwork | UserDefinedNetwork): Condition | undefined => {
    const conditions = (network.status as { conditions?: Condition[] } | undefined)?.conditions;
    return Array.isArray(conditions)
        ? conditions.find((condition) => condition?.type === 'NetworkCreated' && condition.status === 'False')
        : undefined;
};

/**
 * network-not-created (ovn-recon-7i6.2): a ClusterUserDefinedNetwork or
 * UserDefinedNetwork whose NetworkCreated condition is False. OVN-Kubernetes says so
 * itself, with a reason and a message, so nothing is inferred: the object is a spec
 * that no network stands behind yet.
 *
 * Quiet while the condition is True, Unknown or not reported: a network the controller
 * has not got to yet is not a failure.
 */
export const networkNotCreated: PhysicalRule = {
    id: 'network-not-created',
    severity: 'warning',
    scope: 'network',
    domain: 'physical',
    title: 'Network was not created',
    evaluate: ({ cluster }) => {
        const finding = (
            network: ClusterUserDefinedNetwork | UserDefinedNetwork, ref: K8sRef, label: string
        ): Finding[] => {
            const failure = creationFailure(network);
            if (!failure) return [];
            const said = [failure.reason, failure.message].filter(Boolean).join(': ');
            return [makeFinding({
                ruleId: networkNotCreated.id,
                severity: networkNotCreated.severity,
                subject: { kind: 'k8s', ref },
                scope: { network: ref },
                summary: `${ref.kind} ${label} was not created${failure.reason ? `: ${failure.reason}` : ''}.`,
                evidence: [{
                    fact: said
                        ? `The NetworkCreated condition is False. ${said}`
                        : 'The NetworkCreated condition is False and gives no reason or message.',
                    sources: [ref],
                    path: CONDITIONS_PATH
                }],
                remedy: {
                    text: `Correct what the NetworkCreated condition of ${label} reports; `
                        + 'OVN-Kubernetes creates the network once it can.',
                    target: ref,
                    path: CONDITIONS_PATH
                }
            })];
        };
        return [
            ...cluster.cudns.flatMap((cudn) => {
                const ref = cudnRef(cudn);
                return finding(cudn, ref, ref.name);
            }),
            ...cluster.udns.flatMap((udn) => {
                const ref = udnRef(udn);
                return finding(udn, ref, `${ref.namespace}/${ref.name}`);
            })
        ];
    }
};
