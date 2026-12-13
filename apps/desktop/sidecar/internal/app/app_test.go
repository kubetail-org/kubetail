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
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/grpc/authpb"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/app/layout"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/oskeyring/oskeyringtest"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/tools/bash"
)

// newTestApp builds an App backed by a kubeconfig with two contexts, then serves
// it over httptest (HTTP/1.1 for GraphQL/SSE, prior-knowledge h2c for gRPC —
// exactly the production split). It does NOT call Start(), so the cluster-cache coordinator
// never runs; the lifecycle surface is what's under test.
func newTestApp(t *testing.T) (*App, string) {
	t.Helper()
	dir := t.TempDir()
	kubeconfig := filepath.Join(dir, "kubeconfig")
	writeKubeconfig(t, kubeconfig, "context-A", "context-B")

	a, err := New(t.Context(), withDirs(t, Config{
		KubeconfigPath: kubeconfig,
	}))
	require.NoError(t, err)
	t.Cleanup(func() { _ = a.Close() })

	return a, kubeconfig
}

// withDirs gives a config the folders it leaves empty, from testFolders,
// and no cloud platform unless it brings one, so no test runs the machine's
// own gcloud.
func withDirs(t *testing.T, cfg Config) Config {
	t.Helper()
	f := testFolders(t)
	for _, dir := range []struct {
		dst  *string
		from string
	}{
		{&cfg.Folders.Data, f.Data}, {&cfg.Folders.Cache, f.Cache}, {&cfg.Folders.Runtime, f.Runtime},
	} {
		if *dir.dst == "" {
			*dir.dst = dir.from
		}
	}
	if cfg.Folders.Layout == (layout.Layout{}) {
		cfg.Folders.Layout = f.Layout
	}
	if cfg.cloudPlatforms == nil {
		cfg.cloudPlatforms = []bash.CloudPlatform{}
	}
	if cfg.Keyring == nil {
		cfg.Keyring = oskeyringtest.New()
	}
	return cfg
}

// writeKubeconfig writes a kubeconfig at path naming each context over one
// cluster and user.
func writeKubeconfig(t *testing.T, path string, contexts ...string) {
	t.Helper()
	var b strings.Builder
	b.WriteString("apiVersion: v1\nkind: Config\ncurrent-context: context-A\ncontexts:\n")
	for _, name := range contexts {
		fmt.Fprintf(&b, "- name: %s\n  context: {cluster: c, user: u}\n", name)
	}
	b.WriteString("clusters:\n- name: c\n  cluster: {server: https://example}\nusers:\n- name: u\n  user: {}\n")
	require.NoError(t, os.WriteFile(path, []byte(b.String()), 0o600))
}

// graphql POSTs one query to the app and returns the raw response.
func graphql(t *testing.T, srvURL, query string) string {
	t.Helper()
	raw, err := postGraphQL(srvURL, query)
	require.NoError(t, err)
	return raw
}

