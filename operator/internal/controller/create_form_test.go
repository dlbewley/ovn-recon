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
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	reconv1beta1 "github.com/dlbewley/ovn-recon-operator/api/v1beta1"
)

// The console fills in its Create OvnRecon form from the CSV's alm-examples
// and draws a boolean missing from it as an unticked box, whatever the operator
// defaults it to. The CRD carries no schema defaults to correct that
// (ovn-recon-n7t), so the sample has to write every switch that is on by
// default (ovn-recon-k30).

// specBool is one boolean of OvnReconSpec, named by its JSON path.
type specBool struct {
	path    string
	index   []int
	pointer bool
}

func specBools(t reflect.Type, prefix string, index []int) []specBool {
	var found []specBool
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		path := strings.TrimPrefix(prefix+"."+name, ".")
		at := append(append([]int{}, index...), i)
		fieldType, pointer := field.Type, false
		if fieldType.Kind() == reflect.Pointer {
			fieldType, pointer = fieldType.Elem(), true
		}
		switch {
		case fieldType.Kind() == reflect.Bool:
			found = append(found, specBool{path: path, index: at, pointer: pointer})
		case fieldType.Kind() == reflect.Struct && !pointer:
			found = append(found, specBools(fieldType, path, at)...)
		}
	}
	return found
}

func allSpecBools() []specBool {
	return specBools(reflect.TypeOf(reconv1beta1.OvnReconSpec{}), "", nil)
}

// defaultsToTrue asks the operator rather than a list kept here: a switch is on
// by default when an explicit false resolves differently from leaving it out. A
// *bool that changes nothing either way is missing from status.effective, where
// this test cannot see its default.
func defaultsToTrue(t *testing.T, field specBool) bool {
	t.Helper()
	if !field.pointer {
		return false // Omitted and false are the same value.
	}
	bare := effectiveOf(bareCR("ovn-recon"), nil)
	resolvesDifferently := func(value bool) bool {
		cr := bareCR("ovn-recon")
		reflect.ValueOf(&cr.Spec).Elem().FieldByIndex(field.index).Set(reflect.ValueOf(&value))
		return !reflect.DeepEqual(bare, effectiveOf(cr, nil))
	}
	onByDefault, offByDefault := resolvesDifferently(false), resolvesDifferently(true)
	if onByDefault == offByDefault {
		t.Errorf("cannot tell the default of spec.%s; publish it in status.effective", field.path)
	}
	return onByDefault
}

type baseCSV struct {
	Metadata struct {
		Annotations map[string]string `json:"annotations"`
	} `json:"metadata"`
	Spec struct {
		CustomResourceDefinitions struct {
			Owned []struct {
				SpecDescriptors []struct {
					Path         string   `json:"path"`
					DisplayName  string   `json:"displayName"`
					XDescriptors []string `json:"x-descriptors"`
				} `json:"specDescriptors"`
			} `json:"owned"`
		} `json:"customresourcedefinitions"`
	} `json:"spec"`
}

func readYAML(t *testing.T, into interface{}, elem ...string) {
	t.Helper()
	path := filepath.Join(append([]string{"..", "..", "config"}, elem...)...)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if err := yaml.Unmarshal(raw, into); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
}

func readBaseCSV(t *testing.T) baseCSV {
	t.Helper()
	var csv baseCSV
	readYAML(t, &csv, "manifests", "bases", "ovn-recon-operator.clusterserviceversion.yaml")
	return csv
}

