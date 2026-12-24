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
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	reconv1beta1 "github.com/dlbewley/ovn-recon-operator/api/v1beta1"
)

func mcpCR() *reconv1beta1.OvnRecon {
	return &reconv1beta1.OvnRecon{ObjectMeta: metav1.ObjectMeta{Name: "ovn-recon"}}
}

func TestMCPDefaultsAreOffAutoAndOvnreconPrefix(t *testing.T) {
	cr := mcpCR()
	want := reconv1beta1.EffectiveMCP{Enabled: false, GatewayMode: "auto", Prefix: "ovnrecon_", AuthMode: "gateway"}
	if got := effectiveMCPFor(cr); got != want {
		t.Fatalf("bare CR resolved to %+v, want %+v", got, want)
	}

	cr.Spec.MCP = reconv1beta1.MCPSpec{
		Enabled: boolPtr(true),
		Gateway: reconv1beta1.MCPGatewaySpec{Mode: "Kuadrant", Prefix: "net_"},
	}
	want = reconv1beta1.EffectiveMCP{Enabled: true, GatewayMode: "kuadrant", Prefix: "net_", AuthMode: "gateway"}
	if got := effectiveMCPFor(cr); got != want {
		t.Fatalf("explicit spec resolved to %+v, want %+v", got, want)
	}
}

func TestCollectorDeploymentCarriesTheMCPSwitch(t *testing.T) {
	value := func(cr *reconv1beta1.OvnRecon) string {
		for _, env := range DesiredCollectorDeployment(cr, nil).Spec.Template.Spec.Containers[0].Env {
			if env.Name == collectorMCPEnabledEnv {
				return env.Value
			}
		}
		return "<unset>"
	}
	cr := mcpCR()
	if got := value(cr); got != "false" {
		t.Fatalf("%s = %q on a bare CR, want false", collectorMCPEnabledEnv, got)
	}
	cr.Spec.MCP.Enabled = boolPtr(true)
	if got := value(cr); got != "true" {
		t.Fatalf("%s = %q with mcp enabled, want true", collectorMCPEnabledEnv, got)
	}
}

// The policy must select exactly the pods the collector Deployment makes and
// admit exactly the pods the plugin Deployment makes; a label drifting on
// either side would silently cut the plugin off from the collector.
func TestCollectorNetworkPolicyAdmitsOnlyThePluginByDefault(t *testing.T) {
	cr := mcpCR()
	policy := DesiredCollectorNetworkPolicy(cr, nil)

	if policy.Namespace != "ovn-recon" || policy.Name != "ovn-recon-collector" {
		t.Fatalf("unexpected policy identity %s/%s", policy.Namespace, policy.Name)
	}
	collectorPodLabels := DesiredCollectorDeployment(cr, nil).Spec.Template.Labels
	for key, value := range policy.Spec.PodSelector.MatchLabels {
		if collectorPodLabels[key] != value {
			t.Errorf("policy selects %s=%s but collector pods carry %q", key, value, collectorPodLabels[key])
		}
	}
	if len(policy.Spec.Ingress) != 1 || len(policy.Spec.Ingress[0].From) != 1 {
		t.Fatalf("expected one rule with one source, got %+v", policy.Spec.Ingress)
	}
	source := policy.Spec.Ingress[0].From[0]
	if source.NamespaceSelector != nil || source.PodSelector == nil {
		t.Fatalf("the plugin must be admitted by pod label in the same namespace, got %+v", source)
	}
	pluginPodLabels := DesiredDeployment(cr).Spec.Template.Labels
	for key, value := range source.PodSelector.MatchLabels {
		if pluginPodLabels[key] != value {
			t.Errorf("policy admits %s=%s but plugin pods carry %q", key, value, pluginPodLabels[key])
		}
	}
	ports := policy.Spec.Ingress[0].Ports
	if len(ports) != 1 || ports[0].Port.IntVal != 8090 || *ports[0].Protocol != corev1.ProtocolTCP {
		t.Fatalf("expected TCP 8090 only, got %+v", ports)
	}
}

