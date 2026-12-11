# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project Overview

OVN Recon is an OpenShift Console Plugin that visualizes Virtual and Node Network topology in an OpenShift cluster. It has three sub-projects:

- **Plugin** (`src/`, root): TypeScript/React frontend — the console plugin itself
- **Operator** (`operator/`): Go/Kubebuilder operator that manages the plugin's lifecycle via the `OvnRecon` CRD
- **Collector** (`collector/`): Go HTTP service that provides live logical OVN topology snapshots

## Commands

### Plugin (root)

```bash
npm install          # Install dependencies
npm run build        # Production build → dist/
npm run start:dev    # Webpack dev server
npm run lint         # ESLint with auto-fix
npm run test         # Jest tests
```

Run a single test file:
```bash
npx jest src/components/nodeVisualizationModel.test.ts
```

Jest ignores `<rootDir>/.claude/` so the primary clone does not scan session worktrees. Inside a
worktree the suite runs normally; if `npx jest` ever reports "No tests found", check that the
ignore pattern is still anchored to `<rootDir>` rather than a bare `/.claude/`.

### Operator (`operator/`)

```bash
make help            # Show all targets
make build           # Build Go binary
make test            # Run Go tests
make docker-build docker-push IMG=<registry>/operator:tag
make install         # Install CRDs into cluster (requires KUBECONFIG)
make deploy IMG=...  # Deploy controller to cluster
make render          # Inspect rendered manifests locally
```

### Collector (`collector/`)

```bash
make build           # Build Go binary
make run             # Run locally (serves fixtures by default)
make image IMAGE_TAG=dev
```

### Build and Deploy to Cluster

Source `setup_env.sh` before any cluster commands:

```bash
source setup_env.sh
```

Full rebuild and redeploy:

```bash
source setup_env.sh && \
  make build push && \
  make -C collector build push && \
  oc rollout restart deployment/$APP_NAME -n "$APP_NAMESPACE" && \
  oc wait --for=condition=ready pod -l "$APP_SELECTOR" -n "$APP_NAMESPACE" --timeout=60s
```

> **Release images on Quay** (`ovn-recon`, `ovn-collector`, operator/bundle/catalog) are published as **multi-arch** manifest lists (**linux/amd64** and **linux/arm64**) from GitHub Actions. For local `make image` in `collector/`, the default is still **`linux/amd64`** unless you override **`IMAGE_PLATFORM`**.

### Releasing

```bash
npm version patch|minor|major   # bumps package.json + consolePlugin.version, creates git tag
git push --follow-tags           # triggers CI to build, push image, create GitHub Release
```

Prereleases containing `-` in the tag (e.g. `v1.0.1-beta.1`) do **not** update the `latest` image tag.

## Architecture

### Plugin (`src/`)

The plugin registers one page, the explorer shell `OvnReconApp` (`ovn-recon-gbr.4`): a single `console.page/route` at `/ovn-recon` with `exact: false`, reached from the *Networking → OVN Recon* entry. The console mounts it at `/ovn-recon/*` and keeps it mounted while the path beneath changes; it remounts after a trip to another console page, and mounts twice on a cold page load (the console replaces its whole frame once at startup), so hang no one-shot work on mount. Its own nested `Routes` (patterns in `SHELL_ROUTES`, `src/routes.ts`) serve:

| Route | Rendered | Purpose |
|---|---|---|
| `/ovn-recon` (also `/ovn-recon/node-network-state`) | Cluster scope, Nodes tab | The landing view: node table. An old `/ovn-recon?q=` link redirects to the search tab |
| `/ovn-recon/networks` | Cluster scope, Networks tab | Every CUDN, UDN and NAD-only network, findings first, with nodes wired |
| `/ovn-recon/findings` | Cluster scope, Findings tab | `FindingsPanel`: every finding grouped by rule, open, linked to its subject, with the hide-info switch |
| `/ovn-recon/network-config` | Cluster scope, Network config tab | `NetworkConfigPanel`: the Cluster Network Operator's settings, set or left to the platform default, and the operator's conditions; read-only (`ovn-recon-n7r.1`) |
| `/ovn-recon/ovn` | Cluster scope, Logical topology tab | `ClusterLogicalTopologyBody`: logical OVN topology merged across node zones (collector-gated; the tab shows only with the collector on) |
| `/ovn-recon/search?q=` | Cluster scope, Search results tab | `ClusterSearchResultsPanel`; the tab stays on Cluster until the search box is cleared (`ovn-recon-gbr.8`) |
| `/ovn-recon/node-network-state/:name` | Node scope, Physical topology tab | `NodeNetworkStateBody inExplorer`: one node's physical graph, edge to edge |
| `/ovn-recon/node-network-state/:name/routes` | Node scope, Routes tab | `NodeRoutesBody`: the node's main routing table; an interface opens the Physical tab with it selected |
| `/ovn-recon/node-network-state/:name/findings` | Node scope, Findings tab | `FindingsPanel` narrowed to the node (`ovn-recon-gbr.7`) |
| `/ovn-recon/ovn/:name` | Node scope, Logical topology tab | `NodeLogicalTopologyBody flush`: logical OVN topology of one node's zone (collector-gated; the tab shows only with the collector on) |
| `/ovn-recon/ovn/:node/:kind/:name` | Node scope, Logical topology tab | `ConstructExplorerBody`: one logical switch or router from one node's zone: tabbed, full-width tables; `?tab=`, `?q=`, `?port=` (collector-gated) |
| `/ovn-recon/networks/cudn/:name`, `/ovn-recon/networks/udn/:namespace/:name`, `/ovn-recon/networks/nad/:namespace/:name` | Network scope, no tabs | `NetworkExplorerBody`: one network's findings, spec summary and per-node placement matrix (`networkPageModel.ts`); a placement row's node name opens that node |
| anything else | the shell's not-found view | |

