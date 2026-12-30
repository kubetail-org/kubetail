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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
)

// A registry's context ends once its close has begun, and not before, with the cause
// the close was given, or a cancel with none.
func TestARegistrysContextEndsWithItsClose(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	for _, tc := range []struct {
		name  string
		close func(*Registry) error
		want  error
	}{
		{"with a cause", func(r *Registry) error { return r.CloseWith(boom) }, boom},
		{"with none", (*Registry).Close, context.Canceled},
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
