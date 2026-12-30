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
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// MaxStreams is the most containers one view reads at once: each running one is a
// request to the API server held open for as long as a tail runs.
const MaxStreams = 100

// The mirror reads' bounds. No statement reads more than MaxStreams plus one rows,
// a view's nodes being no more than its streams, each a few names long, so neither
// bound cuts an answer the statement allows.
const (
	maxRows  = MaxStreams + 1
	maxBytes = 1 << 20
)

// SourceState is what the mirror holds of a source now. A view follows each
// source as its object and pods come and go, so no state refuses it.
type SourceState int

const (
	// Reading is a source with a stream to read.
	Reading SourceState = iota
	// Missing is a source whose object the mirror does not hold yet.
	Missing
	// Idle is a source whose object the mirror holds with nothing to read yet: no
	// pods, none with a log of a container named, none of those with a previous
	// instance, or none on a node the filters keep.
	Idle
)

// The well-known labels a node's place is read from.
const (
	labelRegion = "topology.kubernetes.io/region"
	labelZone   = "topology.kubernetes.io/zone"
	labelOS     = "kubernetes.io/os"
	labelArch   = "kubernetes.io/arch"
)

// resolvedScope is what a view reads on one cluster: the server the mirror's pods came
// from, one stream per instance, in the order the sources were asked, and each source's
// object's UID, by the source's index, empty for one the mirror lacks. noNodes is a
// label filter the read could not apply for want of nodes, which refuses a page and a
// tail's open. For a tail, by the source's index, starting is whether a container of
// the source has no log yet (reading.starting), finished whether the source can give no
// new line (reading.finished), and deleted whether the mirror records the deletion of
// the source's bound UID under its name. deletedPods is each pod a running tail asked
// about whose deletion the mirror records.
type resolvedScope struct {
	cacheID     cluster.ClusterCacheID
	serverUID   string
	streams     []stream
	sourceUIDs  []string
	starting    []bool
	finished    []bool
	deleted     []bool
	deletedPods map[string]bool
	noNodes     error
}

// instances is the instances resolved reads, in its order.
func (resolved resolvedScope) instances() []InstanceKey {
	out := make([]InstanceKey, len(resolved.streams))
	for i, st := range resolved.streams {
		out[i] = keyOf(st)
	}
	return out
}

// stream is one instance of a container a view reads: the log it names, the index of
// each source that leads to it, in the order asked, where its pod runs, the generation of
// that log, and when the instance read started and finished and the instance before it
// finished, in unix nanoseconds, zero when unknown or while it runs.
type stream struct {
	key        logline.StreamKey
	sources    []int
	place      logline.Place
	gen        generation
	startedAt  int64
	finishedAt int64
	// lastFinishedAt is the current instance's alone: the mirror keeps no time for the
	// one before the last.
	lastFinishedAt int64
	// current and last are the container's two instances as the mirror holds them,
	// whichever the stream reads: the one running or terminated now, empty while the
	// container waits, and the one before the last restart.
	current string
	last    string
}

// podContainer names one container of one pod. A pod recreated under its name is
// another pod, whose containers are read afresh.
type podContainer struct{ podUID, container string }

// generation is which log a stream's path serves now: the pod's UID, since a pod
// replaced under the same name has a new one; the runtime id of the instance read,
// since a restart starts a new one, which names the stream in each line's cursor;
// and the container's state, since a running container's log can still grow and
// a finished one's cannot. A tail reopens a stream whose generation moved.
type generation struct {
	uid      string
	instance string
	state    string
}

// A container's states in the mirror.
const (
	stateRunning    = "running"
	stateWaiting    = "waiting"
	stateTerminated = "terminated"
)

// ask is the request that reads one instance's log from the kubelet, which serves
// a container's current and previous logs and takes no instance's id.
type ask int

const (
	// askPlain is a request with no previous: the current instance's log, or the last
	// one's while the container waits.
	askPlain ask = iota
	// askPrevious is a request with previous=true: the log of the instance before
	// the current one.
	askPrevious
	// askNone is an instance no request serves.
	askNone
)

// ask is the request that serves the instance st reads, by its container's two ids.
func (st stream) ask() ask {
	switch st.gen.instance {
	case cmp.Or(st.current, st.last):
		return askPlain
	case st.last:
		return askPrevious
	}
	return askNone
}

// waiting is whether st reads the instance a plain request serves while its container
// waits to start again: the node may answer that it is waiting to start, and its lines
// come when it starts.
func (st stream) waiting() bool { return st.gen.state == stateWaiting && st.ask() == askPlain }

// compareStreams orders two streams as G11 breaks a tie: by namespace, pod and
// container, then an earlier instance of a container before a later one. The mirror
// names a container's current and last instances, so one no request serves is older
// than both. Two of those have no known order, and their ids give them one that every
// page agrees on.
func compareStreams(a, b stream) int {
	return cmp.Or(
		logline.CompareNames(keyOf(a).ContainerKey, keyOf(b).ContainerKey),
		cmp.Compare(a.age(), b.age()),
		cmp.Compare(a.gen.instance, b.gen.instance),
	)
}

// age ranks the instance st reads among its container's, oldest first.
func (st stream) age() int {
	switch st.ask() {
	case askPlain:
		return 2
	case askPrevious:
		return 1
	}
	return 0
}

