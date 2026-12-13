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

//go:build !windows

package graph_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/graph"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb/appdbtest"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/foldercheck"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/settings"
)

// newFolderServer is a chat server on a machine with a sandbox, whose home is
// a fresh folder holding a never-readable .ssh and a code folder, and whose
// every run reads a folder of each group.
func newFolderServer(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	home := testutil.GrantableDir(t)
	for _, d := range []string{".ssh", "code", "var"} {
		require.NoError(t, os.MkdirAll(filepath.Join(home, d), 0o755))
	}
	store, err := settings.Open(appdbtest.Open(t))
	require.NoError(t, err)
	security := settings.NewService(store, func() foldercheck.Boundaries {
		return foldercheck.Boundaries{
			Never: []string{filepath.Join(home, ".ssh")},
			Open:  sandbox.FilePolicy{Read: []string{"/usr", filepath.Join(home, ".nvm"), "/opt/zsh"}, Deny: []string{filepath.Join(home, "var")}},
			Reads: sandbox.Reads{
				System: []string{"/usr"},
				Toolchains: []sandbox.ToolchainReads{
					{Name: "nvm", Folders: []string{filepath.Join(home, ".nvm")}, Read: []string{filepath.Join(home, ".nvm")}},
					{Name: "pyenv", Folders: []string{filepath.Join(home, ".pyenv")}, Read: []string{}},
				},
			},
			Home: home,
		}
	}, nil, nil, "")
	srv, _, _ := newChatServerOn(t, sandbox.State{Available: true}, security)
	return srv, home
}

// gqlResult is one response: its data, and its errors' messages and extensions.
type gqlResult struct {
	Data   map[string]any
	Errors []struct {
		Message    string
		Extensions map[string]any
	}
}

func post(t *testing.T, srv *httptest.Server, query string) gqlResult {
	t.Helper()
	body, err := json.Marshal(map[string]string{"query": query})
	require.NoError(t, err)
	raw := postGQL(t, srv.URL, string(body))
	var res gqlResult
	require.NoError(t, json.Unmarshal(raw, &res), "%s", raw)
	return res
}

// newChatOn sends a first question, so the server holds a chat, and answers
// its id.
func newChatOn(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	sent := mutate(t, srv, `mutation { chatSend(mode: Chat, clusterID: "1", sandboxDisabled: false, networkEnabled: false, networkThisTurn: false, sandboxDisabledThisTurn: false, providerID: "fake", modelID: "fake", effort: "high",
		requestID: "`+appdb.NewID()+`", content: "hi") { chatID } }`)
	return sent["chatSend"].(map[string]any)["chatID"].(string)
}

const folderFields = `{ id path access refusal }`

const grantsFields = `{ always ` + folderFields + ` chat ` + folderFields + ` }`

const boundariesFields = `{ never closed wide }`

const readsFields = `{ system toolchains { name folders read } }`

// A grant answers the grant it wrote, which passes its check; one of a folder
// granted already keeps its id and changes its access; a revoke answers true.
func TestFolderGrantAndRevoke(t *testing.T) {
	srv, home := newFolderServer(t)
	code := filepath.Join(home, "code")

	got := mutate(t, srv, `mutation { folderGrant(path: "`+code+`", access: Read) `+folderFields+` }`)
	first := got["folderGrant"].(map[string]any)
	assert.NotEmpty(t, first["id"])
	assert.Equal(t, code, first["path"])
	assert.Equal(t, "Read", first["access"])
	assert.Nil(t, first["refusal"])

	got = mutate(t, srv, `mutation { folderGrant(path: "`+code+`", access: Write) `+folderFields+` }`)
	again := got["folderGrant"].(map[string]any)
	assert.Equal(t, map[string]any{"id": first["id"], "path": code, "access": "Write", "refusal": nil}, again,
		"a grant in the same place changes its access")
	folders := firstFrame(t, srv.URL, `subscription { folderGrantsStateWatch `+grantsFields+` }`)["folderGrantsStateWatch"]
	assert.Equal(t, []any{again}, folders.(map[string]any)["always"])

	got = mutate(t, srv, `{ permissionSettingsGet { rules { id } } }`)
	assert.Empty(t, got["permissionSettingsGet"].(map[string]any)["rules"], "a folder grant is no rule")

	got = mutate(t, srv, `mutation { folderRevoke(id: "`+first["id"].(string)+`") }`)
	assert.Equal(t, true, got["folderRevoke"])
	res := post(t, srv, `mutation { folderRevoke(id: "`+first["id"].(string)+`") }`)
	require.Len(t, res.Errors, 1)
	assert.Equal(t, "KUBETAIL_RECORD_NOT_FOUND", res.Errors[0].Extensions["code"])
}

