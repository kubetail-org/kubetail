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

// Package bash is the tool that runs a command the model asks for on the user's
// machine, once the user approves it: in the user's shell, after a snapshot of
// their login profile, in the directory the call names or else the chat's
// workspace. It knows the shell's path and its own directories (Paths), and of
// the chat's cluster only its record and its kubectl cache, which a sandboxed
// run reads.
package bash

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/apimeta"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/realpath"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/safe"
	"github.com/kubetail-org/kubetail/local-server/internal/llm"
	"github.com/kubetail-org/kubetail/local-server/internal/run/outside"
	"github.com/kubetail-org/kubetail/local-server/internal/run/permissions"
	"github.com/kubetail-org/kubetail/local-server/internal/run/rundir"
	"github.com/kubetail-org/kubetail/local-server/internal/run/runproxy"
	"github.com/kubetail-org/kubetail/local-server/internal/run/sandbox"
	"github.com/kubetail-org/kubetail/local-server/internal/run/session"
	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/foldergrants"
	"github.com/kubetail-org/kubetail/local-server/internal/services/settings"
	"github.com/kubetail-org/kubetail/local-server/internal/tools"
)

var (
	_ tools.ApprovedRunner = (*Tool)(nil)
	_ tools.Bounded        = (*Tool)(nil)
)

//go:embed prompts/bash.md
var prompt string

// sandboxPrompt opens the section, under its heading, where there is a sandbox.
//
//go:embed prompts/sandbox.md
var sandboxPrompt string

// sandboxLinuxPrompt follows sandboxPrompt on Linux, whose sandbox refuses
// what a snap needs to start.
//
//go:embed prompts/sandbox_linux.md
var sandboxLinuxPrompt string

// description is the tool description the model reads with the schema: the
// reference's, adapted to what is true here.
//
//go:embed prompts/description.md
var description string

// inputSchema is the reference's, less dangerouslyDisableSandbox, plus workdir:
// whether a command leaves the sandbox is the user's switch, never the model's.
//
//go:embed prompts/schema.json
var inputSchema []byte

const (
	// DefaultTimeout is a call's bound when it names none, and MaxTimeout the
	// most it may ask for.
	DefaultTimeout = 120 * time.Second
	MaxTimeout     = 600 * time.Second
	// killGrace is how long a timed-out group has between SIGTERM and SIGKILL.
	killGrace = 5 * time.Second
	// The Workspace policy's limits. limitCPU is a process's CPU time per CPU:
	// no foreground process reaches it before the clock and the grace end the
	// run, so it binds only one that outlives them.
	limitCPU       = MaxTimeout + killGrace
	limitOpenFiles = 4096
	// callMargin puts the loop's bound on a call above the command's own and its
	// grace, covering pipeGrace and scheduling, so a timed-out command answers with
	// its own result rather than the loop's timeout refusal.
	callMargin = 5 * time.Second
)

// Name is the name bash is offered under.
const Name = "Bash"

// ContractName is the shape of the tool's stored calls, recorded on each row.
const ContractName tools.ContractName = "bash/v1"

var _ interface {
	tools.Custom
	tools.Gated
	tools.Bounded
} = (*Tool)(nil)

// sandboxer runs a command sandboxed: *sandbox.Sandbox, or a test's fake.
// Command's contract is sandbox.Sandbox.Command's, exec.CommandContext included.
type sandboxer interface {
	Command(ctx context.Context, r sandbox.Run) (*exec.Cmd, error)
	NetworkStatus() (available bool, reason string)
	NeedsResolver() bool
	System(home string) sandbox.System
	Never(home string) []string
	Confines() bool
	Port() (port int, listener *os.File, err error)
	CountedProcesses(internet bool) (int, error)
}

// Tool is a shell found on the machine. It is the tools.Gated a turn is offered.
type Tool struct {
	Reader
	// sandboxer runs a call in the machine's sandbox, nil where it has none. A
	// call runs through it unless the user switched its chat outside it.
	sandboxer sandboxer
	shell     string
	// kind is zsh or bash: which shell the wrapper and the prompt are written for.
	kind string
	// home is the user's home: what ~ in the workdir of a call outside the
	// sandbox names.
	home string
	// scripts holds the snapshot, and on Windows each command's script.
	scripts string
	// version is bash's major.minor, named in the prompt, or "" when it could
	// not be read or ctx ended first. Its first call runs bash, and every later
	// one waits for that run; nil for zsh.
	version  func(ctx context.Context) string
	platform string // runtime.GOOS, the prompt's Platform line
	// env is what Kubetail adds to a command's environment.
	env []string
	// clusterSvc is the cluster service, which a sandboxed run reads the chat's
	// cluster through.
	clusterSvc cluster.Service
	// cloud is the cloud platforms a sandboxed run may reach, and their
	// switches.
	cloud Cloud
	// runsDir and tmpDir are where a sandboxed run's own directory and its
	// TMPDIR are made, and kubectlDir where each cluster's kubectl cache is.
	runsDir, tmpDir, kubectlDir string
	// denied is Kubetail's own directories, which a sandboxed run cannot read.
	denied []string
	// links is each link Kubetail followed to them, whose folders no run writes.
	links []realpath.Link
	// pathList is the user's PATH setting expanded, read once at a sandboxed
	// run's start; nil for none.
	pathList func(context.Context) (settings.RunPath, error)
	// userEnv is the user's variables; nil for none. A sandboxed run reads
	// them at its start, a command outside the sandbox at its approval.
	userEnv UserEnv
	// umask is the one Local-Server started with, which wrapper sets; unused on
	// Windows.
	umask fs.FileMode

	// The profile snapshot every command outside the sandbox sources: its
	// path, "" while there is none, and ready, closed once it is written or
	// given up — nil for a tool whose snapshot was never started. snapTimeout
	// and snapLimit bound taking it.
	snapshot string
	ready    chan struct{}
	// snapCtx is the context StartSnapshot made, which its stop cancels;
	// snapMu guards it and the start that sets ready.
	snapMu      sync.Mutex
	snapCtx     context.Context
	snapTimeout time.Duration
	snapLimit   int
	// launch runs the login shell: launchDump, or a test's stand-in.
	launch func(ctx context.Context) (out []byte, reason string, code int)
	// onSnapshotWait runs as a call begins to wait on the snapshot: a test's
	// hook, nil in production.
	onSnapshotWait func()
	// statDir reads a command's directory before it starts: os.Stat, or a
	// test's stand-in.
	statDir func(name string) (os.FileInfo, error)
	// extraWritable is more a sandboxed run may write: a test's seam, nil in
	// production.
	extraWritable []string
	// trusted is which shells may run outside the sandbox, asked again before
	// each launch there, since shell can change while the tool lives; nil for
	// every shell.
	trusted func(shell string) bool
	// onRunDir runs once a sandboxed run's directory is made, before anything
	// is put in it: a test's hook, nil in production.
	onRunDir func(path string)
	// onScratchDir runs inside newScratchDir's bounded call once a scratch
	// directory is made, before its workspace: a test's hook, nil in
	// production.
	onScratchDir func(path string)
	// setupAfter starts a scratch run's setup bound: time.After when nil, or a
	// test's stand-in.
	setupAfter func(d time.Duration) <-chan time.Time
	// after starts a call's deadline: time.After, or a test's stand-in set by
	// SetCallDeadline.
	after func(d time.Duration) <-chan time.Time

	// folders is the folders a run that belongs to no chat reads: the cluster's
	// grants, then every cluster's, or every cluster's alone for "". Nil reads
	// none.
	folders func(context.Context, apimeta.ClusterID) ([]session.Folder, error)
	// probe is the tool probe's state (executableprobe.go).
	probe *executableProbe
	// console is the Sandbox console's state (console.go).
	console *console
}

