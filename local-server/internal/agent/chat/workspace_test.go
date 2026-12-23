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
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/appdb/appdbtest"
	"github.com/kubetail-org/kubetail/local-server/internal/llm"
	"github.com/kubetail-org/kubetail/local-server/internal/run/foldercheck"
	"github.com/kubetail-org/kubetail/local-server/internal/run/permissions"
	"github.com/kubetail-org/kubetail/local-server/internal/run/sandbox"
	"github.com/kubetail-org/kubetail/local-server/internal/run/session"
	"github.com/kubetail-org/kubetail/local-server/internal/services/settings"
	"github.com/kubetail-org/kubetail/local-server/internal/tools"
)

// A chat's first question tells the model its workspace's path, after the
// card, and the path is fixed for the chat, so the next question with nothing
// else changed carries no context block.
func TestTheContextNamesTheWorkspace(t *testing.T) {
	t.Parallel()

	s := serviceWithClusterCards(t, &stubClusterCards{card: "## Cluster\n\n```json\n{}\n```"})

	first := sendAndSettle(t, s, nil, "1", "1", "one")
	path, err := json.Marshal(tools.WorkspacePath(s.chatDir(first.ChatID)))
	require.NoError(t, err)
	context := newestContextOf(t, s, first.ChatID)
	assert.Contains(t, context, "## Cluster")
	assert.Contains(t, context, "## Workspace\n\n```json\n{\"path\":"+string(path)+"}\n```")

	sendAndSettle(t, s, &first.ChatID, "1", "2", "two")
	assert.Equal(t, []llm.BlockType{llm.BlockText}, blockTypes(t, questions(t, s, first.ChatID)[1]), "nothing changed")
}

// On a machine with a sandbox the context says where the chat's commands run,
// after the workspace, and says it again once the user switches the chat.
func TestTheContextSaysWhereCommandsRun(t *testing.T) {
	t.Parallel()

	s := serviceWithClusterCards(t, &stubClusterCards{card: "## Cluster\n\n```json\n{}\n```"})
	s.sandboxState = sandbox.State{Available: true, NetworkAvailable: true}

	first := sendAndSettle(t, s, nil, "1", "1", "one")
	context := newestContextOf(t, s, first.ChatID)
	sandboxed := "## Sandbox\n\n```json\n{\"commands\":\"sandboxed\",\"fullNetwork\":\"off\"}\n```"
	assert.Contains(t, context, sandboxed)
	assert.Greater(t, strings.Index(context, sandboxed), strings.Index(context, "## Workspace"), "after the workspace")

	patchSandbox(t, s, first.ChatID, SandboxSettingsPatch{Enabled: new(false)})
	sendAndSettle(t, s, &first.ChatID, "1", "2", "two")
	assert.Contains(t, newestContextOf(t, s, first.ChatID), "## Sandbox\n\n```json\n{\"commands\":\"outside\"}\n```")

	none := serviceWithClusterCards(t, &stubClusterCards{card: "## Cluster\n\n```json\n{}\n```"})
	msg := sendAndSettle(t, none, nil, "1", "1", "one")
	assert.NotContains(t, newestContextOf(t, none, msg.ChatID), "## Sandbox")
}

