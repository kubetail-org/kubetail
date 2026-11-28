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
	"strings"
	"time"
)

// overviewRowLimit is how many rows each of the overview's lists keeps: the number its
// cards draw.
const overviewRowLimit = 3

// Overview is what the dashboard's Overview page shows of one cache, under one namespace
// scope.
type Overview struct {
	Nodes OverviewNodes
	Pods  OverviewPods
	// ProblemPods is the first overviewRowLimit failing or pending pods.
	ProblemPods []OverviewPod
	// Namespaces is every namespace in scope.
	Namespaces []OverviewNamespace
	// WarningCount is how many Warning events were last seen within the hour; Warnings
	// is the newest overviewRowLimit of them.
	WarningCount int
	Warnings     []OverviewWarning
}

// OverviewNodes counts every node, whatever the scope.
type OverviewNodes struct {
	Total, Ready int
}

// OverviewPods counts the pods in scope that carry a status, finished ones left out.
type OverviewPods struct {
	Total, Running, Failing, Pending int
}

// OverviewPod is one problem pod. OwnerKind and OwnerName are its workload's, empty when it
// has none; Since is when its problem began, in millis, 0 when it carries no time.
type OverviewPod struct {
	UID, Namespace, Name string
	OwnerKind, OwnerName string
	Label, Tone          string
	Since                int64
}

// OverviewNamespace is one namespace's workloads and pods, finished ones included.
type OverviewNamespace struct {
	Name      string
	Workloads int
	Pods      int
}

// OverviewWarning is one recent Warning event. LastSeen is in millis.
type OverviewWarning struct {
	UID, Reason                                   string
	InvolvedKind, InvolvedNamespace, InvolvedName string
	LastSeen                                      int64
}

// GetOverviewByNamespace reads the overview under namespace, "" for every namespace, with
// the warnings' hour ending at now. Every statement runs in one read transaction, so all
// the numbers describe the same moment.
func (s *Store) GetOverviewByNamespace(ctx context.Context, namespace string, now time.Time) (Overview, error) {
	f, done, err := s.use()
	if err != nil {
		return Overview{}, err
	}
	defer done()
	var o Overview
	err = inReadTx(ctx, f, "read overview", func(st stmts) error {
		r := &overviewRead{ctx: ctx, st: st}
		o = r.read(namespace, now.Add(-time.Hour).UnixMilli())
		return r.err
	})
	return o, err
}

// overviewRead runs the overview's statements on one transaction, keeping the first error:
// once a statement fails, the rest run nothing.
type overviewRead struct {
	ctx context.Context
	st  stmts
	err error
}

// read reads the overview under namespace, its warnings last seen after since.
func (r *overviewRead) read(namespace string, since int64) Overview {
	o := Overview{ProblemPods: []OverviewPod{}, Namespaces: []OverviewNamespace{}, Warnings: []OverviewWarning{}}
	r.row(stmtOverviewNodes, nil, &o.Nodes.Total, &o.Nodes.Ready)

	tones := r.counts(stmtOverviewPodCounts, namespace)
	o.Pods = OverviewPods{
		Total:   tones[ToneOK] + tones[ToneFailing] + tones[TonePending],
		Running: tones[ToneOK], Failing: tones[ToneFailing], Pending: tones[TonePending],
	}

	r.rows(stmtOverviewProblemPods, []any{namespace, overviewRowLimit}, func(rows *sql.Rows) error {
		var p OverviewPod
		var ownerKind, ownerName, podTemplateHash string
		err := rows.Scan(&p.UID, &p.Namespace, &p.Name, &p.Label, &p.Tone, &p.Since, &ownerKind, &ownerName, &podTemplateHash)
		p.OwnerKind, p.OwnerName = workloadOf(ownerKind, ownerName, podTemplateHash)
		o.ProblemPods = append(o.ProblemPods, p)
		return err
	})

	r.rows(stmtOverviewNamespaces, []any{namespace}, func(rows *sql.Rows) error {
		var n OverviewNamespace
		err := rows.Scan(&n.Name, &n.Workloads, &n.Pods)
		o.Namespaces = append(o.Namespaces, n)
		return err
	})

	// An event counts once whatever its count, one dated after now counts, and one with no
	// time does not. Each scope has statements of its own, so each reads its own index.
	countID, listID := stmtOverviewWarningCount, stmtOverviewWarnings
	if namespace != "" {
		countID, listID = stmtOverviewWarningCountIn, stmtOverviewWarningsIn
	}
	r.row(countID, []any{since, namespace}, &o.WarningCount)
	r.rows(listID, []any{since, namespace, overviewRowLimit}, func(rows *sql.Rows) error {
		var w OverviewWarning
		err := rows.Scan(&w.UID, &w.Reason, &w.InvolvedKind, &w.InvolvedNamespace, &w.InvolvedName, &w.LastSeen)
		o.Warnings = append(o.Warnings, w)
		return err
	})
	return o
}

// row reads one row into dest.
func (r *overviewRead) row(id stmtID, args []any, dest ...any) {
	if r.err != nil {
		return
	}
	r.err = r.st.QueryRow(r.ctx, id, args...).Scan(dest...)
}

// rows hands each row of a read to scan.
func (r *overviewRead) rows(id stmtID, args []any, scan func(*sql.Rows) error) {
	if r.err != nil {
		return
	}
	rows, err := r.st.Query(r.ctx, id, args...)
	if err != nil {
		r.err = err
		return
	}
	defer rows.Close()
	for rows.Next() {
		if r.err = scan(rows); r.err != nil {
			return
		}
	}
	r.err = rows.Err()
}

// counts reads (key, count) rows.
func (r *overviewRead) counts(id stmtID, namespace string) map[string]int {
	out := map[string]int{}
	r.rows(id, []any{namespace}, func(rows *sql.Rows) error {
		var (
			key string
			n   int
		)
		err := rows.Scan(&key, &n)
		out[key] = n
		return err
	})
	return out
}

// workloadOf is the workload a pod's controller stands for. A Deployment's pods are owned
// by a ReplicaSet named <deployment>-<pod-template-hash>, which reads as the Deployment.
func workloadOf(kind, name, podTemplateHash string) (string, string) {
	if kind == "" || name == "" {
		return "", ""
	}
	if kind == "ReplicaSet" && podTemplateHash != "" {
		if deployment, ok := strings.CutSuffix(name, "-"+podTemplateHash); ok {
			return "Deployment", deployment
		}
	}
	return kind, name
}
