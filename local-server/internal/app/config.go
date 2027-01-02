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
	"io/fs"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/app/layout"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/oskeyring"
	"github.com/kubetail-org/kubetail/local-server/internal/llm"
	"github.com/kubetail-org/kubetail/local-server/internal/run/sandbox"
	"github.com/kubetail-org/kubetail/local-server/internal/tools/bash"
)

// defaultKeychainService is the OS-keychain service name used when
// Config.KeychainService is empty; deliberately frontend-neutral.
const defaultKeychainService = "Kubetail"

// Config is the subset of process configuration the composition root needs.
// main() resolves these from flags/env and hands them over.
type Config struct {
	// KubeconfigPath is an explicit kubeconfig path; empty uses clientcmd's
	// default-loading rules.
	KubeconfigPath string
	// Folders is where Kubetail keeps its files, from layout.ResolveFolders: the data
	// holds what a user would lose, the cache what Kubetail rebuilds, and the
	// runtime folder what lives for a session. Its layout is every folder of
	// Kubetail's on this platform, the host's included. Each is fenced, so a
	// grant of the home opens none of them.
	Folders layout.Folders
	// OAuthIssuerURL is Kubetail's OAuth issuer, whose discovery document names
	// the endpoints.
	OAuthIssuerURL string
	// OAuthClientID is the app's public (PKCE/loopback) client there.
	OAuthClientID string
	// GitHubClientID is Kubetail's GitHub OAuth App, a public client the device
	// flow signs in under. Empty refuses the GitHub connector's Connect.
	GitHubClientID string
	// GoogleClientID and GoogleClientSecret are Kubetail's Google client for
	// installed apps, whose secret Google requires and no installed app can keep
	// confidential. An empty id refuses the Google connector's Connect.
	GoogleClientID     string
	GoogleClientSecret string
	// Getenv reads the process environment once New has imported the login
	// shell's, for the Google Cloud project the Google connector's models run
	// in. main alone sets it (os.Getenv); nil reads nothing, so a test's app
	// sees none of the developer's project.
	Getenv func(string) string
	// googleProject is the project Getenv names and vertexBaseURL its Vertex AI
	// endpoint; build sets both, empty when there is none.
	googleProject string
	vertexBaseURL string
	// KeychainService is the OS-keychain service name for the connectors' tokens. Empty
	// uses defaultKeychainService; dev runs set a distinct name so dev and
	// release don't share a keychain entry.
	KeychainService string
	// LLMKeys is the model-provider key per provider id, for the keys the config
	// found set; with RunLoginShell, New adds each key the login shell sets that
	// is missing here. A saved key or a connector signs over it.
	LLMKeys map[string]string
	// LLMBaseURLs moves a listed provider's base URL, by provider id. Only a
	// debug build sets it; build adds Ollama's from OLLAMA_HOST.
	LLMBaseURLs map[string]string
	// ConnectorAuthURLs moves where a connector signs in, by its provider id:
	// an OAuth issuer, OpenRouter's or GitHub's auth origin, or AWS's sign-in.
	// Only a debug build sets it.
	ConnectorAuthURLs map[string]string
	// AddFake adds the fake to the catalog, last, so a dev run answers with no
	// key. Debug builds only.
	AddFake bool
	// Faults is KUBETAIL_FAULTS, the request failures every cluster connection
	// injects (docs/development-switches.md). Only a debug build sets it.
	Faults string
	// DevID is a worktree's dev ID, from --dev-id; empty for any other build.
	// It names the worktree's own shell folder in the shared runtime folder.
	DevID string
	// fake is a test's own fake, added as AddFake adds one, so the test can
	// stage its replies.
	fake *llm.Fake
	// cloudPlatforms, when a test sets them, stand in place of the build's.
	cloudPlatforms []bash.CloudPlatform
	// Keyring stands in for the OS keyring in every service; nil is the OS
	// keyring under KeychainService. A test sets it, so no test asks the real one.
	Keyring oskeyring.Keyring
	// HostVerified closes when the first verified host echoes its challenge. The OS
	// keyring reads no entry before then; nil reads at once.
	HostVerified <-chan struct{}
	// HostPID is the host's process, which a command's kill is refused against;
	// 0 when Local-Server was not told it.
	HostPID int
	// RunLoginShell runs the user's login shell: once in New, for its PATH, the
	// provider keys LLMKeys lacks and on macOS its environment, and for the
	// snapshot after Start. main alone sets
	// it, so no test spawns the developer's login shell.
	RunLoginShell bool
	// userEnvPath is a test's stand-in for the PATH the user's shell
	// answers, used while RunLoginShell is false.
	userEnvPath []string
	// newUserEnvSource is a test's stand-in for what builds New's source, so
	// RunLoginShell runs no real shell.
	newUserEnvSource func(findShell shellLookup) userEnvSource
	// probeSandbox is a test's stand-in for sandbox.Probe; nil for it.
	probeSandbox func(ctx context.Context) (*sandbox.Sandbox, sandbox.State, error)
	// findShell is a test's stand-in for the lookup of the account's shell;
	// nil for the account record's.
	findShell shellLookup
	// trustedShell is a test's stand-in for which shells may run outside the
	// sandbox; nil for sandbox.TrustedShell. A machine with no sandbox asks
	// neither.
	trustedShell func(shell string) bool
	// callDeadline is a test's stand-in for what starts a Bash call's
	// deadline, so the test fires the timeout; nil for time.After.
	callDeadline func(d time.Duration) <-chan time.Time
	// UserUmask is the umask the process started with, before main made it
	// owner-only: a file Write or a command makes for the user takes it.
	// Zero on Windows.
	UserUmask fs.FileMode
}
