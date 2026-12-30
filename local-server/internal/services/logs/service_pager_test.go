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
	"fmt"
	"io"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstest"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
)

// servicePager answers pages from a Service over a mirror and a kubelet that hold a
// world: a pod for each of its living pods, on node-a, and for each of their
// containers the log of its newest instance and of the one before it, each line the
// world says the kubelet serves. The file holds the lines of every instance the view
// does not read, and of those it reads each run of lines an earlier read saved. A
// first page reads sources, the world's containers: a source for each pod, and another
// for those of its containers read with Previous.
type servicePager struct {
	svc     *Service
	f       *fakeService
	kubelet *logstest.Server
	sources []ScopeSource
	// read counts the bytes of the kubelet's bodies the service has read.
	read *atomic.Int64
	// logs is the kubelet's log of each instance it serves, by its id, and served
	// every state of that log, oldest first: the lines it served, at their places.
	logs   map[string]string
	served map[string][][]logstore.Line
}

// newServicePager is the service over w, its first pages resolved at now.
func newServicePager(t testing.TB, w world, now time.Time) *servicePager {
	t.Helper()
	kubelet := newLogServer()
	logs := map[string]string{}
	var sources []ScopeSource
	objects := webNodes()
	pods := map[string]map[string]any{}
	for _, in := range w.instances {
		newest, previous := w.lastTwo(in.ContainerKey)
		if newest == nil || in.id != newest.id {
			continue // a deleted pod's instance, or one before its container's newest
		}
		i := slices.IndexFunc(sources, func(s ScopeSource) bool {
			return s.Namespace == in.Namespace && s.Name == in.PodName && s.Previous == in.previousOnly
		})
		if i < 0 {
			i = len(sources)
			sources = append(sources, ScopeSource{Namespace: in.Namespace, Kind: SourcePod, Name: in.PodName, Previous: in.previousOnly})
		}
		sources[i].Containers = append(sources[i].Containers, in.ContainerName)

		name := in.Namespace + "/" + in.PodName
		body := pods[name]
		if body == nil {
			body = pod(in.PodName, worldPodUID(in.Namespace, in.PodName, false), "node-a", nil)
			body["metadata"].(map[string]any)["namespace"] = in.Namespace
			pods[name] = body
			objects = append(objects, body)
		}
		spec, status := body["spec"].(map[string]any), body["status"].(map[string]any)
		spec["containers"] = append(spec["containers"].([]any), map[string]any{"name": in.ContainerName, "image": in.ContainerName + ":1"})
		status["containerStatuses"] = append(status["containerStatuses"].([]any), worldStatus(newest, previous))

		log := name + "/" + in.ContainerName
		kubelet.Add(log)
		logs[newest.id] = log
		if previous != nil {
			kubelet.Add(log, kubeletLines(*previous)...)
			kubelet.Restart(log)
			logs[previous.id] = log + "/previous"
		}
		kubelet.Add(log, kubeletLines(*newest)...)
	}
	svc, f := serviceOver(t, newMirror(t, objects...), kubelet)
	svc.set.now = func() time.Time { return now }
	read := new(atomic.Int64)
	client := *f.lease.conn.HTTPClient
	client.Transport = countingTransport{RoundTripper: client.Transport, read: read}
	f.lease.conn.HTTPClient = &client
	fileUnread(t, svc, f, w)
	p := &servicePager{svc: svc, f: f, kubelet: kubelet, sources: sources, read: read, logs: logs, served: map[string][][]logstore.Line{}}
	for _, in := range w.read(nil) {
		p.served[in.id] = [][]logstore.Line{servedLines(*in)}
		if !slices.ContainsFunc(in.lines, func(l worldLine) bool { return !l.served }) {
			continue
		}
		p.served[in.id] = append(p.served[in.id], servingLines(*in))
		fileSaved(t, svc, f, *in)
	}
	return p
}

// followOne opens a follow of one instance the view reads, the newest of a container
// that runs, and waits until it has saved every line the kubelet serves of it: a
// follow's view of its instance is as of its last receipt. False with no such
// instance.
func (p *servicePager) followOne(t *testing.T, w world) bool {
	t.Helper()
	for _, in := range w.read(nil) {
		if newest, _ := w.lastTwo(in.ContainerKey); newest.id != in.id || in.waiting {
			continue
		}
		hf, row := openFollow(t, p.svc, p.f, worldRow(*in))
		var last *logstore.Pos
		if lines := servedLines(*in); len(lines) > 0 {
			last = &lines[len(lines)-1].Pos
		}
		awaitFollow(t, p.svc, p.f, hf, row, last, connected)
		return true
	}
	return false
}

