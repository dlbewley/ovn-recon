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
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	reconv1beta1 "github.com/dlbewley/ovn-recon-operator/api/v1beta1"
)

// The Kuadrant MCP gateway (Red Hat Connectivity Link), on Istio, Envoy and
// Gateway API. Read from the upstream CRDs and registration guide on
// 2026-12-01 (github.com/Kuadrant/mcp-gateway, config/crd and
// docs/guides/register-mcp-servers.md):
//
//   - mcp.kuadrant.io/v1 MCPServerRegistration, namespaced. v1alpha1 is no
//     longer served. spec.targetRef names an HTTPRoute (group, kind, name,
//     optional namespace), spec.prefix is immutable and matches
//     ^[a-z0-9][a-z0-9_]*$, spec.path defaults to /mcp. The gateway supports
//     only a route with a single backendRef.
//   - mcp.kuadrant.io/v1 MCPGatewayExtension, namespaced, at most one per
//     namespace. spec.targetRef names the Gateway and the listener
//     (sectionName) clients use; spec.publicHost overrides that listener's
//     hostname. Its controller runs the broker and router in the extension's
//     own namespace.
//   - The backend HTTPRoute attaches to a second listener of the same
//     Gateway, named mcps in the guide, whose wildcard hostname (*.mcp.local)
//     the route's hostname must match. The name does not need to resolve.
//
// What the documentation does not say, and this file therefore does not
// assume: labels on the gateway's or the broker's pods, a status field
// holding the public URL, and whether the Gateway's allowedRoutes admit a
// route from another namespace.
var (
	kuadrantRegistrationGVK = schema.GroupVersionKind{Group: "mcp.kuadrant.io", Version: "v1", Kind: "MCPServerRegistration"}
	kuadrantExtensionGVK    = schema.GroupVersionKind{Group: "mcp.kuadrant.io", Version: "v1", Kind: "MCPGatewayExtension"}
	gatewayAPIHTTPRouteGVK  = schema.GroupVersionKind{Group: "gateway.networking.k8s.io", Version: "v1", Kind: "HTTPRoute"}
	gatewayAPIGatewayGVK    = schema.GroupVersionKind{Group: "gateway.networking.k8s.io", Version: "v1", Kind: "Gateway"}
)

const (
	// kuadrantBackendListener is the listener backend routes attach to in the
	// registration guide.
	kuadrantBackendListener = "mcps"
	// kuadrantBackendDomain is the guide's wildcard for that listener, used
	// when the listener declares no hostname.
	kuadrantBackendDomain = "mcp.local"
)

// KuadrantGateway is the gateway a registration attaches to, as discovered
// from an MCPGatewayExtension and its Gateway.
type KuadrantGateway struct {
	// Namespace and Name of the Gateway.
	Namespace string
	Name      string
	// SectionName is the listener the backend HTTPRoute attaches to.
	SectionName string
	// Hostname is the HTTPRoute hostname, under that listener's wildcard.
	Hostname string
	// ExtensionNamespace is where the broker and router run.
	ExtensionNamespace string
	// Endpoint is the public MCP URL, empty when it cannot be derived.
	Endpoint string
}

type kuadrantRegistrar struct {
	client client.Client
	scheme *runtime.Scheme
}

// NewKuadrantRegistrar returns the registrar for the Kuadrant MCP gateway.
func NewKuadrantRegistrar(c client.Client, scheme *runtime.Scheme) GatewayRegistrar {
	return &kuadrantRegistrar{client: c, scheme: scheme}
}

func (k *kuadrantRegistrar) Mode() string { return mcpGatewayModeKuadrant }

// Available asks the REST mapper, which asks API discovery, for every kind a
// registration touches. It needs no RBAC beyond discovery.
func (k *kuadrantRegistrar) Available(_ context.Context) (bool, error) {
	for _, gvk := range []schema.GroupVersionKind{kuadrantRegistrationGVK, kuadrantExtensionGVK, gatewayAPIHTTPRouteGVK, gatewayAPIGatewayGVK} {
		if _, err := k.client.RESTMapper().RESTMapping(gvk.GroupKind(), gvk.Version); err != nil {
			if meta.IsNoMatchError(err) {
				return false, nil
			}
			return false, err
		}
	}
	return true, nil
}

