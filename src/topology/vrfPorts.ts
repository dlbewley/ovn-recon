import { Interface } from '../types';

/**
 * The ports a VRF interface declares (`vrf.port`). nmstate's VrfConfig makes it a
 * list, and every real capture has one; a lone string is tolerated. The one place
 * `vrf.port` is read (ovn-recon-s3t.19).
 */
export const getVrfPorts = (vrf: Interface): string[] => {
    const port = vrf.vrf?.port;
    if (Array.isArray(port)) return port.filter((p): p is string => typeof p === 'string' && p !== '');
    return typeof port === 'string' && port ? [port] : [];
};
