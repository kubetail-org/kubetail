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

package kubeconfig

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"k8s.io/client-go/tools/clientcmd/api"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
)

// recvWithContext receives configs until one holds name. An unlink-then-symlink
// leaves a moment with no kubeconfig, and a reload in it publishes the empty
// config first.
func recvWithContext(t *testing.T, ch <-chan *api.Config, name, what string) {
	t.Helper()
	deadline := time.After(testutil.Timeout)
	for {
		select {
		case cfg, ok := <-ch:
			if !ok {
				t.Fatalf("channel closed while waiting for %s", what)
			}
			if _, found := cfg.Contexts[name]; found {
				return
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// A dotfiles manager re-points the kubeconfig link when it switches profile.
// fsnotify's kqueue backend sees neither swap, so the link's directory has a watch
// of its own. The interval is an hour: only a notification explains the new
// config.
func TestARepointedSymlinkWakesThePoll(t *testing.T) {
	for _, tc := range []struct {
		name    string
		repoint func(t *testing.T, link, target string)
	}{
		{"by rename", func(t *testing.T, link, target string) {
			tmp := link + ".tmp"
			require.NoError(t, os.Symlink(target, tmp))
			require.NoError(t, os.Rename(tmp, link))
		}},
		// What `ln -sfn` does.
		{"by unlink then symlink", func(t *testing.T, link, target string) {
			require.NoError(t, os.Remove(link))
			require.NoError(t, os.Symlink(target, link))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, link, target := newSymlinkedService(t, time.Hour)
			start(t, w)

			sub := w.WatchConfigState()
			defer sub.Close()
			require.Contains(t, testutil.Recv(t, sub.Chan(), "the loaded config").Contexts, "prod")

			elsewhere := filepath.Join(filepath.Dir(filepath.Dir(target)), "other")
			require.NoError(t, os.MkdirAll(elsewhere, 0o700))
			moved := filepath.Join(elsewhere, "config")
			writeKubeconfig(t, moved, "work")

			tc.repoint(t, link, moved)
			recvWithContext(t, sub.Chan(), "work", "the config after re-pointing")
		})
	}
}