// previous is whether a plain request serves another instance than the one st reads.
// Each of its lines says so, and the source that led to it plays no part.
func (st stream) previous() bool { return st.ask() != askPlain }

// lineKey is st's key as a line carries it: with previous, as of st's resolve.
func (st stream) lineKey() logline.StreamKey {
	key := st.key
	key.Previous = st.previous()
	return key
}

// finished is whether the instance st reads has stopped, so its log never grows:
// one before the current, or a container terminated or waiting, whose log is the last
// instance's.
func (st stream) finished() bool {
	return st.previous() || st.gen.state == stateTerminated || st.gen.state == stateWaiting
}

// log is st's log as a backend reads it.
func (st stream) log() kubelet.Log {
	return kubelet.Log{Key: st.lineKey(), Previous: st.ask() == askPrevious, Place: st.place, Instance: st.gen.instance, Finished: st.finished(), StartedAt: st.startedAt, FinishedAt: st.finishedAt, PreviousFinishedAt: st.lastFinishedAt, Waiting: st.waiting()}
}

// fileRow is st's row in the log file.
func (st stream) fileRow() logstore.Stream {
	return logstore.Stream{
		Namespace: st.key.Namespace, PodName: st.key.PodName, PodUID: st.gen.uid, ContainerName: st.key.ContainerName,
		ContainerID: st.gen.instance, LastID: st.last, CurrentID: st.current,
		StartedAt: st.startedAt, FinishedAt: st.finishedAt,
	}
}

// syncerInstance is the instance st reads, as its syncer names it.
func (st stream) syncerInstance() logsync.Instance {
	return logsync.Instance{
		Namespace: st.key.Namespace, PodName: st.key.PodName, PodUID: st.gen.uid,
		ContainerName: st.key.ContainerName, ContainerID: st.gen.instance,
	}
}

// record is l as a record of the instance st reads.
func (st stream) record(l logstore.Line) logline.Record {
	return logline.Record{
		Timestamp: time.Unix(0, l.TS).UTC(), Message: l.Message, Stream: st.lineKey(), Place: st.place,
		ContainerID: st.gen.instance, Ordinal: l.Ord,
	}
}

// instanceCursor is st's container and runtime id, at no moment: what orders its
// lines against another stream's at one moment.
func (st stream) instanceCursor() logline.Cursor {
	return logline.Cursor{Namespace: st.key.Namespace, PodName: st.key.PodName, ContainerName: st.key.ContainerName, ContainerID: st.gen.instance}
}

// resolveScope reads scope over one reading of cluster id's active cache. A cache
// missing or withholding its rows is refused as the LogsView tool refuses it, and so is
// a kind the cache does not mirror and a view of more than MaxStreams containers. A
// resolve pinned to serverUID ("" for any) reads no cache of another server:
// ErrIdentityMismatch.
func resolveScope(ctx context.Context, svc cluster.Service, id cluster.ClusterID, serverUID string, scope Scope) (resolvedScope, error) {
	return resolveWith(ctx, svc, id, serverUID, scope, false, nil)
}

// resolveWith is resolveScope, which for a tail also answers, over the same reading,
// which of the sources have a container starting, which are finished and which are
// deleted; and the deletion of which of pods, the UIDs of the pods a running tail
// reads, the mirror records.
func resolveWith(ctx context.Context, svc cluster.Service, id cluster.ClusterID, serverUID string, scope Scope, forTail bool, pods []string) (resolvedScope, error) {
	var resolved resolvedScope
	err := svc.CachedData().ReadActive(ctx, id, serverUID, maxRows, maxBytes, func(q cluster.CacheReading, active cluster.ActiveCluster) error {
		r := reading{q}
		streams, _, uids, err := r.streamsOf(scope)
		var deferred error
		if _, ok := errors.AsType[refusal.NoNodes](err); ok {
			// A running tail still judges which sources are gone.
			deferred, err = err, nil
		}
		if err != nil {
			return err
		}
		if err := r.place(streams); err != nil {
			return err
		}
		var starting, finished, deleted []bool
		if forTail {
			if finished, err = r.finished(scope, uids); err != nil {
				return err
			}
			if starting, err = r.starting(scope); err != nil {
				return err
			}
			if deleted, err = r.deleted(scope, uids); err != nil {
				return err
			}
		}
		deletedPods, err := r.deletedPods(pods)
		if err != nil {
			return err
		}
		// Set whole, never appended to: ReadActive may run this twice.
		resolved = resolvedScope{cacheID: active.Cache.ID, serverUID: active.Cache.Spec.ServerUID, streams: streams, sourceUIDs: uids, starting: starting, finished: finished, deleted: deleted, deletedPods: deletedPods, noNodes: deferred}
		return nil
	})
	if err != nil {
		return resolvedScope{}, mirrorErr(err)
	}
	return resolved, nil
}

// mirrorErr is err, a reading of the mirror's, as the service answers it: a cache
// missing or withholding its rows is refused as the LogsView tool refuses it.
func mirrorErr(err error) error {
	switch {
	case errors.Is(err, cluster.ErrNoCache):
		return ErrNoCache
	case errors.Is(err, cluster.ErrSyncing):
		return ErrSyncing
	}
	return err
}

