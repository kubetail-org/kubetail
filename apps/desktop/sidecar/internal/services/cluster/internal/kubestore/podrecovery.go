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
	"slices"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// A container coming back from a crash: a running container that has run before, whether the
// kubelet made it wait out a back-off or restarted it at once. It reads Recovering · Starting
// (failing) until the retry is proven, Recovering · Running (pending) for recoveringFor after
// that, then its ordinary status, so a crash loop's retries never read as healthy. The rules
// are the ADR's (docs/adr/2026-12-07-read-a-crash-loops-retry-as-recovering.md); each container
// keeps its own (docs/adr/2026-12-07-read-a-status-per-container-and-the-pods-from-its-worst.md).
//
// The reading is not the body's alone. The ten minutes count from the cache's first sight of
// Recovering · Running, so a write reads the containers rows it replaces
// (storedContainersOf), and a row's status_expires_at is when its status stops being true if
// nothing else happens. The pod's row holds the earliest of its containers', and the janitor
// rereads the pod then (rereadExpiredStatuses).

// The labels of a retry. The pod's, for an init container's, are behind `Init:`.
const (
	recoveringStarting = "Recovering · Starting"
	recoveringRunning  = "Recovering · Running"
)

const (
	// provenAfter is how long a retry with no readiness probe runs before it is proven.
	provenAfter = time.Minute
	// recoveringFor is how long a proven retry reads Recovering · Running, how long a probed
	// retry may run unready before it takes its ordinary status, and how long after its start a
	// proven retry may first read Recovering · Running. Keep it under the monitor's
	// pendingWindow (monitor/kubesignals).
	recoveringFor = 10 * time.Minute
	// crashLoopRun is the longest run of a restarted container that leaves its next retry a
	// crash loop's: the kubelet keeps a container's back-off for as long after a restart.
	crashLoopRun = 10 * time.Minute
	// settledAfter is how long after its start, by the kubelet's clock, a retry reads its
	// ordinary status whatever its row holds: proven within recoveringFor of the time it counts
	// from, which is never later than its start, it reads Recovering · Running for recoveringFor
	// at most.
	settledAfter = 2 * recoveringFor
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
	// crashLoop says the retry is a crash loop's: the run before it was itself a restart and
	// lasted less than crashLoopRun. A run missing its start or finish is not known to be one.
	crashLoop bool
}

// retryOf reads a container status's running retry: a run of a container that has run
// before. A run with no start time makes no retry. probed and ready are the container's.
func retryOf(c map[string]any, probed, ready bool) (retry, bool) {
	started := millisAt(c, "state", "running", "startedAt")
	last, ranBefore := nestedMap(c, "lastState", "terminated")
	if started <= 0 || (!ranBefore && intAt(c, "restartCount") == 0) {
		return retry{}, false
	}
	lastStarted, lastFinished := millisAt(last, "startedAt"), millisAt(last, "finishedAt")
	crashLoop := intAt(c, "restartCount") >= 2 && lastStarted > 0 && lastFinished > 0 &&
		lastFinished-lastStarted < crashLoopRun.Milliseconds()
	return retry{startedAt: started, probed: probed, ready: ready, crashLoop: crashLoop}, true
}

// storedContainer is the status a container's row holds, which a write replacing it reads.
type storedContainer struct {
	statusLabel, statusVerdict string
	// isInit and position are the row's key within its pod.
	isInit, position int64
	// retryFirstSeenAt is the row's retry_first_seen_at, 0 for none.
	retryFirstSeenAt int64
	// restartCount is the row's restart_count, and containerID its container_id, "" for none.
	restartCount int64
	containerID  string
	// statusExpiresAt is the row's status_expires_at, 0 for none.
	statusExpiresAt int64
	// isCrashLoopRetry is the row's is_crash_loop_retry.
	isCrashLoopRetry int64
}

