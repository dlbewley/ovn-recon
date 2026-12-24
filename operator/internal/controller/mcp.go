/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controller

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	reconv1beta1 "github.com/dlbewley/ovn-recon-operator/api/v1beta1"
)

// The MCP half of the operator (ovn-recon-khy.2). The collector serves a
// read-only MCP endpoint at /mcp on its existing port and never knows which
// gateway is in front of it; registering that endpoint with a gateway, and
// keeping everything else away from the collector, is done here.

const (
	mcpGatewayModeAuto     = "auto"
	mcpGatewayModeKuadrant = "kuadrant"
	mcpGatewayModePraxis   = "praxis"
	mcpGatewayModeNone     = "none"

	defaultMCPPrefix = "ovnrecon_"

	// Who authenticates a caller of /mcp (ovn-recon-khy.6): a gateway in
	// front of the collector, or the collector itself.
	mcpAuthModeGateway = "gateway"
	mcpAuthModeDirect  = "direct"

	// The collector reads these only in direct mode.
	collectorMCPAuthModeEnv             = "COLLECTOR_MCP_AUTH_MODE"
	collectorMCPAuthAudiencesEnv        = "COLLECTOR_MCP_AUTH_AUDIENCES"
	collectorMCPResourceURLEnv          = "COLLECTOR_MCP_RESOURCE_URL"
	collectorMCPAuthorizationServersEnv = "COLLECTOR_MCP_AUTHORIZATION_SERVERS"

	// collectorRESTAuthModeEnv makes the collector review the token of each
	// REST caller: the console user's, which the console puts on the request
	// and the plugin's nginx passes on (ovn-recon-49x). It is always set. A
	// collector that predates the variable ignores it.
	collectorRESTAuthModeEnv   = "COLLECTOR_REST_AUTH_MODE"
	collectorRESTAuthModeToken = "token"

	// authDelegatorClusterRole is the built-in role that allows creating
	// TokenReviews and SubjectAccessReviews, and nothing else.
	authDelegatorClusterRole = "system:auth-delegator"

	// ingressPolicyGroupLabel marks the namespaces OpenShift's ingress
	// routers run in, for use in NetworkPolicy.
	ingressPolicyGroupLabel = "policy-group.network.openshift.io/ingress"

	// collectorMCPPath is where the collector mounts its MCP handler.
	collectorMCPPath = "/mcp"
	// collectorPort is the collector's one port: REST and MCP share it.
	collectorPort int32 = 8090

	// collectorMCPEnabledEnv tells the collector whether spec.mcp.enabled is
	// on. A collector that predates the variable ignores it.
	collectorMCPEnabledEnv = "COLLECTOR_MCP_ENABLED"

	// mcpRegisteredCondition is True only while registration objects exist.
	mcpRegisteredCondition = "MCPRegistered"

	// mcpGatewayRecheck is how often an enabled endpoint looks again at the
	// gateway, registered or not. Nothing watches the gateway's API, which may
	// not even be installed, so a gateway that arrives later, or one whose
	// public address changes, is found by this requeue rather than by an event.
	mcpGatewayRecheck = 5 * time.Minute
)

// Reasons for the MCPRegistered condition, status.mcp.reason and the events
// that go with them. They are part of docs/EVENT_REASON_CATALOG.md;
// reason_catalog_test.go reads these constants.
const (
	reasonMCPDisabled                = "MCPDisabled"
	reasonMCPCollectorDisabled       = "MCPCollectorDisabled"
	reasonMCPGatewayNone             = "MCPGatewayNone"
	reasonMCPDirectAccess            = "MCPDirectAccess"
	reasonMCPGatewayNotFound         = "MCPGatewayNotFound"
	reasonMCPGatewayUnsupported      = "MCPGatewayUnsupported"
	reasonMCPRegistered              = "MCPRegistered"
	reasonMCPRegistrationFailed      = "MCPRegistrationFailed"
	reasonMCPUnregistered            = "MCPUnregistered"
	reasonMCPUnregisterFailed        = "MCPUnregisterFailed"
	reasonCollectorNetworkPolicyFail = "CollectorNetworkPolicyReconcileFailed"
)

func mcpEnabledFor(ovnRecon *reconv1beta1.OvnRecon) bool {
	return ovnRecon.Spec.MCP.Enabled != nil && *ovnRecon.Spec.MCP.Enabled
}

func mcpGatewayModeFor(ovnRecon *reconv1beta1.OvnRecon) string {
	switch mode := strings.ToLower(strings.TrimSpace(ovnRecon.Spec.MCP.Gateway.Mode)); mode {
	case mcpGatewayModeKuadrant, mcpGatewayModePraxis, mcpGatewayModeNone:
		return mode
	default:
		return mcpGatewayModeAuto
	}
}

