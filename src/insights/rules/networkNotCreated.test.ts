import type { ClusterUserDefinedNetwork, UserDefinedNetwork } from '../../types';
import { clone, clusterContext, loadItems } from '../testing';
import { networkNotCreated } from './networkNotCreated';

// The real CNV worker capture: every CUDN reports NetworkCreated=True.
const cudns = loadItems<ClusterUserDefinedNetwork>('cudn', 'primary-cudn-vrf.json');

type Condition = { type: string; status: string; reason?: string; message?: string };

const withCondition = (condition: Condition | undefined): ClusterUserDefinedNetwork[] => {
    const copy = clone(cudns);
    const others = (copy[0].status?.conditions ?? []).filter((existing) => existing.type !== 'NetworkCreated');
    copy[0].status = { ...copy[0].status, conditions: condition ? [...others, condition] : others };
    return copy;
};

// What the lab reported on 2026-11-11: a Primary UDN whose namespace lacks the label.
const udn: UserDefinedNetwork = {
    apiVersion: 'k8s.ovn.org/v1',
    kind: 'UserDefinedNetwork',
    metadata: { name: 'primary', namespace: 'demo' },
    spec: { topology: 'Layer2', layer2: { role: 'Primary', subnets: ['10.20.0.0/16'] } },
    status: {
        conditions: [{
            type: 'NetworkCreated',
            status: 'False',
            reason: 'SyncError',
            message: 'primary network must be in a namespace labelled k8s.ovn.org/primary-user-defined-network'
        }]
    }
} as UserDefinedNetwork;

describe('network-not-created', () => {
    it('is quiet on the real capture, whose networks were all created', () => {
        expect(networkNotCreated.evaluate(clusterContext({ cudns }))).toEqual([]);
    });

    it('fires on a CUDN whose NetworkCreated condition is False, quoting the API', () => {
        const name = cudns[0].metadata!.name!;
        const findings = networkNotCreated.evaluate(clusterContext({
            cudns: withCondition({
                type: 'NetworkCreated', status: 'False',
                reason: 'NetworkAttachmentDefinitionSyncError', message: 'foreign NetworkAttachmentDefinition exists'
            })
        }));

        expect(findings).toHaveLength(1);
        expect(findings[0]).toEqual(expect.objectContaining({
            severity: 'warning',
            subject: { kind: 'k8s', ref: expect.objectContaining({ kind: 'ClusterUserDefinedNetwork', name }) },
            summary: `ClusterUserDefinedNetwork ${name} was not created: NetworkAttachmentDefinitionSyncError.`
        }));
        expect(findings[0].evidence).toEqual([expect.objectContaining({
            fact: 'The NetworkCreated condition is False. '
                + 'NetworkAttachmentDefinitionSyncError: foreign NetworkAttachmentDefinition exists',
            path: 'status.conditions'
        })]);
        expect(findings[0].evidence[0].inferred).toBeUndefined();
    });

    it('fires on a UserDefinedNetwork, named with its namespace', () => {
        const findings = networkNotCreated.evaluate(clusterContext({ cudns, udns: [udn] }));
        expect(findings.map((finding) => finding.summary)).toEqual([
            'UserDefinedNetwork demo/primary was not created: SyncError.'
        ]);
        expect(findings[0].scope.network).toEqual(expect.objectContaining({ kind: 'UserDefinedNetwork', namespace: 'demo' }));
    });

    it('says so when the condition gives no reason or message', () => {
        const findings = networkNotCreated.evaluate(clusterContext({
            cudns: withCondition({ type: 'NetworkCreated', status: 'False' })
        }));
        expect(findings[0].summary).toBe(`ClusterUserDefinedNetwork ${cudns[0].metadata!.name} was not created.`);
        expect(findings[0].evidence[0].fact).toBe('The NetworkCreated condition is False and gives no reason or message.');
    });

    it('is quiet while the condition is Unknown or not reported yet', () => {
        expect(networkNotCreated.evaluate(clusterContext({
            cudns: withCondition({ type: 'NetworkCreated', status: 'Unknown' })
        }))).toEqual([]);
        expect(networkNotCreated.evaluate(clusterContext({ cudns: withCondition(undefined) }))).toEqual([]);
        const noStatus = clone(cudns);
        delete noStatus[0].status;
        expect(networkNotCreated.evaluate(clusterContext({ cudns: noStatus }))).toEqual([]);
    });
});
