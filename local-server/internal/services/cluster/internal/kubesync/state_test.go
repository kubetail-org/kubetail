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

package kubesync

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The webview labels each reason in KindReasons, so a reason this package declares must be in
// it or be the discovery sweep's alone: a new one fails here until someone says which.
func TestEveryDeclaredReasonIsAKindsOrDiscoverys(t *testing.T) {
	t.Parallel()

	discoveryOnly := []string{
		ReasonDiscovering, ReasonDiscovered, ReasonPartial, ReasonDiscoveryFailed, ReasonStoreFailed,
	}
	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	var declared []string
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), entry.Name(), nil, 0)
		require.NoError(t, err)
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST {
				continue
			}
			for _, spec := range gen.Specs {
				value := spec.(*ast.ValueSpec)
				for i, name := range value.Names {
					if !strings.HasPrefix(name.Name, "Reason") || i >= len(value.Values) {
						continue
					}
					lit, ok := value.Values[i].(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						continue
					}
					reason, err := strconv.Unquote(lit.Value)
					require.NoError(t, err)
					declared = append(declared, reason)
				}
			}
		}
	}

	require.NotEmpty(t, declared)
	for _, reason := range declared {
		assert.True(t, slices.Contains(KindReasons, reason) || slices.Contains(discoveryOnly, reason),
			"%s is neither in KindReasons nor discovery's alone", reason)
	}
}