func mcpAuthModeFor(ovnRecon *reconv1beta1.OvnRecon) string {
	if strings.ToLower(strings.TrimSpace(ovnRecon.Spec.MCP.Auth.Mode)) == mcpAuthModeDirect {
		return mcpAuthModeDirect
	}
	return mcpAuthModeGateway
}

// mcpDirectAccess reports whether the collector itself authenticates callers
// of /mcp: MCP on, the collector that serves it on, and auth.mode direct.
func mcpDirectAccess(ovnRecon *reconv1beta1.OvnRecon) bool {
	return mcpEnabledFor(ovnRecon) && collectorFeatureEnabled(ovnRecon) && mcpAuthModeFor(ovnRecon) == mcpAuthModeDirect
}

// collectorMCPAuthEnv is the collector's auth configuration. The mode is
// always set, so the Deployment says which one is in force; the rest only in
// direct mode, where the collector reads it.
func collectorMCPAuthEnv(ovnRecon *reconv1beta1.OvnRecon) []corev1.EnvVar {
	env := []corev1.EnvVar{{Name: collectorMCPAuthModeEnv, Value: mcpAuthModeFor(ovnRecon)}}
	if mcpAuthModeFor(ovnRecon) != mcpAuthModeDirect {
		return env
	}
	auth := ovnRecon.Spec.MCP.Auth
	if audiences := sortedUnique(auth.Audiences); len(audiences) > 0 {
		env = append(env, corev1.EnvVar{Name: collectorMCPAuthAudiencesEnv, Value: strings.Join(audiences, ",")})
	}
	if resourceURL := strings.TrimSpace(auth.ResourceURL); resourceURL != "" {
		env = append(env, corev1.EnvVar{Name: collectorMCPResourceURLEnv, Value: resourceURL})
	}
	if servers := sortedUnique(auth.AuthorizationServers); len(servers) > 0 {
		env = append(env, corev1.EnvVar{Name: collectorMCPAuthorizationServersEnv, Value: strings.Join(servers, ",")})
	}
	return env
}

func collectorAuthDelegatorBindingName(ovnRecon *reconv1beta1.OvnRecon) string {
	return collectorName(ovnRecon) + "-auth-delegator"
}

func mcpPrefixFor(ovnRecon *reconv1beta1.OvnRecon) string {
	if prefix := strings.TrimSpace(ovnRecon.Spec.MCP.Gateway.Prefix); prefix != "" {
		return prefix
	}
	return defaultMCPPrefix
}

func effectiveMCPFor(ovnRecon *reconv1beta1.OvnRecon) reconv1beta1.EffectiveMCP {
	return reconv1beta1.EffectiveMCP{
		Enabled:     mcpEnabledFor(ovnRecon),
		GatewayMode: mcpGatewayModeFor(ovnRecon),
		Prefix:      mcpPrefixFor(ovnRecon),
		AuthMode:    mcpAuthModeFor(ovnRecon),
	}
}

// mcpRegistrationName names the objects that register the endpoint.
func mcpRegistrationName(ovnRecon *reconv1beta1.OvnRecon) string {
	return ovnRecon.Name + "-mcp"
}

func collectorNetworkPolicyName(ovnRecon *reconv1beta1.OvnRecon) string {
	return collectorName(ovnRecon)
}

