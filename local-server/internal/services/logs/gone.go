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

// noteSources reads resolved, a resolve of the tail's view, for what became of each
// source now. A pod named by itself is bound to its UID once the mirror shows it, so a
// pod recreated under its name is another pod, which the view does not read. A source
// bound to a UID is deleted while the mirror records its deletion (resolved.deleted):
// an object the mirror merely lacks may not be listed yet, and one it pruned may come
// back. Each resolve judges afresh, so a source the mirror shows again is not deleted.
// A deleted pod is gone. A workload is never gone: nothing the mirror holds says its
// last pod has left, and one named by itself can be created again.
func (t *tail) noteSources(resolved resolvedScope) {
	sources := t.start.scope.Sources
	t.deletedPods = resolved.deletedPods
	for i, uid := range resolved.sourceUIDs {
		src := &sources[i]
		if uid != "" && src.Kind == SourcePod {
			src.UID = uid
		}
		t.deleted[i] = resolved.deleted[i]
		t.gone[i] = resolved.deleted[i] && src.Kind == SourcePod
	}
}

// sendDeleted sends a source-deleted notice for each deleted workload of the view,
// once a source: the tail reads the pods it leaves and does not end.
func (t *tail) sendDeleted(ctx context.Context, out chan<- TailFrame) error {
	for i, src := range t.start.scope.Sources {
		if !t.deleted[i] || t.gone[i] || t.told[i] {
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

// podsHeld is the UID of each pod the tail reads now or is joining, once each, for a
// resolve to say which are deleted.
func (t *tail) podsHeld() []string {
	var pods []string
	for tr := range t.readers() {
		if uid := tr.r.st.gen.uid; tr.active() && !slices.Contains(pods, uid) {
			pods = append(pods, uid)
		}
	}
	return pods
}

// allGone is whether every source of the tail's view is gone.
func (t *tail) allGone() bool {
	return len(t.gone) > 0 && !slices.Contains(t.gone, false)
}

// sourceName names src as kubectl names an object: "pods/web-1 in prod".
func sourceName(src ScopeSource) string {
	return mirrorKinds[src.Kind].resource + "/" + src.Name + " in " + src.Namespace
}

// goneEnding is the ending of a view whose every source in sources is gone, naming
// each once: "pods/web-1 in prod was deleted".
func goneEnding(sources []ScopeSource) refusal.Refusal {
	var names []string
	for _, src := range sources {
		name := sourceName(src)
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	verb := " was deleted"
	if len(names) > 1 {
		verb = " were deleted"
	}
	return refusal.New(refusal.CodeFinished, strings.Join(names, ", ")+verb)
}
