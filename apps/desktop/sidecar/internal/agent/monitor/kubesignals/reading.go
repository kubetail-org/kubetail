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

package kubesignals

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/agent/monitor"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/cluster"
)

// The kinds the signals require, as the cache's health names them.
var (
	kindPod         = cluster.KindRef{APIVersion: "v1", Resource: "pods"}
	kindNode        = cluster.KindRef{APIVersion: "v1", Resource: "nodes"}
	kindDeployment  = cluster.KindRef{APIVersion: "apps/v1", Resource: "deployments"}
	kindStatefulSet = cluster.KindRef{APIVersion: "apps/v1", Resource: "statefulsets"}
	kindDaemonSet   = cluster.KindRef{APIVersion: "apps/v1", Resource: "daemonsets"}
	kindReplicaSet  = cluster.KindRef{APIVersion: "apps/v1", Resource: "replicasets"}
	kindJob         = cluster.KindRef{APIVersion: "batch/v1", Resource: "jobs"}
	kindPVC         = cluster.KindRef{APIVersion: "v1", Resource: "persistentvolumeclaims"}
	kindPV          = cluster.KindRef{APIVersion: "v1", Resource: "persistentvolumes"}
	kindAPIService  = cluster.KindRef{APIVersion: "apiregistration.k8s.io/v1", Resource: "apiservices"}
	kindNamespace   = cluster.KindRef{APIVersion: "v1", Resource: "namespaces"}
)

// coveredKind is a kind a catch-all signal covers, with its kind's name.
type coveredKind struct {
	ref  cluster.KindRef
	kind string
}

// failingKinds is the kinds the failing signal covers. A kind with a status
// reader that is not listed never alerts.
var failingKinds = []coveredKind{
	{kindPod, "Pod"},
	{kindJob, "Job"},
	{kindReplicaSet, "ReplicaSet"},
	{kindDeployment, "Deployment"},
	{kindPVC, "PersistentVolumeClaim"},
	{kindPV, "PersistentVolume"},
	{kindAPIService, "APIService"},
}

// pendingKinds is the kinds the pending signal covers; stmtPending takes a Pod
// only while it is being deleted, and no Pending claim. A kind with a status
// reader that is not listed never alerts.
var pendingKinds = []coveredKind{
	{kindPod, "Pod"},
	{kindJob, "Job"},
	{kindPVC, "PersistentVolumeClaim"},
	{kindPV, "PersistentVolume"},
	{kindNamespace, "Namespace"},
	{kindAPIService, "APIService"},
}

// statement is one statement of a reading and the signals its answer judges. A
// signal is judged only while every kind it requires is watching; the owner
// walk reads more kinds, but one that is not watching only moves a subject. A
// statement with bind takes its arguments from it, given what the statements
// before it found, and is judged only when bind says so.
type statement struct {
	sql      string
	signals  []string
	requires []cluster.KindRef
	observe  func(rows [][]any) findings
	bind     func(h cluster.ClusterCacheHealth, now time.Time, p prior) ([]any, monitor.ReadErrorCode, bool)
}

// findings is what one answer finds: its observations, the subjects it finds
// recovering, and the uids of the Pods its signal reports, which the workload
// signals and the catch-alls leave to it.
type findings struct {
	observations []monitor.Observation
	recovering   []monitor.Recovery
	held         []string
}

// prior is what the statements of a reading found so far: the signals they left
// unknown, and the uids of the Pods a Pod signal reports.
type prior struct {
	unknown map[string]monitor.ReadErrorCode
	held    map[string]bool
}

var workloadKinds = []cluster.KindRef{kindDeployment, kindStatefulSet, kindDaemonSet, kindReplicaSet, kindPod}

