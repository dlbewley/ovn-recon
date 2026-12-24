# Troubleshooting Playbooks

## Baseline Variables

```bash
export APP_NAME='ovn-recon'
export APP_NAMESPACE='ovn-recon'
export APP_SELECTOR="app.kubernetes.io/name=$APP_NAME"
export OPERATOR_NAMESPACE='ovn-recon-operator-system'
```

## Quick Triage

```bash
oc get ovnrecon "$APP_NAME" -o yaml
oc get pods -n "$APP_NAMESPACE" -l "$APP_SELECTOR"
oc get pods -n "$APP_NAMESPACE" -l app.kubernetes.io/component=collector
oc get consoleplugin "$APP_NAME" -o yaml
```

## Event Queries

Operator Warning events are always emitted. Normal events are transition-driven and deduped.

```bash
oc get events -A \
  --field-selector involvedObject.kind=OvnRecon,involvedObject.name="$APP_NAME" \
  --sort-by='.lastTimestamp'
```

```bash
oc get events -A \
  --field-selector involvedObject.kind=OvnRecon,involvedObject.name="$APP_NAME",type=Warning \
  --sort-by='.lastTimestamp'
```

```bash
oc get events -A \
  --field-selector involvedObject.kind=OvnRecon,involvedObject.name="$APP_NAME",reason=CollectorRBACReconcileFailed
```

Reason meanings and compatibility policy are documented in `docs/EVENT_REASON_CATALOG.md`.

## Logging Profiles

### Normal (production-safe)

```bash
oc patch ovnrecon "$APP_NAME" --type=merge -p '{
  "spec": {
    "operator": {
      "logging": {
        "level": "info",
        "events": {
          "minType": "Normal",
          "dedupeWindow": "5m"
        }
      }
    },
    "consolePlugin": {
      "logging": {
        "level": "info",
        "accessLog": {
          "enabled": false
        }
      }
    },
    "collector": {
      "logging": {
        "level": "info",
        "includeProbeOutput": false
      }
    }
  }
}'
```

### High-verbosity debug

```bash
oc patch ovnrecon "$APP_NAME" --type=merge -p '{
  "spec": {
    "operator": {
      "logging": {
        "level": "debug",
        "events": {
          "minType": "Normal",
          "dedupeWindow": "30s"
        }
      }
    },
    "consolePlugin": {
      "logging": {
        "level": "debug",
        "accessLog": {
          "enabled": true
        }
      }
    },
    "collector": {
      "logging": {
        "level": "trace",
        "includeProbeOutput": true
      }
    }
  }
}'
```

`includeProbeOutput=true` logs raw command output and is not truncated. Treat as sensitive/high-volume and disable after debugging.

## Playbook: Operator Reconcile Failures

1. Check CR conditions:
```bash
oc get ovnrecon "$APP_NAME" -o jsonpath='{range .status.conditions[*]}{.type}{"\t"}{.status}{"\t"}{.reason}{"\t"}{.message}{"\n"}{end}'
```

2. Check operator logs:
```bash
oc logs -n "$OPERATOR_NAMESPACE" deployment/ovn-recon-operator-controller-manager --since=15m
```

3. Correlate by `reconcileID` and `phase` in logs to identify failing reconciliation steps.

## Playbook: Collector Problems

1. Verify collector deployment and env:
```bash
oc get deploy "${APP_NAME}-collector" -n "$APP_NAMESPACE" -o jsonpath='{range .spec.template.spec.containers[0].env[*]}{.name}={.value}{"\n"}{end}'
```

2. Check collector logs:
```bash
oc logs -n "$APP_NAMESPACE" deployment/"${APP_NAME}-collector" --since=15m
```

3. If warnings indicate probe/parse issues, temporarily use high-verbosity mode and re-check logs/events.

### "You don't have permission to see the collector's settings"

The signed-in user may not list `ovnrecons.recon.bewley.net`, which OVN Recon reads to learn whether
the collector is on. The collector is not asked, so the logical topology views and the OVN part of
search are left out. Grant a role that can read OvnRecon resources and, for live OVN data,
`get` `nodes`.

### "You need permission to get nodes to see live OVN data"

