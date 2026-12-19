import fs from 'fs';
import path from 'path';

/**
 * Guard for ovn-recon-4uo.4: network folders are read-only. The tree groups networks by
 * a label the user names, and OVN Recon reads that label but never writes it: no
 * drag-and-drop, no "Move to folder", no patch or update of a CUDN, UDN or NAD. Users
 * label with oc or the console (a CUDN needs cluster-admin to edit). The tree, its
 * model, the shell that holds it and the Networks tab's folder filter must not reach
 * for the SDK's writing calls.
 */

const COMPONENTS = path.join(process.cwd(), 'src', 'components');

const FOLDER_SOURCES = [
    'explorerTreeModel.ts',
    'ExplorerTree.tsx',
    'networksTableFilterModel.ts',
    'FilteredNetworksTable.tsx',
    'treePreferencesModel.ts',
    'useTreePreferences.ts',
    'OvnReconApp.tsx',
    'ClusterScope.tsx',
];

const WRITES = /\b(k8sPatch|k8sUpdate|k8sCreate|k8sDelete|k8sPatchResource|k8sUpdateResource|k8sCreateResource|k8sDeleteResource)\b/g;

/** Every writing call a source names, imported or not. */
const writesIn = (text: string): string[] => [...new Set(text.match(WRITES) ?? [])];

describe('network folders never write a label (ovn-recon-4uo.4)', () => {
    it.each(FOLDER_SOURCES)('%s names no k8sPatch, k8sUpdate, k8sCreate or k8sDelete', (file) => {
        const text = fs.readFileSync(path.join(COMPONENTS, file), 'utf-8');
        expect(writesIn(text)).toEqual([]);
    });

    it('sees a writing call however it is imported', () => {
        expect(writesIn("import { k8sPatch, useK8sWatchResource } from '@openshift-console/dynamic-plugin-sdk';")).toEqual(['k8sPatch']);
        expect(writesIn('const { k8sUpdate: write } = sdk; await k8sCreateResource(x);')).toEqual(['k8sUpdate', 'k8sCreateResource']);
        expect(writesIn('useK8sWatchResource(resource)')).toEqual([]);
    });
});
