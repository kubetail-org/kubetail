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

//go:build unix

// Package userenv reads the user's environment as their startup files set
// it, from the login shell their account names, in the sandbox where the
// machine has one. Resolve runs the shell once, in a scrubbed environment, and
// reads three things from it: the PATH the sandbox finds programs on; an
// allowlisted set of the environment, which a macOS GUI launch does not
// inherit from launchd: without it, kubeconfig `exec` credential plugins on
// the shell PATH are not found, and the ones that are run against the wrong
// identity; and the model-provider keys the caller names, which a GUI launch
// does not inherit either. Environ reads what the shell exports.
package userenv

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/shellexec"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/shellstartup"
)

// defaultTimeout bounds the whole resolution — spawn, read, kill, reap. A shell
// that answers ends it early, so the bound costs time only for a slow one, and a
// failure leaves macOS without the environment its credential plugins need. Long
// enough for startup files that do real work, short enough that a stalled one
// does not hold up the sidecar's READY line for long.
const defaultTimeout = 10 * time.Second

// marker delimits the PATH in the shell's stdout. It must begin with a letter:
// printf reads `\0` as the start of an octal escape, so a marker starting 0-7
// would be swallowed into it and vanish.
const marker = "kubetail_loginshell_v1"

// kind says what a variable's value is, and is the whole of the per-variable
// knowledge: a path is resolved, a list is split on `:` first, a plain value is
// copied through.
type kind int

const (
	plain kind = iota
	path
	pathList
)

type variable struct {
	name string
	kind kind
}

// imported is the allowlist, and it is the security boundary. We spawn credential
// plugins as children, so every name here is one a startup file can set inside
// them: deny by default, no prefix wildcards, and adding a row is a security
// change. The two SSL_CERT_* rows serve those children alone — Go reads them in
// crypto/x509/root_unix.go, which is not built on darwin, the one platform this
// runs on.
var imported = []variable{
	{"PATH", pathList},                       // finds the plugin binary
	{"KUBECONFIG", pathList},                 // which kubeconfig files exist at all
	{"AWS_PROFILE", plain},                   // which identity the plugin assumes
	{"AWS_REGION", plain},                    // which region it authenticates against
	{"AWS_DEFAULT_REGION", plain},            // the same, as the SDK's own spelling
	{"AWS_CONFIG_FILE", path},                // where those profiles are defined
	{"AWS_SHARED_CREDENTIALS_FILE", path},    // where their credentials are
	{"AWS_SDK_LOAD_CONFIG", plain},           // whether the profile file is read at all
	{"CLOUDSDK_CONFIG", path},                // gcloud's config, holding the active account
	{"CLOUDSDK_CORE_PROJECT", plain},         // which project gke-gcloud-auth-plugin targets
	{"CLOUDSDK_ACTIVE_CONFIG_NAME", plain},   // which gcloud configuration is active
	{"GOOGLE_CLOUD_PROJECT", plain},          // which project Vertex AI is signed in
	{"GOOGLE_CLOUD_LOCATION", plain},         // which Vertex AI location serves it
	{"GOOGLE_APPLICATION_CREDENTIALS", path}, // a service-account key
	{"AZURE_CONFIG_DIR", path},               // the Azure CLI's token cache
	{"HTTP_PROXY", plain},                    // reaching the API server from a corporate network
	{"HTTPS_PROXY", plain},                   // the same, for TLS
	{"NO_PROXY", plain},                      // a list, but not of paths
	{"http_proxy", plain},                    // Go's ProxyFromEnvironment honours both spellings
	{"https_proxy", plain},                   // the same
	{"no_proxy", plain},                      // the same
	{"SSL_CERT_FILE", path},                  // a private CA, for the plugins we spawn
	{"SSL_CERT_DIR", pathList},               // the same, as a directory list
	{"OLLAMA_HOST", plain},                   // where the user's Ollama daemon is; an endpoint, not a credential
}