// Described is a tool that runs nothing: what a machine of platform whose shell
// is kind at version, sandboxed or not, tells the model through Prompt and
// Definition. The app's prompt goldens read it. The sandbox it holds is never
// asked anything: Prompt reads only that there is one.
func Described(platform, kind, version string, sandboxed bool) *Tool {
	t := &Tool{platform: platform, kind: kind, version: func(context.Context) string { return version }}
	if sandboxed {
		t.sandboxer = &sandbox.Sandbox{}
	}
	return t
}

// Paths is where the tool keeps its files. ShellDir holds the snapshot, and on
// Windows each command's script, and KubectlDir each cluster's kubectl cache.
// DeniedDirs are Kubetail's own directories, which a sandboxed run cannot read
// but for what it is given of them.
type Paths struct {
	ShellDir, KubectlDir string
	DeniedDirs           []string
	// Links is each link Kubetail followed to its folders: no run writes the
	// folder holding one.
	Links []realpath.Link
}

// findShellTimeout bounds New's search for the shell.
const findShellTimeout = 10 * time.Second

// New finds the shell — on Unix the login shell when it is zsh or bash, else
// bash on PATH, each only if trusted passes it; on Windows only Git for Windows', through Git's own install
// record, never off PATH — and the user's home. ok false offers no tool. ctx
// must last as long as Local-Server: its end stops the search, which then finds
// no shell, and the read of bash's version, which the first Prompt makes. What a
// crash left behind in paths.ShellDir is swept here. On a goroutine of its
// own, New sweeps the kubectl cache of every cluster clusterSvc no longer
// holds. runs is where each sandboxed run makes its directory and its TMPDIR,
// which the app sweeps. hostPID is the host's process, 0 when Local-Server was
// not told it. boxer is the machine's sandbox, nil for none. trusted is which
// shells may run outside the sandbox, as this one does for its snapshot:
// sandbox.TrustedShell where runs are sandboxed, nil for every shell. clusterSvc is the cluster
// service, which a sandboxed run reads the chat's cluster through. pathList is the
// user's PATH setting expanded, which a sandboxed run reads at its start, since
// a save or a read of the shell changes it while the tool lives; nil for none. userEnv is the user's variables; nil for none.
// umask is the one Local-Server started with, which every command runs under
// unless the profile sets its own.
func New(ctx context.Context, paths Paths, runs rundir.Paths, hostPID int, boxer *sandbox.Sandbox, trusted func(shell string) bool, clusterSvc cluster.Service, pathList func(context.Context) (settings.RunPath, error), userEnv UserEnv, cloud Cloud, umask fs.FileMode) (t *Tool, ok bool) {
	// Finding the shell reads folders a stalled mount can hang.
	type found struct {
		shell, kind string
		ok          bool
	}
	searchCtx, cancel := context.WithTimeout(ctx, findShellTimeout)
	defer cancel()
	f, err := sandbox.Bounded(searchCtx, func() (found, error) {
		shell, kind, ok := findShell(trusted)
		return found{shell, kind, ok}, nil
	})
	if err != nil && ctx.Err() == nil { // coverage:ignore only a mount that stalls the search reaches this
		slog.Warn("bash tool: the shell was not found in time", "timeout", findShellTimeout)
	}
	if !f.ok {
		return nil, false
	}
	t, ok = newTool(ctx, f.shell, f.kind, paths, runs, hostPID, boxer, clusterSvc, pathList, userEnv, cloud, umask)
	if ok {
		t.trusted = trusted
	}
	return t, ok
}

// newTool is New over a shell already found, so a test can name one without
// setting $SHELL on the process.
func newTool(ctx context.Context, shell, kind string, paths Paths, runs rundir.Paths, hostPID int, boxer *sandbox.Sandbox, clusterSvc cluster.Service, pathList func(context.Context) (settings.RunPath, error), userEnv UserEnv, cloud Cloud, umask fs.FileMode) (t *Tool, ok bool) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, false
	}
	scripts := paths.ShellDir
	_ = os.RemoveAll(scripts)
	// New runs before Local-Server is ready, so the sweep runs beside it. A
	// tool built with no cluster service, as in a test, has no clusters to
	// sweep against.
	if clusterSvc != nil {
		go sweepKubectlCache(context.Background(), paths.KubectlDir, clusterSvc)
	}
	t = &Tool{
		shell: shell, kind: kind, home: home, scripts: scripts, platform: runtime.GOOS,
		env:         kubetailEnv(hostPID),
		clusterSvc:  clusterSvc,
		cloud:       cloud,
		runsDir:     runs.RunsDir,
		tmpDir:      runs.TmpDir,
		kubectlDir:  paths.KubectlDir,
		denied:      paths.DeniedDirs,
		links:       paths.Links,
		pathList:    pathList,
		userEnv:     userEnv,
		umask:       umask,
		snapTimeout: snapshotTimeout,
		snapLimit:   snapshotLimit,
		probe:       newExecutableProbe(),
		console:     newConsole(),
	}
	// A nil pointer in an interface is not a nil interface.
	if boxer != nil {
		t.sandboxer = boxer
	}
	t.launch = t.launchDump
	t.statDir = os.Stat
	if kind == "bash" {
		// Not read here, since the app's start waits for New.
		t.version = readOnce(func() string { return versionOf(ctx, t.trusted, shell) })
	}
	return t, true
}

// SetFolderGrants hands the tool the folder grants, which a run that belongs
// to no chat reads at its start, so a folder granted since reaches the next
// one. It is unguarded: the app calls it once the grants are built, after the
// tool and before any run.
func (t *Tool) SetFolderGrants(grants *foldergrants.Service) {
	t.folders = func(ctx context.Context, clusterID apimeta.ClusterID) ([]session.Folder, error) {
		return grants.ForRun(ctx, clusterID, "")
	}
}

// foldersOn is the session's Folders for a run with no chat on clusterID.
func (t *Tool) foldersOn(clusterID apimeta.ClusterID) func(context.Context) ([]session.Folder, error) {
	if t.folders == nil {
		return nil
	}
	return func(ctx context.Context) ([]session.Folder, error) { return t.folders(ctx, clusterID) }
}

// SetCallDeadline makes after start each call's deadline in place of
// time.After, so a test fires a timeout when it chooses. It is a test seam:
// production calls none.
func (t *Tool) SetCallDeadline(after func(d time.Duration) <-chan time.Time) {
	t.after = after
}

