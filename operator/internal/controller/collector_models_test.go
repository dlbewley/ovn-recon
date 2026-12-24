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
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"

	reconv1beta1 "github.com/dlbewley/ovn-recon-operator/api/v1beta1"
)

func modelsCR() *reconv1beta1.OvnRecon {
	cr := &reconv1beta1.OvnRecon{}
	cr.Name = "sample"
	cr.Spec.MCP.Enabled = boolPtr(true)
	return cr
}

// Without the MCP server nothing calls the sidecar, so the pod is the
// collector alone, as it was before the sidecar existed.
func TestCollectorDeploymentHasNoSidecarWithoutMCP(t *testing.T) {
	cr := &reconv1beta1.OvnRecon{}
	cr.Name = "sample"
	pod := DesiredCollectorDeployment(cr, nil).Spec.Template.Spec
	if len(pod.Containers) != 1 {
		t.Fatalf("expected the collector alone, got %d containers", len(pod.Containers))
	}
	if _, ok := envValue(pod.Containers[0].Env, collectorModelsSocketEnv); ok {
		t.Fatalf("%s must be unset without a sidecar: the collector reads it as 'a sidecar is there'", collectorModelsSocketEnv)
	}
	for _, volume := range pod.Volumes {
		if volume.Name == collectorModelsVolume {
			t.Fatalf("unexpected socket volume without MCP")
		}
	}
}

func TestCollectorDeploymentCarriesTheModelsSidecarWithMCP(t *testing.T) {
	t.Setenv("OPERATOR_VERSION", "v1.2.3")
	t.Setenv(collectorModelsRelatedImageEnv, "")
	t.Setenv("RELATED_IMAGE_COLLECTOR", "")
	pod := DesiredCollectorDeployment(modelsCR(), nil).Spec.Template.Spec
	if len(pod.Containers) != 2 {
		t.Fatalf("expected collector and sidecar, got %d containers", len(pod.Containers))
	}
	collector, sidecar := pod.Containers[0], pod.Containers[1]
	if collector.Name != "ovn-collector" {
		t.Fatalf("the collector must stay the first container (probes, logs and tests index it), got %s", collector.Name)
	}
	if sidecar.Name != collectorModelsContainer || sidecar.Image != "quay.io/dbewley/ovn-collector-models:v1.2.3" {
		t.Fatalf("unexpected sidecar %s %s", sidecar.Name, sidecar.Image)
	}
	if sidecar.ImagePullPolicy != collector.ImagePullPolicy {
		t.Fatalf("the sidecar follows the collector's pull policy, got %s", sidecar.ImagePullPolicy)
	}

	// Both ends name the same socket on the same volume.
	if got, _ := envValue(collector.Env, collectorModelsSocketEnv); got != collectorModelsSocket {
		t.Fatalf("collector socket = %q", got)
	}
	if got, _ := envValue(sidecar.Env, modelsSocketEnv); got != collectorModelsSocket {
		t.Fatalf("sidecar socket = %q", got)
	}
	for _, container := range pod.Containers {
		mounted := false
		for _, mount := range container.VolumeMounts {
			if mount.Name == collectorModelsVolume && mount.MountPath == collectorModelsSocketDir {
				mounted = true
			}
		}
		if !mounted {
			t.Fatalf("%s does not mount the socket volume", container.Name)
		}
	}
	var volume *corev1.Volume
	for i := range pod.Volumes {
		if pod.Volumes[i].Name == collectorModelsVolume {
			volume = &pod.Volumes[i]
		}
	}
	if volume == nil || volume.EmptyDir == nil {
		t.Fatalf("the socket volume must be an emptyDir, got %+v", volume)
	}

	// Never reachable from outside the pod, and never a reason to take the
	// collector out of its Service.
	if len(sidecar.Ports) != 0 {
		t.Fatalf("the sidecar must expose no port, got %v", sidecar.Ports)
	}
	if sidecar.ReadinessProbe != nil || sidecar.LivenessProbe != nil {
		t.Fatalf("a sidecar probe would make the whole pod unready when only one tool is affected")
	}
	sc := sidecar.SecurityContext
	if sc == nil || sc.ReadOnlyRootFilesystem == nil || !*sc.ReadOnlyRootFilesystem ||
		sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation ||
		sc.RunAsNonRoot == nil || !*sc.RunAsNonRoot ||
		sc.Capabilities == nil || len(sc.Capabilities.Drop) != 1 || sc.Capabilities.Drop[0] != "ALL" {
		t.Fatalf("sidecar security context too loose: %+v", sc)
	}
	if sidecar.Resources.Requests.Memory().IsZero() || sidecar.Resources.Limits.Memory().IsZero() {
		t.Fatalf("the sidecar needs requests and limits")
	}
}