// Check is each source's state as resolveScope would read scope over q, refusing
// it as resolveScope would. The LogsView tool checks through it, so a view it
// opens is one resolveScope reads.
func Check(q cluster.CacheReading, scope Scope) ([]SourceState, error) {
	_, states, _, err := reading{q}.streamsOf(scope)
	return states, err
}

// reading is one reading of a cache, queried through its views.
type reading struct{ cluster.CacheReading }

// rows is sql's rows with args bound to its placeholders, refusing an answer cut
// at its bounds: read as every row, it would drop sources, or nodes a filter
// needs, without a word.
func (r reading) rows(sql string, args ...any) ([][]any, error) {
	res, err := r.Query(sql, args...)
	if err != nil {
		return nil, err
	}
	if res.More {
		return nil, errCut
	}
	return res.Rows, nil
}

// streamsOf is every instance view's sources lead to, each once, in the order asked,
// with the filters applied, and each source's state and UID. The stream of the first
// source that leads to an instance stands, and names every source that does.
func (r reading) streamsOf(scope Scope) ([]stream, []SourceState, []string, error) {
	if err := checkFilters(scope.Filters); err != nil {
		return nil, nil, nil, err
	}
	mirrored, err := r.mirrors(mirrorKinds[SourcePod])
	if err != nil {
		return nil, nil, nil, err
	}
	if !mirrored {
		return nil, nil, nil, refusal.Unmirrored{Refusal: refusal.New(refusal.CodeNotMirrored, "Kubetail's cache of this cluster holds no pods, so it reads no logs"), Source: -1}
	}
	var streams []stream
	var states []SourceState
	var uids []string
	seen := map[logline.Cursor]int{}
	containers := map[podContainer]bool{}
	for i, src := range scope.Sources {
		found, state, uid, err := r.streams(i, src, scope.Filters)
		if err != nil {
			return nil, nil, nil, err
		}
		states, uids = append(states, state), append(uids, uid)
		for _, s := range found {
			if at, ok := seen[s.instanceCursor()]; ok {
				streams[at].sources = append(streams[at].sources, i)
				continue
			}
			seen[s.instanceCursor()] = len(streams)
			streams = append(streams, s)
			containers[podContainer{s.gen.uid, s.key.ContainerName}] = true
		}
		if len(containers) > MaxStreams {
			return nil, nil, nil, ErrTooMany
		}
	}
	if len(streams) == 0 {
		// The UIDs go with NoNodes: a running tail judges by them which sources are
		// gone.
		if err := r.nodesListed(scope.Filters); err != nil {
			return nil, nil, uids, err
		}
	}
	return streams, states, uids, nil
}

// checkFilters refuses a filter on a field Kubetail has no label for, and a stream
// value that is not namespace/pod/container.
func checkFilters(filters []ScopeFilter) error {
	for _, f := range filters {
		switch f.Field {
		case FilterNode:
		case FilterStream:
			for _, v := range f.Values {
				if _, ok := splitStream(v); !ok {
					return refusal.New(refusal.CodeBadScope, fmt.Sprintf("Kubetail cannot filter by the stream %q: a stream is namespace/pod/container", v))
				}
			}
		default:
			if _, ok := filterLabels[f.Field]; !ok {
				return refusal.New(refusal.CodeBadScope, fmt.Sprintf("Kubetail cannot filter by %q", f.Field))
			}
		}
	}
	return nil
}

// CheckFilters refuses filters a scope cannot carry: an unknown field, a filter
// with no values or an empty one, and a stream value that is not
// namespace/pod/container.
func CheckFilters(filters []ScopeFilter) error {
	for _, f := range filters {
		if len(f.Values) == 0 || slices.Contains(f.Values, "") {
			return refusal.New(refusal.CodeBadScope, fmt.Sprintf("a filter by %q takes one or more values, none empty", f.Field))
		}
	}
	return checkFilters(filters)
}

// splitStream is a stream filter's value as its namespace, pod and container, each
// non-empty. Kubernetes names hold no '/', so the split is unambiguous.
func splitStream(v string) ([3]string, bool) {
	parts := strings.Split(v, "/")
	if len(parts) != 3 || slices.Contains(parts, "") {
		return [3]string{}, false
	}
	return [3]string(parts), true
}

// labelFilters is each field of filters that reads a node's labels, once each.
func labelFilters(filters []ScopeFilter) []string {
	var out []string
	for _, f := range filters {
		if _, ok := filterLabels[f.Field]; ok && !slices.Contains(out, string(f.Field)) {
			out = append(out, string(f.Field))
		}
	}
	return out
}

// nodesListed refuses a filter on a label over a mirror with no nodes: the
// credentials could not list them, and an empty answer would read as no lines.
// Only a scope that resolved to no stream asks, since every label filter leaves out
// every pod then.
func (r reading) nodesListed(filters []ScopeFilter) error {
	byLabel := labelFilters(filters)
	if len(byLabel) == 0 {
		return nil
	}
	rows, err := r.rows(`SELECT n.name FROM objects n WHERE n.api_version = 'v1' AND n.kind = 'Node' LIMIT 1`)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return refusal.NoNodes{Refusal: refusal.New(refusal.CodeNoNodes, "Kubetail cannot read this cluster's nodes, so it cannot filter by "+strings.Join(byLabel, " or "))}
	}
	return nil
}

