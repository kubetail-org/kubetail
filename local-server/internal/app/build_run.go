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
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/lifecycle"
	"github.com/kubetail-org/kubetail/local-server/internal/run/foldercheck"
	"github.com/kubetail-org/kubetail/local-server/internal/run/permissions"
	"github.com/kubetail-org/kubetail/local-server/internal/run/rundir"
	"github.com/kubetail-org/kubetail/local-server/internal/run/sandbox"
	"github.com/kubetail-org/kubetail/local-server/internal/services/connectors/github"
	"github.com/kubetail-org/kubetail/local-server/internal/services/envvars"
	"github.com/kubetail-org/kubetail/local-server/internal/services/foldergrants"
	"github.com/kubetail-org/kubetail/local-server/internal/services/kubeconfig"
	"github.com/kubetail-org/kubetail/local-server/internal/services/settings"
	"github.com/kubetail-org/kubetail/local-server/internal/tools/bash"
)

// findSandbox probes the machine's sandbox. It comes before readUserEnv, which
// judges the login shell only where runs are sandboxed. The probe takes nothing
// from the environment that shell sets.
func (b *builder) findSandbox(ctx context.Context) error {
	var err error
	probe := b.cfg.probeSandbox
	if probe == nil {
		probe = sandbox.Probe
	}
	b.sandbox, b.probed, err = probe(ctx)
	if err != nil {
		return err
	}
	slog.Info("sandbox probed", "available", b.probed.Available, "reason", b.probed.Reason)
	if b.sandbox != nil {
		b.sandboxer = b.sandbox
	}
	return nil
}

// readUserEnv reads the user's environment from their login shell, then
// sweeps the run folders a gone Local-Server left.
func (b *builder) readUserEnv(ctx context.Context) error {
	// A quit during startup runs no shell.
	if err := ctx.Err(); err != nil {
		_ = b.sandbox.Close()
		return err
	}
	// Before anything that reads the environment: on macOS the login shell's
	// sets it process-wide, credential plugins resolve against it, and net/http
	// and WebFetch read the proxy variables from it. The keys it answers reach
	// the catalog alone.
	newSource := b.cfg.newUserEnvSource
	if newSource == nil {
		newSource = newUserEnvSource
	}
	// With no sandbox there is no run a shell must be kept from.
	if b.sandbox != nil {
		b.trusted = b.cfg.trustedShell
		if b.trusted == nil {
			b.trusted = trustedShell
		}
	}
	findShell := b.cfg.findShell
	if findShell == nil {
		findShell = accountShell(b.trusted)
	}
	b.userEnv = newSource(findShell)
	b.startup = startupValues{path: b.cfg.userEnvPath}
	if b.cfg.RunLoginShell {
		b.startup = readStartupValues(ctx, b.userEnv)
		b.cfg.LLMKeys = withShellKeys(b.cfg.LLMKeys, b.startup.keys)
	}

	// Off the startup path: a crash can leave a TMPDIR holding a whole build.
	// This Local-Server's own folders are never taken, since it holds its lock
	// before it makes one.
	go sweepRunFolders(b.paths.Runs)
	return nil
}

// buildRun builds what a command runs over: the user's variables, the bash
// tool, the settings and the folder grants.
func (b *builder) buildRun(ctx context.Context) error {
	rt, cfg, p := b.rt, b.cfg, b.paths

	// Only main runs the login shell, so no test reads its developer's.
	var envReader func(context.Context) (map[string]string, error)
	if cfg.RunLoginShell {
		envReader = newEnvReader(b.userEnv)
		if b.trusted != nil {
			rt.UntrustedShell = untrustedShell(b.trusted)
		}
	}
	var err error
	rt.EnvVars, err = envvars.New(rt.DB, time.Now, envvars.WithAccountShellReader(envReader))
	if err != nil {
		return err
	}
	rt.add("user's variables", lifecycle.CloseFunc(rt.EnvVars.Close))

	// rt.Settings is set below, before any run reads it.
	pathList := func(ctx context.Context) (settings.RunPath, error) { return rt.Settings.RunPath(ctx) }
	platforms := cloudPlatformsFor(b.probed, cfg.cloudPlatforms, rt.Kubeconfig, rt.GitHub)
	bashTool, found := bash.New(ctx, p.Bash, p.Runs, cfg.HostPID, b.sandbox, b.trusted, rt.Cluster, pathList, rt.EnvVars.For, bash.Cloud{Platforms: platforms, Switches: b.settingsStore.GetCloudPlatformSwitches}, cfg.UserUmask)
	// A quit ends the search for the shell, which then finds none.
	if err := ctx.Err(); err != nil {
		return err
	}
	if found && cfg.callDeadline != nil {
		bashTool.SetCallDeadline(cfg.callDeadline)
	}
	rt.Bash = bashTool
	rt.SandboxState = sandboxStateOf(found, b.probed)
	rt.CloudTargets = cloudTargets(platforms)
	rt.Settings = newSettingsService(b.settingsStore, b.sandboxer, rt.SandboxState, p.Bash, newPathResolver(b.userEnv), b.startup.fault)

	rt.FolderGrants, err = foldergrants.New(rt.DB, rt.Settings, rt.SandboxState.Available)
	if err != nil { // coverage:ignore the statements prepare on the schema app.db was just migrated to
		return err
	}
	rt.add("folder grants", lifecycle.CloseFunc(rt.FolderGrants.Close))
	return nil
}