// kubetailEnv is what Kubetail adds to a command's environment: that it runs under
// Kubetail, and the processes the kill shims refuse to stop.
func kubetailEnv(hostPID int) []string {
	env := []string{"KUBETAIL=1", "KUBETAIL_SERVER_PID=" + strconv.Itoa(os.Getpid())}
	if hostPID > 0 {
		env = append(env, "KUBETAIL_DESKTOP_PID="+strconv.Itoa(hostPID))
	}
	return env
}

// versionTimeout bounds the run of bash --version, and so how long a chat waits
// for it.
const versionTimeout = 30 * time.Second

// readOnce shares one run of read, which the first call starts. Each call waits
// for it until its own ctx ends, then answers "" and leaves it running.
func readOnce(read func() string) func(ctx context.Context) string {
	var value string
	done := make(chan struct{})
	start := sync.OnceFunc(func() {
		go func() {
			defer close(done)
			value = read()
		}()
	})
	return func(ctx context.Context) string {
		start()
		select {
		case <-done:
			return value
		case <-ctx.Done():
			return ""
		}
	}
}

// versionOf is the version of bash, or "" when it cannot be read, which is
// logged unless ctx ended the read.
func versionOf(ctx context.Context, trusted func(shell string) bool, bash string) string {
	readCtx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()
	version, err := readVersion(readCtx, trusted, bash)
	if err != nil && ctx.Err() == nil {
		slog.Warn("bash tool: the version was not read", "err", err)
	}
	return version
}

// errVersion is a bash --version that did not print bash's own first line.
var errVersion = errors.New("bash --version did not name a version")

// trustedWithin reports whether trusted passes shell before ctx ends, since
// it reads folders a stalled mount can hang. A nil trusted passes every shell.
func trustedWithin(ctx context.Context, trusted func(shell string) bool, shell string) bool {
	if trusted == nil {
		return true
	}
	ok, err := sandbox.Bounded(ctx, func() (bool, error) { return trusted(shell), nil })
	return err == nil && ok
}

// errUntrustedShell is a shell trusted refuses now, whatever it said at New.
var errUntrustedShell = errors.New("the shell is not trusted to run outside the sandbox")

// readVersion asks bash for its version with --version, which exits before any
// startup file is read — -c would source BASH_ENV first. A bash trusted refuses
// now is not run. A lookup of bash that a stalled mount hangs fails once ctx
// ends.
func readVersion(ctx context.Context, trusted func(shell string) bool, bash string) (string, error) {
	if !trustedWithin(ctx, trusted, bash) {
		// Out of time, trusted gave no verdict.
		if err := ctx.Err(); err != nil {
			return "", err
		}
		return "", errUntrustedShell
	}
	return sandbox.Bounded(ctx, func() (string, error) {
		cmd, err := outside.Command(ctx, "", bash, "--version")
		if err != nil {
			return "", err
		}
		hideWindow(cmd.Cmd)
		out, err := cmd.Output()
		if err != nil {
			return "", err
		}
		version := parseVersion(string(out))
		if version == "" {
			return "", errVersion
		}
		return version, nil
	})
}

// versionRE reads major.minor off the first line of bash --version.
var versionRE = regexp.MustCompile(`^GNU bash, version (\d+\.\d+)\.`)

// parseVersion is bash's major.minor, or "" when out is not bash's own first line.
func parseVersion(out string) string {
	first, _, _ := strings.Cut(out, "\n")
	if m := versionRE.FindStringSubmatch(first); m != nil {
		return m[1]
	}
	return ""
}

// errInput is an input parse refuses.
var errInput = errors.New(`bash input is not {"command": <non-empty string>, "description"?: <string>, "timeout"?: <positive number>, "workdir"?: <directory>, "run_in_background"?: <boolean>, "full_network"?: <boolean>}`)

// errOutsideWorkspace is a sandboxed call whose workdir resolves outside the
// chat's workspace.
var errOutsideWorkspace = errors.New("bash: a sandboxed command starts in its workspace")

// maxWorkdir is the longest workdir parse reads, in bytes: a PATH_MAX.
const maxWorkdir = 4096

// input is one call's arguments.
type input struct {
	Command     string
	Description string
	Timeout     time.Duration // DefaultTimeout when the call names none
	Workdir     string        // "" when the call names none
	Background  bool          // the call's run_in_background
	FullNetwork bool          // the call asked for full network access
}

// parse reads an object whose keys are command, description, timeout, workdir,
// run_in_background and full_network, each spelled exactly and at most once, with nothing after it, and a
// command that is not empty. It walks the tokens itself because a struct decode
// matches a key without regard to case and lets a duplicate win, and the command
// that runs must be the one approved. Each value's type is checked off its token, since a typed
// decode takes null as the zero value. An empty command is refused because it
// would still start bash, which sources BASH_ENV first.
func parse(raw json.RawMessage) (input, error) {
	in := input{Timeout: DefaultTimeout}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return input{}, errInput
	}
	seen := map[string]bool{}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return input{}, errInput
		}
		name, _ := key.(string)
		if seen[name] {
			return input{}, errInput
		}
		seen[name] = true
		val, err := dec.Token()
		if err != nil {
			return input{}, errInput
		}
		var ok bool
		switch name {
		case "command":
			in.Command, ok = val.(string)
		case "description":
			in.Description, ok = val.(string)
		case "timeout":
			if n, isNumber := val.(json.Number); isNumber {
				in.Timeout, ok = readTimeout(n)
			}
		case "workdir":
			in.Workdir, ok = val.(string)
			ok = ok && validWorkdir(in.Workdir)
		case "run_in_background":
			in.Background, ok = val.(bool)
		case "full_network":
			in.FullNetwork, ok = val.(bool)
		}
		if !ok {
			return input{}, errInput
		}
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return input{}, errInput
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return input{}, errInput
	}
	if in.Command == "" {
		return input{}, errInput
	}
	return in, nil
}

// validWorkdir is whether a workdir can be drawn as one readable line on the
// approval request: not empty, at most maxWorkdir bytes, no control character.
func validWorkdir(workdir string) bool {
	if workdir == "" || len(workdir) > maxWorkdir {
		return false
	}
	return !strings.ContainsFunc(workdir, unicode.IsControl)
}

// readTimeout is a timeout in milliseconds as a duration, capped at MaxTimeout
// and rounded up to a whole millisecond. ok is false for anything but a finite
// number above zero. The cap comes before the conversion, so a huge value cannot
// overflow a Duration.
func readTimeout(n json.Number) (time.Duration, bool) {
	ms, err := strconv.ParseFloat(string(n), 64)
	if err != nil || ms <= 0 {
		return 0, false
	}
	ms = min(ms, float64(MaxTimeout/time.Millisecond))
	return time.Duration(math.Ceil(ms)) * time.Millisecond, true
}

