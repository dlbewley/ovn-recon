# Plan: OVN Recon MCP Server

Status: proposal (2026-11-04), revised 2026-12-01 and 2026-12-24. Epic: `ovn-recon-khy`.

> **Revision 2026-12-24.** The choice the split deferred is made
> (`ovn-recon-khy.11`): the derived models run server-side as the plugin's own
> TypeScript under Node, beside the collector. See
> [The decision](#the-decision-2026-12-24-the-typescript-models-under-node).

> **Revision 2026-12-01.** A month of feature work changed what the server can stand
> on. The gateway, authorization and stateless design below are unchanged. The tool
> surface, the derived-model approach and the phases are rewritten; see
> [What changed since the first draft](#what-changed-since-the-first-draft).

## Intent

Add a read-only [Model Context Protocol](https://modelcontextprotocol.io) (MCP)
server to OVN Recon so that AI agents on the cluster — OpenShift Lightspeed,
agents built on OpenShift AI, or a desktop client such as Claude Code — can ask
topology questions that today can only be answered by a person looking at the
plugin's diagrams.

The server lives in the existing collector, is gated by a new `spec.mcp` field
on the `OvnRecon` CR, and registers itself with the Red Hat Connectivity Link
MCP gateway when that gateway is installed. The registration layer is isolated
behind a small interface so the planned move of the gateway data plane from
Envoy to Praxis does not reach into the server itself.

This document doubles as a primer: each section explains the MCP or gateway
concept it depends on before applying it, and the reference list at the end is
grouped by topic for further reading.

## Why this is worth doing

Generic Kubernetes MCP servers already exist. OpenShift 5.0 ships one, the
[MCP server for Red Hat OpenShift](https://docs.redhat.com/en/documentation/openshift_container_platform/5.0/html/ai_applications/mcp-server),
which can list and describe any resource the caller may read. OVN Recon should
not duplicate that. Its value is in two things no generic server can do:

1. **OVN northbound state.** The collector execs into `ovnkube` pods and returns
   logical switches, routers, ports, NATs, static routes and bridge mappings per
   node zone (`collector/internal/snapshot/types.go`). No Kubernetes API exposes
   this.
2. **Derived relationships.** The plugin's selectors
   (`src/components/nodeVisualizationSelectors.ts`) work out which interface and
   bridge carry a CUDN on a node, which VRF holds a route, which
   RouteAdvertisements select a network, and which LLDP neighbor sits behind an
   interface. Today that knowledge exists only as pixels in a browser.

An agent holding both can answer "why can't pod A reach pod B" or "which node is
missing the localnet mapping for CUDN X" in one or two tool calls. That is the
product.

## What changed since the first draft

The first draft assumed the collector served per-node snapshots and nothing else,
and that the plugin's derived knowledge was one selectors file.

**The collector now serves most of what the tools need** (all in Go, all read from
the snapshots it already holds):

| Endpoint | Since | What a tool gets from it |
|---|---|---|
| `GET /api/v1/status` | `ovn-recon-1zx` | Per zone: node, age, health, OVN version, warnings; warm-up progress |
| `GET /api/v1/lookup/{ip\|mac\|cidr\|name}/{value}` | `ovn-recon-tpp.1` | Every northbound row that holds an address or name, across zones, with the match type |
| `GET /api/v1/attachments` | `ovn-recon-nfs.4` | Pods and VM launcher pods per NAD and node |
| `GET /api/v1/sections/...` (`policy`, `services`) | `ovn-recon-e2b.5`, `e2b.6` | ACLs, port groups and address sets attributed to their Kubernetes owners; load balancers and groups |
| `GET /api/v1/ovs/bonds/{node}` | `ovn-recon-1tw.7` | Live OVS bond members and LACP state (`ovs-appctl bond/show`) |

The snapshot itself also grew: the columns first skipped, `Gateway_Chassis`,
`NB_Global`, and per-port detail (`ovn-recon-e2b.3`, `e2b.4`).

**The derived knowledge grew, almost all of it in TypeScript**, as pure modules the
browser runs:

- the findings engine (`src/insights/`, epic `ovn-recon-7i6`): 22 physical and
  Kubernetes rules and 5 logical ones, each with evidence, a remedy and a stable id;
- the address book and the masquerade model (`addressBook.ts`, `masqueradeIps.ts`):
  "whose is this address?", never picking one of several candidates;
- the network model (`networkPageModel.ts`): one network's placement on every node;
- the cluster network configuration model (`cnoConfigModel.ts`): Cluster Network
  Operator settings and a feature-prerequisite checklist;
- the physical graph model, which now knows OVS bonds, SR-IOV functions, EVPN devices
  and kernel route tables.

**Console links are settled.** Every page path is built in `src/routes.ts`, and the
graph pages take `?select=KIND:NAME`. Open question 5 is closed.

**Still true:** the operator creates no NetworkPolicy for the collector.

Two consequences shape the rest of this revision. The tool surface gets wider where
the collector already has the data, and the plan to port "the selectors" to Go is no
longer a bounded task: it would mean rewriting the rules and four models and keeping
them in step with the UI. That choice is deferred; see
[The split](#the-split-collector-native-tools-first).

## Context: what shipped in late 2026

| Product | Feature | Status |
|---|---|---|
| Red Hat Connectivity Link 1.5 | MCP gateway (Kuadrant) | GA, October 2026 |
| OpenShift AI 3.5 | MCP catalog in AI Hub, MCP Lifecycle Operator, `MCPServer` CR | Technology Preview |
| OpenShift 4.22 / 5.0 | MCP server for Red Hat OpenShift, deployed behind the gateway | Technology Preview |
| OpenShift Lightspeed 1.0 | `OLSConfig.spec.mcpServers` with an `MCPServer` feature gate | GA feature-gated |

Sources: [MCP gateway GA announcement](https://www.redhat.com/en/blog/model-context-protocol-gateway-red-hat-openshift-now-generally-available),
[OpenShift AI 3.5: Working with the MCP catalog](https://docs.redhat.com/en/documentation/red_hat_openshift_ai_self-managed/3.5/html/working_with_the_mcp_catalog),
[OpenShift 5.0: MCP server](https://docs.redhat.com/en/documentation/openshift_container_platform/5.0/html/ai_applications/mcp-server),
[Lightspeed 1.0: Configuring](https://docs.redhat.com/en/documentation/red_hat_openshift_lightspeed/1.0/html/configure/ols-configuring-openshift-lightspeed).

The catalog and lifecycle operator handle deploy-time concerns (Deployment,
Service, NetworkPolicy) for servers that do not have their own operator. OVN
Recon already has one, so we do not need the lifecycle operator; what we want is
the gateway, which handles everything at request time.

## MCP primer

### Three primitives

A server exposes three kinds of things. The distinction matters because
clients treat them differently.

- **Tools** are functions the model calls. They have a JSON schema for input and
  output, a description, and annotations. The model decides when to call them.
- **Resources** are documents the client (or the user) attaches to the
  conversation by URI. The model does not fetch them on its own; the host
  application does. Good for schemas, reference docs, and large payloads the
  user may want to pin.
- **Prompts** are reusable templates the user picks from a menu. They are a way
  to ship a troubleshooting playbook with the server.

### Transport and the 2026-07-28 revision

Servers speak JSON-RPC over one of two transports: stdio (local subprocess) or
Streamable HTTP (one endpoint that accepts POST). We use Streamable HTTP.

The [2026-07-28 specification](https://modelcontextprotocol.io/specification/2026-07-28/basic)
made the protocol sessionless: there is no `initialize` handshake, no
`Mcp-Session-Id`, and every request carries its protocol version and client
capabilities in `_meta`. Earlier revisions (2025-11-25 and before) are stateful.
The Connectivity Link gateway auto-negotiates among four versions on `/mcp` and
pins the stateful protocol on `/mcp/stateful`.

Design rule: **the server is stateless.** Each request is self-contained and
any cross-call identity (a snapshot id, a page cursor) is an explicit argument.
This is what the spec recommends, it is what the Go SDK's
`StreamableHTTPOptions.Stateless` implements, and it is the only mode the
Praxis MCP filter supports today (see below).

### Authorization model

The [authorization spec](https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization)
casts an HTTP MCP server as an OAuth 2.1 *resource server*. Its obligations:

- Publish [RFC 9728](https://www.rfc-editor.org/rfc/rfc9728) Protected Resource
  Metadata at `/.well-known/oauth-protected-resource`, naming the authorization
  servers and supported scopes.
- Answer missing or invalid tokens with 401 and a `WWW-Authenticate: Bearer
  resource_metadata=...` challenge; answer scope failures with 403.
- Validate that a token was issued *for this server* (audience, RFC 8707).
- **Never pass a caller's token upstream.** The
  [security best practices](https://modelcontextprotocol.io/docs/2026-07-28/tutorials/security/security_best_practices)
  name token passthrough as the first thing not to do.

Behind the gateway, the gateway is the resource server and does all of this.
The backend only needs to trust the gateway. Without a gateway, the server
must do it itself. Both modes are planned; gateway-trusted is the default.

## Proposed tool surface

Anthropic's guidance ([Writing effective tools for agents](https://www.anthropic.com/engineering/writing-tools-for-agents),
[Building agents that reach production systems with MCP](https://claude.com/resources/articles/building-agents-that-reach-production-systems-with-mcp))
is consistent on a few points, and the surface below follows them:

- Consolidate around **intent**, not endpoints. "Fewer, well-described tools
  consistently outperform exhaustive API mirrors."
- Return **high-signal fields**, and offer a `response_format` argument
  (`concise` | `detailed`). Anthropic's example cut 206 tokens to 72.
- **Cap output** with sensible defaults and tell the agent how to get more.
  Claude Code truncates tool results at 25,000 tokens.
- Make **errors actionable**: say what to try next, not what failed internally.
- Use **annotations** (`readOnlyHint`, `openWorldHint`) so clients can skip
  confirmation prompts for safe tools.
- Write descriptions "like a brief for a new hire" and let evals, not
  intuition, settle naming questions.

Tool names are bare (no product prefix). The gateway prepends the prefix from
the registration and strips it on `tools/call`, and desktop clients namespace
by server name. The documented prefix for registration is `ovnrecon_`.

Tools are in two groups. The first reads only what the collector already holds
and is built in Go, in the collector. The second needs the derived models that
exist in TypeScript and runs them under Node beside the collector
([The split](#the-split-collector-native-tools-first) and the decision that followed).

**Collector-native (phases A and C):**

| Tool | Input | Returns | Phase |
|---|---|---|---|
| `list_nodes` | `response_format` | Per zone: collector health, snapshot age, OVN version, warnings, counts of switches, routers and ports, warm-up progress, console link. Wraps `/api/v1/status` | A |
| `get_logical_summary` | `node`, `response_format` | Routers, switches, port counts, NAT and static route counts for one zone, grouped per network | A |
| `find` | `value`, optional `kind` (`ip`, `mac`, `cidr`, `name`; detected when omitted), optional `network` and `node` filters | Every row that holds the value, across the stored zone snapshots: port, switch, router, NAT, static route, load balancer VIP, with the match type and a console link. Returns every candidate tagged with its network and never picks one, because user-defined network subnets may overlap; says so when one address is held in several networks. A name matches switches, routers, switch ports and namespaces; bridge mappings and OVS bridges are not searched, and an answer with no hit says so and names `get_logical_summary` (`ovn-recon-khy.15`). Wraps `/api/v1/lookup/`. Replaces `lookup_address` | C |
| `explain_policy` | `pod` (`namespace/name`) or `port`, optional `node`, optional `direction` (`ingress`, `egress`) | Per port of the pod (one per network it is on), the port groups it is in and the ACLs that reach it through them and through its switch, in evaluation order (direction, tier, priority, action, match), each with its owner: NetworkPolicy, the namespace's default deny, AdminNetworkPolicy, or the ovn-kubernetes built-in rule. MultiNetworkPolicy is inferred: a NetworkPolicy-typed row on a secondary network. `detailed` says what each port group and address set in a match is. Read from the pod's own zone | C |
| `get_service` | `service` (`namespace/name`) or `vip` (address, optional port), optional `node` | Load balancer rows merged across the zones that hold the same row, each with its VIPs and backends (a VIP with none is flagged), the switches and routers that apply it directly or through a load balancer group, and the zones that carry it or lack it | C |
| `get_construct` | `node`, `kind` (`switch`, `router`), `name`, optional `section` (`ports`, `nat`, `routes`) | One construct: ports with addresses and state, NAT grouped by intent (per-pod SNAT folded as the construct page folds it), static routes, console link to its page. Router policies are a count only: the collector does not collect `Logical_Router_Policy` rows | C |
| `get_bond_state` | `node`, optional `bond` | OVS bond runtime state: mode, LACP status, active member, each member's enabled and may-enable state, and a one-line health per bond. The only runtime, not configured, state the server exposes, and the only tool that reads the node at call time; `live` is false and the answer says so when a fixture stands in | C |
| `get_bgp_state` | `node`, optional `vrf`, `peer`, `prefix` | BGP runtime from the node's FRR: per VRF each peer's remote and local AS, session state, uptime, prefixes sent and received, connections dropped and the prefixes advertised to it. `prefix` narrows the lists to one network and the summary says to which peers it is advertised. A node with no frr-k8s pod answers `available: false`, not an error. Wraps `/api/v1/frr/bgp/` | `khy.12` |
| `get_host_routes` | `node`, optional `vrf` or `table`, `protocol`, `family`, `type` | The kernel routing tables with the protocol behind each route: a superset of NodeNetworkState's routes, which lack `bgp` and `kernel` routes. Unicast routes only by default, 25 a page, with every table's route counts per protocol so a filter can be chosen. Wraps `/api/v1/host/routes/` | `khy.12` |
| `match_route` | `node`, `destination` (address or CIDR), optional `vrf` or `table` | Longest-prefix match over the same kernel table (the VRF's, else main): the winning route, the table it came from, the runners-up, and the best match in each other table. Kernel routing only; the OVN router route is `trace_path`'s | `khy.12` |
| `trace_path` | `source`, `destination` (ip or pod) | Ordered hops through the logical graph, the ACL or load balancer a hop meets, and the first point where the walk fails | D |
| `get_findings` (logical) | optional `node`, `severity` | The findings the UI shows for a zone, by the same rule id. See below for which rules | D |

**Derived (phase G, `ovn-recon-khy.10`):**

| Tool | Input | Returns | Bead |
|---|---|---|---|
| `get_node_summary` | `node`, `response_format` | Physical view: interfaces, bridges, kernel and OVS bonds, VRFs, bridge mappings, SR-IOV functions, EVPN devices, CUDN and NAD placement, LLDP neighbours | `khy.10.5` |
| `get_network` | `name` (CUDN, UDN or NAD) | Nodes carrying it, interface and bridge per node, namespaces, NADs, RouteAdvertisements, network ID and masquerade pair, pods and VMs attached per node, and its findings | `khy.10.4` |
| `get_network_config` | optional `feature`, `response_format` | The Cluster Network Operator's settings, set or defaulted (concise: those changed from the platform default), the headline values, the operator's conditions, whether the spec is applied, and the capability checklist: per feature (route advertisements, EVPN, IPsec, MultiNetworkPolicy and others) each prerequisite met, unmet or unknown with the field to change. A source that could not be read is named in `unread` and never read as a default. Built: registered in Go, computed by the derived-model sidecar from nine objects read by name. It does not list RouteAdvertisements, VTEPs, Nodes or networks | `khy.10.1` |
| `get_findings` (physical) | optional `node`, `network`, `severity` | The physical and Kubernetes findings, by the same rule id as the UI | `khy.10.2` |

`match_route` was planned here, over the browser-side route models. It moved to the
collector-native table (`ovn-recon-khy.12`, 2026-12-09) once the collector could read
the kernel table itself (`ovn-recon-az0.4`): there it is a small Go function and is
correct on a node running BGP, whose `bgp` routes NodeNetworkState never lists.

Changes from the first draft:

- `lookup_address` became `find`, since the lookup endpoint already answers names and
  CIDRs as well.
- `lint` became `get_findings`. Its four ad hoc checks are replaced by the rules of
  `ovn-recon-7i6`, so an agent and the UI report the same thing under the same id.
- `check_consistency` is dropped. What it diffed is reported by `get_findings`
  (`localnet-unmapped`, `workload-on-unmapped-node`) and by `get_network`'s placement.
- `explain_policy`, `get_service`, `get_construct`, `get_bond_state`,
  `get_network_config` and `match_route` are new.

**As built (`ovn-recon-khy.4`, 2026-12-01).** The five phase C rows above describe the
tools as built. Where they differ from the proposal:

- `find` and `explain_policy` search the zone snapshots the collector has stored and
  never collect, as the lookup route does; a zone with no stored snapshot is named in
  the answer's warnings. The other tools resolve a zone as the REST routes do.
- `explain_policy` answers per port, because a pod on a primary user-defined network
  has a port on the default network too, each with its own ACLs. A port that is
  `remote` in a zone is skipped: its ACLs are in the zone of the node it runs on.
- `get_construct` cannot list router policies. `Logical_Router.policies` is collected
  as UUIDs only, so the tool reports the count and says why. Listing them needs the
  collector to read `Logical_Router_Policy`.
- `get_bond_state` is the one exception to "tools read what the collector already
  holds": with a cluster it runs the collector's fixed `ovs-appctl bond/show` on the
  node. The node name is checked against the collector's node list first, and no
  argument becomes part of a command.
- `get_bgp_state`, `get_host_routes` and `match_route` (`ovn-recon-khy.12`,
  2026-12-09) are three more exceptions of the same kind, over the per-node reads of
  `ovn-recon-az0.4`: `vtysh` in the node's `frr-k8s` pod and `ip -j route show table
  all` in a host-networked pod. Each answer carries `live` and `provenance` as
  `get_bond_state`'s does, and a fixture that stood in for a failed read keeps its
  `LIVE_PROBE_FAILED` warning. Every filter (`vrf`, `table`, `protocol`, `prefix`,
  `destination`) is applied to the answer and never reaches a command.
  `match_route` does not read `ip rule`, so it looks up one table (the VRF's when
  `vrf` is given, else main) and says so. None of the three says which network or
  RouteAdvertisements a VRF or prefix belongs to: that association is derived in
  TypeScript (`src/components/bgpModel.ts`) and stays with `ovn-recon-khy.10`.
- Every tool takes `response_format`, `limit` and `offset` where it returns a list,
  and ends with a `notCovered` sentence naming the console page that shows what it
  cannot.

That is fourteen names against the first draft's eight, and the guidance above favours
fewer. `get_construct` and `get_service` are the first candidates to become resources
if the evals show agents choosing badly among them.

**Which logical rules `get_findings` reports in Go.** Three of the five read the
snapshot and nothing else: `match-ref-unresolved`, `mac-binding-orphan` and
`collector-degraded`. They are ported to Go against the same snapshot fixtures the
Jest tests use, and a test compares rule ids with `src/insights/registry.ts` so the
two lists cannot drift apart unnoticed. `lsp-down` and `mnp-missing-nad` also need
Kubernetes objects the collector does not watch, and wait with the physical rules.
Each result says which rules ran, so an agent never reads a quiet answer as a clean
cluster.

**As built (`ovn-recon-khy.5`, 2026-12-01).** `get_findings` also takes `limit` and
`offset`, and reports per rule the zones it skipped and why: `match-ref-unresolved`
skips a zone without the policy section, and `mac-binding-orphan` judges no zone
until the collector sends `Static_MAC_Binding` (`ovn-recon-e2b.7`). `trace_path`
takes three optional arguments beside its endpoints (`network`, `source_node`,
`destination_node`) because an ambiguous endpoint is returned, never picked, and the
caller needs a way to choose. Its model (what a hop is, how another node's zone is
followed, what it does not model) is recorded on the bead and in the header of
`collector/internal/mcpserver/trace_walk.go`. Two things it showed about the data:
`Logical_Router_Policy` rows are not collected, so a reroute policy can override a
route the walk reports (each such router hop says so), and the route order it
assumes (longest prefix; then connected, dst-ip static, src-ip static) has been
checked against the fixtures only, not against a live cluster's logical flows.

All tools set `ReadOnlyHint: true` and `OpenWorldHint: false`. Every result that
names a node or network carries the matching console URL so the agent can hand
the person a link to the diagram.

### Resources

| URI | Content |
|---|---|
| `ovnrecon://schema/logical-topology-snapshot` | `collector/api/logical-topology-snapshot.schema.json` |
| `ovnrecon://nodes/{name}/snapshot` | The raw per-node snapshot (large; a resource, not a tool, on purpose) |
| `ovnrecon://docs/event-reasons` | `docs/EVENT_REASON_CATALOG.md`, so an agent can explain operator events |

Finding, 2026-12-23 (`ovn-recon-khy.14`): resources do not pass the Kuadrant MCP gateway.
Through it `resources/list` shows the two static resources, `resources/read` of either
answers `MCP error -32602: Resource not found`, and `resources/templates/list` answers
-32601 `resources not supported`; the collector answers all three correctly when asked
directly. This is the gateway's design, not a fault to wait out: it federates `ui://`
resources only ([issue 788](https://github.com/Kuadrant/mcp-gateway/issues/788)), the
follow-up for general URI schemes and templates was closed as not planned
([issue 1238](https://github.com/Kuadrant/mcp-gateway/issues/1238)), and the project is in
maintenance mode. So a resource is a feature of direct access only, and design rule 1 below
(the server never knows which gateway is in front of it) means the server cannot hide them
from a gateway client: it says in each resource description, and beside every resource URI a
tool hands out, that they are read from the collector directly. The repeatable check is the
[gateway smoke test](../TROUBLESHOOTING.md#mcp-gateway-smoke-test). Consequence for open
question 6: with the gateway in front, "a resource, not a tool" means "not available", which
weighs against moving `get_construct` or `get_service` to resources, and leaves the whole
node snapshot, its schema and the event-reason catalog with no gateway path. Whether any of
those earns a tool is not decided.

### Prompts

- `diagnose_connectivity` — arguments `source`, `destination`; a playbook that
  calls `find` on both, then `trace_path`, `explain_policy` on each end, then
  `get_findings`.
- `explain_node` — argument `node`; narrates `get_logical_summary`, and
  `get_node_summary` once phase G lands, for someone new to OVN-Kubernetes.
- `audit_network` — argument `name`; `get_network` plus `get_findings` scoped to
  that network. Needs the derived tools (phase G).

**As built (`ovn-recon-khy.8`, 2026-12-01).** Two prompts ship, in
`collector/internal/mcpserver/prompts.go`:

- `diagnose_connectivity` as described. It tells the agent what each step
  establishes, never to pick among several owners of one address (ask, or keep the
  results apart, and narrow `trace_path` with `network`, `source_node` or
  `destination_node`), and to say that the tools read the northbound database and
  not the datapath or the physical side. Since `ovn-recon-khy.12` a fifth step
  follows traffic that leaves OVN: `get_bgp_state` for the session and whether the
  prefix is advertised, `match_route` for the kernel route back, `get_host_routes`
  for a whole table, each reported with its `live` state.
- `explain_node` narrates `list_nodes`, `get_logical_summary`, `get_bond_state`,
  `get_bgp_state` and `get_host_routes`,
  and names the node's Physical topology page for what they do not cover. The
  `get_node_summary` half waits for phase G.
- `audit_network` is **not shipped**. It is `get_network` plus that network's
  findings, and neither exists: `get_findings` has no `network` argument and runs
  three logical rules, none about a network's placement. A narrower prompt over
  `get_logical_summary`'s `network` filter was considered and left out, because it
  could only list the network's routers and switches per zone under a name that
  promises an audit, and the name is better kept for the real one in
  `ovn-recon-khy.10`.

A test renders each prompt and fails if its text names anything in backticks that
is not a registered tool, or names a deferred tool. Two limits found while writing
them: the prompt text names tools bare, because the server never learns a gateway's
prefix, so behind the gateway `find` is `ovnrecon_find` and whether agents bridge
that unaided is untried; and Red Hat's OpenShift Lightspeed guide describes tools
only, so Lightspeed may not offer prompts at all.

## Architecture

```
                         ┌──────────────────────────────────────┐
  Lightspeed / OpenShift │   MCP gateway (Connectivity Link)    │
  AI agents / Claude ───▶│   authn (OIDC JWT)  authz (per tool) │
                         │   federation  audit  guardrails      │
                         └──────────────┬───────────────────────┘
                                        │ HTTP /mcp (cluster network, NetworkPolicy)
                         ┌──────────────▼───────────────────────┐
  Console plugin ───────▶│  collector (Go)                      │
  via console proxy      │  /api/v1/snapshots   existing        │
                         │  /mcp                new: go-sdk     │
                         │  /.well-known/oauth-protected-resource (direct mode only)
                         │                                      │
                         │  snapshot store  ◀─ probe (pod exec) │
                         │  lookup, status, attachments, sections, bond state
                         │  (derived model: deferred, see The split)
                         └──────────────────────────────────────┘
```

### Where it runs

In the collector binary, as a second handler on the same server. Reasons:

- The collector already has the RBAC, the pod-exec plumbing, the snapshot
  cache, and the aggregate endpoint.
- The operator already manages its Deployment, Service and image.
- No fourth sub-project to build, scan and release.

The MCP handler is mounted at `/mcp`. The existing REST paths are unchanged.

### Library

[`github.com/modelcontextprotocol/go-sdk`](https://github.com/modelcontextprotocol/go-sdk)
v1.8.0 (verified 2026-11-04), the official SDK maintained with Google. Relevant
API, confirmed with `go doc`:

```go
// Tool handler: typed input and output, schema generated from struct tags.
func find(ctx context.Context, req *mcp.CallToolRequest, in FindInput) (*mcp.CallToolResult, FindOutput, error)

mcp.AddTool(server, &mcp.Tool{
    Name:        "find",
    Description: "...",
    Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: ptr(false)},
}, find)

// Stateless Streamable HTTP, per SEP-2567.
handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
    &mcp.StreamableHTTPOptions{Stateless: true})
mux.Handle("/mcp", handler)

// Direct mode only.
auth.RequireBearerToken(verifier, &auth.RequireBearerTokenOptions{...})
auth.ProtectedResourceMetadataHandler(&oauthex.ProtectedResourceMetadata{...})
```

**As built (`ovn-recon-khy.1`, 2026-12-01).** The dependency is v1.9.0, whose
`go.mod` asks for Go 1.25, so the collector's went from 1.23 to 1.25 (its image and
CI already build with 1.27). The sample above still holds, with three differences:

- The handler also sets `JSONResponse: true`: a tool call is one request and one
  answer, so it is plain JSON, not an event stream.
- The SDK infers a tool's input schema from struct tags but not an enum, so the
  server's own `addTool` wrapper writes `response_format`'s two values into the
  schema and sets the annotations for every tool.
- The server lives in `collector/internal/mcpserver` and is mounted only when
  `COLLECTOR_MCP_ENABLED=true`; `COLLECTOR_CONSOLE_URL`, when set, makes console
  links absolute. `collector/README.md` says how to try it and how to add a tool.

### The split: collector-native tools first

The first draft planned to port the pure functions of
`nodeVisualizationSelectors.ts` to Go and add informers for NodeNetworkState, CUDN,
UDN, NAD and RouteAdvertisements. Since then the derived knowledge has spread across
the findings engine and four models, all TypeScript. There are now two ways to give
the server that knowledge, and neither is cheap:

| | Port to Go | Run the TypeScript models server-side |
|---|---|---|
| What it takes | Rewrite the other 24 rules and four models in Go, with informers | A Node process that imports `src/insights` and the models, fed by the collector's REST API and the Kubernetes API |
| Agreement with the UI | By discipline: shared fixtures and a rule-id check, forever | By construction: the same code |
| Runtime | One binary, as today | A Node runtime, as a second container or a fourth image |
| Risk | Drift; every new rule is written twice | A spot check found no React or console SDK import in the rule and model files, `clusterSearchModel.ts` excepted, but nothing has run them outside the browser or Jest |

**Decision (2026-12-01): split, and defer that choice.** Build the collector-native
tools in Go now. They need no port, and they are the half no generic Kubernetes MCP
server can offer. Decide between the two columns above (`ovn-recon-khy.11`) once the
evals (`ovn-recon-khy.7`) show which physical and configuration questions agents
actually ask. Until then `ovn-recon-khy.3` (the Go port) and the derived tools
(`ovn-recon-khy.10`) do not start.

The cost of the split is stated in every answer rather than hidden: a tool that
cannot see the physical side says so, and names the console page that can.

### The decision (2026-12-24): the TypeScript models under Node

`ovn-recon-khy.11` is decided for the right-hand column. The Go collector gathers the
inputs; a Node process in a second container of the collector pod imports the plugin's
pure modules from a bundle built from `src/` and computes; the tools stay registered in
Go, so authorization, provenance and the eval coverage check do not change. No new
ServiceAccount. `ovn-recon-khy.3` (the Go port) is closed as not planned.

What decided it (the evidence is on the bead):

- **The risk named above is gone.** A spike (`spike/node-models`) loaded the evaluator,
  the registry and all 33 rules, `cnoConfigModel`, `cnoAppliedModel`, `masqueradeIps`,
  `masqueradeLayoutModel`, `bgpModel`, `nodeVisualizationSelectors` and
  `topology/context` under plain Node with `src/` unchanged: a 367 KB bundle, about
  143 ms to start, 45 MB, about 11 ms for a warm evaluation of a ten-node fixture.
  Fixtures are small; a large cluster was not measured.
- **The code a port would duplicate is still moving.** Every rule file was under 90
  days old and 8 were added in the 30 days before the decision. The table's "24 rules
  and four models" was already 33 rules and more models.
- **The Kubernetes reads cost the same either way.** The collector must start reading
  NodeNetworkState, the network kinds, enactments and the operator's configuration
  under either column.
- **Live evals show the gap is the derived tools.** Through a Kuadrant MCP gateway on a
  development cluster, 19 tasks three times each on `claude-opus-5-5` and
  `claude-haiku-5-5` passed 57 of 57 on both. The questions the tools could not answer
  were the physical interface behind a localnet VLAN, the cluster MTU and IPsec, an
  NNCP's state on a node and uplink cabling; "which nodes lack bridge mapping X" was
  answerable only at eleven calls.

What it costs: a second runtime in the collector pod to ship and patch, and a bundle
built from `src/` in the collector's release. If that proves unacceptable, the fallback
is to port `cnoConfigModel` alone to Go.

What does not load yet: `networkPageModel`, `networkScopeModel` and `insights/links`
reach React and the console SDK through `topology/registry.ts`'s import of `baseFacts`
from `facts.tsx`, and `addressBook` and `clusterSearchModel` through `routes.ts`'s
import of `useSelectParam.ts`. Two file moves free them (`ovn-recon-khy.10.3`). The
graph model (`nodeVisualizationModel`) stays browser-only and no tool needs it.

Build order, each a child of `ovn-recon-khy.10`:

1. `khy.10.1`: the sidecar and `get_network_config`, which loads unchanged. It first
   settles whose identity reads the cluster objects for an MCP caller: the collector's
   ServiceAccount, a wider grant than today's reads, or the caller's token. Built on
   the ServiceAccount (nine `get`s by name, no list), with the options and the reasons
   on the bead; the reads sit behind one interface (`internal/netconfig`), so a
   different answer changes that reader and the operator's RBAC, not the tool. The
   sidecar is `collector/models`; the call is a Unix socket on a shared volume.
2. `khy.10.2`: the physical findings, from the plugin's registry and evaluator.
3. `khy.10.3`: the two file moves in the plugin.
4. `khy.10.4` and `khy.10.5`: `get_network` and `get_node_summary`.
5. `khy.10.6`: `explain_node`'s physical half and `audit_network`.

### Operator wiring

- `spec.mcp.enabled` (default `false` until the feature is out of preview) and
  `spec.mcp.gateway` with `mode: auto | kuadrant | praxis | none` and a
  `prefix` (default `ovnrecon_`).
- A `NetworkPolicy` on the collector allowing ingress only from the console
  namespace and from the gateway's broker and router pods. The operator creates
  none today, which means the collector is reachable from any pod on the
  cluster network. This gap exists regardless of MCP and should be closed in
  the same change.
- When `mode` resolves to a gateway, the operator creates the registration
  objects (next section) with unstructured clients, so the gateway CRDs are an
  optional runtime dependency rather than a compile-time one.
- `status.mcp` reports the resolved mode, the registration object names, and
  the gateway endpoint if discoverable.

## Gateway landscape and the Praxis transition

### Today: Kuadrant on Envoy

The GA gateway is built on Istio, Envoy and Gateway API. Registering a backend
takes two objects:

```yaml
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: ovn-recon-mcp
  namespace: ovn-recon
  labels: {mcp-server: 'true'}
spec:
  parentRefs: [{name: mcp-gateway, namespace: mcp-gateway}]
  hostnames: ['ovn-recon.mcp.local']
  rules:
  - matches: [{path: {type: PathPrefix, value: /}}]
    backendRefs: [{name: ovn-collector, port: 8090}]
---
apiVersion: mcp.kuadrant.io/v1
kind: MCPServerRegistration
metadata: {name: ovn-recon, namespace: ovn-recon}
spec:
  prefix: ovnrecon_
  path: /mcp
  targetRef:
    group: gateway.networking.k8s.io
    kind: HTTPRoute
    name: ovn-recon-mcp
    namespace: ovn-recon
  # optional shared secret the broker sends upstream; Secret needs the
  # label mcp.kuadrant.io/secret=true, key defaults to "token"
  credentialRef: {name: ovn-recon-mcp-token, key: token}
```

`spec.prefix` is immutable and limited to lowercase letters, digits and
underscores, so `ovnrecon_` is valid. `spec.path` defaults to `/mcp`. The
`*.mcp.local` hostname is the convention the 1.5 docs use for in-cluster
routes. The gateway classifies stateless requests from the
`MCP-Protocol-Version`, `Mcp-Method` and `Mcp-Name` headers and rejects a
request whose `Mcp-Name` disagrees with `params.name` in the body.

Authentication is a Kuadrant `AuthPolicy` with a JWT issuer (Keycloak or Entra
in the examples); in 1.5 that lives in the separate *Secure your traffic*
book rather than the registration guide. Per-tool authorization is a second
`AuthPolicy` whose CEL expression compares the router-set headers
`x-mcp-servername` and `x-mcp-toolname` against roles in the token, as shown
in the October 2026 lockdown article. The gateway also offers federated
prompts and resources, NeMo guardrails on `tools/call`, audit log lines, and
Prometheus metrics on the broker.

Sources: [Connectivity Link 1.5: Register MCP servers and create policies](https://docs.redhat.com/en/documentation/red_hat_connectivity_link/1.5/html/register_mcp_servers_and_create_policies/index),
[Locking down MCP at the gateway](https://developers.redhat.com/articles/2026/10/23/locking-down-mcp-at-the-gateway),
[Kuadrant MCP gateway architecture](https://docs.kuadrant.io/1.4.x/mcp-gateway/docs/design/overview/).
The 1.3 Technology Preview docs used `mcp.kuadrant.io/v1alpha1` and
`spec.toolPrefix`; the GA API is `v1` with `spec.prefix`.

### Tomorrow: Praxis

[Praxis](https://github.com/praxis-proxy/praxis) is a Rust proxy, and
[Praxis AI](https://github.com/praxis-proxy/ai) adds AI-aware filters on top,
including an `mcp` filter that does classification, tool-catalog aggregation
and `tools/call` routing in-proxy. An open design PR,
[MCP Gateway on Praxis](https://github.com/Kuadrant/mcp-gateway/pull/1645)
(Kuadrant, 2026-11-03), proposes that "MCP Gateway 2.0 ships on Praxis" with
"no Envoy, Istio or Gateway API". What changes for a backend:

| Concern | Kuadrant on Envoy (1.x) | Praxis design (2.0, proposed) |
|---|---|---|
| Registration CR | `mcp.kuadrant.io/v1` `MCPServerRegistration` (`prefix`, `path`, `targetRef`, `credentialRef`) + `HTTPRoute` | `aigateway.praxis.io/v1alpha1` `MCPServer` with `backend.serviceRef`, `path`, `toolPrefix`, `toolFilter`, `credentialRef`, `governance` |
| Gateway object | Gateway API `Gateway` + `MCPGatewayExtension` | `AIGateway` |
| Backend reachability | Any `Service` an `HTTPRoute` can reach | Same-namespace `Service` or an allow-listed URL |
| Per-tool authz | `AuthPolicy` with CEL over `x-mcp-*` headers | Policy Engine attributes `mcp.tool.*`; headers go away |
| Sessions | Stateless and stateful paths | Stateless `tools/call` shipped (praxis-proxy/ai v0.6.0); sessionful backends not yet supported |
| Tool prefix | Prepended on list, stripped on call | Same |

Status is proposal; the PR had no maintainer approval at time of writing and
the design doc says the order of work "will be planned once this approach is
agreed." Praxis AI describes itself as alpha.

### Design rules so the transition is cheap

1. **The server never knows which gateway is in front of it.** It reads no
   `x-mcp-*` header, mints no session, and returns bare tool names. Everything
   gateway-specific lives in the operator.
2. **Registration is an interface in the operator**, `GatewayRegistrar`, with
   one implementation per API (`kuadrant`, later `praxis`), chosen by which
   CRDs are discoverable. Each is a small set of unstructured objects, so a new
   gateway is a new file, not a redesign.
3. **Stateless only.** This is required by Praxis today and recommended by the
   spec, and it costs nothing for a read-only server.
4. **Same-namespace Service.** The collector Service is already in the
   `OvnRecon` target namespace; the registration objects are created there too.
   This satisfies the Praxis constraint without changing the Kuadrant path.
5. **Authorization is coarse and declared, not computed.** All tools are
   read-only, so a single role suffices on either gateway. We document the
   recommended policy for each and do not try to express per-user RBAC at the
   gateway.

## Security and trust model

- **Gateway-trusted mode (default).** The gateway authenticates and authorizes.
  The collector accepts requests on `/mcp` from the gateway's pods only
  (NetworkPolicy) and serves with its own ServiceAccount, the same trust model
  the console proxy path uses today. Optionally the registration's
  `credentialRef` carries a shared token the broker sends upstream and the
  collector checks; this is cheap defense in depth.
- **Direct mode (opt-in).** For clusters without a gateway. The collector
  wraps `/mcp` in `auth.RequireBearerToken` with a `TokenVerifier` that calls
  Kubernetes `TokenReview`, then a `SubjectAccessReview` for `get` on `nodes`.
  It serves RFC 9728 metadata. The token is used only for the review and is
  never forwarded.

  **As built (`ovn-recon-khy.6`, 2026-12-01).** `spec.mcp.auth.mode: direct`
  sets `COLLECTOR_MCP_AUTH_MODE=direct`; the code is `collector/internal/mcpauth`.
  Where it differs from the paragraph above and from the authorization spec:

  - *The metadata names no authorization server unless one is configured.* The
    first draft said it would point at the cluster's OAuth issuer. OpenShift's
    built-in OAuth server has no dynamic client registration and no client ID
    metadata documents, ignores the `resource` parameter, and is absent on
    clusters using external OIDC, so an MCP client sent there could not finish
    the flow without an `OAuthClient` an administrator registered for it.
    Publishing it would be metadata a client cannot use. The spec says the
    document MUST list at least one authorization server; with none configured
    this server does not meet that, and a client must be given a bearer token
    (`oc whoami -t`, `oc create token`). `spec.mcp.auth.authorizationServers`
    publishes an issuer for the clusters where one works.
  - *Audience.* The spec says a server MUST accept only tokens issued for it.
    A `TokenReview` with no audience accepts any token the API server accepts,
    which is the only kind an OpenShift OAuth access token is. That is the
    default, and it means a caller hands the collector a credential good for
    the whole API. `spec.mcp.auth.audiences` narrows it to ServiceAccount
    tokens requested for that audience.
  - *The token goes into one request, not two.* The `TokenReview` carries it;
    the `SubjectAccessReview` names the user, groups and scopes the review
    returned. A test records every outbound request and fails on any other use.
  - *403 is answered by the collector, not the SDK middleware*, which knows only
    scopes. A failed access review is `403` with no challenge.
  - *A verdict is cached for 30 seconds* under a SHA-256 digest of the token
    (at most 1024 entries), so revocation takes up to that long to bite.
  - *No gateway registration in direct mode*, and the operator binds the
    collector's ServiceAccount to `system:auth-delegator` (since
    `ovn-recon-49x`, in every mode).
  - *NetworkPolicy.* Direct mode adds the ingress routers' namespaces and no
    others. The REST routes share the port and had no authentication when this was
    written (since `ovn-recon-49x` they make the same check), and a
    NetworkPolicy cannot filter by path, so callers come through a Route
    limited to `/mcp` that the administrator creates. Pods in other namespaces
    are not admitted. A second port serving only `/mcp` would lift that limit
    and is not built.
  - *Not tested against a real cluster.* The reviews are tested against a
    stand-in API server and envtest; no OAuth server, router or MCP client's
    OAuth flow was exercised.
  - *What Red Hat's documentation says about the open points* (searched
    2026-12-01; documentation, not a cluster):
    - The OpenShift authentication guide (4.17 to 5.0, "OAuth server
      metadata") documents the built-in OAuth server's metadata only at the
      API server, `https://openshift.default.svc/.well-known/oauth-authorization-server`.
      It describes the `issuer` as where `.well-known` resources are
      published but never shows the OAuth route serving them, so whether an
      outside client can discover it there is still unverified. The sample
      metadata has no `registration_endpoint`, and clients are `OAuthClient`
      objects an administrator creates.
    - With external OIDC the same guide lists the OAuth server and the OAuth
      APIs as intentionally removed. Built-in OAuth tokens do not exist
      there; direct mode is left with the provider's tokens and
      ServiceAccount tokens.
    - OpenShift AI 3.4 and 3.5 register MCP servers for the gen AI playground
      in a ConfigMap and have the user enter an access token; no OAuth
      discovery is documented there. Its gateway validates ServiceAccount
      bearer tokens against the API server, with `kube-rbac-proxy` for
      authorization: the same pattern as direct mode. The full flow with
      protected resource metadata is documented only for the Connectivity
      Link MCP gateway with an external OIDC provider.
    - The network security guide documents
      `policy-group.network.openshift.io/ingress: ""`, the label direct mode
      uses, for allowing external traffic "regardless of the router
      configuration" on OVN-Kubernetes, and marks the older
      `network.openshift.io/policy-group: ingress` as reserved. That answers
      the host-network router question from the documentation's side.
    - How third-party MCP clients behave on metadata with no authorization
      server was not found anywhere and is still untried.
- **No per-user Kubernetes RBAC through the gateway.** The gateway validates an
  external OIDC token, not an OpenShift OAuth token. The OpenShift MCP server
  gets per-user RBAC only by forwarding the token to the API server on clusters
  configured for external OIDC, and that pattern is exactly the token
  passthrough the MCP spec forbids for third-party servers. OVN Recon returns
  the same read-only data to every authorized caller, which matches what the
  plugin does today.
- **No command execution surface.** The server exposes derived data only. The
  collector's pod-exec capability stays internal and is never parameterized by
  tool input.
- **Bounded output.** Every list is paged or capped, and the raw snapshot is a
  resource rather than a tool result.

## Testing and evals

Unit tests follow the existing pattern: Go tests driven by
`collector/fixtures/snapshots/`, and the ported selectors asserting the same outcomes as
their Jest counterparts.

For the tools themselves, Anthropic's advice is to build an eval suite of
realistic, multi-call tasks with verifiable answers and run them with a simple
agent loop, tracking tool calls, tokens and errors, then feed transcripts back
into description and default tuning. Planned first tasks, all answerable from
the fixture corpus:

- Which interface and bridge carry CUDN `<x>` on node `<y>`?
- Which node is missing the bridge mapping for localnet `<z>`?
- What is the logical path from pod `<a>` to pod `<b>`?
- Which policy drops traffic from pod `<a>` to pod `<b>`, and who owns it?
- Whose address is `<ip>`, when two networks use the same subnet?
- Which zones carry the load balancer for Service `<s>`?
- Why does the logical view for node `<y>` show a fallback warning?

**As built (`ovn-recon-khy.7`, 2026-12-01).** The suite is `collector/evals`, a
separate Go module with its own make targets (`make eval-test`, `eval-smoke`, `eval`
in `collector/`) and README. Twenty tasks: sixteen with an answer, covering all nine
tools, and four the tools cannot answer. Of the planned tasks above, "which interface
and bridge carry CUDN x" is one of the four (the bridge is answerable from the bridge
mappings, the interface is not), and "which node is missing the bridge mapping" turned
out to be answerable from `get_logical_summary`, in about five calls. Three states the
healthy fixture capture lacks (a degraded zone, a Service missing from a zone, one
address on two networks) are made at run time on a copy of the fixtures. Checks are
patterns over the facts an answer states; no model grades anything.

One baseline and one tuned run, each 20 tasks x 3 attempts on `claude-opus-5-5` at
effort medium, are kept in `collector/evals/runs/`. Both passed 60 of 60, so on this
model the suite measures cost and routing, not correctness: the tuning round took
tool calls from 137 to 124 and tokens from 1.66 to 1.55 million. Three attempts per
task is a small sample and a 100% baseline leaves no room to show an improvement in
pass rate.

**Added with `ovn-recon-khy.12` (2026-12-09).** Twenty-two tasks: nineteen with an
answer, covering all twelve tools, and three the tools cannot answer. The kernel
route question, one of the four unanswerable ones, became answerable with
`match_route`, and two were added: "why can the external router not reach
10.65.0.0/24 through node ctrl-1" (`get_bgp_state`) and "which routes has BGP
installed" (`get_host_routes`). A fourth change to the corpus gives `ctrl-1` a BGP
session that is down. `make eval-test` passes; the three new tasks have not been
run against a model yet, so the kept runs in `runs/` still describe twenty tasks
and nine tools.

**Added with `ovn-recon-khy.10.1` (2026-12-24).** Twenty-five tasks with `bridge-name-known`
(`ovn-recon-khy.15`): twenty-two with
an answer, covering all thirteen tools, and three the tools cannot answer. "What MTU
is the cluster network configured with, and is IPsec enabled" became answerable with
`get_network_config`, a feature readiness question was added, and "which
RouteAdvertisements exist and are they accepted" took the unanswerable place: the new
tool says it does not list them. The harness runs the derived-model sidecar beside
the collector. `make eval-test` passes; the three new tasks have not been run against
a model.

The same two runs on `claude-haiku-5-5` (also in `runs/`) passed 60 of 60 as well,
with more calls (157 in each run, against 137 and 124) and no saving from the tuning:
Haiku never made the repeated `list_nodes` call the round removed, and it kept paging
a switch's ports for the missing backend after the description said not to (3 of 3
attempts, one result of 27,000 characters). So a description change that works on one
model did nothing on another, and the suite needs harder questions before it can
separate the two on correctness. Two checks were wrong in ways only Haiku's answers
showed, and were corrected before these numbers were taken.

Manual verification uses [MCP Inspector](https://github.com/modelcontextprotocol/inspector)
against a local `make run` collector in fixture mode, and `claude mcp add`
for end-to-end use from Claude Code.

## Phases

- **A. Foundation.** SDK dependency, `/mcp` handler, `list_nodes` over the status
  endpoint, `get_logical_summary`, resources, fixture mode, Inspector-verified.
- **B. Operator.** `spec.mcp`, NetworkPolicy, Kuadrant registrar, status.
- **C. Collector-native tools.** `find`, `explain_policy`, `get_service`,
  `get_construct`, `get_bond_state`. Later, over the collector's BGP runtime and
  kernel route reads (`ovn-recon-khy.12`): `get_bgp_state`, `get_host_routes`,
  `match_route`.
- **D. Diagnosis.** `trace_path`, `get_findings` over the three snapshot-only
  logical rules, the `diagnose_connectivity` prompt.
- **E. Hardening.** Direct-mode auth, evals, description tuning, docs.
- **F. Praxis.** Second registrar when the `aigateway.praxis.io` API ships.
- **G. Derived tools.** Decided in `ovn-recon-khy.11` (2026-12-24): the plugin's
  TypeScript models under Node beside the collector. `get_network_config` and the
  physical findings first, then `get_network` and `get_node_summary`, then the two
  prompts that need them.

## Initial Beads Backlog Mapping

| Work Item | Type | Issue ID | Status |
|---|---|---|---|
| MCP server epic | epic | `ovn-recon-khy` | `OPEN` |
| MCP foundation: stateless `/mcp` with `list_nodes` and `get_logical_summary` | task | `ovn-recon-khy.1` | `CLOSED` |
| Operator: `spec.mcp`, NetworkPolicy, conditional gateway registration | task | `ovn-recon-khy.2` | `CLOSED` |
| Port physical-topology selectors from TypeScript to Go (not planned: `khy.11` decided for Node) | task | `ovn-recon-khy.3` | `CLOSED` |
| Tools: `find`, `explain_policy`, `get_service`, `get_construct`, `get_bond_state` | task | `ovn-recon-khy.4` | `CLOSED` |
| Tools: `trace_path` and `get_findings` (snapshot-only logical rules) | task | `ovn-recon-khy.5` | `CLOSED` |
| Direct-access auth mode with TokenReview verifier | task | `ovn-recon-khy.6` | `CLOSED` |
| Evals and tool-description iteration loop | task | `ovn-recon-khy.7` | `CLOSED` |
| Prompts and user documentation | task | `ovn-recon-khy.8` | `CLOSED` |
| Praxis registrar | task | `ovn-recon-khy.9` | `DEFERRED` |
| Derived tools: `get_node_summary`, `get_network`, `get_network_config`, physical findings (tying BGP to a network or RouteAdvertisements included) | task | `ovn-recon-khy.10` | `OPEN` |
| Decide: port the derived models to Go, or run the TypeScript ones server-side | decision | `ovn-recon-khy.11` | `CLOSED` |
| Tools: `get_bgp_state`, `get_host_routes` and a collector-native `match_route` | task | `ovn-recon-khy.12` | `CLOSED` |
| Resources cannot be read through the Kuadrant MCP gateway: say so where a URI is handed out, record the smoke test | bug | `ovn-recon-khy.14` | `CLOSED` |
| Operator: `status.mcp.endpoint` follows a Route in front of the MCP gateway | bug | `ovn-recon-khy.13` | `CLOSED` |
| Derived-model sidecar (Node beside the collector) with `get_network_config` | task | `ovn-recon-khy.10.1` | `IN_PROGRESS` |
| `get_findings`: the physical and Kubernetes findings, from the plugin's rule registry | task | `ovn-recon-khy.10.2` | `OPEN` |
| Plugin: free the network and address models from React (two file moves) | task | `ovn-recon-khy.10.3` | `OPEN` |
| `get_network` | task | `ovn-recon-khy.10.4` | `OPEN` |
| `get_node_summary` | task | `ovn-recon-khy.10.5` | `OPEN` |
| Prompts: `explain_node`'s physical half and `audit_network` | task | `ovn-recon-khy.10.6` | `OPEN` |

## Open questions

1. Resolved 2026-11-04: the GA registration API is `mcp.kuadrant.io/v1`
   with `spec.prefix`. The per-tool authorization policy shape (CEL over
   `x-mcp-*` headers) comes from an article, not the 1.5 docs; confirm it in
   the *Secure your traffic* book before writing the recommended policy.
2. Should `spec.mcp.enabled` default on once the feature is stable, matching
   `spec.collector.enabled`?
3. Is the `credentialRef` shared-secret check worth the operational cost, given
   NetworkPolicy already limits ingress?
4. Resolved 2026-12-24 (`ovn-recon-khy.11`): the TypeScript models run server-side
   under Node; nothing is ported, so the plugin keeps computing its own derived
   relationships.
5. Resolved 2026-12-01: links are built by `src/routes.ts`, with `?select=KIND:NAME`
   on the graph pages. The server needs the same path builders in Go, kept in step
   by a test over the route patterns.
6. Fourteen tools or fewer? Settle with the evals whether `get_construct` and
   `get_service` are tools or resources.

   Evidence from the evals (`ovn-recon-khy.7`, 2026-12-01; 120 attempts on
   `claude-opus-5-5`, nine tools offered; not a decision):
   - No attempt chose the wrong one of the two, or another tool where one of them
     was right. All 18 attempts at the three Service tasks called `get_service`
     first; all 6 at the gateway router task called `get_construct` first.
   - Both were called with arguments a resource URI would have to encode:
     `get_service` by `vip` as often as by `service`, and with `response_format`;
     `get_construct` with `section`, `limit` and `response_format` (`detailed` in 15
     of 30 calls).
   - The one misuse was of `get_construct` as a search: paging 100 ports of a switch
     to look for an address `find` had already said no port holds (3 of 3 baseline
     attempts at one task, 15,000 characters each). A sentence in `find`'s and
     `get_service`'s descriptions ended it (0 of 3 after).
   - On `claude-haiku-5-5` (another 120 attempts) the picture is the same for
     choice: `get_service` first in the two tasks that name a Service, `find` first
     and `get_service` second where the question starts from an address,
     `get_construct` first for the gateway router. Haiku used `get_construct` as a
     search in 3 of 3 attempts before and after the description change.
   - What this does not show: behaviour with fourteen tools, since only nine exist.
   - 2026-12-23 (`ovn-recon-khy.14`): a resource cannot be read through the Kuadrant MCP
     gateway (see Resources above), so making either a resource would remove it for
     gateway clients.
7. Resolved 2026-12-01 (`ovn-recon-khy.4`): yes, cheaply enough, and the cost is not
   where the question put it. The collector never assembles a section per call: a zone
   is collected in one pass and kept whole, and `explain_policy` reads it as any
   request does. Measured on the largest fixture (`cnv-1`: 1.6 MB of JSON, of which
   the policy section is 0.85 MB with 672 ACLs and 903 port groups), on an Apple M3
   Max: decoding the zone costs 4.8 ms and 4.6 MB of allocation, and indexing the
   policy section and walking one port costs 0.05 ms (0.28 ms with the section
   repeated ten times). So the answer for one port is one zone decode, which the
   fixture store and the disk cache charge every REST request too; with no `node`
   argument, one more decode per stored zone to find the pod. Through `/mcp` on the
   three fixtures a call took 6 ms with `node` and 11 ms without. Not measured on a
   cluster: a zone ten times this size should cost about 50 ms and 46 MB of garbage
   per call by the same arithmetic. If that shows up, the smallest change is in
   `snapshot.DiskCache`: keep the last decoded entry per node in memory and reuse it
   while the file is unchanged, which helps every route. Benchmarks:
   `BenchmarkSnapshotDecode` (`collector/internal/snapshot`) and
   `BenchmarkExplainPolicy` (`collector/internal/mcpserver`).

## References

### Red Hat products

- [Model Context Protocol gateway for Red Hat OpenShift is now generally available](https://www.redhat.com/en/blog/model-context-protocol-gateway-red-hat-openshift-now-generally-available) (2026-10-16)
- [Locking down MCP at the gateway](https://developers.redhat.com/articles/2026/10/23/locking-down-mcp-at-the-gateway) (2026-10-23)
- [Advanced authentication and authorization for MCP Gateway](https://developers.redhat.com/articles/2025/12/12/advanced-authentication-authorization-mcp-gateway) (2025-12-12)
- [Connectivity Link 1.5: Introduction to the MCP gateway](https://docs.redhat.com/en/documentation/red_hat_connectivity_link/1.5/html/mcp_gateway/mcp-gateway-introduction)
- [Connectivity Link 1.5: Register MCP servers and create policies](https://docs.redhat.com/en/documentation/red_hat_connectivity_link/1.5/html/register_mcp_servers_and_create_policies/index)
- [Connectivity Link 1.3: Registering MCP servers and creating policies](https://docs.redhat.com/en/documentation/red_hat_connectivity_link/1.3/html/registering_mcp_servers_and_creating_policies/index) (Technology Preview API; superseded)
- [OpenShift AI 3.5: Working with the MCP catalog](https://docs.redhat.com/en/documentation/red_hat_openshift_ai_self-managed/3.5/html/working_with_the_mcp_catalog)
- [OpenShift 5.0: MCP server](https://docs.redhat.com/en/documentation/openshift_container_platform/5.0/html/ai_applications/mcp-server) and [OpenShift 4.22: MCP server](https://docs.redhat.com/en/documentation/openshift_container_platform/4.22/html/ai_applications/mcp-server)
- [OKD: MCP server overview](https://docs.okd.io/latest/ai_applications/mcp_server/mcp-server-overview.html)
- [openshift/openshift-mcp-server user guide](https://github.com/openshift/openshift-mcp-server/blob/main/docs/openshift/user-guide.md)
- [OpenShift Lightspeed 1.0: Configuring](https://docs.redhat.com/en/documentation/red_hat_openshift_lightspeed/1.0/html/configure/ols-configuring-openshift-lightspeed)
- [Simplify GitOps workflows with MCP in OpenShift Lightspeed](https://developers.redhat.com/articles/2026/07/21/simplify-gitops-workflows-mcp-openshift-lightspeed)

### Kuadrant and Praxis

- [Kuadrant MCP gateway: architecture overview](https://docs.kuadrant.io/1.4.x/mcp-gateway/docs/design/overview/)
- [Kuadrant MCP gateway: overview guide](https://docs.kuadrant.io/1.4.x/mcp-gateway/docs/guides/overview/)
- [Kuadrant/mcp-gateway PR 1645: MCP Gateway on Praxis (design)](https://github.com/Kuadrant/mcp-gateway/pull/1645)
- [Kuadrant/mcp-gateway issue 809: native Envoy MCP filter](https://github.com/Kuadrant/mcp-gateway/issues/809)
- [praxis-proxy/praxis](https://github.com/praxis-proxy/praxis) and [praxis-proxy/praxis issue 15: Istio epic](https://github.com/praxis-proxy/praxis/issues/15)
- [praxis-proxy/ai](https://github.com/praxis-proxy/ai), [issue 155: MCP gateway backend registry and tools/list aggregation](https://github.com/praxis-proxy/ai/issues/155), [issue 463: native kuadrant-filter integration](https://github.com/praxis-proxy/ai/issues/463), [PR 1833: Kuadrant MCP gateway authorization acceptance test](https://github.com/praxis-proxy/ai/pull/1833)
- [red-hat-data-services/ai-gateway-controller](https://github.com/red-hat-data-services/ai-gateway-controller) (deploys the Praxis ext-proc data plane)

### MCP specification

- [Specification 2026-07-28: Base protocol](https://modelcontextprotocol.io/specification/2026-07-28/basic)
- [Specification 2026-07-28: Authorization](https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization) and [Authorization security considerations](https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization/security-considerations)
- [Security best practices](https://modelcontextprotocol.io/docs/2026-07-28/tutorials/security/security_best_practices)
- [SEP-2567: sessionless MCP](https://github.com/modelcontextprotocol/modelcontextprotocol/pull/2567)
- [RFC 9728: OAuth 2.0 Protected Resource Metadata](https://www.rfc-editor.org/rfc/rfc9728)
- [RFC 8707: Resource Indicators for OAuth 2.0](https://www.rfc-editor.org/rfc/rfc8707)
- [MCP Inspector](https://github.com/modelcontextprotocol/inspector)

### Go SDK

- [modelcontextprotocol/go-sdk](https://github.com/modelcontextprotocol/go-sdk) (v1.8.0 at time of writing; v1.7.0+ targets 2026-07-28)
- [pkg.go.dev: mcp package](https://pkg.go.dev/github.com/modelcontextprotocol/go-sdk/mcp) and [auth package](https://pkg.go.dev/github.com/modelcontextprotocol/go-sdk/auth)

### Anthropic guidance on authoring tools and agents

- [Writing effective tools for agents — with agents](https://www.anthropic.com/engineering/writing-tools-for-agents) (2025-09-11)
- [Building agents that reach production systems with MCP](https://claude.com/resources/articles/building-agents-that-reach-production-systems-with-mcp) (2026-04-22)
- [Code execution with MCP: building more efficient agents](https://www.anthropic.com/engineering/code-execution-with-mcp) (2025-11-04)
- [Building effective agents](https://www.anthropic.com/engineering/building-effective-agents) (2024-12-19)

### Project documents this plan builds on

- `docs/tasks/OVN_LOGICAL_PERSPECTIVE_PLAN.md` — the snapshot contract and classification layer the tools read
- `docs/tasks/OVN_COLLECTOR_RUNTIME_SEMANTICS.md` — collector cache and fallback behavior
- `docs/EVENT_REASON_CATALOG.md` — operator events, served as an MCP resource
- `collector/api/logical-topology-snapshot.schema.json` — the snapshot schema, served as an MCP resource