The collector answers only console users who may `get` `nodes`
([OPERATOR.md](../OPERATOR.md#who-may-see-live-ovn-data)). Check the user, and grant a role if they
should see it:

```bash
oc auth can-i get nodes --as=<user>
```

- **"The collector could not check your permissions (HTTP 503)"**: the collector's own reviews
  fail. Look for `token review failed` or `REST requests refused` in its log, and for the
  ClusterRoleBinding `<name>-collector-auth-delegator`.
- **"The collector did not accept your sign-in"**: the API server rejected the token the console
  sent, or none arrived. Sign out of the console and in again.
- **"Collector is not answering (HTTP 403)"**: the plugin image is older than the collector and
  does not know this answer. The cause is the same missing permission.

### "Not visible to you" in place of a count

The signed-in user may not list that resource, so OVN Recon leaves the count out rather than say 0.
The Findings tab names every input it could not read, because findings that need it may be missing.
A count of 0 means the list was read and is empty. Check what the user may list:

```bash
oc auth can-i list nodenetworkstates.nmstate.io --as=<user>
```

## Playbook: MCP Server

Start with what the operator resolved and whether the endpoint is being served at all:

```bash
oc get ovnrecon "$APP_NAME" -o jsonpath='{.status.mcp}' | jq
oc logs -n "$APP_NAMESPACE" deployment/"${APP_NAME}-collector" | grep -i mcp
```

`status.mcp` is absent while `spec.mcp.enabled` is off. The collector logs `MCP server enabled`
with its auth mode at start-up, or `MCP server not served` with the reason. `reason` values are
explained in [EVENT_REASON_CATALOG.md](EVENT_REASON_CATALOG.md).

To rule the gateway, the Route and the NetworkPolicy in or out, call the endpoint from your
workstation; `oc port-forward` is not subject to the NetworkPolicy:

```bash
oc port-forward -n "$APP_NAMESPACE" deployment/"${APP_NAME}-collector" 18090:8090 &
curl -s http://localhost:18090/mcp -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}' | jq -r '.result.tools[].name'
```

Nine names means the server is healthy and the problem is in front of it. In direct mode add
`-H "Authorization: Bearer $(oc whoami -t)"`. The `curl` call is the one used against a local
fixture collector in [BUILDING.md](BUILDING.md#trying-the-mcp-server-locally); the commands in
the rest of this playbook were written from the operator's behaviour and Red Hat's
documentation and have not been run against a cluster.

**The gateway's tool list has no `ovnrecon_` tools.**

1. `status.mcp.registered` is `false`: read `reason`. `MCPGatewayNotFound` means the Kuadrant
   MCP gateway API is not installed (`gateway.mode: auto` then registers nowhere);
   `MCPRegistrationFailed` carries the cause in `message`; `MCPDirectAccess` means
   `auth.mode: direct`, which never registers with a gateway; `MCPCollectorDisabled` means the
   collector that serves MCP is off.
2. `registered` is `true`: the operator wrote its objects, and the gateway's verdict is on the
   registration. `oc get mcpsr -n "$APP_NAMESPACE"` should show `READY` `True` and `TOOLS` `9`;
   `oc describe mcpsr "${APP_NAME}-mcp" -n "$APP_NAMESPACE"` has the conditions.
3. Not ready: check that the `HTTPRoute` was accepted by the Gateway
   (`oc describe httproute "${APP_NAME}-mcp" -n "$APP_NAMESPACE"`). The operator does not check
   the listener's `allowedRoutes`, and a listener that admits only its own namespace refuses
   the route. Check too that the `MCPGatewayExtension` for that Gateway is `Ready`.
4. Ready but zero tools: the broker could not reach the collector. Its namespace must be one
   the collector NetworkPolicy admits, see below. The Connectivity Link *Troubleshoot* guide
   also has you read the broker's logs and restart the broker after changing a registration.
5. Tools are listed under another prefix: `spec.mcp.gateway.prefix` was set; the default is
   `ovnrecon_`.

**401 in direct mode.** The collector answers 401 with a `WWW-Authenticate: Bearer` challenge
when the request has no `Authorization: Bearer` header or the API server rejects the token.
Usual causes: the token expired (`oc whoami -t` again, or `oc create token <sa>`); the client
sent no token because it expected to discover an OAuth server, which the metadata does not
name unless `spec.mcp.auth.authorizationServers` is set; `spec.mcp.auth.audiences` is set and
the token was not issued for one of them (an OAuth access token never is: use
`oc create token <sa> --audience=<audience>`). A collector that cannot create TokenReviews at
all does not serve `/mcp`: look for `MCP server not served` in its log and for the
ClusterRoleBinding `<name>-collector-auth-delegator`.

**403 in direct mode.** The token is good and its user may not `get` `nodes`:

```bash
oc auth can-i get nodes --as=<user>
oc adm policy add-cluster-role-to-user cluster-reader <user>   # or a narrower ClusterRole granting get on nodes
```

A scoped OAuth token is judged by its scopes as well as its user. A verdict is cached for 30
seconds, so a new role binding can take that long to count.

**The request never arrives (timeout, connection reset, 503 from the router).** The
[collector NetworkPolicy](../OPERATOR.md#collector-networkpolicy) admits port 8090 only from
the plugin pods, the MCP gateway's and its broker's namespaces once registered, and in direct
mode the ingress routers. A pod anywhere else, an assistant running in its own namespace
included, is dropped without an answer; send it through the gateway or, in direct mode,
through a Route limited to `/mcp`.

```bash
oc get networkpolicy "${APP_NAME}-collector" -n "$APP_NAMESPACE" -o yaml
```

**A resource is listed and cannot be read (`Resource not found`, or `resources not supported`).**
The client is connected through the MCP gateway. The Kuadrant MCP gateway federates tools,
prompts and `ui://` resources (MCP Apps) and nothing else, by design
([its guide](https://github.com/Kuadrant/mcp-gateway/blob/main/docs/guides/register-mcp-servers.md),
[issue 788](https://github.com/Kuadrant/mcp-gateway/issues/788)); general URI schemes and
resource templates were closed as not planned
([issue 1238](https://github.com/Kuadrant/mcp-gateway/issues/1238)). So `resources/list`
shows OVN Recon's two static resources, `resources/read` of either is answered by the gateway
itself with `Resource not found`, and the node snapshot template is never offered. The
collector is not asked and logs nothing. **Resources need direct access today**: a client
connected to the collector's own `/mcp` (`spec.mcp.auth.mode: direct`, or a port-forward).
Through a gateway use the tools, which all pass: `get_construct` and `find` return the rows of
a node's snapshot; no tool returns the whole snapshot, its schema or the event-reason catalog
(`ovn-recon-khy.14`). The answers that carry a snapshot URI (`list_nodes` and
`get_logical_summary` with `response_format: detailed`) say this in `resourceNote`.

**An answer describes fixture data, or says it is not live.** With a cluster, a zone whose
live read failed is served from the cache or, failing that, from a placeholder fixture, and
says so: its `warnings` carry `LIVE_PROBE_FAILED`, `list_nodes` reports the zone's
`sourceHealth` as `degraded`, and `get_findings` raises `collector-degraded` for it.
`get_bond_state`, `get_bgp_state`, `get_host_routes` and `match_route`, which read the node
itself, set `live: false`, keep the `LIVE_PROBE_FAILED` warning and explain in `provenance`. That is the collector
failing to read OVN, not an MCP problem: follow the collector playbook above. `COLLECTOR_WARMING`
on a zone means the start-up sweep has not reached it yet; ask again in a minute. Every answer
from a collector started without a cluster (`make run` on a workstation) is fixture data.

**A prompt names a tool the client cannot find.** Behind the gateway tools are prefixed
(`ovnrecon_find`) while the prompt text names them bare (`find`): the collector does not know
the gateway's prefix. Tell the agent the prefix, or call the tools by their prefixed names.

### MCP gateway smoke test

Run this after installing or upgrading the MCP gateway, and after a collector release that
adds a tool, prompt or resource. It sends the same seven requests to the gateway and to the
collector, so a difference is the gateway's doing. Read-only throughout.

```bash
# The gateway's MCP endpoint, or http://localhost:18090/mcp for the collector behind the
# port-forward above. MCP_TOKEN only where the endpoint wants a bearer token.
MCP_URL=https://<gateway-host>/mcp
hdr=(-H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream')
[ -n "$MCP_TOKEN" ] && hdr+=(-H "Authorization: Bearer $MCP_TOKEN")

# The gateway issues a session at initialize and wants it on every request; the collector is
# stateless and issues none. Answers may arrive as one server-sent event.
sid=$(curl -s -D - -o /dev/null "$MCP_URL" "${hdr[@]}" -d '{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"smoke-test","version":"0"}}}' \
  | tr -d '\r' | awk 'tolower($1)=="mcp-session-id:"{print $2}')
[ -n "$sid" ] && hdr+=(-H "Mcp-Session-Id: $sid")
mcp() { curl -s "$MCP_URL" "${hdr[@]}" -d "$1" | sed 's/^data: //' | grep '^{'; }
mcp '{"jsonrpc":"2.0","method":"notifications/initialized"}'

P=ovnrecon_   # the gateway's prefix (spec.mcp.gateway.prefix); empty against the collector

mcp '{"jsonrpc":"2.0","id":1,"method":"tools/list"}' | jq -r '.result.tools[].name'
mcp '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"'$P'list_nodes","arguments":{}}}' | jq '.result.isError, (.result.content[0].text | fromjson | .total)'
mcp '{"jsonrpc":"2.0","id":3,"method":"prompts/list"}' | jq -r '.result.prompts[].name'
mcp '{"jsonrpc":"2.0","id":4,"method":"prompts/get","params":{"name":"'$P'explain_node","arguments":{"node":"<node>"}}}' | jq '.result.messages | length'
mcp '{"jsonrpc":"2.0","id":5,"method":"resources/list"}' | jq -r '.result.resources[].uri'
mcp '{"jsonrpc":"2.0","id":6,"method":"resources/read","params":{"uri":"ovnrecon://docs/event-reasons"}}' | jq '{error, isError: .result.isError, text: (.result.contents // .result.content)[0].text[0:60]}'
mcp '{"jsonrpc":"2.0","id":7,"method":"resources/templates/list"}' | jq '{error, templates: [.result.resourceTemplates[]?.uriTemplate]}'
```

What passed on 2026-12-23, collector v1.0.9-a8, through the Kuadrant MCP gateway
(`mcp.kuadrant.io/v1`) as shipped with OpenShift AI 3.6, and sent straight to the collector:

| # | Request | Through the gateway | Collector directly |
|---|---|---|---|
| 1 | `tools/list` | Pass: twelve tools, each prefixed `ovnrecon_` | Pass: twelve tools, bare names |
| 2 | `tools/call` | Pass, all twelve tools | Pass |
| 3 | `prompts/list` | Pass: two prompts, prefixed | Pass: two prompts |
| 4 | `prompts/get` | Pass, by the prefixed name | Pass |
| 5 | `resources/list` | Lists the two static resources, URIs not prefixed | Pass: the same two |
| 6 | `resources/read` | **Fails**: a result with `isError` true and `MCP error -32602: Resource not found`, for either URI | Pass |
| 7 | `resources/templates/list` | **Fails**: error -32601 `resources not supported` | Pass: `ovnrecon://nodes/{name}/snapshot` |

Rows 6 and 7 are how the gateway is built, not a fault in this installation: see "A resource
is listed and cannot be read" below. The table was recorded with an MCP client; the `curl`
commands above were run only against a fixture collector, so against a gateway expect to
adjust the handshake to its version. If a later gateway passes rows 6 and 7, update this table
and drop the notes that tell agents resources need direct access (`resourceAccessNote` and
`snapshotResourceNote` in `collector/internal/mcpserver/resources.go`).

## Playbook: Console Plugin (nginx) Problems

1. Verify plugin pod and logging env:
```bash
oc get deploy "$APP_NAME" -n "$APP_NAMESPACE" -o jsonpath='{range .spec.template.spec.containers[0].env[*]}{.name}={.value}{"\n"}{end}'
```

2. Verify health and readiness in pod:
```bash
oc exec -n "$APP_NAMESPACE" deployment/"$APP_NAME" -- curl -sk https://localhost:9443/healthz
oc exec -n "$APP_NAMESPACE" deployment/"$APP_NAME" -- curl -sk https://localhost:9443/readyz
```

3. Verify manifest serving:
```bash
oc exec -n "$APP_NAMESPACE" deployment/"$APP_NAME" -- \
  curl -sk https://localhost:9443/plugin-manifest.json | jq
```

4. If plugin is still missing in console, inspect `ConsolePlugin` and console operator rollout:
```bash
oc get consoleplugin "$APP_NAME" -o yaml
oc rollout status deployment/console -n openshift-console
```

## Playbook: Console Views

**No OVN Recon tab or action on a Node, CUDN, UDN or NAD page.** Console
integration is off by default. Check what the operator resolved:

```bash
oc get ovnrecon ovn-recon -o jsonpath='{.status.effective.consolePlugin.integration}'
```

Turn the switches on under `spec.consolePlugin.integration` (see
[OPERATOR.md](../OPERATOR.md#console-integration)). The plugin reads these
values from the `OvnRecon` resource in the browser, so a user who may not read
that resource sees neither tabs nor actions. Reload the console page if they do
not appear after a change.

**"Failed to load module" right after an upgrade.** A console tab that was open
while the plugin was upgraded can fail to load an OVN Recon page. Reload the
browser tab.

**Search says the result is partial.** OVN objects are searched by the
collector. When it is disabled or unreachable, the search covers only each
node's NodeNetworkState. See the collector playbook above.

**A link opens a view with nothing selected.** The `?select=` value names an
object that no longer exists, or one in a lane that is hidden (turn on **Show
hidden columns** or **Show Net Attach Defs** on the physical view).
