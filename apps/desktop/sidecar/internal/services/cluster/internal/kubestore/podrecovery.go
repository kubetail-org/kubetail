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
	"strconv"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// A pod coming back from a crash: a running container that has run before, whether the kubelet
// made it wait out a back-off or restarted it at once. The row reads Recovering · Starting
// (failing) until the retry is proven, Recovering · Running (pending) for recoveringFor after
// that, then its ordinary status, so a crash loop's retries never read as healthy. The rules are the ADR's
// (docs/adr/2026-12-07-read-a-crash-loops-retry-as-recovering.md).
//
// The reading is not the body's alone. The ten minutes count from the cache's first sight of
// Recovering · Running, so a write reads the row it replaces (storedStatus), and the row's
// status_expires_at is when its status stops being true if nothing else happens. The janitor
// rereads a pod then (rereadExpiredStatuses).

// The labels of a retry, behind `Init:` for an init container's.
const (
	recoveringStarting = "Recovering · Starting"
	recoveringRunning  = "Recovering · Running"
)

const (
	// provenAfter is how long a retry with no readiness probe runs before it is proven.
	provenAfter = time.Minute
	// recoveringFor is how long a proven retry reads Recovering · Running, how long a probed
	// retry may run unready before it takes its ordinary status, and how long after its start a
	// proven retry may first read Recovering · Running.
	recoveringFor = 10 * time.Minute
)

// expiryBatchSize is how many expired statuses one transaction rereads: each inflates its pod's
// body under the writer.
const expiryBatchSize = 100

// podsKind is the kind a reread is announced on.
var podsKind = Kind{APIVersion: "v1", Kind: "Pod", Resource: "pods"}

// retry is one container running a retry.
type retry struct {
	// startedAt is when the retry started, by the kubelet's clock, in unix milliseconds.
	startedAt int64
	// probed says the container has a readiness probe, and ready that it passes.
	probed, ready bool
}

// podRetries are the retries that can decide a pod's status, read off its body alone, and
// the prefix their label takes. A running init container's decide an `Init:` status; else
// the regular containers' decide it. A pod being deleted, a finished pod and one failing for
// another reason have none.
type podRetries struct {
	prefix  string
	retries []retry
	// restarts is the pod's restart_count, which tells a row's reading of an earlier run from
	// one of the run it holds now.
	restarts int64
}

// readPodRetries reads a pod body's retries, given its ordinary status and restart_count.
func readPodRetries(pod map[string]any, ordinary objectStatus, restarts int64) podRetries {
	phase, _, _ := unstructured.NestedString(pod, "status", "phase")
	if ordinary.Verdict == verdictFailing || phase == "Succeeded" || phase == "Failed" ||
		timeAt(pod, "metadata", "deletionTimestamp") != nil {
		return podRetries{}
	}
	if progress, initializing := strings.CutPrefix(ordinary.Label, "Init:"); initializing {
		done, _, _ := strings.Cut(progress, "/")
		i, err := strconv.Atoi(done)
		statuses := nestedSlice(pod, "status", "initContainerStatuses")
		if err != nil || i >= len(statuses) {
			return podRetries{}
		}
		c, _ := statuses[i].(map[string]any)
		// An init container has no readiness probe.
		if r, ok := retryOf(c); ok {
			return podRetries{prefix: "Init:", retries: []retry{r}, restarts: restarts}
		}
		return podRetries{}
	}
	out := podRetries{restarts: restarts}
	for _, item := range nestedSlice(pod, "status", "containerStatuses") {
		c, _ := item.(map[string]any)
		r, ok := retryOf(c)
		if !ok {
			continue
		}
		r.probed = hasReadinessProbe(pod, stringField(c, "name"))
		r.ready, _, _ = unstructured.NestedBool(c, "ready")
		out.retries = append(out.retries, r)
	}
	return out
}

// retryOf reads a container status's running retry: a run of a container that has run
// before. A run with no start time makes no retry.
func retryOf(c map[string]any) (retry, bool) {
	started := millisAt(c, "state", "running", "startedAt")
	_, ranBefore := nestedMap(c, "lastState", "terminated")
	if started <= 0 || (!ranBefore && intAt(c, "restartCount") == 0) {
		return retry{}, false
	}
	return retry{startedAt: started}, true
}

