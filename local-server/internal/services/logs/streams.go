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
	"encoding/json"

	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
)

// ScopeStream is one container a scope's sources lead to: its name, the index of
// the first source that leads to it, and where its pod runs.
type ScopeStream struct {
	Namespace     string
	PodName       string
	ContainerName string
	Source        int
	Place         logline.Place
}

// id is s's key in a stream collection watch, as a stream filter's value names it.
func (s ScopeStream) id() string {
	return s.Namespace + "/" + s.PodName + "/" + s.ContainerName
}

// StreamCollectionWatchFrame is one frame of WatchStreamCollection: a stream
// added, modified or deleted, or the Bookmark closing the snapshot, with no stream.
type StreamCollectionWatchFrame struct {
	Type   cluster.CollectionWatchFrameType
	Stream *ScopeStream
}

// ID is the frame's stream's id, nil on a Bookmark.
func (f StreamCollectionWatchFrame) ID() *string {
	if f.Stream == nil {
		return nil
	}
	id := f.Stream.id()
	return &id
}

// WatchStreamCollection streams the containers scope's sources lead to, its filters
// dropped, as a collection watch keyed by namespace/pod/container. It reads them
// again as the mirror's pods, the workloads its sources walk through, and the
// labels of the nodes its streams run on change. It refuses what a view of scope
// refuses, before the first frame or, past it, by ending the stream with the
// refusal. The stream ends cleanly when the cache goes, as the mirror's watches do.
func (s *Service) WatchStreamCollection(ctx context.Context, id cluster.ClusterID, scope Scope) (*cluster.Stream[StreamCollectionWatchFrame], error) {
	scope = Scope{Sources: scope.Sources}
	t, err := resolve(ctx, s.clusters, id, "", scope, false)
	if err != nil {
		return nil, err
	}
	// The watches end with the stream, which ends with ctx: NewStream reads a
	// cancelled ctx as no failure.
	watchCtx, stop := context.WithCancel(ctx)
	moved, ended, err := s.watchMirror(watchCtx, id, t.cacheID, scope)
	if err != nil {
		stop()
		return nil, err
	}
	// Read again now the watches listen, so no change falls between the two.
	if t, err = resolve(ctx, s.clusters, id, "", scope, false); err != nil {
		stop()
		return nil, err
	}
	return cluster.NewStream(ctx, func(ctx context.Context, out chan<- StreamCollectionWatchFrame) error {
		defer stop()
		// A send fails only once ctx has ended, which the loop reads next.
		held := map[string]ScopeStream{}
		if sendChanges(ctx, out, held, scopeStreams(t)) {
			send(ctx, out, StreamCollectionWatchFrame{Type: cluster.CollectionWatchFrameBookmark})
		}
		for {
			select {
			case <-ctx.Done():
				return nil
			case err := <-ended:
				return err
			case change := <-moved:
				if !anyRelevant(change, moved, held) {
					continue
				}
				t, err := resolve(ctx, s.clusters, id, "", scope, false)
				if err != nil {
					return err
				}
				sendChanges(ctx, out, held, scopeStreams(t))
			}
		}
	}), nil
}

// mirrorChange is a frame of one of the mirror's watches past its snapshot, and
// whether it is a node's.
type mirrorChange struct {
	frame cluster.ClusterCachedDataObjectCollectionWatchFrame
	node  bool
}

// anyRelevant takes change and every change already waiting behind it on moved, and
// is whether any of them can move the streams held: a burst is read again once.
func anyRelevant(change mirrorChange, moved <-chan mirrorChange, held map[string]ScopeStream) bool {
	found := relevant(change, held)
	for {
		select {
		case next := <-moved:
			found = relevant(next, held) || found
		default:
			return found
		}
	}
}

// relevant is whether change can move the streams held: any pod or workload, and a
// node a stream runs on, gone or with its place changed.
func relevant(change mirrorChange, held map[string]ScopeStream) bool {
	if !change.node {
		return true
	}
	obj := change.frame.Object
	if obj == nil {
		return false
	}
	for _, st := range held {
		if st.Place.NodeName != obj.Name {
			continue
		}
		if change.frame.Type == cluster.CollectionWatchFrameDeleted {
			return true
		}
		place, ok := placeOf(obj.Name, string(obj.RawJSON))
		return ok && place != st.Place
	}
	return false
}

