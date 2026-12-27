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

package chat

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/appdb"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/llm"
	"github.com/kubetail-org/kubetail/local-server/internal/run/foldercheck"
	"github.com/kubetail-org/kubetail/local-server/internal/run/permissions"
	"github.com/kubetail-org/kubetail/local-server/internal/run/sandbox"
	"github.com/kubetail-org/kubetail/local-server/internal/run/session"
	"github.com/kubetail-org/kubetail/local-server/internal/services/foldergrants"
	"github.com/kubetail-org/kubetail/local-server/internal/tools"
)

// withNetwork is a machine whose sandbox can give a command the internet.
var withNetwork = sandbox.State{Available: true, NetworkAvailable: true}

// patchSandbox sets the chat's sandbox as the user does, and answers the chat. It
// fails the test without ending it, so a tool may call it on its turn's goroutine.
func patchSandbox(t *testing.T, s *service, id ChatID, patch SandboxSettingsPatch) Chat {
	t.Helper()
	c, err := s.SetSandbox(t.Context(), id, patch)
	assert.NoError(t, err)
	return c
}

// buildPlatforms is every cloud platform, as a build that has them all lists them.
var buildPlatforms = []permissions.Target{permissions.AWS, permissions.GitHub, permissions.GCP, permissions.Azure}

// awsPatch is a set of AWS alone.
func awsPatch(on bool) SandboxSettingsPatch {
	return SandboxSettingsPatch{Capabilities: SandboxCapabilitiesPatch{AWS: &on}}
}

// networkPatch is a set of the chat's network alone.
func networkPatch(on bool) SandboxSettingsPatch {
	return SandboxSettingsPatch{Capabilities: SandboxCapabilitiesPatch{FullNetwork: &on}}
}

// sandboxJSON is the chat's record as its row holds it.
func sandboxJSON(t *testing.T, s *service, id ChatID) string {
	t.Helper()
	var stored string
	require.NoError(t, s.db.Read.QueryRow(`SELECT sandbox_json FROM chats WHERE id = ?`, string(id)).Scan(&stored))
	return stored
}

// storeSandboxJSON gives the chat a record Kubetail did not write.
func storeSandboxJSON(t *testing.T, s *service, id ChatID, stored string) {
	t.Helper()
	exec(t, s.db, `UPDATE chats SET sandbox_json = ? WHERE id = ?`, stored, string(id))
}

// commandTool is Bash as the chat sees it: gated by one read of the session's
// sandbox, unasked in it but for a call that asks for network of its own, and
// run on the side its approval names. gated and ran are called, when set, once
// a call is gated and as one starts, with how many came before it.
type commandTool struct {
	testTool
	mu         sync.Mutex
	gates      int
	runs       int
	gated, ran func(rt tools.Runtime, n int)
}

func (c *commandTool) Approval(ctx context.Context, rt tools.Runtime, input json.RawMessage) (tools.Approval, error) {
	sb, err := rt.Session.ReadSandbox(ctx)
	if err != nil {
		return tools.Approval{}, &tools.Refusal{Result: "unread"}
	}
	a := tools.Approval{Cwd: "/work", Side: tools.OutsideSandbox}
	if sb.Enabled {
		a.Side, a.Sandbox, a.Skip = tools.InSandbox, tools.CallSandbox{Confined: true}, true
		switch {
		case sb.Capabilities.FullNetwork:
			a.Sandbox.FullNetwork = session.CapabilityFromSetting
		case string(input) == networkCall:
			a.Sandbox.FullNetwork, a.Skip = session.CapabilityFromApproval, false
		}
	}
	c.mu.Lock()
	n := c.gates
	c.gates++
	c.mu.Unlock()
	if c.gated != nil {
		c.gated(rt, n)
	}
	return a, nil
}

func (*commandTool) Run(context.Context, tools.Runtime, json.RawMessage) (string, bool) {
	return "ran with no approval", true
}

func (c *commandTool) RunApproved(_ context.Context, rt tools.Runtime, _ json.RawMessage, a tools.Approval) (string, bool) {
	c.mu.Lock()
	n := c.runs
	c.runs++
	c.mu.Unlock()
	if c.ran != nil {
		c.ran(rt, n)
	}
	if a.Side == tools.InSandbox {
		return "ran in the sandbox, network=" + string(a.Sandbox.FullNetwork), false
	}
	return "ran outside", false
}

// networkCall is a command's input that asks for network of its own, and
// commandCall a staged one that does not.
const networkCall = `{"network":true}`

var commandCall = llm.StagedCall("sh", `{}`)

// resultsOf is what each call of a run answered, in order.
func resultsOf(t *testing.T, s *service, run RunID) []string {
	t.Helper()
	var out []string
	for _, r := range toolCallRows(t, s.db, run) {
		out = append(out, r.result)
	}
	return out
}

// --- the record ---

// The sandbox is the chat's row: a set reaches every window through the list
// watch in one frame, moves the revision once whatever it names, and is not
// activity, so the list's order stays.
func TestSetSandbox_IsWrittenAndWatched(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	s.sandboxState = withNetwork
	s.now = func() time.Time { return time.UnixMilli(5_000) }
	c := seedChat(t, s.db, aChat("1", time.UnixMilli(1_000).UTC()))
	w, err := s.WatchCollection(t.Context())
	require.NoError(t, err)
	require.Len(t, collectChatSnapshot(t, w.Frames), 1)

	both := patchSandbox(t, s, c.ID, SandboxSettingsPatch{Enabled: new(false), Capabilities: SandboxCapabilitiesPatch{FullNetwork: new(true)}})

	assert.Equal(t, SandboxSettings{Capabilities: SandboxCapabilities{FullNetwork: true}}, both.Sandbox)
	assert.Equal(t, c.Revision+1, both.Revision)
	assert.Equal(t, c.UpdatedAt, both.UpdatedAt)
	f := testutil.Recv(t, w.Frames, "the set")
	assert.Equal(t, CollectionWatchFrameModified, f.Type)
	assert.Equal(t, both, *f.Chat)
	stored, _, err := s.Get(t.Context(), c.ID)
	require.NoError(t, err)
	assert.Equal(t, both, stored)

	_, err = s.SetSandbox(t.Context(), ChatID(appdb.NewID()), SandboxSettingsPatch{Enabled: new(true)})
	assert.ErrorIs(t, err, ErrChatGone)
}

// A patch leaves the field it does not name alone, so two sets both hold in
// either order, and leaving the sandbox keeps network for the way back.
func TestSetSandbox_LeavesTheOtherFieldAlone(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	s.sandboxState = withNetwork
	out, on := SandboxSettingsPatch{Enabled: new(false)}, networkPatch(true)
	for _, order := range [][]SandboxSettingsPatch{{out, on}, {on, out}} {
		c := seedChat(t, s.db, aChat("1", time.Now()))
		patchSandbox(t, s, c.ID, order[0])
		assert.Equal(t, SandboxSettings{Capabilities: SandboxCapabilities{FullNetwork: true}}, patchSandbox(t, s, c.ID, order[1]).Sandbox)
		assert.Equal(t, SandboxSettings{Enabled: true, Capabilities: SandboxCapabilities{FullNetwork: true}}, patchSandbox(t, s, c.ID, SandboxSettingsPatch{Enabled: new(true)}).Sandbox)
	}
}

