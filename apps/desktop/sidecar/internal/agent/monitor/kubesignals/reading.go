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
// statement with bind takes its arguments from it, given the signals the
// statements before it left unknown, and is judged only when bind says so.
type statement struct {
	sql      string
	signals  []string
	requires []cluster.KindRef
	observe  func(rows [][]any) []monitor.Observation
	// recover, where set, is what the answer finds recovering.
	recover func(rows [][]any) []monitor.Recovery
	bind    func(h cluster.ClusterCacheHealth, now time.Time, unknown map[string]monitor.ReadErrorCode) ([]any, monitor.ReadErrorCode, bool)
}

var workloadKinds = []cluster.KindRef{kindDeployment, kindStatefulSet, kindDaemonSet, kindReplicaSet, kindPod}

// statements are read in order, since a bind reads which signals the statements
// before it left unknown: stmtWorkloads follows the Pod signals, and the
// catch-alls, stmtPending and stmtFailing, are last.
var statements = []statement{
	{sql: stmtCrashLoop, signals: []string{SignalCrashLoop}, requires: []cluster.KindRef{kindPod}, observe: func(rows [][]any) []monitor.Observation {
		return subjectRows(crashLoopRows(rows, false), SignalCrashLoop, "pods", "pod", "node", "container", "image", "restarts", "lastReason", "lastExitCode")
	}, recover: func(rows [][]any) []monitor.Recovery {
		return recoveringSubjects(crashLoopRows(rows, true), SignalCrashLoop)
	}},
	{sql: stmtImagePull, signals: []string{SignalImagePull}, requires: []cluster.KindRef{kindPod}, observe: func(rows [][]any) []monitor.Observation {
		return subjectRows(rows, SignalImagePull, "pods", "pod", "node", "container", "image", "reason")
	}},
	{sql: stmtPodPending, signals: []string{SignalPodPending}, requires: []cluster.KindRef{kindPod}, observe: func(rows [][]any) []monitor.Observation {
		return subjectRows(rows, SignalPodPending, "pods", "pod", "node", "reason", "message")
	}},
	{sql: stmtNodeNotReady, signals: []string{SignalNodeNotReady}, requires: []cluster.KindRef{kindNode}, observe: observeNodes},
	{sql: stmtWorkloads, signals: []string{SignalReplicasUnavailable, SignalRolloutStalled}, requires: workloadKinds, observe: observeWorkloads,
		bind: func(_ cluster.ClusterCacheHealth, _ time.Time, unknown map[string]monitor.ReadErrorCode) ([]any, monitor.ReadErrorCode, bool) {
			return judgedPodSignals(unknown), "", true
		}},
	catchAllStatement(SignalPending, stmtPending, pendingKinds, pendingFor),
	catchAllStatement(SignalFailing, stmtFailing, failingKinds, finishedFor),
}

// catchAllStatement is a catch-all signal's statement over kinds, its cut-off
// now less age.
func catchAllStatement(signal, sql string, kinds []coveredKind, age time.Duration) statement {
	return statement{
		sql: sql, signals: []string{signal},
		bind: func(h cluster.ClusterCacheHealth, now time.Time, unknown map[string]monitor.ReadErrorCode) ([]any, monitor.ReadErrorCode, bool) {
			return bindCatchAll(h, kinds, now.Add(-age), unknown)
		},
		observe: func(rows [][]any) []monitor.Observation {
			return subjectRows(rows, signal, "objects", "kind", "namespace", "name", "reason")
		},
	}
}