// rotate drops the oldest lines of in's log from the kubelet, every line before its
// keep-th, as the node rotates a log away.
func (p *servicePager) rotate(in *instance, keep int) {
	for j := range keep {
		in.lines[j].served = false
	}
	log := p.logs[in.id]
	p.kubelet.Clear(log)
	p.kubelet.Add(log, kubeletLines(*in)...)
	p.served[in.id] = append(p.served[in.id], servingLines(*in))
}

// fileSaved files each run of in's lines an earlier read saved in the file behind svc,
// at the places the kubelet served them before it rotated any away, each run a chunk
// linked to nothing. The first is at the log's beginning where it starts there.
func fileSaved(t testing.TB, svc *Service, f *fakeService, in instance) {
	t.Helper()
	all := servedLines(in)
	var fills []logstore.Fill
	for j, l := range in.lines {
		switch {
		case !l.saved:
		case j > 0 && in.lines[j-1].saved:
			fills[len(fills)-1].Lines = append(fills[len(fills)-1].Lines, all[j])
		default:
			fills = append(fills, logstore.Fill{Lines: []logstore.Line{all[j]}, AtBeginning: j == 0})
		}
	}
	file := fileOf(t, svc, f)
	rows, err := file.PutStreams(t.Context(), []logstore.Stream{worldRow(in)})
	require.NoError(t, err)
	for i := range fills {
		fills[i].Stream = rows[0]
	}
	_, err = file.Write(t.Context(), fills, true)
	require.NoError(t, err)
}

// worldRow is in's row in the file.
func worldRow(in instance) logstore.Stream {
	return logstore.Stream{
		Namespace: in.Namespace, PodName: in.PodName, PodUID: worldPodUID(in.Namespace, in.PodName, in.podGone),
		ContainerName: in.ContainerName, ContainerID: in.id, NodeName: "node-a", Labels: "{}",
	}
}

// lastTwo is the newest instance of container in a living pod and the one before it,
// each nil for none.
func (w world) lastTwo(container logline.ContainerKey) (newest, previous *instance) {
	var living []*instance
	for i := range w.instances {
		if in := &w.instances[i]; in.ContainerKey == container && !in.podGone {
			living = append(living, in)
		}
	}
	for _, in := range living {
		if newest == nil || in.restarts > newest.restarts {
			newest = in
		}
	}
	for _, in := range living {
		if in.restarts == newest.restarts-1 {
			previous = in
		}
	}
	return newest, previous
}

// worldStatus is the status of a container whose newest instance is newest and whose
// instance before it is previous (nil for none), as a runtime gives it: newest runs,
// or the container waits to start again after it.
func worldStatus(newest, previous *instance) map[string]any {
	terminated := func(in *instance) map[string]any {
		return map[string]any{"terminated": map[string]any{"containerID": in.id}}
	}
	status := map[string]any{"name": newest.ContainerName, "restartCount": int64(newest.restarts)}
	switch {
	case newest.waiting:
		status["state"] = map[string]any{"waiting": map[string]any{"reason": "CrashLoopBackOff"}}
		status["lastState"] = terminated(newest)
	default:
		status["containerID"] = newest.id
		status["state"] = map[string]any{"running": map[string]any{}}
		if previous != nil {
			status["lastState"] = terminated(previous)
		}
	}
	return status
}

// worldPodUID is the UID of the pod namespace/name, and of the deleted pod of that
// name when gone.
func worldPodUID(namespace, name string, gone bool) string {
	uid := "uid-" + namespace + "-" + name
	if gone {
		uid += "-gone"
	}
	return uid
}

// kubeletLines is in's lines the kubelet serves, as it serves them.
func kubeletLines(in instance) []string {
	var out []string
	for _, l := range in.lines {
		if l.served {
			out = append(out, l.ts.Format(logline.KubeletTimeFormat)+" "+l.message)
		}
	}
	return out
}

// fileUnread files the lines of each instance of w that its view does not read in the
// file behind svc, as the pages of an earlier view would have.
func fileUnread(t testing.TB, svc *Service, f *fakeService, w world) {
	t.Helper()
	file := fileOf(t, svc, f)
	read := w.read(nil)
	for _, in := range w.instances {
		if len(in.lines) == 0 || slices.ContainsFunc(read, func(r *instance) bool { return r.id == in.id }) {
			continue
		}
		rows, err := file.PutStreams(t.Context(), []logstore.Stream{worldRow(in)})
		require.NoError(t, err)
		_, err = file.Write(t.Context(), []logstore.Fill{{Stream: rows[0], Lines: servedLines(in)}}, true)
		require.NoError(t, err)
	}
}

// countingTransport counts in read the bytes of each response body its caller reads.
type countingTransport struct {
	http.RoundTripper
	read *atomic.Int64
}

func (c countingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := c.RoundTripper.RoundTrip(req)
	if err == nil {
		resp.Body = countingBody{ReadCloser: resp.Body, read: c.read}
	}
	return resp, err
}