**The shell** (`OvnReconApp.tsx`): a title row (page title, `CollectorStatus` with its popover, the cluster search box), then an inline PatternFly `Drawer` at `position="start"` whose resizable `DrawerPanelContent` holds the tree (`ExplorerTree.tsx`, drawing the pure `explorerTreeModel.ts`: Cluster, Nodes with roles, Networks with kinds, flat, findings first, capped with "Show N more"; a name filter; finding badges on nodes, networks and closed groups, and a "With findings only" switch, `ovn-recon-gbr.7`; search-match marks and a "Search matches only" switch while a search is open, `ovn-recon-gbr.8`). A round button on the divider collapses the tree to a rail. The tree's selection follows the URL (`viewForLocation`, `selectedItemId`); selecting an item navigates to that object's existing URL. The content is the selected scope, a header over tabs that are links (`ScopeTabs.tsx`). The Cluster scope (`ClusterScope.tsx`) is drawn from one set of cluster-wide watches and findings (`useExplorerData.ts`). The node scope (`NodeScope.tsx`, `ovn-recon-gbr.5`) heads a node with its name as a switcher (`nodeScopeModel.ts`: the switcher keeps the tab and carries the selection over, renaming per-node constructs with `constructNameForNode`), its role, counts and NodeNetworkState link, over Physical topology, Logical topology, Routes and Findings; its bodies are the existing views without page chrome, loaded with `React.lazy`, and the graph and ladder draw edge to edge so a collapsed tree leaves them the width the routed pages had. The network scope (`NetworkScope.tsx`, `ovn-recon-gbr.6`) heads a network with its name, kind, topology, role, wired count, console links and the network that generated it, drawn from the shell's watches (`networkScopeModel.ts`), over the network page's body with no tabs; a URL naming a network nobody can see says not found once every network kind has settled, never loading for good (`ovn-recon-nt4.13`). Findings (`ovn-recon-gbr.7`) are evaluated once in `useExplorerData`; the tree's badges, the Findings tabs' counts, the tables and the network scope all read that one evaluation, so never evaluate again in a scope. Network findings stay on the network's body; a node's are on its Findings tab. The search box sends searches to `/ovn-recon/search` (`useClusterSearch`'s `route` option) rather than writing `?q=` onto the open page. The shell keeps the open search (`openSearch`) after the user leaves the results to follow a link, so the Search results tab, the box and the tree's marks (`searchMarksOf` in `clusterSearchModel.ts`: results per node, and per CUDN or UDN from the OVN network name; covering routes are not matches) last until the box is cleared; it is component state, so leaving OVN Recon closes it. Tree width and collapse are kept per user in the console's user settings (`useTreePreferences`, key `ovn-recon.explorer.tree`; jest stubs it in `jest.setup.js`), and which groups are open per browser tab in sessionStorage (`treePreferencesModel.ts`, `ovn-recon-gbr.9`); a shell narrower than `NARROW_SHELL_WIDTH` starts collapsed without changing what is stored. Arrow keys on the divider resize the tree by 16 px and the width is saved once they rest (PatternFly reports keyboard resizes only on Enter or Escape). The shell draws the drawer through its own `TreeFirstDrawerContent`, not PatternFly's `DrawerContent`, which puts a start panel after the content in the DOM: focus runs title row, collapse button, divider, tree, then the scope. Pages the shell renders must not be listed in `package.json` `exposedModules`: the SDK's webpack plugin fails the build on an exposed module no extension references, and `src/consoleExtensions.guard.test.ts` checks both that and the single page route, and that the README's route table lists exactly the paths the shell serves.

Every page path is built in `src/routes.ts` (`ovn-recon-gbr.2`), which also maps a location to `{ scope, tab, params }` for the shell; `src/routes.guard.test.ts` fails on a `/ovn-recon` page-path literal anywhere else in `src`. Older helpers (`physicalViewPath`, `nodeLadderPath`, `NETWORKS_PATH`, ...) re-export its builders.

**Bodies** (`ovn-recon-gbr.3`, `ovn-recon-gbr.10`): each view is a body that draws no page chrome (document title aside); the shell's scope headers and tabs are the chrome. The routed page wrappers that used to add a breadcrumb, `h1` and cross-links, and the old overview grid, were removed in `ovn-recon-gbr.10`. `NodeLogicalTopologyBody` and `ClusterLogicalTopologyBody` take an optional `header` node, and `ConstructBody` a `header(construct)` function; each body draws it only once the collector gate lets the view through. `hideHostSelect` (the three graph bodies, `NodeNetworkStateBody` included) and `hideNodeSelect` (`ConstructBody`) leave the node selects out. For the explorer, `NodeNetworkStateBody inExplorer` drops the header, the main routing table (now `NodeRoutesBody`), the host select and the graph's card (`NodeVisualization plain`); `NodeLogicalTopologyBody flush` drops the page padding and the card's frame and title; `ConstructExplorerBody` is `ConstructBody` with a construct heading and no node select; `NetworkExplorerBody` is `NetworkBody` with its own loading and not-found states and the document title, under the shell's network header. The shell's cluster-wide watches are `useClusterWatches.ts`; its Cluster scope composes `NodesTable`, `NetworksTable`, `FindingsPanel` and `CollectorStatus` (state from `useCollectorState`); the search is `useClusterSearch` plus `ClusterSearchInput` and `ClusterSearchResultsPanel`. Put new chrome in the shell's scope headers, not in a body: `pageBodies.test.tsx` fails if a body draws a title, breadcrumb or `h1`.

React Router ranks the shell's nested routes by specificity, so the node ladder route cannot claim the construct page's longer path. Both ladder pages take `?select=KIND:NAME` (`useSelectParam.ts`); the construct view's "Show in the logical topology" link and the drawer's "Open full page" links (`constructDetailLinks.ts`, one label: `OPEN_FULL_PAGE`) use it and the page route.

**Console integration** (`ovn-recon-zdt`): the plugin also contributes to console pages it does not own, an "OVN Recon" `console.tab/horizontalNav` (href `ovn-recon`) and an "Open in OVN Recon" `console.action/resource-provider` on Node, CUDN, UDN and NAD. None of it is unconditional: each requires `OVN_RECON_RESOURCE_TABS` or `OVN_RECON_RESOURCE_ACTIONS`, which a `console.flag/hookProvider` (`useConsoleIntegrationFlags.ts`) sets from the primary `OvnRecon`'s `status.effective.consolePlugin.integration`, failing closed. Both default off (`spec.consolePlugin.integration.resourceTabs|resourceActions`). `src/consoleExtensions.guard.test.ts` fails if a tab or action is added without its flag. The tabs render the explorer's own bodies (`NodeNetworkStateBody`, `NetworkBody`); reuse them rather than forking them.

**Physical topology pipeline** (`NodeNetworkStateBody` in `NodeNetworkStateDetails.tsx` → `NodeVisualization`):

1. `useK8sWatchResource` watches live K8s resources: `NodeNetworkState`, `ClusterUserDefinedNetwork`, `UserDefinedNetwork`, `NetworkAttachmentDefinition`, `RouteAdvertisements`, `NodeNetworkConfigurationEnactment`, `VTEP` (EVPN; absent on clusters without it), FRR-K8s' `FRRConfiguration` and `BGPSessionState` (`useBgpSources`; see BGP below), and the viewed node's own `Node` (for its `k8s.ovn.org/vteps` annotation only)
2. `nodeVisualizationSelectors.ts` — pure functions that extract relationships from raw resource data (VRF routes, CUDN/NAD associations, LLDP neighbors, route advertisement lookups)
3. `nodeVisualizationModel.ts` — builds a graph model: nodes typed as `interface | ovn-mapping | cudn | udn | attachment | nad | vrf | lldp-neighbor | integration-bridge | ovs-bond | other`, and edges between them. An `ovs-bond` (`ovn-recon-1tw.2`) is a bond inside an OVS bridge, read from the bridge's `bridge.port` (nmstate reports no interface for it); its id is `ovs-bond:<bridge>/<bond>` and it sits in the Bonds lane between its members and its bridge, whose direct `controller` edges it replaces
4. `nodeVisualizationLayout.ts` — assigns grid positions using gravity-based column sorting (no external graph library)
5. `NodeVisualization.tsx` — renders the graph as an SVG/HTML grid using PatternFly components

The physical view's one collector read (`ovn-recon-1tw.7`): with the collector gate on (passed down from `NodeNetworkStateBody` as `collectorEnabled`) and at least one `ovs-bond` on the node, `useOvsBondState` fetches `/api/v1/ovs/bonds/:nodeName` (`fetchOvsBondState`, the collector's parse of `ovs-appctl bond/show`) on mount and node change; there is no refresh control on this view. The answer is never remembered (runtime state moves) and is laid over the watched context as `GraphContext.ovsBondRuntime`, so `facts()` stays pure: the ovs-bond drawer's Runtime State row shows the active member, each member's enabled / may_enable and LACP, marks a `LIVE_PROBE_FAILED` (fixture) answer as not live, and with no answer keeps its `ovs-appctl bond/show` pointer (plus a `Collector: …` line on failure). Findings keep the watched context.

