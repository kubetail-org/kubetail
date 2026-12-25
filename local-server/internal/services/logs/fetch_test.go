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

package logs

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A page that reaches code not built yet is an error that names the step, and the
// process goes on.
func TestAPageThatReachesUnbuiltCodeIsAnError(t *testing.T) {
	t.Parallel()
	svc, _ := serviceOver(t, sharedMirror(t), newLogServer())

	_, err := svc.Fetch(t.Context(), "7", FetchRequest{Scope: webScope, PageFrom: PageFromFirst})

	assert.EqualError(t, err, "logs: not implemented: step 4")
}

// A page query that cannot be acquired gives back what it took and returns its error.
func TestAPageQueryThatCannotBeAcquiredReturnsItsError(t *testing.T) {
	t.Parallel()
	f := sharedMirror(t)
	f.acquireErr = errors.New("no connection")
	svc, _ := serviceOver(t, f, newLogServer())

	_, _, err := svc.acquirePageQuery(t.Context(), "7", pageSpec{cursor: pageCursor{scope: webScope}})

	assert.EqualError(t, err, "no connection")
}

// A page query whose acquiring reaches code not built yet gives back the claim it took.
func TestAPageQueryThatPanicsGivesBackItsClaim(t *testing.T) {
	t.Parallel()
	f := sharedMirror(t)
	svc, _ := serviceOver(t, f, newLogServer())

	acquire := func() (err error) {
		defer recoverUnbuilt(&err)
		_, _, err = svc.acquirePageQuery(t.Context(), "7", pageSpec{cursor: pageCursor{scope: webScope}})
		return err
	}

	require.EqualError(t, acquire(), "logs: not implemented: step 4")
	assert.Equal(t, int32(1), f.lease.released.Load())
}
