import { facts, rawOf, run, subjects } from '../bgpRuleTesting';
import { evpnVniMismatch } from './evpnVniMismatch';

describe('evpn-vni-mismatch', () => {
    it('is quiet on the capture, where the raw stanza carries the network\'s VNI and route target', () => {
        expect(run(evpnVniMismatch)).toEqual([]);
    });

    it('fires once when the raw stanza names another VNI', () => {
        const findings = run(evpnVniMismatch, { vary: rawOf(301, '64513:300') });
        expect(subjects(findings)).toEqual(['vrf:purple-net']);
        expect(facts(findings[0])).toEqual([
            'ClusterUserDefinedNetwork purple-net declares MAC-VRF VNI 300 (route target 64513:300).',
            'The raw l2vpn evpn configuration names VNI 301, which the network does not declare.',
            'The network\'s MAC-VRF declares VNI 300, which the raw l2vpn evpn configuration does not name.'
        ]);
    });

    it('fires when only the route target differs', () => {
        const findings = run(evpnVniMismatch, { vary: rawOf(300, '64513:999') });
        expect(facts(findings[0])[1]).toBe(
            'VNI 300 has route target 64513:999 in the raw l2vpn evpn configuration; the network\'s MAC-VRF declares 64513:300.');
    });

    it('fires when the stanza is missing', () => {
        const findings = run(evpnVniMismatch, {
            vary: (capture) => capture.frrConfigurations.forEach((config) => { if (config.spec?.raw) delete config.spec.raw; })
        });
        expect(subjects(findings)).toEqual(['vrf:purple-net']);
    });

    it.each(['forbidden', 'absent'] as const)('is quiet with FRRConfiguration %s', (sources) => {
        expect(run(evpnVniMismatch, { sources, vary: rawOf(301, '64513:300') })).toEqual([]);
    });
});
