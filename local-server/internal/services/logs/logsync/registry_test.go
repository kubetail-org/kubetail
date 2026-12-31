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

package logsync

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// A registry's context ends once its close has begun, and not before, with the cause
// the close was given, or errClosing with none.
func TestARegistrysContextEndsWithItsClose(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	for _, tc := range []struct {
		name  string
		close func(*Registry) error
		want  error
	}{
		{"with a cause", func(r *Registry) error { return r.CloseWith(boom) }, boom},
		{"with none", (*Registry).Close, errClosing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			file, _ := testFile(t, noJanitor)
			reg := NewRegistry(file, nil, nil, Timing{})
			require.NoError(t, reg.Context().Err())

			require.NoError(t, tc.close(reg))

			testutil.WaitClosed(t, reg.Context().Done(), "the registry's context")
			assert.Equal(t, tc.want, context.Cause(reg.Context()))
		})
	}
}

// fileClosedRegistry is a registry whose file has closed and whose own context has not
// learned of it yet: the watch runs some time after the close.
func fileClosedRegistry() *Registry {
	closed, cancel := context.WithCancel(context.Background())
	cancel()
	return &Registry{ctx: context.Background(), fileCtx: closed}
}

// A closed file refuses a handle at once, before the registry's context has ended.
func TestAClosedFileRefusesAHandleBeforeTheRegistryLearnsOfIt(t *testing.T) {
	t.Parallel()

	_, err := fileClosedRegistry().Handle(1, web1, Caller{})

	assert.ErrorIs(t, err, errFileClosed)
}

// Nor does it let a follow be joined.
func TestAClosedFileLetsNoFollowBeJoined(t *testing.T) {
	t.Parallel()
	s := newSyncer(fileClosedRegistry(), 1, web1)

	_, _, err := s.joinFollow(t.Context())

	assert.ErrorIs(t, err, errFileClosed)
}

// A demand the registry's end cut gets the registry's cause, whatever cancel or closed
// file its read ended with. A fatal answer the read met first stays the demand's.
func TestADemandCutByTheRegistrysEndGetsItsCause(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	file, _ := testFile(t, noJanitor)
	closed := NewRegistry(file, nil, nil, Timing{})
	require.NoError(t, closed.CloseWith(boom))
	moved := fmt.Errorf("reading: %w", cluster.ErrIdentityMismatch)
	unauthorized := refusal.New(refusal.CodeUnauthorized, "the cluster refused to show this log")
	for _, tc := range []struct {
		name string
		reg  *Registry
		err  error
		want error
	}{
		{"a waiting demand", closed, nil, boom},
		{"a read the close cancelled", closed, context.Canceled, boom},
		{"a read that found another server", closed, moved, moved},
		{"a read the cluster refused", closed, unauthorized, unauthorized},
		{"a read whose claim was revoked", closed, kubelet.ErrRevoked, kubelet.ErrRevoked},
		{"a file closed under the registry", fileClosedRegistry(), nil, errFileClosed},
		{"a syncer that ended with its registry running", &Registry{ctx: context.Background(), fileCtx: context.Background()}, nil, errSyncerEnded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, tc.reg.endedBy(tc.err))
		})
	}
}