// DesiredCollectorNetworkPolicy admits to the collector only what calls it.
//
// The collector execs into OVN pods on behalf of whoever asks. It checks the
// callers of its REST routes itself (ovn-recon-49x), but in gateway mode it
// trusts whoever reaches /mcp, and a collector image older than that check
// trusts everyone. Its callers are:
//
//   - the plugin pods. The browser never reaches the collector through a
//     ConsolePlugin proxy: the console's plugin-assets handler forwards to the
//     plugin pod's own nginx, which proxies /api/v1/ to the collector Service
//     (nginx.conf at the repository root). They are admitted by pod label.
//
//   - the MCP gateway, only once a registration has resolved one. A gateway
//     is admitted by namespace, not by pod label: its documentation promises
//     no labels for its proxy or broker pods, and guessing them would break
//     registration without a word.
//
//   - in direct-access mode only (spec.mcp.auth.mode: direct), the cluster's
//     ingress routers, so a Route can bring callers from outside the cluster
//     to /mcp, where the collector checks each one's token. A NetworkPolicy
//     filters by port, not by path, and the REST routes share the port: the
//     routers are admitted, other namespaces are not, and the Route itself
//     should be limited to the path /mcp.
//
// Nothing else is listed. Kubelet probes come from the pod's own node, which
// NetworkPolicy does not filter.
//
// The policy applies whether or not MCP is enabled: the gap it closes has
// nothing to do with MCP.
func DesiredCollectorNetworkPolicy(ovnRecon *reconv1beta1.OvnRecon, gatewayNamespaces []string) *networkingv1.NetworkPolicy {
	appLabels := labelsForOvnRecon(ovnRecon.Name)
	appLabels[componentLabelKey] = componentCollector

	tcp := corev1.ProtocolTCP
	port := intstr.FromInt32(collectorPort)
	peers := []networkingv1.NetworkPolicyPeer{{
		PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{
			ManagedByLabelKey: ManagedByLabelValue,
			instanceLabelKey:  ovnRecon.Name,
			componentLabelKey: componentPlugin,
		}},
	}}
	for _, namespace := range sortedUnique(gatewayNamespaces) {
		peers = append(peers, networkingv1.NetworkPolicyPeer{
			NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{
				corev1.LabelMetadataName: namespace,
			}},
		})
	}

	if mcpDirectAccess(ovnRecon) {
		peers = append(peers, networkingv1.NetworkPolicyPeer{
			NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{
				ingressPolicyGroupLabel: "",
			}},
		})
	}

	return &networkingv1.NetworkPolicy{
		TypeMeta: metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "NetworkPolicy"},
		ObjectMeta: metav1.ObjectMeta{
			Name:        collectorNetworkPolicyName(ovnRecon),
			Namespace:   targetNamespace(ovnRecon),
			Labels:      appLabels,
			Annotations: operatorVersionAnnotations(),
		},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{
				ManagedByLabelKey: ManagedByLabelValue,
				instanceLabelKey:  ovnRecon.Name,
				componentLabelKey: componentCollector,
			}},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
			Ingress: []networkingv1.NetworkPolicyIngressRule{{
				From:  peers,
				Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &port}},
			}},
		},
	}
}

func sortedUnique(values []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

func (r *OvnReconReconciler) reconcileCollectorNetworkPolicy(ctx context.Context, ovnRecon *reconv1beta1.OvnRecon, gatewayNamespaces []string) error {
	desired := DesiredCollectorNetworkPolicy(ovnRecon, gatewayNamespaces)
	policy := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: desired.Name, Namespace: desired.Namespace},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, policy, func() error {
		ensureManagedLabels(policy, desired.Labels)
		if err := setManagedOwner(ovnRecon, policy, r.Scheme); err != nil {
			return err
		}
		policy.Annotations = mergeStringMap(policy.Annotations, desired.Annotations)
		policy.Spec = desired.Spec
		return nil
	})
	return err
}

func (r *OvnReconReconciler) deleteCollectorNetworkPolicy(ctx context.Context, ovnRecon *reconv1beta1.OvnRecon) error {
	policy := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      collectorNetworkPolicyName(ovnRecon),
			Namespace: targetNamespace(ovnRecon),
		},
	}
	if err := r.Delete(ctx, policy); err != nil && !errors.IsNotFound(err) {
		return err
	}
	return nil
}

// mcpOutcome is what one reconcile decided about MCP.
type mcpOutcome struct {
	// status is what status.mcp should say; nil while MCP is off.
	status *reconv1beta1.MCPStatus
	// registered drives the MCPRegistered condition.
	registered bool
	reason     string
	message    string
	// eventType of the event recorded when the outcome changes.
	eventType string
	// gatewayNamespaces are admitted by the collector NetworkPolicy.
	gatewayNamespaces []string
	// requeueAfter is non-zero while the operator should look again.
	requeueAfter time.Duration
}

func (r *OvnReconReconciler) gatewayRegistrars() []GatewayRegistrar {
	if r.Registrars != nil {
		return r.Registrars
	}
	return []GatewayRegistrar{NewKuadrantRegistrar(r.Client, r.Scheme)}
}

func hasMCPRegistrations(ovnRecon *reconv1beta1.OvnRecon) bool {
	return ovnRecon.Status.MCP != nil && len(ovnRecon.Status.MCP.Registrations) > 0
}