// buildCommand builds the only thing the shell is asked to run, from imported,
// the caller's key names and constants and nothing else — no part of it comes
// from a kubeconfig, cluster data, or the socket. Both utilities are absolute
// because a builtin printf varies by shell, echo cannot emit a NUL, and looking
// either one up would search the very PATH we are here to replace. It parses
// unchanged under zsh, bash, and fish (whose `||` dates from 3.0).
//
// It frames the shell's own cwd, then one printenv per imported variable, then
// one per key, between markers. The cwd leads because a startup file may have
// changed it, and a relative value the shell reports means the directory it
// ended in. printenv exits 1 for an unset variable, so `|| true` stops a
// startup file's `set -e` from ending the run there.
func buildCommand(keys []string) string {
	var b strings.Builder
	b.WriteString(`/usr/bin/printf '\000` + marker + `\000'; /bin/pwd || true; `)
	printenv := func(name string) {
		b.WriteString(`/usr/bin/printf '\000` + marker + `\000'; `)
		b.WriteString(`/usr/bin/printenv ` + name + ` || true; `)
	}
	for _, v := range imported {
		printenv(v.name)
	}
	for _, key := range keys {
		printenv(key)
	}
	b.WriteString(`/usr/bin/printf '\000` + marker + `\000'`)
	return b.String()
}

// nuCommand is command's two frames in nushell: the cwd, then PATH, a list
// there, joined as the posix shells export it.
var nuCommand = `^/usr/bin/printf '\000` + marker + `\000'; ^/bin/pwd; ` +
	`^/usr/bin/printf '\000` + marker + `\000'; $env.PATH | str join ':' | print; ` +
	`^/usr/bin/printf '\000` + marker + `\000'`

// A shellKind is how a family of shells is asked: its arguments, how many
// frames its command prints, and what those frames answer for the keys asked.
type shellKind struct {
	args   []string
	frames int
	read   func(frames [][]byte, keys []string) (Result, bool)
}

// posix is every shell but nushell: fish parses the command too.
func posix(keys []string) shellKind {
	return shellKind{args: shellexec.InteractiveLogin(buildCommand(keys)), frames: 1 + len(imported) + len(keys), read: readPosix}
}

// nu reads env.nu, config.nu and login.nu under -c only as a login shell.
var nu = shellKind{args: []string{"-l", "-c", nuCommand}, frames: 2, read: readNu}

// kindOf is the kind shell is, read off its base name.
func kindOf(shell string, keys []string) shellKind {
	if filepath.Base(shell) == "nu" {
		return nu
	}
	return posix(keys)
}

// readPosix answers the PATH as exported, the allowlist resolved and the keys
// as the shell set them. It reports false for a PATH that is missing or
// resolves to nothing.
func readPosix(frames [][]byte, keys []string) (Result, bool) {
	a := answerOf(frames, keys)
	env, ok := resolveEnv(a.env, a.dir)
	if !ok {
		return Result{}, false
	}
	res := Result{Path: filepath.SplitList(a.env["PATH"]), Env: env, Keys: map[string]string{}}
	for _, key := range keys {
		if value, ok := a.env[key]; ok {
			res.Keys[key] = value
		}
	}
	return res, true
}

// readNu answers the PATH alone, since the allowlist and the keys are read
// from a posix shell's printenv. It reports false for an empty PATH.
func readNu(frames [][]byte, _ []string) (Result, bool) {
	path := string(frames[1])
	if path == "" {
		return Result{}, false
	}
	return Result{Path: filepath.SplitList(path), Env: map[string]string{}, Keys: map[string]string{}}, true
}

// maxOutputBytes caps each of the shell's two streams. Startup files are chatty,
// but not this chatty; past it we are reading something we do not understand.
const maxOutputBytes = 64 << 10

// What this package adds to shellexec's fallback reasons.
const (
	// ReasonUnsupportedShell is a shell Environ cannot ask: nushell runs no
	// posix command.
	ReasonUnsupportedShell = "unsupported shell"
	// Environ runs in the sandbox only.
	reasonNoSandbox = "no sandbox"
)

// Fault is a failed read, carrying exactly what the caller may log.
type Fault = shellexec.Fault

func fault(reason string) *Fault { return &Fault{Reason: reason, ExitCode: -1} }