// A set writes the record whole at this build's version, whatever the row held:
// what the row lacks at its default, and what the build does not know gone.
func TestSetSandbox_WritesTheRecordWhole(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	s.sandboxState = withNetwork
	for name, tc := range map[string]struct {
		stored string
		patch  SandboxSettingsPatch
		want   SandboxSettings
	}{
		"a capability":                {`{"schemaVersion":1,"enabled":false,"capabilities":{}}`, networkPatch(true), SandboxSettings{Capabilities: platformsOn(true)}},
		"a key the build lacks":       {`{"schemaVersion":1,"enabled":true,"capabilities":{"gpu":true}}`, networkPatch(true), SandboxSettings{Enabled: true, Capabilities: platformsOn(true)}},
		"a version past this one":     {`{"schemaVersion":2,"enabled":false,"capabilities":{"fullNetwork":true}}`, networkPatch(false), inSandbox},
		"no version, set to its side": {`{"enabled":false}`, SandboxSettingsPatch{Enabled: new(true)}, inSandbox},
		"no version, set outside":     {`{"enabled":false}`, SandboxSettingsPatch{Enabled: new(false)}, SandboxSettings{}},
	} {
		c := seedChat(t, s.db, aChat("1", time.Now()))
		storeSandboxJSON(t, s, c.ID, tc.stored)

		set := patchSandbox(t, s, c.ID, tc.patch)

		assert.Equal(t, tc.want, set.Sandbox, name)
		assert.Equal(t, marshalSandbox(tc.want), sandboxJSON(t, s, c.ID), name)
	}
}

// refusedSandboxes is what a machine cannot do, on a set and on a create.
var refusedSandboxes = map[string]struct {
	state sandbox.State
	patch SandboxSettingsPatch
}{
	"outside with no sandbox to leave": {sandbox.State{}, SandboxSettingsPatch{Enabled: new(false), Capabilities: SandboxCapabilitiesPatch{FullNetwork: new(false)}}},
	"network where it is unavailable":  {sandbox.State{Available: true}, SandboxSettingsPatch{Enabled: new(true), Capabilities: SandboxCapabilitiesPatch{FullNetwork: new(true)}}},
	"that network while outside":       {sandbox.State{Available: true}, SandboxSettingsPatch{Enabled: new(false), Capabilities: SandboxCapabilitiesPatch{FullNetwork: new(true)}}},
	"a cloud platform the build lacks": {withNetwork, SandboxSettingsPatch{Enabled: new(true), Capabilities: SandboxCapabilitiesPatch{AWS: new(true)}}},
	"that platform off":                {withNetwork, SandboxSettingsPatch{Enabled: new(true), Capabilities: SandboxCapabilitiesPatch{AWS: new(false)}}},
}

// A set that names nothing, and one the machine cannot do, write nothing.
// Network off is always accepted.
func TestSetSandbox_RefusesWhatTheMachineCannotDo(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	c := seedChat(t, s.db, aChat("1", time.UnixMilli(1_000).UTC()))
	_, err := s.SetSandbox(t.Context(), c.ID, SandboxSettingsPatch{})
	assert.ErrorIs(t, err, ErrBadRequest, "an empty patch")
	for name, tc := range refusedSandboxes {
		s.sandboxState = tc.state
		_, err := s.SetSandbox(t.Context(), c.ID, tc.patch)
		assert.ErrorIs(t, err, ErrBadRequest, name)
	}
	stored, _, err := s.Get(t.Context(), c.ID)
	require.NoError(t, err)
	assert.Equal(t, c, stored)

	s.sandboxState = sandbox.State{Available: true, NetworkReason: "pasta not found"}
	patchSandbox(t, s, c.ID, networkPatch(false))
}

// Two sets naming different capabilities both hold, in either order, and one set
// naming the switch and two capabilities writes all three in one revision.
func TestSetSandbox_SetsEachCapabilityAlone(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	s.sandboxState = withNetwork
	s.cloudTargets = buildPlatforms
	aws, gcp := awsPatch(true), SandboxSettingsPatch{Capabilities: SandboxCapabilitiesPatch{GCP: new(true)}}
	for _, order := range [][]SandboxSettingsPatch{{aws, gcp}, {gcp, aws}} {
		c := seedChat(t, s.db, aChat("1", time.Now()))
		patchSandbox(t, s, c.ID, order[0])
		assert.Equal(t, SandboxSettings{Enabled: true, Capabilities: SandboxCapabilities{AWS: true, GCP: true}}, patchSandbox(t, s, c.ID, order[1]).Sandbox)
	}

	c := seedChat(t, s.db, aChat("1", time.Now()))
	set := patchSandbox(t, s, c.ID, SandboxSettingsPatch{Enabled: new(false), Capabilities: SandboxCapabilitiesPatch{FullNetwork: new(true), AWS: new(true)}})
	assert.Equal(t, SandboxSettings{Capabilities: SandboxCapabilities{FullNetwork: true, AWS: true}}, set.Sandbox)
	assert.Equal(t, c.Revision+1, set.Revision)
}

// A platform whose Settings switch is off is set all the same: the switch holds it.
func TestSetSandbox_KeepsAPlatformItsSwitchHolds(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	s.sandboxState = withNetwork
	s.cloudTargets = buildPlatforms
	require.NoError(t, s.settings.SetCloudPlatformSwitch(t.Context(), permissions.AWS, false))
	c := seedChat(t, s.db, aChat("1", time.Now()))

	assert.True(t, patchSandbox(t, s, c.ID, awsPatch(true)).Sandbox.Capabilities.AWS)
}

// A set the store refuses is the store's error, not a missing chat, and writes
// nothing.
func TestSetSandbox_StoreErrorIsNotAMissingChat(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	s.sandboxState = withNetwork
	c := seedChat(t, s.db, aChat("1", time.UnixMilli(1_000).UTC()))
	refuse(t, s, "UPDATE", "chats")

	_, err := s.SetSandbox(t.Context(), c.ID, SandboxSettingsPatch{Enabled: new(false)})

	assert.ErrorContains(t, err, "refused")
	assert.NotErrorIs(t, err, ErrChatGone)
	stored, _, err := s.Get(t.Context(), c.ID)
	require.NoError(t, err)
	assert.Equal(t, inSandbox, stored.Sandbox)
}

// A create stores the record it names whole, a key for each capability and one it
// leaves out off, network beside outside included, whatever the cluster's default
// says.
func TestSend_CreateStoresItsSandbox(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	s.sandboxState = withNetwork
	seen := setSandboxDefaults(t, s, "1", false)
	s.cloudTargets = buildPlatforms
	for key, tc := range map[string]struct {
		named SandboxCapabilitiesPatch
		want  SandboxSettings
	}{
		"1": {SandboxCapabilitiesPatch{}, SandboxSettings{Enabled: true}},
		"2": {SandboxCapabilitiesPatch{FullNetwork: new(true)}, SandboxSettings{Enabled: true, Capabilities: SandboxCapabilities{FullNetwork: true}}},
		"3": {SandboxCapabilitiesPatch{}, SandboxSettings{}},
		"4": {SandboxCapabilitiesPatch{FullNetwork: new(true), AWS: new(true), GCP: new(false)}, SandboxSettings{Capabilities: SandboxCapabilities{FullNetwork: true, AWS: true}}},
	} {
		want := tc.want
		named := SandboxSettingsPatch{Enabled: &want.Enabled, Capabilities: tc.named}
		msg, err := s.Send(t.Context(), nil, ModeChat, "1", "fake", "fake", "high", reqID(key), "hi", SendContext{Sandbox: &named, PermissionMode: permissions.ModeManual, SandboxDefaultsRevision: seen})
		require.NoError(t, err)
		awaitSettled(t, s, msg.ChatID, msg.ID)
		c, _, err := s.Get(t.Context(), msg.ChatID)
		require.NoError(t, err)
		assert.Equal(t, want, c.Sandbox)
		assert.Equal(t, marshalSandbox(want), sandboxJSON(t, s, msg.ChatID))
	}
}