// addRunParts adds the bash tool's parts last, so each closes before the
// service it reads.
func (b *builder) addRunParts(context.Context) error {
	rt, bashTool := b.rt, b.rt.Bash

	if bashTool != nil {
		// A probe or a console command has no chat, so its run reads its
		// cluster's folders and the ones granted always.
		bashTool.SetFolderGrants(rt.FolderGrants)
		// Ends a running probe at Close.
		rt.add("executable probe", lifecycle.CloseFunc(bashTool.Close))
	}

	// Before the snapshot, so the first sandboxed run reads the shell's PATH
	// this launch read. A launch whose read failed keeps the last one stored.
	if path := b.startup.path; path != nil && rt.SandboxState.Available {
		rt.add("shell PATH", lifecycle.StartFunc(func(ctx context.Context) (func(context.Context) error, error) {
			// Only when it changed, so nothing runs unasked on a machine
			// whose tools did not; the executable probe part's Close ends it.
			if setShellPath(ctx, rt.Settings, path) {
				probeExecutables(ctx, rt.Settings.Executables, bashTool.StartProbe)
			}
			return func(context.Context) error { return nil }, nil
		}))
	}

	// Started after READY and before Serve, so no command can run ahead of it.
	if b.cfg.RunLoginShell && bashTool != nil {
		rt.add("shell snapshot", lifecycle.StartFunc(bashTool.StartSnapshot))
	}
	return nil
}

// sandboxer is what the settings need of the sandbox: *sandbox.Sandbox, or a
// test's fake.
type sandboxer interface {
	System(home string) sandbox.System
	Never(home string) []string
}

// newSettingsService is the user's settings and the login shell's PATH kept
// with them. A PATH folder and a folder grant are judged by what a sandboxed run
// reads, by the paths no rule opens, Kubetail's
// directories (kubetail.DeniedDirs) among them, and by the links Kubetail
// followed to them. Refresh PATH resolves with resolvePath, which runs the login
// shell as the launch does. Each reads the boundaries afresh, as a run does.
// On a machine with no sandbox it stores no PATH, keeps no fault and refuses
// every folder.
func newSettingsService(store *settings.Store, sb sandboxer, state sandbox.State, kubetail bash.Paths, resolvePath func(context.Context) ([]string, error), fault string) *settings.Service {
	if !state.Available {
		return settings.NewService(store, nil, nil, nil, "")
	}
	home, _ := os.UserHomeDir()
	boundaries := func() foldercheck.Boundaries {
		sys := sb.System(home)
		b := foldercheck.NewBoundaries(sb.Never(home), kubetail.DeniedDirs, sys.Files, home, kubetail.Links)
		b.Reads = sys.Reads.Outside(kubetail.DeniedDirs...)
		return b
	}
	return settings.NewService(store, boundaries, resolvePath, filepath.SplitList(bash.DefaultPath), fault)
}

// setShellPath stores the PATH the launch read from the login shell, and
// answers whether it changed the stored one. A write that fails changes
// nothing and is not a startup error.
func setShellPath(ctx context.Context, svc *settings.Service, path []string) bool {
	changed, err := svc.SetShellPath(ctx, path)
	if err != nil {
		slog.Warn("shell PATH not stored", "err", err)
	}
	return changed
}

// probeExecutables reads the registered executables and starts a probe of
// them. A read that fails starts none, the curated executables' included, and
// is a warning, not a startup error.
func probeExecutables(ctx context.Context, read func(context.Context) ([]settings.Executable, error), start func([]settings.Executable)) {
	registered, err := read(ctx)
	if err != nil {
		slog.Warn("executables not read; no probe started", "err", err)
		return
	}
	start(registered)
}

// sandboxStateOf is whether sandboxed Bash is offered: a sandbox with no shell
// has no command to confine.
func sandboxStateOf(shellFound bool, probed sandbox.State) sandbox.State {
	if !shellFound {
		return sandbox.State{Reason: "no shell was found"}
	}
	return probed
}

// sweepRunFolders removes the folders a Local-Server that is gone left in runs: its
// sandboxed runs' directories and TMPDIRs.
func sweepRunFolders(runs rundir.Paths) {
	rundir.Sweep(runs.RunsDir)
	rundir.Sweep(runs.TmpDir)
}

// cloudPlatformsFor is the cloud platforms a sandboxed run may reach: the
// build's, over kc and the GitHub connector gh, or a test's in their place. A
// machine with no sandbox has none, so it offers no switch.
func cloudPlatformsFor(state sandbox.State, configured []bash.CloudPlatform, kc *kubeconfig.Service, gh *github.Service) []bash.CloudPlatform {
	switch {
	case !state.Available:
		return nil
	case configured != nil:
		return configured
	}
	return builtCloudPlatforms(kc, gh)
}

// cloudTargets is each cloud platform's target, in the build's order.
func cloudTargets(platforms []bash.CloudPlatform) []permissions.Target {
	targets := make([]permissions.Target, 0, len(platforms))
	for _, p := range platforms {
		targets = append(targets, p.Target())
	}
	return targets
}