func (k *kuadrantRegistrar) Register(ctx context.Context, ovnRecon *reconv1beta1.OvnRecon) (*GatewayRegistration, error) {
	gateway, err := k.discoverGateway(ctx, ovnRecon)
	if err != nil {
		return nil, err
	}

	desiredRoute := DesiredMCPHTTPRoute(ovnRecon, gateway)
	route := newUnstructured(gatewayAPIHTTPRouteGVK, desiredRoute.GetNamespace(), desiredRoute.GetName())
	if _, err := controllerutil.CreateOrUpdate(ctx, k.client, route, func() error {
		ensureManagedLabels(route, desiredRoute.GetLabels())
		route.Object["spec"] = desiredRoute.Object["spec"]
		return setManagedOwner(ovnRecon, route, k.scheme)
	}); err != nil {
		return nil, fmt.Errorf("HTTPRoute %s/%s: %w", route.GetNamespace(), route.GetName(), err)
	}

	desiredRegistration := DesiredMCPServerRegistration(ovnRecon)
	registration := newUnstructured(kuadrantRegistrationGVK, desiredRegistration.GetNamespace(), desiredRegistration.GetName())
	// spec.prefix is immutable: a registration with another prefix has to be
	// replaced, not updated.
	existing := registration.DeepCopy()
	if err := k.client.Get(ctx, client.ObjectKeyFromObject(existing), existing); err == nil {
		current, _, _ := unstructured.NestedString(existing.Object, "spec", "prefix")
		if current != mcpPrefixFor(ovnRecon) {
			if err := k.client.Delete(ctx, existing); err != nil && !errors.IsNotFound(err) {
				return nil, fmt.Errorf("replace MCPServerRegistration %s/%s for a new prefix: %w",
					existing.GetNamespace(), existing.GetName(), err)
			}
		}
	} else if !errors.IsNotFound(err) {
		return nil, fmt.Errorf("MCPServerRegistration %s/%s: %w", registration.GetNamespace(), registration.GetName(), err)
	}
	if _, err := controllerutil.CreateOrUpdate(ctx, k.client, registration, func() error {
		ensureManagedLabels(registration, desiredRegistration.GetLabels())
		// Merge rather than replace: the API server fills in defaults
		// (state, category, ...) that are not this operator's to clear.
		spec, _, _ := unstructured.NestedMap(registration.Object, "spec")
		if spec == nil {
			spec = map[string]interface{}{}
		}
		for key, value := range desiredRegistration.Object["spec"].(map[string]interface{}) {
			spec[key] = value
		}
		registration.Object["spec"] = spec
		return setManagedOwner(ovnRecon, registration, k.scheme)
	}); err != nil {
		return nil, fmt.Errorf("MCPServerRegistration %s/%s: %w", registration.GetNamespace(), registration.GetName(), err)
	}

	return &GatewayRegistration{
		Objects: []reconv1beta1.MCPRegistrationObject{
			registrationObjectFor(route),
			registrationObjectFor(registration),
		},
		Gateway: reconv1beta1.MCPGatewayRef{
			Namespace:   gateway.Namespace,
			Name:        gateway.Name,
			SectionName: gateway.SectionName,
		},
		Endpoint:         gateway.Endpoint,
		SourceNamespaces: sortedUnique([]string{gateway.Namespace, gateway.ExtensionNamespace}),
	}, nil
}

func (k *kuadrantRegistrar) Unregister(ctx context.Context, ovnRecon *reconv1beta1.OvnRecon) error {
	namespace := targetNamespace(ovnRecon)
	name := mcpRegistrationName(ovnRecon)
	// The registration goes first so the gateway stops routing before the
	// route it points at disappears.
	for _, gvk := range []schema.GroupVersionKind{kuadrantRegistrationGVK, gatewayAPIHTTPRouteGVK} {
		obj := newUnstructured(gvk, namespace, name)
		if err := k.client.Delete(ctx, obj); err != nil && !errors.IsNotFound(err) && !meta.IsNoMatchError(err) {
			return fmt.Errorf("delete %s %s/%s: %w", gvk.Kind, namespace, name, err)
		}
	}
	return nil
}