// answer is what the shell reported: the directory it ended in, and the raw value
// of every variable it had set.
type answer struct {
	dir string
	env map[string]string
}

// Result is what Resolve's run of the login shell answered.
type Result struct {
	Path []string          // PATH as the shell exported it, split on ":", unfiltered
	Env  map[string]string // the imported allowlist, resolved; what the app sets on macOS
	// Keys is each key Resolve was asked for that the shell had set, by name,
	// as the shell gave it. They are secrets, and nothing sets them on the
	// process.
	Keys map[string]string
	// Shell is the login shell that answered.
	Shell string
}

// resolveThrough runs the login shell find answers once, through shells, and
// reads its PATH, the allowlist and the keys named. The deadline is ctx's.
func resolveThrough(ctx context.Context, shells *shellexec.Runner, find ShellLookup, keys []string) (Result, *Fault) {
	// Before the lookup, which can wait out the deadline for a shell that
	// would not run.
	if f := shells.CheckHome(); f != nil {
		return Result{}, f
	}
	shell, f := findShellOrTimeout(ctx, find)
	if f != nil {
		return Result{}, f
	}
	kind := kindOf(shell, keys)
	out, f := shells.Run(ctx, shellexec.Command{Shell: shell, Args: kind.args, Env: scrubbedEnv(shell, shells.Relocation()), Limit: maxOutputBytes, Done: func(buf []byte, _ int) bool {
		_, ok := parse(buf, kind.frames)
		return ok
	}})
	if f != nil {
		return Result{}, f
	}
	frames, _ := parse(out, kind.frames)
	res, ok := kind.read(frames, keys)
	if !ok {
		// The shell answered, but with a PATH that finds nothing.
		return Result{}, fault(shellexec.ReasonBadOutput)
	}
	res.Shell = shell
	return res, nil
}

// A ShellLookup finds the account's login shell: AccountShell, or a test's
// stand-in.
type ShellLookup func(ctx context.Context) (string, *Fault)

// findShellOrTimeout is find's answer, or a timeout when ctx ends first. Finding
// the shell stats the one the record names and reads the account, which can
// block on a dead network mount past any cancel. sandbox.Bounded runs it on a
// goroutine left behind when ctx ends, and holds one of its slots until the
// lookup returns, so lookups the user repeats cannot pile up blocked threads.
func findShellOrTimeout(ctx context.Context, find ShellLookup) (string, *Fault) {
	type found struct {
		shell string
		f     *Fault
	}
	a, err := sandbox.Bounded(ctx, func() (found, error) {
		shell, f := find(ctx)
		return found{shell, f}, nil
	})
	if err != nil {
		return "", fault(shellexec.ReasonTimeout)
	}
	return a.shell, a.f
}

// scrubbedEnv is the resolution's environment: the identity, locale and agent
// sockets copied from the process when set, and the rest fixed, PATH at the
// platform's login default, so no startup file sees the sidecar's variables and
// every launch resolves from the same start. The agent sockets are copied because
// a startup file that starts an agent when none is set would otherwise start one
// on every run, and the agent leaves the shell's session, so the kill misses it.
// A variable that moves the startup files is relocation's, the value the
// sandbox opened them by, so the shell looks there.
func scrubbedEnv(shell string, relocation shellstartup.Relocation) []string {
	env := []string{"SHELL=" + shell, "TERM=dumb", "DISABLE_AUTO_UPDATE=true", "PATH=" + shellexec.DefaultPath}
	for _, name := range copiedEnv {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}
	for _, name := range shellstartup.RelocatingVars {
		if value, ok := relocation[name]; ok {
			env = append(env, name+"="+value)
		}
	}
	return env
}

// copiedEnv is what scrubbedEnv copies from the process.
var copiedEnv = []string{
	"HOME", "USER", "LOGNAME", "TMPDIR", "LANG", "TZ",
	"SSH_AUTH_SOCK", "SSH_AGENT_PID", "GPG_AGENT_INFO", "XDG_RUNTIME_DIR",
}