// postGraphQL is graphql answering its error, for a condition that runs off
// the test's goroutine.
func postGraphQL(srvURL, query string) (string, error) {
	body, _ := json.Marshal(map[string]string{"query": query})
	req, err := http.NewRequest(http.MethodPost, srvURL+"/graphql", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	return string(raw), err
}

// firstFrame opens subscription on the app and returns the data of its first
// frame: a state watch's value as it is now.
func firstFrame(t *testing.T, srvURL, subscription string) string {
	t.Helper()
	frames, closeFrames, err := subscribe(srvURL, subscription)
	require.NoError(t, err)
	defer closeFrames()
	return testutil.Recv(t, frames, "the first frame")
}

// clusterSnapshot is the cluster collection watch's snapshot, each cluster
// selecting id and selection, answering its error for a condition that runs off
// the test's goroutine.
func clusterSnapshot(srvURL, selection string) ([]json.RawMessage, error) {
	frames, closeFrames, err := subscribe(srvURL, `subscription { clusterCollectionWatch { type cluster { id `+selection+` } } }`)
	if err != nil {
		return nil, err
	}
	defer closeFrames()
	var clusters []json.RawMessage
	for data := range frames {
		var frame struct {
			Data struct {
				Watch struct {
					Type    string          `json:"type"`
					Cluster json.RawMessage `json:"cluster"`
				} `json:"clusterCollectionWatch"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(data), &frame); err != nil {
			return nil, err
		}
		if frame.Data.Watch.Type == "Bookmark" {
			return clusters, nil
		}
		clusters = append(clusters, frame.Data.Watch.Cluster)
	}
	return nil, errors.New("the watch ended before its Bookmark")
}

// subscribe opens subscription on the app and sends the data of each frame on
// frames until stop is called.
func subscribe(srvURL, subscription string) (frames <-chan string, stop func(), err error) {
	body, _ := json.Marshal(map[string]string{"query": subscription})
	req, err := http.NewRequest(http.MethodPost, srvURL+"/graphql", bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, nil, err
	}
	out := make(chan string)
	done := make(chan struct{})
	go func() {
		defer close(out)
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			if data, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
				select {
				case out <- data:
				case <-done:
					return
				}
			}
		}
		_ = sc.Err() // the stream ends when the test closes the body; the closed channel reports it
	}()
	return out, func() { close(done); _ = resp.Body.Close() }, nil
}

// startApp starts a and registers its stop.
func startApp(t *testing.T, a *App) {
	t.Helper()
	stop, err := a.Start(context.Background())
	require.NoError(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), testutil.Timeout)
		defer cancel()
		assert.NoError(t, stop(ctx))
	})
}

// The chat surface answers over the app's own handler: the composition root is the
// one place the resolver's chat service is set, and an unwired one panics rather
// than refusing. The id is well-formed, so the refusal is the lookup's.
func TestAppServesTheChatSurface(t *testing.T) {
	t.Parallel()

	a, err := New(t.Context(), withDirs(t, Config{}))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, a.Close()) })
	srv := httptest.NewServer(a)
	t.Cleanup(srv.Close)

	raw := graphql(t, srv.URL, `mutation { chatRename(id: "`+appdb.NewID()+`", title: "t") { id } }`)

	assert.Contains(t, raw, `"code":"KUBETAIL_RECORD_NOT_FOUND"`)
}

// The whole cluster lifecycle through the app: a context is imported, toggled, chatted
// under, and deleted once it has left the file. The mark tears the runtime and the
// chats down behind it, and the row goes last.
func TestAppTearsDownADeletedCluster(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "kubeconfig")
	writeKubeconfig(t, path, "context-A", "context-B")
	a, err := New(t.Context(), withDirs(t, Config{KubeconfigPath: path, Folders: layout.Folders{Data: dir}, AddFake: true}))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, a.Close()) })
	startApp(t, a)
	srv := httptest.NewServer(a)
	t.Cleanup(srv.Close)

	// converge bounds each wait: a file watcher, beehive's queue and the mirror's
	// pass sit between a write and its effect.
	const converge = 10 * time.Second
	clusterFor := func(contextName string) (id string, present bool, ok bool) {
		clusters, err := clusterSnapshot(srv.URL, `spec { source { kubeconfig { context } } } status { source { kubeconfig { isPresent } } }`)
		if err != nil {
			return "", false, false
		}
		for _, raw := range clusters {
			var c struct {
				ID   string `json:"id"`
				Spec struct {
					Source struct {
						Kubeconfig *struct {
							Context string `json:"context"`
						} `json:"kubeconfig"`
					} `json:"source"`
				} `json:"spec"`
				Status struct {
					Source struct {
						Kubeconfig *struct {
							IsPresent bool `json:"isPresent"`
						} `json:"kubeconfig"`
					} `json:"source"`
				} `json:"status"`
			}
			if json.Unmarshal(raw, &c) != nil {
				return "", false, false
			}
			if c.Spec.Source.Kubeconfig != nil && c.Spec.Source.Kubeconfig.Context == contextName {
				observed := c.Status.Source.Kubeconfig
				return c.ID, observed != nil && observed.IsPresent, true
			}
		}
		return "", false, false
	}

	var id string
	require.Eventually(t, func() bool {
		var present, ok bool
		id, present, ok = clusterFor("context-B")
		return ok && present
	}, converge, 10*time.Millisecond, "context-B imported and observed present")

	raw := graphql(t, srv.URL, `mutation { clusterSyncEnabledSet(id: "`+id+`", syncEnabled: false) { spec { syncEnabled } } }`)
	assert.Contains(t, raw, `"syncEnabled":false`)

	raw = graphql(t, srv.URL, `mutation { chatSend(mode: Chat, clusterID: "`+id+`", sandboxDisabled: false, networkEnabled: false, networkThisTurn: false, sandboxDisabledThisTurn: false, providerID: "fake", modelID: "fake", effort: "high", requestID: "`+appdb.NewID()+`", content: "hello") { chatID } }`)
	var sent struct {
		Data struct {
			ChatSend struct {
				ChatID string `json:"chatID"`
			} `json:"chatSend"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &sent), raw)
	chatID := sent.Data.ChatSend.ChatID
	require.NotEmpty(t, chatID, raw)

	// While the file still declares the context the delete is refused.
	raw = graphql(t, srv.URL, `mutation { clusterDelete(id: "`+id+`") }`)
	assert.Contains(t, raw, "KUBETAIL_CONFLICT")

	writeKubeconfig(t, path, "context-A")
	require.Eventually(t, func() bool {
		_, present, ok := clusterFor("context-B")
		return ok && !present
	}, converge, 10*time.Millisecond, "context-B observed absent")

	raw = graphql(t, srv.URL, `mutation { clusterDelete(id: "`+id+`") }`)
	assert.Contains(t, raw, `"clusterDelete":true`)
	assert.Contains(t, graphql(t, srv.URL, `mutation { clusterDelete(id: "`+id+`") }`), `"clusterDelete":true`, "a repeat")

	require.Eventually(t, func() bool {
		_, _, ok := clusterFor("context-B")
		return !ok
	}, converge, 10*time.Millisecond, "the row removed once the runtime and the chats are gone")
	assert.Contains(t, graphql(t, srv.URL, `mutation { chatRename(id: "`+chatID+`", title: "t") { id } }`), "KUBETAIL_RECORD_NOT_FOUND")
}

// The chat service is a part like the others: built by New, started and stopped
// with the app.
func TestAppStartsAndStopsWithTheChatService(t *testing.T) {
	t.Parallel()

	a, err := New(t.Context(), withDirs(t, Config{}))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, a.Close()) })

	require.GreaterOrEqual(t, partIndex(t, a, "chat service"), 0)

	stop, err := a.Start(t.Context())
	require.NoError(t, err)
	require.NoError(t, stop(t.Context()))
}