// withSandboxReplaced swaps the newest context's Sandbox section, which is
// always its last, and hands the context back unchanged when there is nothing
// to swap.
func TestWithSandboxReplacedSwapsTheLastSection(t *testing.T) {
	t.Parallel()

	s := &service{sandboxState: sandbox.State{Available: true, NetworkAvailable: true}}
	card := "## Cluster\n\n```json\n{}\n```"
	off, chat := sandboxState{sandbox: inSandbox}, sandboxState{sandbox: SandboxSettings{Enabled: true, Capabilities: SandboxCapabilities{FullNetwork: true}}}
	outside := sandboxState{sandbox: SandboxSettings{}}

	assert.Equal(t, s.withSandbox(card, outside), s.withSandboxReplaced(s.withSandbox(card, off), outside))
	assert.Equal(t, s.withSandbox(card, off), s.withSandboxReplaced(s.withSandbox(card, outside), off))
	assert.Equal(t, s.withSandbox(card, off), s.withSandboxReplaced(s.withSandbox(card, chat), off), "the network moved")
	assert.Equal(t, s.withSandbox(card, chat), s.withSandboxReplaced(s.withSandbox(card, chat), chat), "already says so")
	assert.Equal(t, s.withSandbox("", off), s.withSandboxReplaced(s.withSandbox("", chat), off), "the block's only section")
	assert.Equal(t, card, s.withSandboxReplaced(card, outside), "no section to swap")

	code := sandboxState{sandbox: inSandbox, folders: []session.Folder{{Path: "/home/me/code"}}}
	assert.Equal(t, s.withSandbox(card, code), s.withSandboxReplaced(s.withSandbox(card, off), code), "the folders changed")
	assert.Equal(t, s.withSandbox(card, off), s.withSandboxReplaced(s.withSandbox(card, code), off))
	assert.Equal(t, s.withSandbox("", off), s.withSandboxReplaced(s.withSandbox("", code), off), "a block of the section alone")

	none := &service{}
	assert.Equal(t, card, none.withSandboxReplaced(card, outside), "no sandbox on this machine")
}

// sandboxFieldsOf is the newest context's Sandbox section, decoded.
func sandboxFieldsOf(t *testing.T, s *service, chatID ChatID) map[string]string {
	t.Helper()
	context := newestContextOf(t, s, chatID)
	_, section, ok := strings.Cut(context, "## Sandbox\n\n```json\n")
	require.True(t, ok, context)
	var got map[string]string
	require.NoError(t, json.Unmarshal([]byte(strings.TrimSuffix(section, "\n```")), &got))
	return got
}

// The Sandbox section says the network a sandboxed chat's commands have: the
// chat's option, off, or none on this machine at all. Outside, it names none.
func TestTheContextSaysTheNetwork(t *testing.T) {
	t.Parallel()

	s := serviceWithClusterCards(t, &stubClusterCards{card: "## Cluster\n\n```json\n{}\n```"})
	s.sandboxState = sandbox.State{Available: true, NetworkAvailable: true}

	first := sendAndSettle(t, s, nil, "1", "1", "one")
	assert.Equal(t, "off", sandboxFieldsOf(t, s, first.ChatID)["fullNetwork"])

	patchSandbox(t, s, first.ChatID, networkPatch(true))
	sendAndSettle(t, s, &first.ChatID, "1", "2", "two")
	assert.Equal(t, "on", sandboxFieldsOf(t, s, first.ChatID)["fullNetwork"])

	patchSandbox(t, s, first.ChatID, SandboxSettingsPatch{Enabled: new(false)})
	sendAndSettle(t, s, &first.ChatID, "1", "3", "three")
	assert.Equal(t, map[string]string{"commands": "outside"}, sandboxFieldsOf(t, s, first.ChatID))

	none := serviceWithClusterCards(t, &stubClusterCards{card: "## Cluster\n\n```json\n{}\n```"})
	none.sandboxState = sandbox.State{Available: true, NetworkReason: "pasta not found"}
	msg := sendAndSettle(t, none, nil, "1", "1", "one")
	assert.Equal(t, "unavailable on this machine", sandboxFieldsOf(t, none, msg.ChatID)["fullNetwork"])
}

