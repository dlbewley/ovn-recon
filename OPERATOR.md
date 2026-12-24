# OVN Recon Operator

The OVN Recon Operator manages the lifecycle of the [OVN Recon](https://github.com/dlbewley/ovn-recon) console plugin on OpenShift. It provides a declarative way to deploy, configure, and automatically enable the plugin within the OpenShift Web Console.

See also [OLM-BUNDLE-GUIDE.md](docs/OLM-BUNDLE-GUIDE.md).

## Features

- **Automated Deployment**: Manages the plugin backend (Deployment and Service).
- **Logical Topology Collector**: Deploys the collector service for the logical topology views by default; `collector.enabled: false` opts out.
- **Console Integration**: Automatically creates `ConsolePlugin` resources and patches the OpenShift Console operator to enable the plugin.
- **Security Hardened**: Runs as non-root with minimal capabilities and mandatory seccomp profiles.
- **Observability**: Uses standard Kubernetes Status Conditions and Events for clear state reporting.
- **Cleanup Safety**: Uses finalizers to ensure all cluster-scoped resources and operator patches are removed when the custom resource is deleted.
- **Multi-instancing Protected**: Logic ensures only the primary (oldest) instance manages cluster-wide configurations like the Console operator.

---

## API Reference (`OvnRecon` CRD)

The operator reacts to the `OvnRecon` custom resource (Group: `recon.bewley.net`, Preferred Version: `v1beta1`, Scope: `Cluster`).

### Spec Configuration

Every field is optional; an empty `spec` is a complete, working install. The defaults
below are applied by the **operator at reconcile time**. The CRD schema declares none,
so an omitted field stays omitted in the stored object and follows the operator's
current default across upgrades instead of freezing the value that was current when
the object was created. To see what the operator actually resolved, read
[`status.effective`](#effective-configuration-statuseffective).

The exception is an object made with the console's **Create OvnRecon** form. The form
draws an omitted boolean as an unticked box, so the sample that fills it in writes out the
switches that default to `true` (`consolePlugin.enabled`, `collector.enabled`,
`collector.cache.enabled`, `collector.cache.storage.managed`). They start ticked, and
unticking one turns it off. The created object stores those values and keeps them if a
later release changes a default; remove the fields, or delete and recreate the object, to
pick up the new defaults.

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `targetNamespace` | `string` | `ovn-recon` | The namespace where namespaced resources (Deployment, Service) are created. |
| `operator.logging.level` | `string` | `info` | Operator log level. Allowed: `error`, `warn`, `info`, `debug`, `trace`. |
| `operator.logging.events.minType` | `string` | `Normal` | Minimum Kubernetes event type emitted by the operator. Allowed: `Normal`, `Warning`. |
| `operator.logging.events.dedupeWindow` | `string` | `5m` | Event deduplication window used by the operator event recorder. |
| `consolePlugin.displayName` | `string` | `OVN Recon` | The name displayed in the OpenShift console. |
| `consolePlugin.enabled` | `bool` | `true` | If true, the operator will patch the OpenShift Console configuration to enable the plugin. |
| `consolePlugin.image.repository`| `string` | _release image_ | Plugin backend image repository. Unset runs the image the operator release declares (`RELATED_IMAGE_PLUGIN`, rewritten by mirrored installs), falling back to `quay.io/dbewley/ovn-recon`. |
| `consolePlugin.image.tag` | `string` | _operator's own version_ | Plugin backend image tag. Defaults to `OPERATOR_VERSION` (stamped into the CSV at release), falling back to `latest` only when that is unset or `dev` — i.e. for `make deploy` development installs. |
| `consolePlugin.image.pullPolicy`| `string` | `IfNotPresent` | Plugin backend ImagePullPolicy. |
| `consolePlugin.logging.level` | `string` | `info` | Console plugin backend log level. Allowed: `error`, `warn`, `info`, `debug`. |
| `consolePlugin.logging.accessLog.enabled` | `bool` | `false` | Enables request access logging in the console plugin backend. |
| `consolePlugin.integration.resourceTabs` | `bool` | `false` | Adds an **OVN Recon** tab to the console's Node, ClusterUserDefinedNetwork, UserDefinedNetwork and NetworkAttachmentDefinition details pages. See [Console Integration](#console-integration). |
| `consolePlugin.integration.resourceActions` | `bool` | `false` | Adds an **Open in OVN Recon** action to the actions menu of the same four kinds. See [Console Integration](#console-integration). |
| `collector.enabled` | `bool` | `true` | Enables logical topology features backed by the collector service. |
| `collector.image.repository`| `string` | _release image_ | OVN collector image repository. Unset runs the image the operator release declares (`RELATED_IMAGE_COLLECTOR`), falling back to `quay.io/dbewley/ovn-collector`. |
| `collector.image.tag` | `string` | _inherits `consolePlugin.image.tag`_ | OVN collector image tag. |
| `collector.image.pullPolicy`| `string` | _inherits `consolePlugin.image.pullPolicy`_ | OVN collector image pull policy. |
| `collector.probeNamespaces` | `[]string` | `["openshift-ovn-kubernetes","openshift-frr-k8s"]` | Namespaces where collector is granted pod read/exec access. |
| `collector.logging.level` | `string` | `info` | Collector log level. Allowed: `error`, `warn`, `info`, `debug`, `trace`. |
| `collector.logging.includeProbeOutput` | `bool` | `false` | Includes raw probe command output in collector logs when enabled. |
| `collector.cache.enabled` | `bool` | `true` | Enables disk-backed caching of zone snapshots. |
| `collector.cache.ttlSeconds` | `int32` | `120` | Freshness window for cached snapshots; floored at `30`. |
| `collector.cache.storage.mode` | `string` | `auto` | Cache backing. `auto` uses a PVC and falls back to EmptyDir (Warning event) when the claim cannot be provisioned; `EmptyDir` never uses a PVC, even with `managed: true`; `PVC` requires persistent storage and never falls back. Explicit values are always honored. |
| `collector.cache.storage.managed` | `bool` | `true` | Operator creates and owns the cache claim (RWO, GC'd with the CR). Explicit `false` removes a previously managed claim. |
| `collector.cache.storage.claimName` | `string` | `<collector>-cache` | Claim to mount (and to create, in managed mode). |
| `collector.cache.storage.size` | `string` | `1Gi` | Managed claim size. |
| `collector.cache.storage.storageClassName` | `string` | _cluster default_ | Managed claim StorageClass. |
| `mcp.enabled` | `bool` | `false` | Turns on the collector's read-only MCP endpoint (`/mcp`) and its registration with an MCP gateway, and adds the `models` container and nine named reads to the collector ([what it adds](#what-mcp-adds-to-the-collector-pod)). Needs the collector. See [MCP Server](#mcp-server). |
| `mcp.gateway.mode` | `string` | `auto` | Gateway to register with. `auto` uses the Kuadrant MCP gateway when its API is installed and otherwise registers nowhere; `kuadrant` requires it; `praxis` is reserved and not supported yet; `none` never registers. |
| `mcp.gateway.prefix` | `string` | `ovnrecon_` | Prefix the gateway puts on this server's tool names. Lowercase letters, digits and underscores. |
| `mcp.auth.mode` | `string` | `gateway` | Who authenticates a caller of `/mcp`. `gateway`: a gateway in front of the collector does, and the collector trusts what the NetworkPolicy admits. `direct`: the collector does, with a Kubernetes token. See [Direct access](#direct-access-without-a-gateway). |
| `mcp.auth.audiences` | `[]string` | none | Direct mode: audiences a token must have been issued for. Empty accepts any token the API server accepts for itself. |
| `mcp.auth.resourceURL` | `string` | from the request | Direct mode: the endpoint's public URL, published as the metadata's `resource`. |
| `mcp.auth.authorizationServers` | `[]string` | none | Direct mode: issuer URLs published as `authorization_servers`. None is published unless set. |

### Migration Notes

- New hierarchical fields are preferred: `consolePlugin.image.*`, `collector.enabled`, `collector.image.*`, and `collector.probeNamespaces`.
- `v1beta1` is the only API version the CRD declares. `v1alpha1` (storage version through v0.2.3-a8, unserved since v0.3.1-b2, Go types removed in v1.0.3-a5) was kept declared as an unserved placeholder in v1.0.4 and v1.0.5 and has now been removed entirely. Update any manifests still declaring `apiVersion: recon.bewley.net/v1alpha1` to `v1beta1` (the schemas were identical).
- Why the placeholder was needed: Kubernetes never removes an entry from a CRD's `status.storedVersions` on its own, so every cluster first installed while `v1alpha1` was the storage version still listed it. The apiserver and OLM both reject a CRD update that drops a listed stored version, and OLM applies the CRD before the CSV, so a release that removed `v1alpha1` outright could never run on those clusters to clean up. v1.0.4 and v1.0.5 therefore kept the version declared and, on startup, rewrote every `OvnRecon` (re-encoding it as `v1beta1`) and set `status.storedVersions` to `[v1beta1]`. v1.0.6 removed that startup migration; the manual steps below are the remedy for any cluster that skipped both releases.
- **Upgrade through v1.0.4 or v1.0.5 first.** The OLM upgrade graph does this on its own (each release replaces the previous stable one, so a cluster on 1.0.3 passes through 1.0.4 and 1.0.5). Jumping from v1.0.3 or older straight to a release newer than v1.0.5, bypassing the upgrade graph (for example by applying the CRD with `make install` or `oc apply`), fails with `risk of data loss updating "ovnrecons.recon.bewley.net": new CRD removes version v1alpha1 that is listed as a stored version`. Run the migration by hand and then let OLM retry. A failed InstallPlan is not retried on its own, even with automatic approval:
  ```
  oc get ovnrecons.recon.bewley.net -A -o yaml | oc replace -f -
  oc patch crd ovnrecons.recon.bewley.net --subresource=status --type=merge -p '{"status":{"storedVersions":["v1beta1"]}}'
  oc delete installplan -n <operator-namespace> <failed-installplan>
  ```
- Since v1.0.4 the CRD schema declares **no defaults**; the operator applies them at reconcile time and reports the result in `status.effective`. Objects created under earlier releases still carry the values the old schema wrote into them at creation (for example `collector.enabled: false`, `collector.cache.storage.managed: false`, `mode: EmptyDir`, or an `image.repository`), and the operator honors an explicit value. Remove the fields you want to follow the current defaults:
  ```
  oc patch ovnrecon <name> --type=json -p '[
    {"op":"remove","path":"/spec/collector/enabled"},
    {"op":"remove","path":"/spec/collector/cache/storage/managed"},
    {"op":"remove","path":"/spec/collector/cache/storage/mode"}
  ]'
  ```
  Paths that are already absent make the patch fail; drop those entries and re-run. The one exception is `image.repository`: a repository equal to the built-in default is treated as unset, so such objects follow `RELATED_IMAGE_*` again without editing.
- The legacy alias fields have been **removed**; only the hierarchical fields remain:
  - `image.*` → `consolePlugin.image.*`
  - `featureGates.ovn-collector` → `collector.enabled`
  - `collectorImage.*` → `collector.image.*`
  - `collectorProbeNamespaces` → `collector.probeNamespaces`
- A resource still setting only a removed field falls back to that setting's default (the
  CRD schema prunes unknown fields), so migrate any remaining manifests to the
  hierarchical spelling.
- If `operator.logging`, `consolePlugin.logging`, or `collector.logging` are omitted, runtime behavior matches prior defaults:
  - operator and component log levels default to `info`
  - operator events default to `minType=Normal` with `dedupeWindow=5m`
  - plugin access logs and collector probe output logging remain disabled

### Feature Gate Notes

- `collector.enabled` gates the logical topology capabilities and defaults to true (also when omitted entirely).
- Collector deployment targets the same namespace as `targetNamespace`.
- When enabled, the operator reconciles collector Deployment and Service resources named `<ovnrecon-name>-collector`.
- When enabled, the operator also reconciles collector ServiceAccount/ClusterRole and RoleBindings in each `collector.probeNamespaces` entry.
- Current default mode is standalone Deployment; DaemonSet support is a planned future evolution for per-node collection scale.

### Console Integration

OVN Recon can add to console pages it does not own, but only when an administrator asks.
Both switches are **off by default**: installing or upgrading the operator changes nothing
on the Node or network pages until one is turned on.

| Switch | What it adds |
|--------|--------------|
| `consolePlugin.integration.resourceTabs` | An **OVN Recon** tab on the details page of a Node (that node's physical topology, with links to the full physical and logical pages), a ClusterUserDefinedNetwork, a UserDefinedNetwork and a NetworkAttachmentDefinition (the network's findings, summary and placement by node, with a link to the full network page). |
| `consolePlugin.integration.resourceActions` | An **Open in OVN Recon** action in the actions menu of the same four kinds: a Node opens its physical topology, a network its network page. |

```bash
oc patch ovnrecon ovn-recon --type=merge -p '{
  "spec": {
    "consolePlugin": {
      "integration": { "resourceTabs": true, "resourceActions": true }
    }
  }
}'
```

Set a switch to `false`, or remove it, to take the additions away again.

- The switches are **cluster-wide**, not per user: they apply to everyone who uses the console.
- The plugin reads them from the primary `OvnRecon`'s `status.effective.consolePlugin.integration`,
  never from the spec, so they take effect once the operator has reconciled the change.
- They **fail closed**. The plugin shows nothing when there is no `OvnRecon`, when the operator
  has not published the fields (an operator older than these switches), when the resource cannot
  be read, or when the console user may not read `OvnRecon` resources. A user without read access
  to `ovnrecons.recon.bewley.net` therefore never sees the tabs or actions, even with the switches on;
  the `ovnrecon-viewer-role` ClusterRole grants that access.
- Each tab and action is a console extension that requires a feature flag
  (`OVN_RECON_RESOURCE_TABS`, `OVN_RECON_RESOURCE_ACTIONS`) which only these switches set.

### Collector NetworkPolicy

The operator creates a NetworkPolicy named `<name>-collector` in the target namespace that
admits ingress to the collector pods on TCP 8090 only from:

- the plugin pods of the same `OvnRecon` (the console reaches the collector through the plugin
  pod's nginx, not through a `ConsolePlugin` proxy), and
- with MCP registered, the namespaces of the MCP gateway and of its broker, and
- with `spec.mcp.auth.mode: direct`, the cluster's ingress routers (namespaces labelled
  `policy-group.network.openshift.io/ingress: ""`), so a Route can reach `/mcp`.

It applies **whether or not MCP is enabled**. The collector checks REST callers itself
([below](#who-may-see-live-ovn-data)), but with `mcp.auth.mode: gateway` it trusts whoever can
reach `/mcp`. Anything else that called
the collector Service directly (a Route you added, a script in another namespace) stops
working; `oc port-forward` is not affected.

### Who may see live OVN data

The collector serves its REST routes, and so the logical topology views, the OVN part of search,
bond state, BGP state and kernel routes, only to console users who may `get` `nodes`. The console
forwards the signed-in user's token with each plugin request; the collector asks the API server
whose it is (a `TokenReview`) and whether that user may get nodes (a `SubjectAccessReview`).

- There is no switch for this. To let a user in, grant a role that can get nodes, for example
  `oc adm policy add-cluster-role-to-user cluster-reader <user>`. A verdict is reused for 30
  seconds, so a change can take that long to count.
- Anyone else sees "You need permission to get nodes to see live OVN data". The views drawn from
  Kubernetes resources keep following the user's own permissions.
- The operator sets `COLLECTOR_REST_AUTH_MODE=token` on the collector and binds its ServiceAccount
  to the built-in `system:auth-delegator` ClusterRole (`<name>-collector-auth-delegator`) while
  the collector is enabled.
- The check is on the signed-in user. While you impersonate another user in the console, the
  collector still sees you.
- A collector image older than this check, pinned with `spec.collector.image`, ignores the setting
  and answers every console user.

### MCP Server

`spec.mcp.enabled: true` switches on the collector's read-only Model Context Protocol endpoint
and, where a gateway is found, registers it. Off by default.

With the Kuadrant MCP gateway (Red Hat Connectivity Link) installed, the operator finds the
cluster's `MCPGatewayExtension`, reads the `Gateway` it names, and creates in the target
namespace, owned by the `OvnRecon`:

- an `HTTPRoute` `<name>-mcp` attached to the Gateway's backend listener (`mcps`, or the first
  wildcard listener that is not the public one), with hostname `<name>.<listener wildcard>`
  and the collector Service as its only backend, matching `/mcp` only;
- an `mcp.kuadrant.io/v1` `MCPServerRegistration` `<name>-mcp` pointing at that route, with
  `spec.prefix` and `spec.path: /mcp`.

Turning MCP off, or changing the mode to `none`, removes both. The gateway's
`MCPServerRegistration.spec.prefix` is immutable, so a new prefix replaces the registration.

#### What MCP adds to the collector pod

With `spec.mcp.enabled: true` the collector pod gains a second container, `models`
(`ovn-recon-khy.10.1`): the plugin's own derived models running under Node, which the MCP tool
`get_network_config` needs. The collector calls it over a Unix socket on a memory-backed
`emptyDir` the two containers share. It has no port, makes no request to the cluster and has a
read-only root filesystem. It carries no probes: if it is down, that one tool says so and
everything else the collector serves is unaffected.

Its image follows the collector's and has no setting of its own, because the two share a wire
contract and must be the same build: with nothing pinned it is `RELATED_IMAGE_COLLECTOR_MODELS`
(`quay.io/dbewley/ovn-collector-models` at the release tag); with `collector.image.repository`
or a tag pinned it is `<collector repository>-models:<collector tag>`. **A pinned collector tag
that has no matching `-models` image leaves the pod in `ImagePullBackOff` while MCP is on**;
that image exists for releases from the one that introduced the sidecar. A mirror of a custom
collector repository needs the `-models` repository beside it.

The same switch grants the collector's ServiceAccount nine reads, each `get` on one named
object, for that tool:

| Granted by | Objects |
|---|---|
| ClusterRole and ClusterRoleBinding `<name>-collector-network-config` | `operator.openshift.io` Network `cluster`; `config.openshift.io` Network `cluster`, FeatureGate `cluster`, Infrastructure `cluster`, ClusterOperator `network` |
| ClusterRole `<name>-collector-network-config-configmaps`, bound only by a RoleBinding of that name in `openshift-network-operator` | ConfigMaps `applied-cluster`, `gateway-mode-config`, `mtu`, `ovn-kubernetes-config-overrides` |

No `list`, no `watch`, no Secrets. Every MCP caller the collector admits sees the answer, whatever
that caller may read themselves; in `mcp.auth.mode: direct` that is anyone who may `get` `nodes`.
The operator's own ClusterRole holds the same reads so that it may grant them (its ConfigMap read
is by those four names in any namespace, since OLM has no way to scope an operator's permission
to another namespace). Turning MCP off removes the container, the roles and the bindings.

The operator does not create a `Gateway`, an `MCPGatewayExtension`, an `AuthPolicy` or a
`ReferenceGrant`, and it does not check that the Gateway's `allowedRoutes` admit a route from
the target namespace. With several `MCPGatewayExtension`s it picks a `Ready` one, then the
first by namespace and name. Authentication and per-tool authorization are the gateway's.

A gateway problem never fails the reconcile. The outcome is in `status.mcp`:

```bash
oc get ovnrecon ovn-recon -o jsonpath='{.status.mcp}' | jq
```

| Field | Meaning |
|-------|---------|
| `mode` | What the mode resolved to: `kuadrant`, `praxis` or `none`. |
| `registered` | Whether the registration objects exist. Whether the gateway accepted them is on the `MCPServerRegistration`'s own `Ready` condition. |
| `reason`, `message` | The outcome; `reason` is also the `MCPRegistered` condition's reason. See `docs/EVENT_REASON_CATALOG.md`. |
| `registrations` | The objects the operator created. |
| `gateway` | The Gateway and listener the route attaches to. |
| `endpoint` | The gateway's MCP URL for clients outside the cluster; absent when it cannot be worked out. See [below](#how-the-endpoint-is-worked-out). |

`status.mcp` is absent while MCP is off.

#### How the endpoint is worked out

Neither gateway API publishes the address clients use, so `status.mcp.endpoint` is derived, and
`status.mcp.message` ends with where it came from ("endpoint https://... from Route ...") or why
there is none:

1. **Host.** The `MCPGatewayExtension`'s `spec.publicHost`, else the hostname of the Gateway
   listener its `targetRef.sectionName` names. `publicHost` is a host, not a URL: a scheme or
   path written there is ignored. With neither, or with only a wildcard hostname, there is no
   endpoint.
2. **A `publicHost` that names a port** (`mcp.example.com:8443`) is taken as written, with the
   listener's scheme, and no Route is looked for.
3. **A Route in front.** Otherwise the operator lists the OpenShift Routes in the Gateway's
   namespace for one whose `spec.host` is that host, whose `spec.path` (if set) covers `/mcp`,
   and which no router has refused. If there is one, the endpoint is `https://<host>/mcp` when
   the Route has `spec.tls` (edge, reencrypt or passthrough) and `http://<host>/mcp` when it
   has not. The listener's own port is then left out: it is what the Route forwards to (often
   plain HTTP on 8080), not a port a client can reach.
4. **No Route, or no Route API.** The listener's protocol and port stand
   (`http://<host>:8080/mcp`, or no port when it is 80 or 443), which is right where a
   `LoadBalancer` Service exposes the Gateway and wrong where something the operator cannot see
   does. The message says no Route was found, so check the address before handing it out.
5. **Routes could not be read** (the operator's role lacks `list` on `routes.route.openshift.io`,
   as after a manual install with an older role): no endpoint is reported, since a wrong one is
   worse than none.

The operator only reads Routes and creates none. It does not know about a router on other
ports than 80 and 443, an Ingress, or a load balancer or proxy outside the cluster. Nothing
watches the Gateway or its Routes: the endpoint is worked out again at every reconcile, and at
least every five minutes while MCP is on, so a Route created later shows up within that time.

#### Registering with the Connectivity Link MCP gateway

Nothing in this section has been run against a real gateway: the operator's registration is
tested in envtest with stand-in CRDs. The gateway's side is taken from the Red Hat Connectivity
Link 1.5 guides *Install the MCP gateway*, *Register MCP servers and create policies* and
*Troubleshoot*; treat the commands as unverified until you have run them.

What must exist before `spec.mcp.enabled: true` can register anything, none of it created by
this operator:

- the MCP gateway installed, with a `Gateway` that has a listener for backend MCP servers and
  an `MCPGatewayExtension` that targets it and is `Ready`;
- that listener's `allowedRoutes` admitting an `HTTPRoute` from the OvnRecon target namespace
  (the guide's example uses `namespaces.from: All`);
- an `AuthPolicy` on the gateway if callers are to be authenticated. Without one the gateway
  serves OVN Recon's tools to anyone who can reach it.

Then turn MCP on and read the outcome from both sides:

```bash
oc patch ovnrecon ovn-recon --type=merge -p '{"spec":{"mcp":{"enabled":true}}}'
oc get ovnrecon ovn-recon -o jsonpath='{.status.mcp}' | jq    # the operator's side
oc get mcpsr -A                                               # the gateway's side
```

`status.mcp.registered: true` says the operator wrote its two objects. Whether the gateway
took them is the `MCPServerRegistration`'s own status: the guide's `oc get mcpsr` output has a
`READY` column and a `TOOLS` column with the number of tools discovered, which should read
`True` and `9`. The gateway federates prompts as well as tools and puts the prefix on both, so
a client of the gateway sees `ovnrecon_list_nodes`, `ovnrecon_diagnose_connectivity` and so on.

To check from a client, the guide's procedure is an `initialize` call against the gateway's
`/mcp` URL (`status.mcp.endpoint`, [when the operator could work it out](#how-the-endpoint-is-worked-out)), then `tools/list` and
`prompts/list` with the `mcp-session-id` header the first call returned.

Two things to know about the prefix:

- The prompts are written by the collector, which never learns the prefix (so that the same
  server works behind any gateway). Their text names tools bare: `find`, not `ovnrecon_find`.
  Whether an agent behind the gateway maps one to the other without help has not been tried.
- `spec.mcp.gateway.prefix` can be changed, but the gateway's field is immutable: the operator
  deletes the registration and creates a new one, and clients see the tools renamed.

#### Direct access, without a gateway

`spec.mcp.auth.mode: direct` is for a cluster with no MCP gateway. It is off by default. The
collector then authenticates each caller of `/mcp` itself:

```yaml
spec:
  mcp:
    enabled: true
    auth:
      mode: direct
```

- A request needs `Authorization: Bearer <token>`, where the token is one the cluster's API
  server accepts: an OpenShift OAuth access token (`oc whoami -t`) or a ServiceAccount token
  (`oc create token <sa>`). The collector asks the API server who the token belongs to (a
  `TokenReview`) and whether that user may `get` `nodes` (a `SubjectAccessReview`). A scoped
  OAuth token is judged by its scopes.
- No token, or one the API server rejects: `401` with a `WWW-Authenticate: Bearer
  resource_metadata=...` challenge. A user who may not get nodes: `403`. Every admitted caller
  sees the same read-only data.
- The token is sent to the API server in that one `TokenReview` and nowhere else. It is not
  logged, and the collector's own calls keep using the collector's ServiceAccount. A verdict is
  reused for 30 seconds, keyed by a digest of the token, so a revoked token or a removed role
  binding can keep working for that long.
- The REST routes under `/api/v1/` make the [same check](#who-may-see-live-ovn-data) in every
  mode. `audiences` does not apply to them. The health routes are open.

What the operator does in direct mode:

- sets `COLLECTOR_MCP_AUTH_MODE=direct` (and the optional settings) on the collector Deployment;
- registers with **no** gateway, whatever `gateway.mode` says (`status.mcp.reason` is
  `MCPDirectAccess`): a gateway calls without a token the API server knows, and would be refused;
- adds the ingress routers to the collector NetworkPolicy, by the namespace label
  `policy-group.network.openshift.io/ingress: ""`, which the OpenShift network security guide
  documents for allowing external traffic "regardless of the router configuration" on
  OVN-Kubernetes. It admits no other namespace.

The operator creates no Route. To reach the endpoint from outside the cluster, create one that
terminates TLS and is limited to the MCP path, and a second for the metadata document:

```yaml
apiVersion: route.openshift.io/v1
kind: Route
metadata:
  name: ovn-recon-mcp
  namespace: ovn-recon
spec:
  path: /mcp                    # not / : the REST API is for the console plugin
  to: {kind: Service, name: ovn-recon-collector}
  port: {targetPort: 8090}
  tls: {termination: edge, insecureEdgeTerminationPolicy: Redirect}
---
apiVersion: route.openshift.io/v1
kind: Route
metadata:
  name: ovn-recon-mcp-metadata
  namespace: ovn-recon
spec:
  host: <the host the first Route was given>
  path: /.well-known/oauth-protected-resource
  to: {kind: Service, name: ovn-recon-collector}
  port: {targetPort: 8090}
  tls: {termination: edge, insecureEdgeTerminationPolicy: Redirect}
```

Limits to know before relying on it:

- **A client has to be given a token.** The metadata at
  `/.well-known/oauth-protected-resource/mcp` names no authorization server unless
  `auth.authorizationServers` is set, so an MCP client cannot run an OAuth flow on its own; it
  must be configured with a bearer token. OpenShift's built-in OAuth server has no dynamic
  client registration and no client ID metadata documents, issues tokens that are not bound to
  a resource, and is replaced altogether on clusters using external OIDC, so the operator does
  not guess an issuer. Set `authorizationServers` only for an issuer that MCP clients can
  register with and whose tokens the API server accepts. Supplying a token by hand is also how
  Red Hat OpenShift AI's gen AI playground connects to an MCP server (its "Access token" field).
- **On a cluster using external OIDC** the built-in OAuth server and its tokens do not exist,
  so `oc whoami -t` style tokens are not available. Direct mode then accepts the identity
  provider's tokens and ServiceAccount tokens, as far as the API server does.
- **Tokens are not bound to this server by default.** Any token the API server accepts is
  accepted, so a caller hands the collector a credential that is good for the whole API. The
  collector does nothing with it but the review. To accept only tokens minted for this server,
  set `auth.audiences` and use `oc create token <sa> --audience=<audience>`; OAuth access
  tokens then stop working, because they carry no audience.
- Between the router and the collector pod the request, token included, is plain HTTP on the
  cluster network, as for any edge-terminated Route.
- Direct mode was tested against stand-in review APIs and envtest, not against a live
  cluster's OAuth server or router.

#### Using the server from OpenShift Lightspeed

Not run: no part of this was tried against OpenShift Lightspeed. The fields are from the
OpenShift Lightspeed 2.0 *Configure* guide ("Enabling a custom MCP server" and "Connecting
OpenShift Lightspeed to an MCP gateway"), where custom MCP servers are behind a feature gate
and cluster interaction is a Technology Preview.

Lightspeed takes extra MCP servers from the `OLSConfig` named `cluster`: add `MCPServer` to
`spec.featureGates` and an entry to `spec.mcpServers`. Its pods cannot call the collector
Service directly, because the [collector NetworkPolicy](#collector-networkpolicy) admits only
the plugin, the gateway and (in direct mode) the ingress routers. That leaves two ways in.

Through the gateway, which is one MCP server as far as Lightspeed can tell:

```yaml
apiVersion: ols.openshift.io/v1alpha1
kind: OLSConfig
metadata:
  name: cluster
spec:
  featureGates:
    - MCPServer
  mcpServers:
    - name: mcp-gateway
      url: https://<gateway address>/mcp      # status.mcp.endpoint, when the operator derived it
      timeout: 30
      headers:
        - name: Authorization
          valueFrom:
            type: kubernetes                  # sends the asking user's bearer token
```

Whether the gateway accepts that token is up to its `AuthPolicy`; the Connectivity Link
examples validate a JWT from an external issuer, which an OpenShift OAuth token is not. Where
the gateway hosts several virtual MCP servers, the guide selects one with an
`X-Mcp-Virtualserver` header whose value comes from a Secret (`valueFrom.type: secret`,
`secretRef.name`, key `header`).

Without a gateway, in [direct mode](#direct-access-without-a-gateway), with the Route that
section describes as the URL:

```yaml
spec:
  featureGates:
    - MCPServer
  mcpServers:
    - name: ovn-recon
      url: https://<the /mcp Route's host>/mcp
      timeout: 30
      headers:
        - name: Authorization
          valueFrom:
            type: kubernetes
```

This is the pairing direct mode was built for: Lightspeed forwards the token of the person
asking, and the collector admits them if they may `get` `nodes`. Tool names are bare here, as
there is no gateway to prefix them. Unverified beyond the fields themselves: that Lightspeed's
pods trust the certificate the Route presents, and that a user's token reaches the collector
unchanged.

Before relying on either:

- **Check the field names on your cluster.** The guide's procedures use `url`, `timeout` and
  `headers` as above, but its own `OLSConfig` API reference lists `streamableHTTP` and
  `valueFrom` under `spec.mcpServers[]` instead. `oc explain olsconfig.spec.mcpServers` shows
  which shape the installed operator takes.
- **Tool output is not redacted.** The guide warns that content returned by an MCP server's
  tools bypasses the filtering and redaction configured in `OLSConfig`. OVN Recon's answers
  carry pod names, namespaces, IP and MAC addresses and ACL matches.
- **Prompts may not be offered.** The guide describes Lightspeed discovering and calling tools
  and says nothing of MCP prompts, so `diagnose_connectivity` and `explain_node` may be
  unreachable from it; the tools work without them.
- Tool calling must be enabled for the LLM provider, and the guide notes that small models
  choose tools poorly.

### Status Conditions

| Condition Type | Description |
|----------------|-------------|
| `Available` | `True` if the backend Deployment is ready. |
| `PluginEnabled`| `True` if the plugin is successfully enabled in the OpenShift Console operator state. |
| `NamespaceReady`| `True` if the `targetNamespace` exists and is accessible. |
| `ServiceReady` | `True` if the backend Service is reconciled. |
| `ConsolePluginReady` | `True` if the `ConsolePlugin` resource is reconciled. |
| `MCPRegistered` | `True` while the MCP gateway registration objects exist. `False` with reason `MCPDisabled` on an install that does not use MCP. |

### Effective Configuration (`status.effective`)

Because the spec is sparse, the operator publishes the configuration it resolved and is
acting on under `status.effective`: spec values where set, otherwise the operator's
defaults and the images the release declares. It is what an explicit spec would have to
say to reproduce the current behaviour.

```bash
oc get ovnrecon ovn-recon -o jsonpath='{.status.effective}' | jq
```

| Field | Meaning |
|-------|---------|
| `observedGeneration` | Spec generation the values were resolved from. |
| `targetNamespace` | Namespace the workload runs in. |
| `operator.logLevel`, `operator.eventMinType`, `operator.eventDedupeWindow` | Operator policy. Follows the **primary** OvnRecon, so it can differ from this object's spec. |
| `consolePlugin.enabled`, `displayName`, `image`, `pullPolicy`, `logLevel`, `accessLog` | Resolved console plugin settings; `image` is the full reference the Deployment runs. |
| `consolePlugin.integration.resourceTabs`, `resourceActions` | Whether the console integration switches are on. The plugin reads these, not the spec. |
| `collector.enabled`, `image`, `pullPolicy`, `probeNamespaces`, `logLevel`, `includeProbeOutput` | Resolved collector settings. |
| `collector.cache.enabled`, `ttlSeconds` | Cache on/off and freshness window after the `30` s floor. |
| `collector.cache.mode` | Requested backing: `auto`, `EmptyDir` or `PVC`. |
| `collector.cache.backing` | What the collector Deployment **actually mounts** (`PVC` or `EmptyDir`) after any auto-mode fallback. Empty while the collector is disabled. |
| `collector.cache.fallbackReason` | Why auto mode fell back to `EmptyDir`, when it did. |
| `collector.cache.claimName`, `managed`, `size`, `storageClassName` | The claim in use or being created. |
| `mcp.enabled`, `gatewayMode`, `prefix`, `authMode` | Resolved `spec.mcp`. `gatewayMode` is the requested mode; what it resolved to is `status.mcp.mode`. `authMode` is `gateway` or `direct`. |

---

## OpenShift Version Compatibility

### Current state

Published releases up to and including `v0.3.7` support OpenShift 4.20 and later, and continue to
work on newer consoles — the `v0.3.7` plugin was verified running on a 4.22.8 console. One operator
version, one bundle, channels `stable` and `latest`, one plugin image.

Releases **after** `v0.3.7` target OpenShift 4.22+ only. See [The 4.22 break](#the-422-break).

### Why this changes at 4.22

The console plugin is not self-contained. OpenShift Console supplies React, react-router, and react-i18next to dynamic plugins at runtime through webpack module federation's shared scope, and **OpenShift 4.22 changes those shared modules** — React 17 to 18, react-router 5 to 7, react-i18next 11 to 16.

The incompatibility is **one-way**, which is easy to get wrong:

- **Old plugin on a new console: works.** Observed — the React 17 build (`v0.3.7`, SDK 1.8.0) runs on a 4.22.8 console with no errors. `ConsoleRemotePlugin` sets `requiredVersion` from the SDK package's own `peerDependencies`, and SDK 1.8.0 declares none, so that build shares React with no version expectation at all and simply uses whatever the console provides. `strictVersion` is never set by the SDK, so even a declared mismatch would only warn.
- **New plugin on an old console: breaks.** This build declares `@console/pluginAPI: >=4.22.0-0`, so a 4.21 console declines to load it. It would also fail on its own: `import { Link } from 'react-router'` resolves to react-router **v5** on 4.21, and v5 exports `Link` from `react-router-dom`, not `react-router`.

So a plugin stays usable on newer consoles for as long as the APIs it touches survive — which is luck, not contract, since `react-router-dom` and `react-router-dom-v5-compat` are both already deprecated.

This is a property of the plugin bundle only. The operator's Go reconcile logic, the `OvnRecon` CRD, and the collector are all unaffected — they have no console coupling. **A single operator build continues to work across both generations; only the plugin image it deploys must differ.**

### The 4.22 break

**Decision: a clean break, not a maintenance stream.** From the 4.22 migration onward, releases
target OpenShift 4.22+ and are deliberately incompatible with 4.21 and earlier. There is no
`release-4.21` branch, no backports, and no parallel stream.

Straddling both generations would mean freezing on an SDK that keeps falling further behind, buying
compatibility that expires on someone else's schedule — `react-router-dom` and
`react-router-dom-v5-compat` are already deprecated.

| | |
|---|---|
| `main` | OpenShift 4.22+ only |
| Last pre-4.22 release | `v0.3.7` — stays published and installable, receives nothing further |
| Backports | none |

The **operator** itself is unaffected by the console generation: its reconcile logic, the `OvnRecon`
CRD, and the collector have no console coupling. Only the plugin bundle is version-bound.

Guardrails, in the order they take effect:

| Guardrail | Where | Effect |
|---|---|---|
| `minKubeVersion: 1.35.0` | CSV | **The gate.** OLM will not install the bundle below Kubernetes 1.35 (OpenShift 4.22) |
| `@console/pluginAPI: >=4.22.0-0` | plugin `package.json` | Backstop — a 4.21 console declines to load the plugin instead of breaking the page |
| `olm.maxOpenShiftVersion` | CSV | Optional; blocks a **cluster** upgrade while an incompatible operator is installed. Not used |

`stable` and `latest` simply keep advancing; there is no per-generation channel and no frozen
channel. `minKubeVersion` does the gating instead, and it fails **safe**:

- A 4.21 cluster (Kubernetes 1.34) never installs the newer bundle. The CSV stays in
  `Pending` / `RequirementsNotMet` with `CSV version requirement not met: minKubeVersion (1.35.0) >
  server version (1.34.x)`.
- The **existing** operator keeps running. A replaced CSV is only garbage-collected once its
  replacement reaches `Succeeded`, and a Pending CSV never does — so `v0.3.7` is not torn down.

Verified against `openshift/operator-framework-olm` `release-4.20` and `release-4.21`
(`pkg/controller/operators/olm/requirements.go`, `operator.go`), not assumed.

The visible cost is cosmetic: a 4.21 user sees a permanently Pending CSV and a Subscription that
looks stuck, explained only by that terse OLM message. Release notes for 4.22-targeted releases
should state the OpenShift 4.22+ requirement plainly.

> [!IMPORTANT]
> **Catalog image tags** (decided in `ovn-recon-w35`):
>
> | Tag | Contains | Status |
> |---|---|---|
> | `:stable` | stable releases only | current |
> | `:latest` | every release, prereleases included | current |
> | `:v4.20` | nothing | **deleted** (`ovn-recon-09z`); move to `:stable` or `:latest` |
>
> `:latest` changed meaning — it used to be stable-only. A Subscription on the `stable` *channel* is
> unaffected either way, since the channel decides what is offered, but a CatalogSource that wants
> stable-only content should point at `:stable`.
>
> `:v4.20` stopped meaning anything after the FBC migration: one catalog serves every supported
> OpenShift version, so the tag never selected a 4.20-specific catalog. It was **deleted**, not
> merely left unpublished, so a `CatalogSource` still pointing at it fails visibly rather than
> silently serving an ever-staler catalog. See
> [fbc-migration.md](docs/tasks/fbc-migration.md#catalog-image-tags).

> [!NOTE]
> **Operand images and disconnected installs.** The plugin and collector images are declared to OLM
> through the `RELATED_IMAGE_*` convention: `config/manager/manager.yaml` sets `RELATED_IMAGE_PLUGIN`,
> `RELATED_IMAGE_COLLECTOR` and `RELATED_IMAGE_COLLECTOR_MODELS` (the collector pod's sidecar while
> MCP is on), operator-sdk harvests them into the CSV's `spec.relatedImages`, and
> CI stamps the release version over the `:dev` placeholder. That block is what
> `oc adm catalog mirror` and `ImageSetConfiguration` read, so without it a disconnected cluster
> would install the operator and then fail to pull its own workloads.
>
> The operator **consumes** those same env vars, so the images it deploys are the ones the bundle
> declared rather than merely agreeing by coincidence. Precedence: an explicit repository or tag on
> the `OvnRecon` CR wins, then `RELATED_IMAGE_*`, then the built-in default composed with
> `OPERATOR_VERSION`. A mirroring tool that rewrites `RELATED_IMAGE_*` to point at the mirror
> registry therefore changes what gets deployed, which is the whole point of the convention.

> [!NOTE]
> **How the plugin and collector images get pinned.** They are not named in the catalog. The operator
> derives their tag from `OPERATOR_VERSION`, which CI stamps into the CSV at release, so an OLM
> install of operator `vX.Y.Z` deploys `ovn-recon:vX.Y.Z` and `ovn-collector:vX.Y.Z`. That makes the
> plugin transitively pinned to whichever bundle the channel offered, with no OpenShift-version
> detection in the operator.
>
> Two cases resolve to `latest` instead and are worth pinning explicitly: a development install via
> `make deploy` (where `OPERATOR_VERSION` is `dev`), and any `OvnRecon` CR that sets
> `consolePlugin.image.tag: latest`.
>
> Note that `collector.image.tag` **inherits** the plugin tag when unset
> (`collectorImageTagFor()`), so overriding the plugin tag alone repoints the collector too — which
> will fail if no collector image exists under that tag.

---

## Operational Guide

### Prerequisites
- OpenShift **4.22 or later** for releases after `v0.3.7`; `v0.3.7` itself supports 4.20+. See [OpenShift Version Compatibility](#openshift-version-compatibility).
- `oc` or `kubectl` CLI.
- Cluster-admin permissions (required for CRD installation and Console operator patching).

### Installation (Development Mode)

1. **Install CRDs**:
   ```bash
   cd operator
   make install
   ```

2. **Run Locally**:
   ```bash
   # Ensure your KUBECONFIG is set
   make run
   ```

3. **Deploy Sample** [recon_v1beta1_ovnrecon.yaml](config/samples/recon_v1beta1_ovnrecon.yaml):
   ```bash
   oc apply -f config/samples/recon_v1beta1_ovnrecon.yaml
   ```

### Deployment (Cluster Mode)

To deploy the operator as a deployment in the cluster:
```bash
cd operator
make deploy IMG=quay.io/dbewley/ovn-recon-operator:latest
```

---

## Development Guide

### Repository Structure
- `api/v1beta1/`: API definitions (`ovnrecon_types.go`).
- `internal/controller/`: Reconciliation logic (`ovnrecon_controller.go`).
- `config/`: Kustomize manifests for deployment, RBAC, and CRDs.
- `.github/workflows/`: CI/CD pipelines for building and releasing.

### Key Commands
- `make manifests`: Regenerate CRD and RBAC manifests.
- `make generate`: Regenerate Go code (DeepCopy, etc.).
- `make test`: Run unit tests.
- `make build-installer`: Generate a single `install.yaml` for distribution.

### CI/CD

The operator image is automatically built and pushed to `quay.io/dbewley/ovn-recon-operator` on tags matching `v*`, by [operator-release.yaml](.github/workflows/operator-release.yaml).

Everything the release produces is derived from the **git tag**, not from the Makefile. `VERSION` comes from `${GITHUB_REF#refs/tags/}`, and `IMG` / `BUNDLE_IMG` / `CATALOG_IMG` are passed on the `make` command line — the `VERSION ?= 0.0.1` default in `operator/Makefile` is a kubebuilder scaffold value and is never used in CI.

A tag containing a hyphen (e.g. `v1.0.1-beta.1`) is treated as a prerelease: it publishes only to the `latest` channel and does not move the floating `latest` image tags.

### Releasing the operator

Unlike the plugin (where `npm version` creates the tag), the operator is tagged by hand. Two steps
are easy to get wrong:

1. **Update the catalog first.** The file-based catalog under `operator/catalog/` is source of
   truth and is updated during release prep, not written back by CI. CI fails the release if the
   version being tagged is not already in the committed catalog. See
   [docs/tasks/fbc-migration.md](docs/tasks/fbc-migration.md).

   ```bash
   cd operator
   make bundle VERSION=<x.y.z> IMG=quay.io/dbewley/ovn-recon-operator:v<x.y.z>
   make catalog-fbc-add BUNDLE_IMG=quay.io/dbewley/ovn-recon-operator-bundle:v<x.y.z>
   git add catalog/   # only the catalog; the rest is generated
   ```

2. **Tag with `-a`.** `git push --follow-tags` pushes only *annotated* tags. A tag created with a
   bare `git tag <name>` is lightweight and is silently skipped, while any other unpushed annotated
   tags in your repo get pushed instead — re-triggering a release for an old version and
   overwriting its published images with freshly built content.

   ```bash
   git tag -a v<x.y.z> -m "v<x.y.z>" && git push --follow-tags
   ```

   Verify before pushing: `git cat-file -t v<x.y.z>` prints `tag` for annotated, `commit` for
   lightweight. `git push --dry-run --follow-tags` lists exactly which refs would go.

> [!IMPORTANT]
> The workflow triggers on `tags: ['v*']` with **no branch restriction**, and several outputs are branch-independent: the floating `:latest` image tags, the channel selection (`stable,latest`), and the floating catalog tags (`quay.io/dbewley/bewley-operator-catalog:latest` and `:stable`). Those outputs being branch-independent no longer matters for a maintenance branch, since the 4.22
break means there will not be one, but it still means any tag pushed from any branch publishes as if
it came from `main`.
>
> Before any maintenance branch is cut, the workflow must derive the channel, the floating tags, and the catalog content from the branch or tag pattern. Tracked in `ovn-recon-ych`.

**Upgrade graph shape.** `catalog-fbc-add` gives every new bundle `replaces: <newest stable
release below it>` and `skips: [<every entry between that stable and itself>]`. So a prerelease
replaces the last GA and skips the earlier prereleases of the same version, and a GA replaces the
previous GA and skips all of its own prereleases. OLM can then upgrade from the stable, or from any
skipped prerelease, straight to the channel head in one InstallPlan. Before this (v1.0.4-b3 and
earlier) `latest` was a linear chain through every prerelease, and a `latest` subscriber on v1.0.3
walked 26 hops to reach the head, each hop a full rollout that needed that prerelease's images to
still exist. The `stable` channel carries no prereleases, so its entries simply replace each other.
`make catalog-fbc-verify` enforces one head per channel and that every entry still reaches it;
against the published catalog it allows a prerelease entry to be rewired (that only adds upgrade
paths) but refuses any change to a stable entry's edges.

The catalog is a [File-Based Catalog](docs/tasks/fbc-migration.md) under `operator/catalog/`, where channel membership and upgrade edges are **declared** rather than inferred. This is what makes two independent upgrade graphs expressible in one catalog, and therefore a prerequisite for the pre/post-4.22 split. The previous sqlite index (`opm index add --mode semver`) inferred edges from version ordering and would have synthesized an upgrade edge from the legacy stream to the current one.

### Cluster compatibility in the console

From OpenShift 5.0 the console's Installed Operators list has **Cluster compatibility** and
**Support** columns. It reads them from a lifecycle document in the catalog (schema
`io.openshift.operators.lifecycles.v1alpha1`), which the catalog pod serves over
`ExperimentalListPackageCustomSchemas`; with no document both columns show `-`. Ours is
[`operator/catalog/ovn-recon-operator/lifecycle.json`](operator/catalog/ovn-recon-operator/lifecycle.json),
beside `catalog.json`, and `catalog.Dockerfile` ships it with the rest of `catalog/`.

The console looks up the entry whose `name` is the installed CSV's `MAJOR.MINOR` and compares its
`openshift` versions with the cluster's `MAJOR.MINOR`:

| Stream | OpenShift | Phase |
|---|---|---|
| `1.0` | 4.22, 5.0 | Community support, from v1.0.0 with no planned end (`2099-12-31`: the schema has no open end) |
| `0.3` | 4.20, 4.21, 4.22 | ended the day before v1.0.0, so the console reads "Self-support" |

Two changes need an edit to this file, and neither happens on its own:

- **A new minor stream** (`1.1`, `2.0`): add an entry. `make catalog-fbc-verify` fails the release
  while the head of a channel is in a stream with no entry.
- **A new OpenShift version** the operator runs on: add it to every stream that supports it. Nothing
  checks this. A version left out reads **Incompatible** on that cluster, which is worse than `-`,
  so add it once the plugin is seen working there.

The data is served only by a catalog pod running opm v1.69 or later (the pinned `OPM_IMAGE` is
v1.73.0), and one package may have only one lifecycle document: the console refuses two. To see what
a built catalog serves:

```bash
grpcurl -plaintext -H 'x-acknowledge-experimental: true' \
  -d '{"schema":"io.openshift.operators.lifecycles.v1alpha1","packageName":"ovn-recon-operator"}' \
  localhost:50051 api.ExperimentalRegistry/ExperimentalListPackageCustomSchemas
```

---

## Troubleshooting

1. **Check Resource Status**:
   ```bash
   oc describe ovnrecon ovn-recon
   ```
   Look at the `Status.Conditions` section for specific error reasons.

2. **Check Events**:
   ```bash
   oc get events --field-selector involvedObject.kind=OvnRecon
   ```
   Event reason meanings and compatibility notes are documented in [docs/EVENT_REASON_CATALOG.md](docs/EVENT_REASON_CATALOG.md).

3. **Check Logs**:
   ```bash
   oc logs -n ovn-recon-operator-system deployment/ovn-recon-operator-controller-manager
   ```

---

## Known Issues

- **Transitive Dependency Conflicts**: Some `yaml.v3` and `structured-merge-diff` versions have module-path conflicts (`gopkg.in` vs `go.yaml.in`). This is managed via `exclude` directives in `go.mod` and doesn't affect runtime.