**BGP in the physical view** (`bgpModel.ts`, `ovn-recon-az0.2`; rules and field tables in `docs/tasks/FRR_K8S_READ_MODEL.md`): watch-only, no collector request. `useBgpSources` watches `FRRConfiguration` and `BGPSessionState` (`frrk8s.metallb.io/v1beta1`, namespace `openshift-frr-k8s`) with the user's token, each a `Source` that degrades on its own, gated on the `OVN_RECON_CRD_FRR_CONFIGURATION` and `OVN_RECON_CRD_BGP_SESSION_STATE` flags (not served reads `absent` and nothing is watched); `useNodePhysicalData`, `useClusterWatches` and `useNetworkData` call it, and jest replaces it with "not served" (`jest.setup.js`). The sources ride on `GraphContext.bgp`. The pure model ties a VRF on a node to BGP: VRF to Primary network (`findPrimaryNetworkForVrf`), network to RouteAdvertisements by the JSON list in the NADs' `k8s.ovn.org/route-advertisements` annotation (else `routeAdvertisementSelectsCudn`), corroborated by the node's `ovnk-generated-*` FRRConfiguration (node from its `kubernetes.io/hostname` selector) naming the VRF in `routers[].imports[].vrf` or `routers[].vrf`. Peers are that router's neighbours, and a peer's session is the BGPSessionState with that node, peer and the router's VRF (absent means default, the leaked shape). A RouteAdvertisements is never tied to a VRF by name; that match is gone. An EVPN network (`isEvpnNetwork`: `transport: EVPN` or an `evpn` block; `ovn-recon-az0.7`) is the one exception to "names the VRF": its generated configuration has a default-VRF router with no `vrf` and no `imports` (the `l2vpn evpn` part is in `spec.raw.rawConfig`), so it is tied by the configuration's `k8s.ovn.org/route-advertisements` label to a RouteAdvertisements of the network; `VrfBgp.evpn` is then true, `leaked` false, the router's prefixes are `underlayPrefixes` (the VTEP address, drawn as "Underlay Prefixes"), and the Session VRF row says EVPN. EgressIPs (`ovn-recon-az0.9`): a host prefix the router originates for a RouteAdvertisements that advertises `EgressIP`, outside the network's subnets and inside a host interface's subnet (`hostSubnetsOf(ctx.interfaces)`, passed as `VrfBgpQuery.hostSubnets` by `vrfBgpInContext`), is kept apart as `VrfBgp.egressIps` (and `BgpPeer.egressIpPrefixes`) and drawn as the drawer's "EgressIP Prefixes" row; it joins Prefixes Sent with the collector's answer. No EgressIP object is watched; where the RouteAdvertisements also advertises other networks the row names them and says the network cannot be told (`sharedWith`). The network Summary passes no host subnets and its sentence does not mention them; a MetalLB-created FRRConfiguration on the same router is never read. Do not widen the label rule to unicast networks: one RouteAdvertisements can cover several and the label does not say which VRF. `test/fixtures/frr/mixed-vrf-lite-leaked-evpn.json` with `test/fixtures/nns/bgp-mixed-vrfs.json` (`mixedNodeInput` in `bgpTesting.ts`) holds VRF-lite, leaked and EVPN side by side. `vrfBgpInContext` (`topology/bgp.ts`) is the one place the badge, the drawer and the finding ask. The VRF descriptor's `badge` draws a "BGP" pill toned by `BgpHealth` (established green, a session down amber, anything not visible or not reported neutral); an unadvertised VRF has none. `vrfBgpFacts` (`topology/bgpFacts.ts`) is the drawer's BGP section, facts carrying `section: 'BGP'`, which `FactList` draws under a heading after the main list; the FRR pod (owner reference of the node's BGPSessionStates) links through the `pod-terminal` `LinkOutProvider` to the console pod page's Terminal tab. With the sources forbidden or absent the badge says "selected by a RouteAdvertisements" and the drawer that session state is not visible. `bgp-session-not-established` fires per VRF when an Accepted RouteAdvertisements advertises its network and no reported session is Established; quiet without both sources. The network Summary's `BGP` row (`networkBgpSummary`) says which RouteAdvertisements advertise it, to which peers, and n of m nodes established. Prefixes shown are configured, not counted: counts and learned routes are the collector's (`ovn-recon-az0.4`), and peers as graph nodes are `ovn-recon-az0.5`. The Routes tab and the VRF drawer's route table carry `ROUTES_NOT_LISTED_NOTE` (`kernelRoutes.ts`) wherever NodeNetworkState is the table drawn: nmstate reports no daemon-installed (BGP) or connected routes. A RouteAdvertisements entry (VRF drawer, network Summary) shows its `spec.advertisements` as written (`advertisementDetail`: "(Accepted; advertises PodNetwork)"); what each type puts on the wire is not restated.

**Route provenance** (`nodeRouting.ts`, `ovn-recon-az0.3`): the one place the plugin reads the collector's two per-node runtime routes. With the collector gate on, `useNodeRouting(node, enabled, nnsRoutes)` fetches `fetchHostRoutes` and `fetchFrrBgpState` on mount and node change, each failing alone, nothing remembered; jest stubs it to "no answer" (`jest.setup.js`), and its own suite unmocks it. The pure `nodeRoutingRuntime` turns the answers into a `NodeRoutingRuntime`: `routes` (only from a live answer, never a `LIVE_PROBE_FAILED` fixture) are `NnsRoute` rows with `protocol`, `routeType` (anything but unicast) and, for a `bgp` route, `learnedFrom` (the best path for the prefix in FRR's table for the route's VRF; a path imported from another VRF takes its peer from that VRF's table). `hostRoutesAsRows` lists one entry per next hop so `groupEcmpRoutes` still folds them, drops the kernel's local/broadcast entries and per-interface `fe80::/64`, and keeps the MTU NodeNetworkState reports for the same route. `NodeRoutesBody` draws the collector's main table when there is one, with `ROUTES_FROM_KERNEL_NOTE` in place of the nmstate note, else NodeNetworkState's with the note and the collector's one-line failure. `NodeVisualization` lays the runtime over the watched context as `GraphContext.nodeRouting` (as `ovsBondRuntime`; findings and the VRF-to-network match keep NodeNetworkState), so the interface and VRF drawers read `routesInContext` / `getVrfRoutesForInterface(raw, nns, kernelRoutes)`. `KernelRouteTable` adds a Protocol column when any row has one, a "BGP" label and a "learned from <peer> (AS n), AS path ..." line, and a label for a non-unicast type. `vrfBgpFacts(bgp, runtime)` adds FRR's own numbers to the BGP section: per peer "(sent n, received n, up ..., dropped n times)" from the session's VRF, Prefixes Sent (each configured prefix against the peers' `advertised`), Routes Learned (the VRF's BGP table minus what it originates), or one "Sent and Learned: Not read" line when the BGP read failed.

