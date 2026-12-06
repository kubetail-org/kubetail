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
	"errors"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// A recovering pod's status moves with time as well as with its body: a retry's stable minute
// ends, or its ten-minute run. Each file keeps one loop that waits for the earliest
// pod_incidents deadline and reads each due pod again from its stored body, as if the body had
// just arrived. A deadline only recovers the pod's reading and leaves its history, so one met
// while the stored body is behind the cluster is put right by the next body.

// recoveryBatchSize is how many due pods one deadline transaction rereads.
const recoveryBatchSize = 100

// recoveryRetryAfter is how long the deadline loop waits to try a failed pass again, when no
// pod write wakes it first.
const recoveryRetryAfter = 5 * time.Second

// corePodKind is the one kind whose rows have incidents.
var corePodKind = Kind{APIVersion: "v1", Kind: "Pod", Resource: "pods"}

// wakeRecoveries asks the deadline loop to look again. Dropped when one is already owed.
func (f *file) wakeRecoveries() {
	select {
	case f.recoveryWakeups <- struct{}{}:
	default:
	}
}

// startRecoveries spawns this file's deadline loop.
func (f *file) startRecoveries() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	f.stopRecoveries = func() {
		cancel()
		<-done
	}
	go func() {
		defer close(done)
		runRecoveryDeadlines(ctx, f)
	}()
}

// runRecoveryDeadlines meets each deadline until ctx is cancelled. A wake comes with each Pod
// write, which may have moved the earliest deadline. A pass that fails is retried after
// f.recoveryRetry, or at the next wake: on a quiet cluster no write may come.
func runRecoveryDeadlines(ctx context.Context, f *file) {
	for {
		next, err := f.expireRecoveries(ctx)
		if err != nil && ctx.Err() == nil {
			f.log.Warn("kubestore: recovery deadlines failed", "cache", f.cacheID, "err", err)
		}
		// Nil with no deadline, so only a wake ends the wait.
		var due <-chan time.Time
		switch {
		case err != nil:
			due = time.After(f.recoveryRetry)
		case next != 0:
			due = time.After(time.Duration(next-f.now()) * time.Millisecond)
		}
		select {
		case <-ctx.Done():
			return
		case <-f.recoveryWakeups:
		case <-due:
		}
	}
}

// expireRecoveries reads each pod whose deadline has passed again, then returns the next
// deadline, 0 for none. The pods are read in one transaction on the writer, after every write
// queued ahead of it, so a deadline a newer body moved is read as that body left it.
func (f *file) expireRecoveries(ctx context.Context) (int64, error) {
	next, err := f.nextRecoveryDeadline(ctx)
	if err != nil || next == 0 || next > f.now() {
		return next, err
	}
	// A batch per transaction, so a page of overdue pods never holds the writer from the watch.
	for {
		var read int
		err := f.set.InTx(ctx, func(st stmts) error {
			stamp, err := f.writeStamp(ctx, st)
			if err != nil {
				return err
			}
			pods, err := dueRecoveryPods(ctx, st, stamp.wall, f.recoveryBatch)
			if err != nil {
				return err
			}
			for _, p := range pods {
				if err := f.rewritePod(ctx, st, p, stamp); err != nil {
					return err
				}
			}
			read = len(pods)
			return nil
		})
		if err != nil {
			return 0, err
		}
		if read > 0 {
			f.notify(busKey(corePodKind))
		}
		if read < f.recoveryBatch {
			return f.nextRecoveryDeadline(ctx)
		}
	}
}

// rewritePod writes a stored pod again. A body that no longer projects, or is not this pod's,
// keeps its row and loses its incident, whose past deadline would otherwise come due again at
// once, forever, and the reading it gave it.
func (f *file) rewritePod(ctx context.Context, st stmts, p storedPod, stamp writeStamp) error {
	row, err := f.reprojectPod(p.raw)
	if err == nil && (!row.Pod || row.UID != p.uid) {
		err = fmt.Errorf("%w: body is %s's, a pod: %t", errUnprojectable, row.UID, row.Pod)
	}
	if errors.Is(err, errUnprojectable) {
		if _, err := st.Exec(ctx, stmtDeletePodIncidentOfPod, p.uid); err != nil {
			return err
		}
		_, err = st.Exec(ctx, stmtForgetPodRecoveryReading, p.uid, stamp.seq)
		return err
	} else if err != nil { // coverage:ignore projectObject wraps every error it returns in errUnprojectable
		return err
	}
	// A deadline is no sight of the pod, so the row keeps the time a relist prunes by: a relist
	// that has begun must not keep a pod it did not list.
	stamp.at = p.updatedAt
	return insertObjectRow(ctx, st, corePodKind, row, stamp)
}

// reprojectPod projects a stored pod body; one that cannot be read is errUnprojectable.
func (f *file) reprojectPod(raw []byte) (objectRow, error) {
	body, err := decompressRaw(raw)
	if err != nil {
		return objectRow{}, fmt.Errorf("%w: %w", errUnprojectable, err)
	}
	u := &unstructured.Unstructured{}
	if err := u.UnmarshalJSON(body); err != nil { // coverage:ignore every stored body that decompresses is JSON projectObject marshalled
		return objectRow{}, fmt.Errorf("%w: %w", errUnprojectable, err)
	}
	return projectObject(u, f.fingerprinter())
}

// nextRecoveryDeadline is the earliest deadline stored, 0 for none.
func (f *file) nextRecoveryDeadline(ctx context.Context) (int64, error) {
	var next int64
	err := f.set.Stmts().QueryRow(ctx, stmtNextRecoveryDeadline).Scan(&next)
	return next, err
}

// storedPod is a pod's stored row as a deadline rereads it.
type storedPod struct {
	uid       string
	updatedAt int64
	raw       []byte
}

// dueRecoveryPods is up to limit pods with a deadline at or before now.
func dueRecoveryPods(ctx context.Context, st stmts, now int64, limit int) ([]storedPod, error) {
	rows, err := st.Query(ctx, stmtSelectDueRecoveryPods, now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []storedPod
	for rows.Next() {
		var p storedPod
		if err := rows.Scan(&p.uid, &p.updatedAt, &p.raw); err != nil { // coverage:ignore each column is NOT NULL and the type it scans into
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
