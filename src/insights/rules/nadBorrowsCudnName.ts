import { borrowedCudnName } from '../network';
import { cudnRef, makeFinding, nadRef } from '../refs';
import type { Evidence, PhysicalRule } from '../types';

/**
 * nad-borrows-cudn-name (ovn-recon-e8y): a NAD that no ClusterUserDefinedNetwork
 * generated carries a CUDN's `cluster_udn_<name>` network name, and its config differs
 * from the NAD that CUDN did generate. NADs that share a network name are one OVN
 * network, so the two describe the same network two ways. The NAD is listed as a
 * network of its own, so the other rules read it too. Quiet when the CUDN has
 * generated no NAD to compare with, and on a copy that agrees with it.
 */
export const nadBorrowsCudnName: PhysicalRule = {
    id: 'nad-borrows-cudn-name',
    severity: 'warning',
    scope: 'network',
    domain: 'physical',
    title: 'NAD reuses a ClusterUserDefinedNetwork\'s network name with a different config',
    evaluate: ({ cluster }) => cluster.nads.flatMap((nad) => {
        const borrowed = borrowedCudnName(nad, cluster.cudns, cluster.nads);
        if (!borrowed) return [];
        const ref = nadRef(nad);
        const label = `${ref.namespace}/${ref.name}`;
        const cudn = cudnRef(borrowed.cudn);
        const generated = nadRef(borrowed.generated);
        const generatedLabel = `${generated.namespace}/${generated.name}`;
        const evidence: Evidence[] = [
            {
                fact: `spec.config names network ${borrowed.networkName}, the network of ClusterUserDefinedNetwork ${cudn.name}.`,
                sources: [ref, cudn],
                path: 'spec.config.name'
            },
            {
                fact: `${label} has no owner reference to a ClusterUserDefinedNetwork; ${generatedLabel}, which ${cudn.name} generated, has one.`,
                sources: [ref, generated],
                path: 'metadata.ownerReferences'
            },
            ...borrowed.differences.map((difference): Evidence => ({
                fact: `${difference.field} is ${difference.nad} in ${label} and ${difference.generated} in ${generatedLabel}.`,
                sources: [ref, generated],
                path: `spec.config.${difference.field}`
            }))
        ];
        return [makeFinding({
            ruleId: nadBorrowsCudnName.id,
            severity: nadBorrowsCudnName.severity,
            subject: { kind: 'k8s', ref },
            scope: { network: ref },
            summary: `NetworkAttachmentDefinition ${label} names the network of ClusterUserDefinedNetwork ${cudn.name} `
                + `but differs from it in ${borrowed.differences.map((difference) => difference.field).join(', ')}.`,
            evidence,
            remedy: {
                text: `Give ${label} a network name of its own, or remove it and attach to the `
                    + `NetworkAttachmentDefinition that ${cudn.name} generates in the namespace.`,
                target: ref,
                path: 'spec.config.name'
            }
        })];
    })
};
