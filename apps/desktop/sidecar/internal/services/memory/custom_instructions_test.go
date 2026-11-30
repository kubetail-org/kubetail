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

package memory

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/apimeta"
)

// instructionsOf is one scope's instructions, which must read.
func (h *harness) instructionsOf(t *testing.T, cluster *apimeta.ClusterID) string {
	t.Helper()
	body, err := h.svc.GetCustomInstructions(t.Context(), cluster)
	require.NoError(t, err)
	return body
}

// Each scope keeps its own instructions, and a set replaces them whole.
func TestEachScopeKeepsItsOwnInstructions(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	assert.Empty(t, h.instructionsOf(t, nil), "none written")

	require.NoError(t, h.svc.SetCustomInstructions(ctx, nil, "Keep answers brief."))
	require.NoError(t, h.svc.SetCustomInstructions(ctx, new(clusterA), "This is production."))

	assert.Equal(t, "Keep answers brief.", h.instructionsOf(t, nil))
	assert.Equal(t, "This is production.", h.instructionsOf(t, new(clusterA)))
	assert.Empty(t, h.instructionsOf(t, new(clusterB)))

	require.NoError(t, h.svc.SetCustomInstructions(ctx, nil, "Answer in Spanish."))
	assert.Equal(t, "Answer in Spanish.", h.instructionsOf(t, nil))
	assert.Equal(t, "This is production.", h.instructionsOf(t, new(clusterA)), "another scope is left alone")
}

// Empty clears a scope's instructions, and clearing none is no error.
func TestEmptyInstructionsClearTheScope(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	require.NoError(t, h.svc.SetCustomInstructions(ctx, new(clusterA), "This is production."))

	require.NoError(t, h.svc.SetCustomInstructions(ctx, new(clusterA), ""))
	assert.Empty(t, h.instructionsOf(t, new(clusterA)))
	require.NoError(t, h.svc.SetCustomInstructions(ctx, new(clusterA), ""))
}

func TestInstructionsAreRefusedPastTheBudget(t *testing.T) {
	h := newHarness(t)
	// Measured as the section encodes them: in quotes.
	fits := strings.Repeat("a", CustomInstructionsBudget-2)
	require.NoError(t, h.svc.SetCustomInstructions(t.Context(), nil, fits), "the budget itself fits")

	err := h.svc.SetCustomInstructions(t.Context(), nil, fits+"a")
	require.ErrorIs(t, err, ErrBadInput)
	var field *FieldError
	require.ErrorAs(t, err, &field)
	assert.Equal(t, "instructions", field.Field)
	assert.Equal(t, fits, h.instructionsOf(t, nil), "a refused set changes nothing")
}

// Instructions reach every later chat, so they keep no credential, as a memory
// does.
func TestTheInstructionsRefuseACredential(t *testing.T) {
	h := newHarness(t)
	require.ErrorIs(t, h.svc.SetCustomInstructions(t.Context(), nil, "use eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.c2ln"), ErrSecret)
	assert.Empty(t, h.instructionsOf(t, nil))
}

func TestInstructionsForAGoneClusterAreRefused(t *testing.T) {
	h := newHarness(t)
	require.ErrorIs(t, h.svc.SetCustomInstructions(t.Context(), new(apimeta.ClusterID("nowhere")), "x"), ErrClusterGone)

	exec(t, h.db, `UPDATE clusters SET delete_requested_at = 1 WHERE id = ?`, string(clusterB))
	require.ErrorIs(t, h.svc.SetCustomInstructions(t.Context(), new(clusterB), "x"), ErrClusterGone, "a cluster marked for deletion")
}

// A cluster's instructions go with it.
func TestAClustersInstructionsGoWithIt(t *testing.T) {
	h := newHarness(t)
	require.NoError(t, h.svc.SetCustomInstructions(t.Context(), new(clusterA), "This is production."))

	exec(t, h.db, `DELETE FROM clusters WHERE id = ?`, string(clusterA))
	assert.Empty(t, h.instructionsOf(t, new(clusterA)))
}

func TestUnreadableInstructionsAreAnError(t *testing.T) {
	h := newHarness(t)
	require.NoError(t, h.db.Close())

	_, err := h.svc.GetCustomInstructions(t.Context(), nil)
	require.Error(t, err)
	require.Error(t, h.svc.SetCustomInstructions(t.Context(), nil, "x"))
	require.Error(t, h.svc.SetCustomInstructions(t.Context(), nil, ""))
}

// A write that fails is an error and keeps nothing: here the table is gone
// under the prepared statements.
func TestAFailedInstructionsWriteIsAnError(t *testing.T) {
	h := newHarness(t)
	exec(t, h.db, `DROP TABLE custom_instructions`)

	require.Error(t, h.svc.SetCustomInstructions(t.Context(), nil, "x"))
	require.Error(t, h.svc.SetCustomInstructions(t.Context(), nil, ""))
}
