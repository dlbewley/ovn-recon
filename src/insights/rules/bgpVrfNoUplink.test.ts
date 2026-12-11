import { mixedNodeInput } from '../../components/bgpTesting';
import { facts, run, subjects } from '../bgpRuleTesting';
import { physicalContext } from '../testing';
import { bgpVrfNoUplink } from './bgpVrfNoUplink';

describe('bgp-vrf-no-uplink', () => {
    it('fires on the VRF-lite VRF that holds only its management port', () => {
        const findings = run(bgpVrfNoUplink);
        expect(subjects(findings)).toEqual(['vrf:red-net']);
        expect(findings[0].scope).toEqual({
            node: 'worker-1',
            network: { group: 'k8s.ovn.org', version: 'v1', kind: 'ClusterUserDefinedNetwork', name: 'red-net' }
        });
        expect(findings[0].summary).toBe(
            'ClusterUserDefinedNetwork red-net peers with 198.51.100.5 from inside VRF red-net on worker-1, '
            + 'but the VRF has no uplink: no interface besides its OVN management port. '
            + 'A BGP session in this VRF cannot reach its peer.');
        expect(facts(findings[0]).slice(1)).toEqual([
            'VRF red-net holds only ovn-k8s-mp12, the OVN management port.',
            'The session to 198.51.100.5 in VRF red-net is Active.'
        ]);
    });

    it('is quiet once the VRF has another port', () => {
        const input = mixedNodeInput();
        const vrf = input.nns.status!.currentState!.interfaces!.find((iface) => iface.name === 'red-net')!;
        (vrf.vrf!.port as string[]).push('bond0.202');
        expect(bgpVrfNoUplink.evaluate(physicalContext(input))).toEqual([]);
    });

    it('is quiet for the leaked and EVPN shapes even with no uplink', () => {
        const input = mixedNodeInput();
        input.nns.status!.currentState!.interfaces!.filter((iface) => ['green-net', 'purple-net'].includes(iface.name))
            .forEach((vrf) => { vrf.vrf!.port = (vrf.vrf!.port as string[]).filter((port) => port.startsWith('ovn-k8s-mp')); });
        expect(subjects(bgpVrfNoUplink.evaluate(physicalContext(input)))).toEqual(['vrf:red-net']);
    });

    it.each(['forbidden', 'absent'] as const)('is quiet with FRRConfiguration %s', (sources) => {
        expect(run(bgpVrfNoUplink, { sources })).toEqual([]);
    });
});
