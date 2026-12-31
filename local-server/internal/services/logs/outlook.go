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

// sourceName names src as kubectl names an object: "pods/web-1 in prod".
func sourceName(src ScopeSource) string {
	return mirrorKinds[src.Kind].resource + "/" + src.Name + " in " + src.Namespace
}
