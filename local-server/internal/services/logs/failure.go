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

// readFailure is what a read of one instance that failed after its tries asks of its
// reader. Every way a tail meets such a failure, a probe, a joiner's probe or a demand,
// a page's demand too, reads it through failureOf, so each answers it the same way. A follow's failure is
// its own to try again, but for a fatal one (logsync.FollowState.Fatal).
type readFailure int

const (
	// failureExcludes is a read that excludes its instance, and the tail goes on:
	// denied where the cluster refused it, else read-failed (readExclusion).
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
)

// failureOf is what err, a failed read of one instance, asks of its tail.
func failureOf(err error) readFailure {
	rf, _ := refusal.As(err)
	switch {
	case kubelet.FatalError(err) != nil:
		return failureFatal
	case rf.Code == refusal.CodeStreamSkipped:
		return failureUnserved
	case kubelet.FailureKind(err) == kubelet.FailGone, errors.Is(err, logsync.ErrMoved):
		return failureMoved
	}
	return failureExcludes
}

// readExclusion is the exclusion of st's instance by err, a read that excludes it
// (failureExcludes), in the words of a page's demand that ends the same way (logsync's
// tried).
func readExclusion(st stream, err error) Exclusion {
	reason, message := refusal.CodeReadFailed, "reading this log failed: "
	if kubelet.FailureKind(err) == kubelet.FailDenied {
		reason, message = refusal.CodeDenied, "the cluster refused to show this log: "
	}
	return Exclusion{Stream: st.lineKey(), Instance: st.gen.instance, Reason: reason, Message: message + err.Error()}
}