// mirrors is whether the cache mirrors kind: the kinds view lists what its sync
// serves, with or without an object of it.
func (r reading) mirrors(kind mirrorKind) (bool, error) {
	rows, err := r.rows(`SELECT 1 FROM kinds WHERE api_version = ? AND kind = ?`, kind.apiVersion, kind.kind)
	return len(rows) > 0, err
}

// streams is one stream per instance src, the source at index i, reads of each
// container of its pods that the filters keep: the last, then the current one, or the
// last alone with Previous, each whose runtime id a line cursor takes. It answers src's
// state and its object's UID too. A kind the cache does not mirror is refused, since no
// object of it could ever appear to follow. The statement reads at most one row past
// MaxStreams, which is enough to refuse the view.
func (r reading) streams(i int, src ScopeSource, filters []ScopeFilter) ([]stream, SourceState, string, error) {
	kind, err := kindOf(src)
	if err != nil {
		return nil, 0, "", err
	}
	mirrored, err := r.mirrors(kind)
	if err != nil {
		return nil, 0, "", err
	}
	if !mirrored {
		return nil, 0, "", refusal.Unmirrored{Refusal: refusal.New(refusal.CodeNotMirrored, fmt.Sprintf("Kubetail's cache of this cluster holds no %s, so it cannot follow %s/%s in %s", kind.resource, kind.resource, src.Name, src.Namespace)), Source: i}
	}
	uid, err := r.uidOf(src, kind)
	if err != nil {
		return nil, 0, "", err
	}
	sql, args := podsStatement(src, kind, filters)
	rows, err := r.rows(sql, args...)
	if err != nil {
		return nil, 0, "", err
	}
	if len(rows) == 0 {
		if uid == "" {
			return nil, Missing, "", nil
		}
		return nil, Idle, uid, nil
	}
	streams := make([]stream, 0, len(rows))
	for _, row := range rows {
		started, finished := instanceTimes(cluster.CellText(row[7]), false)
		lastStarted, lastFinished := instanceTimes(cluster.CellText(row[7]), true)
		current := stream{
			key:            logline.StreamKey{Namespace: src.Namespace, PodName: cluster.CellText(row[0]), ContainerName: cluster.CellText(row[1])},
			sources:        []int{i},
			place:          logline.Place{NodeName: cluster.CellText(row[2])},
			gen:            generation{uid: cluster.CellText(row[3]), instance: cluster.CellText(row[4]), state: cluster.CellText(row[6])},
			startedAt:      started,
			finishedAt:     finished,
			lastFinishedAt: lastFinished,
			current:        cluster.CellText(row[4]),
			last:           cluster.CellText(row[5]),
		}
		last := current
		last.gen.instance, last.startedAt, last.finishedAt, last.lastFinishedAt = last.last, lastStarted, lastFinished, 0
		instances := []stream{last, current}
		if src.Previous {
			instances = instances[:1]
		}
		for _, st := range instances {
			// The id is the cluster's text, and a page's cursor carries it.
			if logline.ValidContainerID(st.gen.instance) {
				streams = append(streams, st)
			}
		}
	}
	if len(streams) == 0 {
		return nil, Idle, uid, nil
	}
	return streams, Reading, uid, nil
}

// uidOf is the UID of src's object, empty when the mirror does not hold it, or
// holds another than the one src is bound to.
func (r reading) uidOf(src ScopeSource, kind mirrorKind) (string, error) {
	bound, boundArgs := boundTo("uid", src)
	rows, err := r.rows(`SELECT uid FROM objects WHERE api_version = ? AND kind = ? AND namespace = ? AND name = ?`+bound, append([]any{kind.apiVersion, kind.kind, src.Namespace, src.Name}, boundArgs...)...)
	if err != nil || len(rows) == 0 {
		return "", err
	}
	return cluster.CellText(rows[0][0]), nil
}

// place fills in each stream's node labels, reading only the nodes the streams
// run on.
func (r reading) place(streams []stream) error {
	var names []string
	seen := map[string]bool{}
	for _, s := range streams {
		if s.place.NodeName != "" && !seen[s.place.NodeName] {
			seen[s.place.NodeName] = true
			names = append(names, s.place.NodeName)
		}
	}
	if len(names) == 0 {
		return nil
	}
	args := append([]any{labelRegion, labelZone, labelOS, labelArch}, asArgs(names)...)
	rows, err := r.rows(`SELECT n.name,
(SELECT value FROM labels l WHERE l.object_uid = n.uid AND l.key = ?),
(SELECT value FROM labels l WHERE l.object_uid = n.uid AND l.key = ?),
(SELECT value FROM labels l WHERE l.object_uid = n.uid AND l.key = ?),
(SELECT value FROM labels l WHERE l.object_uid = n.uid AND l.key = ?)
FROM objects n WHERE n.api_version = 'v1' AND n.kind = 'Node' AND n.name IN (`+cluster.Placeholders(len(names))+`)`, args...)
	if err != nil {
		return err
	}
	nodes := map[string]logline.Place{}
	for _, row := range rows {
		name := cluster.CellText(row[0])
		nodes[name] = logline.Place{NodeName: name, Region: cluster.CellText(row[1]), Zone: cluster.CellText(row[2]), OS: cluster.CellText(row[3]), Arch: cluster.CellText(row[4])}
	}
	for i := range streams {
		if p, ok := nodes[streams[i].place.NodeName]; ok {
			streams[i].place = p
		}
	}
	return nil
}

