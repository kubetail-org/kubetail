// Copyright 2024 The Kubetail Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package graph

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

// The auth projection is the whole distance between the Kubetail account and the webview, and it
// is one schema edit wide: AuthState binds onto connectors.State and Identity onto oauth.Identity,
// so a field declared here may be served with no Go code written to review. Pinning both types'
// fields is what makes that edit fail rather than ship.
func TestAuthProjectionCarriesNoTokens(t *testing.T) {
	for _, tc := range []struct {
		typeName string
		want     []string
	}{
		{"AuthState", []string{"authenticated", "identity", "restoring"}},
		{"Identity", []string{"email", "name", "sub"}},
	} {
		def := parsedSchema.Types[tc.typeName]
		if def == nil {
			t.Fatalf("%s: not in the schema", tc.typeName)
		}
		var got []string
		for _, f := range def.Fields {
			got = append(got, f.Name)
		}
		slices.Sort(got)
		if !slices.Equal(got, tc.want) {
			t.Fatalf("%s fields = %v, want %v — a field added here may be served straight off its Go type; if it carries no credential, add it to this list", tc.typeName, got, tc.want)
		}
	}
}

// A query with no caller is removed (docs/read-contracts/README.md): each field here has a
// document in the webview.
func TestEveryQueryFieldHasACaller(t *testing.T) {
	var got []string
	for _, f := range parsedSchema.Query.Fields {
		if !strings.HasPrefix(f.Name, "__") {
			got = append(got, f.Name)
		}
	}
	slices.Sort(got)
	want := []string{"chatPermissionRulesGet", "customInstructionsGet", "envVarShellCandidatesGet", "envVarShellValueGet", "envVarValueGet", "envVarsGet", "logsFetch", "monitorSignalList", "permissionRuleList", "permissionSettingsGet", "sandboxCloudAccessGet", "sandboxPathFaultGet", "sandboxPathGet", "sandboxStateGet", "sandboxUntrustedShellGet"}
	if !slices.Equal(got, want) {
		t.Fatalf("Query fields = %v, want %v", got, want)
	}
}

// A query field ends in its contract's verb, and its description opens with the
// contract (docs/read-contracts/graphql.md).
func TestEveryQueryFieldIsNamedForItsContract(t *testing.T) {
	opening := map[string]string{"Get": "A Get of ", "List": "A List of ", "Fetch": "A Fetch of "}
	for _, f := range parsedSchema.Query.Fields {
		if strings.HasPrefix(f.Name, "__") {
			continue
		}
		var verb string
		for v := range opening {
			if strings.HasSuffix(f.Name, v) {
				verb = v
			}
		}
		if verb == "" {
			t.Errorf("%s: ends in none of Get, List or Fetch", f.Name)
			continue
		}
		if !strings.HasPrefix(f.Description, opening[verb]) {
			t.Errorf("%s: description %q does not open with %q", f.Name, f.Description, opening[verb])
		}
	}
}

// A query's result type is named for its contract: a Get returns the value itself, a Fetch its
// `<Noun>FetchResult`; and a noun of Kubetail's own ends in State, never Status.
func TestQueryResultTypesAreNamedForTheirContract(t *testing.T) {
	results := map[string]string{}
	for _, f := range parsedSchema.Query.Fields {
		results[f.Name] = f.Type.Name()
	}
	if got := results["logsFetch"]; got != "LogsFetchResult" {
		t.Errorf("logsFetch returns %s, want LogsFetchResult", got)
	}
	if got := results["sandboxStateGet"]; got != "SandboxState" {
		t.Errorf("sandboxStateGet returns %s, want SandboxState", got)
	}
}

// No list of variables carries a value: the webview reads one at a time
// (envVarValueGet, envVarShellValueGet), only to show it.
func TestNoVariableListCarriesAValue(t *testing.T) {
	lists := 0
	for _, f := range slices.Concat(parsedSchema.Query.Fields, parsedSchema.Mutation.Fields) {
		if !strings.HasPrefix(f.Name, "envVar") || f.Type.Elem == nil {
			continue
		}
		lists++
		item := parsedSchema.Types[f.Type.Elem.Name()]
		if item == nil {
			t.Fatalf("%s: %s is not in the schema", f.Name, f.Type.Elem.Name())
		}
		if item.Fields.ForName("value") != nil {
			t.Errorf("%s lists %s, which carries a value", f.Name, item.Name)
		}
	}
	// envVarsGet, envVarShellCandidatesGet, envVarSet, envVarsImport and envVarRemove.
	if lists != 5 {
		t.Errorf("found %d lists of variables, want 5", lists)
	}
}

