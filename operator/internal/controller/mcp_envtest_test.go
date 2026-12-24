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
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	reconv1beta1 "github.com/dlbewley/ovn-recon-operator/api/v1beta1"
)

// The MCP half of the operator (ovn-recon-khy.2), against a real API server.
//
// The container is Ordered because the gateway CRDs are installed part way
// through and envtest cannot cleanly take them out again: the specs before
// that point are the "no gateway API" cases. The CRDs under
// testdata/gateway-crds are stand-ins with open schemas, so this proves the
// operator finds the API and writes the objects it means to, not that a real
// Kuadrant gateway accepts them.
var _ = Describe("MCP gateway registration", Ordered, func() {
	ctx := context.Background()
	const (
		targetNamespace  = "ovn-recon-mcp-test"
		gatewayNamespace = "mcp-test-gateway-system"
		brokerNamespace  = "mcp-test-mcp-system"
		crName           = "mcp-sample"
	)
	var recorder *record.FakeRecorder
	key := client.ObjectKey{Name: crName}

	BeforeAll(func() {
		for _, name := range []string{targetNamespace, gatewayNamespace, brokerNamespace} {
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}
			Expect(client.IgnoreAlreadyExists(k8sClient.Create(ctx, ns))).To(Succeed())
		}
		removeAllOvnRecons(ctx)
		cr := &reconv1beta1.OvnRecon{
			ObjectMeta: metav1.ObjectMeta{Name: crName},
			Spec:       reconv1beta1.OvnReconSpec{TargetNamespace: targetNamespace},
		}
		Expect(k8sClient.Create(ctx, cr)).To(Succeed())
		recorder = record.NewFakeRecorder(200)
	})
	AfterAll(func() { removeAllOvnRecons(ctx) })

	// reconcileNow runs one reconcile and returns the CR as stored after it.
	// envtest serves no ConsolePlugin API, so Reconcile errors at that step;
	// MCP, the NetworkPolicy and status.effective are all settled before it.
	reconcileNow := func() *reconv1beta1.OvnRecon {
		reconciler := &OvnReconReconciler{Client: k8sClient, Scheme: k8sClient.Scheme(), Recorder: recorder}
		_, _ = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		cr := &reconv1beta1.OvnRecon{}
		Expect(k8sClient.Get(ctx, key, cr)).To(Succeed())
		return cr
	}
	setMCP := func(mcp reconv1beta1.MCPSpec) *reconv1beta1.OvnRecon {
		cr := &reconv1beta1.OvnRecon{}
		Expect(k8sClient.Get(ctx, key, cr)).To(Succeed())
		cr.Spec.MCP = mcp
		Expect(k8sClient.Update(ctx, cr)).To(Succeed())
		return reconcileNow()
	}
	policySources := func() []networkingv1.NetworkPolicyPeer {
		policy := &networkingv1.NetworkPolicy{}
		Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: targetNamespace, Name: crName + "-collector"}, policy)).To(Succeed())
		Expect(policy.Spec.Ingress).To(HaveLen(1))
		return policy.Spec.Ingress[0].From
	}
	gatewayNamespacesAdmitted := func() []string {
		var out []string
		for _, source := range policySources() {
			if source.NamespaceSelector != nil {
				out = append(out, source.NamespaceSelector.MatchLabels[corev1.LabelMetadataName])
			}
		}
		return out
	}
	condition := func(cr *reconv1beta1.OvnRecon) *metav1.Condition {
		return meta.FindStatusCondition(cr.Status.Conditions, mcpRegisteredCondition)
	}
	drainEvents := func() []string {
		var events []string
		for {
			select {
			case event := <-recorder.Events:
				events = append(events, event)
			default:
				return events
			}
		}
	}
	registrationObject := func(kind string) *unstructured.Unstructured {
		gvk := kuadrantRegistrationGVK
		if kind == "HTTPRoute" {
			gvk = gatewayAPIHTTPRouteGVK
		}
		return newUnstructured(gvk, targetNamespace, crName+"-mcp")
	}
	get := func(obj *unstructured.Unstructured) error {
		return k8sClient.Get(ctx, client.ObjectKeyFromObject(obj), obj)
	}

	It("with MCP off, registers nothing and still restricts the collector", func() {
		cr := reconcileNow()

		Expect(cr.Status.MCP).To(BeNil())
		Expect(cr.Status.Effective).NotTo(BeNil())
		Expect(cr.Status.Effective.MCP).To(Equal(
			reconv1beta1.EffectiveMCP{Enabled: false, GatewayMode: "auto", Prefix: "ovnrecon_", AuthMode: "gateway"}))
		Expect(condition(cr)).NotTo(BeNil())
		Expect(condition(cr).Status).To(Equal(metav1.ConditionFalse))
		Expect(condition(cr).Reason).To(Equal("MCPDisabled"))

		sources := policySources()
		Expect(sources).To(HaveLen(1), "only the plugin pods call the collector")
		Expect(sources[0].PodSelector.MatchLabels).To(HaveKeyWithValue("app.kubernetes.io/component", "plugin"))
		Expect(sources[0].NamespaceSelector).To(BeNil())

		for _, event := range drainEvents() {
			Expect(event).NotTo(ContainSubstring("MCP"), "the resting state gets no MCP event")
		}
	})

	It("with MCP on and no gateway API, reports none found and does not fail", func() {
		cr := setMCP(reconv1beta1.MCPSpec{Enabled: boolPtr(true)})

		Expect(cr.Status.MCP).NotTo(BeNil())
		Expect(cr.Status.MCP.Mode).To(Equal("none"))
		Expect(cr.Status.MCP.Registered).To(BeFalse())
		Expect(cr.Status.MCP.Reason).To(Equal("MCPGatewayNotFound"))
		Expect(cr.Status.MCP.Registrations).To(BeEmpty())
		Expect(condition(cr).Reason).To(Equal("MCPGatewayNotFound"))
		Expect(cr.Status.Effective.MCP.Enabled).To(BeTrue())
		Expect(gatewayNamespacesAdmitted()).To(BeEmpty())
		// The rest of the reconcile went on: the collector was still rendered.
		Expect(meta.IsStatusConditionTrue(cr.Status.Conditions, "CollectorReady")).To(BeTrue())
		Expect(strings.Join(drainEvents(), "\n")).To(ContainSubstring("Normal MCPGatewayNotFound"))
	})

	It("with mode kuadrant and no gateway API, reports a registration failure", func() {
		cr := setMCP(reconv1beta1.MCPSpec{
			Enabled: boolPtr(true),
			Gateway: reconv1beta1.MCPGatewaySpec{Mode: "kuadrant"},
		})
		Expect(cr.Status.MCP.Mode).To(Equal("kuadrant"))
		Expect(cr.Status.MCP.Registered).To(BeFalse())
		Expect(cr.Status.MCP.Reason).To(Equal("MCPRegistrationFailed"))
		Expect(meta.IsStatusConditionTrue(cr.Status.Conditions, "CollectorReady")).To(BeTrue())
		Expect(strings.Join(drainEvents(), "\n")).To(ContainSubstring("Warning MCPRegistrationFailed"))
	})

	It("with mode praxis, reports it unsupported and does not fail", func() {
		cr := setMCP(reconv1beta1.MCPSpec{
			Enabled: boolPtr(true),
			Gateway: reconv1beta1.MCPGatewaySpec{Mode: "praxis"},
		})
		Expect(cr.Status.MCP.Mode).To(Equal("praxis"))
		Expect(cr.Status.MCP.Registered).To(BeFalse())
		Expect(cr.Status.MCP.Reason).To(Equal("MCPGatewayUnsupported"))
		Expect(meta.IsStatusConditionTrue(cr.Status.Conditions, "CollectorReady")).To(BeTrue())
		Expect(strings.Join(drainEvents(), "\n")).To(ContainSubstring("Warning MCPGatewayUnsupported"))
	})

	It("with mode none, registers nowhere", func() {
		cr := setMCP(reconv1beta1.MCPSpec{
			Enabled: boolPtr(true),
			Gateway: reconv1beta1.MCPGatewaySpec{Mode: "none"},
		})
		Expect(cr.Status.MCP.Mode).To(Equal("none"))
		Expect(cr.Status.MCP.Reason).To(Equal("MCPGatewayNone"))
		drainEvents()
	})

	It("in direct auth mode, lets the collector review tokens, admits the routers and registers nowhere", func() {
		binding := &rbacv1.ClusterRoleBinding{}
		bindingKey := client.ObjectKey{Name: crName + "-collector-auth-delegator"}
		Expect(k8sClient.Get(ctx, bindingKey, binding)).To(Succeed(),
			"the REST routes need the binding in every mode (ovn-recon-49x)")

		cr := setMCP(reconv1beta1.MCPSpec{Enabled: boolPtr(true), Auth: reconv1beta1.MCPAuthSpec{Mode: "direct"}})

		Expect(cr.Status.MCP).NotTo(BeNil())
		Expect(cr.Status.MCP.Registered).To(BeFalse())
		Expect(cr.Status.MCP.Reason).To(Equal(reasonMCPDirectAccess))
		Expect(cr.Status.Effective.MCP.AuthMode).To(Equal("direct"))

		Expect(k8sClient.Get(ctx, bindingKey, binding)).To(Succeed())
		Expect(binding.RoleRef.Name).To(Equal("system:auth-delegator"))
		Expect(binding.Subjects).To(Equal([]rbacv1.Subject{{
			Kind: "ServiceAccount", Name: crName + "-collector", Namespace: targetNamespace,
		}}))
		// The role it points at is the cluster's own, and holds the two verbs.
		role := &rbacv1.ClusterRole{}
		Expect(k8sClient.Get(ctx, client.ObjectKey{Name: binding.RoleRef.Name}, role)).To(Succeed())

		sources := policySources()
		Expect(sources).To(HaveLen(2), "the plugin and the ingress routers")
		Expect(sources[1].NamespaceSelector.MatchLabels).To(Equal(map[string]string{ingressPolicyGroupLabel: ""}))

		deployment := &appsv1.Deployment{}
		Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: targetNamespace, Name: crName + "-collector"}, deployment)).To(Succeed())
		Expect(deployment.Spec.Template.Spec.Containers[0].Env).To(ContainElement(
			corev1.EnvVar{Name: collectorMCPAuthModeEnv, Value: "direct"}))

		// Back to the default: the opening goes, the grant stays for REST.
		cr = setMCP(reconv1beta1.MCPSpec{Enabled: boolPtr(true)})
		Expect(cr.Status.Effective.MCP.AuthMode).To(Equal("gateway"))
		Expect(k8sClient.Get(ctx, bindingKey, binding)).To(Succeed())
		Expect(policySources()).To(HaveLen(1))
		drainEvents()
	})

	It("grants the collector the network configuration reads exactly while MCP is on", func() {
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: networkConfigNamespace}}
		Expect(client.IgnoreAlreadyExists(k8sClient.Create(ctx, ns))).To(Succeed())

		clusterKey := client.ObjectKey{Name: crName + "-collector-network-config"}
		configMapsKey := client.ObjectKey{Name: crName + "-collector-network-config-configmaps"}
		bindingKey := client.ObjectKey{Namespace: networkConfigNamespace, Name: configMapsKey.Name}
		subject := []rbacv1.Subject{{Kind: "ServiceAccount", Name: crName + "-collector", Namespace: targetNamespace}}
		podContainers := func() []corev1.Container {
			deployment := &appsv1.Deployment{}
			Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: targetNamespace, Name: crName + "-collector"}, deployment)).To(Succeed())
			return deployment.Spec.Template.Spec.Containers
		}

		setMCP(reconv1beta1.MCPSpec{Enabled: boolPtr(true), Gateway: reconv1beta1.MCPGatewaySpec{Mode: "none"}})

		clusterRole := &rbacv1.ClusterRole{}
		Expect(k8sClient.Get(ctx, clusterKey, clusterRole)).To(Succeed())
		Expect(clusterRole.Rules).To(Equal(networkConfigClusterRules()))
		clusterBinding := &rbacv1.ClusterRoleBinding{}
		Expect(k8sClient.Get(ctx, clusterKey, clusterBinding)).To(Succeed())
		Expect(clusterBinding.RoleRef.Name).To(Equal(clusterKey.Name))
		Expect(clusterBinding.Subjects).To(Equal(subject))

		// The ConfigMap read is a ClusterRole bound in one namespace, and
		// nothing binds it cluster-wide.
		configMapsRole := &rbacv1.ClusterRole{}
		Expect(k8sClient.Get(ctx, configMapsKey, configMapsRole)).To(Succeed())
		Expect(configMapsRole.Rules).To(Equal(networkConfigConfigMapRules()))
		roleBinding := &rbacv1.RoleBinding{}
		Expect(k8sClient.Get(ctx, bindingKey, roleBinding)).To(Succeed())
		Expect(roleBinding.RoleRef.Kind).To(Equal("ClusterRole"))
		Expect(roleBinding.RoleRef.Name).To(Equal(configMapsKey.Name))
		Expect(roleBinding.Subjects).To(Equal(subject))
		Expect(apierrors.IsNotFound(k8sClient.Get(ctx, configMapsKey, &rbacv1.ClusterRoleBinding{}))).To(BeTrue())

		containers := podContainers()
		Expect(containers).To(HaveLen(2))
		Expect(containers[1].Name).To(Equal(collectorModelsContainer))
		Expect(containers[0].Env).To(ContainElement(
			corev1.EnvVar{Name: collectorModelsSocketEnv, Value: collectorModelsSocket}))

		// MCP off: the reads and the sidecar go, the collector stays.
		setMCP(reconv1beta1.MCPSpec{})
		Expect(apierrors.IsNotFound(k8sClient.Get(ctx, clusterKey, clusterRole))).To(BeTrue())
		Expect(apierrors.IsNotFound(k8sClient.Get(ctx, clusterKey, clusterBinding))).To(BeTrue())
		Expect(apierrors.IsNotFound(k8sClient.Get(ctx, configMapsKey, configMapsRole))).To(BeTrue())
		Expect(apierrors.IsNotFound(k8sClient.Get(ctx, bindingKey, roleBinding))).To(BeTrue())
		Expect(podContainers()).To(HaveLen(1))
		drainEvents()
	})

	It("lets the collector review REST callers' tokens exactly while the collector is on", func() {
		binding := &rbacv1.ClusterRoleBinding{}
		bindingKey := client.ObjectKey{Name: crName + "-collector-auth-delegator"}
		setCollector := func(enabled bool) {
			cr := &reconv1beta1.OvnRecon{}
			Expect(k8sClient.Get(ctx, key, cr)).To(Succeed())
			cr.Spec.Collector.Enabled = boolPtr(enabled)
			Expect(k8sClient.Update(ctx, cr)).To(Succeed())
			reconcileNow()
		}

		setMCP(reconv1beta1.MCPSpec{})
		Expect(k8sClient.Get(ctx, bindingKey, binding)).To(Succeed(), "MCP off")
		deployment := &appsv1.Deployment{}
		Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: targetNamespace, Name: crName + "-collector"}, deployment)).To(Succeed())
		Expect(deployment.Spec.Template.Spec.Containers[0].Env).To(ContainElement(
			corev1.EnvVar{Name: "COLLECTOR_REST_AUTH_MODE", Value: "token"}))

		setCollector(false)
		Expect(apierrors.IsNotFound(k8sClient.Get(ctx, bindingKey, binding))).To(BeTrue(), "collector off")
		setCollector(true)
		Expect(k8sClient.Get(ctx, bindingKey, binding)).To(Succeed())
		drainEvents()
	})

	It("rejects an auth mode that does not exist", func() {
		cr := &reconv1beta1.OvnRecon{}
		Expect(k8sClient.Get(ctx, key, cr)).To(Succeed())
		cr.Spec.MCP.Auth.Mode = "open"
		Expect(k8sClient.Update(ctx, cr)).NotTo(Succeed())
	})

	It("rejects a prefix the gateway would refuse", func() {
		cr := &reconv1beta1.OvnRecon{}
		Expect(k8sClient.Get(ctx, key, cr)).To(Succeed())
		cr.Spec.MCP.Gateway.Prefix = "OVN-Recon"
		Expect(apierrors.IsInvalid(k8sClient.Update(ctx, cr))).To(BeTrue())
	})

	Context("once the Kuadrant and Gateway API CRDs are installed", Ordered, func() {
		BeforeAll(func() {
			_, err := envtest.InstallCRDs(cfg, envtest.CRDInstallOptions{
				Paths:              []string{filepath.Join("testdata", "gateway-crds")},
				ErrorIfPathMissing: true,
			})
			Expect(err).NotTo(HaveOccurred())
		})

		It("with no MCPGatewayExtension, says there is no gateway to register with", func() {
			cr := setMCP(reconv1beta1.MCPSpec{Enabled: boolPtr(true)})
			Expect(cr.Status.MCP.Mode).To(Equal("kuadrant"), "auto resolves to the API that is installed")
			Expect(cr.Status.MCP.Registered).To(BeFalse())
			Expect(cr.Status.MCP.Reason).To(Equal("MCPRegistrationFailed"))
			Expect(cr.Status.MCP.Message).To(ContainSubstring("no MCPGatewayExtension"))
			Expect(apierrors.IsNotFound(get(registrationObject("HTTPRoute")))).To(BeTrue())
			drainEvents()
		})

		It("registers with the gateway the MCPGatewayExtension names", func() {
			gateway := newUnstructured(gatewayAPIGatewayGVK, gatewayNamespace, "mcp-gateway")
			gateway.Object["spec"] = map[string]interface{}{
				"gatewayClassName": "istio",
				"listeners": []interface{}{
					map[string]interface{}{"name": "mcp", "protocol": "HTTPS", "port": int64(443), "hostname": "mcp.example.test"},
					map[string]interface{}{"name": "mcps", "protocol": "HTTP", "port": int64(8080), "hostname": "*.mcp.local"},
				},
			}
			Expect(k8sClient.Create(ctx, gateway)).To(Succeed())
			extension := newUnstructured(kuadrantExtensionGVK, brokerNamespace, "mcp-extension")
			extension.Object["spec"] = map[string]interface{}{
				"targetRef": map[string]interface{}{
					"group": "gateway.networking.k8s.io", "kind": "Gateway",
					"name": "mcp-gateway", "namespace": gatewayNamespace, "sectionName": "mcp",
				},
			}
			Expect(k8sClient.Create(ctx, extension)).To(Succeed())

			cr := reconcileNow()

			Expect(cr.Status.MCP.Mode).To(Equal("kuadrant"))
			Expect(cr.Status.MCP.Registered).To(BeTrue())
			Expect(cr.Status.MCP.Reason).To(Equal("MCPRegistered"))
			Expect(cr.Status.MCP.Endpoint).To(Equal("https://mcp.example.test/mcp"))
			Expect(cr.Status.MCP.Gateway).To(Equal(&reconv1beta1.MCPGatewayRef{
				Namespace: gatewayNamespace, Name: "mcp-gateway", SectionName: "mcps"}))
			Expect(cr.Status.MCP.Registrations).To(ConsistOf(
				reconv1beta1.MCPRegistrationObject{APIVersion: "gateway.networking.k8s.io/v1", Kind: "HTTPRoute", Namespace: targetNamespace, Name: crName + "-mcp"},
				reconv1beta1.MCPRegistrationObject{APIVersion: "mcp.kuadrant.io/v1", Kind: "MCPServerRegistration", Namespace: targetNamespace, Name: crName + "-mcp"},
			))
			Expect(condition(cr).Status).To(Equal(metav1.ConditionTrue))

			route := registrationObject("HTTPRoute")
			Expect(get(route)).To(Succeed())
			hostnames, _, _ := unstructured.NestedStringSlice(route.Object, "spec", "hostnames")
			Expect(hostnames).To(Equal([]string{crName + ".mcp.local"}))
			parents, _, _ := unstructured.NestedSlice(route.Object, "spec", "parentRefs")
			Expect(parents).To(HaveLen(1))
			Expect(parents[0]).To(HaveKeyWithValue("namespace", gatewayNamespace))
			Expect(parents[0]).To(HaveKeyWithValue("sectionName", "mcps"))

			registration := registrationObject("MCPServerRegistration")
			Expect(get(registration)).To(Succeed())
			prefix, _, _ := unstructured.NestedString(registration.Object, "spec", "prefix")
			Expect(prefix).To(Equal("ovnrecon_"))

			// Owned, so garbage collection removes them with the OvnRecon.
			for _, obj := range []*unstructured.Unstructured{route, registration} {
				owners := obj.GetOwnerReferences()
				Expect(owners).To(HaveLen(1))
				Expect(owners[0].Kind).To(Equal("OvnRecon"))
				Expect(owners[0].UID).To(Equal(cr.UID))
			}

			Expect(gatewayNamespacesAdmitted()).To(ConsistOf(gatewayNamespace, brokerNamespace))
			Expect(strings.Join(drainEvents(), "\n")).To(ContainSubstring("Normal MCPRegistered"))
		})

		It("is quiet when nothing changed", func() {
			before := registrationObject("MCPServerRegistration")
			Expect(get(before)).To(Succeed())
			reconcileNow()
			after := registrationObject("MCPServerRegistration")
			Expect(get(after)).To(Succeed())
			Expect(after.GetResourceVersion()).To(Equal(before.GetResourceVersion()))
			for _, event := range drainEvents() {
				Expect(event).NotTo(ContainSubstring("MCP"))
			}
		})

		// status.mcp.endpoint (ovn-recon-khy.13). The listener becomes the one
		// the bug was seen with: plain HTTP on 8080, which answers nobody
		// outside the cluster unless something stands in front of it.
		Context("working out the endpoint for clients", Ordered, func() {
			const routeName = "mcp-gateway"
			patchRoute := func(mutate func(*unstructured.Unstructured)) {
				route := newUnstructured(openshiftRouteGVK, gatewayNamespace, routeName)
				Expect(get(route)).To(Succeed())
				mutate(route)
				Expect(k8sClient.Update(ctx, route)).To(Succeed())
			}
			setPublicHost := func(host string) {
				extension := newUnstructured(kuadrantExtensionGVK, brokerNamespace, "mcp-extension")
				Expect(get(extension)).To(Succeed())
				if host == "" {
					unstructured.RemoveNestedField(extension.Object, "spec", "publicHost")
				} else {
					Expect(unstructured.SetNestedField(extension.Object, host, "spec", "publicHost")).To(Succeed())
				}
				Expect(k8sClient.Update(ctx, extension)).To(Succeed())
			}

			It("with no Route API, reports the listener's own address and says so", func() {
				gateway := newUnstructured(gatewayAPIGatewayGVK, gatewayNamespace, "mcp-gateway")
				Expect(get(gateway)).To(Succeed())
				Expect(unstructured.SetNestedSlice(gateway.Object, []interface{}{
					map[string]interface{}{"name": "mcp", "protocol": "HTTP", "port": int64(8080), "hostname": "mcp.example.test"},
					map[string]interface{}{"name": "mcps", "protocol": "HTTP", "port": int64(8080), "hostname": "*.mcp.local"},
				}, "spec", "listeners")).To(Succeed())
				Expect(k8sClient.Update(ctx, gateway)).To(Succeed())

				cr := reconcileNow()
				Expect(cr.Status.MCP.Registered).To(BeTrue())
				Expect(cr.Status.MCP.Endpoint).To(Equal("http://mcp.example.test:8080/mcp"))
				Expect(cr.Status.MCP.Message).To(ContainSubstring(`from the hostname of Gateway listener "mcp" with that listener's protocol and port`))
				Expect(cr.Status.MCP.Message).NotTo(ContainSubstring("Route"))
			})

			It("with the Route API and no Route, still reports the listener's address", func() {
				_, err := envtest.InstallCRDs(cfg, envtest.CRDInstallOptions{
					Paths:              []string{filepath.Join("testdata", "route-crds")},
					ErrorIfPathMissing: true,
				})
				Expect(err).NotTo(HaveOccurred())

				cr := reconcileNow()
				Expect(cr.Status.MCP.Endpoint).To(Equal("http://mcp.example.test:8080/mcp"))
				Expect(cr.Status.MCP.Message).To(ContainSubstring("no Route in namespace " + gatewayNamespace + " has that host"))
			})

			It("with an edge-terminated Route in front, reports https on the default port", func() {
				route := newUnstructured(openshiftRouteGVK, gatewayNamespace, routeName)
				route.Object["spec"] = map[string]interface{}{
					"host": "mcp.example.test",
					"to":   map[string]interface{}{"kind": "Service", "name": "mcp-gateway-istio"},
					"port": map[string]interface{}{"targetPort": int64(8080)},
					"tls":  map[string]interface{}{"termination": "edge", "insecureEdgeTerminationPolicy": "Redirect"},
				}
				Expect(k8sClient.Create(ctx, route)).To(Succeed())
				// A Route for the same host elsewhere is not the gateway's.
				other := newUnstructured(openshiftRouteGVK, targetNamespace, "unrelated")
				other.Object["spec"] = map[string]interface{}{"host": "mcp.example.test"}
				Expect(k8sClient.Create(ctx, other)).To(Succeed())

				cr := reconcileNow()
				Expect(cr.Status.MCP.Endpoint).To(Equal("https://mcp.example.test/mcp"))
				Expect(cr.Status.MCP.Message).To(ContainSubstring("from Route " + gatewayNamespace + "/" + routeName))
				Expect(cr.Status.MCP.Registered).To(BeTrue())
				Expect(condition(cr).Message).To(Equal(cr.Status.MCP.Message))
			})

			It("with a Route that has no TLS, reports http on the default port", func() {
				patchRoute(func(route *unstructured.Unstructured) {
					unstructured.RemoveNestedField(route.Object, "spec", "tls")
				})
				cr := reconcileNow()
				Expect(cr.Status.MCP.Endpoint).To(Equal("http://mcp.example.test/mcp"))
			})

			It("uses publicHost for the host, and the Route that carries it", func() {
				setPublicHost("agents.example.test")
				cr := reconcileNow()
				Expect(cr.Status.MCP.Endpoint).To(Equal("http://agents.example.test:8080/mcp"),
					"the Route is for the listener's hostname, not the public host")
				Expect(cr.Status.MCP.Message).To(ContainSubstring("spec.publicHost"))

				patchRoute(func(route *unstructured.Unstructured) {
					Expect(unstructured.SetNestedField(route.Object, "agents.example.test", "spec", "host")).To(Succeed())
					Expect(unstructured.SetNestedMap(route.Object, map[string]interface{}{"termination": "edge"}, "spec", "tls")).To(Succeed())
				})
				cr = reconcileNow()
				Expect(cr.Status.MCP.Endpoint).To(Equal("https://agents.example.test/mcp"))
			})

			It("is quiet once the endpoint is settled", func() {
				drainEvents()
				before := &reconv1beta1.OvnRecon{}
				Expect(k8sClient.Get(ctx, key, before)).To(Succeed())
				after := reconcileNow()
				Expect(after.Status.MCP).To(Equal(before.Status.MCP))
				for _, event := range drainEvents() {
					Expect(event).NotTo(ContainSubstring("MCP"))
				}
				setPublicHost("")
			})
		})

		It("replaces the registration when the prefix changes", func() {
			before := registrationObject("MCPServerRegistration")
			Expect(get(before)).To(Succeed())

			setMCP(reconv1beta1.MCPSpec{
				Enabled: boolPtr(true),
				Gateway: reconv1beta1.MCPGatewaySpec{Prefix: "net_"},
			})

			after := registrationObject("MCPServerRegistration")
			Expect(get(after)).To(Succeed())
			prefix, _, _ := unstructured.NestedString(after.Object, "spec", "prefix")
			Expect(prefix).To(Equal("net_"))
			Expect(after.GetUID()).NotTo(Equal(before.GetUID()), "prefix is immutable upstream, so the object is recreated")
			drainEvents()
		})

		It("removes the registration and closes the policy when MCP is turned off again", func() {
			cr := setMCP(reconv1beta1.MCPSpec{})

			Expect(cr.Status.MCP).To(BeNil())
			Expect(cr.Status.Effective.MCP.Enabled).To(BeFalse())
			Expect(apierrors.IsNotFound(get(registrationObject("HTTPRoute")))).To(BeTrue())
			Expect(apierrors.IsNotFound(get(registrationObject("MCPServerRegistration")))).To(BeTrue())
			Expect(gatewayNamespacesAdmitted()).To(BeEmpty())
			Expect(policySources()).To(HaveLen(1))
			Expect(condition(cr).Status).To(Equal(metav1.ConditionFalse))
			Expect(strings.Join(drainEvents(), "\n")).To(ContainSubstring("Normal MCPUnregistered"))

			// And it settles: the next reconcile is the plain disabled state.
			cr = reconcileNow()
			Expect(condition(cr).Reason).To(Equal("MCPDisabled"))
		})

		It("removes the registration when the mode changes to none", func() {
			setMCP(reconv1beta1.MCPSpec{Enabled: boolPtr(true)})
			Expect(get(registrationObject("MCPServerRegistration"))).To(Succeed())

			cr := setMCP(reconv1beta1.MCPSpec{
				Enabled: boolPtr(true),
				Gateway: reconv1beta1.MCPGatewaySpec{Mode: "none"},
			})
			Expect(cr.Status.MCP.Reason).To(Equal("MCPGatewayNone"))
			Expect(cr.Status.MCP.Registrations).To(BeEmpty())
			Expect(apierrors.IsNotFound(get(registrationObject("HTTPRoute")))).To(BeTrue())
			Expect(apierrors.IsNotFound(get(registrationObject("MCPServerRegistration")))).To(BeTrue())
			Expect(gatewayNamespacesAdmitted()).To(BeEmpty())
		})
	})
})