func TestTheSandboxSectionListsAtMostTwentyFolders(t *testing.T) {
	t.Parallel()

	s := &service{sandboxState: sandbox.State{Available: true}}
	var folders []session.Folder
	for i := range 22 {
		folders = append(folders, session.Folder{Path: fmt.Sprintf("/f/%02d", i), Access: []foldercheck.Access{foldercheck.Read, foldercheck.Write}[i%2]})
	}
	section := sectionOf(t, s.withSandbox("", sandboxState{sandbox: inSandbox, folders: folders}))
	assert.Len(t, section["read"], 10)
	assert.Len(t, section["readWrite"], 10)
	assert.EqualValues(t, 2, section["more"])
	assert.Equal(t, map[string]any{"commands": "outside"}, sectionOf(t, s.withSandbox("", sandboxState{sandbox: SandboxSettings{}, folders: folders})),
		"a chat outside the sandbox lists none")
	assert.Equal(t, map[string]any{"commands": "sandboxed", "fullNetwork": "unavailable on this machine"}, sectionOf(t, s.withSandbox("", sandboxState{sandbox: inSandbox})))
}

// sectionOf is the one section block holds, decoded.
func sectionOf(t *testing.T, block string) map[string]any {
	t.Helper()
	_, body, ok := strings.Cut(block, "```json\n")
	require.True(t, ok, block)
	var v map[string]any
	require.NoError(t, json.Unmarshal([]byte(strings.TrimSuffix(body, "\n```")), &v))
	return v
}

func TestTheContextListsTheGrants(t *testing.T) {
	t.Parallel()

	s := serviceWithClusterCards(t, &stubClusterCards{card: "## Cluster\n\n```json\n{}\n```"})
	home := grantable(t, s)
	code, svc := filepath.Join(home, "code"), filepath.Join(home, "code", "svc")
	grantFolder(t, s.grants, "", code, foldercheck.Read)
	seedFolderGrant(t, s.db, "", "gone", filepath.Join(home, "gone"), "read")

	first := sendAndSettle(t, s, nil, "1", "1", "one")
	context := newestContextOf(t, s, first.ChatID)
	_, last, _ := strings.Cut(context, "## Sandbox")
	assert.Equal(t, map[string]any{"commands": "sandboxed", "fullNetwork": "unavailable on this machine", "read": []any{code}, "readWrite": []any{}}, sectionOf(t, last),
		"a refused folder is left out")

	grantFolder(t, s.grants, first.ChatID, svc, foldercheck.Write)
	sendAndSettle(t, s, &first.ChatID, "1", "2", "two")
	_, last, _ = strings.Cut(newestContextOf(t, s, first.ChatID), "## Sandbox")
	assert.Equal(t, map[string]any{"commands": "sandboxed", "fullNetwork": "unavailable on this machine", "read": []any{code}, "readWrite": []any{svc}}, sectionOf(t, last),
		"the next question carries the grants as they are now")
}

// A send lists its chat's stored cluster's grants, never those of the cluster
// it names: only a create files under the send's cluster.
func TestTheContextListsTheChatsClustersGrants(t *testing.T) {
	t.Parallel()

	s := serviceWithClusterCards(t, &stubClusterCards{card: "## Cluster\n\n```json\n{}\n```"})
	home := grantable(t, s)
	prod, staging := filepath.Join(home, "prod"), filepath.Join(home, "staging")
	for _, d := range []string{prod, staging} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}
	grantClusterFolder(t, s.grants, "1", prod, foldercheck.Read)
	grantClusterFolder(t, s.grants, "2", staging, foldercheck.Read)

	first := sendAndSettle(t, s, nil, "1", "1", "one")
	_, last, _ := strings.Cut(newestContextOf(t, s, first.ChatID), "## Sandbox")
	assert.Equal(t, []any{prod}, sectionOf(t, last)["read"], "a create reads the cluster it files under")

	grantFolder(t, s.grants, "", filepath.Join(home, "code"), foldercheck.Read)
	sendAndSettle(t, s, &first.ChatID, "2", "2", "two")
	_, last, _ = strings.Cut(newestContextOf(t, s, first.ChatID), "## Sandbox")
	assert.Equal(t, []any{prod, filepath.Join(home, "code")}, sectionOf(t, last)["read"], "a send to a chat reads its own cluster's")
}

