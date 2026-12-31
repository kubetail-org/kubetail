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
	"context"
	"slices"
	"strings"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// outlook is what a resolve of a tail's view says can still come from one source.
type outlook int

const (
	// outlookUnknown is a source the resolve could not judge: it could not apply the
	// view's filters, for want of nodes, and showed no instance. It is a source's
	// outlook before the first resolve too.
	outlookUnknown outlook = iota
	// outlookMore is a source that can get an instance no reader reads yet: a workload,
	// which can get new pods, or a pod with a container that has no log yet.
	outlookMore
	// outlookRestarts is a pod that gets a new instance only when a container restarts,
	// and only an instance that was read has its next one read.
	outlookRestarts
	// outlookFinished is a source that can give no new line: its readers send what is
	// left.
	outlookFinished
	// outlookGone is a pod named by itself that is deleted: nothing more comes from it,
	// whatever its readers hold.
	outlookGone
)

// outlook is what resolved, a resolve of a tail's view, says can still come from src,
// its source at index i.
func (resolved resolvedScope) outlook(i int, src ScopeSource) outlook {
	switch {
	case resolved.deleted[i] && src.Kind == SourcePod:
		return outlookGone
	case resolved.noNodes != nil:
		return outlookUnknown
	case resolved.finished[i]:
		return outlookFinished
	case src.Kind != SourcePod || resolved.starting[i]:
		return outlookMore
	}
	return outlookRestarts
}

// noteSources reads resolved, a resolve of the tail's view, for what became of each
// source now. A pod named by itself is bound to its UID once the mirror shows it, so a
// pod recreated under its name is another pod, which the view does not read. A source
// bound to a UID is deleted while the mirror records its deletion (resolved.deleted):
// an object the mirror merely lacks may not be listed yet, and one it pruned may come
// back. Each resolve judges afresh, so a source the mirror shows again is not deleted.
// A deleted pod is gone. A workload is never gone: nothing the mirror holds says its
// last pod has left, and one named by itself can be created again. Each reader of a
// pod whose deletion the mirror records keeps it (tailReader.podDeleted), though the
// resolve retries or a later one finds the record trimmed.
func (t *tail) noteSources(resolved resolvedScope) {
	sources := t.start.scope.Sources
	for tr := range t.readers() {
		if resolved.deletedPods[tr.r.st.gen.uid] {
			tr.podDeleted = true
		}
	}
	for i, uid := range resolved.sourceUIDs {
		src := &sources[i]
		if uid != "" && src.Kind == SourcePod {
			src.UID = uid
		}
		t.deleted[i] = resolved.deleted[i]
		t.outlooks[i] = resolved.outlook(i, *src)
	}
}

// sendDeleted sends a source-deleted notice for each deleted workload of the view,
// once a source: the tail reads the pods it leaves and does not end.
func (t *tail) sendDeleted(ctx context.Context, out chan<- TailFrame) error {
	for i, src := range t.start.scope.Sources {
		if !t.deleted[i] || t.outlooks[i] == outlookGone || t.told[i] {
			continue
		}
		t.told[i] = true
		notice := Notice{Code: refusal.CodeSourceDeleted, Message: sourceName(src) + " was deleted"}
		if err := sendTailFrame(ctx, out, TailFrame{Notice: &notice}); err != nil {
			return err
		}
	}
	return nil
}

// podsHeld is the UID of each pod the tail has lines still to send of (sending), once
// each, for a resolve to say which are deleted.
func (t *tail) podsHeld() []string {
	var pods []string
	for tr := range t.readers() {
		if uid := tr.r.st.gen.uid; tr.sending() && !slices.Contains(pods, uid) {
			pods = append(pods, uid)
		}
	}
	return pods
}

// allGone is whether every source of the tail's view is gone.
func (t *tail) allGone() bool {
	return len(t.outlooks) > 0 && !slices.ContainsFunc(t.outlooks, func(o outlook) bool { return o != outlookGone })
}

// sourceName names src as kubectl names an object: "pods/web-1 in prod".
func sourceName(src ScopeSource) string {
	return mirrorKinds[src.Kind].resource + "/" + src.Name + " in " + src.Namespace
}