// resolve is the container at now, by the cache's clock, with its retry resolved against
// stored, what its row holds, found when it has one: its status, when that stops being true
// (statusExpiresAt, 0 for a status that holds until the next update), and when the cache first saw
// its retry (retryFirstSeenAt).
//
// A retry counts from its start, or from the cache's first sight of it when the kubelet's clock
// puts the start later. The row keeps the first sight for the run, so neither the cache's clock
// catching up nor a write landing before the janitor's reread moves a deadline. It reads
// Recovering · Starting until it is proven: by its probe, or by provenAfter of running with
// none. A probed retry not proven within recoveringFor takes its ordinary status. Proven, it
// reads Recovering · Running for recoveringFor from the write that first read it so, then its
// ordinary status; proven recoveringFor or more after it counts from, it opens no such window,
// so a restart long past reads as ordinary on a cache that first sees it now.
//
// The row speaks for the run the container is on only at the same restart count and, where
// both are known, the same container id: an instance can be replaced at the same count. The
// kubelet reports a running container's id and start; a status missing either is read as it
// is reported, and the next whole one is read against the row it left.
func (c podContainer) resolve(now int64, stored storedContainer, found bool) podContainer {
	if !c.retrying {
		return c
	}
	sameRun := found && stored.restartCount == c.restartCount &&
		(stored.containerID == "" || c.containerID == "" || stored.containerID == c.containerID)
	c.retryFirstSeenAt = now
	if sameRun && stored.retryFirstSeenAt > 0 {
		c.retryFirstSeenAt = stored.retryFirstSeenAt
	}
	r := c.retry
	// start is on the cache's clock: the kubelet's start, unless that clock puts it later.
	start := min(r.startedAt, c.retryFirstSeenAt)
	span := provenAfter.Milliseconds()
	if r.probed {
		span = recoveringFor.Milliseconds()
	}
	startingUntil := start + span

	wasRunning := sameRun && stored.statusLabel == recoveringRunning
	runningUntil := stored.statusExpiresAt
	// A retry with no probe whose Recovering · Starting ran out before this write was proven
	// then, as the janitor's reread would have read it.
	if sameRun && !r.probed && stored.statusLabel == recoveringStarting && stored.statusExpiresAt > 0 && stored.statusExpiresAt <= now {
		wasRunning, runningUntil = true, stored.statusExpiresAt+recoveringFor.Milliseconds()
	}
	proven := r.ready
	if !r.probed {
		proven = wasRunning || now >= startingUntil
	}
	var isCrashLoopRetry int64
	if r.crashLoop {
		isCrashLoopRetry = 1
	}
	switch {
	case !proven && now < startingUntil:
		c.status = objectStatus{Label: recoveringStarting, Verdict: verdictFailing, ClusterAt: r.startedAt}
		c.statusExpiresAt = startingUntil
		c.isCrashLoopRetry = isCrashLoopRetry
		return c
	case !proven, !wasRunning && now-start >= recoveringFor.Milliseconds():
		return c
	}
	until := now + recoveringFor.Milliseconds()
	if wasRunning && runningUntil > 0 {
		until = min(until, runningUntil)
	}
	if until > now {
		c.status = objectStatus{Label: recoveringRunning, Verdict: verdictPending, ClusterAt: r.startedAt}
		c.statusExpiresAt = until
		c.isCrashLoopRetry = isCrashLoopRetry
	}
	return c
}

// recovering says a container of the pod is running a retry that can read as recovering at
// now, which only the stored rows can resolve.
func (p podReading) recovering(now int64) bool {
	recent := func(c podContainer) bool { return c.retrying && now-c.retry.startedAt < settledAfter.Milliseconds() }
	return slices.ContainsFunc(p.inits, recent) || slices.ContainsFunc(p.regulars, recent)
}

// resolve is the pod with each container's retry resolved at now against stored, its rows by
// name.
func (p podReading) resolve(now int64, stored map[string]storedContainer) podReading {
	resolveAll := func(list []podContainer) []podContainer {
		out := slices.Clone(list)
		for i, c := range out {
			s, found := stored[c.name]
			out[i] = c.resolve(now, s, found)
		}
		return out
	}
	p.inits, p.regulars = resolveAll(p.inits), resolveAll(p.regulars)
	return p
}

// statusExpiresAt is when the first of the pod's container statuses stops being true, 0 for
// none.
func (p podReading) statusExpiresAt() int64 {
	var first int64
	for _, c := range p.containers() {
		if c.statusExpiresAt > 0 && (first == 0 || c.statusExpiresAt < first) {
			first = c.statusExpiresAt
		}
	}
	return first
}

