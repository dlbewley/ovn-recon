# Operator Event Reason Catalog

This document defines the current `reason` values emitted by the `ovn-recon` operator and the compatibility policy for reason changes.

## Scope

- Applies to Kubernetes Events emitted by the operator controller.
- Applies to status condition `reason` fields set on `OvnRecon`.
- Covers behavior in the current `v1beta1` operator line.

## Current Reason Catalog

| Reason | Event Type | Typical Condition Type | Meaning |
|---|---|---|---|
| `NotPrimary` | `Warning` | `Available`, `PluginEnabled` | Reconcile skipped because another `OvnRecon` instance is primary. |
| `NamespaceNotFound` | `Warning` | `NamespaceReady` | Target namespace is missing or not readable. |
| `NamespaceFound` | `Normal` | `NamespaceReady` | Target namespace exists and is usable. |
| `DeploymentReconcileFailed` | `Warning` | `Available` | Plugin backend Deployment reconcile failed. |
| `ServiceReconcileFailed` | `Warning` | `ServiceReady` | Plugin Service reconcile failed. |
| `ServiceReady` | `Normal` | `ServiceReady` | Plugin Service reconcile succeeded. |
| `CollectorRBACReconcileFailed` | `Warning` | `CollectorReady` | Collector RBAC reconcile failed. |
| `CollectorDeploymentReconcileFailed` | `Warning` | `CollectorReady` | Collector Deployment reconcile failed. |
| `CollectorServiceReconcileFailed` | `Warning` | `CollectorReady` | Collector Service reconcile failed. |
| `CollectorReady` | `Normal` | `CollectorReady` | Collector resources are reconciled and ready. |
| `CollectorNetworkPolicyReconcileFailed` | `Warning` | `CollectorReady` | The NetworkPolicy that restricts ingress to the collector could not be reconciled. |
| `CollectorFeatureDisabled` | `Normal` | `CollectorReady` | Collector feature is disabled and collector resources are not active. |
| `ConsolePluginReconcileFailed` | `Warning` | `ConsolePluginReady` | ConsolePlugin reconcile failed. |
| `ConsolePluginReady` | `Normal` | `ConsolePluginReady` | ConsolePlugin reconcile succeeded. |
| `DeploymentReady` | `Normal` | `Available` | Plugin Deployment reports ready replicas. |
| `DeploymentNotReady` | `Normal` | `Available` | Plugin Deployment exists but is not ready yet. |
| `ConsoleOperatorUpdateFailed` | `Warning` | `PluginEnabled` | Console operator patch/update failed. |
| `PluginEnabled` | `Normal` | `PluginEnabled` | Plugin is enabled in console operator config/status. |
| `PluginEnabling` | `Normal` | `PluginEnabled` | Plugin enablement has been requested and is in progress. |
| `PluginDisabled` | `Normal` | `PluginEnabled` | Plugin enablement is disabled by spec. |
| `MCPDisabled` | none | `MCPRegistered` | `spec.mcp.enabled` is off. The resting state; condition only, no event. |
| `MCPUnregistered` | `Normal` | `MCPRegistered` | MCP was turned off and the gateway registration objects were removed. |
| `MCPCollectorDisabled` | `Warning` | `MCPRegistered` | MCP is enabled but the collector, which serves it, is disabled. |
| `MCPGatewayNone` | `Normal` | `MCPRegistered` | MCP is enabled with `gateway.mode: none`; nothing is registered. |
| `MCPDirectAccess` | `Normal` | `MCPRegistered` | MCP is enabled with `auth.mode: direct`: the collector authenticates callers itself and nothing is registered with a gateway. |
| `MCPGatewayNotFound` | `Normal` | `MCPRegistered` | `gateway.mode: auto` found no supported gateway API on the cluster; nothing is registered. Rechecked every 5 minutes. |
| `MCPGatewayUnsupported` | `Warning` | `MCPRegistered` | `gateway.mode: praxis`, which this operator does not implement yet; nothing is registered. |
| `MCPRegistered` | `Normal` | `MCPRegistered` | The registration objects exist for the resolved gateway. |
| `MCPRegistrationFailed` | `Warning` | `MCPRegistered` | Registration could not be completed: the requested gateway API is missing, no gateway was found, or a registration object could not be written. Retried every 5 minutes; the rest of the reconcile is unaffected. |
| `MCPUnregisterFailed` | `Warning` | `MCPRegistered` | Registration objects could not be removed. Retried every 5 minutes. |

MCP events are recorded when the outcome changes, not on every retry. The same reason is
also published as `status.mcp.reason`.

## Compatibility Policy

We attempt event reason stability within each minor release line.

- Allowed without compatibility warning:
  - adding new reasons
  - adding new call sites for existing reasons
- Requires explicit compatibility handling:
  - renaming an existing reason
  - removing an existing reason
  - changing semantics of an existing reason in a way that breaks automation

## Release Note Requirements For Reason Changes

Any non-additive reason change must include:

1. A release note entry listing old and new reason values.
2. A migration note describing any alert or automation updates needed.
3. A code/test update to the reason catalog regression check:
   - `operator/internal/controller/reason_catalog_test.go`

When practical, provide a short compatibility window by emitting the old and new reason in adjacent releases or by documenting an equivalent mapping.
