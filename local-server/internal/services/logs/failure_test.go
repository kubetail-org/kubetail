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
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// Every way a tail meets a failed read answers it by one classification: a fatal one
// ends the tail, an unserved previous log and a gone pod are no failure, one a try may
// mend is retryable, and any other excludes the instance (G27, G42).
func TestAFailedReadAsksOneThingOfItsTail(t *testing.T) {
	t.Parallel()
	status := func(code int) error { return &kubelet.StatusError{Code: code} }
	for _, tc := range []struct {
		name string
		err  error
		want readFailure
	}{
		{"a 401", status(http.StatusUnauthorized), failureFatal},
		{"a revoked claim", fmt.Errorf("reading: %w", kubelet.ErrRevoked), failureFatal},
		{"another server", cluster.ErrIdentityMismatch, failureFatal},
		{"an unserved previous log", fmt.Errorf("%w: %w", refusal.New(refusal.CodeStreamSkipped, "the cluster no longer serves this previous log"), status(http.StatusBadRequest)), failureUnserved},
		{"a gone pod", &kubelet.StatusError{Code: http.StatusNotFound, PodGone: true}, failureMoved},
		{"an instance the mirror shows no more", fmt.Errorf("probing: %w", logsync.ErrMoved), failureMoved},
		{"an unserved previous log of a gone pod", fmt.Errorf("%w: %w", refusal.New(refusal.CodeStreamSkipped, "the cluster no longer serves this previous log"), &kubelet.StatusError{Code: http.StatusNotFound, PodGone: true}), failureUnserved},
		{"a status that is not the instance's", fmt.Errorf("%w: %w", logsync.ErrStale, status(http.StatusBadRequest)), failureStale},
		{"a 403", status(http.StatusForbidden), failureExcludes},
		{"a 404 of another kind", status(http.StatusNotFound), failureExcludes},
		{"a 400", status(http.StatusBadRequest), failureExcludes},
		{"tries spent", errors.New("the connection broke"), failureRetryable},
		{"a 503", status(http.StatusServiceUnavailable), failureRetryable},
		{"a 429", status(http.StatusTooManyRequests), failureRetryable},
		{"a too-loud second", fmt.Errorf("reading: %w", kubelet.LoudSecond{}), failureRetryable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, failureOf(tc.err))
		})
	}
}

// A read that excludes its instance names it as denied where the cluster refused it,
// else as read-failed, with the failure's own words (G27).
func TestAReadExclusionSaysWhy(t *testing.T) {
	t.Parallel()
	st := web1Stream()

	denied := readExclusion(st, &kubelet.StatusError{Code: http.StatusForbidden, Message: "forbidden"})
	failed := readExclusion(st, errors.New("the connection broke"))

	assert.Equal(t, refusal.CodeDenied, denied.Reason)
	assert.Contains(t, denied.Message, "the cluster refused to show this log: ")
	// A demand's cause wraps the status in these words already.
	words := refusal.New(refusal.CodeDenied, "the cluster refused to show this log")
	assert.Equal(t, denied, readExclusion(st, fmt.Errorf("%w: %w", words, &kubelet.StatusError{Code: http.StatusForbidden, Message: "forbidden"})))
	assert.Equal(t, Exclusion{Stream: st.lineKey(), Instance: st.gen.instance, Reason: refusal.CodeReadFailed, Message: "reading this log failed: the connection broke"}, failed)
	// A demand's cause with no status keeps its words, said once.
	spent := fmt.Errorf("%w: %w", refusal.New(refusal.CodeReadFailed, "reading this log failed"), errors.New("the connection broke"))
	assert.Equal(t, failed, readExclusion(st, spent))
}

// A demand's status that excludes, but does not answer for the instance, is stale: the
// view's next resolve says how the instance is served. One that answers for it
// excludes, and a stale answer of another kind keeps its class.
func TestADemandsStaleFailureIsStale(t *testing.T) {
	t.Parallel()
	ended := &kubelet.StatusError{Code: http.StatusBadRequest}

	assert.Equal(t, failureStale, demandFailure(logsync.Outcome{Ending: logsync.Ended, Cause: ended, Stale: true}))
	assert.Equal(t, failureExcludes, demandFailure(logsync.Outcome{Ending: logsync.Ended, Cause: ended}))
	assert.Equal(t, failureRetryable, demandFailure(logsync.Outcome{Ending: logsync.Failed, Cause: errors.New("the connection broke"), Stale: true}))
}

// What a tail does about a failed read with no next try, and with one, for every kind of
// failure.
func TestAFailedReadAsksOneActionOfItsTail(t *testing.T) {
	t.Parallel()
	status := func(code int) error { return &kubelet.StatusError{Code: code} }
	seen := map[kubelet.Failure]bool{}
	for _, tc := range []struct {
		name        string
		err         error
		last, again failureAction
	}{
		{"a 401", status(http.StatusUnauthorized), actionEndTail, actionEndTail},
		{"a 403", status(http.StatusForbidden), actionExclude, actionExclude},
		{"a 400", status(http.StatusBadRequest), actionExclude, actionExclude},
		{"a status that is not the instance's", fmt.Errorf("%w: %w", logsync.ErrStale, status(http.StatusBadRequest)), actionAwaitView, actionAwaitView},
		{"an unserved previous log", errSkipped, actionNameUnserved, actionNameUnserved},
		{"a gone pod", &kubelet.StatusError{Code: http.StatusNotFound, PodGone: true}, actionAwaitView, actionAwaitView},
		{"an instance the mirror shows no more", logsync.ErrMoved, actionAwaitView, actionAwaitView},
		{"a 503", status(http.StatusServiceUnavailable), actionExclude, actionRetry},
		{"a too-loud second", kubelet.LoudSecond{}, actionExclude, actionRetry},
	} {
		seen[kubelet.FailureKind(tc.err)] = true

		assert.Equal(t, tc.last, actionOn(failureOf(tc.err), false), tc.name)
		assert.Equal(t, tc.again, actionOn(failureOf(tc.err), true), "%s, with a next try", tc.name)
	}
	for kind := kubelet.FailFatal; kind <= kubelet.FailLimit; kind++ {
		assert.True(t, seen[kind], "no case for failure kind %d", kind)
	}
}
