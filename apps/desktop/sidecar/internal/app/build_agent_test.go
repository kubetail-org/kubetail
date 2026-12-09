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

package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/agent/catalog"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/llm"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/toolsettings"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/tools"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/tools/anthropicwebsearch"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/tools/bash"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/tools/taskstop"
)

// Read, Memory, Write, Edit and WebFetch work on every machine, so a machine with no shell is
// offered them, and TaskStop, since agents and watches start tasks there too.
func TestTheFileToolsAreOfferedWithoutAShell(t *testing.T) {
	t.Parallel()

	box, err := chatTools(toolDeps{fenced: []string{t.TempDir()}, umask: 0o022})
	require.NoError(t, err)

	defs, native := box.Offer()
	assert.Equal(t, []string{"Read", "Memory", "Write", "Edit", "WebFetch", "TaskStop", "Agent", "KubeQuery", "LogsView", "LogsRead", "LogsWatch"}, definitionNames(defs))
	require.Len(t, native, 1)
	assert.Equal(t, anthropicwebsearch.Name, native[0].Tool.Name())
	got, ok := box.Action(bash.Name, bash.ContractName, json.RawMessage(`{"command":"ls"}`), "/srv", false)
	assert.True(t, ok, "a stored bash call still shows")
	assert.Equal(t, "ls", got.Command.Text)
}

// The file tools fence Kubetail's directories, so a box with none to fence is refused.
func TestChatToolsRefusesAnEmptyFence(t *testing.T) {
	t.Parallel()

	_, err := chatTools(toolDeps{umask: 0o022})
	require.ErrorContains(t, err, "a fence needs a directory")
}

// A machine with no shell still knows what every stored call did, a TaskStop
// included.
func TestAStoredCallsKindIsKnownWithoutAShell(t *testing.T) {
	t.Parallel()

	box, err := chatTools(toolDeps{fenced: []string{t.TempDir()}, umask: 0o022})
	require.NoError(t, err)

	for name, want := range map[string]tools.ActionKind{taskstop.Name: tools.ActionStop, bash.Name: tools.ActionCommand} {
		got, ok := box.ActionKind(name)
		assert.True(t, ok, name)
		assert.Equal(t, want, got, name)
	}
}

// definitionNames is each definition's name, in order.
func definitionNames(defs []llm.ToolDefinition) []string {
	var out []string
	for _, d := range defs {
		out = append(out, d.Name)
	}
	return out
}

// Every model of every catalog is offered each contract it lists, and an offer
// its target's Stream accepts: a contract the box cannot offer, or a call name
// spelled twice, shows up here rather than on a user's turn.
func TestEveryCatalogTargetTakesItsBox(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"refused"}}`))
	}))
	t.Cleanup(srv.Close)
	box := everyTool(t)
	lists := everyCatalog(t)

	for _, p := range lists.Providers() {
		p.BaseURL = srv.URL
		for _, m := range p.Catalog {
			target := llm.Target{Provider: p, Model: m}
			turn := box.For(target, lists.ToolsFor(target))

			defs, native := turn.Offer()
			_, err := target.Stream(t.Context(), "", nil, "", defs, native, func(llm.Chunk) {})
			assert.NotErrorIs(t, err, llm.ErrToolsUnsupported, "%s/%s", p.ID, m.ID)
		}
	}
}

// everyToolTarget is every target of cat whose model takes tools.
func everyToolTarget(cat catalog.Catalog) []llm.Target {
	var out []llm.Target
	for _, p := range cat.Providers() {
		for _, m := range p.Catalog {
			if m.Tools {
				out = append(out, llm.Target{Provider: p, Model: m})
			}
		}
	}
	return out
}

// everyTool is the box of a machine with a shell: every tool the app builds.
func everyTool(t *testing.T) tools.Box {
	t.Helper()
	box, err := chatTools(toolDeps{shell: &bash.Tool{}, fenced: []string{t.TempDir()}, umask: 0o022})
	require.NoError(t, err)
	return box
}

// offerNames is the name of every tool box offers, in box order.
func offerNames(box tools.Box) []string {
	defs, native := box.Offer()
	names := definitionNames(defs)
	for _, o := range native {
		names = append(names, o.Tool.Name())
	}
	return names
}

// Every target is offered exactly its list: each listed name is a tool the app
// builds, and each listed vendor tool rides that target's wire.
func TestEachTargetIsOfferedItsList(t *testing.T) {
	t.Parallel()

	box := everyTool(t)
	lists := everyCatalog(t)

	for _, target := range everyToolTarget(lists) {
		turn := box.For(target, lists.ToolsFor(target))
		assert.ElementsMatch(t, lists.ToolsFor(target), offerNames(turn), "%s/%s", target.Provider.ID, target.Model.ID)
	}
}

// No list names two tools of one kind, and every list covers each kind our
// tools cover.
func TestEachListIsOneToolOfEachKind(t *testing.T) {
	t.Parallel()

	box := everyTool(t)
	lists := everyCatalog(t)
	defs, _ := box.Offer()
	var ours []tools.ActionKind
	for _, name := range definitionNames(defs) {
		k, ok := box.ActionKind(name)
		require.True(t, ok, name)
		ours = append(ours, k)
	}

	for _, target := range everyToolTarget(lists) {
		id := target.Provider.ID + "/" + target.Model.ID
		var kinds []tools.ActionKind
		for _, name := range lists.ToolsFor(target) {
			k, ok := box.ActionKind(name)
			require.True(t, ok, "%s lists %s", id, name)
			assert.NotContains(t, kinds, k, "%s lists two tools of kind %s", id, k)
			kinds = append(kinds, k)
		}
		assert.Subset(t, kinds, ours, id)
	}
}

// Every tool the app builds is on a list, so a new tool left off every list
// fails here rather than never being offered.
func TestEveryToolIsOnAList(t *testing.T) {
	t.Parallel()

	lists := everyCatalog(t)
	listed := map[string]bool{}
	for _, target := range everyToolTarget(lists) {
		for _, name := range lists.ToolsFor(target) {
			listed[name] = true
		}
	}

	for _, name := range offerNames(everyTool(t)) {
		assert.True(t, listed[name], name)
	}
}

// Every tool of ours answers a contract of the form `<name>/v<n>`, its name
// lower-cased; NewBox holds them unique.
func TestEveryToolOfOursHasAContractOfItsForm(t *testing.T) {
	t.Parallel()

	box := everyTool(t)
	defs, _ := box.Offer()

	for _, name := range definitionNames(defs) {
		c := box.ContractOf(name)
		assert.Regexp(t, `^[a-z]+/v[1-9][0-9]*$`, string(c), name)
		assert.True(t, strings.HasPrefix(string(c), strings.ToLower(name)+"/"), name)
	}
}

// Settings lists the catalog's tools that this machine's box holds, in the
// catalog's order, each on until the user turns it off.
func TestToolSettingsListTheToolsTheBoxHolds(t *testing.T) {
	t.Parallel()

	rt, err := build(t.Context(), withDirs(t, Config{}))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, rt.Close()) })
	var want []toolsettings.Setting
	for _, l := range catalog.ToolListings() {
		if rt.Tools.Has(l.Name) {
			want = append(want, toolsettings.Setting{Listing: l, Enabled: true})
		}
	}
	got, err := rt.ToolSettings.List(t.Context())
	require.NoError(t, err)
	assert.NotEmpty(t, got)
	assert.Equal(t, want, got)
}