// podsStatement is the statement of src's pods' containers, each row the pod's
// name, the container's name, the pod's node, the pod's UID, the container's
// runtime id and its last one, its state and its status off the pod's body, init
// containers first, as they run and as kubectl lists them. The containers src names,
// having a log the kubelet serves — a previous instance when src asks for one, else any
// instance — and the filters narrow it, so the row cap counts only what the view reads,
// and nothing else applies them.
func podsStatement(src ScopeSource, kind mirrorKind, filters []ScopeFilter) (string, []any) {
	sql, args := containersSelect(`p.name, c.name, p.node_name, p.uid, c.container_id, c.last_container_id, c.state,
(SELECT s.value FROM json_each(p.body,
	CASE c.is_init WHEN 1 THEN '$.status.initContainerStatuses' ELSE '$.status.containerStatuses' END) s
WHERE s.value ->> '$.name' = c.name)`, src, kind, filters)
	hasLog := "c.container_id <> '' OR c.last_container_id <> ''"
	if src.Previous {
		hasLog = "c.last_container_id <> ''"
	}
	return sql + " WHERE " + hasLog + fmt.Sprintf(` ORDER BY p.name, c.is_init DESC, c.position LIMIT %d`, MaxStreams+1), args
}

// containersSelect is the SELECT of columns from the containers c that src reads
// of the pods p that it reads, both kept by the filters, with the args it binds. It
// has no WHERE clause: the caller adds its own.
func containersSelect(columns string, src ScopeSource, kind mirrorKind, filters []ScopeFilter) (string, []any) {
	pods, args := podsOf(src, kind)
	containers, containerArgs := containersOf(src)
	for _, f := range filters {
		if f.Field == FilterStream {
			cond, condArgs := streamWhere(f)
			containers += " AND " + cond
			containerArgs = append(containerArgs, condArgs...)
			continue
		}
		cond, condArgs := filterWhere(f)
		pods += " AND " + cond
		args = append(args, condArgs...)
	}
	return withPods(pods) + "SELECT " + columns + `
FROM pods p JOIN containers c ON c.pod_uid = p.uid` + containers, append(args, containerArgs...)
}

// withPods is the WITH clause that names the pods p the condition keeps as pods.
// MATERIALIZED has SQLite decompress each pod's body once a statement, where reading
// p.body off objects decompresses it at every mention: for each container row, and
// again inside each defaultContainer.
func withPods(cond string) string {
	return `WITH pods AS MATERIALIZED (SELECT p.uid, p.namespace, p.name, p.node_name, p.body FROM objects p
WHERE p.api_version = 'v1' AND p.kind = 'Pod' AND ` + cond + `)
`
}

// confirmedDeletion is the condition that the deleted_objects row d records a
// deletion the cluster made: a watch's delete, or a relist's prune a watch's delete
// then confirmed. A prune alone may be an object the cache could not write, which it
// revives once it can.
const confirmedDeletion = `(d.is_relisted = 0 OR d.confirmed_at IS NOT NULL)`

// deleted is whether the mirror records the deletion of each source of scope, bound to
// a UID that uids shows it lacks, under the source's name (confirmedDeletion), by the
// source's index. An object the mirror merely lacks may not be listed yet, as after a
// cache clear.
func (r reading) deleted(scope Scope, uids []string) ([]bool, error) {
	out := make([]bool, len(scope.Sources))
	for i, src := range scope.Sources {
		if src.UID == "" || uids[i] != "" {
			continue
		}
		kind, err := kindOf(src)
		if err != nil { // coverage:ignore streamsOf refused an unknown kind before resolveScope asks
			return nil, err
		}
		rows, err := r.rows(`SELECT 1 FROM deleted_objects d WHERE d.uid = ? AND d.api_version = ? AND d.kind = ? AND d.namespace = ? AND d.name = ? AND `+confirmedDeletion,
			src.UID, kind.apiVersion, kind.kind, src.Namespace, src.Name)
		if err != nil {
			return nil, err
		}
		out[i] = len(rows) > 0
	}
	return out, nil
}

// deletedPods is each of pods, pod UIDs, whose deletion the mirror records
// (confirmedDeletion): a pod it merely lacks may be one a clear of its kind took out.
// One row answers, so no count of pods cuts it at the row cap.
func (r reading) deletedPods(pods []string) (map[string]bool, error) {
	if len(pods) == 0 {
		return nil, nil
	}
	rows, err := r.rows(`SELECT json_group_array(j.value) FROM json_each(?) j
WHERE EXISTS (SELECT 1 FROM deleted_objects d WHERE d.api_version = 'v1' AND d.kind = 'Pod' AND d.uid = j.value AND `+confirmedDeletion+`)`, jsonList(pods))
	if err != nil {
		return nil, err
	}
	var gone []string
	if err := json.Unmarshal([]byte(cluster.CellText(rows[0][0])), &gone); err != nil { // coverage:ignore json_group_array writes a JSON array
		return nil, err
	}
	out := map[string]bool{}
	for _, uid := range gone {
		out[uid] = true
	}
	return out, nil
}

