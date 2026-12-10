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

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/graph"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/agent/catalog"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/agent/chat"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/agent/monitor"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/lifecycle"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/oauth/browser"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/llm"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/permissions"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/cluster"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/connectors/aws"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/connectors/chatgpt"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/connectors/github"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/connectors/google"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/connectors/kubetailcloud"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/connectors/openrouter"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/envvars"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/foldergrants"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/kubeconfig"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/logs"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/memory"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/notifications"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/poke"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/providercredentials"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/settings"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/toolsettings"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/tools"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/tools/bash"
)

// Runtime is every service the sidecar builds, in build order: a constructor
// takes only fields above its own. Services never see the Runtime; each takes
// what it needs as arguments.
type Runtime struct {
	DB         *appdb.DB
	Poke       *poke.Service
	Kubeconfig *kubeconfig.Service
	Cluster    cluster.Service
	// Logs reads views' lines through the cluster service and owns each cluster
	// cache's log file, which the cluster service clears and removes with the cache.
	Logs *logs.Service
	// KubetailCloud is the Kubetail Cloud account's sign-in, which signs nothing.
	KubetailCloud *kubetailcloud.Service
	// ChatGPT is Sign in with ChatGPT, which signs the chatgpt provider.
	ChatGPT *chatgpt.Service
	// OpenRouter is the OpenRouter connector, which signs the openrouter row
	// over its keys while it is connected.
	OpenRouter *openrouter.Service
	// AWS is the AWS connector, whose credentials nothing uses yet.
	AWS *aws.Service
	// GitHub is the GitHub connector, whose token the sandbox's GitHub proxy
	// sends while it is connected.
	GitHub *github.Service
	// Google is the Google connector, which signs the google row.
	Google *google.Service
	// ProviderCredentials holds each provider's keys and signs every provider.
	ProviderCredentials *providercredentials.Service
	Catalog             catalog.Catalog
	LLM                 *llm.Service
	// EnvVars is the user's variables, which every command reads.
	EnvVars *envvars.Service
	// UntrustedShell is the account's login shell when another runs in its
	// place; nil where no login shell runs.
	UntrustedShell func(context.Context) string
	// ToolSettings is the user's settings of the model's tools.
	ToolSettings *toolsettings.Service
	// Bash is nil on a machine with no shell.
	Bash         *bash.Tool
	SandboxState sandbox.State
	// CloudTargets are the cloud platforms this build has, in Settings' order.
	CloudTargets []permissions.Target
	Settings     *settings.Service
	// FolderGrants is the folders the sandbox opens to a run, checked against
	// the boundaries Settings holds.
	FolderGrants *foldergrants.Service
	Memory       memory.Service
	Tools        tools.Box
	Chat         chat.Service
	// Notifications is what the app has to tell the user, which the monitor
	// inserts as each incident alerts.
	Notifications *notifications.Service
	// Monitor reads each integration's targets and records their incidents.
	Monitor *monitor.Monitor

	// parts is added to as each service is built, so start order is build order;
	// stop and close run in reverse, which is what keeps poke's hub open until its
	// subscribers have drained, and app.db open until every service over it has
	// closed.
	parts []lifecycle.Part
}

// add appends a part in build order.
func (rt *Runtime) add(name string, sc lifecycle.StartCloser) {
	rt.parts = append(rt.parts, lifecycle.Part{Name: name, StartCloser: sc})
}

// Close closes every part, newest first. Call it after the stop func Start
// returned, or on a runtime that never started.
func (rt *Runtime) Close() error {
	return lifecycle.CloseAll(rt.parts)
}

// resolver is the GraphQL resolver over the runtime's services.
func (rt *Runtime) resolver() *graph.Resolver {
	// A nil pointer in an interface is not a nil interface.
	var prober graph.ExecutableProber
	var console graph.SandboxConsole
	if rt.Bash != nil {
		prober, console = rt.Bash, rt.Bash
	}
	return &graph.Resolver{
		ClusterSvc:          rt.Cluster,
		ChatSvc:             rt.Chat,
		MemorySvc:           rt.Memory,
		LLMSvc:              rt.LLM,
		SandboxState:        rt.SandboxState,
		Auth:                rt.KubetailCloud,
		ChatGPT:             rt.ChatGPT,
		OpenRouter:          rt.OpenRouter,
		AWS:                 rt.AWS,
		GitHub:              rt.GitHub,
		Google:              rt.Google,
		ProviderCredentials: rt.ProviderCredentials,
		OpenURL:             browser.Open,
		Settings:            rt.Settings,
		FolderGrants:        rt.FolderGrants,
		EnvVars:             rt.EnvVars,
		UntrustedShell:      rt.UntrustedShell,
		ToolSettings:        rt.ToolSettings,
		Executables:         prober,
		Console:             console,
		Logs:                rt.Logs,
		CloudTargets:        rt.CloudTargets,
		Monitor:             rt.Monitor,
		Notifications:       rt.Notifications,
	}
}
