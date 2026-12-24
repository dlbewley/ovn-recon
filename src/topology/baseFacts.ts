import { Fact, NodeViewModel, Provenance } from './types';

/*
 * Pure fact builders shared by the drawer registry. Kept apart from facts.tsx,
 * the React renderer, so that registry.ts and the models that import it load
 * without React (ovn-recon-khy.10.3; src/nodeSafeModules.guard.test.ts).
 */

/**
 * Type and State rows, shared by most kinds. When the kind maps to an API
 * resource, `typeHref` links the Type value to its api-resource reference page.
 */
export const baseFacts = (
    node: NodeViewModel,
    provenance: Provenance = 'observed',
    typeHref?: string
): Fact[] => [
    {
        label: 'Type',
        value: typeHref ? [{ text: node.subtitle, href: typeHref }] : node.subtitle,
        provenance
    },
    ...(node.state
        ? [{ label: 'State', value: node.state, provenance } as Fact]
        : [])
];