// The section names the cloud platforms the build and the run have whose switch is
// on, leaves the key out with none, and goes again when a switch changes.
func TestTheSandboxSectionNamesTheCloudPlatformsOn(t *testing.T) {
	t.Parallel()

	s := serviceWithClusterCards(t, &stubClusterCards{card: "## Cluster\n\n```json\n{}\n```"})
	s.sandboxState = sandbox.State{Available: true, NetworkAvailable: true}
	s.cloudTargets = []permissions.Target{permissions.AWS, permissions.GCP}
	c := aChat("1", time.Now())
	c.Sandbox.Capabilities = SandboxCapabilities{AWS: true, GCP: true, Azure: true}
	c = seedChat(t, s.db, c)

	first := sendAndSettle(t, s, &c.ID, "1", "1", "one")
	assert.Contains(t, newestContextOf(t, s, first.ChatID),
		"## Sandbox\n\n```json\n{\"cloud\":[\"aws\",\"gcp\"],\"commands\":\"sandboxed\",\"fullNetwork\":\"off\"}\n```",
		"a cloud platform the build lacks is not named")

	require.NoError(t, s.settings.SetCloudPlatformSwitch(t.Context(), permissions.AWS, false))
	sendAndSettle(t, s, &first.ChatID, "1", "2", "two")
	assert.Contains(t, newestContextOf(t, s, first.ChatID),
		"## Sandbox\n\n```json\n{\"cloud\":[\"gcp\"],\"commands\":\"sandboxed\",\"fullNetwork\":\"off\"}\n```")

	require.NoError(t, s.settings.SetCloudPlatformSwitch(t.Context(), permissions.GCP, false))
	sendAndSettle(t, s, &first.ChatID, "1", "3", "three")
	assert.Contains(t, newestContextOf(t, s, first.ChatID), "## Sandbox\n\n```json\n{\"commands\":\"sandboxed\",\"fullNetwork\":\"off\"}\n```")

	withGCP := SandboxSettings{Enabled: true, Capabilities: SandboxCapabilities{GCP: true}}
	off := sandboxState{sandbox: withGCP}
	on := sandboxState{sandbox: withGCP, cloudTargetsOn: []permissions.Target{permissions.GCP}}
	newest := s.withSandbox("## Cluster\n\n```json\n{}\n```", off)
	assert.NotEqual(t, newest, s.withSandboxReplaced(newest, on), "a switch that moved sends the section again")
	assert.Equal(t, newest, s.withSandboxReplaced(newest, sandboxState{sandbox: inSandbox, cloudTargetsOn: buildPlatforms}), "a cloud platform the run has off is not named")
}

// A send whose switches cannot be read names no cloud platform.
func TestTheSandboxSectionNamesNoCloudPlatformWhenTheSwitchesCannotBeRead(t *testing.T) {
	t.Parallel()

	s := serviceWithClusterCards(t, &stubClusterCards{card: "## Cluster\n\n```json\n{}\n```"})
	s.sandboxState = sandbox.State{Available: true, NetworkAvailable: true}
	s.cloudTargets = []permissions.Target{permissions.AWS}
	// The switches read from a file of their own, so the chat's own reads of
	// settings still answer.
	unread := appdbtest.Open(t)
	s.settings = settings.NewService(settingsStore(t, unread), nil, nil, nil, "")
	_, err := unread.Write.Exec(`DROP TABLE settings`)
	require.NoError(t, err)

	c := aChat("1", time.Now())
	c.Sandbox.Capabilities.AWS = true
	c = seedChat(t, s.db, c)

	sent := sendAndSettle(t, s, &c.ID, "1", "1", "one")
	assert.Contains(t, newestContextOf(t, s, sent.ChatID), "## Sandbox\n\n```json\n{\"commands\":\"sandboxed\",\"fullNetwork\":\"off\"}\n```")
}
