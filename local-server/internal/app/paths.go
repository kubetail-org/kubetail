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

	"github.com/kubetail-org/kubetail/local-server/internal/run/rundir"
	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/tools/bash"
)

// paths is every file and directory the Local Server keeps, each in the kind of
// directory it belongs to, grouped by the service that owns it. Each service
// is handed its own and names nothing else; each owner makes its own
// directories. A shipped path is never renamed or moved: nothing migrates the
// layout on upgrade, so it only grows (docs/persisted-data.md).
//
// The Local Server is the Local Server, and keeps its files in its own subfolder,
// `server/`, of the data and cache roots, which every Kubetail program
// shares; the runtime folder is flat, its names carrying the component.
//
//	<data>/server/                         what a user would lose
//	  server.lock                          app: held while a server runs; never deleted
//	  app.db                               app
//	  beehive.db                           cluster
//	  fingerprint-key.json                 cluster: the key a cache fingerprints redacted values under
//	  chats/<chat id>/                     chat: results/, tasks/, workspace/
//	  monitor/<cluster id>/                chat: a monitor's results/, workspace/, toolhome/
//	<cache>/server/                        what Kubetail rebuilds
//	  kube/<cache id>.db                   cluster: the mirror
//	  logs/<cache id>.db                   logs: the cache's log lines
//	  kubectl/<cluster id>/<server>/       bash: the kubectl cache
//	  tmp/<pid>-*/, tmp/<pid>.lock         app: a sandboxed run's TMPDIR, the Local Server's lock
//	<runtime>/                             what lives for a session
//	  server-<host pid>-<n>.sock           the host; one a killed Local Server left is swept at start
//	  shell/, shell-<dev id>/              bash: the snapshot, and Windows' scripts
//	  runs/<pid>-*/, runs/<pid>.lock       app: a run's kubeconfig and socket, the lock
//
// `server/` is made before the lock is taken, and each subfolder a service
// keeps its files in after it; each must be a folder, not a link
// (makeSubfolders). The fence stays on the roots, not on `server/`, so the
// places of the other components are shut too.
type paths struct {
	// ServerDirs are `server/` under the data and cache roots.
	ServerDirs []string
	LockFile   string
	AppDBFile  string
	ChatsDir   string
	MonitorDir string
	LogsDir    string
	Cluster    cluster.Paths
	Bash       bash.Paths
	// Runs is the app's: it sweeps them at start, and hands them to the bash
	// tool, which makes its folders there.
	Runs rundir.Paths
}

// shellDirName is the shell folder's name in the runtime folder, which every
// dev profile shares on Unix: each worktree's is its own, since a server
// empties its shell folder at start. It is a sibling of the plain `shell`,
// not inside it, which a plain dev Local Server empties.
func shellDirName(devID string) string {
	if devID == "" {
		return "shell"
	}
	return "shell-" + devID
}

func pathsOf(cfg Config) paths {
	runtime := cfg.Folders.Runtime
	data, cache := filepath.Join(cfg.Folders.Data, serverDirName), filepath.Join(cfg.Folders.Cache, serverDirName)
	// Every folder the layout names is fenced too: the host's config, state
	// and logs, the app folders that hold the kinds on macOS and Windows, and
	// a release's config (layout.Layout.Others).
	kubetail := []string{cfg.Folders.Data, cfg.Folders.Cache, runtime}
	for _, dir := range cfg.Folders.Layout.Dirs() {
		if !slices.Contains(kubetail, dir) {
			kubetail = append(kubetail, dir)
		}
	}
	p := paths{
		ServerDirs: []string{data, cache},
		LockFile:   filepath.Join(data, "server.lock"),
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

// serverDirName is the Local Server's subfolder of the data and cache roots.
const serverDirName = "server"