// countingBody is a body that counts in read the bytes its caller reads.
type countingBody struct {
	io.ReadCloser
	read *atomic.Int64
}

func (b countingBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.read.Add(int64(n))
	return n, err
}

// Fetch is the service's page for req. Each cursor the page hands out must decode, the
// ways a traversal does not follow too.
func (p *servicePager) Fetch(ctx context.Context, _ cluster.ClusterID, req FetchRequest) (FetchResponse, error) {
	if req.Cursor == nil {
		req.Sources = p.sources
	}
	resp, err := p.svc.Fetch(ctx, "7", req)
	if err != nil {
		return resp, err
	}
	for _, token := range []*string{resp.Page.Next, resp.Page.Prev, resp.Page.Follow} {
		if token == nil {
			continue
		}
		if _, err := decodeCursor(*token); err != nil {
			return resp, fmt.Errorf("decoding a cursor the page handed out: %w", err)
		}
	}
	return resp, nil
}

// rows is each instance's row in file, by its id, for those the file holds.
func (p *servicePager) rows(t *testing.T, file *logstore.Store) map[string]int64 {
	t.Helper()
	out := map[string]int64{}
	for _, src := range p.sources {
		streams, err := file.PodStreams(t.Context(), src.Namespace, src.Name, "")
		require.NoError(t, err)
		for _, s := range streams {
			out[s.ContainerID] = s.ID
		}
	}
	return out
}

// servedLines is every line of in as the file stores it, at the place the kubelet
// served it before it rotated any away.
func servedLines(in instance) []logstore.Line {
	every := func(worldLine) bool { return true }
	out := make([]logstore.Line, len(in.lines))
	for i, l := range in.lines {
		out[i] = logstore.Line{TS: l.ts.UnixNano(), Ord: ordinalOf(&in, i, every), Message: l.message}
	}
	return out
}

// servingLines is each line of in the kubelet serves now, at the place it serves it.
func servingLines(in instance) []logstore.Line {
	isServed := func(l worldLine) bool { return l.served }
	var out []logstore.Line
	for i, l := range in.lines {
		if l.served {
			out = append(out, logstore.Line{TS: l.ts.UnixNano(), Ord: ordinalOf(&in, i, isServed), Message: l.message})
		}
	}
	return out
}

// The service pager reads the contract's example as the model does (G11, G18).
func TestTheServicePagerReadsItsWorld(t *testing.T) {
	t.Parallel()
	w := webWorld()
	w.instances = append(w.instances, instanceOf("default", "web-1", "sidecar", 0))
	req := FetchRequest{PageFrom: PageFromFirst, Until: timeAt(time.Minute), PageSize: 3}
	p := newServicePager(t, w, at(time.Hour))
	resp, err := p.Fetch(t.Context(), "", req)
	require.NoError(t, err)
	assert.Equal(t, []string{"0s a", "3s c", "5s b"}, stamps(resp.Records))
	assert.Equal(t, at(time.Hour), resp.ResolvedAt)
	rows := p.rows(t, fileOf(t, p.svc, p.f))
	for _, in := range w.instances {
		assert.Contains(t, rows, in.id)
	}
}

// The service pager serves a container's last two instances and files the lines of the
// others, and the service reads them as the model does: web-1 ran A, then B, and runs
// C, web-2 waits to start again after D, and web-3 is deleted (G20).
func TestTheServicePagerServesTheInstancesAViewReads(t *testing.T) {
	t.Parallel()
	waiting := webInstance("web-2", 0, served(4*time.Second, "d"))
	waiting.waiting = true
	gone := webInstance("web-3", 0, served(5*time.Second, "gone"))
	gone.podGone = true
	w := world{instances: []instance{
		webInstance("web-1", 0, served(0, "a")),
		webInstance("web-1", 1, served(1*time.Second, "b")),
		webInstance("web-1", 2, served(2*time.Second, "c")),
		waiting,
		gone,
	}}
	req := FetchRequest{PageFrom: PageFromFirst, Until: timeAt(time.Minute)}
	p := newServicePager(t, w, at(time.Hour))

	resp, err := p.Fetch(t.Context(), "", req)
	require.NoError(t, err)
	want := w.firstPage(req, at(time.Hour)).records
	assert.Equal(t, []string{"1s b", "2s c", "4s d"}, stamps(want))
	var found problems
	sameRecords(resp.Records, want, &found)
	assert.Empty(t, found)

	assert.Contains(t, p.rows(t, fileOf(t, p.svc, p.f)), w.instances[0].id, "the file holds the older instance")
	assert.Len(t, rowsOf(t, p.svc, p.f, "web-3"), 1, "the file holds the deleted pod")
}