// starting is whether each of scope's sources, by its index, leads to a container
// with no log yet: its pod not yet started, or the container waiting for its first
// instance. A previous instance never starts.
func (r reading) starting(scope Scope) ([]bool, error) {
	out := make([]bool, len(scope.Sources))
	for i, src := range scope.Sources {
		if src.Previous {
			continue
		}
		kind, err := kindOf(src)
		if err != nil { // coverage:ignore streamsOf refused an unknown kind before resolveScope asks
			return nil, err
		}
		sql, args := containersSelect("1", src, kind, scope.Filters)
		rows, err := r.rows(sql+` WHERE coalesce(c.container_id, '') = '' AND coalesce(c.last_container_id, '') = '' LIMIT 1`, args...)
		if err != nil {
			return nil, err
		}
		out[i] = len(rows) > 0
	}
	return out, nil
}

// finished is whether each of scope's sources, whose objects' UIDs are uids, can give
// no new line. A pod is finished once its phase is Succeeded or Failed: a stopped
// container in a pod that will restart it is not. A Job is finished once it is
// Complete or Failed and none of the pods it walks to, whatever the filters keep, is
// unfinished. No other workload ever is, since it can get new pods, nor is a source
// the mirror does not hold.
func (r reading) finished(scope Scope, uids []string) ([]bool, error) {
	out := make([]bool, len(scope.Sources))
	for i, src := range scope.Sources {
		if uids[i] == "" {
			continue
		}
		var sql string
		args := []any{uids[i]}
		switch src.Kind {
		case SourcePod:
			sql = `SELECT 1 FROM objects p WHERE p.uid = ? AND ` + podFinished
		case SourceJob:
			pods, podArgs := podsOf(src, mirrorKinds[SourceJob])
			sql = `SELECT 1 FROM objects j WHERE j.uid = ?
AND EXISTS (SELECT 1 FROM json_each(j.body, '$.status.conditions') c
WHERE c.value ->> '$.type' IN ('Complete', 'Failed') AND c.value ->> '$.status' = 'True')
AND NOT EXISTS (SELECT 1 FROM objects p WHERE p.api_version = 'v1' AND p.kind = 'Pod' AND ` + pods + ` AND NOT ` + podFinished + `)`
			args = append(args, podArgs...)
		default:
			continue
		}
		rows, err := r.rows(sql, args...)
		if err != nil {
			return nil, err
		}
		out[i] = len(rows) > 0
	}
	return out, nil
}

// podFinished is the condition that the pod p is finished: in one of the two phases
// no pod leaves.
const podFinished = `coalesce(p.body ->> '$.status.phase', '') IN ('Succeeded', 'Failed')`

// instanceTimes is when the instance a container's status names started and
// finished, in unix nanoseconds, zero where the status does not say: the current
// instance's, or with last the one before it.
func instanceTimes(status string, last bool) (started, finished int64) {
	type times struct {
		StartedAt  time.Time `json:"startedAt"`
		FinishedAt time.Time `json:"finishedAt"`
	}
	var st struct {
		State struct {
			Running    *times `json:"running"`
			Terminated *times `json:"terminated"`
		} `json:"state"`
		LastState struct {
			Terminated *times `json:"terminated"`
		} `json:"lastState"`
	}
	if json.Unmarshal([]byte(status), &st) != nil {
		return 0, 0
	}
	t := st.State.Running
	if st.State.Terminated != nil {
		t = st.State.Terminated
	}
	if last {
		t = st.LastState.Terminated
	}
	if t == nil {
		return 0, 0
	}
	return unixNano(t.StartedAt), unixNano(t.FinishedAt)
}

// unixNano is t in unix nanoseconds, zero for the zero time.
func unixNano(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixNano()
}

// podsOf is the condition on the pod p that it is one of src's pods, with the
// args it binds: the pod itself, or the pods walked down from a workload through
// controller references alone, so the walk reads only the objects it controls.
// Depth 8 bounds the walk, as the ancestors view's does, so an owner cycle ends.
// A source bound to a UID reads its object alone, never one recreated under its name.
// A bound workload's walk starts from its UID only where the mirror holds that object
// under src's name, live or deleted, so the pods of one deleted are read while they
// stand, and a UID the mirror cannot tie to src's name reads nothing.
func podsOf(src ScopeSource, kind mirrorKind) (string, []any) {
	if src.Kind == SourcePod {
		bound, boundArgs := boundTo("p.uid", src)
		return "p.namespace = ? AND p.name = ?" + bound, append([]any{src.Namespace, src.Name}, boundArgs...)
	}
	named, namedArgs := `o.api_version = ? AND o.kind = ? AND o.namespace = ? AND o.name = ?`, []any{kind.apiVersion, kind.kind, src.Namespace, src.Name}
	top, topArgs := `SELECT o.uid, 0 FROM objects o WHERE `+named, namedArgs
	if src.UID != "" {
		top = `SELECT ?, 0 WHERE EXISTS (SELECT 1 FROM objects o WHERE o.uid = ? AND ` + named + `)
OR EXISTS (SELECT 1 FROM deleted_objects o WHERE o.uid = ? AND ` + named + `)`
		topArgs = slices.Concat([]any{src.UID, src.UID}, namedArgs, []any{src.UID}, namedArgs)
	}
	return `p.namespace = ? AND p.uid IN (WITH RECURSIVE down(uid, depth) AS (
` + top + `
UNION ALL
SELECT r.object_uid, down.depth + 1 FROM down JOIN owners r ON r.owner_uid = down.uid WHERE r.is_controller = 1 AND down.depth < 8
) SELECT uid FROM down)`, append([]any{src.Namespace}, topArgs...)
}