func TestCollectorNetworkPolicyAdmitsGatewayNamespaces(t *testing.T) {
	policy := DesiredCollectorNetworkPolicy(mcpCR(), []string{"mcp-system", "gateway-system", "mcp-system", ""})
	gateways := policy.Spec.Ingress[0].From[1:]
	namespaces := make([]string, 0, len(gateways))
	for _, source := range gateways {
		if source.PodSelector != nil {
			t.Fatalf("a gateway is admitted by namespace only, got %+v", source)
		}
		namespaces = append(namespaces, source.NamespaceSelector.MatchLabels[corev1.LabelMetadataName])
	}
	if want := []string{"gateway-system", "mcp-system"}; !reflect.DeepEqual(namespaces, want) {
		t.Fatalf("gateway namespaces = %v, want %v", namespaces, want)
	}
}

func listener(name, protocol, hostname string, port int64) interface{} {
	l := map[string]interface{}{"name": name, "protocol": protocol, "port": port}
	if hostname != "" {
		l["hostname"] = hostname
	}
	return l
}

func TestKuadrantBackendListener(t *testing.T) {
	named := []interface{}{
		listener("mcp", "HTTP", "mcp.example.test", 8080),
		listener("other", "HTTP", "*.apps.example.test", 8080),
		listener("mcps", "HTTP", "*.mcp.local", 8080),
	}
	if got := kuadrantBackendListenerOf(named, "mcp"); got == nil || got["name"] != "mcps" {
		t.Fatalf("expected the listener named mcps, got %v", got)
	}
	wildcard := []interface{}{
		listener("mcp", "HTTP", "*.example.test", 8080),
		listener("backends", "HTTP", "*.internal.test", 8080),
	}
	if got := kuadrantBackendListenerOf(wildcard, "mcp"); got == nil || got["name"] != "backends" {
		t.Fatalf("expected the wildcard listener that is not the public one, got %v", got)
	}
	if got := kuadrantBackendListenerOf([]interface{}{listener("mcp", "HTTP", "mcp.example.test", 80)}, "mcp"); got != nil {
		t.Fatalf("expected no backend listener, got %v", got)
	}
}

// routeFor is an OpenShift Route as the endpoint derivation reads it.
func routeFor(namespace, name, host string, mutate ...func(*unstructured.Unstructured)) *unstructured.Unstructured {
	route := newUnstructured(openshiftRouteGVK, namespace, name)
	route.Object["spec"] = map[string]interface{}{"host": host}
	for _, fn := range mutate {
		fn(route)
	}
	return route
}

func withEdgeTLS(route *unstructured.Unstructured) {
	_ = unstructured.SetNestedMap(route.Object, map[string]interface{}{
		"termination": "edge", "insecureEdgeTerminationPolicy": "Redirect",
	}, "spec", "tls")
}

func withRoutePath(path string) func(*unstructured.Unstructured) {
	return func(route *unstructured.Unstructured) {
		_ = unstructured.SetNestedField(route.Object, path, "spec", "path")
	}
}

func withAdmitted(status string) func(*unstructured.Unstructured) {
	return func(route *unstructured.Unstructured) {
		route.Object["status"] = map[string]interface{}{"ingress": []interface{}{map[string]interface{}{
			"conditions": []interface{}{map[string]interface{}{"type": "Admitted", "status": status}},
		}}}
	}
}