func TestCollectorModelsImageUsesRelatedImageWhenCRSaysNothing(t *testing.T) {
	t.Setenv("OPERATOR_VERSION", "v1.2.3")
	t.Setenv(collectorModelsRelatedImageEnv, "registry.mirror.example/ovn-collector-models@sha256:123")
	if got := collectorModelsImageFor(modelsCR()); got != "registry.mirror.example/ovn-collector-models@sha256:123" {
		t.Fatalf("expected the related image, got %s", got)
	}
}

// The sidecar and the collector share a wire contract, so whatever pins the
// collector pins the sidecar to the same build.
func TestCollectorModelsImageFollowsACollectorPin(t *testing.T) {
	t.Setenv("OPERATOR_VERSION", "v1.2.3")
	t.Setenv(collectorModelsRelatedImageEnv, "registry.mirror.example/ovn-collector-models@sha256:123")

	cr := modelsCR()
	cr.Spec.ConsolePlugin.Image.Tag = "pinned"
	if got := collectorModelsImageFor(cr); got != "quay.io/dbewley/ovn-collector-models:pinned" {
		t.Fatalf("a pinned plugin tag drives the sidecar as it drives the collector, got %s", got)
	}

	cr = modelsCR()
	cr.Spec.Collector.Image.Tag = "c-tag"
	if got := collectorModelsImageFor(cr); got != "quay.io/dbewley/ovn-collector-models:c-tag" {
		t.Fatalf("a pinned collector tag drives the sidecar, got %s", got)
	}

	cr = modelsCR()
	cr.Spec.Collector.Image.Repository = "registry.example/team/collector"
	if got := collectorModelsImageFor(cr); got != "registry.example/team/collector-models:v1.2.3" {
		t.Fatalf("a collector repository names its sidecar beside it, got %s", got)
	}
}

// The grant is nine reads by name and nothing wider: no list, no watch, no
// wildcard, and the ConfigMap rule is never part of the cluster-wide role.
func TestNetworkConfigRulesAreGetByNameOnly(t *testing.T) {
	check := func(rules []rbacv1.PolicyRule) {
		t.Helper()
		for _, rule := range rules {
			if len(rule.Verbs) != 1 || rule.Verbs[0] != "get" {
				t.Fatalf("only get is granted, got %v", rule.Verbs)
			}
			if len(rule.ResourceNames) == 0 {
				t.Fatalf("every rule names its objects: %+v", rule)
			}
			for _, value := range append(append(append([]string{}, rule.APIGroups...), rule.Resources...), rule.ResourceNames...) {
				if strings.Contains(value, "*") {
					t.Fatalf("no wildcards: %+v", rule)
				}
			}
		}
	}
	check(networkConfigClusterRules())
	check(networkConfigConfigMapRules())
	for _, rule := range networkConfigClusterRules() {
		for _, res := range rule.Resources {
			if res == "configmaps" {
				t.Fatalf("configmaps must be bound in %s alone, never cluster-wide", networkConfigNamespace)
			}
		}
	}
}

// The collector decides what it reads; this grant has to match it object for
// object, or the tool reports a source as forbidden on every cluster. The
// collector is another Go module, so its source is read rather than imported.
func TestNetworkConfigRulesMatchWhatTheCollectorReads(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "..", "..", "collector", "internal", "netconfig", "netconfig.go"))
	if err != nil {
		t.Fatalf("reading the collector's object list: %v", err)
	}
	text := string(source)

	namespace := regexp.MustCompile(`const Namespace = "([^"]+)"`).FindStringSubmatch(text)
	if namespace == nil || namespace[1] != networkConfigNamespace {
		t.Fatalf("collector reads ConfigMaps in %v, operator binds in %s", namespace, networkConfigNamespace)
	}

	var want []string
	for _, m := range regexp.MustCompile(`Object\{Group: "([^"]+)", Version: "[^"]+", Resource: "([^"]+)", Kind: "[^"]+", Name: "([^"]+)"\}`).FindAllStringSubmatch(text, -1) {
		want = append(want, m[1]+"/"+m[2]+"/"+m[3])
	}
	for _, m := range regexp.MustCompile(`models\.ConfigMap\w+:\s+"([^"]+)"`).FindAllStringSubmatch(text, -1) {
		want = append(want, "/configmaps/"+m[1])
	}

	var got []string
	for _, rule := range append(networkConfigClusterRules(), networkConfigConfigMapRules()...) {
		for _, group := range rule.APIGroups {
			for _, res := range rule.Resources {
				for _, name := range rule.ResourceNames {
					got = append(got, group+"/"+res+"/"+name)
				}
			}
		}
	}
	sort.Strings(want)
	sort.Strings(got)
	if len(want) != 9 {
		t.Fatalf("expected to find the collector's nine objects, found %d: %v", len(want), want)
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("grant and reads differ\n granted: %v\n read:    %v", got, want)
	}
}