// statements are read in order, since a bind reads what the statements before
// it found: stmtWorkloads follows the Pod signals, and the catch-alls,
// stmtPending and stmtFailing, are last.
var statements = []statement{
	{sql: stmtCrashLoop, signals: []string{SignalCrashLoop}, requires: []cluster.KindRef{kindPod}, observe: func(rows [][]any) findings {
		sighted, recovering := splitCrashLoops(rows)
		f := podFindings(sighted, SignalCrashLoop)
		f.recovering = recoveringSubjects(recovering, SignalCrashLoop)
		for _, r := range recovering {
			if r.held {
				f.held = append(f.held, r.objectUID)
			}
		}
		return f
	}},
	{sql: stmtImagePull, signals: []string{SignalImagePull}, requires: []cluster.KindRef{kindPod}, observe: func(rows [][]any) findings {
		return podFindings(scanRows(rows, scanImagePull), SignalImagePull)
	}},
	{sql: stmtPodPending, signals: []string{SignalPodPending}, requires: []cluster.KindRef{kindPod}, observe: func(rows [][]any) findings {
		return podFindings(scanRows(rows, scanPodPending), SignalPodPending)
	}},
	{sql: stmtNodeNotReady, signals: []string{SignalNodeNotReady}, requires: []cluster.KindRef{kindNode}, observe: func(rows [][]any) findings {
		return findings{observations: observeNodes(scanRows(rows, scanNode))}
	}},
	{sql: stmtWorkloads, signals: []string{SignalReplicasUnavailable, SignalRolloutStalled}, requires: workloadKinds, observe: func(rows [][]any) findings {
		return findings{observations: observeWorkloads(scanRows(rows, scanWorkload))}
	},
		bind: func(_ cluster.ClusterCacheHealth, _ time.Time, p prior) ([]any, monitor.ReadErrorCode, bool) {
			return []any{uidsJSON(p.held)}, "", true
		}},
	catchAllStatement(SignalPending, stmtPending, pendingKinds, pendingFor),
	catchAllStatement(SignalFailing, stmtFailing, failingKinds, finishedFor),
}

// catchAllStatement is a catch-all signal's statement over kinds, its cut-off
// now less age.
func catchAllStatement(signal, sql string, kinds []coveredKind, age time.Duration) statement {
	return statement{
		sql: sql, signals: []string{signal},
		bind: func(h cluster.ClusterCacheHealth, now time.Time, p prior) ([]any, monitor.ReadErrorCode, bool) {
			return bindCatchAll(h, kinds, now.Add(-age), p)
		},
		observe: func(rows [][]any) findings {
			return findings{observations: subjectRows(scanRows(rows, scanCatchAll), signal, "objects")}
		},
	}
}

// read is one reading of a cache q admitted, which reaches the server uid, at
// now: each statement whose kinds all watch, and each signal of the rest unknown
// with the code of its first kind that does not.
func read(q cluster.CacheReading, uid string, now time.Time) (monitor.Reading, error) {
	r := monitor.Reading{UID: uid, Unknown: map[string]monitor.ReadErrorCode{}}
	health := q.Health()
	p := prior{unknown: r.Unknown, held: map[string]bool{}}
	for _, st := range statements {
		code, judged := judge(health, st.requires)
		var args []any
		if judged && st.bind != nil {
			args, code, judged = st.bind(health, now, p)
		}
		if judged {
			res, err := q.Query(st.sql, args...)
			if err != nil {
				return monitor.Reading{}, fmt.Errorf("read %s: %w", st.signals[0], err)
			}
			if !res.More {
				f := st.observe(res.Rows)
				r.Observations = append(r.Observations, f.observations...)
				r.Recovering = append(r.Recovering, f.recovering...)
				for _, podUID := range f.held {
					p.held[podUID] = true
				}
				continue
			}
			code = monitor.CodeTruncated
		}
		for _, s := range st.signals {
			r.Unknown[s] = code
		}
	}
	return r, nil
}

// judge is whether every kind of requires is watching, and the code of the first
// that is not.
func judge(h cluster.ClusterCacheHealth, requires []cluster.KindRef) (monitor.ReadErrorCode, bool) {
	// A cache whose cluster sync is off reads Paused and lists no kind.
	if h.Reason == cluster.ReasonPaused && len(h.WatchingKindRefs) == 0 {
		return monitor.CodeDisabled, false
	}
	for _, k := range requires {
		if code, ok := kindCode(h, k); !ok {
			return code, false
		}
	}
	return "", true
}