// CallTimeout is the loop's bound on one call: the command's own, its grace, a
// margin, and the longest it can wait on the snapshot.
func (t *Tool) CallTimeout(raw json.RawMessage) time.Duration {
	in, _ := parse(raw)
	return in.Timeout + killGrace + callMargin + t.snapTimeout
}

// Definition is the offer: a function named Bash, run by Local-Server. Without a
// sandbox it offers no full_network, which only a sandboxed run can be given;
// parse still accepts the key, so a stored call reads as before.
func (t *Tool) Definition() llm.ToolDefinition {
	if t.sandboxer == nil {
		return llm.ToolDefinition{Name: Name, Description: description, InputSchema: unsandboxedSchema}
	}
	return llm.ToolDefinition{
		Name:        Name,
		Description: description,
		InputSchema: json.RawMessage(inputSchema),
	}
}

// unsandboxedSchema is the schema less full_network.
var unsandboxedSchema = withoutFullNetworkProperty(inputSchema)

// withoutFullNetworkProperty is schema less its full_network property, which the
// struct leaves out. The struct keeps schema.json's order, which a map would sort.
func withoutFullNetworkProperty(schema []byte) json.RawMessage {
	var s struct {
		Type                 string   `json:"type"`
		AdditionalProperties bool     `json:"additionalProperties"`
		Required             []string `json:"required"`
		Properties           struct {
			Command         json.RawMessage `json:"command"`
			Description     json.RawMessage `json:"description"`
			Timeout         json.RawMessage `json:"timeout"`
			RunInBackground json.RawMessage `json:"run_in_background"`
			Workdir         json.RawMessage `json:"workdir"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(schema, &s); err != nil { // coverage:ignore the schema is embedded, and the tests pin it
		panic(err)
	}
	// Unescaped, so a description's `&&` reaches the model as written.
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil { // coverage:ignore raw JSON just decoded always encodes
		panic(err)
	}
	return b.Bytes()
}

// Prompt is the tool's section of the system prompt: Kubetail's own lines, opened
// by the sandbox's where there is one, then the platform and the shell that runs
// the command. A model writes bash 4 or later
// unless told otherwise, and macOS ships 3.2, so an older one comes with what it
// lacks. The first call runs bash for its version.
func (t *Tool) Prompt(ctx context.Context) string {
	shell, version := t.kind, ""
	if t.version != nil {
		version = t.version(ctx)
	}
	if version != "" {
		shell += " " + version
	}
	if t.platform == "windows" {
		shell += " (Git for Windows)"
	}
	var b strings.Builder
	if t.sandboxer != nil {
		// sandbox.md says what waits for the user in place of bash.md's first
		// paragraph, which says every command does.
		heading, body, _ := strings.Cut(prompt, "\n\n")
		_, shared, _ := strings.Cut(body, "\n\n")
		b.WriteString(heading)
		b.WriteString("\n\n")
		b.WriteString(sandboxPrompt)
		if t.platform == "linux" {
			b.WriteString(sandboxLinuxPrompt)
		}
		b.WriteString("\n")
		b.WriteString(shared)
	} else {
		b.WriteString(prompt)
	}
	b.WriteString("\n- Platform: ")
	b.WriteString(t.platform)
	b.WriteString("\n- Shell: ")
	b.WriteString(shell)
	b.WriteString("\n")
	major, _, _ := strings.Cut(version, ".")
	if n, err := strconv.Atoi(major); err == nil && n < 4 {
		b.WriteString("\nThe shell is older than bash 4: no associative arrays, `mapfile` or `readarray`, " +
			"`${var,,}` or `${var^^}`, `**` globs, `|&` or `&>>`.\n")
	}
	if t.platform == "windows" {
		b.WriteString("\nPaths are Git Bash's: `C:\\Users\\ana` is `/c/Users/ana`, and a Windows program " +
			"given a path may need the `C:\\` form. `workdir` takes either form of a drive path, " +
			"and no other Git Bash path such as `/tmp`.\n")
	}
	return b.String()
}

// Approval decides the command's side of the sandbox, its network and its cloud
// platforms off one read of the session's sandbox, and the run takes them from
// here. Its cloud platforms are those the sandbox allows whose switch is on now.
// A sandbox that cannot be read refuses the call, on a machine with none too. A call outside the sandbox carries the user's variables, read here and
// never again, so its request shows what it runs with.
func (t *Tool) Approval(ctx context.Context, rt tools.Runtime, raw json.RawMessage) (tools.Approval, error) {
	in, err := parse(raw)
	if err != nil {
		return tools.Approval{}, err
	}
	sandbox, err := rt.Session.ReadSandbox(ctx)
	if err != nil {
		slog.Warn("run sandbox not read", "err", err)
		return tools.Approval{}, &tools.Refusal{Result: "Kubetail could not read your commands' sandbox setting, so the command did not run. Try again."}
	}
	side := tools.SideOf(t.sandboxer != nil, sandbox.Enabled)
	cwd, err := t.startDir(in, rt, side)
	if errors.Is(err, errOutsideWorkspace) {
		return tools.Approval{}, &tools.Refusal{Result: outsideWorkspace(tools.WorkspacePath(rt.Dir))}
	}
	if err != nil {
		return tools.Approval{}, err
	}
	a := tools.Approval{Cwd: cwd, Side: side}
	if side == tools.OutsideSandbox {
		env, err := t.userEnvFor(ctx, rt, false)
		if err != nil {
			return tools.Approval{}, &tools.Refusal{Result: "The user's environment variables could not be read."}
		}
		a.Env = env
		return a, nil
	}
	for _, platform := range t.cloud.platformsFor(ctx, rt, sandbox.Capabilities.Platforms) {
		a.Sandbox.Platforms = append(a.Sandbox.Platforms, platform.Target())
	}
	if !t.sandboxer.Confines() {
		return a, nil
	}
	source, err := fullNetworkFor(t.sandboxer, rt.Session, sandbox.Capabilities.FullNetwork, in.FullNetwork)
	if err != nil {
		return tools.Approval{}, err
	}
	a.Sandbox.Confined, a.Sandbox.FullNetwork = true, source
	a.Skip = source != session.CapabilityFromApproval
	return a, nil
}

// fullNetworkFor is why a sandboxed call has full network access, decided in
// order: the machine's network, read first, so a capability left on where it is
// gone gives none; a session that never has it; the sandbox's capability; then a
// call that asks for it alone asks the user.
func fullNetworkFor(boxer sandboxer, s session.Session, fromSandbox, requested bool) (session.CapabilitySource, error) {
	refusal := ""
	if available, reason := boxer.NetworkStatus(); !available {
		refusal = "This machine cannot give a sandboxed command full network access: " + reason + "."
	} else if s.NeverHasFullNetwork() {
		refusal = "This session never has full network access."
	}
	switch {
	case refusal != "" && requested:
		return session.NoCapability, &tools.Refusal{Result: refusal}
	case refusal != "":
		return session.NoCapability, nil
	case fromSandbox:
		return session.CapabilityFromSetting, nil
	case requested:
		return session.CapabilityFromApproval, nil
	}
	return session.NoCapability, nil
}

// startDir is the directory a call on side starts in. A call in the sandbox
// starts in its workspace whether or not the sandbox confines it: that is what
// the model was told.
func (t *Tool) startDir(in input, rt tools.Runtime, side tools.Side) (string, error) {
	return resolveWorkdir(t.home, tools.WorkspacePath(rt.Dir), in.Workdir, side == tools.InSandbox)
}

// outsideWorkspace is the refusal of a sandboxed call whose workdir leaves the
// workspace ws.
func outsideWorkspace(ws string) string {
	return "A sandboxed command starts in its workspace, " + ws + ", or a directory under it. Name one there, or ask the user to let your commands run outside the sandbox."
}

// makeWorkspace makes the chat's workspace, so a call has somewhere to start.
func makeWorkspace(dir tools.ChatDir) error {
	root, err := tools.OpenWorkspace(dir, true)
	if err != nil {
		return errors.New("the workspace " + tools.WorkspacePath(dir) + " could not be made: " + err.Error())
	}
	return root.Close()
}

// makeWorkspaceBounded is makeWorkspace under sandbox.Bounded: the data
// directory can be a mount that stalls. A caller whose ctx ends returns ctx's
// error. A call left stalled is not cleaned up: one that ends after the chat's
// removal brings its directory back, which the next start's sweep removes.
// makeScratchDir calls makeWorkspace itself: it already holds
// rundir.MakeOwned's slot, and would wait for a second.
func makeWorkspaceBounded(ctx context.Context, dir tools.ChatDir) error {
	_, err := sandbox.Bounded(ctx, func() (struct{}, error) { return struct{}{}, makeWorkspace(dir) })
	return err
}

// UserEnv is the user's variables for a command of a chat on cluster, on its
// side of the sandbox, NAME=value (envvars.Service.For).
type UserEnv func(ctx context.Context, cluster apimeta.ClusterID, sandboxed bool) ([]string, error)

// userEnvFor is the user's variables for a call of rt's chat.
func (t *Tool) userEnvFor(ctx context.Context, rt tools.Runtime, sandboxed bool) ([]string, error) {
	if t.userEnv == nil {
		return nil, nil
	}
	return t.userEnv(ctx, rt.ClusterID, sandboxed)
}

// errNoSide and errNoSandbox are the runs that start nothing: one whose
// approval names no side, and one approved in a sandbox the machine lacks.
var (
	errNoSide    = errors.New("the command was not approved to run anywhere")
	errNoSandbox = errors.New("the command was approved to run in the sandbox, and this machine has none")
)

// sandboxerFor is the sandboxer a call approved on side runs through, nil only
// for one approved outside the sandbox.
func (t *Tool) sandboxerFor(side tools.Side) (sandboxer, error) {
	switch {
	case side == tools.OutsideSandbox:
		return nil, nil
	case side != tools.InSandbox:
		return nil, errNoSide
	case t.sandboxer == nil:
		return nil, errNoSandbox
	}
	return t.sandboxer, nil
}

// Reader reads bash's rows: the tool's own reading, and alone on a machine that
// offers no shell.
type Reader struct{}

func (Reader) Name() string { return Name }

func (Reader) ContractName() tools.ContractName { return ContractName }

func (Reader) ActionKind() tools.ActionKind { return tools.ActionCommand }

func (Reader) Action(raw json.RawMessage, cwd string) (tools.Action, error) {
	return ActionOf(raw, cwd)
}

// ActionOf is the command a call runs, checked as Run checks its input, so
// every input Run refuses as bad input, ActionOf refuses, and what is shown is
// what runs. cwd is the row's, never resolved again.
func ActionOf(raw json.RawMessage, cwd string) (tools.Action, error) {
	in, err := parse(raw)
	if err != nil {
		return tools.Action{}, err
	}
	if err := checkWorkdir(in.Workdir); err != nil {
		return tools.Action{}, err
	}
	return tools.Action{
		Description: in.Description,
		Command: &tools.CommandAction{
			Text: in.Command, Cwd: cwd, Background: in.Background, FullNetworkRequested: in.FullNetwork,
			WorkdirNamed: in.Workdir != "",
		},
	}, nil
}

// Run refuses its command: no gate decided its side.
func (t *Tool) Run(ctx context.Context, rt tools.Runtime, raw json.RawMessage) (string, bool) {
	return t.RunApproved(ctx, rt, raw, tools.Approval{})
}

// RunApproved runs one command on the side and with the network its approval
// decided, never read again from the session, saving output too large to come
// back whole in the chat's results. A background command is started as the
// chat's task instead, and the call answers at once.
func (t *Tool) RunApproved(ctx context.Context, rt tools.Runtime, raw json.RawMessage, a tools.Approval) (string, bool) {
	in, err := parse(raw)
	if err != nil {
		return badInput, true
	}
	boxer, err := t.sandboxerFor(a.Side)
	if err != nil {
		return "could not start: " + err.Error(), true
	}
	if in.Background {
		return t.runTask(ctx, rt, in, boxer, a)
	}
	return t.runCall(ctx, in, rt, boxer, a)
}

// badInput answers a call whose input parse or startDir refused. The loop
// asks Approval first, so a gated call never gets this far with one.
const badInput = `{"error":"bad-input"}`

// runCall runs one command as its approval decided: through boxer, nil for
// outside the sandbox, with its network and, outside, the user's variables it
// was shown with. It answers with the output as resultText renders it, saving
// it in results when it is too large to come back whole.
func (t *Tool) runCall(ctx context.Context, in input, rt tools.Runtime, boxer sandboxer, a tools.Approval) (string, bool) {
	dir := rt.Dir
	cwd, err := t.startDir(in, rt, a.Side)
	if err != nil {
		return badInput, true
	}
	if err := makeWorkspaceBounded(ctx, dir); err != nil {
		return resultText(result{Error: err.Error()}, in.Timeout, nil, unconfined), true
	}
	// Checked here, not at the approval, since the user can take minutes to
	// decide; and before the snapshot wait, which can take seconds.
	if err := t.checkDir(ctx, cwd); err != nil {
		return resultText(result{Error: err.Error()}, in.Timeout, nil, unconfined), true
	}
	snapshot, err := t.snapshotFor(ctx, boxer != nil)
	if err != nil {
		return resultText(result{Error: err.Error()}, in.Timeout, nil, unconfined), true
	}
	s := spec{
		shell: t.shell, trusted: t.trusted, dir: cwd, scripts: t.scripts, env: slices.Concat(a.Env, t.env),
		command: wrapper(t.umask, t.kind, snapshot, in.Command),
		capture: tools.FileLimit, timeout: in.Timeout, killGrace: killGrace, pipeGrace: pipeGrace,
		hooks: hooks{after: t.after},
	}
	if boxer != nil {
		sandboxedRun, err := t.sandboxedRunFor(ctx, boxer, rt, cwd, false, a.Sandbox.FullNetwork, a.Sandbox.Platforms)
		if err != nil {
			return resultText(result{Error: err.Error()}, in.Timeout, nil, unconfined), true
		}
		// After the reap: nothing of the run's is left to use it.
		defer sandboxedRun.end()
		s.sandboxedRun = sandboxedRun
	}
	r := run(ctx, s)
	r.Where = whereLine("Ran", rt, a)
	return resultText(r, in.Timeout, tools.SaveTo(dir), confinementOf(boxer, a.Sandbox.FullNetwork)), r.failed()
}

// sandboxedRun is what a sandboxed run carries beyond an unconfined one: the
// sandboxer, for a run with a cluster its claim, for a run with a cluster or a
// cloud platform its door and the listener its forwarder takes, if the
// sandboxer bound one, the run's own directory, and the Run the sandboxer is
// handed, less what shellCmd fills in.
type sandboxedRun struct {
	boxer    sandboxer
	claim    claimed
	proxy    *runProxy
	listener *os.File
	dir      *sandboxDirs
	run      sandbox.Run
}

// closeListener closes this process's copy of the run's listener, once the
// command has started or failed to: the forwarder holds its own, and a copy
// kept here would keep the port open after the forwarder exits. A nil run,
// which is no sandbox, has nothing to close.
func (r *sandboxedRun) closeListener() {
	if r != nil && r.listener != nil {
		_ = r.listener.Close()
		r.listener = nil
	}
}

// end ends whatever of the run was made: the listener, if the command never
// started, the door, which ends every grant, cancels what is in flight and
// closes the socket, then the claim, then the run's directory.
func (r *sandboxedRun) end() {
	r.closeListener()
	if r.proxy != nil {
		r.proxy.end()
	}
	if r.claim != nil {
		r.claim.Close()
	}
	if r.dir != nil {
		r.dir.removeLogged()
	}
}

// sandboxedRunFor makes a sandboxed run's directory and builds its environment,
// for a call of rt's chat starting in cwd: with the chat's cluster, its claim,
// its grant, whose writes go as writesFor says, its kubeconfig and its kubectl
// cache; with each of allowed whose switch is on (platformsFor), its mount;
// with either, the door on the run's one relay; with the internet when source
// names one, and the resolv.conf the sandbox needs for it. A cluster that is gone
// fails it before anything is made, since a sandboxed kubectl aimed at nothing
// would read as the cluster being down. A mount that fails, or routes or
// variables that clash, fail it and end what was made. The caller calls end
// when the run ends.
func (t *Tool) sandboxedRunFor(ctx context.Context, boxer sandboxer, rt tools.Runtime, cwd string, background bool, source session.CapabilitySource, allowed []permissions.Target) (*sandboxedRun, error) {
	internet := source != session.NoCapability
	limits := sandbox.Limits{MemoryBytes: limitMemory, OpenFiles: limitOpenFiles}
	// A background run has no clock, so a long one must not die of CPU, nor of
	// the process count: where the kernel counts the user's whole machine, other
	// programs fill the margin over hours.
	if !background {
		// Read before anything is made, so a run never starts under a limit
		// other than its policy's.
		base, err := boxer.CountedProcesses(internet)
		if err != nil {
			return nil, err
		}
		limits.CPUSeconds = int(limitCPU/time.Second) * runtime.NumCPU()
		limits.Processes = base + processMargin(runtime.NumCPU())
	}
	// Read before anything is made: a run without the user's variables would
	// not be the run the user configured.
	user, err := t.userEnvFor(ctx, rt, true)
	if err != nil {
		return nil, fmt.Errorf("read the user's environment variables: %w", err)
	}
	r := &sandboxedRun{boxer: boxer}
	var kube *target
	var port int
	platforms := t.cloud.platformsFor(ctx, rt, allowed)
	if rt.ClusterID != "" {
		tg, err := t.target(ctx, rt.ClusterID, rt.ServerUID)
		if errors.Is(err, cluster.ErrIdentityMismatch) {
			rt.ServerMoved()
		}
		if err != nil {
			return nil, err
		}
		kube = &tg
	}
	// Only a run with a cluster or a cloud platform has a door, and dials its
	// port.
	serves := kube != nil || len(platforms) > 0
	if serves {
		if port, r.listener, err = boxer.Port(); err != nil {
			return nil, err
		}
	}
	if kube != nil {
		if r.claim, err = t.claim(ctx, rt.ClusterID, kube.serverUID, rt.ServerMoved); err != nil {
			r.end()
			return nil, err
		}
	}
	if r.dir, err = newSandboxDirs(ctx, t.runsDir, t.tmpDir, os.Getpid()); err != nil {
		r.end()
		return nil, err
	}
	if t.onRunDir != nil {
		t.onRunDir(r.dir.path)
	}
	reads := []string{r.dir.path}
	net := sandbox.NetworkPolicy{Internet: internet}
	if internet && boxer.NeedsResolver() {
		net.Resolver = r.dir.resolver()
		if err := os.WriteFile(net.Resolver, []byte("nameserver "+sandbox.ResolverAddress+"\n"), 0o600); err != nil {
			r.end()
			return nil, err
		}
	}
	// The tool home sits in the chat's directory or, for a run of no chat,
	// under the cache, either of which can be a mount that stalls.
	if _, err := sandbox.Bounded(ctx, func() (struct{}, error) { return struct{}{}, makeToolHome(rt.Dir) }); err != nil {
		r.end()
		return nil, fmt.Errorf("the tool home %s could not be made: %w", tools.ToolHomePath(rt.Dir), err)
	}
	ws, toolHome := tools.WorkspacePath(rt.Dir), tools.ToolHomePath(rt.Dir)
	writes := []string{ws, toolHome, r.dir.tmp}
	var cloudVars []string
	if serves {
		r.proxy = &runProxy{}
		if kube != nil {
			asker, refusal := writesFor(rt, background)
			r.proxy.grant = newClusterGrant(r.claim, rt.Session, kube.id, kube.scopeContext, asker, refusal)
		}
		run := CloudRun{Port: port, Dir: r.dir.path, ToolHome: toolHome, TmpDir: r.dir.tmp, CAFile: r.dir.caFile(), Session: rt.Session}
		if kube != nil {
			run.KubeContext = kube.scopeContext
		}
		if cloudVars, err = r.proxy.mount(ctx, t.cloud, platforms, rt, background, run); err != nil {
			r.end()
			return nil, err
		}
		var cert *runproxy.Certificate
		if cert, err = r.proxy.certify(run.CAFile); err != nil {
			r.end()
			return nil, err
		}
		socket := r.dir.socket()
		if err := r.proxy.serve(socket, cert); err != nil {
			r.end()
			return nil, err
		}
		if kube != nil {
			if err := writeKubeconfig(r.dir.kubeconfig(), kube.context, port, r.proxy.grant.Token()); err != nil {
				r.end()
				return nil, err
			}
			writes = append(writes, kube.cacheDir)
		}
		net.Relays = []sandbox.Relay{{Port: port, Socket: socket, Listener: r.listener}}
	}
	// System stats folders under the home, toolVersions reads a file under
	// the home and runPath stats each folder, any of which can hang on a
	// network mount, so the run is built on a goroutine abandoned if ctx ends
	// first. So are the reads of the folders granted, which checks each on
	// disk, and of the PATH; one that fails fails the run.
	type build struct {
		run sandbox.Run
		err error
	}
	built := make(chan build, 1)
	go func() {
		granted, err := rt.Session.SandboxedFolders(ctx)
		if err != nil {
			built <- build{err: errors.New(tools.FoldersUnread(Name, err).Result)}
			return
		}
		// Read once, here: nothing the store changes while the run lives
		// reaches it, and its search and its grant check read the same PATH.
		list, err := t.readPath(ctx)
		if err != nil {
			built <- build{err: err}
			return
		}
		sys := boxer.System(t.home)
		never := boxer.Never(t.home)
		folders, pathReads := runPath(list.Search, sys.Files, slices.Concat(never, t.denied), t.home)
		toolchain := sys.Env
		if sys.Asdf {
			toolchain = slices.Concat(sys.Env, toolVersions(t.home))
		}
		env := sandboxedRunEnv(os.Environ(), t.env, joinPath(folders), ws, cwd, r.dir, kube, toolHome, user, toolchain, cloudVars)
		files := sys.Files.WithSearch(pathReads)
		grants := t.grantRules(granted, sys.Files, never, list.NoWrite)
		built <- build{run: sandbox.Run{Env: env, Policy: t.workspacePolicy(files, grants, never, reads, writes, net, limits)}}
	}()
	select {
	case b := <-built:
		if b.err != nil {
			r.end()
			return nil, b.err
		}
		r.run = b.run
		return r, nil
	case <-ctx.Done():
		r.end()
		return nil, ctx.Err()
	}
}

// workspacePolicy is a sandboxed run's policy: system, the sandbox's System
// and the PATH's folders, less what lies in Kubetail's directories, then the
// folders granted and the extra writable, which lie in none; never and
// Kubetail's directories denied but for the run's own reads and writes, which
// lie inside them; its network; and limits.
func (t *Tool) workspacePolicy(system, grants sandbox.FilePolicy, never, reads, writes []string, net sandbox.NetworkPolicy, limits sandbox.Limits) sandbox.Policy {
	files := system.Outside(t.denied...)
	files.Read = append(files.Read, grants.Read...)
	files.Write = slices.Concat(files.Write, grants.Write, t.extraWritable)
	return sandbox.Policy{
		Files:   files,
		Always:  sandbox.AlwaysPolicy{Deny: never, Kubetail: t.denied, Read: reads, Write: writes, LinkParents: realpath.Parents(t.links)},
		Network: net,
		Limits:  limits,
	}
}

// checkDir is nil when dir is a directory, else why the command cannot start
// there: it is not one, or ctx ended first. A stat on a dead network mount can
// block in the kernel past any cancel, so it runs on a goroutine of its own,
// abandoned if ctx ends and gone whenever the filesystem answers. It is the
// cancellable part of starting in dir: the start itself cannot be cancelled,
// so a mount that dies between the two still holds the call.
func (t *Tool) checkDir(ctx context.Context, dir string) error {
	isDir := make(chan bool, 1)
	go func() {
		info, err := t.statDir(dir)
		isDir <- err == nil && info.IsDir()
	}()
	select {
	case ok := <-isDir:
		if !ok {
			return errors.New(dir + " is not a directory")
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// spec is one run: what it carries when sandboxed, nil for a run outside the
// sandbox, the shell, where it starts, the command, what its environment adds
// outside the sandbox, and its bounds. args, when set, is what a sandboxed
// run gives shell in place of -c and the command: the tool probe's, which
// runs a binary with no shell.
type spec struct {
	sandboxedRun                 *sandboxedRun
	shell, dir, scripts, command string
	// trusted is the Tool's: asked of shell before it starts outside the sandbox.
	trusted   func(shell string) bool
	args      []string
	env       []string
	capture   int
	timeout   time.Duration // the call's own deadline
	killGrace time.Duration // a timed-out group's time between SIGTERM and SIGKILL
	pipeGrace time.Duration // the wait for the pipe once bash is gone
	hooks     hooks
	// onOutput, when set, is handed each piece of output as it is kept.
	onOutput func(kept []byte)
}

// stopFor is why the runner is stopping bash: the loop's context ending is a
// cancel, and the call's own deadline is a timeout.
func stopFor(parent context.Context) stop {
	if parent.Err() != nil {
		return stopCancel
	}
	return stopTimeout
}

// guard is a run's stop and whether bash has been reaped, under one lock: a stop
// is recorded only before the reap, so a reaped exit is never relabelled.
type guard struct {
	hooks  hooks
	mu     sync.Mutex
	stop   stop
	reaped bool
	// done is closed at the reap, for the escalation and the Windows watcher to
	// select on.
	done chan struct{}
}

func newGuard(h hooks) *guard {
	return &guard{hooks: h, done: make(chan struct{})}
}

// record notes why the runner is about to signal bash, or answers false once
// bash is reaped, when nothing may be signalled.
func (g *guard) record(why stop) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.reaped {
		return false
	}
	g.stop = why
	if g.hooks.onStop != nil {
		g.hooks.onStop(why)
	}
	return true
}

// reap marks bash reaped and answers the stop recorded before it.
func (g *guard) reap() stop {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.reaped = true
	close(g.done)
	return g.stop
}

// escalate runs kill once the grace is out, or at once if parent ends during it.
// The reap disarms it: a late wake must not signal a group id that may belong to
// another process by then.
func (g *guard) escalate(parent context.Context, grace time.Duration, kill func()) {
	t := time.NewTimer(grace)
	defer t.Stop()
	select {
	case <-t.C:
	case <-parent.Done():
	case <-g.done:
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.reaped {
		kill()
	}
}

// deadline derives the call's own context from parent: it ends when the timer
// fires, with errCallTimeout its cause, and the runner reads parent to tell
// that from a cancel.
func (h hooks) deadline(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	return withTimer(parent, timer(h.after, timeout), errCallTimeout)
}

// timer is after(d), or time.After(d) when after is nil.
func timer(after func(d time.Duration) <-chan time.Time, d time.Duration) <-chan time.Time {
	if after != nil {
		return after(d)
	}
	return time.After(d)
}

// withTimer derives a context from parent that ends with cause when fire
// fires.
func withTimer(parent context.Context, fire <-chan time.Time, cause error) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(parent)
	go func() {
		select {
		case <-fire:
			cancel(cause)
		case <-ctx.Done():
		}
	}()
	return ctx, func() { cancel(nil) }
}

// errCallTimeout is the cause of a call's context its own deadline ended.
var errCallTimeout = errors.New("the call's deadline passed")

func (h hooks) waitBeforeReap(ctx context.Context) {
	if h.beforeReap != nil {
		h.beforeReap(ctx)
	}
}

func (h hooks) waitAfterReap(ctx context.Context) {
	if h.afterReap != nil {
		h.afterReap(ctx)
	}
}

// copyOutput copies r to dst on a goroutine of its own, and answers the channel
// closed when the copy ends. A copy awaitCopy cuts short still takes what the
// pipe holds.
func copyOutput(dst io.Writer, r *os.File) <-chan struct{} {
	read := make(chan struct{})
	go func() {
		defer close(read)
		_, err := io.Copy(dst, r)
		if errors.Is(err, os.ErrDeadlineExceeded) {
			drainPipe(dst, r)
		}
	}()
	return read
}

// awaitCopy waits for a copyOutput to end, or cuts it short once grace is out
// and waits then. bash is gone by now; whatever still holds the write end left
// its group, and the wait must end without it. The cut is a read deadline, so
// the copy still takes what bash wrote before it exited; a pipe that takes no
// deadline is closed instead.
func awaitCopy(read <-chan struct{}, r *os.File, grace time.Duration) {
	select {
	case <-read:
	case <-time.After(grace):
		if r.SetReadDeadline(time.Now()) != nil {
			_ = r.Close()
		}
		<-read
	}
}

// captureWriter keeps the first limit bytes written to it and counts the rest,
// handing what it keeps to onKeep when that is set.
type captureWriter struct {
	limit     int
	buf       []byte
	discarded int
	onKeep    func(kept []byte)
}

func (w *captureWriter) Write(p []byte) (int, error) {
	keep := min(len(p), max(w.limit-len(w.buf), 0))
	w.buf = append(w.buf, p[:keep]...)
	w.discarded += len(p) - keep
	if w.onKeep != nil && keep > 0 {
		w.onKeep(p[:keep])
	}
	return len(p), nil
}

// stop is why the runner signalled bash, if it did.
type stop int

const (
	stopNone    stop = iota
	stopTimeout      // the call's own deadline
	stopCancel       // the loop's context: the user's Cancel, a deleted chat, shutdown
)

// result is what one command produced.
type result struct {
	// Output is stdout and stderr together, in arrival order, up to the capture.
	Output string
	// Discarded is how many bytes the command wrote past the capture.
	Discarded int
	// ExitCode is how bash ended, as exitCode reads it.
	ExitCode int
	// Stop is why the runner signalled bash; stopNone when it did not.
	Stop stop
	// CodeUnknown is set when bash ran but how it ended could not be read.
	CodeUnknown bool
	// Where says where the command ran when its model was told otherwise.
	Where string
	// Error is why bash could not be started, and empty once it ran.
	Error string
}

// failed is whether the model is answered with an error. A stopped command is
// one whatever it exited with, so a command a cancel stopped is never kept as
// a success.
func (r result) failed() bool {
	return r.Error != "" || r.CodeUnknown || r.ExitCode != 0 || r.Stop != stopNone
}

// resultText is what the model reads. An error result's first line is the
// Local-Server's, saying what happened; the output follows on the next, redacted
// whole. Output that fits the inline limit with the header comes back as it is;
// past it, it is saved, or cut when the save fails. A bash that never started is
// the reason alone, so the model can tell a command that never began from one
// that failed. A confined run that failed on its own ends with sandboxLine, so
// the model knows the sandbox may be why; any other ends with r.Where.
func resultText(r result, timeout time.Duration, save tools.Saver, c confinement) string {
	if r.Error != "" {
		return tools.Cut("could not start: "+safe.String(r.Error), 0, tools.InlineLimit, "")
	}
	trailer := r.Where
	if c != unconfined && r.Stop == stopNone && (r.ExitCode != 0 || r.CodeUnknown) {
		trailer = sandboxLine(c == confinedWithInternet)
		if r.ExitCode == exitCPULimit {
			trailer += "\n(Exit 152 is the sandbox's CPU time limit.)"
		}
	}
	return tools.Fit(save, headerOf(r, timeout, c == confinedWithInternet), safe.Redact(r.Output), trailer, r.Discarded, "output")
}

// exitCPULimit is the exit code of a process the kernel ended with SIGXCPU,
// at limitCPU.
const exitCPULimit = 128 + 24

// confinement is how a run was confined, which its result says.
type confinement int

const (
	unconfined           confinement = iota
	confined                         // a sandbox confined it, without full network access
	confinedWithInternet             // a sandbox confined it, with the internet
)

// confinementOf is a run's confinement through boxer, nil for none, with the
// network it started with.
func confinementOf(boxer sandboxer, source session.CapabilitySource) confinement {
	switch {
	case boxer == nil || !boxer.Confines():
		return unconfined
	case source != session.NoCapability:
		return confinedWithInternet
	}
	return confined
}

// sandboxLine follows the output of a confined run that failed, saying whether
// it had full network access.
func sandboxLine(internet bool) string {
	network := "no full network access"
	if internet {
		network = "with full network access"
	}
	return "\n(Ran in the sandbox: " + network + ", no files outside the workspace and the system; cluster changes go as the user's permissions decide.)"
}

// whereLine is the line saying where a command ran under its approval a, verb
// first, when that is not where its run's model was last told: the user changed
// the run's sandbox since. "" when it is, and when the model was told nothing.
func whereLine(verb string, rt tools.Runtime, a tools.Approval) string {
	if rt.ToldSandbox == nil {
		return ""
	}
	told, ok := rt.ToldSandbox()
	if !ok {
		return ""
	}
	inside := a.Side == tools.InSandbox
	source := a.Sandbox.FullNetwork
	sideMoved := inside != told.Enabled
	// Full network access the command asked for itself is no change of the sandbox's.
	networkMoved := inside && source != session.CapabilityFromApproval && (source == session.CapabilityFromSetting) != told.Capabilities.FullNetwork
	if !sideMoved && !networkMoved {
		return ""
	}
	where := "outside the sandbox"
	if inside {
		where = "in the sandbox, without full network access"
		if source != session.NoCapability {
			where = "in the sandbox, with full network access"
		}
	}
	return "\n(" + verb + " " + where + ": the user changed your commands' sandbox setting.)"
}

// headerOf is Local-Server's first line on a result, newline included, or "" for
// a command that exited 0 unstopped. A stopped run with the internet has no code
// where stopHidesNetworkExitCode says its exit code is not the command's.
func headerOf(r result, timeout time.Duration, internet bool) string {
	code := strconv.Itoa(r.ExitCode)
	stopped := " (exit code " + code + ")"
	if internet && stopHidesNetworkExitCode {
		stopped = ""
	}
	switch {
	case r.Stop == stopTimeout:
		return "Command timed out after " + formatTimeout(timeout) + stopped + "\n"
	case r.Stop == stopCancel:
		return "Command cancelled" + stopped + "\n"
	case r.CodeUnknown:
		return "Command ended; its exit code could not be read\n"
	case r.ExitCode != 0:
		return "Exit code " + code + "\n"
	}
	return ""
}

// formatTimeout is whole seconds when d is a whole number of them, else
// milliseconds, so a subsecond timeout never reads 0s.
func formatTimeout(d time.Duration) string {
	if d%time.Second == 0 {
		return strconv.FormatInt(int64(d/time.Second), 10) + "s"
	}
	return strconv.FormatInt(d.Milliseconds(), 10) + "ms"
}
