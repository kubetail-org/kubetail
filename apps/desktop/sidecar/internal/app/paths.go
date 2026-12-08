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
	"path/filepath"
	"slices"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/rundir"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/cluster"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/tools/bash"
)

// paths is every file and directory the sidecar keeps, each in the kind of
// directory it belongs to, grouped by the service that owns it. Each service
// is handed its own and names nothing else; each owner makes its own
// directories. A shipped path is never renamed or moved: nothing migrates the
// layout on upgrade, so it only grows (docs/persisted-data.md).
//
//	<data>/                                what a user would lose
//	  sidecar.lock                         app: held while a sidecar runs; never deleted
//	  app.db                               app
//	  beehive.db                           cluster
//	  fingerprint-key.json                 cluster: the key a cache fingerprints redacted values under
//	  chats/<chat id>/                     chat: results/, tasks/, workspace/
//	  monitor/<cluster id>/                chat: a monitor's results/, workspace/, toolhome/
//	<cache>/                               what Kubetail rebuilds
//	  kube/<cache id>.db                   cluster: the mirror
//	  logs/<cache id>.db                   logs: the cache's log lines
//	  kubectl/<cluster id>/<server>/       bash: the kubectl cache
//	  tmp/<pid>-*/, tmp/<pid>.lock         app: a sandboxed run's or the login shell's TMPDIR, the sidecar's lock
//	<runtime>/                             what lives for a session
//	  kubetail-sidecar-<host pid>-<n>.sock   the host; one a killed sidecar left is swept at start
//	  shell/, shell-<dev id>/              bash: the snapshot, and Windows' scripts
//	  runs/<pid>-*/, runs/<pid>.lock       app: a run's kubeconfig and socket, the lock
//
// Each subfolder above that a service keeps its files in is made at start,
// and must be a folder, not a link (makeSubfolders).
type paths struct {
	LockFile   string
	AppDBFile  string
	ChatsDir   string
	MonitorDir string
	LogsDir    string
	Cluster    cluster.Paths
	Bash       bash.Paths
	// Runs is the app's: it sweeps them at start, and hands them to the bash
	// tool and the login shell, which make their folders there.
	Runs rundir.Paths
}

// shellDirName is the shell folder's name in the runtime folder, which every
// dev profile shares on Unix: each worktree's is its own, since a sidecar
// empties its shell folder at start. It is a sibling of the plain `shell`,
// not inside it, which a plain dev sidecar empties.
func shellDirName(devID string) string {
	if devID == "" {
		return "shell"
	}
	return "shell-" + devID
}

func pathsOf(cfg Config) paths {
	data, cache, runtime := cfg.Folders.Data, cfg.Folders.Cache, cfg.Folders.Runtime
	kubetail := []string{data, cache, runtime}
	// Every folder the layout names is fenced too: the host's config, state
	// and logs, and the app folders that hold the kinds on macOS and Windows.
	for _, dir := range cfg.Folders.Layout.Dirs() {
		if !slices.Contains(kubetail, dir) {
			kubetail = append(kubetail, dir)
		}
	}
	p := paths{
		LockFile:   filepath.Join(data, "sidecar.lock"),
		AppDBFile:  filepath.Join(data, "app.db"),
		ChatsDir:   filepath.Join(data, "chats"),
		MonitorDir: filepath.Join(data, "monitor"),
		LogsDir:    filepath.Join(cache, "logs"),
		Cluster: cluster.Paths{
			BeehiveDBFile:      filepath.Join(data, "beehive.db"),
			KubestoreDir:       filepath.Join(cache, "kube"),
			FingerprintKeyFile: filepath.Join(data, "fingerprint-key.json"),
		},
		Bash: bash.Paths{
			ShellDir:   filepath.Join(runtime, shellDirName(cfg.DevID)),
			KubectlDir: filepath.Join(cache, "kubectl"),
		},
		Runs: rundir.Paths{
			RunsDir: filepath.Join(runtime, "runs"),
			TmpDir:  filepath.Join(cache, "tmp"),
		},
	}
	p.Bash.DeniedDirs = kubetail
	p.Bash.Links = cfg.Folders.Links
	return p
}
