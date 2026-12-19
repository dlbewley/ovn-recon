import { manyNetworks, TEAM_LABEL } from './manyNetworksTesting';
import { listNetworks, networkCreationFailure } from './networkPageModel';

describe('manyNetworks', () => {
    const records = listNetworks(manyNetworks());

    it('lists at least 300 networks', () => {
        expect(records.length).toBeGreaterThanOrEqual(300);
    });

    it('covers every kind, topology and role', () => {
        expect(new Set(records.map((r) => r.kind))).toEqual(new Set(['cudn', 'udn', 'nad']));
        const topologies = new Set(records.map((r) => r.topology));
        for (const t of ['Layer2', 'Layer3', 'Localnet']) expect(topologies).toContain(t);
        const roles = new Set(records.map((r) => r.role));
        expect(roles).toContain('Primary');
        expect(roles).toContain('Secondary');
        expect(records.filter((r) => r.topology === 'Localnet' && r.role !== 'Secondary')).toEqual([]);
    });

    it('spreads over namespaces and physical networks', () => {
        const namespaces = new Set(records.map((r) => r.namespace).filter(Boolean));
        expect(namespaces.size).toBeGreaterThanOrEqual(40);
        const physnets = new Set(records.map((r) => r.physicalNetworkName).filter(Boolean));
        expect(physnets.size).toBeGreaterThanOrEqual(5);
    });

    it('includes NADs of other CNIs', () => {
        expect(records.some((r) => r.kind === 'nad' && r.cniType && r.cniType !== 'ovn-k8s-cni-overlay')).toBe(true);
        expect(records.some((r) => r.cniType === 'bridge')).toBe(true);
        expect(records.some((r) => r.cniType === 'macvlan')).toBe(true);
    });

    it('labels about a third with eight team values and fails none', () => {
        const teams = records.map((r) => r.resource.metadata?.labels?.[TEAM_LABEL]).filter(Boolean);
        expect(new Set(teams).size).toBe(8);
        expect(teams.length).toBeGreaterThan(records.length / 4);
        expect(teams.length).toBeLessThan(records.length / 2);
        expect(records.filter((r) => networkCreationFailure(r))).toEqual([]);
    });

    it('is deterministic', () => {
        expect(manyNetworks()).toEqual(manyNetworks());
    });
});
