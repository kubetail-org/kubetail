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
	"context"
	"fmt"
	"io/fs"
	"net"
	"slices"
	"time"

	"golang.org/x/net/http/httpproxy"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/agent/catalog"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/agent/chat"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/agent/monitor"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/agent/monitor/kubesignals"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/agent/monitor/kubetriage"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/lifecycle"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/cluster"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/cluster/clustercard"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/logs"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/memory"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/notifications"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/toolsettings"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/tools"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/tools/agent"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/tools/anthropicwebsearch"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/tools/bash"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/tools/edit"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/tools/kubequery"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/tools/logsread"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/tools/logsview"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/tools/logswatch"
	memorytool "github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/tools/memory"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/tools/read"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/tools/taskstop"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/tools/webfetch"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/tools/write"
)

// notificationsSweepEvery is how often read notifications past their retention
// are deleted. Retention counts in days, so an hour late deletes nothing early.
const notificationsSweepEvery = time.Hour

// buildAgent builds what a chat runs over: the memory, the tool box and its
// settings, the chat service, the notifications and the monitor.
func (b *builder) buildAgent(context.Context) error {
	rt, db, p := b.rt, b.rt.DB, b.paths

	var err error
	rt.Memory, err = memory.New(db)
	if err != nil {
		return err
	}
	rt.add("memory service", rt.Memory)

	// The file tools are fenced out of every one of Kubetail's directories.
	rt.Tools, err = chatTools(toolDeps{
		shell: rt.Bash, fenced: p.Bash.DeniedDirs, hidden: rt.Settings.Hidden, umask: b.cfg.UserUmask,
		memory: rt.Memory, clusters: rt.Cluster, logs: rt.Logs,
	})
	if err != nil { // coverage:ignore pathsOf always names Kubetail's folders
		return fmt.Errorf("fence Kubetail's directories: %w", err)
	}

	// Settings lists only the tools this machine's box holds.
	listed := slices.DeleteFunc(slices.Clone(catalog.ToolListings()), func(l toolsettings.Listing) bool { return !rt.Tools.Has(l.Name) })
	rt.ToolSettings, err = toolsettings.New(db, listed, time.Now)
	if err != nil { // coverage:ignore the statements prepare on the schema app.db was just migrated to
		return err
	}
	rt.add("tool settings", lifecycle.CloseFunc(rt.ToolSettings.Close))

	rt.Chat, err = chat.New(db, p.ChatsDir, p.MonitorDir, rt.LLM, clustercard.New(rt.Cluster), rt.Memory, rt.Tools, rt.Catalog, rt.SandboxState, rt.Settings, rt.FolderGrants, rt.CloudTargets)
	if err != nil {
		return err
	}
	rt.add("chat service", rt.Chat)

	rt.Notifications, err = notifications.New(db, notificationsSweepEvery)
	if err != nil { // coverage:ignore the statements prepare on the schema app.db was just migrated to
		return err
	}
	rt.add("notifications", rt.Notifications)

	// Kubernetes is the one integration: a target per cluster, read from its cache,
	// and triaged by a monitor run of the chat service.
	kube := kubesignals.Register(db, rt.Cluster)
	kube.Triager = kubetriage.New(rt.Chat, rt.LLM)
	rt.Monitor, err = monitor.New(db, rt.Notifications, kube)
	if err != nil { // coverage:ignore the statements prepare on the schema app.db was just migrated to, and the registration is fixed
		return err
	}
	rt.add("monitor", rt.Monitor)
	return nil
}

// toolDeps is what the tool box is built over.
type toolDeps struct {
	// shell is nil on a machine with no shell.
	shell *bash.Tool
	// fenced is Kubetail's directories, which the file tools stay out of.
	fenced []string
	// hidden answers what the sandbox keeps shut under a grant.
	hidden func() (never, shut []string)
	// umask is what a file Write makes for the user takes.
	umask    fs.FileMode
	memory   memory.Service
	clusters cluster.Service
	// logs is what LogsRead pages and LogsWatch follows.
	logs *logs.Service
	// now is the clock the search's prompt names the month by; nil is time.Now.
	now func() time.Time
}

// chatTools is the one box: bash where New found a shell, Read, Memory, Write, Edit
// and WebFetch on every machine, TaskStop for the tasks bash, Agent and LogsWatch
// start, then the provider's web search, then KubeQuery, LogsView, LogsRead and
// LogsWatch. WebFetch dials no local or private address
// but the proxy the environment names. The order is the preference within a kind:
// the first tool of a kind that a turn's target takes is the one it gets. A machine
// with no shell still reads the stored calls of bash, and still offers TaskStop,
// since its agents and watches are tasks.
func chatTools(d toolDeps) (tools.Box, error) {
	reader, err := read.New(d.hidden, d.fenced...)
	if err != nil {
		return tools.Box{}, err
	}
	writer, err := write.New(d.umask, d.hidden, d.fenced...)
	if err != nil { // coverage:ignore read.New accepted the same fence
		return tools.Box{}, err
	}
	editor, err := edit.New(d.hidden, d.fenced...)
	if err != nil { // coverage:ignore read.New accepted the same fence
		return tools.Box{}, err
	}
	fetcher := webfetch.New(webfetch.NewTransport(webfetch.Dialing{
		Resolver: net.DefaultResolver,
		Public:   webfetch.Public,
		Proxy:    httpproxy.FromEnvironment(),
	}), webfetch.FetchTimeout)
	now := d.now
	if now == nil {
		now = time.Now
	}
	search := anthropicwebsearch.New(now)
	memories := memorytool.New(d.memory)
	query := kubequery.New(d.clusters)
	views := logsview.New(d.clusters)
	reads := logsread.New(d.clusters, d.logs)
	watches := logswatch.New(d.clusters, d.logs)
	if d.shell == nil {
		return tools.NewBox([]tools.Tool{reader, memories, writer, editor, fetcher, taskstop.New(), agent.New(), search, query, views, reads, watches}, bash.Reader{}), nil
	}
	return tools.NewBox([]tools.Tool{d.shell, reader, memories, writer, editor, fetcher, taskstop.New(), agent.New(), search, query, views, reads, watches}), nil
}
