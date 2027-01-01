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

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// readFailure is what a failed read of one instance says of it. Every way a tail meets
// one, a probe, a joiner's probe, a demand, a page's demand too, a follow's try or its
// ending, reads it through failureOf, and actionOn says what the tail does about most.
type readFailure int

const (
	// failureExcludes is a read the cluster refused for good, a 403 or another status
	// under 500 (kubelet.FailDenied, kubelet.FailEnded): it excludes its instance, and
	// the tail goes on, denied where the cluster refused it, else read-failed
	// (readExclusion).
	failureExcludes readFailure = iota
	// failureFatal ends the tail: a 401, a revoked claim or a cluster that answers as
	// another server (kubelet.FatalError).
	failureFatal
	// failureUnserved is a previous log the cluster no longer serves: the file's lines
	// are all there is of it (reader.unserved).
	failureUnserved
	// failureMoved is an instance the view has moved on from: a pod the cluster says
	// is deleted, or an instance the mirror no longer shows where the read asked for
	// it. The mirror says what became of it, so it is neither failed nor excluded: its
	// reader waits for the view's next resolve, which sends what the file holds of it.
	failureMoved
	// failureStale is a status that does not answer for the instance, as of a container
	// that waits to start again (logsync.ErrStale): it is neither failed nor excluded,
	// and the view's next resolve says how it is served.
	failureStale
	// failureRetryable is a failure a later try may mend, its tries spent
	// (kubelet.FailTransient, kubelet.FailLimit).
	failureRetryable
)

// failureAction is what a tail does about a failed read of one of its instances.
type failureAction int

const (
	// actionRetry leaves the read to its next try: a live demand's, or the follow a
	// joining reader asks for. The instance's outage bounds the tries.
	actionRetry failureAction = iota
	// actionAwaitView leaves the reader at its place until the view's next resolve says
	// what became of its instance.
	actionAwaitView
	// actionNameUnserved names the previous log (tail.nameUnserved) and reads it from
	// the file alone.
	actionNameUnserved
	// actionExclude excludes the instance by the failure (readExclusion).
	actionExclude
	// actionEndTail ends the tail with the failure (kubelet.FatalError).
	actionEndTail
)

// actionOn is what f, a failed probe or demand or the failure a follow ended by, asks a
// tail to do. again is whether the read has a next try: a live demand's has, but not
// the probe of a tail that opens, nor a follow that has ended. The caller says which
// readers it acts on.
func actionOn(f readFailure, again bool) failureAction {
	switch {
	case f == failureFatal:
		return actionEndTail
	case f == failureUnserved:
		return actionNameUnserved
	case f == failureMoved, f == failureStale:
		return actionAwaitView
	case f == failureRetryable && again:
		return actionRetry
	}
	return actionExclude
}

// failureOf is what err, a failed read of one instance or the failure its follow ended
// by, asks of its tail. Whether a status answers for the instance is the read's to say:
// a probe by its error (failureStale) and a demand by logsync.Outcome.Stale, and a
// follow tries a stale status again. An unauthorized refusal already made of a 401
// reads as retryable here and as fatal to fatalOf, so a caller that can hold one asks
// fatalOf first.
func failureOf(err error) readFailure {
	rf, _ := refusal.As(err)
	kind := kubelet.FailureKind(err)
	switch {
	case kubelet.FatalError(err) != nil:
		return failureFatal
	case rf.Code == refusal.CodeStreamSkipped:
		return failureUnserved
	case kind == kubelet.FailGone, errors.Is(err, logsync.ErrMoved):
		return failureMoved
	case errors.Is(err, logsync.ErrStale):
		return failureStale
	case kind == kubelet.FailTransient, kind == kubelet.FailLimit:
		return failureRetryable
	}
	return failureExcludes
}

// demandFailure is what a demand's failed read, o, asks of its tail: its cause's
// (failureOf), but stale where the status that excludes does not answer for the
// instance (logsync.Outcome.Stale).
func demandFailure(o logsync.Outcome) readFailure {
	f := failureOf(o.Cause)
	if f == failureExcludes && o.Stale {
		return failureStale
	}
	return f
}

// readExclusion is the exclusion of st's instance by err, a read that excludes it
// (failureExcludes), in the words of a page's demand that ends the same way (logsync's
// tried). A demand's cause has those words already, and the message says them once:
// before the status it met, or with no status, as the cause has them.
func readExclusion(st stream, err error) Exclusion {
	reason, message := refusal.CodeReadFailed, "reading this log failed: "
	if kubelet.FailureKind(err) == kubelet.FailDenied {
		reason, message = refusal.CodeDenied, "the cluster refused to show this log: "
	}
	if se, ok := errors.AsType[*kubelet.StatusError](err); ok {
		err = se
	} else if rf, ok := refusal.As(err); ok && rf.Code == reason {
		message = ""
	}
	return Exclusion{Stream: st.lineKey(), Instance: st.gen.instance, Reason: reason, Message: message + err.Error()}
}