// viewEnding is the refusal that ends the tail once nothing more can come from its
// view, nil while something can. Each source says what can still come from it (outlook),
// and each reader what became of its instance (prospect), for every source that
// leads to it. Nothing more comes from a source that is gone, or that no reader still
// reads and that is finished, or a pod whose instances are all excluded, though one of
// its containers could restart: no new pod joins a pod (G42). A previous instance read
// to its end says nothing of whether its pod can give more, and a reader that left,
// was skipped, or whose instance the view no longer shows says nothing at all. A view whose every source ends by its exclusions, a
// finished pod only where none of its instances was read, ends as excludedEnding says,
// any other as finishedEnding does.
func (t *tail) viewEnding() error {
	sources := t.start.scope.Sources
	if len(sources) == 0 {
		// A view with no source has none to end it.
		return nil
	}
	// By source: whether a reader of it still reads, whether an instance of it is
	// excluded, whether an instance of it was read to its end, and whether the next
	// instance of one would be read.
	n := len(sources)
	reading, excluded, read, restarts := make([]bool, n), make([]bool, n), make([]bool, n), make([]bool, n)
	// named is the exclusion of each excluded instance, once for each source of it.
	var named []Exclusion
	for tr := range t.readers() {
		for _, i := range tr.r.st.sources {
			switch tr.prospect() {
			case prospectReading:
				reading[i] = true
			case prospectExcluded:
				excluded[i] = true
				named = append(named, tr.exclusion)
			case prospectRestarts:
				read[i], restarts[i] = true, true
			case prospectRead:
				read[i] = true
			}
		}
	}
	byExclusions := true
	for i, src := range sources {
		switch t.outlooks[i] {
		case outlookUnknown, outlookMore:
			return nil
		case outlookRestarts:
			if reading[i] || !excluded[i] || restarts[i] {
				return nil
			}
		case outlookFinished:
			if reading[i] {
				return nil
			}
			byExclusions = byExclusions && src.Kind == SourcePod && excluded[i] && !read[i]
		case outlookGone:
			byExclusions = false
		}
	}
	if byExclusions {
		return excludedEnding(named)
	}
	return finishedEnding(sources, t.outlooks)
}

// finishedEnding is the ending of a view of sources from which nothing more can come,
// outlooks saying which are finished and which gone, by index. It names each finished
// source once, as kubectl names an object, then each gone one: "pods/web-1 in prod
// finished; pods/web-2 in prod was deleted". A pod whose instances are all excluded is
// neither: a stream-excluded notice named each.
func finishedEnding(sources []ScopeSource, outlooks []outlook) refusal.Refusal {
	var done, deleted []string
	for i, src := range sources {
		name := sourceName(src)
		switch {
		case outlooks[i] == outlookGone && !slices.Contains(deleted, name):
			deleted = append(deleted, name)
		case outlooks[i] == outlookFinished && !slices.Contains(done, name):
			done = append(done, name)
		}
	}
	var parts []string
	if len(done) > 0 {
		parts = append(parts, strings.Join(done, ", ")+" finished")
	}
	switch len(deleted) {
	case 0:
	case 1:
		parts = append(parts, deleted[0]+" was deleted")
	default:
		parts = append(parts, strings.Join(deleted, ", ")+" were deleted")
	}
	return refusal.New(refusal.CodeFinished, strings.Join(parts, "; "))
}

// excludedEnding is the ending of a view whose every instance is excluded, by
// excluded: unauthorized where the cluster denied each, else read-failed, naming each
// container once, in G11's order, as a stream filter spells it.
func excludedEnding(excluded []Exclusion) refusal.Refusal {
	if !slices.ContainsFunc(excluded, func(e Exclusion) bool { return e.Reason != refusal.CodeDenied }) {
		return refusal.New(refusal.CodeUnauthorized, "the cluster refused to show any log of this view")
	}
	slices.SortFunc(excluded, func(a, b Exclusion) int { return compareInstances(a.Key(), b.Key()) })
	var names []string
	for _, e := range excluded {
		names = append(names, e.Stream.Namespace+"/"+e.Stream.PodName+"/"+e.Stream.ContainerName)
	}
	return refusal.New(refusal.CodeReadFailed, "no container of this view could be read: "+strings.Join(slices.Compact(names), ", "))
}