// kindCode is a kind's code: true while it watches, disabled while paused, its
// state's code while behind, and not_ready while discovery has yet to find it.
func kindCode(h cluster.ClusterCacheHealth, k cluster.KindRef) (monitor.ReadErrorCode, bool) {
	if slices.Contains(h.WatchingKindRefs, k) {
		return "", true
	}
	if slices.Contains(h.PausedKindRefs, k) {
		return monitor.CodeDisabled, false
	}
	for _, u := range h.UnhealthyKindRefs {
		if u.KindRef == k {
			return stateCode(u), false
		}
	}
	return monitor.CodeNotReady, false
}

// bindCatchAll is a catch-all statement's arguments: the kinds that watch, the
// cut-off, the Pods a Pod signal reports, and whether the workload signals and
// node_not_ready are judged in this reading. A kind that is out for good is
// left out, so it never silences the others; one still catching up leaves the
// signal unknown with its code.
func bindCatchAll(h cluster.ClusterCacheHealth, kinds []coveredKind, cutoff time.Time, p prior) ([]any, monitor.ReadErrorCode, bool) {
	covered := [][2]string{}
	for _, k := range kinds {
		code, ok := kindCode(h, k.ref)
		switch {
		case ok:
			covered = append(covered, [2]string{k.ref.APIVersion, k.kind})
		case !outForGood(h, k.ref, code):
			return nil, code, false
		}
	}
	coveredJSON, _ := json.Marshal(covered) // pairs of strings always marshal
	return []any{string(coveredJSON), cutoff.UnixMilli(), uidsJSON(p.held),
		judged(p.unknown, SignalReplicasUnavailable), judged(p.unknown, SignalNodeNotReady)}, "", true
}

// uidsJSON is the uids of held as a JSON array.
func uidsJSON(held map[string]bool) string {
	// A nil slice marshals null, which json_each reads as one NULL uid.
	b, _ := json.Marshal(slices.AppendSeq([]string{}, maps.Keys(held))) // strings always marshal
	return string(b)
}

// judged is whether signal is judged in this reading, as none of unknown is.
func judged(unknown map[string]monitor.ReadErrorCode, signal string) bool {
	_, ok := unknown[signal]
	return !ok
}

// outForGood is whether a kind that is not watching, with code, stays out until
// the user or the cluster changes something: paused, refused, or served by no
// discovery the cache holds.
func outForGood(h cluster.ClusterCacheHealth, k cluster.KindRef, code monitor.ReadErrorCode) bool {
	switch code {
	case monitor.CodeDisabled, monitor.CodePermissionDenied, monitor.CodeUnauthenticated:
		return true
	case monitor.CodeNotReady:
		return !slices.Contains(h.UnansweredKindRefs, k) &&
			!slices.ContainsFunc(h.UnhealthyKindRefs, func(u cluster.UnhealthyKindRef) bool { return u.KindRef == k })
	}
	return false
}

// stateCode is the code of a kind that is not watching, by its state.
func stateCode(u cluster.UnhealthyKindRef) monitor.ReadErrorCode {
	switch u.Reason {
	case cluster.KindReasonSyncing, cluster.KindReasonResuming, cluster.KindReasonResyncing:
		return monitor.CodeNotReady
	case cluster.KindReasonSyncFailed:
		switch u.Failure {
		case cluster.FailureForbidden:
			return monitor.CodePermissionDenied
		case cluster.FailureUnauthorized:
			return monitor.CodeUnauthenticated
		}
	}
	return monitor.CodeUnavailable
}

// signalRow is a row of a Pod signal or a catch-all.
type signalRow interface {
	head() subjectRow
	detail() map[string]string
}

// subjectRows groups a signal's rows by subject into one observation each: its
// detail the first row's, and count how many objects hold the signal.
func subjectRows[R signalRow](rows []R, signal, count string) []monitor.Observation {
	var out []monitor.Observation
	for i := 0; i < len(rows); {
		first := rows[i].head()
		objects := map[string]bool{}
		j := i
		for ; j < len(rows) && rows[j].head().subject == first.subject; j++ {
			objects[rows[j].head().objectUID] = true
		}
		d := rows[i].detail()
		d[count] = strconv.Itoa(len(objects))
		out = append(out, monitor.Observation{Signal: signal, Subject: subjectOf(first.subject), Detail: d})
		i = j
	}
	return out
}