func TestCreateFormSampleWritesDefaultOnSwitches(t *testing.T) {
	sample := &reconv1beta1.OvnRecon{}
	readYAML(t, sample, "samples", "recon_v1beta1_ovnrecon.yaml")

	var examples []reconv1beta1.OvnRecon
	if err := json.Unmarshal([]byte(readBaseCSV(t).Metadata.Annotations["alm-examples"]), &examples); err != nil {
		t.Fatalf("parse alm-examples: %v", err)
	}
	if len(examples) != 1 {
		t.Fatalf("base CSV has %d alm-examples, want 1", len(examples))
	}

	onByDefault := 0
	for _, field := range allSpecBools() {
		if !defaultsToTrue(t, field) {
			continue
		}
		onByDefault++
		value := reflect.ValueOf(sample.Spec).FieldByIndex(field.index)
		if value.IsNil() || !value.Elem().Bool() {
			t.Errorf("spec.%s defaults to true but the sample does not write it as true, "+
				"so the console's Create form shows it switched off", field.path)
		}
	}
	if onByDefault == 0 {
		t.Error("found no switch that defaults to true; the check is not looking at the spec")
	}

	if !reflect.DeepEqual(sample.Spec, examples[0].Spec) {
		t.Errorf("base CSV alm-examples and config/samples differ:\n csv:    %+v\n sample: %+v", examples[0].Spec, sample.Spec)
	}
	if bare, got := effectiveOf(bareCR("ovn-recon"), nil), effectiveOf(sample, nil); !reflect.DeepEqual(bare, got) {
		t.Errorf("the sample must only write defaults out:\n empty spec: %+v\n sample:     %+v", bare, got)
	}
}

// Without a descriptor the form labels a switch with its bare field name, which
// is "enabled" for most of them.
func TestCreateFormNamesEverySwitch(t *testing.T) {
	names := map[string]string{}
	for _, owned := range readBaseCSV(t).Spec.CustomResourceDefinitions.Owned {
		for _, descriptor := range owned.SpecDescriptors {
			names[descriptor.Path] = descriptor.DisplayName
		}
	}
	for _, field := range allSpecBools() {
		if names[field.path] == "" {
			t.Errorf("spec.%s has no specDescriptor displayName in the base CSV; add an operator-sdk:csv marker "+
				"to the field and run make bundle", field.path)
		}
	}
}

const fieldDependency = "urn:alm:descriptor:com.tectonic.ui:fieldDependency:"

// A switch comes before the settings it makes pointless, which stay hidden
// until it is on (ovn-recon-6uz). The console sorts a section by the position
// of its descriptors in the CSV, with one exception: a switch others depend on
// goes below every sibling that has a descriptor and does not depend on it.
func TestCreateFormPutsSwitchesFirst(t *testing.T) {
	switches := map[string]bool{}
	for _, field := range allSpecBools() {
		switches[field.path] = true
	}

	var paths []string
	position, controlOf := map[string]int{}, map[string]string{}
	for _, owned := range readBaseCSV(t).Spec.CustomResourceDefinitions.Owned {
		for _, descriptor := range owned.SpecDescriptors {
			position[descriptor.Path] = len(paths)
			paths = append(paths, descriptor.Path)
			for _, capability := range descriptor.XDescriptors {
				dependency, ok := strings.CutPrefix(capability, fieldDependency)
				if !ok {
					continue
				}
				control, value, _ := strings.Cut(dependency, ":")
				if !switches[control] || value != "true" {
					t.Errorf("spec.%s depends on %q, want a boolean of the spec being true", descriptor.Path, dependency)
				}
				controlOf[descriptor.Path] = control
			}
		}
	}
	if len(controlOf) == 0 {
		t.Fatal("no descriptor depends on a switch; the check is not looking at the CSV")
	}

	for path, control := range controlOf {
		if at, ok := position[control]; !ok || at > position[path] {
			t.Errorf("spec.%s comes before spec.%s, the switch it depends on", path, control)
		}
		section := control[:strings.LastIndex(control, ".")+1]
		for _, other := range paths {
			rest, inSection := strings.CutPrefix(other, section)
			if !inSection || other == control {
				continue
			}
			sibling, _, _ := strings.Cut(rest, ".")
			if controlOf[section+sibling] != control {
				t.Errorf("spec.%s has a descriptor but spec.%s does not depend on spec.%s, "+
					"so the console puts that switch below it", other, section+sibling, control)
			}
		}
	}

	for path := range switches {
		section, isEnabled := strings.CutSuffix(path, "enabled")
		if !isEnabled {
			continue
		}
		for _, other := range paths {
			if other != path && strings.HasPrefix(other, section) && position[other] < position[path] {
				t.Errorf("spec.%s comes before spec.%s, which switches its section on", other, path)
			}
		}
	}
}