// storedContainersOf reads the status each of pod uid's containers rows holds, by name, for
// the write about to replace them.
func storedContainersOf(ctx context.Context, st stmts, uid string) (map[string]storedContainer, error) {
	rows, err := st.Query(ctx, stmtSelectStoredContainerStatuses, uid)
	if err != nil { // coverage:ignore the writer that ran the history statements in this transaction runs this read
		return nil, err
	}
	stored := map[string]storedContainer{}
	for rows.Next() {
		var name string
		var s storedContainer
		if err := rows.Scan(&name, &s.isInit, &s.position, &s.statusLabel, &s.statusVerdict, &s.restartCount, &s.containerID, &s.statusExpiresAt,
			&s.retryFirstSeenAt, &s.isCrashLoopRetry); err != nil { // coverage:ignore name is NOT NULL and the rest are selected non-NULL
			rows.Close()
			return nil, err
		}
		stored[name] = s
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil { // coverage:ignore a read that started fails mid-scan only once its connection has broken
		return nil, err
	}
	return stored, nil
}

// containerStatusRow is one container's status columns, as stmtRewriteContainerStatuses takes
// them, by name and by its row's key.
type containerStatusRow struct {
	Name             string  `json:"name"`
	IsInit           int64   `json:"is_init"`
	Position         int64   `json:"position"`
	StatusLabel      *string `json:"status_label"`
	StatusVerdict    *string `json:"status_verdict"`
	StatusExpiresAt  *int64  `json:"status_expires_at"`
	RetryFirstSeenAt *int64  `json:"retry_first_seen_at"`
	IsCrashLoopRetry int64   `json:"is_crash_loop_retry"`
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

// expiredStatus is a pod row whose status expired, with its stored status and body.
type expiredStatus struct {
	uid    string
	stored objectStatus
	raw    []byte
}

// rereadStatuses rereads up to limit pods whose status expired by the write's clock, and
// returns how many it read. Each takes the status its stored body gives now, as an ordinary
// write of it would, at the write's position, and writes no history: nothing in the body
// moved.
func rereadStatuses(ctx context.Context, st stmts, stamp writeStamp, limit int) (int, error) {
	rows, err := st.Query(ctx, stmtSelectExpiredStatuses, stamp.wall, limit)
	if err != nil { // coverage:ignore the writer that took the write's stamp in this transaction runs this read
		return 0, err
	}
	var expired []expiredStatus
	for rows.Next() {
		var e expiredStatus
		if err := rows.Scan(&e.uid, &e.stored.Label, &e.stored.Verdict, &e.stored.ClusterAt, &e.raw); err != nil { // coverage:ignore uid is the primary key, the status is selected non-NULL and the body is NOT NULL
			rows.Close()
			return 0, err
		}
		expired = append(expired, e)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil { // coverage:ignore a read that started fails mid-scan only once its connection has broken
		return 0, err
	}
	for _, e := range expired {
		stored, err := storedContainersOf(ctx, st, e.uid)
		if err != nil { // coverage:ignore the writer that ran the read above runs this one
			return 0, err
		}
		status, until, containers := e.status(stamp.wall, stored)
		containersJSON, err := rowsJSON(containers)
		if err != nil { // coverage:ignore plain values always marshal
			return 0, err
		}
		if _, err := st.Exec(ctx, stmtRewriteContainerStatuses, e.uid, containersJSON); err != nil {
			return 0, err
		}
		if _, err := st.Exec(ctx, stmtRewriteStatus, e.uid, nullIfEmpty(status.Label), nullIfEmpty(status.Verdict),
			stamp.wall, nullableInt64(status.ClusterAt), stamp.seq, nullableInt64(until),
			containersMoved(containers, stored)); err != nil {
			return 0, err
		}
	}
	return len(expired), nil
}

// status is the status the pod's stored body gives at now, against its containers' stored
// rows, and each container's. A body that does not read keeps its stored readings with no
// expiry, so a damaged row is not reread forever.
func (e expiredStatus) status(now int64, stored map[string]storedContainer) (objectStatus, int64, []containerStatusRow) {
	body, err := decompressRaw(e.raw)
	var u unstructured.Unstructured
	if err == nil {
		err = u.UnmarshalJSON(body)
	}
	if err != nil {
		var rows []containerStatusRow
		for name, s := range stored {
			rows = append(rows, containerStatusRow{Name: name, IsInit: s.isInit, Position: s.position,
				StatusLabel: nonEmpty(s.statusLabel), StatusVerdict: nonEmpty(s.statusVerdict), RetryFirstSeenAt: nonZero(s.retryFirstSeenAt),
				IsCrashLoopRetry: s.isCrashLoopRetry})
		}
		return e.stored, 0, rows
	}
	pod := readPod(u.Object, conditionsOf(&u)).resolve(now, stored)
	var rows []containerStatusRow
	add := func(list []podContainer, isInit int64) {
		for _, c := range list {
			rows = append(rows, containerStatusRow{Name: c.name, IsInit: isInit, Position: int64(c.position),
				StatusLabel: nonEmpty(c.status.Label), StatusVerdict: nonEmpty(c.status.Verdict), StatusExpiresAt: nonZero(c.statusExpiresAt),
				RetryFirstSeenAt: nonZero(c.retryFirstSeenAt), IsCrashLoopRetry: c.isCrashLoopRetry})
		}
	}
	add(pod.inits, 1)
	add(pod.regulars, 0)
	return pod.status(), pod.statusExpiresAt(), rows
}

// containersMoved says a container's label or verdict differs from its stored row's: a change
// a reader of the pod's row sees.
func containersMoved(rows []containerStatusRow, stored map[string]storedContainer) bool {
	return slices.ContainsFunc(rows, func(r containerStatusRow) bool {
		s, ok := stored[r.Name]
		return ok && (derefString(r.StatusLabel) != s.statusLabel || derefString(r.StatusVerdict) != s.statusVerdict)
	})
}

// derefString is *s, "" for nil.
func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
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