// podFindings is a Pod signal's findings from its rows: an observation per
// subject, and every row's Pod reported.
func podFindings[R signalRow](rows []R, signal string) findings {
	held := make([]string, 0, len(rows))
	for _, r := range rows {
		held = append(held, r.head().objectUID)
	}
	return findings{observations: subjectRows(rows, signal, "pods"), held: held}
}

// splitCrashLoops scans the rows of stmtCrashLoop into those sighting a crash
// loop and those whose Pod is recovering, each in the answer's order.
func splitCrashLoops(rows [][]any) (sighted, recovering []crashLoopRow) {
	for _, r := range rows {
		if row := scanCrashLoop(r); row.recovering {
			recovering = append(recovering, row)
		} else {
			sighted = append(sighted, row)
		}
	}
	return sighted, recovering
}

// recoveringSubjects is a recovery of signal for each subject rows name.
func recoveringSubjects(rows []crashLoopRow, signal string) []monitor.Recovery {
	var out []monitor.Recovery
	for i, r := range rows {
		if i == 0 || r.subject != rows[i-1].subject {
			out = append(out, monitor.Recovery{Signal: signal, SubjectKey: subjectOf(r.subject).Key})
		}
	}
	return out
}

// observeNodes is an observation per row of stmtNodeNotReady.
func observeNodes(rows []nodeRow) []monitor.Observation {
	out := make([]monitor.Observation, 0, len(rows))
	for _, r := range rows {
		out = append(out, monitor.Observation{
			Signal: SignalNodeNotReady, Subject: subjectOf(objectRef{apiVersion: "v1", kind: "Node", name: r.name}),
			Detail: details("status", r.conditionStatus, "reason", r.reason, "message", r.message),
		})
	}
	return out
}

// observeWorkloads is an observation per row of stmtWorkloads: rollout_stalled
// for a workload that is rolling, replicas_unavailable for the rest.
func observeWorkloads(rows []workloadRow) []monitor.Observation {
	out := make([]monitor.Observation, 0, len(rows))
	for _, r := range rows {
		o := monitor.Observation{Signal: SignalReplicasUnavailable, Subject: subjectOf(objectRef{apiVersion: "apps/v1", kind: r.kind, namespace: r.namespace, name: r.name})}
		if r.rolling {
			o.Signal, o.Detail = SignalRolloutStalled, details("ready", r.ready, "desired", r.desired, "updated", r.updated)
		} else {
			o.Detail = details("ready", r.ready, "desired", r.desired)
		}
		out = append(out, o)
	}
	return out
}

// subjectOf is the subject ref names: its key the group, kind, namespace and
// name joined with /, which no Kubernetes name holds.
func subjectOf(ref objectRef) monitor.Subject {
	group := ""
	if g, _, ok := strings.Cut(ref.apiVersion, "/"); ok {
		group = g
	}
	label := ref.kind + " " + ref.name
	if ref.namespace != "" {
		label = ref.kind + " " + ref.namespace + "/" + ref.name
	}
	return monitor.Subject{
		Key:   strings.Join([]string{group, ref.kind, ref.namespace, ref.name}, "/"),
		Label: monitor.CutLabel(label),
		Attributes: map[string]string{
			"apiGroup": cutAttribute(group), "kind": cutAttribute(ref.kind),
			"namespace": cutAttribute(ref.namespace), "name": cutAttribute(ref.name),
		},
	}
}

// details is a detail of key and value pairs, each value cut, leaving out a
// value the cluster did not give.
func details(pairs ...string) map[string]string {
	d := map[string]string{}
	for i := 0; i+1 < len(pairs); i += 2 {
		if v := pairs[i+1]; v != "" {
			d[pairs[i]] = cutDetail(v)
		}
	}
	return d
}

// text is a cell as text: a string as it is, an integer in decimal, "" for NULL.
func text(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case int64:
		return strconv.FormatInt(v, 10)
	}
	return ""
}