// hasReadinessProbe says the pod's container name has a readiness probe.
func hasReadinessProbe(pod map[string]any, name string) bool {
	for _, item := range nestedSlice(pod, "spec", "containers") {
		spec, _ := item.(map[string]any)
		if stringField(spec, "name") == name {
			_, ok := nestedMap(spec, "readinessProbe")
			return ok
		}
	}
	return false
}

// storedStatus is the status a pod's row holds, which a write replacing it reads.
type storedStatus struct {
	found bool
	label string
	// restarts is the row's restart_count.
	restarts int64
	// expiresAt is the row's status_expires_at, 0 for none.
	expiresAt int64
}

// startingUntil is when a retry not yet proven stops reading Recovering · Starting: provenAfter
// into a run with no probe, which proves it, and recoveringFor into a probed one, which then
// takes its ordinary status. A start the kubelet's clock puts after now counts from now, and
// no later than rowExpiry, the expiry the row holds for this run, 0 for none: a clock running
// ahead holds no pod for longer than the cache's clock allows.
func (r retry) startingUntil(now, rowExpiry int64) int64 {
	span := provenAfter
	if r.probed {
		span = recoveringFor
	}
	if r.startedAt <= now {
		return r.startedAt + span.Milliseconds()
	}
	until := now + span.Milliseconds()
	if rowExpiry > 0 {
		until = min(until, rowExpiry)
	}
	return until
}

// resolve is a pod's status at now, by the cache's clock, and when it stops being true, 0 for
// a status that holds until the next update.
//
// A retry reads Recovering · Starting until it is proven: by its probe, or by provenAfter of
// running with none. Proven, the pod reads Recovering · Running for recoveringFor from the
// write that first read it so, then its ordinary status. A retry that started recoveringFor
// ago opens no such window, so a restart long past reads as ordinary on a cache that first
// sees it now. An unproven retry decides before a proven one.
//
// The row speaks for the run the pod is on only at the same restart_count. There, a row that
// reads the ordinary status has ended its recovery, one that reads Recovering · Running has
// proven a retry with no probe, and a row's expiry is never pushed later by a write that
// reads the same label.
func (p podRetries) resolve(ordinary objectStatus, now int64, stored storedStatus) (objectStatus, int64) {
	sameRun := stored.found && stored.restarts == p.restarts
	if len(p.retries) == 0 || (sameRun && stored.label == ordinary.Label) {
		return ordinary, 0
	}
	starting, running := p.prefix+recoveringStarting, p.prefix+recoveringRunning
	wasRunning := sameRun && stored.label == running
	var startingExpiry int64
	if sameRun && stored.label == starting {
		startingExpiry = stored.expiresAt
	}

	// The unproven retry whose Recovering · Starting ends first, and the newest proven one.
	var startingUntil, startingAt, runningAt int64
	for _, r := range p.retries {
		until := r.startingUntil(now, startingExpiry)
		proven := r.ready
		if !r.probed {
			proven = wasRunning || now >= until
		}
		switch {
		case proven:
			if wasRunning || now-min(r.startedAt, now) < recoveringFor.Milliseconds() {
				runningAt = max(runningAt, r.startedAt)
			}
		case now < until:
			if startingUntil == 0 || until < startingUntil {
				startingUntil, startingAt = until, r.startedAt
			}
		}
	}
	if startingUntil > 0 {
		return objectStatus{Label: starting, Verdict: podStatusVerdict(starting), ClusterAt: startingAt}, startingUntil
	}
	if runningAt == 0 {
		return ordinary, 0
	}
	until := now + recoveringFor.Milliseconds()
	if wasRunning && stored.expiresAt > 0 {
		until = min(until, stored.expiresAt)
	}
	if until <= now {
		return ordinary, 0
	}
	return objectStatus{Label: running, Verdict: podStatusVerdict(running), ClusterAt: runningAt}, until
}

// storedStatusOf reads the status pod uid's row holds, for the write about to replace it.
func storedStatusOf(ctx context.Context, st stmts, uid string) (storedStatus, error) {
	s := storedStatus{found: true}
	err := st.QueryRow(ctx, stmtSelectStoredStatus, uid).Scan(&s.label, &s.expiresAt, &s.restarts)
	if errors.Is(err, sql.ErrNoRows) {
		return storedStatus{}, nil
	}
	return s, err
}