// unregisterMCP removes whatever an earlier reconcile registered. It asks
// every registrar, because the mode that created the objects may no longer be
// the mode in the spec. It does nothing, and touches no gateway API, unless
// status.mcp says something was registered.
func (r *OvnReconReconciler) unregisterMCP(ctx context.Context, ovnRecon *reconv1beta1.OvnRecon, except GatewayRegistrar) (bool, error) {
	if !hasMCPRegistrations(ovnRecon) {
		return false, nil
	}
	removed := false
	for _, registrar := range r.gatewayRegistrars() {
		if except != nil && registrar.Mode() == except.Mode() {
			continue
		}
		if ovnRecon.Status.MCP.Mode != registrar.Mode() {
			continue
		}
		if err := registrar.Unregister(ctx, ovnRecon); err != nil {
			return removed, err
		}
		removed = true
	}
	return removed, nil
}

// resolveMCP registers, or removes the registration of, the collector's MCP
// endpoint and reports what it did. It never returns an error: a gateway is an
// optional dependency, and a problem with it must not stop the plugin and the
// collector from being reconciled. Failures are reported in the outcome.
func (r *OvnReconReconciler) resolveMCP(ctx context.Context, ovnRecon *reconv1beta1.OvnRecon) mcpOutcome {
	notRegistered := func(mode, reason, eventType, message string, requeue time.Duration) mcpOutcome {
		return mcpOutcome{
			status: &reconv1beta1.MCPStatus{
				ObservedGeneration: ovnRecon.Generation,
				Mode:               mode,
				Reason:             reason,
				Message:            message,
			},
			reason:       reason,
			message:      message,
			eventType:    eventType,
			requeueAfter: requeue,
		}
	}
	// keep leaves the registration recorded in status in place, so the next
	// reconcile still knows there is something to remove.
	unregisterFailed := func(err error) mcpOutcome {
		message := fmt.Sprintf("Failed to remove the MCP gateway registration: %v", err)
		status := ovnRecon.Status.MCP.DeepCopy()
		status.ObservedGeneration = ovnRecon.Generation
		status.Reason = reasonMCPUnregisterFailed
		status.Message = message
		outcome := mcpOutcome{
			status:       status,
			registered:   status.Registered,
			reason:       reasonMCPUnregisterFailed,
			message:      message,
			eventType:    corev1.EventTypeWarning,
			requeueAfter: mcpGatewayRecheck,
		}
		if status.Gateway != nil {
			outcome.gatewayNamespaces = []string{status.Gateway.Namespace}
		}
		return outcome
	}

	if !mcpEnabledFor(ovnRecon) {
		removed, err := r.unregisterMCP(ctx, ovnRecon, nil)
		if err != nil {
			return unregisterFailed(err)
		}
		outcome := mcpOutcome{reason: reasonMCPDisabled, message: "MCP is disabled", eventType: corev1.EventTypeNormal}
		if removed {
			outcome.reason = reasonMCPUnregistered
			outcome.message = "MCP is disabled; the gateway registration was removed"
		}
		return outcome
	}

	mode := mcpGatewayModeFor(ovnRecon)
	var registrar GatewayRegistrar
	var unavailable string
	direct := mcpAuthModeFor(ovnRecon) == mcpAuthModeDirect
	if collectorFeatureEnabled(ovnRecon) && !direct && mode != mcpGatewayModeNone && mode != mcpGatewayModePraxis {
		for _, candidate := range r.gatewayRegistrars() {
			if mode != mcpGatewayModeAuto && candidate.Mode() != mode {
				continue
			}
			available, err := candidate.Available(ctx)
			if err != nil {
				unavailable = err.Error()
				continue
			}
			if available {
				registrar = candidate
				break
			}
		}
	}

	// Whatever is not the registrar in use has nothing left to own.
	if _, err := r.unregisterMCP(ctx, ovnRecon, registrar); err != nil {
		return unregisterFailed(err)
	}

	switch {
	case !collectorFeatureEnabled(ovnRecon):
		return notRegistered(mcpGatewayModeNone, reasonMCPCollectorDisabled, corev1.EventTypeWarning,
			"MCP is enabled but the collector, which serves it, is disabled (spec.collector.enabled)", 0)
	case direct:
		// A gateway would call the collector without a token the API server
		// knows, and be refused: the two modes do not mix.
		return notRegistered(mcpGatewayModeNone, reasonMCPDirectAccess, corev1.EventTypeNormal,
			"MCP is enabled with auth mode direct: the collector authenticates callers itself and the endpoint is not registered with a gateway", 0)
	case mode == mcpGatewayModeNone:
		return notRegistered(mcpGatewayModeNone, reasonMCPGatewayNone, corev1.EventTypeNormal,
			"MCP is enabled with gateway mode none: the endpoint is not registered with a gateway", 0)
	case mode == mcpGatewayModePraxis:
		return notRegistered(mcpGatewayModePraxis, reasonMCPGatewayUnsupported, corev1.EventTypeWarning,
			"Gateway mode praxis is not supported by this operator yet; the endpoint is not registered", 0)
	case registrar == nil && mode == mcpGatewayModeAuto:
		message := "No supported MCP gateway API is installed; the endpoint is not registered"
		if unavailable != "" {
			message += " (" + unavailable + ")"
		}
		return notRegistered(mcpGatewayModeNone, reasonMCPGatewayNotFound, corev1.EventTypeNormal, message, mcpGatewayRecheck)
	case registrar == nil:
		message := fmt.Sprintf("Gateway mode %s is set but its API is not installed", mode)
		if unavailable != "" {
			message += " (" + unavailable + ")"
		}
		return notRegistered(mode, reasonMCPRegistrationFailed, corev1.EventTypeWarning, message, mcpGatewayRecheck)
	}

	registration, err := registrar.Register(ctx, ovnRecon)
	if err != nil {
		outcome := notRegistered(registrar.Mode(), reasonMCPRegistrationFailed, corev1.EventTypeWarning,
			fmt.Sprintf("Failed to register with the %s MCP gateway: %v", registrar.Mode(), err), mcpGatewayRecheck)
		// Objects from an earlier success may still exist; keep their names
		// so turning MCP off still removes them.
		if hasMCPRegistrations(ovnRecon) && ovnRecon.Status.MCP.Mode == registrar.Mode() {
			outcome.status.Registrations = ovnRecon.Status.MCP.Registrations
		}
		return outcome
	}

	message := fmt.Sprintf("Registered with the %s MCP gateway %s/%s with tool prefix %s",
		registrar.Mode(), registration.Gateway.Namespace, registration.Gateway.Name, mcpPrefixFor(ovnRecon))
	switch {
	case registration.Endpoint != "" && registration.EndpointNote != "":
		message += fmt.Sprintf("; endpoint %s %s", registration.Endpoint, registration.EndpointNote)
	case registration.EndpointNote != "":
		message += "; the endpoint for clients could not be determined: " + registration.EndpointNote
	}
	gateway := registration.Gateway
	return mcpOutcome{
		status: &reconv1beta1.MCPStatus{
			ObservedGeneration: ovnRecon.Generation,
			Mode:               registrar.Mode(),
			Registered:         true,
			Reason:             reasonMCPRegistered,
			Message:            message,
			Registrations:      registration.Objects,
			Gateway:            &gateway,
			Endpoint:           registration.Endpoint,
		},
		registered:        true,
		reason:            reasonMCPRegistered,
		message:           message,
		eventType:         corev1.EventTypeNormal,
		gatewayNamespaces: registration.SourceNamespaces,
		// The Gateway, the MCPGatewayExtension and any Route in front are not
		// watched either, so a change to them (a Route created after the
		// registration, say) reaches status.mcp.endpoint by this requeue.
		requeueAfter: mcpGatewayRecheck,
	}
}