// The reads watch serves what every run reads in the boundaries' groups, and reads
// them again on each save of the PATH.
func TestSandboxReadsStateWatchFollowsThePath(t *testing.T) {
	srv, home := newFolderServer(t)
	resp := openSSESubscription(t, srv.URL, "", `subscription { sandboxReadsStateWatch `+readsFields+` }`)
	defer resp.Body.Close()
	events := sseEvents(t, resp)
	readsFrame := func() map[string]any {
		ev := testutil.Recv(t, events, "a sandboxReadsStateWatch frame")
		var payload struct {
			Data struct {
				Reads map[string]any `json:"sandboxReadsStateWatch"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal([]byte(ev.data), &payload), ev.data)
		return payload.Data.Reads
	}

	assert.Equal(t, map[string]any{
		"system": []any{"/usr"},
		"toolchains": []any{
			map[string]any{"name": "nvm", "folders": []any{filepath.Join(home, ".nvm")}, "read": []any{filepath.Join(home, ".nvm")}},
			map[string]any{"name": "pyenv", "folders": []any{filepath.Join(home, ".pyenv")}, "read": []any{}},
		},
	}, readsFrame())

	res := post(t, srv, `mutation { sandboxPathSet(value: "$PATH:~/code") { value } }`)
	require.Empty(t, res.Errors)
	assert.Equal(t, []any{"/usr"}, readsFrame()["system"])
}

// The grants never wait on the disk scan of what every run reads, so a stalled
// mount, which fails that scan, never hides them: neither the grants watch
// nor a grant or revoke runs it. The boundaries' snapshot is taken once.
func TestTheGrantsNeverReadWhatEveryRunReads(t *testing.T) {
	home := testutil.GrantableDir(t)
	code := filepath.Join(home, "code")
	require.NoError(t, os.MkdirAll(code, 0o755))
	store, err := settings.Open(appdbtest.Open(t))
	require.NoError(t, err)
	var reads atomic.Int32
	security := settings.NewService(store, func() foldercheck.Boundaries {
		reads.Add(1)
		return foldercheck.Boundaries{Reads: sandbox.Reads{System: []string{"/usr"}}, Home: home}
	}, nil, nil, "")
	srv, _, _ := newChatServerOn(t, sandbox.State{Available: true}, security)

	got := mutate(t, srv, `mutation { folderGrant(path: "`+code+`", access: Read) { id } }`)
	id := got["folderGrant"].(map[string]any)["id"].(string)
	mutate(t, srv, `mutation { folderGrant(path: "`+code+`", access: Write) { id } }`)
	firstFrame(t, srv.URL, `subscription { folderGrantsStateWatch `+grantsFields+` }`)
	mutate(t, srv, `mutation { folderRevoke(id: "`+id+`") }`)
	assert.Equal(t, int32(1), reads.Load(), "the snapshot alone")

	firstFrame(t, srv.URL, `subscription { sandboxReadsStateWatch `+readsFields+` }`)
	assert.Equal(t, int32(2), reads.Load())
}

// A mount stalled since launch leaves no boundaries' snapshot, so the lists drawn
// from it are unknown, null; the stored grants still go out on their own
// watch, each refused as unchecked, and one can be removed. The reads watch, which needs the boundaries,
// ends with its reason. It waits out DiskTimeout, the bound a stalled read
// has, once: a read that finds the stuck one past it fails at once.
func TestAStoredGrantOutlivesABoundariesTimeout(t *testing.T) {
	store, err := settings.Open(appdbtest.Open(t))
	require.NoError(t, err)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	security := settings.NewService(store, func() foldercheck.Boundaries {
		<-release
		return foldercheck.Boundaries{}
	}, nil, nil, "")
	srv, db, _ := newChatServerOn(t, sandbox.State{Available: true}, security)
	_, err = db.Write.Exec(`INSERT INTO folder_grants (id, chat_id, folder, access, created_at) VALUES ('stored', NULL, '/home/me/code', 'read', 0)`)
	require.NoError(t, err)

	folders := firstFrame(t, srv.URL, `subscription { folderGrantsStateWatch `+grantsFields+` }`)["folderGrantsStateWatch"].(map[string]any)
	always := folders["always"].([]any)
	require.Len(t, always, 1)
	assert.Equal(t, "/home/me/code", always[0].(map[string]any)["path"])
	assert.NotNil(t, always[0].(map[string]any)["refusal"])
	boundaries := firstFrame(t, srv.URL, `subscription { folderBoundariesStateWatch `+boundariesFields+` }`)["folderBoundariesStateWatch"]
	assert.Equal(t, map[string]any{"never": nil, "closed": nil, "wide": nil}, boundaries)

	got := mutate(t, srv, `mutation { folderRevoke(id: "`+always[0].(map[string]any)["id"].(string)+`") }`)
	assert.Equal(t, true, got["folderRevoke"])

	resp := openSSESubscription(t, srv.URL, "", `subscription { sandboxReadsStateWatch `+readsFields+` }`)
	defer resp.Body.Close()
	ev := testutil.Recv(t, sseEvents(t, resp), "the failure frame")
	assert.Contains(t, ev.data, `"subscriptionFailed":true`)
	assert.Contains(t, ev.data, "read what every sandboxed run reads")
}

func TestAChatsFolderGrantIsListedAndRemoved(t *testing.T) {
	srv, home := newFolderServer(t)
	code := filepath.Join(home, "code")
	chat := newChatOn(t, srv)

	got := mutate(t, srv, `mutation { chatFolderGrant(chatID: "`+chat+`", path: "`+code+`", access: Read) `+folderFields+` }`)
	granted := got["chatFolderGrant"].(map[string]any)
	id := granted["id"].(string)
	assert.Equal(t, map[string]any{"id": id, "path": code, "access": "Read", "refusal": nil}, granted)

	got = mutate(t, srv, `{ chatPermissionRulesGet(chatID: "`+chat+`") { id } }`)
	assert.Equal(t, []any{}, got["chatPermissionRulesGet"], "a folder grant is no rule")
	folders := firstFrame(t, srv.URL, `subscription { folderGrantsStateWatch(chatID: "`+chat+`") `+grantsFields+` }`)["folderGrantsStateWatch"]
	assert.Equal(t, []any{granted}, folders.(map[string]any)["chat"], "the chat's folders are listed for it")
	assert.Empty(t, folders.(map[string]any)["always"])

	res := post(t, srv, `mutation { folderRevoke(id: "`+id+`") }`)
	require.Len(t, res.Errors, 1)
	assert.Equal(t, "KUBETAIL_RECORD_NOT_FOUND", res.Errors[0].Extensions["code"], "a chat's grant is no always one")
	got = mutate(t, srv, `mutation { chatFolderRevoke(chatID: "`+chat+`", id: "`+id+`") }`)
	assert.Equal(t, true, got["chatFolderRevoke"])
	for name, query := range map[string]string{
		"an unknown id":  `mutation { chatFolderRevoke(chatID: "` + chat + `", id: "` + id + `") }`,
		"a deleted chat": `mutation { chatFolderRevoke(chatID: "` + appdb.NewID() + `", id: "` + id + `") }`,
		"a chat's grant": `mutation { chatFolderGrant(chatID: "` + appdb.NewID() + `", path: "` + code + `", access: Read) { id } }`,
	} {
		res := post(t, srv, query)
		require.Len(t, res.Errors, 1, name)
		assert.Equal(t, "KUBETAIL_RECORD_NOT_FOUND", res.Errors[0].Extensions["code"], name)
	}
}

// A chat's grant names its chat, and nothing widens it to every chat: the
// schema refuses a chat mutation with no chatID, the resolver an empty one,
// which foldergrants reads as the always grants, and an always mutation takes
// no chat. An always grant is never revoked through a chat either.
func TestAChatsFolderGrantNeverWidensToEveryChat(t *testing.T) {
	srv, home := newFolderServer(t)
	code, svc := filepath.Join(home, "code"), filepath.Join(home, "code", "svc")
	require.NoError(t, os.MkdirAll(svc, 0o755))
	chat := newChatOn(t, srv)
	got := mutate(t, srv, `mutation { folderGrant(path: "`+code+`", access: Read) { id } }`)
	alwaysID := got["folderGrant"].(map[string]any)["id"].(string)

	for name, query := range map[string]string{
		"a grant with no chatID":         `mutation { chatFolderGrant(path: "` + svc + `", access: Write) { id } }`,
		"a grant with a null one":        `mutation { chatFolderGrant(chatID: null, path: "` + svc + `", access: Write) { id } }`,
		"a revoke with no chatID":        `mutation { chatFolderRevoke(id: "` + alwaysID + `") }`,
		"an always grant naming a chat":  `mutation { folderGrant(chatID: "` + chat + `", path: "` + svc + `", access: Write) { id } }`,
		"an always revoke naming a chat": `mutation { folderRevoke(chatID: "` + chat + `", id: "` + alwaysID + `") }`,
	} {
		res := post(t, srv, query)
		require.NotEmpty(t, res.Errors, name)
		assert.Nil(t, res.Data, "%s: refused before it runs", name)
	}
	for name, query := range map[string]string{
		"a grant":  `mutation { chatFolderGrant(chatID: "", path: "` + svc + `", access: Write) { id } }`,
		"a revoke": `mutation { chatFolderRevoke(chatID: "", id: "` + alwaysID + `") }`,
	} {
		res := post(t, srv, query)
		require.Len(t, res.Errors, 1, name)
		assert.Equal(t, "KUBETAIL_RECORD_NOT_FOUND", res.Errors[0].Extensions["code"], "%s for an empty chatID", name)
	}

	folders := firstFrame(t, srv.URL, `subscription { folderGrantsStateWatch(chatID: "`+chat+`") `+grantsFields+` }`)["folderGrantsStateWatch"].(map[string]any)
	always := folders["always"].([]any)
	require.Len(t, always, 1, "no grant widened to every chat, and the always one kept")
	assert.Equal(t, alwaysID, always[0].(map[string]any)["id"])
	assert.Empty(t, folders["chat"])
}

// A grant for one cluster's chats is listed under its cluster, never under
// every cluster's, and is revoked only through its cluster. An empty clusterID
// is refused, never read as every cluster, and so is a cluster that is gone.
func TestAClustersFolderGrantIsListedAndRemoved(t *testing.T) {
	srv, home := newFolderServer(t)
	code := filepath.Join(home, "code")
	newChatOn(t, srv)

	got := mutate(t, srv, `mutation { folderGrant(path: "`+code+`", access: Read, clusterID: "1") `+folderFields+` }`)
	granted := got["folderGrant"].(map[string]any)
	id := granted["id"].(string)
	assert.Equal(t, map[string]any{"id": id, "path": code, "access": "Read", "refusal": nil}, granted)

	const clusterGrantsFields = `{ always ` + folderFields + ` cluster ` + folderFields + ` chat ` + folderFields + ` }`
	folders := firstFrame(t, srv.URL, `subscription { folderGrantsStateWatch(clusterID: "1") `+clusterGrantsFields+` }`)["folderGrantsStateWatch"].(map[string]any)
	assert.Equal(t, []any{granted}, folders["cluster"], "the cluster's folders are listed for it")
	assert.Empty(t, folders["always"])
	assert.Empty(t, folders["chat"])
	folders = firstFrame(t, srv.URL, `subscription { folderGrantsStateWatch `+clusterGrantsFields+` }`)["folderGrantsStateWatch"].(map[string]any)
	assert.Empty(t, folders["cluster"], "no cluster named lists none")

	for name, query := range map[string]string{
		"every cluster's revoke": `mutation { folderRevoke(id: "` + id + `") }`,
		"an empty clusterID":     `mutation { folderRevoke(id: "` + id + `", clusterID: "") }`,
		"another cluster":        `mutation { folderRevoke(id: "` + id + `", clusterID: "gone") }`,
		"a grant, empty":         `mutation { folderGrant(path: "` + code + `", access: Write, clusterID: "") { id } }`,
		"a grant, gone":          `mutation { folderGrant(path: "` + code + `", access: Write, clusterID: "gone") { id } }`,
	} {
		res := post(t, srv, query)
		require.Len(t, res.Errors, 1, name)
		assert.Equal(t, "KUBETAIL_RECORD_NOT_FOUND", res.Errors[0].Extensions["code"], name)
	}
	folders = firstFrame(t, srv.URL, `subscription { folderGrantsStateWatch(clusterID: "1") `+clusterGrantsFields+` }`)["folderGrantsStateWatch"].(map[string]any)
	assert.Equal(t, []any{granted}, folders["cluster"], "nothing refused wrote or revoked a grant")
	assert.Empty(t, folders["always"])

	got = mutate(t, srv, `mutation { folderRevoke(id: "`+id+`", clusterID: "1") }`)
	assert.Equal(t, true, got["folderRevoke"])
}

// grantsFrame is the first folderGrantsStateWatch frame on events whose always
// and chat lists hold always and chat grants: a state watch over two sources can say
// one thing twice, so a frame is never counted.
func grantsFrame(t *testing.T, events <-chan sseEvent, always, chat int) map[string]any {
	t.Helper()
	for {
		ev := testutil.Recv(t, events, "a folderGrantsStateWatch frame")
		var payload struct {
			Data struct {
				Grants map[string]any `json:"folderGrantsStateWatch"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal([]byte(ev.data), &payload), ev.data)
		grants := payload.Data.Grants
		if len(grants["always"].([]any)) == always && len(grants["chat"].([]any)) == chat {
			return grants
		}
	}
}

// The watch answers the folders on subscribe, and again after an always grant
// or revoke and after a write or revoke of the chat's own; one naming no chat
// follows the always grants alone.
func TestFolderGrantsStateWatchFollowsEveryGrant(t *testing.T) {
	srv, home := newFolderServer(t)
	code := filepath.Join(home, "code")
	chatID := newChatOn(t, srv)

	resp := openSSESubscription(t, srv.URL, "", `subscription { folderGrantsStateWatch(chatID: "`+chatID+`") `+grantsFields+` }`)
	defer resp.Body.Close()
	events := sseEvents(t, resp)
	grantsFrame(t, events, 0, 0)

	unscoped := openSSESubscription(t, srv.URL, "", `subscription { folderGrantsStateWatch `+grantsFields+` }`)
	defer unscoped.Body.Close()
	alone := sseEvents(t, unscoped)
	grantsFrame(t, alone, 0, 0)

	got := mutate(t, srv, `mutation { folderGrant(path: "`+code+`", access: Read) { id } }`)
	alwaysID := got["folderGrant"].(map[string]any)["id"].(string)
	grantsFrame(t, events, 1, 0)
	grantsFrame(t, alone, 1, 0)

	got = mutate(t, srv, `mutation { chatFolderGrant(chatID: "`+chatID+`", path: "`+code+`", access: Write) { id } }`)
	chatGrantID := got["chatFolderGrant"].(map[string]any)["id"].(string)
	granted := grantsFrame(t, events, 1, 1)
	assert.Equal(t, "Write", granted["chat"].([]any)[0].(map[string]any)["access"])

	mutate(t, srv, `mutation { chatFolderRevoke(chatID: "`+chatID+`", id: "`+chatGrantID+`") }`)
	grantsFrame(t, events, 1, 0)

	mutate(t, srv, `mutation { folderRevoke(id: "`+alwaysID+`") }`)
	grantsFrame(t, events, 0, 0)
	grantsFrame(t, alone, 0, 0)
}

// boundariesFrame is the next folderBoundariesStateWatch frame on events.
func boundariesFrame(t *testing.T, events <-chan sseEvent) map[string]any {
	t.Helper()
	ev := testutil.Recv(t, events, "a folderBoundariesStateWatch frame")
	var payload struct {
		Data struct {
			Boundaries map[string]any `json:"folderBoundariesStateWatch"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(ev.data), &payload), ev.data)
	return payload.Data.Boundaries
}

// The boundaries watch answers the lists on subscribe, and again on each save of
// the PATH.
func TestFolderBoundariesStateWatchFollowsThePath(t *testing.T) {
	srv, home := newFolderServer(t)
	resp := openSSESubscription(t, srv.URL, "", `subscription { folderBoundariesStateWatch `+boundariesFields+` }`)
	defer resp.Body.Close()
	events := sseEvents(t, resp)
	first := boundariesFrame(t, events)
	assert.Equal(t, []any{filepath.Join(home, ".ssh")}, first["never"])
	assert.Equal(t, []any{filepath.Join(home, "var")}, first["closed"])
	assert.Contains(t, first["wide"], home)

	res := post(t, srv, `mutation { sandboxPathSet(value: "$PATH:~/code") { value } }`)
	require.Empty(t, res.Errors)
	assert.Equal(t, first, boundariesFrame(t, events))
}

// A grant or revoke, always or the chat's, reads no boundaries: the grants watch
// sends each, and the boundaries watch sends nothing after its first frame.
func TestAGrantOrRevokeReadsNoBoundaries(t *testing.T) {
	srv, home := newFolderServer(t)
	code := filepath.Join(home, "code")
	chatID := newChatOn(t, srv)
	boundariesResp := openSSESubscription(t, srv.URL, "", `subscription { folderBoundariesStateWatch `+boundariesFields+` }`)
	defer boundariesResp.Body.Close()
	boundaries := sseEvents(t, boundariesResp)
	boundariesFrame(t, boundaries)
	grantsResp := openSSESubscription(t, srv.URL, "", `subscription { folderGrantsStateWatch(chatID: "`+chatID+`") `+grantsFields+` }`)
	defer grantsResp.Body.Close()
	grants := sseEvents(t, grantsResp)
	grantsFrame(t, grants, 0, 0)

	got := mutate(t, srv, `mutation { folderGrant(path: "`+code+`", access: Read) { id } }`)
	alwaysID := got["folderGrant"].(map[string]any)["id"].(string)
	got = mutate(t, srv, `mutation { chatFolderGrant(chatID: "`+chatID+`", path: "`+code+`", access: Write) { id } }`)
	chatGrantID := got["chatFolderGrant"].(map[string]any)["id"].(string)
	grantsFrame(t, grants, 1, 1)
	mutate(t, srv, `mutation { chatFolderRevoke(chatID: "`+chatID+`", id: "`+chatGrantID+`") }`)
	mutate(t, srv, `mutation { folderRevoke(id: "`+alwaysID+`") }`)
	grantsFrame(t, grants, 0, 0)

	// A negative assertion: the grants watch has sent the last change, and a
	// boundaries read on any of them would have gone out with it.
	testutil.NoRecv(t, boundaries, 100*time.Millisecond, "a boundaries frame on a grant or revoke")
}

func TestAFolderRefusalCarriesItsReason(t *testing.T) {
	srv, home := newFolderServer(t)
	link := filepath.Join(home, "link")
	require.NoError(t, os.Symlink(filepath.Join(home, "code"), link))

	res := post(t, srv, `mutation { folderGrant(path: "`+link+`", access: Read) { id } }`)
	require.Len(t, res.Errors, 1)
	e := res.Errors[0]
	assert.Equal(t, "KUBETAIL_VALIDATION_ERROR", e.Extensions["code"])
	assert.Equal(t, "link", e.Extensions["rule"])
	assert.Equal(t, filepath.Join(home, "code"), e.Extensions["target"])
	assert.Equal(t, link+" is a link to "+filepath.Join(home, "code")+"; grant "+filepath.Join(home, "code")+" instead.", e.Message)

	res = post(t, srv, `mutation { folderGrant(path: "`+home+`", access: Write) { id } }`)
	require.Len(t, res.Errors, 1)
	assert.Equal(t, "Your home can be granted read-only.", res.Errors[0].Message)
	assert.Equal(t, "home", res.Errors[0].Extensions["rule"])
}

func TestARefusedFolderIsDrawnRefused(t *testing.T) {
	srv, home := newFolderServer(t)
	gone := filepath.Join(home, "gone")
	require.NoError(t, os.MkdirAll(gone, 0o755))
	mutate(t, srv, `mutation { folderGrant(path: "`+gone+`", access: Read) { id } }`)
	require.NoError(t, os.Remove(gone))

	folders := firstFrame(t, srv.URL, `subscription { folderGrantsStateWatch `+grantsFields+` }`)["folderGrantsStateWatch"]
	always := folders.(map[string]any)["always"].([]any)
	require.Len(t, always, 1)
	assert.Equal(t, "This folder does not exist.", always[0].(map[string]any)["refusal"])
}

func TestFolderGrantsAndBoundariesWithNoSandbox(t *testing.T) {
	srv := newChatServer(t)
	grants := firstFrame(t, srv.URL, `subscription { folderGrantsStateWatch `+grantsFields+` }`)["folderGrantsStateWatch"]
	assert.Equal(t, map[string]any{"always": []any{}, "chat": []any{}}, grants)
	boundaries := firstFrame(t, srv.URL, `subscription { folderBoundariesStateWatch `+boundariesFields+` }`)["folderBoundariesStateWatch"]
	assert.Equal(t, map[string]any{"never": []any{}, "closed": []any{}, "wide": []any{}}, boundaries)
	reads := firstFrame(t, srv.URL, `subscription { sandboxReadsStateWatch `+readsFields+` }`)["sandboxReadsStateWatch"]
	assert.Equal(t, map[string]any{"system": []any{}, "toolchains": []any{}}, reads)

	res := post(t, srv, `mutation { folderGrant(path: "/home/me/code", access: Read) { id } }`)
	require.Len(t, res.Errors, 1)
	assert.Equal(t, "KUBETAIL_VALIDATION_ERROR", res.Errors[0].Extensions["code"])
}

// A read of the grants that fails ends the watch with its reason, never empty
// lists, so the client reconnects.
func TestFolderGrantsFailWithTheirRead(t *testing.T) {
	home := testutil.GrantableDir(t)
	store, err := settings.Open(appdbtest.Open(t))
	require.NoError(t, err)
	security := settings.NewService(store, func() foldercheck.Boundaries { return foldercheck.Boundaries{Home: home} }, nil, nil, "")
	srv, db, _ := newChatServerOn(t, sandbox.State{Available: true}, security)
	chatID := newChatOn(t, srv)
	_, err = db.Write.Exec(`DROP TABLE folder_grants`)
	require.NoError(t, err)

	resp := openSSESubscription(t, srv.URL, "", `subscription { folderGrantsStateWatch(chatID: "`+chatID+`") { always { id } } }`)
	defer resp.Body.Close()
	ev := testutil.Recv(t, sseEvents(t, resp), "the failure frame")
	assert.Contains(t, ev.data, `"subscriptionFailed":true`)
	assert.Contains(t, ev.data, "read the folder grants")

	res := post(t, srv, `mutation { folderRevoke(id: "gone") }`)
	require.Len(t, res.Errors, 1)
	assert.NotEqual(t, "KUBETAIL_RECORD_NOT_FOUND", res.Errors[0].Extensions["code"], "a failed write is not a grant that is gone")
}

// sandboxPathServer is a server over a Service whose boundaries read open as every
// run's and whose home is home, its shell's last PATH open then closed, and
// whose refresh answers resolve; with no sandbox the Service has neither.
func sandboxPathServer(t *testing.T, available bool, resolve func(context.Context) ([]string, error)) (srv *httptest.Server, svc *settings.Service, db *appdb.DB, base string) {
	t.Helper()
	base = testutil.GrantableDir(t)
	for _, d := range []string{"open", "home/closed", "home/bin"} {
		require.NoError(t, os.MkdirAll(filepath.Join(base, d), 0o755))
	}
	db = appdbtest.Open(t)
	store, err := settings.Open(db)
	require.NoError(t, err)
	svc = settings.NewService(store, nil, nil, nil, "")
	if available {
		boundaries := func() foldercheck.Boundaries {
			return foldercheck.Boundaries{Open: sandbox.FilePolicy{Read: []string{filepath.Join(base, "open")}}, Home: filepath.Join(base, "home")}
		}
		svc = settings.NewService(store, boundaries, resolve, nil, "timeout")
		_, err := svc.SetShellPath(t.Context(), []string{filepath.Join(base, "open"), filepath.Join(base, "home/closed")})
		require.NoError(t, err)
	}
	srv = httptest.NewServer(graph.NewServer(context.Background(), &graph.Resolver{Settings: svc, SandboxState: sandbox.State{Available: available}}))
	t.Cleanup(srv.Close)
	return srv, svc, db, base
}

const sandboxPathFields = `{ value refusal folders { path origin target searched reason addable shared } }`

// The setting and each folder as a run judges it; a save answers the new
// setting, and a value that does not parse, or a refresh whose shell fails,
// is refused in the user's words.
func TestSandboxPathAnswersTheSettingAndItsFolders(t *testing.T) {
	srv, _, _, base := sandboxPathServer(t, true, func(context.Context) ([]string, error) {
		return nil, errors.New("no shell")
	})
	open, closed, bin := filepath.Join(base, "open"), filepath.Join(base, "home/closed"), filepath.Join(base, "home/bin")
	folder := func(path, origin string, searched, addable bool, reason any) map[string]any {
		return map[string]any{"path": path, "origin": origin, "target": path, "searched": searched, "reason": reason, "addable": addable, "shared": false}
	}

	res := post(t, srv, `{ sandboxPathGet `+sandboxPathFields+` sandboxPathFaultGet }`)
	require.Empty(t, res.Errors)
	path := res.Data["sandboxPathGet"].(map[string]any)
	assert.Equal(t, "$PATH", path["value"])
	assert.Nil(t, path["refusal"])
	assert.Equal(t, []any{
		folder(open, "Shell", true, false, nil),
		folder(closed, "Shell", false, true, "No sandboxed command reads this folder; type it into your PATH to include it."),
	}, path["folders"])
	assert.Equal(t, "timeout", res.Data["sandboxPathFaultGet"])

	got := mutate(t, srv, `mutation { sandboxPathSet(value: "~/bin:$PATH") `+sandboxPathFields+` }`)
	path = got["sandboxPathSet"].(map[string]any)
	assert.Equal(t, "~/bin:$PATH", path["value"])
	assert.Equal(t, folder(bin, "Typed", true, false, nil), path["folders"].([]any)[0])

	for query, message := range map[string]string{
		`mutation { sandboxPathSet(value: "bin") { value } }`: `"bin" is not a full path.`,
		`mutation { sandboxPathRefresh { value } }`:           "Your shell did not answer: no shell.",
	} {
		res := post(t, srv, query)
		require.Len(t, res.Errors, 1, query)
		assert.Equal(t, "KUBETAIL_VALIDATION_ERROR", res.Errors[0].Extensions["code"], query)
		assert.Equal(t, message, res.Errors[0].Message, query)
	}
	res = post(t, srv, `{ sandboxPathFaultGet }`)
	assert.Equal(t, "no shell", res.Data["sandboxPathFaultGet"], "the refresh's fault replaces the launch's")
}

// The account's shell is answered when another runs in its place, and null when
// it runs or no login shell does.
func TestSandboxUntrustedShellGetAnswersTheShellPassedOver(t *testing.T) {
	for name, tc := range map[string]struct {
		untrusted func(context.Context) string
		want      any
	}{
		"passed over":    {func(context.Context) string { return "/srv/fish/bin/fish" }, "/srv/fish/bin/fish"},
		"runs":           {func(context.Context) string { return "" }, nil},
		"no login shell": {nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(graph.NewServer(context.Background(), &graph.Resolver{UntrustedShell: tc.untrusted}))
			t.Cleanup(srv.Close)

			res := post(t, srv, `{ sandboxUntrustedShellGet }`)

			require.Empty(t, res.Errors)
			assert.Equal(t, tc.want, res.Data["sandboxUntrustedShellGet"])
		})
	}
}

// A machine with no sandbox answers the setting with no folders and no fault,
// and refuses every change.
func TestSandboxPathHasNoFoldersWithNoSandbox(t *testing.T) {
	srv, _, _, _ := sandboxPathServer(t, false, nil)

	res := post(t, srv, `{ sandboxPathGet `+sandboxPathFields+` sandboxPathFaultGet }`)
	require.Empty(t, res.Errors)
	assert.Equal(t, map[string]any{"value": "$PATH", "refusal": nil, "folders": []any{}}, res.Data["sandboxPathGet"])
	assert.Nil(t, res.Data["sandboxPathFaultGet"])
	for _, query := range []string{
		`mutation { sandboxPathSet(value: "$PATH") { value } }`,
		`mutation { sandboxPathRefresh { value } }`,
	} {
		res := post(t, srv, query)
		require.Len(t, res.Errors, 1, query)
		assert.Equal(t, "KUBETAIL_VALIDATION_ERROR", res.Errors[0].Extensions["code"], query)
	}
}

// A refused value is answered with its refusal and no folders.
func TestARefusedSandboxPathIsAnsweredWithItsRefusal(t *testing.T) {
	srv, _, db, _ := sandboxPathServer(t, true, nil)
	_, err := db.Write.Exec(`INSERT INTO settings (key, value, created_at, updated_at) VALUES ('sandbox.path', 'bin', 0, 0)`)
	require.NoError(t, err)

	res := post(t, srv, `{ sandboxPathGet `+sandboxPathFields+` }`)
	require.Empty(t, res.Errors)
	path := res.Data["sandboxPathGet"].(map[string]any)
	assert.Equal(t, `"bin" is not a full path.`, path["refusal"])
	assert.Equal(t, []any{}, path["folders"])
}

// A read that fails is the query's error; a save whose write took answers
// KUBETAIL_SAVED_UNREAD.
func TestASandboxPathReadThatFailsIsAnError(t *testing.T) {
	srv, _, db, _ := sandboxPathServer(t, true, nil)
	_, err := db.Write.Exec(`DROP TABLE shell_path`)
	require.NoError(t, err)

	res := post(t, srv, `{ sandboxPathGet { value } }`)
	require.Len(t, res.Errors, 1)
	res = post(t, srv, `mutation { sandboxPathSet(value: "/opt/bin") { value } }`)
	require.Len(t, res.Errors, 1)
	assert.Equal(t, "KUBETAIL_SAVED_UNREAD", res.Errors[0].Extensions["code"])
	assert.Contains(t, res.Errors[0].Message, "Your PATH was saved")
	var value string
	require.NoError(t, db.Read.QueryRow(`SELECT value FROM settings WHERE key = 'sandbox.path'`).Scan(&value))
	assert.Equal(t, "/opt/bin", value)
}

// The grants watch reads again on every read of the shell, unchanged PATH
// included, since new boundaries can change a grant's refusal; a PATH read that
// fails inside a grant's check ends it, never a frame of refused grants.
func TestTheFolderGrantsWatchFollowsThePath(t *testing.T) {
	srv, home := newFolderServer(t)
	code := filepath.Join(home, "code")
	mutate(t, srv, `mutation { folderGrant(path: "`+code+`", access: Read) { id } }`)
	resp := openSSESubscription(t, srv.URL, "", `subscription { folderGrantsStateWatch `+grantsFields+` }`)
	defer resp.Body.Close()
	events := sseEvents(t, resp)
	grantsFrame(t, events, 1, 0)

	res := post(t, srv, `mutation { sandboxPathSet(value: "$PATH:~/code") { value } }`)
	require.Empty(t, res.Errors)
	grantsFrame(t, events, 1, 0)
}

// A refresh whose shell answers stores its PATH and answers the setting over
// it.
func TestSandboxPathRefreshAnswersTheSetting(t *testing.T) {
	var answer []string
	srv, _, _, base := sandboxPathServer(t, true, func(context.Context) ([]string, error) { return answer, nil })
	bin := filepath.Join(base, "open/bin")
	require.NoError(t, os.MkdirAll(bin, 0o755))
	answer = []string{bin}

	got := mutate(t, srv, `mutation { sandboxPathRefresh `+sandboxPathFields+` }`)
	folders := got["sandboxPathRefresh"].(map[string]any)["folders"].([]any)
	require.Len(t, folders, 1)
	assert.Equal(t, bin, folders[0].(map[string]any)["path"])
	res := post(t, srv, `{ sandboxPathFaultGet }`)
	assert.Nil(t, res.Data["sandboxPathFaultGet"])
}
