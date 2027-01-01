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

package logsread

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstest"
	"github.com/kubetail-org/kubetail/local-server/internal/tools"
	"github.com/kubetail-org/kubetail/local-server/internal/tools/internal/logsinput"
	"github.com/kubetail-org/kubetail/local-server/internal/tools/internal/logsinput/logsinputtest"
)

// The widest page prints both its tokens whole, and its lines get what the header
// leaves of tools.InlineLimit: the whole result fits it, the page holds fewer lines
// than it asked for, its request line says how many, and next reads on from where it
// ended.
// The page is a realistic worst case: 100 pods named as a Deployment names them,
// a 30-character namespace, 64-hex runtime ids, a page in the middle of the
// window, so prev and next both carry a line per stream, its messages filling
// max_page_bytes.
func TestTheWidestPagePrintsItsTokensWhole(t *testing.T) {
	t.Parallel()
	ns, deployment := strings.Repeat("n", 30), strings.Repeat("d", 30)
	var objects []map[string]any
	var sources, pods []string
	for i := range 100 {
		sum := sha256.Sum256(fmt.Append(nil, i))
		id := hex.EncodeToString(sum[:])
		pod := deployment + "-" + id[:10] + "-" + id[10:15]
		o := logsinputtest.PodOf(pod, "", nil, logsinputtest.Container{Name: "app"})
		o["metadata"].(map[string]any)["namespace"] = ns
		o["status"].(map[string]any)["containerStatuses"].([]any)[0].(map[string]any)["containerID"] = "containerd://" + id
		objects, pods = append(objects, o), append(pods, pod)
		sources = append(sources, fmt.Sprintf(`{"namespace":%q,"resource":"pods/%s"}`, ns, pod))
	}
	l := logsinputtest.LogsOf(t, objects...)
	msg := strings.Repeat("x", logsinput.SampleBudget/100-1)
	for i, pod := range pods {
		for s := range 3 {
			l.Server.Add(ns+"/"+pod+"/app", logstest.Stamped(time.Duration(s)*time.Second+time.Duration(i)*time.Millisecond, msg))
		}
	}
	text, _ := readOf(t, l, `{"sources":[`+strings.Join(sources, ",")+`],"page_size":100,"page_from":"first"}`)
	_, next, _ := pageOf(t, text)

	text, read := readOf(t, l, `{"cursor":"`+next+`","page_size":100}`)

	prev, next, _ := pageOf(t, text)
	require.NotEmpty(t, prev)
	require.NotEmpty(t, next)
	header, _, _ := strings.Cut(text, "\n2026-")
	n := len(read.Lines)
	require.NotZero(t, n)
	assert.Less(t, n, 100, "header %d bytes", len(header))
	assert.LessOrEqual(t, len(text), tools.InlineLimit)
	assert.Contains(t, header, fmt.Sprintf(" page_size=%d ", n))
	// Each second holds a line per pod, a millisecond apart: the next page starts at
	// the line after this one's last.
	_, after := readOf(t, l, `{"cursor":"`+next+`","page_size":100}`)
	require.NotEmpty(t, after.Lines)
	nth := func(at time.Time) int { return at.Second()*100 + at.Nanosecond()/int(time.Millisecond) }
	assert.Equal(t, nth(read.Lines[n-1].Timestamp)+1, nth(after.Lines[0].Timestamp))
}

// A page over the limit is read again with fewer lines: every line is counted as it
// prints, its timestamp and stream as well as its message. The limit sits half a line
// under the whole page, so a token a few bytes longer or shorter changes nothing.
func TestAPageOverTheLimitIsReadAgainWithFewerLines(t *testing.T) {
	t.Parallel()
	msg := strings.Repeat("x", 2000)
	l := webappLogs(t, msg, msg, msg, msg)
	whole, read := readOf(t, l, webapp+`}`)
	require.Len(t, read.Lines, 4)
	tool := New(l.Service, l.Logs)
	tool.now = func() time.Time { return clock }
	tool.readTimeout = time.Hour
	tool.inlineLimit = len(whole) - 1000

	text, isError, shown := tool.RunShown(t.Context(), tools.Runtime{ClusterID: "7"}, json.RawMessage(webapp+`}`))

	require.False(t, isError, text)
	n := len(shown.LogsRead.Lines)
	assert.Less(t, n, 4)
	assert.NotZero(t, n)
	assert.LessOrEqual(t, len(text), tool.inlineLimit)
	assert.Contains(t, text, fmt.Sprintf(" page_size=%d ", n))
	prev, _, _ := pageOf(t, text)
	assert.NotEmpty(t, prev, "the lines left out are the next page's")
}

// A page read toward older lines keeps its newest when it is read again, so the lines
// that fit are counted from there: one long old line costs the page that line, not
// every line after it.
func TestAPageReadOlderKeepsTheNewestLinesThatFit(t *testing.T) {
	t.Parallel()
	l := webappLogs(t, strings.Repeat("x", 2000), "one", "two", "three")
	whole, read := readOf(t, l, webapp+`}`)
	require.Len(t, read.Lines, 4)
	tool := New(l.Service, l.Logs)
	tool.now = func() time.Time { return clock }
	tool.readTimeout = time.Hour
	tool.inlineLimit = len(whole) - 100

	text, isError, shown := tool.RunShown(t.Context(), tools.Runtime{ClusterID: "7"}, json.RawMessage(webapp+`}`))

	require.False(t, isError, text)
	assert.Equal(t, []string{"one", "two", "three"}, messagesOf(text))
	assert.Len(t, shown.LogsRead.Lines, 3)
	assert.LessOrEqual(t, len(text), tool.inlineLimit)
}

// A sample counts every record that prints within room, each with the newline before
// it, and one fewer a byte short of that.
func TestASampleCountsTheRecordsThatFit(t *testing.T) {
	t.Parallel()
	s := sampleOf(logs.FetchResponse{Records: []logline.Record{
		{Timestamp: clock, Message: "one", Stream: logline.StreamKey{Namespace: "prod", PodName: "web-1", ContainerName: "app"}},
		{Timestamp: clock.Add(time.Second), Message: "two", Stream: logline.StreamKey{Namespace: "prod", PodName: "web-1", ContainerName: "app"}},
	}})
	room := len(s.output(""))

	assert.Equal(t, 2, s.fitting(s.records, logline.Newer, room))
	assert.Equal(t, 1, s.fitting(s.records, logline.Newer, room-1))
}

// A page whose header leaves no room for one line is refused, never cut: a cut token
// reads on from nowhere.
func TestAPageWithNoRoomForALineIsRefused(t *testing.T) {
	t.Parallel()
	l := webappLogs(t, "one", "two")
	tool := New(l.Service, l.Logs)
	tool.now = func() time.Time { return clock }
	tool.readTimeout = time.Hour
	tool.inlineLimit = 100

	text, isError, shown := tool.RunShown(t.Context(), tools.Runtime{ClusterID: "7"}, json.RawMessage(webapp+`}`))

	assert.True(t, isError)
	assert.Nil(t, shown)
	assert.JSONEq(t, `{"error":"too-large","message":"`+tooLarge+`"}`, text)
}
