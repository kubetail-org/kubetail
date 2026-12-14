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
// (failing) until the retry is proven, Recovering · Running (pending) for RecoveringFor after
// that, then its ordinary status, so a crash loop's retries never read as healthy. The rules
// are the ADR's (docs/adr/2026-12-07-read-a-crash-loops-retry-as-recovering.md); each container
// keeps its own (docs/adr/2026-12-07-read-a-status-per-container-and-the-pods-from-its-worst.md).
//
// The status is not the body's alone. The ten minutes count from the cache's first sight of
// Recovering · Running, so a write reads the containers rows it replaces
// (storedContainersOf), and a row's status_expires_at is when its status stops being true if
// nothing else happens. The pod's row holds the earliest of its containers', and the janitor
// rereads the pod then (rereadExpiredStatuses).

// The labels of a retry. The pod's, for an init container's, are behind LabelInitPrefix.
const (
	LabelRecoveringStarting = "Recovering · Starting"
	LabelRecoveringRunning  = "Recovering · Running"
)

const (
	// provenAfter is how long a retry with no readiness probe runs before it is proven.
	provenAfter = time.Minute
	// RecoveringFor is how long a proven retry reads Recovering · Running, how long a probed
	// retry may run unready before it takes its ordinary status, and how long after its start a
	// proven retry may first read Recovering · Running. Keep it under the monitor's
	// pendingFor (monitor/kubesignals), which reads it through the cluster package.
	RecoveringFor = 10 * time.Minute
	// settledAfter is how long after its start, by the kubelet's clock, a retry reads its
	// ordinary status whatever its row holds: proven within RecoveringFor of the time it counts
	// from, which is never later than its start, it reads Recovering · Running for RecoveringFor
	// at most.
	settledAfter = 2 * RecoveringFor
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

// retryOf reads a container status's running retry: a run of a container that has run
// before, nil for none. A run with no start time makes no retry. probed and ready are the
// container's.
func retryOf(c map[string]any, probed, ready bool) *retry {
	started := millisAt(c, "state", "running", "startedAt")
	_, ranBefore := nestedMap(c, "lastState", "terminated")
	if started <= 0 || (!ranBefore && intAt(c, "restartCount") == 0) {
		return nil
	}
	return &retry{startedAt: started, probed: probed, ready: ready}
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
}

// statusRow is the row's status columns under name, with no expiry, so a kept row is not
// reread again.
func (s storedContainer) statusRow(name string) containerStatusRow {
	return containerStatusRow{Name: name, IsInit: s.isInit, Position: s.position,
		StatusLabel: nonEmpty(s.statusLabel), StatusVerdict: nonEmpty(s.statusVerdict), RetryFirstSeenAt: nonZero(s.retryFirstSeenAt)}
}

// resolvedContainer is a container with its retry resolved against its stored row.
type resolvedContainer struct {
	container podContainer
	// status is the container's status: its retry's, else its ordinary one. statusExpiresAt is
	// when it stops being true, 0 for a status that holds until the next update.
	status          objectStatus
	statusExpiresAt int64
	// retryFirstSeenAt is when the cache first saw its retry, by its clock, 0 for none.
	retryFirstSeenAt int64
}

// statusRow is the container's status columns.
func (c resolvedContainer) statusRow() containerStatusRow {
	row := c.container.statusRow()
	row.StatusLabel, row.StatusVerdict = nonEmpty(c.status.Label), nonEmpty(c.status.Verdict)
	row.StatusExpiresAt, row.RetryFirstSeenAt = nonZero(c.statusExpiresAt), nonZero(c.retryFirstSeenAt)
	return row
}

// resolvedStatuses is each container's status, in list's order.
func resolvedStatuses(list []resolvedContainer) []objectStatus {
	out := make([]objectStatus, len(list))
	for i, c := range list {
		out[i] = c.status
	}
	return out
}

// resolve is the container at now, by the cache's clock, with its retry resolved against
// stored, what its row holds, found when it has one. A container with no retry keeps its
// ordinary status.
//
// A retry counts from its start, or from the cache's first sight of it when the kubelet's clock
// puts the start later. The row keeps the first sight for the run, so neither the cache's clock
// catching up nor a write landing before the janitor's reread moves a deadline. It reads
// Recovering · Starting until it is proven: by its probe, or by provenAfter of running with
// none. A probed retry not proven within RecoveringFor takes its ordinary status. Proven, it
// reads Recovering · Running for RecoveringFor from the write that first read it so, then its
// ordinary status; proven RecoveringFor or more after it counts from, it opens no such window,
// so a restart long past reads as ordinary on a cache that first sees it now.
//
// The row speaks for the run the container is on only at the same restart count and, where
// both are known, the same container id: an instance can be replaced at the same count. The
// kubelet reports a running container's id and start; a status missing either is read as it
// is reported, and the next whole one is read against the row it left.
func (c podContainer) resolve(now int64, stored storedContainer, found bool) resolvedContainer {
	out := resolvedContainer{container: c, status: c.status}
	r := c.retry
	if r == nil {
		return out
	}
	sameRun := found && stored.restartCount == c.restartCount &&
		(stored.containerID == "" || c.containerID == "" || stored.containerID == c.containerID)
	out.retryFirstSeenAt = now
	if sameRun && stored.retryFirstSeenAt > 0 {
		out.retryFirstSeenAt = stored.retryFirstSeenAt
	}
	// start is on the cache's clock: the kubelet's start, unless that clock puts it later.
	start := min(r.startedAt, out.retryFirstSeenAt)
	span := provenAfter.Milliseconds()
	if r.probed {
		span = RecoveringFor.Milliseconds()
	}
	startingUntil := start + span

	wasRunning := sameRun && stored.statusLabel == LabelRecoveringRunning
	runningUntil := stored.statusExpiresAt
	// A retry with no probe whose Recovering · Starting ran out before this write was proven
	// then, as the janitor's reread would have read it.
	if sameRun && !r.probed && stored.statusLabel == LabelRecoveringStarting && stored.statusExpiresAt > 0 && stored.statusExpiresAt <= now {
		wasRunning, runningUntil = true, stored.statusExpiresAt+RecoveringFor.Milliseconds()
	}
	proven := r.ready
	if !r.probed {
		proven = wasRunning || now >= startingUntil
	}
	switch {
	case !proven && now < startingUntil:
		out.status = objectStatus{Label: LabelRecoveringStarting, Verdict: VerdictFailing, ClusterAt: r.startedAt}
		out.statusExpiresAt = startingUntil
		return out
	case !proven, !wasRunning && now-start >= RecoveringFor.Milliseconds():
		return out
	}
	until := now + RecoveringFor.Milliseconds()
	if wasRunning && runningUntil > 0 {
		until = min(until, runningUntil)
	}
	if until > now {
		out.status = objectStatus{Label: LabelRecoveringRunning, Verdict: VerdictPending, ClusterAt: r.startedAt}
		out.statusExpiresAt = until
	}
	return out
}

// needsStoredRows says a container of the pod is running a retry that can read as recovering
// at now, which only the stored rows can resolve.
func (p podReading) needsStoredRows(now int64) bool {
	recent := func(c podContainer) bool {
		return c.retry != nil && now-c.retry.startedAt < settledAfter.Milliseconds()
	}
	return slices.ContainsFunc(p.inits, recent) || slices.ContainsFunc(p.regulars, recent)
}

// resolvedPod is a pod with each container's retry resolved against its stored rows.
type resolvedPod struct {
	pod             podReading
	inits, regulars []resolvedContainer
}

// resolve is the pod with each container's retry resolved at now against stored, its rows by
// name.
func (p podReading) resolve(now int64, stored map[string]storedContainer) resolvedPod {
	resolveAll := func(list []podContainer) []resolvedContainer {
		out := make([]resolvedContainer, len(list))
		for i, c := range list {
			s, found := stored[c.name]
			out[i] = c.resolve(now, s, found)
		}
		return out
	}
	return resolvedPod{pod: p, inits: resolveAll(p.inits), regulars: resolveAll(p.regulars)}
}

// status is the pod's status, read from its containers' resolved statuses.
func (p resolvedPod) status() objectStatus {
	return p.pod.statusWith(resolvedStatuses(p.inits), resolvedStatuses(p.regulars))
}

// containers is the pod's containers, init containers first, each list in its order.
func (p resolvedPod) containers() []resolvedContainer {
	return slices.Concat(p.inits, p.regulars)
}

// statusRows is each container's status columns, init containers first.
func (p resolvedPod) statusRows() []containerStatusRow {
	var out []containerStatusRow
	for _, c := range p.containers() {
		out = append(out, c.statusRow())
	}
	return out
}

// statusExpiresAt is when the first of the pod's container statuses stops being true, 0 for
// none.
func (p resolvedPod) statusExpiresAt() int64 {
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
			&s.retryFirstSeenAt); err != nil { // coverage:ignore name is NOT NULL and the rest are selected non-NULL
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
// rows, and each container's. A body that does not read keeps its stored statuses with no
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
			rows = append(rows, s.statusRow(name))
		}
		return e.stored, 0, rows
	}
	pod := readPod(u.Object, conditionsOf(&u)).resolve(now, stored)
	return pod.status(), pod.statusExpiresAt(), pod.statusRows()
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