// publishMCP writes status.mcp and the MCPRegistered condition, and records
// one event when the outcome changed. A failing registration is retried every
// mcpGatewayRecheck; recording a Warning on each attempt would bury the CR in
// identical events, so the event follows the change, not the attempt.
func (r *OvnReconReconciler) publishMCP(ctx context.Context, ovnRecon *reconv1beta1.OvnRecon, eventPolicy operatorEventPolicy, outcome mcpOutcome) {
	previous := ovnRecon.Status.MCP
	changed := !reflect.DeepEqual(previous, outcome.status)
	previousReason := ""
	if previous != nil {
		previousReason = previous.Reason
	}
	if changed {
		ovnRecon.Status.MCP = outcome.status
		if err := r.Status().Update(ctx, ovnRecon); err != nil {
			log.FromContext(ctx).Error(err, "Failed to update status.mcp")
		}
	}

	status := metav1.ConditionFalse
	if outcome.registered {
		status = metav1.ConditionTrue
	}
	r.updateCondition(ctx, ovnRecon, mcpRegisteredCondition, status, outcome.reason, outcome.message)

	// MCPDisabled on a CR that never had MCP on is the resting state of every
	// install; it gets a condition but no event.
	if outcome.reason == reasonMCPDisabled {
		return
	}
	// A new reason is always worth an event; the same reason again is only
	// worth one when a failure changed its message.
	if changed && (previousReason != outcome.reason || outcome.eventType == corev1.EventTypeWarning) {
		r.recordEvent(ovnRecon, eventPolicy, outcome.eventType, outcome.reason, outcome.message)
	}
}
