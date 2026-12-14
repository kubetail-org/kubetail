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

package envvars

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestImportableOffersWhatCheckPasses(t *testing.T) {
	env := map[string]string{
		"EDITOR":       "vi",
		"BLANK":        "",
		"VAULT_TOKEN":  "s.opaque",
		"DATABASE_URL": "postgres://admin:hunter2@db:5432/app",
		// Not UTF-8, so the webview would show other text than the one stored.
		"LATIN1": "caf\xe9",
		// Refused by Check for a sandboxed command.
		"LD_PRELOAD":     "/x",
		"AWS_PROFILE":    "work",
		"KUBECONFIG":     "/k",
		"BASH_ENV":       "/x",
		"1BAD":           "x",
		"REQUEST_METHOD": "GET",
	}
	got := importable(env, nil)
	require.Equal(t, []Var{
		{Name: "BLANK", Value: "", Target: Sandbox},
		{Name: "DATABASE_URL", Value: "postgres://admin:hunter2@db:5432/app", Target: Sandbox},
		{Name: "EDITOR", Value: "vi", Target: Sandbox},
		{Name: "VAULT_TOKEN", Value: "s.opaque", Target: Sandbox},
	}, got)
}

func TestImportableOffersNoNameTheScopeHolds(t *testing.T) {
	env := map[string]string{"EDITOR": "vi", "PAGER": "less"}
	got := importable(env, []Var{{Name: "PAGER", Value: "more", Target: Outside}})
	require.Equal(t, []Var{{Name: "EDITOR", Value: "vi", Target: Sandbox}}, got)
}

func TestImportableIsNeverNil(t *testing.T) {
	require.Equal(t, []Var{}, importable(nil, nil))
}
