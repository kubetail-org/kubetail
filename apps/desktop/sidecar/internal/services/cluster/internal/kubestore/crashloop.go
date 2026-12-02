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

package kubestore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// The hold that keeps a crash-looping pod failing through its retries. A retry reads NotReady, or
// Running with no readiness probe, so the reason alone would read a loop as a recovery on every
// retry. The loop is read off the pod body alone, on the kubelet's clock alone: a container
// waiting in CrashLoopBackOff, or running a run that began at least initialBackOff after a last
// run shorter than backOffResetAfter: the gap a back-off leaves. A pod in a loop is failing
// whatever its reason. A back-off holds with no deadline, since its next write always comes; a
// retry holds until backOffResetAfter past its start, when the kubelet forgets the back-off. This
// is the one place a kubelet time meets the cache's clock. Each write reads the hold afresh, and
// the janitor ends one whose time has come, on a timer, so a pod that writes nothing more is
// released. A release is a guess, so the row remembers the loop: one seen again within
// backOffResetAfter of leaving takes its first sight back.

// backOffResetAfter is how long a container runs before the kubelet starts its back-off over,
// which ends a crash loop. crash_loop_onsets in query_views.sql uses the same span.
const backOffResetAfter = 10 * time.Minute

// holdBatchSize is how many ended holds one transaction releases. Each inflates and reads its
// pod's body under the writer, which a cache reopened after a large rollout would otherwise hold
// for every one.
const holdBatchSize = 100

// initialBackOff is the kubelet's shortest back-off: a restart this long or longer after the
// last run finished waited one out.
const initialBackOff = 10 * time.Second

// crashLoopReading is what a pod body shows of a crash loop, by the kubelet's clock alone.
type crashLoopReading struct {
	// BackingOff says a container waits out a back-off.
	BackingOff bool
	// RetryStartedAt is the latest retry's start in millis, 0 for none.
	RetryStartedAt int64
}

// readCrashLoop reads a pod body's crash loop off its init and regular containers. A finished
// pod and one being deleted show none: their containers' states are what they last were.
func readCrashLoop(pod map[string]any) crashLoopReading {
	var l crashLoopReading
	phase, _, _ := unstructured.NestedString(pod, "status", "phase")
	deleting, _, _ := unstructured.NestedString(pod, "metadata", "deletionTimestamp")
	if phase == "Succeeded" || phase == "Failed" || deleting != "" {
		return l
	}
	for _, field := range []string{"initContainerStatuses", "containerStatuses"} {
		for _, item := range nestedSlice(pod, "status", field) {
			c, _ := item.(map[string]any)
			if waiting, _ := nestedMap(c, "state", "waiting"); stringField(waiting, "reason") == "CrashLoopBackOff" {
				l.BackingOff = true
			}
			l.RetryStartedAt = max(l.RetryStartedAt, retryStartedAt(c))
		}
	}
	return l
}

// retryStartedAt is when a container's running retry started, 0 when it runs none: a run that
// began a back-off after a last run shorter than backOffResetAfter. A first crash, and one that
// ends a long run, restart at once. A time missing or before the epoch, as the zero time is, or
// a last run that ends before it starts, makes no retry.
func retryStartedAt(c map[string]any) int64 {
	started := millisAt(c, "state", "running", "startedAt")
	last, _ := nestedMap(c, "lastState", "terminated")
	lastStarted, lastFinished := millisAt(last, "startedAt"), millisAt(last, "finishedAt")
	if started <= 0 || lastStarted <= 0 || lastFinished < lastStarted ||
		started-lastFinished < initialBackOff.Milliseconds() ||
		lastFinished-lastStarted >= backOffResetAfter.Milliseconds() {
		return 0
	}
	return started
}

// loopHold is a crash loop's hold on a pod at one write.
type loopHold struct {
	// Looping says the pod is in a crash loop, and held failing.
	Looping bool
	// Until is when the hold ends, by the cache's clock, 0 for no deadline: a back-off's next
	// write always comes.
	Until int64
}

// holdAt resolves the reading at now, by the cache's clock. A retry holds until
// backOffResetAfter past its start, capped that far past now for a kubelet clock running ahead.
func (l crashLoopReading) holdAt(now int64) loopHold {
	if l.BackingOff {
		return loopHold{Looping: true}
	}
	if l.RetryStartedAt == 0 {
		return loopHold{}
	}
	until := min(l.RetryStartedAt, now) + backOffResetAfter.Milliseconds()
	if until <= now {
		return loopHold{}
	}
	return loopHold{Looping: true, Until: until}
}

