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
// world: a pod for each of its pods, on node-a, and a log for each instance with
// every line of the world. A first page reads sources, the world's containers.
type servicePager struct {
	svc     *Service
	f       *fakeService
	kubelet *logstest.Server
	sources []ScopeSource
	// read counts the bytes of the kubelet's bodies the service has read.
	read *atomic.Int64
}

// newServicePager is the service over w, its first pages resolved at now.
func newServicePager(t testing.TB, w world, now time.Time) *servicePager {
	t.Helper()
	kubelet := newLogServer()
	var sources []ScopeSource
	containers := map[int][]container{}
	for _, in := range w.instances {
		require.False(t, in.restarts > 0 || in.podGone || in.previousOnly || in.waiting, "the service pager serves no restart (step 11): %s", in.id)
		i := slices.IndexFunc(sources, func(s ScopeSource) bool { return s.Namespace == in.Namespace && s.Name == in.PodName })
		if i < 0 {
			i = len(sources)
			sources = append(sources, ScopeSource{Namespace: in.Namespace, Kind: SourcePod, Name: in.PodName})
		}
		sources[i].Containers = append(sources[i].Containers, in.ContainerName)
		containers[i] = append(containers[i], container{name: in.ContainerName, id: in.id})

		log := in.Namespace + "/" + in.PodName + "/" + in.ContainerName
		kubelet.Add(log)
		for _, l := range in.lines {
			require.True(t, l.served, "the service pager serves every line: %s", in.id)
			kubelet.Add(log, l.ts.Format(logline.KubeletTimeFormat)+" "+l.message)
		}
	}
	objects := webNodes()
	for i, src := range sources {
		body := pod(src.Name, "uid-"+src.Namespace+"-"+src.Name, "node-a", nil, containers[i]...)
		body["metadata"].(map[string]any)["namespace"] = src.Namespace
		objects = append(objects, body)
	}
	svc, f := serviceOver(t, newMirror(t, objects...), kubelet)
	svc.set.now = func() time.Time { return now }
	read := new(atomic.Int64)
	client := *f.lease.conn.HTTPClient
	client.Transport = countingTransport{RoundTripper: client.Transport, read: read}
	f.lease.conn.HTTPClient = &client
	return &servicePager{svc: svc, f: f, kubelet: kubelet, sources: sources, read: read}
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

// servedLines is every line of in as the file stores it. newServicePager serves
// every one.
func servedLines(in instance) []logstore.Line {
	every := func(worldLine) bool { return true }
	out := make([]logstore.Line, len(in.lines))
	for i, l := range in.lines {
		out[i] = logstore.Line{TS: l.ts.UnixNano(), Ord: ordinalOf(&in, i, every), Message: l.message}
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