// A create whose sandbox started from defaults a write has since changed, in any
// scope and from any window, writes nothing: the user saw the old ones. One that
// names the revision it read, or a later one, goes ahead, and a replay of a
// create that committed answers as it did.
func TestACreateFromChangedSandboxDefaultsIsRefused(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	seen := setSandboxDefaults(t, s, "1", true)
	setSandboxDefaults(t, s, "", false)
	create := SendContext{Sandbox: &createInSandbox, PermissionMode: permissions.ModeManual, SandboxDefaultsRevision: seen}
	_, err := s.Send(t.Context(), nil, ModeChat, "1", "fake", "fake", "high", reqID("stale"), "hi", create)
	assert.ErrorIs(t, err, ErrSandboxDefaultsChanged)
	assert.Equal(t, 0, tableCount(t, s.db, "chats"))

	create.SandboxDefaultsRevision = setSandboxDefaults(t, s, "1", true)
	msg, err := s.Send(t.Context(), nil, ModeChat, "1", "fake", "fake", "high", reqID("current"), "hi", create)
	require.NoError(t, err)
	awaitSettled(t, s, msg.ChatID, msg.ID)

	setSandboxDefaults(t, s, "1", false)
	replay, err := s.Send(t.Context(), nil, ModeChat, "1", "fake", "fake", "high", reqID("current"), "hi", create)
	require.NoError(t, err)
	assert.Equal(t, msg.ID, replay.ID)
	assert.Equal(t, 1, tableCount(t, s.db, "chats"))
}

// A create that cannot read the sandbox defaults' revision is refused: it could
// not tell whether the user saw the current ones.
func TestACreateThatCannotReadTheSandboxDefaultsIsRefused(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	_, err := s.db.Write.Exec(`DROP TABLE settings`)
	require.NoError(t, err)
	_, err = s.Send(t.Context(), nil, ModeChat, "1", "fake", "fake", "high", reqID("1"), "hi", newChat)
	assert.ErrorContains(t, err, "sandbox defaults' revision")
}

// A create with no record, and one the machine cannot do, write nothing.
func TestSend_CreateRefusesItsSandbox(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	_, err := s.Send(t.Context(), nil, ModeChat, "1", "fake", "fake", "high", reqID("none"), "hi", SendContext{PermissionMode: permissions.ModeManual})
	assert.ErrorIs(t, err, ErrBadRequest, "no record")
	_, err = s.Send(t.Context(), nil, ModeChat, "1", "fake", "fake", "high", reqID("no revision"), "hi", SendContext{Sandbox: &createInSandbox, PermissionMode: permissions.ModeManual})
	assert.ErrorIs(t, err, ErrBadRequest, "no defaults' revision")
	_, err = s.Send(t.Context(), nil, ModeChat, "1", "fake", "fake", "high", reqID("no side"), "hi",
		SendContext{Sandbox: &SandboxSettingsPatch{Capabilities: SandboxCapabilitiesPatch{FullNetwork: new(false)}}, PermissionMode: permissions.ModeManual, SandboxDefaultsRevision: unwrittenDefaults})
	assert.ErrorIs(t, err, ErrBadRequest, "no side")
	for name, tc := range refusedSandboxes {
		s.sandboxState = tc.state
		_, err := s.Send(t.Context(), nil, ModeChat, "1", "fake", "fake", "high", reqID(name), "hi",
			SendContext{Sandbox: &tc.patch, PermissionMode: permissions.ModeManual, SandboxDefaultsRevision: unwrittenDefaults})
		assert.ErrorIs(t, err, ErrBadRequest, name)
	}
	assert.Equal(t, 0, tableCount(t, s.db, "chats"))
}

// A record Kubetail cannot use confines its chat's command, reaching nothing beyond
// the sandbox, and its item in the chat list is whole. One it can use has each
// cloud platform it does not name on.
func TestAnUnusableSandboxRecordConfinesTheCommand(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		stored string
		want   SandboxCapabilities
	}{
		"no version":             {`{"enabled":false,"capabilities":{"fullNetwork":true,"aws":true}}`, SandboxCapabilities{}},
		"a version past this":    {`{"schemaVersion":2,"enabled":false,"capabilities":{"fullNetwork":true,"aws":true}}`, SandboxCapabilities{}},
		"no usable enabled":      {`{"schemaVersion":1,"enabled":"no","capabilities":{}}`, platformsOn(false)},
		"no network in a record": {`{"schemaVersion":1,"enabled":true,"capabilities":{}}`, platformsOn(false)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := startServiceWithTool(t, &commandTool{name: "sh"})
			s.sandboxState = withNetwork
			c := seedChat(t, s.db, aChat("1", time.UnixMilli(1_000).UTC()))
			storeSandboxJSON(t, s, c.ID, tc.stored)
			c.Sandbox.Capabilities = tc.want
			w, err := s.WatchCollection(t.Context())
			require.NoError(t, err)
			assert.Equal(t, []Chat{c}, collectChatSnapshot(t, w.Frames))
			fakeOf(s).SetToolCalls(commandCall)

			msg := sendAndSettle(t, s, &c.ID, "1", "1", "hi")

			assert.Equal(t, []string{"ran in the sandbox, network="}, resultsOf(t, s, msg.RunID))
		})
	}
}

// --- the live switch ---

// A run's session reads the run's row at each read. A run that cannot be read,
// or is gone, is an error, never a side.
func TestARunsSessionReadsItsSandboxLive(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	grantable(t, s)
	s.sandboxState = withNetwork
	c := seedChat(t, s.db, aChat("1", time.Now()))
	run := startRun(t, s, c.ID)
	sess := s.sessionFor(run, c.ID, c.ClusterID)
	patchRunSandbox(t, s, run, SandboxSettingsPatch{Enabled: new(false), Capabilities: SandboxCapabilitiesPatch{FullNetwork: new(true)}})

	got, err := sess.ReadSandbox(t.Context())
	require.NoError(t, err)
	assert.Equal(t, session.Sandbox{Capabilities: session.SandboxCapabilities{FullNetwork: true}}, got)

	s.cloudTargets = buildPlatforms
	patchRunSandbox(t, s, run, SandboxSettingsPatch{Enabled: new(true), Capabilities: SandboxCapabilitiesPatch{AWS: new(true), Azure: new(true)}})
	got, err = sess.ReadSandbox(t.Context())
	require.NoError(t, err)
	assert.Equal(t, session.Sandbox{Enabled: true, Capabilities: session.SandboxCapabilities{FullNetwork: true, Platforms: []permissions.Target{permissions.AWS, permissions.Azure}}}, got)

	failed, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = sess.ReadSandbox(failed)
	assert.Error(t, err)
	_, err = sess.GrantedFolders(failed)
	assert.Error(t, err, "nor does it answer no folders")
	_, err = sess.SandboxedFolders(failed)
	assert.Error(t, err, "nor to an approved command")
	_, err = s.sessionFor(newRunID(), c.ID, c.ClusterID).ReadSandbox(t.Context())
	assert.ErrorIs(t, err, ErrRunGone)
}

