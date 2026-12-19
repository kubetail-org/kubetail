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
	"testing"

	"github.com/99designs/gqlgen/graphql"
	"github.com/stretchr/testify/assert"
	"github.com/vektah/gqlparser/v2"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/gqlerror"
)

// An error path is read against the operation's selection: one naming a field
// the operation did not select ends nothing.
func TestAnErrorAtAnUnselectedFieldKeepsTheStream(t *testing.T) {
	query := `subscription { clusterCollectionWatch { type id cluster { id } } }`
	doc := gqlparser.MustLoadQueryWithRules(parsedSchema, query, nil)
	oc := &graphql.OperationContext{RawQuery: query, Doc: doc, Operation: doc.Operations[0], Variables: map[string]any{}}
	wentNull := func(path ...ast.PathElement) bool { return itemWentNull(oc, gqlerror.List{{Path: path}}) }

	assert.True(t, wentNull(ast.PathName("cluster"), ast.PathName("id")))
	assert.False(t, wentNull(ast.PathName("cluster"), ast.PathName("spec")))
}