// jsonList is list as a JSON array, one statement arg however long it is.
func jsonList(list []string) string {
	b, _ := json.Marshal(list)
	return string(b)
}

// boundTo is the condition that column holds the UID src is bound to, with the args
// it binds; none for a source bound to no UID.
func boundTo(column string, src ScopeSource) (string, []any) {
	if src.UID == "" {
		return "", nil
	}
	return " AND " + column + " = ?", []any{src.UID}
}

// containersOf is the condition on the container c of the pod p that src reads
// it, with the args it binds: one it names; with none named, any when it asks
// for every one, else p's default container.
func containersOf(src ScopeSource) (string, []any) {
	switch {
	case len(src.Containers) > 0:
		return " AND c.name IN (" + cluster.Placeholders(len(src.Containers)) + ")", asArgs(src.Containers)
	case src.AllContainers:
		return "", nil
	}
	return " AND c.name = " + defaultContainer, nil
}

// defaultContainer is the name of the pod p's default container, as kubectl logs
// picks it: the one the annotation names when p has it, else p's first.
const defaultContainer = `coalesce(
(SELECT d.name FROM containers d WHERE d.pod_uid = p.uid AND d.name = p.body ->> '$.metadata.annotations."` + DefaultContainerAnnotation + `"'),
(SELECT d.name FROM containers d WHERE d.pod_uid = p.uid AND d.is_init = 0 ORDER BY d.position LIMIT 1))`

// kindOf is src's kind in the mirror, refusing one outside the enum.
func kindOf(src ScopeSource) (mirrorKind, error) {
	kind, ok := mirrorKinds[src.Kind]
	if !ok {
		return mirrorKind{}, refusal.New(refusal.CodeBadScope, fmt.Sprintf("Kubetail cannot read the logs of a %q", src.Kind))
	}
	return kind, nil
}

// PodCount is a workload source's pods, and those with a previous instance of a
// container it reads.
type PodCount struct {
	Pods     int
	Previous int
}

// CountPods counts src's pods as resolveScope walks to them, for the LogsView tool's
// receipt.
func CountPods(q cluster.CacheReading, src ScopeSource) (PodCount, error) {
	kind, err := kindOf(src)
	if err != nil {
		return PodCount{}, err
	}
	containers, containerArgs := containersOf(src)
	pods, podArgs := podsOf(src, kind)
	rows, err := reading{q}.rows(`SELECT count(*),
coalesce(sum(EXISTS (SELECT 1 FROM containers c WHERE c.pod_uid = p.uid AND c.last_container_id <> ''`+containers+`)), 0)
FROM objects p WHERE p.api_version = 'v1' AND p.kind = 'Pod' AND `+pods, slices.Concat(containerArgs, podArgs)...)
	if err != nil {
		return PodCount{}, err
	}
	return PodCount{Pods: int(cluster.CellInteger(rows[0][0])), Previous: int(cluster.CellInteger(rows[0][1]))}, nil
}

// filterLabels is the node label each filter field other than the node reads.
var filterLabels = map[FilterField]string{
	FilterRegion: labelRegion,
	FilterZone:   labelZone,
	FilterOS:     labelOS,
	FilterArch:   labelArch,
}

// filterWhere is f as a condition on the pod p, with the args it binds: its node
// among f's values, or a node the mirror holds whose label f reads holds one of
// them, which leaves out a pod whose node the mirror lacks.
func filterWhere(f ScopeFilter) (string, []any) {
	in := cluster.Placeholders(len(f.Values))
	if f.Field == FilterNode {
		return "p.node_name IN (" + in + ")", asArgs(f.Values)
	}
	return `p.node_name IN (SELECT n.name FROM objects n JOIN labels l ON l.object_uid = n.uid
WHERE n.api_version = 'v1' AND n.kind = 'Node' AND l.key = ? AND l.value IN (` + in + "))",
		append([]any{filterLabels[f.Field]}, asArgs(f.Values)...)
}

// streamWhere is f, a stream filter checkFilters passed, as a condition on the
// container c of the pod p, with the args it binds.
func streamWhere(f ScopeFilter) (string, []any) {
	rows := make([]string, len(f.Values))
	args := make([]any, 0, 3*len(f.Values))
	for i, v := range f.Values {
		parts, _ := splitStream(v)
		rows[i] = "(?, ?, ?)"
		args = append(args, parts[0], parts[1], parts[2])
	}
	return "(p.namespace, p.name, c.name) IN (VALUES " + strings.Join(rows, ", ") + ")", args
}