// A set of a run reaches its next command: coming in confines it, unasked,
// and leaving makes it ask before it runs outside. The command authorized
// before keeps its side.
func TestASetReachesTheTurnsNextCommand(t *testing.T) {
	t.Parallel()

	for name, in := range map[string]bool{"turning it on confines the next command": true, "turning it off makes the next command ask": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var s *service
			sh := &commandTool{name: "sh", ran: func(_ tools.Runtime, n int) {
				if n == 0 {
					patchRunSandbox(t, s, runAsking(t, s), SandboxSettingsPatch{Enabled: &in})
				}
			}}
			s = startServiceWithTool(t, sh)
			s.sandboxState = withNetwork
			c := seedChat(t, s.db, aChat("1", time.Now()))
			patchSandbox(t, s, c.ID, SandboxSettingsPatch{Enabled: new(!in)})
			fakeOf(s).SetToolCalls(commandCall)
			fakeOf(s).QueueToolCalls([]llm.Block{commandCall})

			msg := send(t, s, &c.ID, "1", "hi")
			_, asked := awaitCall(t, s, c.ID, msg.ID, "sh", ToolCallAwaitingApproval)
			approve(t, s, asked.Approval.ID, true)
			awaitSettled(t, s, msg.ChatID, msg.ID)

			want := []string{"ran outside", "ran in the sandbox, network="}
			if !in {
				want = []string{want[1], want[0]}
			}
			assert.Equal(t, want, resultsOf(t, s, msg.RunID))
		})
	}
}

// A set of a subagent's run reaches its next command, and its parent and the chat
// keep theirs.
func TestASetReachesARunningSubagentAlone(t *testing.T) {
	t.Parallel()

	var s *service
	sh := &commandTool{name: "sh", ran: func(_ tools.Runtime, n int) {
		if n == 0 {
			subagentFake(s, "Look.").SetToolCalls(commandCall)
			patchRunSandbox(t, s, runAsking(t, s), networkPatch(true))
		}
	}}
	s = startServiceWithAgent(t, sh)
	s.sandboxState = withNetwork
	fakeOf(s).SetToolCalls(agentCall("Look."))
	subagentFake(s, "Look.").SetToolCalls(commandCall)

	msg := sendAndSettle(t, s, nil, "1", "1", "look")
	awaitTasks(t, s, msg.ChatID)

	runs := subagentRuns(t, s.db, msg.RunID)
	require.Len(t, runs, 1)
	assert.Equal(t, []string{"ran in the sandbox, network=", "ran in the sandbox, network=setting"}, resultsOf(t, s, runs[0].id))
	assert.Equal(t, inSandbox, runSettingsOf(t, s, msg.RunID).Sandbox)
	c, _, err := s.Get(t.Context(), msg.ChatID)
	require.NoError(t, err)
	assert.Equal(t, inSandbox, c.Sandbox)
}

// Leaving keeps network: back in the sandbox a command reaches the internet
// with no further set.
func TestAChatBackInTheSandboxHasItsNetworkAgain(t *testing.T) {
	t.Parallel()

	s := startServiceWithTool(t, &commandTool{name: "sh"})
	s.sandboxState = withNetwork
	c := seedChat(t, s.db, aChat("1", time.Now()))
	for _, p := range []SandboxSettingsPatch{networkPatch(true), {Enabled: new(false)}, {Enabled: new(true)}} {
		patchSandbox(t, s, c.ID, p)
	}
	fakeOf(s).SetToolCalls(commandCall)

	msg := sendAndSettle(t, s, &c.ID, "1", "1", "hi")

	assert.Equal(t, []string{"ran in the sandbox, network=setting"}, resultsOf(t, s, msg.RunID))
}

// A turn is offered the same tools and system prompt on either side: the box
// follows the machine, never the chat's switch.
func TestTheBoxDoesNotFollowTheSwitch(t *testing.T) {
	t.Parallel()

	s := startServiceWithTool(t, &commandTool{name: "sh"})
	s.sandboxState = withNetwork
	first := sendAndSettle(t, s, nil, "1", "1", "hi")
	in := fakeOf(s).LastRequest()
	patchSandbox(t, s, first.ChatID, SandboxSettingsPatch{Enabled: new(false)})
	sendAndSettle(t, s, &first.ChatID, "1", "2", "hi")
	out := fakeOf(s).LastRequest()

	assert.Equal(t, in.Tools, out.Tools)
	assert.Equal(t, in.SystemPrompt, out.SystemPrompt)
}

// A set lands while a resend holds the chat, and the resend's turn runs under
// what it wrote.
func TestAResendAndASetDoNotExcludeEachOther(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	s := startServiceWithTool(t, tt)
	s.sandboxState = withNetwork
	first, _ := startTaskTurn(t, s, tt, nil, "1")
	question := transcriptOf(t, s, first.ChatID)[0]
	var during sync.Once
	s.finishWrite = func(ctx context.Context, id TaskID, end taskEnd) error {
		during.Do(func() {
			_, err := s.SetSandbox(context.Background(), first.ChatID, SandboxSettingsPatch{Enabled: new(false)})
			assert.NoError(t, err)
		})
		return s.finishRow(ctx, id, end)
	}

	got := resend(t, s, first.ChatID, question.ID, "2", "never mind")

	awaitSettled(t, s, first.ChatID, got.ID)
	assert.Equal(t, map[string]string{"commands": "outside"}, sandboxFieldsOf(t, s, first.ChatID))
}

// --- a request is good for the side it was made on ---

// withdrawnIn and withdrawnOutside are what the model reads for a withdrawn
// command, by where its run's commands run now.
const (
	withdrawnIn      = "Your commands' sandbox setting changed before this command was approved, so it did not run. Commands now run in the sandbox. Send it again if it is still needed."
	withdrawnOutside = "Your commands' sandbox setting changed before this command was approved, so it did not run. Commands now run outside the sandbox, each after the user approves it. Send it again if it is still needed."
)

// outsideChat is a chat whose commands run outside the sandbox.
func outsideChat(t *testing.T, s *service) Chat {
	t.Helper()
	c := seedChat(t, s.db, aChat("1", time.Now()))
	return patchSandbox(t, s, c.ID, SandboxSettingsPatch{Enabled: new(false)})
}

// assertWithdrawn is that the run's one call never ran: its approval is
// withdrawn, and the model reads text.
func assertWithdrawn(t *testing.T, s *service, msg ChatMessage, text string) {
	t.Helper()
	rows := toolCallRows(t, s.db, msg.RunID)
	require.Len(t, rows, 1)
	assert.False(t, rows[0].hasStarted)
	assert.Equal(t, text, rows[0].result)
	assert.Equal(t, ApprovalWithdrawn, approvalRows(t, s.db)[0].status)
}

