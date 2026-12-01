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

package app

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/run/loginshell"
)

// stallingSandbox's Never is a stalled mount: it closes started, then blocks
// until release closes.
type stallingSandbox struct {
	refusingSandbox
	started, release chan struct{}
}

func (s *stallingSandbox) Never(string) []string {
	close(s.started)
	<-s.release
	return nil
}

// The Start shuts the denied-always list and Kubetail's directories.
func TestShellStartShutsTheNeverList(t *testing.T) {
	t.Parallel()

	sb := &refusingSandbox{never: []string{"/never"}}
	kubetailDirs := []string{t.TempDir()}
	start, err := shellStart(t.Context(), sb, kubetailDirs, t.TempDir())
	require.NoError(t, err)

	_, _, err = start(t.Context(), "/bin/sh", nil, nil)
	require.Error(t, err)
	require.Len(t, sb.runs, 1)
	assert.Equal(t, []string{"/never"}, sb.runs[0].Policy.Always.Deny)
	assert.Equal(t, kubetailDirs, sb.runs[0].Policy.Always.Kubetail)
}

// A denied-always list that does not come before the deadline is no Start.
func TestShellStartGivesUpOnAStalledDenyList(t *testing.T) {
	t.Parallel()

	sb := &stallingSandbox{started: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(func() { close(sb.release) })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	type answer struct {
		start loginshell.Start
		err   error
	}
	answered := make(chan answer, 1)
	go func() {
		start, err := shellStart(ctx, sb, nil, t.TempDir())
		answered <- answer{start, err}
	}()
	// The deadline passes while Never is stalled, which it stays until cleanup.
	testutil.Wait(t, sb.started, "the deny list's read")
	cancel()
	a := testutil.Recv(t, answered, "shellStart's answer while Never is stalled")
	require.Nil(t, a.start)
	require.ErrorIs(t, a.err, errShellTimeout)
}

// A home that does not resolve is no Start: the denied-always list would lack
// the home's own denials.
func TestShellStartNeedsAHome(t *testing.T) {
	for _, home := range []string{"", "relative"} {
		t.Run(home, func(t *testing.T) {
			// It sets HOME, process state, so it stays serial.
			t.Setenv("HOME", home)

			start, err := shellStart(t.Context(), &refusingSandbox{}, nil, t.TempDir())
			require.Nil(t, start)
			require.ErrorIs(t, err, errNoHome)
		})
	}
}
