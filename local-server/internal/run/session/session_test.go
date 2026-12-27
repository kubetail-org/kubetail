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

package session

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/run/foldercheck"
	"github.com/kubetail-org/kubetail/local-server/internal/run/permissions"
)

// A subagent's session is its parent's under Kind Subagent, compared field by
// field.
func TestNarrowKeepsTheParentsIdentity(t *testing.T) {
	folders := []Folder{{Path: "/Users/me/code", Access: foldercheck.Write}}
	parent := Session{Kind: Chat, Folders: func(context.Context) ([]Folder, error) { return folders, nil }}

	got := Narrow(parent)

	assert.Equal(t, Subagent, got.Kind)
	read, err := got.GrantedFolders(t.Context())
	require.NoError(t, err)
	assert.Equal(t, folders, read, "a subagent reads its parent's folders")
}

// Only a chat spawns a subagent; a narrowed session of another kind keeps
// its kind, so its boundary row holds.
func TestNarrowOfAMonitorStaysAMonitor(t *testing.T) {
	for _, kind := range []Kind{Monitor, Console, Subagent} {
		assert.Equal(t, kind, Narrow(Session{Kind: kind}).Kind)
	}
	assert.Equal(t, Subagent, Narrow(Session{Kind: Chat}).Kind)
}

// Kind is the principal a proxy stamps on every action.
func TestAKindIsAPrincipal(t *testing.T) {
	assert.Equal(t, permissions.Chat, Chat)
	assert.Equal(t, permissions.Principals, []Kind{Chat, Subagent, Monitor, Console})
}

func TestASessionWithNoFoldersReadsNone(t *testing.T) {
	folders, err := Session{Kind: Chat}.GrantedFolders(t.Context())
	require.NoError(t, err)
	assert.Nil(t, folders)
}

// Outside the sandbox no folder is granted, but a command already approved in it
// keeps its folders: the approval picked its side. A switch that cannot be read
// is an error for the first.
func TestFoldersFollowTheSwitchOrTheApproval(t *testing.T) {
	folders := []Folder{{Path: "/Users/me/code", Access: foldercheck.Read}}
	outside := Session{
		Sandbox: func(context.Context) (Sandbox, error) { return Sandbox{}, nil },
		Folders: func(context.Context) ([]Folder, error) { return folders, nil },
	}

	got, err := outside.GrantedFolders(t.Context())
	require.NoError(t, err)
	assert.Empty(t, got)
	got, err = outside.SandboxedFolders(t.Context())
	require.NoError(t, err)
	assert.Equal(t, folders, got)

	unread := errors.New("no sandbox")
	outside.Sandbox = func(context.Context) (Sandbox, error) { return Sandbox{}, unread }
	_, err = outside.GrantedFolders(t.Context())
	assert.ErrorIs(t, err, unread)
}

// A read of the folders that fails is the reader's error, never an empty
// list.
func TestAFoldersReadThatFailsIsAnError(t *testing.T) {
	failed := errors.New("no folders")
	_, err := Session{Folders: func(context.Context) ([]Folder, error) { return nil, failed }}.GrantedFolders(t.Context())
	assert.ErrorIs(t, err, failed)
}

// A narrowed session decides by the mode and rules it was built with.
func TestNarrowKeepsThePolicy(t *testing.T) {
	policy := permissions.Policy{Mode: permissions.ModeAuto, Rules: []permissions.Rule{permissions.Refused}}
	var read []string
	parent := Session{Kind: Chat, Policy: func(_ context.Context, target permissions.Target, account string) permissions.Policy {
		read = append(read, string(target)+":"+account)
		return policy
	}}

	got := Narrow(parent)

	assert.Equal(t, policy, got.Policy(t.Context(), permissions.AWS, "123456789012"))
	assert.Equal(t, []string{"aws:123456789012"}, read)
}

// A subagent's sandbox is read at each read, not once at the spawn.
func TestNarrowKeepsTheSandboxLive(t *testing.T) {
	now := Sandbox{Enabled: true}
	got := Narrow(Session{Kind: Chat, Sandbox: func(context.Context) (Sandbox, error) { return now, nil }})

	now = Sandbox{Capabilities: SandboxCapabilities{FullNetwork: true}}

	read, err := got.ReadSandbox(t.Context())
	require.NoError(t, err)
	assert.Equal(t, now, read)
}

// A session made without sessionFor is always in the sandbox, with no network.
func TestTheZeroSessionIsSandboxedWithNoNetwork(t *testing.T) {
	read, err := Session{Kind: Monitor}.ReadSandbox(t.Context())
	require.NoError(t, err)
	assert.Equal(t, Sandbox{Enabled: true}, read)
}

// A session with no Policy is read-only: its command's rules allow nothing.
func TestASessionWithNoPolicyIsReadOnly(t *testing.T) {
	allow := permissions.Rule{Effect: permissions.Allow}

	got := Session{Kind: Chat}.PolicyFor(t.Context(), permissions.Kubernetes, "c1", []permissions.Rule{allow})

	assert.Equal(t, permissions.Policy{Mode: permissions.ModeReadOnly}, got)
}

// The policy is read for the action's target and account, and the command's
// rules follow the session's without being written into its slice.
func TestPolicyForJoinsTheCommandsRules(t *testing.T) {
	held := make([]permissions.Rule, 1, 4)
	held[0] = permissions.Rule{ID: "held"}
	var target permissions.Target
	var account string
	s := Session{Kind: Chat, Policy: func(_ context.Context, tg permissions.Target, a string) permissions.Policy {
		target, account = tg, a
		return permissions.Policy{Mode: permissions.ModeManual, Rules: held}
	}}

	got := s.PolicyFor(t.Context(), permissions.AWS, "123456789012", []permissions.Rule{{ID: "command"}})

	assert.Equal(t, permissions.AWS, target)
	assert.Equal(t, "123456789012", account)
	assert.Equal(t, permissions.ModeManual, got.Mode)
	assert.Equal(t, []permissions.Rule{{ID: "held"}, {ID: "command"}}, got.Rules)
	assert.Equal(t, permissions.Rule{}, held[:2][1], "the session's slice is not written past its length")
}