// Setting a run inside withdraws its command that waits to run outside: it does
// not run, a late approval finds nothing, and the model is told where its
// commands run now, whatever side the chat is on.
func TestAWaitingCommandIsWithdrawnWhenItsRunComesIn(t *testing.T) {
	t.Parallel()

	sh := &commandTool{name: "sh"}
	s := startServiceWithTool(t, sh)
	s.sandboxState = withNetwork
	c := outsideChat(t, s)
	fakeOf(s).SetToolCalls(commandCall)
	msg := send(t, s, &c.ID, "1", "hi")
	_, id := awaitRequest(t, s, msg)

	patchRunSandbox(t, s, msg.RunID, SandboxSettingsPatch{Enabled: new(true)})

	settled := awaitSettled(t, s, c.ID, msg.ID)
	assertWithdrawn(t, s, msg, withdrawnIn)
	call := toolCallsOf(t, settled)[0]
	assert.Equal(t, ToolCallNotRun, call.Status)
	assert.Equal(t, ApprovalWithdrawn, call.Approval.Status)
	delivered, err := s.Approve(t.Context(), id, DecisionOnce)
	require.NoError(t, err)
	assert.False(t, delivered)
	assert.Zero(t, sh.runs)
}

// A set of a run withdraws no other run's request: a subagent's waits on while
// its parent's run comes in, and is withdrawn by a set of its own.
func TestASetOfARunWithdrawsItsOwnRequestsAlone(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	sh := &commandTool{name: "sh"}
	s := startServiceWithAgent(t, sh, tt)
	s.sandboxState = withNetwork
	c := outsideChat(t, s)
	// A task of the parent's own keeps its run active past its answer.
	fakeOf(s).SetToolCalls(taskCall(), agentCall("Look."))
	subagentFake(s, "Look.").SetToolCalls(commandCall)
	msg := send(t, s, &c.ID, "1", "look")
	awaitSettled(t, s, c.ID, msg.ID)
	_, asked := awaitCall(t, s, c.ID, msg.ID, "sh", ToolCallAwaitingApproval)
	runs := subagentRuns(t, s.db, msg.RunID)
	require.Len(t, runs, 1)

	patchRunSandbox(t, s, msg.RunID, SandboxSettingsPatch{Enabled: new(true)})

	s.turnsMu.Lock()
	assert.Contains(t, s.pending, asked.Approval.ID, "the subagent's still waits")
	s.turnsMu.Unlock()
	patchRunSandbox(t, s, runs[0].id, SandboxSettingsPatch{Enabled: new(true)})
	testutil.Recv(t, tt.ready, "the parent's task").exit(0)
	awaitTasks(t, s, c.ID)
	assert.Equal(t, []string{withdrawnIn}, resultsOf(t, s, runs[0].id))
	assert.Zero(t, sh.runs)
}

// Leaving the sandbox withdraws a sandboxed command that waits for network: it
// never runs outside on that request.
func TestAWaitingNetworkRequestIsWithdrawnWhenItsRunLeaves(t *testing.T) {
	t.Parallel()

	sh := &commandTool{name: "sh"}
	s := startServiceWithTool(t, sh)
	s.sandboxState = withNetwork
	fakeOf(s).SetToolCalls(llm.StagedCall("sh", networkCall))
	msg := send(t, s, nil, "1", "hi")
	awaitRequest(t, s, msg)

	patchRunSandbox(t, s, msg.RunID, SandboxSettingsPatch{Enabled: new(false)})

	awaitSettled(t, s, msg.ChatID, msg.ID)
	assertWithdrawn(t, s, msg, withdrawnOutside)
	assert.Zero(t, sh.runs)
}

// A set between a command's gate and its request opens no request: the command
// ends with no approval, never shown to the user.
func TestASetBetweenTheGateAndTheRequestOpensNone(t *testing.T) {
	t.Parallel()

	var s *service
	sh := &commandTool{name: "sh", gated: func(rt tools.Runtime, _ int) {
		patchRunSandbox(t, s, s.turnOf(rt.ChatID).runID, SandboxSettingsPatch{Enabled: new(true)})
	}}
	s = startServiceWithTool(t, sh)
	s.sandboxState = withNetwork
	c := outsideChat(t, s)
	fakeOf(s).SetToolCalls(commandCall)

	msg := sendAndSettle(t, s, &c.ID, "1", "1", "hi")

	assert.Equal(t, []string{withdrawnIn}, resultsOf(t, s, msg.RunID))
	assert.Empty(t, approvalRows(t, s.db))
	assert.Zero(t, sh.runs)
	s.turnsMu.Lock()
	defer s.turnsMu.Unlock()
	assert.Empty(t, s.pending)
}

// An approval is not written when its run's sandbox cannot be read.
func TestAnApprovalWhoseRunIsGoneIsNotWritten(t *testing.T) {
	t.Parallel()

	s := startServiceWithTool(t, &commandTool{name: "sh"})
	j := &runJournal{s: s}
	a := approval{Status: ApprovalPending}

	err := j.endApproval(t.Context(), &waiter{runID: "gone", side: tools.OutsideSandbox}, &a, decision{status: ApprovalApproved})

	require.ErrorIs(t, err, ErrRunGone)
	assert.Equal(t, ApprovalPending, a.Status)
	assert.Empty(t, approvalRows(t, s.db))
}

// A withdrawn command's refusal names no side when its run cannot be read.
func TestAWithdrawnCommandWhoseRunIsGoneIsToldNoSide(t *testing.T) {
	t.Parallel()

	s := startServiceWithTool(t, &commandTool{name: "sh"})

	var refusal *tools.Refusal
	require.ErrorAs(t, s.withdrawn(t.Context(), "gone"), &refusal)
	assert.Equal(t, "Your commands' sandbox setting changed before this command was approved, so it did not run. "+
		"Send it again if it is still needed.", refusal.Result)
}

// An approving answer whose waiter is already claimed when a set commits is
// written withdrawn: the answer's own transaction compares the side.
func TestASetWhileAnAnswerIsWrittenWithdrawsIt(t *testing.T) {
	t.Parallel()

	sh := &commandTool{name: "sh"}
	s := startServiceWithTool(t, sh)
	s.sandboxState = withNetwork
	c := outsideChat(t, s)
	s.beforeAnswer = func() { patchRunSandbox(t, s, s.turnOf(c.ID).runID, SandboxSettingsPatch{Enabled: new(true)}) }
	fakeOf(s).SetToolCalls(commandCall)
	msg := send(t, s, &c.ID, "1", "hi")
	_, id := awaitRequest(t, s, msg)

	approve(t, s, id, true)

	awaitSettled(t, s, c.ID, msg.ID)
	assertWithdrawn(t, s, msg, withdrawnIn)
	assert.Zero(t, sh.runs)
}

// A denial stands whatever its run's sandbox did meanwhile.
func TestADenialIsNeverWithdrawn(t *testing.T) {
	t.Parallel()

	s := startServiceWithTool(t, &commandTool{name: "sh"})
	s.sandboxState = withNetwork
	c := outsideChat(t, s)
	s.beforeAnswer = func() { patchRunSandbox(t, s, s.turnOf(c.ID).runID, SandboxSettingsPatch{Enabled: new(true)}) }
	fakeOf(s).SetToolCalls(commandCall)
	msg := send(t, s, &c.ID, "1", "hi")
	_, id := awaitRequest(t, s, msg)

	approve(t, s, id, false)

	awaitSettled(t, s, c.ID, msg.ID)
	assert.Equal(t, ApprovalDenied, approvalRows(t, s.db)[0].status)
}