// asArgs is list as a statement's args.
func asArgs(list []string) []any {
	args := make([]any, len(list))
	for i, s := range list {
		args[i] = s
	}
	return args
}

var (
	// ErrNoCache is a cluster with no cache to resolve a view against.
	ErrNoCache = refusal.New(refusal.CodeNoCache, "this cluster has no cache yet")
	// ErrSyncing is a cache whose verdict withholds its rows: a pod missing from it
	// may still exist.
	ErrSyncing = refusal.New(refusal.CodeSyncing, "this cluster's cache is still syncing")
	// ErrTooMany is a view of more than MaxStreams containers.
	ErrTooMany = refusal.New(refusal.CodeTooMany, fmt.Sprintf("this view reads more than %d containers, the most Kubetail reads at once; filter it by node, or narrow it to fewer sources, containers or pods", MaxStreams))
	// errCut is a mirror answer cut at its bounds. Asking again does not shrink it.
	errCut = refusal.New(refusal.CodeTooMany, "the cluster's cache answered more than Kubetail reads at once")
)

// locate is how the syncers of cluster id's log file find an instance in the mirror of
// serverUID: the log the kubelet serves it under now. The kubelet names no instance, so
// a restart or a pod recreated under its name between a resolve and a write would
// otherwise file another instance's lines under it.
func (s *Service) locate(id cluster.ClusterID, serverUID string) logsync.Locate {
	return func(ctx context.Context, inst logsync.Instance) (kubelet.Log, bool, error) {
		// The pod by its UID, so one recreated under its name is not found: the
		// resolve hands out each of the container's instances that a request serves.
		scope := Scope{Sources: []ScopeSource{{
			Namespace: inst.Namespace, Kind: SourcePod, Name: inst.PodName, UID: inst.PodUID,
			Containers: []string{inst.ContainerName},
		}}}
		resolved, err := resolveScope(ctx, s.clusters, id, serverUID, scope)
		if err != nil {
			return kubelet.Log{}, false, err
		}
		for _, st := range resolved.streams {
			if st.gen.instance == inst.ContainerID {
				return st.log(), true, nil
			}
		}
		return kubelet.Log{}, false, nil
	}
}

// serves is how the syncers of cluster id's log file check a write against the mirror
// of serverUID: whether locate would still find the instance where the read asked for
// it, and its finish time. A syncer asks before every batch it writes, so the check is
// one statement where locate resolves a scope. Only a miss pays for a whole locate,
// which tells a pod gone from a mirror that cannot show it: that refusal fails the try,
// which retries.
func (s *Service) serves(id cluster.ClusterID, serverUID string) logsync.Serves {
	locate := s.locate(id, serverUID)
	return func(ctx context.Context, inst logsync.Instance, read kubelet.Log) (int64, bool, error) {
		var log kubelet.Log
		var served, found bool
		err := s.clusters.CachedData().ReadActive(ctx, id, serverUID, maxRows, maxBytes, func(q cluster.CacheReading, _ cluster.ActiveCluster) (err error) {
			log, served, found, err = reading{q}.served(inst)
			return err
		})
		if err != nil {
			return 0, false, mirrorErr(err)
		}
		if !found {
			if log, served, err = locate(ctx, inst); err != nil {
				return 0, false, err
			}
		}
		if !served || log.Key != read.Key || log.Previous != read.Previous {
			return 0, false, nil
		}
		return log.FinishedAt, true, nil
	}
}

// served is locate's answer for inst, as far as a write's check reads it, from the
// mirror's row of inst's pod, by its UID, and container. found is false when the mirror
// holds no such row.
func (r reading) served(inst logsync.Instance) (log kubelet.Log, served, found bool, err error) {
	rows, err := r.rows(`SELECT c.container_id, c.last_container_id,
(SELECT s.value FROM json_each(p.body,
	CASE c.is_init WHEN 1 THEN '$.status.initContainerStatuses' ELSE '$.status.containerStatuses' END) s
WHERE s.value ->> '$.name' = c.name)
FROM objects p JOIN containers c ON c.pod_uid = p.uid
WHERE p.api_version = 'v1' AND p.kind = 'Pod' AND p.uid = ? AND p.namespace = ? AND p.name = ? AND c.name = ?`,
		inst.PodUID, inst.Namespace, inst.PodName, inst.ContainerName)
	if err != nil || len(rows) == 0 {
		return kubelet.Log{}, false, false, err
	}
	st := stream{
		key:     logline.StreamKey{Namespace: inst.Namespace, PodName: inst.PodName, ContainerName: inst.ContainerName},
		gen:     generation{instance: inst.ContainerID},
		current: cluster.CellText(rows[0][0]),
		last:    cluster.CellText(rows[0][1]),
	}
	// A resolve hands out no instance without a valid id, which ask takes for granted.
	if !logline.ValidContainerID(inst.ContainerID) || st.ask() == askNone {
		return kubelet.Log{}, false, true, nil
	}
	// The finish time as streams gives it: the last instance's when inst is that one,
	// which locate finds first.
	_, st.finishedAt = instanceTimes(cluster.CellText(rows[0][2]), inst.ContainerID == st.last)
	return st.log(), true, true, nil
}