// endpointRegistrar is a registrar over a fake client. routeAPI says whether
// the cluster serves route.openshift.io; listErr, when set, is what listing
// Routes answers.
func endpointRegistrar(t *testing.T, routeAPI bool, listErr error, routes ...*unstructured.Unstructured) *kuadrantRegistrar {
	t.Helper()
	scheme := runtime.NewScheme()
	mapper := meta.NewDefaultRESTMapper(nil)
	builder := fake.NewClientBuilder().WithScheme(scheme)
	if routeAPI {
		scheme.AddKnownTypeWithName(openshiftRouteGVK, &unstructured.Unstructured{})
		scheme.AddKnownTypeWithName(openshiftRouteGVK.GroupVersion().WithKind("RouteList"), &unstructured.UnstructuredList{})
		mapper.Add(openshiftRouteGVK, meta.RESTScopeNamespace)
		for _, route := range routes {
			builder = builder.WithObjects(route)
		}
	}
	builder = builder.WithRESTMapper(mapper).WithInterceptorFuncs(interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if !routeAPI {
				t.Errorf("Routes were listed on a cluster that does not serve them")
			}
			if listErr != nil {
				return listErr
			}
			return c.List(ctx, list, opts...)
		},
	})
	return &kuadrantRegistrar{client: builder.Build(), scheme: scheme}
}