// A request is good while its run is on its side: a run that comes in and leaves
// again before its request waits, or while its approval is written, leaves it
// standing, and it runs where it says.
func TestARequestStandsOnceItsRunIsBackOnItsSide(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"before it waits", "while its approval is written"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var (
				s    *service
				chat ChatID
			)
			roundTrip := func() {
				for _, in := range []bool{true, false} {
					patchRunSandbox(t, s, s.turnOf(chat).runID, SandboxSettingsPatch{Enabled: &in})
				}
			}
			sh := &commandTool{name: "sh"}
			if name == "before it waits" {
				sh.gated = func(tools.Runtime, int) { roundTrip() }
			}
			s = startServiceWithTool(t, sh)
			if name == "while its approval is written" {
				s.beforeAnswer = roundTrip
			}
			s.sandboxState = withNetwork
			chat = outsideChat(t, s).ID
			fakeOf(s).SetToolCalls(commandCall)

			msg := send(t, s, &chat, "1", "hi")
			_, id := awaitRequest(t, s, msg)
			approve(t, s, id, true)

			awaitSettled(t, s, chat, msg.ID)
			assert.Equal(t, []string{"ran outside"}, resultsOf(t, s, msg.RunID))
		})
	}
}

// With no sandbox every command runs outside, whatever the run's switch says, so
// its request stands.
func TestARequestStandsOnAMachineWithNoSandbox(t *testing.T) {
	t.Parallel()

	s := startServiceWithTool(t, approvingTool{name: "sh", approval: tools.Approval{Cwd: "/work", Side: tools.OutsideSandbox}})
	s.sandboxState = sandbox.State{}
	fakeOf(s).SetToolCalls(commandCall)
	msg := send(t, s, nil, "1", "hi")
	_, id := awaitRequest(t, s, msg)

	patchRunSandbox(t, s, msg.RunID, SandboxSettingsPatch{Enabled: new(true)})
	approve(t, s, id, true)

	awaitSettled(t, s, msg.ChatID, msg.ID)
	assert.Equal(t, ApprovalApproved, approvalRows(t, s.db)[0].status)
	assert.True(t, toolCallRows(t, s.db, msg.RunID)[0].hasStarted)
}

// A set of network withdraws nothing, and a request that runs on no side of the
// sandbox, to read a file say, outlives a set of the switch.
func TestWhatASetDoesNotWithdraw(t *testing.T) {
	t.Parallel()

	readFile := approvingTool{name: "file", approval: tools.Approval{Cwd: "/work"}}
	for name, tc := range map[string]struct {
		tool    tools.Tool
		call    llm.Block
		patch   SandboxSettingsPatch
		outside bool
	}{
		"a network request, on a set of network":        {&commandTool{name: "sh"}, llm.StagedCall("sh", networkCall), networkPatch(true), false},
		"a network request, on a set of a platform":     {&commandTool{name: "sh"}, llm.StagedCall("sh", networkCall), awsPatch(false), false},
		"an outside request, on a set of a platform":    {&commandTool{name: "sh"}, commandCall, awsPatch(true), true},
		"an outside request, on the switch's own value": {&commandTool{name: "sh"}, commandCall, SandboxSettingsPatch{Enabled: new(false)}, true},
		"an outside request, on a set of network":       {&commandTool{name: "sh"}, commandCall, networkPatch(true), true},
		"a file request, on a set of the switch":        {readFile, llm.StagedCall("file", `{}`), SandboxSettingsPatch{Enabled: new(false)}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := startServiceWithTool(t, tc.tool)
			s.sandboxState = withNetwork
			s.cloudTargets = buildPlatforms
			var chatID *ChatID
			if tc.outside {
				chatID = new(outsideChat(t, s).ID)
			}
			fakeOf(s).SetToolCalls(tc.call)
			msg := send(t, s, chatID, "1", "hi")
			_, id := awaitRequest(t, s, msg)

			patchRunSandbox(t, s, msg.RunID, tc.patch)
			approve(t, s, id, true)

			awaitSettled(t, s, msg.ChatID, msg.ID)
			assert.Equal(t, ApprovalApproved, approvalRows(t, s.db)[0].status)
			assert.True(t, toolCallRows(t, s.db, msg.RunID)[0].hasStarted)
		})
	}
}

// --- the model is told ---

// sectionsTold is the Sandbox sections f's one run was sent in its rounds, in
// order: its last request holds them all.
func sectionsTold(t *testing.T, f *llm.Fake) []string {
	t.Helper()
	requests := f.Requests()
	require.NotEmpty(t, requests)
	return sectionsIn(requests[len(requests)-1].Messages)
}

// sectionsIn is the Sandbox sections in the round a request carries last.
func sectionsIn(messages []llm.Message) []string {
	var out []string
	for _, b := range messages[len(messages)-1].Blocks {
		if b.Type == llm.BlockContext {
			out = append(out, b.Text)
		}
	}
	return out
}

// The sections a chat with no folders and no cloud platforms is told.
const (
	toldOutside = "## Sandbox\n\n```json\n{\"commands\":\"outside\"}\n```"
	toldIn      = "## Sandbox\n\n```json\n{\"commands\":\"sandboxed\",\"fullNetwork\":\"off\"}\n```"
	toldNetwork = "## Sandbox\n\n```json\n{\"commands\":\"sandboxed\",\"fullNetwork\":\"on\"}\n```"
)