**View toolbar** (`ViewToolbar.tsx`, `ovn-recon-nt4.3`): the physical graph and both logical ladders draw their controls through one PatternFly Toolbar, in a fixed left-to-right (and keyboard) order: filters, a "View options" menu of display toggles as checkboxes, zoom out / zoom in / reset as icon buttons, Legend, and at the end one group that wraps together: the freshness line, refresh and a "More actions" menu (View JSON, `SnapshotJsonModal`). Add a control there, not as a row of its own; `ViewToolbar.test.tsx` checks the order and that the three bodies use it. The options menu renders into `document.body`, so tests reach options through `viewToolbarTestUtils.ts`.

**Logical topology** (`NodeLogicalTopologyBody`, `ClusterLogicalTopologyBody`): Fetches JSON snapshots from the collector service at `/api/v1/snapshots/:nodeName`. Feature-gated by `useOvnCollectorFeatureGate`, which watches the `OvnRecon` CR for `spec.collector.enabled` (and names the primary's collector Deployment, `<name>-collector` in the target namespace).

**Collector states** (`ovn-recon-nt4.4`): `collectorApi.ts` remembers the last section-less aggregate, node snapshot and collector status for the browser tab (`rememberedClusterTopology`, `rememberedCollectorSnapshot`, `rememberedCollectorStatus`) and shares a request already in flight, so the ladders and `useCollectorState` paint what they were last shown and refresh over it; `jest.setup.js` forgets it between tests. Until the first payload the ladders draw a spinner in the canvas ("Assembling N node snapshots…"). A request no proxy route answers rejects with `CollectorUnreachableError` (every route tried, the likeliest first); `describeCollectorFailure` makes it one line ("Collector is not answering (HTTP 502)") with the routes behind an expandable Details (`collectorViewStates.tsx`). A route a collector older than the plugin lacks (today only `/ovs/bonds/`) 404s like a route that goes nowhere, so when every route 404s `fetchOvsBondState` probes `/lookup/` (400 with its usage line from any collector since `ovn-recon-tpp.1`) and rejects with `CollectorEndpointMissingError` ("Collector does not report OVS bond state: it is older than this plugin") if that answers; the collector's own 404 for an unknown node is passed on as `CollectorRequestError` (`ovn-recon-2am`). `CollectorStatus` polls `GET /api/v1/status` (`fetchCollectorStatus`, `ovn-recon-1zx`): the aggregate's envelope without its databases (per zone its node, age, health, OVN version and warnings), collected exactly as the aggregate is; a collector older than the route 404s it and the aggregate stands in, reduced by `statusFromAggregate`, for the rest of the tab. It says "Waiting for the collector" before the first answer, links a failure to the collector's Deployment, Pods and Events (`ResourceView` in `registry.ts`), and says "Warming cache: k of N nodes" while the start-up sweep runs (the status's `warmUp`, or a zone carrying `COLLECTOR_WARMING`). It no longer fetches the aggregate, so the cluster ladder fetches its own on first open, from the collector cache the status poll keeps warm.