// cut returns the n spans the shell printed between the markers, byte for
// byte. It reports false while the last marker has not arrived yet, so a
// caller reading a stream can keep going; out is the bytes read so far.
func cut(out []byte, n int) ([][]byte, bool) {
	delimiter := []byte("\x00" + marker + "\x00")
	_, rest, ok := bytes.Cut(out, delimiter)
	if !ok {
		return nil, false
	}
	spans := make([][]byte, 0, n)
	for range n {
		var span []byte
		span, rest, ok = bytes.Cut(rest, delimiter)
		if !ok {
			return nil, false
		}
		spans = append(spans, span)
	}
	return spans, true
}

// parse returns the n frames the shell printed between the markers, one
// utility's output each. It reports false while the last marker has not
// arrived yet, as cut does.
func parse(out []byte, n int) ([][]byte, bool) {
	frames, ok := cut(out, n)
	if !ok {
		return nil, false
	}
	for i, frame := range frames {
		// The utility's own trailing newline, and only that one: a value may
		// hold any byte but NUL, newlines included, so nothing further is
		// trimmed and nothing else is judged.
		frame = bytes.TrimSuffix(frame, []byte("\n"))
		// A NUL cannot come from either utility, so one here means the markers
		// framed something other than the payload we asked for.
		if bytes.IndexByte(frame, 0) >= 0 {
			return nil, false
		}
		frames[i] = frame
	}
	return frames, true
}

// answerOf reads a posix run's frames: the cwd first, then the raw value of
// each imported variable and each key it had set, keyed by name.
func answerOf(frames [][]byte, keys []string) answer {
	a := answer{dir: string(frames[0]), env: make(map[string]string, len(frames)-1)}
	names := make([]string, 0, len(frames)-1)
	for _, v := range imported {
		names = append(names, v.name)
	}
	names = append(names, keys...)
	for i, name := range names {
		// printenv prints nothing for an unset variable and `|| true` swallows
		// its status, so an empty frame is the shell saying it has no value.
		if frame := frames[i+1]; len(frame) > 0 {
			a.env[name] = string(frame)
		}
	}
	return a
}

// resolveEnv resolves each raw value by its kind and drops the ones left empty.
// It reports false for a PATH that is missing or resolves to nothing: installing
// that would leave the process unable to find any command at all, which is worse
// than the PATH launchd handed us.
func resolveEnv(raw map[string]string, dir string) (map[string]string, bool) {
	// A cwd the shell could not report is no base at all, and a relative entry
	// then passes through as the shell gave it.
	if !filepath.IsAbs(dir) {
		dir = ""
	}
	env := make(map[string]string, len(raw))
	for _, v := range imported {
		value, ok := raw[v.name]
		if !ok {
			continue
		}
		switch v.kind {
		case path:
			value = resolvePath(value, dir)
		case pathList:
			value = resolveList(value, dir)
		}
		if value == "" {
			continue
		}
		env[v.name] = value
	}
	if env["PATH"] == "" {
		return nil, false
	}
	return env, true
}

// resolvePath makes one path the shell reported meaningful outside it: the shell
// ran in dir, so a relative entry means the same thing joined to dir. It returns
// "" for a dropped entry. A leading `~` is answered first, because IsAbs says it
// is relative and joining would invent a path the shell never produced.
func resolvePath(value, dir string) string {
	switch {
	case value == "":
		return ""
	case strings.HasPrefix(value, "~"):
		return value
	case filepath.IsAbs(value), dir == "":
		return value
	default:
		// Prefixed rather than joined: filepath.Join cleans, and cleaning
		// `link/..` away lexically names a different file than the kernel would
		// resolve whenever link is a symlink.
		return strings.TrimSuffix(dir, "/") + "/" + value
	}
}

// resolveList resolves each `:`-separated entry and rejoins the survivors.
// Splitting is the list's business alone: a single path may legally contain a
// colon, so only the kind knows whether one is a separator.
func resolveList(value, dir string) string {
	var out []string
	for _, entry := range filepath.SplitList(value) {
		if resolved := resolvePath(entry, dir); resolved != "" {
			out = append(out, resolved)
		}
	}
	return strings.Join(out, string(filepath.ListSeparator))
}