// The shell's candidates are names alone: no value, and none of a stored
// variable's fields, which a candidate does not have.
func TestAShellCandidateIsANameAlone(t *testing.T) {
	f := parsedSchema.Query.Fields.ForName("envVarShellCandidatesGet")
	if f == nil || f.Type.Elem == nil {
		t.Fatal("envVarShellCandidatesGet: not a list in the schema")
	}
	if got := f.Type.Elem.Name(); got != "EnvVarShellCandidate" {
		t.Fatalf("envVarShellCandidatesGet lists %s, want EnvVarShellCandidate", got)
	}
	var fields []string
	for _, field := range parsedSchema.Types["EnvVarShellCandidate"].Fields {
		if !strings.HasPrefix(field.Name, "__") {
			fields = append(fields, field.Name)
		}
	}
	if !slices.Equal(fields, []string{"name"}) {
		t.Errorf("EnvVarShellCandidate fields = %v, want [name]", fields)
	}
}

// wholeItemResolvers is each non-null field with a resolver under a collection
// watch frame's item, and why its error cannot null the item, or what answers
// it if it does. A resolver error on such a field nulls the item, and the
// stream then ends (SubscriptionFailureExtension).
var wholeItemResolvers = map[string]string{
	"Chat.model":                        "copies the chat's model columns, with no error path",
	"ChatRun.model":                     "copies the run's model columns, with no error path",
	"ChatMessage.thinking":              "reads the message's blocks, with no error path",
	"ChatMessage.toolCalls":             "reads the message's calls, with no error path",
	"ChatMessage.citations":             "reads the message's citations, with no error path",
	"ClusterCachedKindSpec.syncEnabled": "negates the stored Paused, with no error path",
	"MonitorTarget.unknownSignals":      "converts the parsed signals, with no error path",
	"Incident.subjectAttributes":        "converts the parsed attributes, with no error path",
	"MonitorTarget.integration":         "fails only for an integration monitorIntegrations lacks, a build fault the ended stream reports",
}

// A collection watch frame's item is whole: no field with a resolver under it
// can null it unreviewed. The walk follows every type the item reaches, unions
// included; a field bound to a Go field directly is the wire test's to show
// (TestACollectionWatchEndsOnAFrameWhoseItemWentNull).
func TestCollectionWatchItemsStayWhole(t *testing.T) {
	resolved := resolverFields()
	reached := map[string]bool{}
	var queue []string
	for name, def := range parsedSchema.Types {
		if !isCollectionWatchFrame(name) {
			continue
		}
		queue = append(queue, name)
		// The extension takes the frame's one composite field for its item.
		var items []string
		for _, f := range def.Fields {
			if isComposite(f.Type.Name()) {
				items = append(items, f.Name)
			}
		}
		if len(items) != 1 {
			t.Errorf("%s has composite fields %v; a frame carries one item", name, items)
		}
	}
	seen := map[string]bool{}
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		def := parsedSchema.Types[name]
		if seen[name] || def == nil {
			continue
		}
		seen[name] = true
		for _, p := range parsedSchema.GetPossibleTypes(def) {
			if p.Name != name {
				queue = append(queue, p.Name)
			}
		}
		for _, f := range def.Fields {
			if strings.HasPrefix(f.Name, "__") {
				continue
			}
			queue = append(queue, f.Type.Name())
			if !f.Type.NonNull || !resolved[name][strings.ToLower(f.Name)] {
				continue
			}
			key := name + "." + f.Name
			reached[key] = true
			if _, ok := wholeItemResolvers[key]; !ok {
				t.Errorf("%s: a non-null field with a resolver under a collection watch item; make it nullable, make its resolver unable to fail, or add it to wholeItemResolvers saying why", key)
			}
		}
	}
	for key := range wholeItemResolvers {
		if !reached[key] {
			t.Errorf("wholeItemResolvers names %s, which is no non-null field with a resolver under a collection watch item", key)
		}
	}
}

// resolverFields is, by GraphQL type, the lowercased names of the fields gqlgen
// resolves through a resolver: the methods of the type's resolver interface.
func resolverFields() map[string]map[string]bool {
	out := map[string]map[string]bool{}
	root := reflect.TypeFor[ResolverRoot]()
	for m := range root.Methods() {
		fields := map[string]bool{}
		for f := range m.Type.Out(0).Methods() {
			fields[strings.ToLower(f.Name)] = true
		}
		out[m.Name] = fields
	}
	return out
}

// A send proves no setting and overrides none for its message: a chat's settings
// are read as each command and decision is made, so the schema names no refusal
// for one the sender saw differently.
func TestASendProvesNoSetting(t *testing.T) {
	gone := []string{
		"KUBETAIL_CHAT_NETWORK_CHANGED", "KUBETAIL_CHAT_PERMISSION_MODE_CHANGED", "KUBETAIL_CHAT_SANDBOX_CHANGED",
		"networkThisTurn", "sandboxDisabledThisTurn",
	}
	for _, src := range sources {
		for _, code := range gone {
			if strings.Contains(src.Input, code) {
				t.Errorf("%s names %s", src.Name, code)
			}
		}
	}
	for _, r := range chatRefusals {
		if code, _ := r.wire.Extensions["code"].(string); slices.Contains(gone, code) {
			t.Errorf("chatRefusals maps %v onto %s", r.err, code)
		}
	}
}