**Attached counts** (`useNetworkWorkloads`, `ovn-recon-nfs.4`): the network page's Attached column does not watch the cluster's pods, whose list costs about 15 KB per pod. An OVN network is counted by the collector (`GET /api/v1/attachments`, `fetchNetworkAttachments`: per NAD and node, from the `Logical_Switch_Port` rows of its live zones; counts only, and a node outside `zones` reads unknown). Without that answer, or for a NAD outside OVN, pods are watched only in the namespaces that can hold an attachment (`attachmentWatchScope`). Where any namespace could (a NAD in a Multus global namespace, or more than 10 namespaces) nothing is read until the user presses Count pods, which lists once and keeps only the counts. The cluster default network has no Attached column. Do not add a cluster-wide pod watch here. The same counts feed the `workload-on-unmapped-node` finding (`ovn-recon-7i6.2`): `useClusterWatches` asks for them through `useCollectorAttachments` (shared with this column) only with the collector on and a Localnet network to check, and the rule is quiet without an answer.

**Cluster search** (`useClusterSearch` in the shell's title row): merges the collector's `/api/v1/lookup/{ip|mac|cidr|name}/{value}` hits with browser-side hits from the NodeNetworkStates the shell already watches. `clusterSearchModel.ts` is the pure part (input detection, merging, folding of covering routes, link building); result links use the `?select=` deep links of the three graph pages.

**Address book** (`addressBook.ts`, `ovn-recon-dp7.4`): the pure answer to "whose is this IP or MAC?", indexed from whatever the caller holds: zone databases (switch ports, router ports, NAT external IPs, load balancer VIPs when the services section is there), NodeNetworkStates and Nodes. `resolveAddress` returns every candidate tagged with its network and never picks one, because user-defined network subnets may overlap; it matches the exact address, never a containing subnet, and `AddressScope` narrows by what the caller knows (`network`, `preferNode`). `AddressOwners` draws the answer under the address: one owner by name, several as a count that opens the list. The NAT table scopes to its router's network (`addressBookForDatabase`, once per database object). The physical drawer's kernel route gateways use every watched NodeNetworkState plus the zone snapshot this tab remembers (`rememberedCollectorSnapshot`, collector gate on, not a degraded one); it makes no request for it, so with no remembered snapshot only host interfaces resolve. One source is a model rather than a list (`masqueradeIps.ts`, `ovn-recon-2n6.1`): an address in the node masquerade subnet (the Node's `k8s.ovn.org/node-masquerade-subnet`, else a gateway router's static route to it, else `169.254.0.0/17` and `fd69::/112`) gets a `masquerade` owner, sorted first, naming its role by offset (1 to 5 global, 6 to 10 reserved, then a gateway router and management port pair per network ID) and, for a pair, the network through the NADs' `k8s.ovn.org/network-id` (`findNetworkByNetworkId`; an ID two networks claim names none) when the caller passes `networks`. The formula is upstream's, not a contract, so OVN or a host holding the address (a router port, `physical_ips`, a NAT external IP, an interface) is recorded beside it and its network wins; `masquerade.basis` says `observed`, `derived` or `both`. A masquerade owner survives `network` scoping when it names no network and `preferNode` always. The cluster search lists a masquerade address as a result of its own, with its network. Add a source in `buildAddressBook`, not at a call site. A network's Summary (`masqueradeFacts` in `networkPageModel.ts`, `ovn-recon-2n6.3`) shows its Network ID from its NADs and, for a primary network, the pair in each masquerade subnet its own subnets' families use (the shell's Nodes name the subnet; `NetworkScopeBody` passes them), derived, and confirmed only where a zone snapshot the tab already remembers shows the gateway router address; with the collector on, a wired placement row links to `GR_<network, dashes as dots>_<node>` on its Routes and NAT tab.

**Links out to the console** (`src/linkOut/`, `ovn-recon-zdt.4`): a link to an object OVN Recon does not own is a `LinkTarget` resolved by the pure `registry.ts` against `ConsoleCapabilities`, and rendered by `ConsoleLink` / `SecondaryLinks` (`LinkOut.tsx`) as an in-app react-router link, or as plain text when no page is there. `useConsoleCapabilities` detects other plugins from the `pluginName` of navigation extensions (never page extensions, which would download the page) and CRDs from the `OVN_RECON_CRD_*` `console.flag/model` flags; `registry.test.ts` keeps those flags equal to `CRD_FLAGS`. Both drawers use it; add a destination as a `LinkOutProvider` in `registry.ts` instead of building a path at the call site. Network Observability's "View traffic" (`ovn-recon-vqd.1`) is such a provider: a secondary link on a Node, CUDN, UDN or Service target, offered only when `capabilities.netobserv` (the plugin's `NETOBSERV_LOKI_ENABLED` flag plus the `cluster` FlowCollector, read only once the plugin is seen) says the page would have data; the header comment of `registry.ts` records what was read from the netobserv source. Jest replaces the hook with "nothing loaded" (`jest.setup.js`) because the SDK does not load under jest.

**Cluster network configuration** (`cnoConfigModel.ts`, `ovn-recon-n7r.1`): the Network config tab and the chips under the Cluster header (each opens the tab) are drawn from one pure model, built once in `useExplorerData` (`networkConfigModel`) from `useNetworkConfigSources`, which `useClusterWatches` calls. It watches, by name and with the user's own token, the `operator.openshift.io` Network `cluster`, the `config.openshift.io` Network, ClusterOperator `network`, FeatureGate and Infrastructure, and four optional ConfigMaps in `openshift-network-operator`; no collector request. Each watch becomes a `Source` (`sourceOf`: loading, ok, absent, forbidden, error) and degrades on its own: the panel names what could not be read and draws the rest, with a spinner only until the first source answers. A row says whether its value is `set`, `default`, `reported` (a status, ConfigMap or Node annotation) or `unset`, with its source path and, where it applies, why it is immutable. Platform defaults live in the model's `DEFAULTS` table alone; a gated field that is absent reads as its default. The masquerade subnet row shows the configured value or default plus what the Nodes' `k8s.ovn.org/node-masquerade-subnet` annotation reports. Its capacity and address layout (`masquerade`, `ovn-recon-n7r.4`) are the Masquerade subnet card after the addressing section, built by `masqueradeLayoutModel.ts` from `masqueradeIps.ts` alone (never an offset of its own; capacity is the highest network ID that model still gives a pair): per family the subnet in effect (Node annotation, else the spec, else the default), nodes that disagree, room against the network IDs the NADs carry, and behind a toggle the global addresses and each primary network's pair, linked to its network scope. The capability checklist (`capabilities`, `ovn-recon-n7r.2`) is drawn first on the tab: one entry per advanced feature (route advertisements, EVPN, no-overlay, br-ex without an uplink, MultiNetworkPolicy, IPsec, hybrid overlay), each prerequisite `met`, `unmet` or `unknown` with the value read and its source path; a feature is `ready` only when all are met, and `unknown` when all that is left could not be read. A gated prerequisite names its feature gate. It also reads the RouteAdvertisements the shell watches and a VTEP list watch in `useClusterWatches` (`vteps`, undefined where the kind is not served or not visible), for notes only. Add a feature in `buildCapabilities`, reusing a shared prerequisite rather than restating it. `test/fixtures/network-config/default.json` is hand-written from the API types; `ocp-4.22-capture.json` beside it is a sanitised capture of a real 4.22 cluster (`n7r.5`). The applied-versus-spec comparison is `cnoAppliedModel.ts` (`n7r.5`): the ConfigMap `applied-cluster` holds the last applied spec as JSON under `data.applied`; a spec field that differs from it was refused or is still pending (a warning notice and the "Not applied yet" card), a field only the applied copy has is a default the operator filled in, and a forbidden or absent ConfigMap only says so on the Applied configuration row. The same file reads `gateway-mode-config`'s `mode` against routingViaHost.

**All UI components use PatternFly v6** to stay consistent with OpenShift 4.20+.

### Collector (`collector/`)

Go HTTP server at port 8090. Attempts live OVN interrogation via pod exec into `openshift-ovn-kubernetes` / `openshift-frr-k8s` namespaces. Falls back to static fixture files under `fixtures/snapshots/` on failure (adds `LIVE_PROBE_FAILED` warning in response).

Two per-node runtime reads (`ovn-recon-az0.4`, `collector/internal/server/node_reads.go`) are served the way `/api/v1/ovs/bonds/<node>` is: live on every request with a 3-second memo, the node's fixture or an empty answer marked `LIVE_PROBE_FAILED` when the probe fails, the collector's own 404 (naming the route) for an unknown node, and nothing in a query string.

- `GET /api/v1/frr/bgp/<node>`: what the node's FRR is doing, from `vtysh` in the `frr` container of the node's `frr-k8s` pod and nowhere else (`FRRRunnerForNode`). One exec reads `show bgp vrf all summary json` and the IPv4 and IPv6 unicast table of every VRF; a second reads `... neighbors <peer> advertised-routes json` for each Established unicast session. vtysh prints one JSON document per `-c`, read as a stream. Per VRF: peers (remote and local ASN, state, uptime, prefixes sent and received, connections dropped, what was advertised) and the BGP table. A node with no `frr-k8s` pod answers 200 with `available: false`, not a failed probe. Types `snapshot/frr_bgp_types.go`, schema `api/frr-bgp.schema.json`, fixtures `fixtures/frr-bgp/` (`FRR_BGP_DIR`).
- `GET /api/v1/host/routes/<node>`: the kernel routing tables with each route's protocol, from `ip -j route show table all` (each family apart, plus the VRF devices for table names) in a host-networked pod on the node (`HostNetworkRunnerForNode`): the `frr` container first, else the node's `ovnkube-node` pod, never a pod with its own network namespace. It is the superset of NodeNetworkState's routes that the Routes tab lacks on a node running BGP (nmstate never lists `bgp` or `kernel` routes); `destination` and `tableId` are spelled as NodeNetworkState's so the two can be matched, and the kernel's `local` table (255) is left out. Types `snapshot/host_routes_types.go`, schema `api/host-routes.schema.json`, fixtures `fixtures/host-routes/` (`HOST_ROUTES_DIR`).

**MCP server** (`collector/internal/mcpserver`, epic `ovn-recon-khy`, `docs/tasks/MCP_SERVER_PLAN.md`): read-only, stateless Streamable HTTP at `/mcp`, on with `COLLECTOR_MCP_ENABLED`. Twelve tools, each a file with a `register<Name>` function listed in `registrations` (`server.go`): `list_nodes`, `get_logical_summary`, `find`, `explain_policy`, `get_service`, `get_construct`, `trace_path` and `get_findings` read zone snapshots; `get_bond_state`, `get_bgp_state`, `get_host_routes` and `match_route` read the node at the moment of the call. Those four stand on the REST reads through `mcpserver.Source` (`internal/server/mcp_tools.go`), so a tool and its route cannot disagree: the node name is checked against the collector's node list before any exec, every other argument filters the answer and never reaches a command, and each answer carries `live` and `provenance` (`runtimeProvenance` in `node_runtime.go`), with the `LIVE_PROBE_FAILED` warning kept when a fixture stood in. `get_bgp_state` and `get_host_routes` wrap the two routes above (`ovn-recon-khy.12`); `get_host_routes` returns unicast routes only by default, 25 a page, with `tables` counting every table per protocol; `match_route` is a longest-prefix match over the same kernel routes in one table (the VRF's, else main) and reads no `ip rule`. None of them ties BGP to a network or RouteAdvertisements: that is `bgpModel.ts`, and belongs to `ovn-recon-khy.10`. Prompts (`prompts.go`: `diagnose_connectivity`, `explain_node`) may name only registered tools, in backticks; `prompts_test.go` checks it. A new tool also needs a task in the eval suite (`collector/evals`, its own Go module: `make -C collector eval-test` spends nothing and fails on a tool no task covers).