// The address a client outside the cluster uses (ovn-recon-khy.13). The
// listener every case but the last two shares is the one from the cluster the
// bug was seen on: plain HTTP on 8080, which only a Route makes reachable.
func TestKuadrantPublicEndpoint(t *testing.T) {
	const ns = "gateway-system"
	plain := []interface{}{listener("mcp", "HTTP", "mcp.example.test", 8080)}
	forbidden := apierrors.NewForbidden(schema.GroupResource{Group: "route.openshift.io", Resource: "routes"}, "", fmt.Errorf("denied"))

	cases := []struct {
		name       string
		listeners  []interface{}
		publicHost string
		routeAPI   bool
		listErr    error
		routes     []*unstructured.Unstructured
		want       string
		note       string
	}{
		{name: "edge TLS Route in front", listeners: plain, routeAPI: true,
			routes: []*unstructured.Unstructured{routeFor(ns, "mcp", "mcp.example.test", withEdgeTLS)},
			want:   "https://mcp.example.test/mcp", note: "from Route gateway-system/mcp"},
		{name: "Route without TLS", listeners: plain, routeAPI: true,
			routes: []*unstructured.Unstructured{routeFor(ns, "mcp", "mcp.example.test")},
			want:   "http://mcp.example.test/mcp", note: "from Route gateway-system/mcp"},
		{name: "Route host differs only in case", listeners: plain, routeAPI: true,
			routes: []*unstructured.Unstructured{routeFor(ns, "mcp", "MCP.example.test", withEdgeTLS)},
			want:   "https://mcp.example.test/mcp", note: "from Route"},
		{name: "publicHost set, with its Route", listeners: plain, publicHost: "agents.example.test", routeAPI: true,
			routes: []*unstructured.Unstructured{
				routeFor(ns, "listener-host", "mcp.example.test"),
				routeFor(ns, "agents", "agents.example.test", withEdgeTLS),
			},
			want: "https://agents.example.test/mcp", note: "spec.publicHost"},
		{name: "publicHost set, no Route", listeners: plain, publicHost: "agents.example.test", routeAPI: true,
			want: "http://agents.example.test:8080/mcp", note: "no Route in namespace gateway-system has that host"},
		{name: "publicHost with a port is taken as written", listeners: plain, publicHost: "agents.example.test:8001", routeAPI: true,
			routes: []*unstructured.Unstructured{routeFor(ns, "agents", "agents.example.test", withEdgeTLS)},
			want:   "http://agents.example.test:8001/mcp", note: "which names its port"},
		{name: "publicHost with a scheme and path keeps only the host", listeners: plain, publicHost: " https://agents.example.test/mcp ", routeAPI: true,
			routes: []*unstructured.Unstructured{routeFor(ns, "agents", "agents.example.test", withEdgeTLS)},
			want:   "https://agents.example.test/mcp", note: "from Route gateway-system/agents"},
		{name: "no Route", listeners: plain, routeAPI: true,
			want: "http://mcp.example.test:8080/mcp", note: "no Route in namespace gateway-system has that host"},
		{name: "Route in another namespace", listeners: plain, routeAPI: true,
			routes: []*unstructured.Unstructured{routeFor("elsewhere", "mcp", "mcp.example.test", withEdgeTLS)},
			want:   "http://mcp.example.test:8080/mcp", note: "no Route"},
		{name: "Route for another path", listeners: plain, routeAPI: true,
			routes: []*unstructured.Unstructured{routeFor(ns, "docs", "mcp.example.test", withEdgeTLS, withRoutePath("/docs"))},
			want:   "http://mcp.example.test:8080/mcp", note: "no Route"},
		{name: "Route a router refused", listeners: plain, routeAPI: true,
			routes: []*unstructured.Unstructured{routeFor(ns, "mcp", "mcp.example.test", withEdgeTLS, withAdmitted("False"))},
			want:   "http://mcp.example.test:8080/mcp", note: "no Route"},
		{name: "the Route for /mcp beats the one for the whole host", listeners: plain, routeAPI: true,
			routes: []*unstructured.Unstructured{
				routeFor(ns, "a-whole-host", "mcp.example.test"),
				routeFor(ns, "mcp-path", "mcp.example.test", withEdgeTLS, withRoutePath("/mcp"), withAdmitted("True")),
			},
			want: "https://mcp.example.test/mcp", note: "from Route gateway-system/mcp-path"},
		{name: "Route API absent", listeners: plain, routeAPI: false,
			want: "http://mcp.example.test:8080/mcp", note: "that listener's protocol and port"},
		{name: "Routes forbidden", listeners: plain, routeAPI: true, listErr: forbidden,
			want: "", note: "could not be read (Forbidden)"},
		{name: "https listener, Route API absent", listeners: []interface{}{listener("mcp", "HTTPS", "mcp.example.test", 443)},
			want: "https://mcp.example.test/mcp", note: "that listener's protocol and port"},
		{name: "wildcard only", listeners: []interface{}{listener("mcp", "HTTPS", "*.example.test", 443)}, routeAPI: true,
			want: "", note: "no specific hostname"},
		{name: "publicHost over a wildcard", listeners: []interface{}{listener("mcp", "HTTPS", "*.example.test", 443)}, publicHost: "agents.example.test",
			want: "https://agents.example.test/mcp", note: "spec.publicHost"},
		{name: "no hostname", listeners: []interface{}{listener("mcp", "HTTP", "", 80)}, routeAPI: true,
			want: "", note: "no specific hostname"},
		{name: "listener missing", listeners: []interface{}{listener("mcps", "HTTP", "*.mcp.local", 80)}, routeAPI: true,
			want: "", note: `no listener named "mcp"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			registrar := endpointRegistrar(t, tc.routeAPI, tc.listErr, tc.routes...)
			got, note := registrar.publicEndpoint(context.Background(), ns, tc.listeners, "mcp", tc.publicHost)
			if got != tc.want {
				t.Errorf("endpoint = %q, want %q (note: %s)", got, tc.want, note)
			}
			if !strings.Contains(note, tc.note) {
				t.Errorf("note = %q, want it to contain %q", note, tc.note)
			}
		})
	}
}

func TestDesiredKuadrantObjects(t *testing.T) {
	cr := mcpCR()
	gateway := KuadrantGateway{Namespace: "gateway-system", Name: "mcp-gateway", SectionName: "mcps", Hostname: "ovn-recon.mcp.local"}

	route := DesiredMCPHTTPRoute(cr, gateway)
	if route.GetAPIVersion() != "gateway.networking.k8s.io/v1" || route.GetKind() != "HTTPRoute" ||
		route.GetNamespace() != "ovn-recon" || route.GetName() != "ovn-recon-mcp" {
		t.Fatalf("unexpected route identity: %s %s %s/%s", route.GetAPIVersion(), route.GetKind(), route.GetNamespace(), route.GetName())
	}
	parents, _, _ := unstructured.NestedSlice(route.Object, "spec", "parentRefs")
	parent := parents[0].(map[string]interface{})
	if parent["name"] != "mcp-gateway" || parent["namespace"] != "gateway-system" || parent["sectionName"] != "mcps" {
		t.Fatalf("unexpected parentRef %v", parent)
	}
	rules, _, _ := unstructured.NestedSlice(route.Object, "spec", "rules")
	backends := rules[0].(map[string]interface{})["backendRefs"].([]interface{})
	if len(backends) != 1 {
		t.Fatalf("the gateway supports a single backendRef, got %d", len(backends))
	}
	service := DesiredCollectorService(cr)
	backend := backends[0].(map[string]interface{})
	if backend["name"] != service.Name || backend["port"] != int64(service.Spec.Ports[0].Port) {
		t.Fatalf("backendRef %v does not point at the collector Service %s:%d", backend, service.Name, service.Spec.Ports[0].Port)
	}

	registration := DesiredMCPServerRegistration(cr)
	if registration.GetAPIVersion() != "mcp.kuadrant.io/v1" || registration.GetKind() != "MCPServerRegistration" {
		t.Fatalf("unexpected registration type %s %s", registration.GetAPIVersion(), registration.GetKind())
	}
	spec := registration.Object["spec"].(map[string]interface{})
	target := spec["targetRef"].(map[string]interface{})
	if spec["prefix"] != "ovnrecon_" || spec["path"] != "/mcp" ||
		target["name"] != route.GetName() || target["namespace"] != route.GetNamespace() || target["kind"] != "HTTPRoute" {
		t.Fatalf("unexpected registration spec %v", spec)
	}
}

// Direct-access mode (ovn-recon-khy.6) is opt-in: a bare CR, and one with MCP
// on, both leave the collector trusting its gateway.
func TestMCPAuthModeDefaultsToGateway(t *testing.T) {
	cr := mcpCR()
	if got := effectiveMCPFor(cr).AuthMode; got != "gateway" {
		t.Fatalf("bare CR auth mode = %q, want gateway", got)
	}
	cr.Spec.MCP.Enabled = boolPtr(true)
	if mcpDirectAccess(cr) {
		t.Fatal("MCP enabled alone turned direct access on")
	}
	cr.Spec.MCP.Auth.Mode = "Direct"
	if got := effectiveMCPFor(cr).AuthMode; got != "direct" || !mcpDirectAccess(cr) {
		t.Fatalf("auth mode = %q, direct access = %v, want direct and true", got, mcpDirectAccess(cr))
	}
	// Direct access is a property of a served endpoint: no MCP, or no
	// collector, and nothing is opened or granted for it.
	cr.Spec.MCP.Enabled = boolPtr(false)
	if mcpDirectAccess(cr) {
		t.Fatal("auth mode direct with MCP off counts as direct access")
	}
	cr.Spec.MCP.Enabled = boolPtr(true)
	cr.Spec.Collector.Enabled = boolPtr(false)
	if mcpDirectAccess(cr) {
		t.Fatal("auth mode direct with the collector off counts as direct access")
	}
}

func TestCollectorDeploymentCarriesTheMCPAuthConfiguration(t *testing.T) {
	env := func(cr *reconv1beta1.OvnRecon) map[string]string {
		out := map[string]string{}
		for _, variable := range DesiredCollectorDeployment(cr, nil).Spec.Template.Spec.Containers[0].Env {
			if len(variable.Name) > len("COLLECTOR_MCP_") && variable.Name[:len("COLLECTOR_MCP_")] == "COLLECTOR_MCP_" {
				out[variable.Name] = variable.Value
			}
		}
		return out
	}

	cr := mcpCR()
	// Settings for a mode that is not in force are not passed on.
	cr.Spec.MCP.Auth.Audiences = []string{"ovn-recon-mcp"}
	want := map[string]string{collectorMCPEnabledEnv: "false", collectorMCPAuthModeEnv: "gateway"}
	if got := env(cr); !reflect.DeepEqual(got, want) {
		t.Fatalf("gateway mode env = %v, want %v", got, want)
	}

	cr.Spec.MCP = reconv1beta1.MCPSpec{
		Enabled: boolPtr(true),
		Auth: reconv1beta1.MCPAuthSpec{
			Mode:                 "direct",
			Audiences:            []string{"ovn-recon-mcp"},
			ResourceURL:          "https://mcp.example.test/mcp",
			AuthorizationServers: []string{"https://idp.example.test/b", "https://idp.example.test/a"},
		},
	}
	want = map[string]string{
		collectorMCPEnabledEnv:              "true",
		collectorMCPAuthModeEnv:             "direct",
		collectorMCPAuthAudiencesEnv:        "ovn-recon-mcp",
		collectorMCPResourceURLEnv:          "https://mcp.example.test/mcp",
		collectorMCPAuthorizationServersEnv: "https://idp.example.test/a,https://idp.example.test/b",
	}
	if got := env(cr); !reflect.DeepEqual(got, want) {
		t.Fatalf("direct mode env = %v, want %v", got, want)
	}
}

// The REST check (ovn-recon-49x) is not an option: every CR, the bare one
// included, renders a collector that reviews its callers.
func TestCollectorDeploymentAlwaysChecksRESTCallers(t *testing.T) {
	direct := mcpCR()
	direct.Spec.MCP = reconv1beta1.MCPSpec{Enabled: boolPtr(true), Auth: reconv1beta1.MCPAuthSpec{Mode: "direct"}}
	for name, cr := range map[string]*reconv1beta1.OvnRecon{"bare": mcpCR(), "direct MCP": direct} {
		env := DesiredCollectorDeployment(cr, nil).Spec.Template.Spec.Containers[0].Env
		if got, ok := envValue(env, "COLLECTOR_REST_AUTH_MODE"); !ok || got != "token" {
			t.Errorf("%s CR: COLLECTOR_REST_AUTH_MODE = %q, want token", name, got)
		}
	}
}

// Direct mode lets callers in from outside the cluster through the ingress
// routers and from nowhere else; every other mode leaves the policy as it was.
func TestCollectorNetworkPolicyAdmitsTheRoutersOnlyInDirectMode(t *testing.T) {
	routerPeers := func(cr *reconv1beta1.OvnRecon) int {
		policy := DesiredCollectorNetworkPolicy(cr, nil)
		if len(policy.Spec.Ingress) != 1 {
			t.Fatalf("policy has %d ingress rules, want 1", len(policy.Spec.Ingress))
		}
		count := 0
		for _, peer := range policy.Spec.Ingress[0].From {
			if peer.NamespaceSelector == nil {
				continue
			}
			if len(peer.NamespaceSelector.MatchLabels) == 0 && len(peer.NamespaceSelector.MatchExpressions) == 0 {
				t.Fatal("the policy admits every namespace")
			}
			if _, ok := peer.NamespaceSelector.MatchLabels[ingressPolicyGroupLabel]; ok {
				count++
			}
		}
		return count
	}

	cr := mcpCR()
	cr.Spec.MCP.Enabled = boolPtr(true)
	if got := routerPeers(cr); got != 0 {
		t.Fatalf("gateway mode admits the ingress routers (%d peers)", got)
	}
	cr.Spec.MCP.Auth.Mode = "direct"
	if got := routerPeers(cr); got != 1 {
		t.Fatalf("direct mode admits %d router peers, want 1", got)
	}
	if got := len(DesiredCollectorNetworkPolicy(cr, nil).Spec.Ingress[0].From); got != 2 {
		t.Fatalf("direct mode admits %d sources, want the plugin and the routers", got)
	}
	cr.Spec.MCP.Enabled = boolPtr(false)
	if got := routerPeers(cr); got != 0 {
		t.Fatalf("auth mode direct with MCP off admits the ingress routers (%d peers)", got)
	}
}