// holdStatus is a pod's status under h. A held pod is failing whatever its reason; a reading
// the hold made failing has no time of the cluster's, since the one it carries is its reason's.
func holdStatus(status objectStatus, h loopHold) objectStatus {
	if h.Looping && status.Verdict != verdictFailing {
		status.Verdict, status.ClusterAt = verdictFailing, 0
	}
	return status
}

// podsKind is the kind a release is announced on.
var podsKind = Kind{APIVersion: "v1", Kind: "Pod", Resource: "pods"}

// releaseCrashLoopHolds ends each hold whose time is at or before now, f.holdBatch to a
// transaction, each announced as it commits.
func releaseCrashLoopHolds(ctx context.Context, f *file, now int64) error {
	return f.writeBatches(ctx, podsKind, func(st stmts, stamp writeStamp) (bool, error) {
		holds, err := endedHolds(ctx, st, now, f.holdBatch)
		if err != nil {
			return false, err
		}
		for _, h := range holds {
			if err := h.release(ctx, st, stamp); err != nil {
				return false, err
			}
		}
		return len(holds) < f.holdBatch, nil
	})
}

// releaseEndedHold ends pod uid's hold if its time has come by the write at stamp, so the write
// that follows reads the row as it would after the janitor's release.
func releaseEndedHold(ctx context.Context, st stmts, uid string, stamp writeStamp) error {
	h := endedHold{uid: uid}
	err := st.QueryRow(ctx, stmtSelectEndedCrashLoopHoldOf, uid, stamp.wall).Scan(&h.reason, &h.raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return h.release(ctx, st, stamp)
}

// endHolds ends the holds that ended by now and returns when the next one ends, 0 for none. It
// takes the writer only when a hold has ended.
func endHolds(ctx context.Context, f *file, now int64) (int64, error) {
	next, err := earliestHold(ctx, f)
	if err != nil || next == 0 || next > now {
		return next, err
	}
	if err := releaseCrashLoopHolds(ctx, f, now); err != nil {
		return 0, err
	}
	return earliestHold(ctx, f)
}

// earliestHold is when the next hold ends, 0 for none.
func earliestHold(ctx context.Context, f *file) (int64, error) {
	var next sql.NullInt64
	if err := f.set.Stmts().QueryRow(ctx, stmtSelectEarliestCrashLoopHold).Scan(&next); err != nil {
		return 0, fmt.Errorf("read earliest hold: %w", err)
	}
	return next.Int64, nil
}

// holdTimer is the janitor's pass over the holds: it ends those that have ended and fires when
// the next one ends, nil for none, so a pod that writes nothing more is released on time. A
// failure is logged and tried again on the next pass.
func holdTimer(ctx context.Context, f *file) <-chan time.Time {
	now := f.now()
	next, err := endHolds(ctx, f, now)
	if err != nil {
		warn(ctx, f, "kubestore: crash loop release failed", err)
		return nil
	}
	if next == 0 {
		return nil
	}
	// From a fresh reading: the deadline may have passed while endHolds waited on the database.
	return f.after(time.Duration(next-f.now()) * time.Millisecond)
}

// endedHold is a held pod whose hold has ended, with its stored body.
type endedHold struct {
	uid, reason string
	raw         []byte
}

// status is the status the pod's body gives with no hold, so a release leaves what a write of
// the same body would. A body that does not read gives its stored reason's verdict and no time
// of the cluster's: a damaged row is released all the same.
func (h endedHold) status() objectStatus {
	fallback := objectStatus{Reason: h.reason, Verdict: podStatusVerdict(h.reason)}
	body, err := decompressRaw(h.raw)
	if err != nil {
		return fallback
	}
	var u unstructured.Unstructured
	if err := u.UnmarshalJSON(body); err != nil {
		return fallback
	}
	return podStatus(u.Object, conditionsOf(&u))
}

// release ends the hold at stamp: the pod takes the status its body gives with no hold, first
// seen then, at a write position of its own so a watch reads it.
func (h endedHold) release(ctx context.Context, st stmts, stamp writeStamp) error {
	status := h.status()
	_, err := st.Exec(ctx, stmtReleaseCrashLoopHold,
		h.uid, status.Verdict, stamp.wall, stamp.seq, nullableInt64(status.ClusterAt))
	return err
}

// endedHolds are the limit holds that ended first by at.
func endedHolds(ctx context.Context, st stmts, at int64, limit int) ([]endedHold, error) {
	rows, err := st.Query(ctx, stmtSelectEndedCrashLoopHolds, at, limit)
	if err != nil {
		return nil, fmt.Errorf("read ended holds: %w", err)
	}
	defer rows.Close()
	var out []endedHold
	for rows.Next() {
		var h endedHold
		if err := rows.Scan(&h.uid, &h.reason, &h.raw); err != nil { // coverage:ignore uid is the primary key, the reason is selected non-NULL and the body is NOT NULL
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}