The plugin's clients are `fetchFrrBgpState` and `fetchHostRoutes` in `collectorApi.ts` (types `FrrBgpResponse`, `HostRoutesResponse` in `src/types.ts`): never remembered for the tab, and a collector older than the routes rejects with `CollectorEndpointMissingError` as `fetchOvsBondState` does (all three go through `fetchNodeRuntime`). `useNodeRouting` calls both (see Route provenance, under the plugin's architecture). NodeNetworkState is augmented, not replaced: the collector's table is used where it answers.

Canonical type contract shared across Go and TypeScript:
- Go types: `collector/internal/snapshot/types.go` (each other route's types in a sibling `*_types.go`)
- TypeScript types: `src/types.ts` (`LogicalTopologySnapshot` and related interfaces)
- JSON schema: `collector/api/logical-topology-snapshot.schema.json`

### Operator (`operator/`)

Kubebuilder-generated operator. Reconciles `OvnRecon` CRs (`recon.bewley.net/v1beta1`) into `Deployment`, `Service`, and `ConsolePlugin` resources. The primary instance (oldest CR) owns cluster-scoped resources. OLM bundle lives in `operator/bundle/`.

## Task Tracking

This project uses **bd** (beads) for issue tracking. The canonical store is an
embedded Dolt database under `.beads/`; it is not committed as ordinary files, and
there is no `bd sync` command. Cross-machine sync rides the code's Git remote under
`refs/dolt/data`:

```bash
bd prime              # Workflow context + memories (hooks run this on session start)
bd ready              # Find available work
bd show <id>          # View issue details
bd update <id> --status in_progress
bd close <id>
bd dolt push          # Publish Dolt history to origin
bd dolt pull          # Fetch Dolt history from origin (new clone: bd bootstrap)
```

The workflow rules come from `bd prime`, under the `team-maintainer` agent profile
(`bd config get agent.profile`). Two rules it does not cover:

- **Push beads from worktrees too.** `bd prime` falls back to "do not push" on a branch
  with no upstream, which is every session worktree. That caution is about the code
  branch: after changing a bead, still run `bd dolt pull` and then `bd dolt push`.
- **Close a bead when its PR merges**, not when the PR opens.

Do not treat any committed JSONL as the source of truth. See `.beads/README.md`.

Planning documents in `docs/tasks/` should include an `Initial Beads Backlog Mapping` section with a table of bead IDs.

## PR Notes

When creating PRs with `gh pr create`, use `--body-file <path>` for multiline bodies — avoid backticks in inline `--body` strings.
