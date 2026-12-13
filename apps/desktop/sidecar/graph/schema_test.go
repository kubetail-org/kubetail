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
