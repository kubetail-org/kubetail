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

package logsync

import (
	"context"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstest"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
)

// at is d past 10:00.
func at(d time.Duration) time.Time { return time.Date(2026, 10, 18, 10, 0, 0, 0, time.UTC).Add(d) }

// posAt is the place of the first line at second n past 10:00.
func posAt(n int) logstore.Pos {
	return logstore.Pos{TS: at(time.Duration(n) * time.Second).UnixNano()}
}

// from is where a reader going newer from second n, included, stands.
func from(n int) logstore.Pos { return logstore.Pos{TS: posAt(n).TS, Ord: -1} }

// upTo is a far bound that takes every line of second n.
func upTo(n int) *logstore.Pos { return &logstore.Pos{TS: posAt(n).TS, Ord: math.MaxInt} }

// web1 is the instance every test reads.
var web1 = Instance{Namespace: "prod", PodName: "web-1", PodUID: "uid-web-1", ContainerName: "app", ContainerID: "id-web-1"}

// web1Log is how the kubelet serves web1.
var web1Log = kubelet.Log{Key: logline.StreamKey{Namespace: "prod", PodName: "web-1", ContainerName: "app"}, Instance: "id-web-1"}

// web1Backend is web-1's log, a line a second from 10:00:00 to 10:00:59.
func web1Backend() *logstest.Backend {
	b := logstest.NewBackend()
	for n := range 60 {
		b.Add(fmt.Sprintf("%s line %d", at(time.Duration(n)*time.Second).Format(logline.KubeletTimeFormat), n))
	}
	b.Refused = func(d logstest.Denial) error { return &kubelet.StatusError{Code: d.Code, Message: d.Message} }
	return b
}

// web1Line is web-1's line at second n.
func web1Line(n int) logstore.Line {
	return logstore.Line{Pos: posAt(n), Message: fmt.Sprintf("line %d", n)}
}

// web1Lines is web-1's lines from second first to second last.
func web1Lines(first, last int) []logstore.Line {
	var out []logstore.Line
	for n := first; n <= last; n++ {
		out = append(out, web1Line(n))
	}
	return out
}

// testFile is an empty log file with web1 filed in it, kept to ret, and the row's id.
func testFile(t *testing.T, ret logstore.Retention) (*logstore.Store, int64) {
	t.Helper()
	files := logstore.NewManager(t.TempDir(), ret)
	t.Cleanup(func() { assert.NoError(t, files.Close()) })
	file, err := files.OpenOrCreate(1)
	require.NoError(t, err)
	ids, err := file.PutStreams(t.Context(), []logstore.Stream{{
		Namespace: web1.Namespace, PodName: web1.PodName, PodUID: web1.PodUID,
		ContainerName: web1.ContainerName, ContainerID: web1.ContainerID, CurrentID: web1.ContainerID,
	}})
	require.NoError(t, err)
	return file, ids[0]
}

// noJanitor is the production retention with no janitor.
var noJanitor = func() logstore.Retention {
	r := logstore.DefaultRetention
	r.Interval = 0
	return r
}()

// servesWeb1 is a Locate that finds web1 where web1Log says.
func servesWeb1(context.Context, Instance) (kubelet.Log, bool, error) { return web1Log, true, nil }

// testRegistry is a registry over a fresh file kept to ret, which finds instances by
// locate, and web1's row. It is closed when the test ends.
func testRegistry(t *testing.T, ret logstore.Retention, locate Locate) (*Registry, int64) {
	t.Helper()
	file, row := testFile(t, ret)
	reg := NewRegistry(file, locate, nil, DefaultTiming)
	t.Cleanup(func() { _ = reg.Close() })
	return reg, row
}

// handleOn is a handle on web1's syncer of reg, whose reads go to b. The test releases
// it when it ends.
func handleOn(t *testing.T, reg *Registry, row int64, b *logstest.Backend) *Handle {
	t.Helper()
	h, err := reg.Syncer(row, web1, Caller{Backend: kubelet.New(b.Get)})
	require.NoError(t, err)
	t.Cleanup(h.Release)
	return h
}

// keepAll is a test of a line that keeps every line.
func keepAll(int64, string) bool { return true }

// saved is row's chunks and lines in reg's file.
func saved(t *testing.T, reg *Registry, row int64) ([]logstore.Chunk, []logstore.Line) {
	t.Helper()
	var chunks []logstore.Chunk
	var lines []logstore.Line
	err := reg.File().Read(t.Context(), func(r logstore.Reader) error {
		var err error
		if chunks, err = r.Chunks(row); err != nil {
			return err
		}
		return r.Lines(row, logstore.Oldest, logstore.Newest, func(l logstore.Line) bool {
			lines = append(lines, l)
			return true
		})
	})
	require.NoError(t, err)
	return chunks, lines
}
