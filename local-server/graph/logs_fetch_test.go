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

package graph_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/graph"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
)

// Null and zero are one thing on the wire, as they are to the service: an empty
// scope beside a cursor is a continuation, which the service reads as far as the
// cursor; one naming a grep is refused beside it.
func TestLogsFetchReadsAnEmptyScopeAsNone(t *testing.T) {
	svc := logs.New(nil, t.TempDir(), logstore.Retention{})
	t.Cleanup(func() { _ = svc.Close() })
	srv := httptest.NewServer(graph.NewServer(context.Background(), &graph.Resolver{Logs: svc}))
	defer srv.Close()

	for grep, rule := range map[string]string{"": "cursor-invalid", "error": "conflicting-parameters"} {
		_, errs := mutation(t, srv.URL, `{ logsFetch(id: "7", request: {scope: {sources: [], filters: [], grep: "`+grep+`"}, cursor: "opaque"}) { resolvedAt } }`)
		require.Len(t, errs, 1, grep)
		assert.Equal(t, rule, errs[0].Extensions["rule"], grep)
	}
}

// A padding holds a number of lines up to the service's cap, or a span, never both.
func TestLogsFetchRefusesABadCountOfLines(t *testing.T) {
	svc := logs.New(nil, t.TempDir(), logstore.Retention{})
	t.Cleanup(func() { _ = svc.Close() })
	srv := httptest.NewServer(graph.NewServer(context.Background(), &graph.Resolver{Logs: svc}))
	defer srv.Close()

	for _, before := range []string{`{lines: 2, span: "PT1S"}`, `{lines: 101}`, `{lines: -1}`} {
		_, errs := mutation(t, srv.URL, `{ logsFetch(id: "7", request: {scope: `+logsScope+`, before: `+before+`, pageFrom: Last}) { resolvedAt } }`)
		require.Len(t, errs, 1, before)
		assert.Equal(t, "bad-padding", errs[0].Extensions["rule"], before)
	}
}