// discoverGateway finds the gateway to register with. The OvnRecon names
// none, so it is the cluster's MCPGatewayExtension: the Ready one when there
// are several, and the first by namespace and name when that still leaves a
// choice.
func (k *kuadrantRegistrar) discoverGateway(ctx context.Context, ovnRecon *reconv1beta1.OvnRecon) (KuadrantGateway, error) {
	extensions := &unstructured.UnstructuredList{}
	extensions.SetGroupVersionKind(kuadrantExtensionGVK.GroupVersion().WithKind(kuadrantExtensionGVK.Kind + "List"))
	if err := k.client.List(ctx, extensions); err != nil {
		return KuadrantGateway{}, fmt.Errorf("list MCPGatewayExtensions: %w", err)
	}
	if len(extensions.Items) == 0 {
		return KuadrantGateway{}, fmt.Errorf("no MCPGatewayExtension exists, so there is no MCP gateway to register with")
	}
	items := extensions.Items
	sort.SliceStable(items, func(i, j int) bool {
		ri, rj := unstructuredConditionTrue(&items[i], "Ready"), unstructuredConditionTrue(&items[j], "Ready")
		if ri != rj {
			return ri
		}
		if items[i].GetNamespace() != items[j].GetNamespace() {
			return items[i].GetNamespace() < items[j].GetNamespace()
		}
		return items[i].GetName() < items[j].GetName()
	})
	extension := &items[0]

	gatewayName, _, _ := unstructured.NestedString(extension.Object, "spec", "targetRef", "name")
	if gatewayName == "" {
		return KuadrantGateway{}, fmt.Errorf("MCPGatewayExtension %s/%s names no Gateway in spec.targetRef",
			extension.GetNamespace(), extension.GetName())
	}
	gatewayNamespace, _, _ := unstructured.NestedString(extension.Object, "spec", "targetRef", "namespace")
	if gatewayNamespace == "" {
		gatewayNamespace = extension.GetNamespace()
	}
	publicSection, _, _ := unstructured.NestedString(extension.Object, "spec", "targetRef", "sectionName")
	publicHost, _, _ := unstructured.NestedString(extension.Object, "spec", "publicHost")

	gateway := newUnstructured(gatewayAPIGatewayGVK, gatewayNamespace, gatewayName)
	if err := k.client.Get(ctx, client.ObjectKeyFromObject(gateway), gateway); err != nil {
		return KuadrantGateway{}, fmt.Errorf("Gateway %s/%s named by MCPGatewayExtension %s/%s: %w",
			gatewayNamespace, gatewayName, extension.GetNamespace(), extension.GetName(), err)
	}
	listeners, _, _ := unstructured.NestedSlice(gateway.Object, "spec", "listeners")

	backend := kuadrantBackendListenerOf(listeners, publicSection)
	if backend == nil {
		return KuadrantGateway{}, fmt.Errorf(
			"Gateway %s/%s has no listener for MCP backend routes: expected one named %q or one with a wildcard hostname",
			gatewayNamespace, gatewayName, kuadrantBackendListener)
	}
	backendName, _ := backend["name"].(string)
	domain := kuadrantBackendDomain
	if hostname, _ := backend["hostname"].(string); strings.HasPrefix(hostname, "*.") {
		domain = strings.TrimPrefix(hostname, "*.")
	}

	return KuadrantGateway{
		Namespace:          gatewayNamespace,
		Name:               gatewayName,
		SectionName:        backendName,
		Hostname:           ovnRecon.Name + "." + domain,
		ExtensionNamespace: extension.GetNamespace(),
		Endpoint:           kuadrantPublicEndpoint(listeners, publicSection, publicHost),
	}, nil
}

// kuadrantBackendListenerOf picks the listener backend routes attach to: the
// one named mcps, else the first wildcard listener that is not the public one.
func kuadrantBackendListenerOf(listeners []interface{}, publicSection string) map[string]interface{} {
	var wildcard map[string]interface{}
	for _, item := range listeners {
		listener, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		name, _ := listener["name"].(string)
		if name == kuadrantBackendListener {
			return listener
		}
		hostname, _ := listener["hostname"].(string)
		if wildcard == nil && name != publicSection && strings.HasPrefix(hostname, "*.") {
			wildcard = listener
		}
	}
	return wildcard
}