// rereadExpiredStatuses rereads each pod whose status expired by now, a batch to a transaction,
// and returns when the next status expires, 0 for none. It takes the writer only when one has
// expired.
func rereadExpiredStatuses(ctx context.Context, f *file, now int64) (int64, error) {
	next, err := nextStatusExpiry(ctx, f)
	if err != nil || next == 0 || next > now {
		return next, err
	}
	err = f.writeBatches(ctx, podsKind, func(st stmts, stamp writeStamp) (bool, error) {
		n, err := rereadStatuses(ctx, st, stamp, f.expiryBatch)
		return n < f.expiryBatch, err
	})
	if err != nil {
		return 0, fmt.Errorf("reread expired statuses: %w", err)
	}
	return nextStatusExpiry(ctx, f)
}

// nextStatusExpiry is when the next status expires, 0 for none.
func nextStatusExpiry(ctx context.Context, f *file) (int64, error) {
	var next sql.NullInt64
	if err := f.set.Stmts().QueryRow(ctx, stmtSelectNextStatusExpiry).Scan(&next); err != nil {
		return 0, fmt.Errorf("read next status expiry: %w", err)
	}
	return next.Int64, nil
}

// expiredStatus is a pod row whose status expired, with its stored body.
type expiredStatus struct {
	uid       string
	stored    storedStatus
	clusterAt int64
	raw       []byte
}

// rereadStatuses rereads up to limit pods whose status expired by the write's clock, and
// returns how many it read. Each takes the status its stored body gives now, at the write's
// position, and writes no history: nothing in the body moved.
func rereadStatuses(ctx context.Context, st stmts, stamp writeStamp, limit int) (int, error) {
	rows, err := st.Query(ctx, stmtSelectExpiredStatuses, stamp.wall, limit)
	if err != nil { // coverage:ignore the writer that took the write's stamp in this transaction runs this read
		return 0, err
	}
	var expired []expiredStatus
	for rows.Next() {
		e := expiredStatus{stored: storedStatus{found: true}}
		if err := rows.Scan(&e.uid, &e.stored.label, &e.clusterAt, &e.stored.expiresAt, &e.stored.restarts, &e.raw); err != nil { // coverage:ignore uid is the primary key, the times are selected non-NULL and the body is NOT NULL
			rows.Close()
			return 0, err
		}
		expired = append(expired, e)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil { // coverage:ignore a read that started fails mid-scan only once its connection has broken
		return 0, err
	}
	for _, e := range expired {
		status, until := e.status(stamp.wall)
		if _, err := st.Exec(ctx, stmtRewriteStatus, e.uid, nullIfEmpty(status.Label), nullIfEmpty(status.Verdict),
			stamp.wall, nullableInt64(status.ClusterAt), stamp.seq, nullableInt64(until)); err != nil {
			return 0, err
		}
	}
	return len(expired), nil
}

// status is the status the pod's stored body gives at now. A body that does not read keeps its
// stored reading with no expiry, so a damaged row is not reread forever.
func (e expiredStatus) status(now int64) (objectStatus, int64) {
	body, err := decompressRaw(e.raw)
	var u unstructured.Unstructured
	if err == nil {
		err = u.UnmarshalJSON(body)
	}
	if err != nil {
		return objectStatus{Label: e.stored.label, Verdict: podStatusVerdict(e.stored.label), ClusterAt: e.clusterAt}, 0
	}
	conditions := conditionsOf(&u)
	ordinary := podStatus(u.Object, conditions)
	return readPodRetries(u.Object, ordinary, e.stored.restarts).resolve(ordinary, now, e.stored)
}

// expiryTimer is the janitor's pass over the expired statuses: it rereads those that have
// expired and fires when the next one expires, nil for none. A failure is logged and tried
// again on the janitor's next wake.
func expiryTimer(ctx context.Context, f *file) <-chan time.Time {
	next, err := rereadExpiredStatuses(ctx, f, f.now())
	if err != nil {
		warn(ctx, f, "kubestore: status reread failed", err)
		return nil
	}
	if next == 0 {
		return nil
	}
	// From a fresh reading: the time may have passed while the reread waited on the writer.
	return f.after(time.Duration(next-f.now()) * time.Millisecond)
}
