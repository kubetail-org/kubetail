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

package rundir

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
)

// removeTo removes a folder, then sends its name to removed.
func removeTo(removed chan<- string) func(string) error {
	return func(dir string) error {
		err := os.Remove(dir)
		removed <- dir
		return err
	}
}

// A caller whose context ends while its folder is being made returns at once;
// the stalled call keeps its slot until it returns, then removes the folder no
// one took.
func TestAFolderMadeAfterTheCallerGaveUpIsRemoved(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "run")
	started, release, returned := make(chan struct{}), make(chan struct{}), make(chan struct{})
	makeDirs := func() (string, error) {
		defer close(returned)
		close(started)
		<-release
		return dir, os.Mkdir(dir, 0o700)
	}
	ctx, cancel := context.WithCancel(t.Context())
	removed := make(chan string, 1)
	answered := make(chan error, 1)
	go func() {
		_, err := MakeOwned(ctx, makeDirs, removeTo(removed), "not removed")
		answered <- err
	}()
	testutil.Wait(t, started, "the folder's making")
	cancel()

	require.ErrorIs(t, testutil.Recv(t, answered, "the caller's answer while the making stalls"), context.Canceled)
	select {
	case <-returned:
		t.Fatal("the stalled call returned before its release")
	default:
	}

	close(release)
	assert.Equal(t, dir, testutil.Recv(t, removed, "the orphan's removal"))
	testutil.Wait(t, returned, "the stalled call's return")
	assert.NoDirExists(t, dir)
}

// A caller that waits gets the folder, or the error, makeDirs answered, and
// nothing is removed.
func TestAFolderMadeInTimeIsTheCallers(t *testing.T) {
	t.Parallel()

	noRemove := func(string) error {
		t.Error("a folder the caller took was removed")
		return nil
	}
	dir := filepath.Join(t.TempDir(), "run")
	got, err := MakeOwned(t.Context(), func() (string, error) { return dir, os.Mkdir(dir, 0o700) }, noRemove, "not removed")
	require.NoError(t, err)
	assert.Equal(t, dir, got)
	assert.DirExists(t, dir)

	refused := errors.New("refused")
	_, err = MakeOwned(t.Context(), func() (string, error) { return "", refused }, noRemove, "not removed")
	assert.ErrorIs(t, err, refused)
}

// A caller whose context has ended makes nothing.
func TestAnEndedCallerMakesNothing(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := MakeOwned(ctx, func() (string, error) {
		t.Error("made a folder for a caller that had gone")
		return "", nil
	}, func(string) error { return nil }, "not removed")
	assert.ErrorIs(t, err, context.Canceled)
}

// A folder made after the caller's context ended is removed, never handed to
// the caller, even when makeDirs returns before the caller sees the end.
func TestAFolderMadeAfterTheContextEndedIsNeverTheCallers(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "run")
	ctx, cancel := context.WithCancel(t.Context())
	removed := make(chan string, 1)
	_, err := MakeOwned(ctx, func() (string, error) {
		cancel()
		return dir, os.Mkdir(dir, 0o700)
	}, removeTo(removed), "not removed")

	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, dir, testutil.Recv(t, removed, "the late folder's removal"))
	assert.NoDirExists(t, dir)
}

// A removal under way when the wait ends is left to run to its end.
func TestAStalledRemovalOutlivesItsWait(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "run")
	require.NoError(t, os.Mkdir(dir, 0o700))
	started, release, removed := make(chan struct{}), make(chan struct{}), make(chan struct{})
	remove := func() error {
		defer close(removed)
		close(started)
		<-release
		return os.Remove(dir)
	}

	ctx, cancel := context.WithCancel(t.Context())
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		removeBounded(ctx, remove, "not removed")
	}()
	testutil.Wait(t, started, "the removal's start")
	cancel()
	testutil.Wait(t, returned, "removeBounded past its wait")
	assert.DirExists(t, dir)

	close(release)
	testutil.Wait(t, removed, "the removal's end")
	assert.NoDirExists(t, dir)
}

// A removal that fails, or finds no slot before its wait ends, is logged.
func TestAFailedRemovalIsLogged(t *testing.T) {
	// CaptureLogs swaps the process's default logger, so this test stays serial.
	logs := testutil.CaptureLogs(t)

	RemoveOwned(func() error { return errors.New("busy") }, "could not remove it")
	assert.Contains(t, logs.String(), "could not remove it")

	ended, cancel := context.WithCancel(t.Context())
	cancel()
	removeBounded(ended, func() error {
		t.Error("removed with no time to take a slot")
		return nil
	}, "found no slot")
	assert.Contains(t, logs.String(), "found no slot")
}