// watchMirror opens the watches of cacheID that can move scope's streams: the pods
// and each workload kind in its namespaces, and the nodes. moved carries each of
// their frames past its snapshot, and ended the end of the first to close, nil for
// a clean one. Both stop once ctx ends.
func (s *Service) watchMirror(ctx context.Context, id cluster.ClusterID, cacheID cluster.ClusterCacheID, scope Scope) (<-chan mirrorChange, <-chan error, error) {
	data := s.clusters.CachedData()
	namespaces := scope.namespaces()
	moved := make(chan mirrorChange)
	ended := make(chan error, 1)
	follow := func(w objectWatch, node bool) {
		go func() {
			synced := false
			for frame := range w.Frames {
				if synced {
					select {
					case moved <- mirrorChange{frame, node}:
					// coverage:ignore-start the stream ending as a frame arrives
					case <-ctx.Done():
						return
						// coverage:ignore-stop
					}
				}
				synced = synced || frame.Type == cluster.CollectionWatchFrameBookmark
			}
			select {
			case ended <- w.Err():
			default: // another watch ended first, which ends the stream
			}
		}()
	}
	pods, err := data.WatchObjectCollectionByNamespaces(ctx, id, cacheID, "v1", "pods", namespaces)
	if err != nil {
		return nil, nil, err
	}
	follow(pods, false)
	nodes, err := data.WatchObjectCollection(ctx, id, cacheID, "v1", "nodes")
	if err != nil {
		return nil, nil, err
	}
	follow(nodes, true)
	for _, kind := range scope.workloadKinds() {
		w, err := data.WatchObjectCollectionByNamespaces(ctx, id, cacheID, kind.apiVersion, kind.resource, namespaces)
		if err != nil {
			return nil, nil, err
		}
		follow(w, false)
	}
	return moved, ended, nil
}

// scopeStreams is each container t's streams read, once, in order.
func scopeStreams(t target) []ScopeStream {
	var out []ScopeStream
	seen := map[string]bool{}
	for _, st := range t.streams {
		s := ScopeStream{Namespace: st.key.Namespace, PodName: st.key.PodName, ContainerName: st.key.ContainerName, Source: st.source, Place: st.place}
		if !seen[s.id()] {
			seen[s.id()] = true
			out = append(out, s)
		}
	}
	return out
}

// sendChanges sends what takes held to now, and makes held now: an Added or a
// Modified for each stream new or changed, in order, then a Deleted for each one
// gone. It is false once the consumer is gone.
func sendChanges(ctx context.Context, out chan<- StreamCollectionWatchFrame, held map[string]ScopeStream, now []ScopeStream) bool {
	kept := map[string]bool{}
	for _, st := range now {
		kept[st.id()] = true
		was, ok := held[st.id()]
		if ok && was == st {
			continue
		}
		typ := cluster.CollectionWatchFrameAdded
		if ok {
			typ = cluster.CollectionWatchFrameModified
		}
		held[st.id()] = st
		if !send(ctx, out, StreamCollectionWatchFrame{Type: typ, Stream: &st}) {
			return false
		}
	}
	for key, st := range held {
		if kept[key] {
			continue
		}
		delete(held, key)
		if !send(ctx, out, StreamCollectionWatchFrame{Type: cluster.CollectionWatchFrameDeleted, Stream: &st}) {
			return false
		}
	}
	return true
}

// objectWatch is a watch of mirrored objects.
type objectWatch = *cluster.Stream[cluster.ClusterCachedDataObjectCollectionWatchFrame]

// send puts frame on out, and is false once ctx has ended.
func send[T any](ctx context.Context, out chan<- T, frame T) bool {
	select {
	case out <- frame:
		return true
	case <-ctx.Done():
		return false
	}
}

// placeOf is the place of node name, whose body is raw, as resolve reads it, and
// false for a body that does not parse.
func placeOf(name, raw string) (logline.Place, bool) {
	var node struct {
		Metadata struct {
			Labels map[string]string `json:"labels"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal([]byte(raw), &node); err != nil {
		return logline.Place{}, false
	}
	l := node.Metadata.Labels
	return logline.Place{NodeName: name, Region: l[labelRegion], Zone: l[labelZone], OS: l[labelOS], Arch: l[labelArch]}, true
}