// kuadrantPublicEndpoint derives the URL clients use from the public listener:
// its protocol and port, and spec.publicHost or else its hostname. The
// MCPGatewayExtension publishes no URL in status, so this is a derivation, and
// it is empty rather than wrong when the listener has no usable hostname.
func kuadrantPublicEndpoint(listeners []interface{}, publicSection, publicHost string) string {
	for _, item := range listeners {
		listener, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		if name, _ := listener["name"].(string); name != publicSection {
			continue
		}
		host := strings.TrimSpace(publicHost)
		if host == "" {
			host, _ = listener["hostname"].(string)
		}
		if host == "" || strings.Contains(host, "*") {
			return ""
		}
		scheme := "http"
		if protocol, _ := listener["protocol"].(string); protocol == "HTTPS" || protocol == "TLS" {
			scheme = "https"
		}
		port, _, _ := unstructured.NestedInt64(listener, "port")
		schemeDefault := (scheme == "http" && port == 80) || (scheme == "https" && port == 443)
		if !strings.Contains(host, ":") && port != 0 && !schemeDefault {
			host = fmt.Sprintf("%s:%d", host, port)
		}
		return scheme + "://" + host + collectorMCPPath
	}
	return ""
}

// DesiredMCPHTTPRoute renders the route the gateway reaches the collector by.
func DesiredMCPHTTPRoute(ovnRecon *reconv1beta1.OvnRecon, gateway KuadrantGateway) *unstructured.Unstructured {
	route := newUnstructured(gatewayAPIHTTPRouteGVK, targetNamespace(ovnRecon), mcpRegistrationName(ovnRecon))
	route.SetLabels(mcpRegistrationLabels(ovnRecon))
	route.Object["spec"] = map[string]interface{}{
		"parentRefs": []interface{}{map[string]interface{}{
			"group":       gatewayAPIGatewayGVK.Group,
			"kind":        gatewayAPIGatewayGVK.Kind,
			"name":        gateway.Name,
			"namespace":   gateway.Namespace,
			"sectionName": gateway.SectionName,
		}},
		"hostnames": []interface{}{gateway.Hostname},
		"rules": []interface{}{map[string]interface{}{
			"matches": []interface{}{map[string]interface{}{
				"path": map[string]interface{}{"type": "PathPrefix", "value": collectorMCPPath},
			}},
			"backendRefs": []interface{}{map[string]interface{}{
				"name": collectorName(ovnRecon),
				"port": int64(collectorPort),
			}},
		}},
	}
	return route
}

// DesiredMCPServerRegistration renders the registration that points the
// gateway at the route.
func DesiredMCPServerRegistration(ovnRecon *reconv1beta1.OvnRecon) *unstructured.Unstructured {
	registration := newUnstructured(kuadrantRegistrationGVK, targetNamespace(ovnRecon), mcpRegistrationName(ovnRecon))
	registration.SetLabels(mcpRegistrationLabels(ovnRecon))
	registration.Object["spec"] = map[string]interface{}{
		"prefix": mcpPrefixFor(ovnRecon),
		"path":   collectorMCPPath,
		"targetRef": map[string]interface{}{
			"group":     gatewayAPIHTTPRouteGVK.Group,
			"kind":      gatewayAPIHTTPRouteGVK.Kind,
			"name":      mcpRegistrationName(ovnRecon),
			"namespace": targetNamespace(ovnRecon),
		},
	}
	return registration
}

func mcpRegistrationLabels(ovnRecon *reconv1beta1.OvnRecon) map[string]string {
	labels := labelsForOvnRecon(ovnRecon.Name)
	labels[componentLabelKey] = "mcp"
	return labels
}

func newUnstructured(gvk schema.GroupVersionKind, namespace, name string) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(gvk)
	obj.SetNamespace(namespace)
	obj.SetName(name)
	return obj
}

func registrationObjectFor(obj *unstructured.Unstructured) reconv1beta1.MCPRegistrationObject {
	return reconv1beta1.MCPRegistrationObject{
		APIVersion: obj.GetAPIVersion(),
		Kind:       obj.GetKind(),
		Namespace:  obj.GetNamespace(),
		Name:       obj.GetName(),
	}
}

func unstructuredConditionTrue(obj *unstructured.Unstructured, conditionType string) bool {
	conditions, _, _ := unstructured.NestedSlice(obj.Object, "status", "conditions")
	for _, item := range conditions {
		condition, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		if condition["type"] == conditionType {
			return condition["status"] == "True"
		}
	}
	return false
}
