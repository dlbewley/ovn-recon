import { FRR_NAMESPACE, routeAdvertisementAccepted, VrfBgp } from '../components/bgpModel';
import { cudnRef } from './refs';
import type { K8sRef } from './types';

/* References the BGP rules share (ovn-recon-az0.11). */

export const routeAdvertisementsRef = (name: string): K8sRef =>
    ({ group: 'k8s.ovn.org', version: 'v1', kind: 'RouteAdvertisements', name });

export const frrConfigurationRef = (name: string, namespace: string = FRR_NAMESPACE): K8sRef =>
    ({ group: 'frrk8s.metallb.io', version: 'v1beta1', kind: 'FRRConfiguration', name, namespace });

export const bgpNetworkRef = (bgp: VrfBgp): K8sRef | undefined => {
    if (!bgp.network) return undefined;
    return bgp.network.kind === 'cudn'
        ? cudnRef(bgp.network.name)
        : { group: 'k8s.ovn.org', version: 'v1', kind: 'UserDefinedNetwork', name: bgp.network.name, namespace: bgp.network.namespace };
};

/** The network as a finding names it, else the VRF. */
export const bgpSubjectText = (bgp: VrfBgp): string => {
    const network = bgpNetworkRef(bgp);
    return network ? `${network.kind} ${network.name}` : `VRF ${bgp.vrfName}`;
};

export const acceptedAdvertisements = (bgp: VrfBgp) =>
    bgp.routeAdvertisements.filter((entry) => routeAdvertisementAccepted(entry.resource) === true);