// With no OAuth config (the standalone/test default), the account surface is
// wired through composition but degraded: the auth state watch answers signed-out
// instead of panicking. This is also the canary that the composed App is a
// working http.Handler with the GraphQL surface wired through composition.
func TestAppAuthStateDegradesSignedOut(t *testing.T) {
	t.Parallel()

	a, _ := newTestApp(t)
	ts := httptest.NewServer(a)
	defer ts.Close()

	frame := firstFrame(t, ts.URL, `subscription { authStateWatch { authenticated identity { sub } } }`)
	assert.Contains(t, frame, `"identity":null`)
	assert.Contains(t, frame, `"authenticated":false`)
}

// TestAppShutdownEndsBothTransports pins main's shutdown order: with a live SSE
// subscription AND a live gRPC AuthStateWatch stream open, http.Server.Shutdown
// fires CancelStreams, both streams end cleanly, and Shutdown returns at once.
// Shutdown waits on the gRPC stream itself, so a stream left dangling would run
// it into its deadline.
func TestAppShutdownEndsBothTransports(t *testing.T) {
	t.Parallel()

	a, _ := newTestApp(t)
	ts := serveApp(t, a)
	ts.Config.RegisterOnShutdown(a.CancelStreams)

	// Live SSE subscription.
	sseReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/graphql", strings.NewReader(`{"query":"subscription { authStateWatch { authenticated } }"}`))
	sseReq.Header.Set("Content-Type", "application/json")
	sseReq.Header.Set("Accept", "text/event-stream")
	sseResp, err := http.DefaultClient.Do(sseReq)
	require.NoError(t, err)
	defer sseResp.Body.Close()
	buf := make([]byte, 1)
	_, err = sseResp.Body.Read(buf) // ensure the stream is established
	require.NoError(t, err)

	// Live gRPC AuthStateWatch stream over h2c on the same listener.
	conn, err := grpc.NewClient(strings.TrimPrefix(ts.URL, "http://"), grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	defer conn.Close()
	stream, err := authpb.NewAuthServiceClient(conn).AuthStateWatch(context.Background(), &authpb.AuthStateWatchRequest{})
	require.NoError(t, err)
	snap, err := stream.Recv()
	require.NoError(t, err)
	assert.False(t, snap.GetAuthenticated())

	grpcRecvErr := make(chan error, 1)
	go func() {
		_, e := stream.Recv()
		grpcRecvErr <- e
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	require.NoError(t, ts.Config.Shutdown(ctx))

	// The gRPC stream ended cleanly (OK trailers → EOF), not cut mid-flight.
	assert.ErrorIs(t, testutil.Recv(t, grpcRecvErr, "the gRPC Watch to end"), io.EOF)
}

// A folder under internal/ is a layer: an import between two folders points
// from right to left in this order. A new package goes in the folder its
// imports allow; a cross-folder import the other way reopens the ADR rather
// than adding the edge.
// → docs/adr/2026-10-07-sidecar-folders-are-layers.md
func TestInternalFoldersAreLayers(t *testing.T) {
	t.Parallel()

	const module = "github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/"
	order := []string{"lib", "appdb", "llm", "run", "services", "tools", "agent", "app"}
	rank := func(folder string) int {
		i := slices.Index(order, folder)
		require.NotEqual(t, -1, i, "folder %q is not in the layer order", folder)
		return i
	}
	folderOf := func(pkg string) string { return strings.SplitN(pkg, "/", 2)[0] }

	root := filepath.Join("..")
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
			return err
		}
		rel, err := filepath.Rel(root, path)
		require.NoError(t, err)
		src := folderOf(filepath.ToSlash(rel))
		f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		require.NoError(t, err, rel)
		for _, imp := range f.Imports {
			target, ok := strings.CutPrefix(strings.Trim(imp.Path.Value, `"`), module)
			if !ok {
				continue
			}
			dst := folderOf(target)
			if dst == src {
				continue
			}
			assert.Greater(t, rank(src), rank(dst), "%s imports %s: %s may not import %s", rel, target, src, dst)
		}
		return nil
	})
	require.NoError(t, err)
}
