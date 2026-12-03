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
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb/appdbtest"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/permissions"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/sandbox"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/settings"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/tools/bash"
)

// Sandboxed Bash is offered where a shell was found and the probe found a
// sandbox; the reason is the probe's, or that there is no shell.
func TestTheSandboxStateIsTheShellAndTheProbe(t *testing.T) {
	t.Parallel()

	found := sandbox.State{Available: true, Reason: "bwrap at /usr/bin/bwrap"}
	missing := sandbox.State{Reason: "bwrap was not found"}

	assert.Equal(t, sandbox.State{Available: true, Reason: "bwrap at /usr/bin/bwrap"}, sandboxStateOf(true, found))
	assert.Equal(t, sandbox.State{Reason: "bwrap was not found"}, sandboxStateOf(true, missing))
	assert.Equal(t, sandbox.State{Reason: "no shell was found"}, sandboxStateOf(false, found))
}

// A sandbox with no shell confines no command, so it offers no network either.
func TestNoShellOffersNoNetwork(t *testing.T) {
	t.Parallel()

	found := sandbox.State{Available: true, Reason: "bwrap at /usr/bin/bwrap", NetworkAvailable: true}

	assert.Equal(t, found, sandboxStateOf(true, found))
	got := sandboxStateOf(false, found)
	assert.False(t, got.NetworkAvailable)
	assert.Empty(t, got.NetworkReason)
}

// On a machine with no sandbox the service stores no shell PATH and keeps no
// fault, and a write that fails at Start is a warning, not a startup error.
func TestASecurityServiceWithNoSandboxSyncsNothing(t *testing.T) {
	// CaptureLogs swaps the process's default logger, so this test stays serial.
	store, err := settings.Open(appdbtest.Open(t))
	require.NoError(t, err)
	svc := newSettingsService(store, nil, nil, sandbox.State{}, bash.Paths{}, nil, nil, startupValues{fault: "timeout"})
	assert.Empty(t, svc.PathFault())

	log := testutil.CaptureLogs(t)
	assert.False(t, setShellPath(t.Context(), svc, []string{t.TempDir()}), "nothing changed")
	assert.Contains(t, log.String(), "shell PATH not stored")
}

// A probe after a read of the shell probes the registered executables as
// read; a read that fails starts no probe, the curated executables' included,
// and is a warning.
func TestAProbeAfterAShellReadReadsTheRegisteredExecutables(t *testing.T) {
	// CaptureLogs swaps the process's default logger, so this test stays serial.
	k9s := []settings.Executable{{Name: "k9s", Invocation: "k9s version"}}
	var started [][]settings.Executable
	start := func(registered []settings.Executable) { started = append(started, registered) }

	probeExecutables(t.Context(), func(context.Context) ([]settings.Executable, error) { return k9s, nil }, start)
	assert.Equal(t, [][]settings.Executable{k9s}, started)

	log := testutil.CaptureLogs(t)
	probeExecutables(t.Context(), func(context.Context) ([]settings.Executable, error) { return nil, errors.New("boom") }, start)
	assert.Len(t, started, 1, "no probe started")
	assert.Contains(t, log.String(), "executables not read")
}

// The resolver and the chat service list the build's cloud platforms in its
// order.
func TestCloudTargetsKeepTheBuildsOrder(t *testing.T) {
	t.Parallel()

	got := cloudTargets([]bash.CloudPlatform{targetOnly(permissions.GCP), targetOnly(permissions.AWS)})
	assert.Equal(t, []permissions.Target{permissions.GCP, permissions.AWS}, got)
	assert.Empty(t, cloudTargets(nil))
}

// With a sandbox the cloud platforms are the build's, or a test's in their
// place; without one there are none.
func TestCloudPlatformsNeedASandbox(t *testing.T) {
	t.Parallel()

	sandboxed := sandbox.State{Available: true}
	configured := []bash.CloudPlatform{targetOnly(permissions.AWS)}
	assert.Equal(t, cloudTargets(builtCloudPlatforms(nil, nil)), cloudTargets(cloudPlatformsFor(sandboxed, nil, nil, nil)))
	assert.Equal(t, []permissions.Target{permissions.AWS}, cloudTargets(cloudPlatformsFor(sandboxed, configured, nil, nil)))
	assert.Empty(t, cloudPlatformsFor(sandbox.State{Reason: "no bwrap"}, nil, nil, nil))
	assert.Empty(t, cloudPlatformsFor(sandbox.State{}, configured, nil, nil))
}

// targetOnly is a cloud platform that names its target and mounts nothing.
type targetOnly permissions.Target

func (p targetOnly) Target() permissions.Target { return permissions.Target(p) }

func (targetOnly) Mount(context.Context, bash.CloudRun) (bash.CloudMount, error) {
	return bash.CloudMount{}, nil
}