// read is one reading of a cache q admitted, which reaches the server uid, at
// now: each statement whose kinds all watch, and each signal of the rest unknown
// with the code of its first kind that does not.
func read(q cluster.CacheReading, uid string, now time.Time) (monitor.Reading, error) {
	r := monitor.Reading{UID: uid, Unknown: map[string]monitor.ReadErrorCode{}}
	health := q.Health()
	for _, st := range statements {
		code, judged := judge(health, st.requires)
		var args []any
		if judged && st.bind != nil {
			args, code, judged = st.bind(health, now, r.Unknown)
		}
		if judged {
			res, err := q.Query(st.sql, args...)
			if err != nil {
				return monitor.Reading{}, fmt.Errorf("read %s: %w", st.signals[0], err)
			}
			if !res.More {
				r.Observations = append(r.Observations, st.observe(res.Rows)...)
				if st.recover != nil {
					r.Recovering = append(r.Recovering, st.recover(res.Rows)...)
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
// cut-off, and whether each signal it defers to is judged in this reading, as
// none of unknown is. A kind that is out for good is left out, so it never
// silences the others; one still catching up leaves the signal unknown with its
// code.
func bindCatchAll(h cluster.ClusterCacheHealth, kinds []coveredKind, cutoff time.Time, unknown map[string]monitor.ReadErrorCode) ([]any, monitor.ReadErrorCode, bool) {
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
	args := append([]any{string(coveredJSON), cutoff.UnixMilli()}, judgedPodSignals(unknown)...)
	return append(args, judged(unknown, SignalReplicasUnavailable), judged(unknown, SignalNodeNotReady)), "", true
}

// judgedPodSignals is whether crash_loop, image_pull and pod_pending are judged
// in this reading, as none of unknown is: heldPods' arguments.
func judgedPodSignals(unknown map[string]monitor.ReadErrorCode) []any {
	return []any{judged(unknown, SignalCrashLoop), judged(unknown, SignalImagePull), judged(unknown, SignalPodPending)}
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

// subjectRows groups a signal's rows by subject into one observation each: its
// detail the first row's, keys naming the columns from the sixth on, and count
// how many objects of the fifth column hold the signal.
func subjectRows(rows [][]any, signal, count string, keys ...string) []monitor.Observation {
	var out []monitor.Observation
	for i := 0; i < len(rows); {
		first := rows[i]
		objects := map[string]bool{}
		j := i
		for ; j < len(rows) && sameSubject(rows[j], first); j++ {
			objects[text(rows[j][4])] = true
		}
		pairs := make([]any, 0, 2*len(keys))
		for k, key := range keys {
			pairs = append(pairs, key, first[5+k])
		}
		d := details(pairs...)
		d[count] = strconv.Itoa(len(objects))
		out = append(out, monitor.Observation{Signal: signal, Subject: subjectOf(text(first[0]), text(first[1]), text(first[2]), text(first[3])), Detail: d})
		i = j
	}
	return out
}

// crashLoopRows is the rows of stmtCrashLoop whose Pod is recovering, as their
// last column marks them, or the rest, in the answer's order.
func crashLoopRows(rows [][]any, recovering bool) [][]any {
	var out [][]any
	for _, r := range rows {
		if (cluster.CellInteger(r[len(r)-1]) != 0) == recovering {
			out = append(out, r)
		}
	}
	return out
}

// recoveringSubjects is a recovery of signal for each subject rows name.
func recoveringSubjects(rows [][]any, signal string) []monitor.Recovery {
	var out []monitor.Recovery
	for i, r := range rows {
		if i == 0 || !sameSubject(r, rows[i-1]) {
			out = append(out, monitor.Recovery{Signal: signal, SubjectKey: subjectOf(text(r[0]), text(r[1]), text(r[2]), text(r[3])).Key})
		}
	}
	return out
}

// sameSubject is whether two rows open with one subject.
func sameSubject(a, b []any) bool {
	return text(a[0]) == text(b[0]) && text(a[1]) == text(b[1]) && text(a[2]) == text(b[2]) && text(a[3]) == text(b[3])
}

// observeNodes is an observation per row of stmtNodeNotReady.
func observeNodes(rows [][]any) []monitor.Observation {
	out := make([]monitor.Observation, 0, len(rows))
	for _, r := range rows {
		out = append(out, monitor.Observation{
			Signal: SignalNodeNotReady, Subject: subjectOf("v1", "Node", "", text(r[0])),
			Detail: details("status", r[1], "reason", r[2], "message", r[3]),
		})
	}
	return out
}

// observeWorkloads is an observation per row of stmtWorkloads: rollout_stalled
// for a workload that is rolling, replicas_unavailable for the rest.
func observeWorkloads(rows [][]any) []monitor.Observation {
	out := make([]monitor.Observation, 0, len(rows))
	for _, r := range rows {
		o := monitor.Observation{Signal: SignalReplicasUnavailable, Subject: subjectOf("apps/v1", text(r[0]), text(r[1]), text(r[2]))}
		if cluster.CellInteger(r[6]) != 0 {
			o.Signal, o.Detail = SignalRolloutStalled, details("ready", r[3], "desired", r[4], "updated", r[5])
		} else {
			o.Detail = details("ready", r[3], "desired", r[4])
		}
		out = append(out, o)
	}
	return out
}

// subjectOf is the subject an object names: its key the group, kind, namespace
// and name joined with /, which no Kubernetes name holds.
func subjectOf(apiVersion, kind, namespace, name string) monitor.Subject {
	group := ""
	if g, _, ok := strings.Cut(apiVersion, "/"); ok {
		group = g
	}
	label := kind + " " + name
	if namespace != "" {
		label = kind + " " + namespace + "/" + name
	}
	return monitor.Subject{
		Key:   strings.Join([]string{group, kind, namespace, name}, "/"),
		Label: monitor.CutLabel(label),
		Attributes: map[string]string{
			"apiGroup": cutAttribute(group), "kind": cutAttribute(kind),
			"namespace": cutAttribute(namespace), "name": cutAttribute(name),
		},
	}
}

// details is a detail of key and cell pairs, each value cut, leaving out a value
// the cluster did not give.
func details(pairs ...any) map[string]string {
	d := map[string]string{}
	for i := 0; i+1 < len(pairs); i += 2 {
		if v := text(pairs[i+1]); v != "" {
			d[pairs[i].(string)] = cutDetail(v)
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