// A change made while a tool runs is told with that round's results, before the
// model writes its next command: the side, the network, a cloud platform, a folder
// grant or a cloud platform's switch. With no change, and for the chat's own sandbox, nothing
// is told.
func TestTheModelIsToldBeforeItsNextCommand(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		change func(t *testing.T, s *service, tn *turn, home string)
		want   string
	}{
		"nothing": {func(*testing.T, *service, *turn, string) {}, ""},
		"the chat's sandbox": {func(t *testing.T, s *service, tn *turn, _ string) {
			patchSandbox(t, s, tn.chatID, SandboxSettingsPatch{Enabled: new(false), Capabilities: SandboxCapabilitiesPatch{FullNetwork: new(true)}})
		}, ""},
		"the side": {func(t *testing.T, s *service, tn *turn, _ string) {
			patchRunSandbox(t, s, tn.runID, SandboxSettingsPatch{Enabled: new(false)})
		}, `{"commands":"outside"}`},
		"the network": {func(t *testing.T, s *service, tn *turn, _ string) {
			patchRunSandbox(t, s, tn.runID, networkPatch(true))
		}, `"fullNetwork":"on"`},
		"a folder grant": {func(t *testing.T, s *service, tn *turn, home string) {
			grantFolder(t, s.grants, tn.chatID, home, foldercheck.Read)
		}, `"read":["`},
		"a cloud platform's switch": {func(t *testing.T, s *service, _ *turn, _ string) {
			require.NoError(t, s.settings.SetCloudPlatformSwitch(t.Context(), permissions.AWS, false))
		}, `{"commands":"sandboxed","fullNetwork":"off"}`},
		"a cloud platform": {func(t *testing.T, s *service, tn *turn, _ string) {
			patchRunSandbox(t, s, tn.runID, awsPatch(false))
		}, `{"commands":"sandboxed","fullNetwork":"off"}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var (
				s    *service
				home string
				chat ChatID
			)
			tool := testTool{name: "change", run: func(context.Context, json.RawMessage) (string, bool) {
				tc.change(t, s, s.turnOf(chat), home)
				return "done", false
			}}
			s = startServiceWithTool(t, tool)
			home = grantable(t, s)
			s.sandboxState = withNetwork
			s.cloudTargets = []permissions.Target{permissions.AWS}
			c := aChat("1", time.Now())
			c.Sandbox.Capabilities.AWS = true
			c = seedChat(t, s.db, c)
			chat = c.ID
			fakeOf(s).SetToolCalls(llm.StagedCall("change", `{}`))

			sendAndSettle(t, s, &c.ID, "1", "1", "hi")

			told := sectionsTold(t, fakeOf(s))
			if tc.want == "" {
				assert.Empty(t, told)
				return
			}
			require.Len(t, told, 1)
			assert.Contains(t, told[0], tc.want)
		})
	}
}

// Repeated sets reach the same run: each change is told, the return included,
// though it is what the turn started with. The next question says the chat's
// again, since the run was told otherwise after the last one said it.
func TestEveryChangeIsToldTheReturnIncluded(t *testing.T) {
	t.Parallel()

	var s *service
	sh := &commandTool{name: "sh", ran: func(_ tools.Runtime, n int) {
		patchRunSandbox(t, s, runAsking(t, s), SandboxSettingsPatch{Enabled: new(n > 0)})
	}}
	s = startServiceWithTool(t, sh)
	s.sandboxState = withNetwork
	fakeOf(s).SetToolCalls(commandCall)
	fakeOf(s).QueueToolCalls([]llm.Block{commandCall}, []llm.Block{commandCall})

	msg := send(t, s, nil, "1", "hi")
	_, asked := awaitCall(t, s, msg.ChatID, msg.ID, "sh", ToolCallAwaitingApproval)
	approve(t, s, asked.Approval.ID, true)
	awaitSettled(t, s, msg.ChatID, msg.ID)

	assert.Equal(t, []string{toldOutside, toldIn}, sectionsTold(t, fakeOf(s)))
	assert.Equal(t, []string{"ran in the sandbox, network=", "ran outside", "ran in the sandbox, network="}, resultsOf(t, s, msg.RunID))
	sendAndSettle(t, s, &msg.ChatID, "1", "2", "and?")
	assert.Equal(t, []llm.BlockType{llm.BlockContext, llm.BlockText}, blockTypes(t, questions(t, s, msg.ChatID)[1]), "the section again")
	sendAndSettle(t, s, &msg.ChatID, "1", "3", "and?")
	assert.Equal(t, []llm.BlockType{llm.BlockText}, blockTypes(t, questions(t, s, msg.ChatID)[2]), "told already")
}

// A subagent is told at its next model call after a change.
func TestASubagentIsToldOfAChange(t *testing.T) {
	t.Parallel()

	var s *service
	sh := &commandTool{name: "sh", ran: func(tools.Runtime, int) {
		patchRunSandbox(t, s, runAsking(t, s), networkPatch(true))
	}}
	s = startServiceWithAgent(t, sh)
	s.sandboxState = withNetwork
	fakeOf(s).SetToolCalls(agentCall("Look."))
	looker := subagentFake(s, "Look.")
	looker.SetToolCalls(commandCall)

	msg := sendAndSettle(t, s, nil, "1", "1", "look")
	awaitTasks(t, s, msg.ChatID)

	assert.Equal(t, []string{toldNetwork}, sectionsTold(t, looker))
}

// A subagent started after a set of its parent starts from its parent's sandbox as
// it is, whatever the parent's question said.
func TestASubagentStartsFromTheSandboxAsItIs(t *testing.T) {
	t.Parallel()

	var s *service
	sh := &commandTool{name: "sh", ran: func(tools.Runtime, int) {
		patchRunSandbox(t, s, runAsking(t, s), SandboxSettingsPatch{Enabled: new(false)})
	}}
	s = startServiceWithAgent(t, sh)
	s.sandboxState = withNetwork
	fakeOf(s).SetToolCalls(commandCall, agentCall("Look."))
	looker := subagentFake(s, "Look.")

	msg := sendAndSettle(t, s, nil, "1", "1", "look")
	awaitTasks(t, s, msg.ChatID)

	require.NotEmpty(t, looker.Requests())
	brief := looker.Requests()[0].Messages[0].Blocks[0]
	assert.Contains(t, brief.Text, toldOutside)
	assert.Equal(t, runSettingsOf(t, s, msg.RunID), runSettingsOf(t, s, subagentRuns(t, s.db, msg.RunID)[0].id))
}

// A set of the parent between the Agent tool's reads and the subagent's insert is
// what the subagent's row, its brief and what it is next told say: outside, or
// back in with the folders read afresh.
func TestASubagentsBriefSaysWhatItsInsertRead(t *testing.T) {
	t.Parallel()

	for name, in := range map[string]bool{"its parent leaves": false, "its parent comes in": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := startServiceWithAgent(t, &commandTool{name: "sh"})
			code := filepath.Join(grantable(t, s), "code")
			s.sandboxState = withNetwork
			c := seedChat(t, s.db, aChat("1", time.Now()))
			grantFolder(t, s.grants, c.ID, code, foldercheck.Read)
			patchSandbox(t, s, c.ID, SandboxSettingsPatch{Enabled: new(!in)})
			var once sync.Once
			s.onFoldersRead = func() {
				// A send and a notice turn read theirs with no turn on the chat.
				tn := s.turnOf(c.ID)
				if tn == nil {
					return
				}
				once.Do(func() {
					run := tn.runID
					patchRunSandbox(t, s, run, SandboxSettingsPatch{Enabled: &in})
					_, err := s.SetRunPermissionMode(context.Background(), run, permissions.ModeReadOnly)
					assert.NoError(t, err)
				})
			}
			fakeOf(s).SetToolCalls(agentCall("Look."))
			looker := subagentFake(s, "Look.")
			looker.SetToolCalls(commandCall)

			msg := send(t, s, &c.ID, "1", "look")
			awaitSettled(t, s, c.ID, msg.ID)
			if !in {
				_, asked := awaitCall(t, s, c.ID, msg.ID, "sh", ToolCallAwaitingApproval)
				approve(t, s, asked.Approval.ID, true)
			}
			awaitTasks(t, s, c.ID)

			runs := subagentRuns(t, s.db, msg.RunID)
			require.Len(t, runs, 1)
			want := RunSettings{Sandbox: SandboxSettings{Enabled: in}, PermissionMode: permissions.ModeReadOnly}
			assert.Equal(t, want, runSettingsOf(t, s, runs[0].id))
			brief := looker.Requests()[0].Messages[0].Blocks[0].Text
			assert.Equal(t, in, strings.Contains(brief, `"commands":"sandboxed"`))
			path, err := json.Marshal(code)
			require.NoError(t, err)
			assert.Equal(t, in, strings.Contains(brief, string(path)))
			assert.Empty(t, sectionsTold(t, looker), "nothing to correct at its next model call")
		})
	}
}

// An Agent call whose parent's run is gone starts nothing.
func TestASubagentOfAGoneRunIsNotStarted(t *testing.T) {
	t.Parallel()

	s := startServiceWithAgent(t)
	c := seedChat(t, s.db, aChat("1", time.Now()))
	tn := &turn{runJournal: &runJournal{s: s, chatID: c.ID, runID: "gone", openTool: &toolCallEntry{}, target: fakeTarget(s)}}

	_, err := tn.Start(t.Context(), tools.Delegation{Prompt: "Look."})

	assert.ErrorIs(t, err, ErrRunGone)
	assert.Zero(t, tableCount(t, s.db, "agent_runs"))
}

// A subagent whose parent's row or folders cannot be read before its insert, in it
// or after the parent came into the sandbox is not started.
func TestASubagentWhoseSandboxCannotBeReadIsNotStarted(t *testing.T) {
	t.Parallel()

	dropFolders := func(t *testing.T, s *service, _ RunID) { exec(t, s.db, `DROP TABLE folder_grants`) }
	for name, tc := range map[string]struct {
		outside       bool
		before, after func(*testing.T, *service, RunID)
		want          string
	}{
		"its folders": {before: dropFolders, want: "folder_grants"},
		"its parent, in the insert": {
			after: func(t *testing.T, s *service, _ RunID) { exec(t, s.db, `DELETE FROM chats`) },
			want:  ErrRunGone.Error(),
		},
		"its folders, once its parent came in": {
			outside: true,
			after: func(t *testing.T, s *service, run RunID) {
				patchRunSandbox(t, s, run, SandboxSettingsPatch{Enabled: new(true)})
				dropFolders(t, s, run)
			},
			want: "folder_grants",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := startServiceWithAgent(t)
			grantable(t, s)
			s.sandboxState = withNetwork
			c := seedChat(t, s.db, aChat("1", time.Now()))
			run := startRun(t, s, c.ID)
			if tc.outside {
				patchRunSandbox(t, s, run, SandboxSettingsPatch{Enabled: new(false)})
			}
			if tc.before != nil {
				tc.before(t, s, run)
			}
			if tc.after != nil {
				s.onFoldersRead = func() { tc.after(t, s, run) }
			}
			tn := &turn{runJournal: &runJournal{s: s, chatID: c.ID, runID: run, openTool: &toolCallEntry{}, target: fakeTarget(s)}}

			_, err := tn.Start(t.Context(), tools.Delegation{Prompt: "Look."})

			assert.ErrorContains(t, err, tc.want)
			assert.Zero(t, tableCount(t, s.db, "background_tasks"))
		})
	}
}

// A run knows what it was last told, which its tools' results are read against:
// the sandbox of the section it was sent, network only where it can be had.
func TestARunKnowsTheSandboxItWasTold(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		state sandbox.State
		chat  SandboxSettings
		want  session.Sandbox
		ok    bool
	}{
		"in, with network":           {withNetwork, SandboxSettings{Enabled: true, Capabilities: SandboxCapabilities{FullNetwork: true}}, session.Sandbox{Enabled: true, Capabilities: session.SandboxCapabilities{FullNetwork: true}}, true},
		"in, network unavailable":    {sandbox.State{Available: true}, SandboxSettings{Enabled: true, Capabilities: SandboxCapabilities{FullNetwork: true}}, session.Sandbox{Enabled: true}, true},
		"outside":                    {withNetwork, SandboxSettings{Capabilities: SandboxCapabilities{FullNetwork: true}}, session.Sandbox{}, true},
		"no sandbox on this machine": {sandbox.State{}, inSandbox, session.Sandbox{}, false},
	} {
		s := &service{sandboxState: tc.state}
		state := sandboxState{sandbox: tc.chat}
		got, ok := s.newBriefing("", "", "", s.withSandbox("", state), tc.chat).told()
		assert.Equal(t, tc.ok, ok, name)
		assert.Equal(t, tc.want, got, name)
	}
}

// A run whose sandbox or folders cannot be read tells the model nothing.
func TestAnUnreadSandboxTellsNothing(t *testing.T) {
	t.Parallel()

	s := startServiceWithAgent(t)
	grantable(t, s)
	s.sandboxState = withNetwork
	run := seedRun(t, s)
	exec(t, s.db, `DROP TABLE folder_grants`)
	for name, id := range map[string]RunID{"its row": newRunID(), "its folders": run} {
		b := s.newBriefing(id, ChatID(appdb.NewID()), "1", toldNetwork, SandboxSettings{Enabled: true, Capabilities: SandboxCapabilities{FullNetwork: true}})

		assert.Empty(t, b.update(t.Context()), name)
		told, ok := b.told()
		assert.True(t, ok, name)
		assert.Equal(t, session.Sandbox{Enabled: true, Capabilities: session.SandboxCapabilities{FullNetwork: true}}, told, name)
	}
}

// --- the folders of a send ---

// countingChecker counts the stored folders it checks.
type countingChecker struct {
	foldergrants.Checker
	checked atomic.Int32
}

func (c *countingChecker) CheckStoredFolder(ctx context.Context, path string, access foldercheck.Access) error {
	c.checked.Add(1)
	return c.Checker.CheckStoredFolder(ctx, path, access)
}

// A chat outside the sandbox has no folder checked on disk as a send starts, a
// create's included.
func TestASendOutsideTheSandboxChecksNoFolder(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	home := grantable(t, s)
	c := seedChat(t, s.db, aChat("1", time.Now()))
	patchSandbox(t, s, c.ID, SandboxSettingsPatch{Enabled: new(false)})
	checks := &countingChecker{Checker: s.settings}
	s.grants = grantsOn(t, s.db, checks, true)
	grantFolder(t, s.grants, "", filepath.Join(home, "code"), foldercheck.Read)
	made := checks.checked.Load()

	sendAndSettle(t, s, &c.ID, "1", "1", "hi")
	msg, err := s.Send(t.Context(), nil, ModeChat, "1", "fake", "fake", "high", reqID("2"), "hi",
		SendContext{Sandbox: &SandboxSettingsPatch{Enabled: new(false)}, PermissionMode: permissions.ModeManual, SandboxDefaultsRevision: unwrittenDefaults})
	require.NoError(t, err)
	awaitSettled(t, s, msg.ChatID, msg.ID)

	assert.Equal(t, made, checks.checked.Load())
}

// A chat that comes into the sandbox as a send starts has its folders read then,
// and the question names them.
func TestASendReadsTheFoldersOfAChatThatComesIn(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	code := filepath.Join(grantable(t, s), "code")
	c := seedChat(t, s.db, aChat("1", time.Now()))
	patchSandbox(t, s, c.ID, SandboxSettingsPatch{Enabled: new(false)})
	grantFolder(t, s.grants, c.ID, code, foldercheck.Read)
	s.onFoldersRead = func() { patchSandbox(t, s, c.ID, SandboxSettingsPatch{Enabled: new(true)}) }

	sendAndSettle(t, s, &c.ID, "1", "1", "hi")

	path, err := json.Marshal(code)
	require.NoError(t, err)
	assert.Contains(t, newestContextOf(t, s, c.ID), string(path))
	assert.Len(t, questions(t, s, c.ID), 1)
}

// A command approved in the sandbox keeps its folders when its run leaves before
// it starts; one that reads the switch has none.
func TestAnApprovedCommandKeepsItsFolders(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	code := filepath.Join(grantable(t, s), "code")
	c := seedChat(t, s.db, aChat("1", time.Now()))
	grantFolder(t, s.grants, c.ID, code, foldercheck.Read)
	run := startRun(t, s, c.ID)
	sess := s.sessionFor(run, c.ID, c.ClusterID)
	s.sandboxState = withNetwork
	patchRunSandbox(t, s, run, SandboxSettingsPatch{Enabled: new(false)})

	folders, err := sess.SandboxedFolders(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []session.Folder{{Path: code, Access: foldercheck.Read}}, folders)
	assert.Empty(t, grantedFolders(t, sess))
}
