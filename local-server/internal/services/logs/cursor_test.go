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
	"bytes"
	"compress/flate"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// A first page's cursor holds the scope and the window, the page's clock, and reads
// from PageFrom's end.
func TestAFirstPagesCursorReadsFromItsEnd(t *testing.T) {
	t.Parallel()
	w := Window{Since: timeAt(3 * time.Second), Until: timeAt(5 * time.Second)}

	c, err := firstCursor(FetchRequest{Scope: web1Scope, Window: w, PageFrom: PageFromFirst}, at(time.Minute))
	require.NoError(t, err)
	assert.Equal(t, web1Scope, c.scope)
	assert.Equal(t, resolvedWindow{Window: w, resolvedAt: at(time.Minute)}, c.window)
	assert.Equal(t, logline.Newer, c.dir)
	assert.False(t, c.fromLast)
	assert.Equal(t, c.window.start(), c.start)
	assert.Empty(t, c.positions)

	c, err = firstCursor(FetchRequest{Scope: web1Scope, Window: w, PageFrom: PageFromLast}, at(time.Minute))
	require.NoError(t, err)
	assert.Equal(t, logline.Older, c.dir)
	assert.True(t, c.fromLast)
	assert.Equal(t, c.window.end(), c.start)
}

// A first page's window is checked before it runs (G1).
func TestAFirstPagesWindowIsChecked(t *testing.T) {
	t.Parallel()
	_, err := firstCursor(FetchRequest{Since: timeAt(time.Second), Until: timeAt(0), PageFrom: PageFromFirst}, at(time.Minute))
	r, ok := refusal.As(err)
	require.True(t, ok)
	assert.Equal(t, refusal.CodeInvalidRange, r.Code)
}

// A window whose end has passed, with no counted After, is not live (G5).
func TestAWindowWhoseEndHasPassedIsNotLive(t *testing.T) {
	t.Parallel()
	c := pageCursor{window: resolvedWindow{Window: Window{Until: timeAt(time.Second)}}}

	assert.False(t, c.live(at(time.Second), 0))
	assert.False(t, c.live(at(time.Minute), 0))

	// A span of After ends the window that much later, and past an open Until it is
	// measured from the first page's clock.
	spanned := pageCursor{window: resolvedWindow{Window: Window{Until: timeAt(time.Second), After: Padding{Span: 10 * time.Second}}}}
	assert.False(t, spanned.live(at(11*time.Second), 0))
	assert.False(t, spanned.live(at(time.Minute), 0))
	fromClock := pageCursor{window: resolvedWindow{Window: Window{After: Padding{Span: time.Second}}, resolvedAt: at(10 * time.Second)}}
	assert.False(t, fromClock.live(at(11*time.Second), 0))
}

var updateCursors = flag.Bool("update-cursors", false, "add the fixtures testdata/cursors.json lacks")

// cursorsFile holds the golden page cursors, each by its fixture's name.
const cursorsFile = "testdata/cursors.json"

// oldEngineCursor is a first page's cursor as the engine on main wrote it.
const oldEngineCursor = "dJAxa8UwDIT_y80K2Bk6aCv9C51aOjiJUkxdO8hK3hD830vyWvpoeaBBd8eJD-3YwJ5QwTtqWXWUCn7dkcOn1CWMAsaiZQLhI-bpUKc4cjAuMnQehLFkCzGLVnBeUyKElJ5uzDmkKoRFZYtl_THaG2GOyW567yoLGGiEywkV8wnRu_6hc75z_bN37I55AWHNFtP_2H_Hg8xFBbw3QphN9Lqq1JI2mR7tT9X_Xq4W1A6C64fsHkNrhAw2XYUwgB0hgF37GgA"

// goldenCursor is one fixture: its name in testdata/cursors.json, and the cursor its
// entry spells.
type goldenCursor struct {
	name string
	want pageCursor
}

// goldenCursors are the fixtures of testdata/cursors.json. A later step that adds a
// field adds fixtures; it changes one only where a new check refuses it.
func goldenCursors() []goldenCursor {
	first := pageCursor{
		scope:  webScope,
		window: resolvedWindow{Window: Window{Since: timeAt(0), Until: timeAt(time.Minute)}, resolvedAt: at(time.Hour)},
		dir:    logline.Newer,
	}
	first.start = first.window.start()
	last := first
	last.dir, last.start = logline.Older, first.window.end()
	with := func(c pageCursor, positions ...position) pageCursor {
		c.positions = map[instanceKey]position{}
		for _, p := range positions {
			c.positions[instanceKey{ContainerKey: p.ContainerKey, ContainerID: p.ContainerID}] = p
		}
		return c
	}
	seen := func(st stream, s int) position {
		p := positionAt(st, s)
		p.sum, p.hasSum = 0, false
		return p
	}
	owing := positionAt(web2Stream, 12)
	owing.hole = &logline.Gap{After: at(3 * time.Second), Before: at(12 * time.Second)}

	padded := first
	padded.window.Before = Padding{Span: 30 * time.Second}
	padded.window.After = Padding{Lines: 10}
	padded.start = logline.Bound{At: logline.MomentAt(at(-30 * time.Second)), Inclusive: true}
	padded.padLeft = 4

	var many []position
	for i := range 120 {
		pod := fmt.Sprintf("many-%d", i)
		st := stream{
			key: logline.StreamKey{Namespace: "prod", PodName: pod, ContainerName: "app"},
			gen: generation{uid: "uid-" + pod, instance: containerID("uid-"+pod, "app", 0)},
		}
		many = append(many, positionAt(st, i%60))
	}

	poll := first
	poll.window.Until, poll.follow = nil, true

	denied := exclusionOf(web2Stream)
	denied.Reason = refusal.CodeDenied
	excluding := with(first, positionAt(web2Stream, 3))
	excluding.excluded = []Exclusion{exclusionOf(webStream), denied}

	scoped := first
	scoped.scope = Scope{
		Sources: []ScopeSource{{Namespace: "prod", Kind: SourcePod, Name: "web-1", AllContainers: true, Previous: true, UID: "uid-web-1"}},
		Filters: []ScopeFilter{{Field: FilterNode, Values: []string{"node-1", "node-2"}}},
		Grep:    "error|warn",
	}

	return []goldenCursor{
		{name: "a first page from the first line", want: first},
		{name: "a first page from the last line", want: last},
		{name: "a continuation going newer", want: with(first, positionAt(webStream, 5), positionAt(web2Stream, 3))},
		{name: "a continuation going older", want: func() pageCursor {
			c := with(last, positionAt(webStream, 5), positionAt(web2Stream, 3))
			c.moves = 1
			return c
		}()},
		{name: "with a counted padding", want: padded},
		{name: "with Seen", want: with(first, seen(webStream, 5), seen(web2Stream, 3))},
		{name: "with a hole owed", want: with(first, positionAt(webStream, 5), owing)},
		{name: "with more than 100 entries", want: with(first, many...)},
		{name: "a poll of a live window", want: poll},
		{name: "with every part of a scope", want: scoped},
		{name: "a continuation going older from a cut", want: func() pageCursor {
			// A cut at 10:00:05 of an instance ranked between the two: web-1 still reads
			// its lines there, and web-2 none.
			after := position{Cursor: web2Stream.instanceCursor().At(logstore.Pos{TS: at(5 * time.Second).UnixNano(), Ord: 0}), atCut: true}
			before := position{Cursor: webStream.instanceCursor().At(logstore.Pos{TS: at(5 * time.Second).UnixNano(), Ord: math.MaxInt}), atCut: true}
			return with(last, before, after)
		}()},
		{name: "with exclusions", want: excluding},
		{name: "with a counted padding passed", want: func() pageCursor {
			c := with(first, positionAt(webStream, 5))
			c.window.Before, c.window.After = Padding{Lines: 3}, Padding{Lines: 2}
			c.start = logline.Bound{At: logline.MomentAt(*c.window.Since), Inclusive: true}
			// An After still filling, behind a first page from the end, has no edge yet.
			c.fromLast = true
			c.padLeft, c.padPassed = 1, 3
			return c
		}()},
		{name: "with a counted padding's edge", want: func() pageCursor {
			c := with(first, positionAt(webStream, 5))
			c.window.Before, c.window.After = Padding{Lines: 3}, Padding{Lines: 2}
			c.window.Since = timeAt(4 * time.Second)
			c.start = logline.Bound{At: logline.MomentAt(*c.window.Since), Inclusive: true}
			c.padLeft = 2
			c.padEdge = &paddingEdge{line: new(web2Stream.instanceCursor().At(passedAt(3).Pos))}
			return c
		}()},
		{name: "with the edge of a counted padding that holds no line", want: func() pageCursor {
			c := with(last, positionAt(webStream, 5))
			c.window.After = Padding{Lines: 2}
			c.fromLast = true
			c.start = logline.Bound{At: logline.MomentAt(*c.window.Until), Inclusive: true}
			c.padEdge = &paddingEdge{after: true}
			return c
		}()},
	}
}

// namedCursor is one entry of testdata/cursors.json: a cursor's JSON, and the string
// a page handed out for it.
type namedCursor struct {
	Name   string          `json:"name"`
	JSON   json.RawMessage `json:"json"`
	Cursor string          `json:"cursor"`
}

// Every golden string decodes to its cursor, which is written as its golden JSON
// (G34). The strings are pinned to be read, not written again: a Go release may
// deflate one JSON to other bytes. -update-cursors adds the entries the file lacks
// and changes none: a cursor handed out stays readable.
func TestEveryGoldenCursorDecodesAndEncodesAgain(t *testing.T) {
	t.Parallel()
	fixtures := goldenCursors()
	data, err := os.ReadFile(cursorsFile)
	require.NoError(t, err)
	var golden []namedCursor
	require.NoError(t, json.Unmarshal(data, &golden))
	if *updateCursors {
		for _, f := range fixtures {
			if !slices.ContainsFunc(golden, func(g namedCursor) bool { return g.Name == f.name }) {
				golden = append(golden, namedCursor{Name: f.name, JSON: f.want.json(), Cursor: f.want.encode()})
			}
		}
		data, err := json.MarshalIndent(golden, "", "  ")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(cursorsFile, append(data, '\n'), 0o644))
	}
	require.Len(t, golden, len(fixtures))

	for i, f := range fixtures {
		t.Run(f.name, func(t *testing.T) {
			t.Parallel()
			g := golden[i]
			require.Equal(t, f.name, g.Name)
			c, err := decodeCursor(g.Cursor)
			require.NoError(t, err)
			assert.Equal(t, f.want, c)

			var want bytes.Buffer
			require.NoError(t, json.Compact(&want, g.JSON))
			assert.Equal(t, want.String(), string(f.want.json()))
			assert.Equal(t, want.String(), inflated(t, f.want.encode()))
		})
	}
}

// A cursor the engine on main wrote is cursor-invalid (G34).
func TestACursorOfTheOldEngineIsRefused(t *testing.T) {
	t.Parallel()
	_, err := decodeCursor(oldEngineCursor)
	r, ok := refusal.As(err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, refusal.CodeCursorInvalid, r.Code)
}

// A cursor of another schemaVersion is refused as that, whatever else it holds.
func TestACursorOfAnotherVersionIsRefused(t *testing.T) {
	t.Parallel()
	_, err := decodeCursor(deflated(t, `{"schemaVersion":2,"lines":[]}`))
	assert.Equal(t, errCursorVersion, err)
}

// One window named in two time zones encodes to one string.
func TestOneWindowInTwoTimeZonesEncodesToOneString(t *testing.T) {
	t.Parallel()
	since, until := at(0), at(time.Minute)
	east, west := time.FixedZone("east", 9*3600), time.FixedZone("west", -5*3600)
	c := func(zone *time.Location) pageCursor {
		return pageCursor{
			window: resolvedWindow{Window: Window{Since: new(since.In(zone)), Until: new(until.In(zone))}, resolvedAt: at(time.Hour).In(zone)},
			dir:    logline.Newer,
		}
	}

	assert.Equal(t, c(east).encode(), c(west).encode())
}

// deflated is raw as a page cursor carries it: deflated, base64url with no padding.
func deflated(t *testing.T, raw string) string {
	t.Helper()
	var b bytes.Buffer
	w, err := flate.NewWriter(&b, flate.BestCompression)
	require.NoError(t, err)
	_, err = w.Write([]byte(raw))
	require.NoError(t, err)
	require.NoError(t, w.Close())
	return base64.RawURLEncoding.EncodeToString(b.Bytes())
}

// inflated is the JSON the page cursor s carries.
func inflated(t *testing.T, s string) string {
	t.Helper()
	b, err := base64.RawURLEncoding.DecodeString(s)
	require.NoError(t, err)
	raw, err := io.ReadAll(flate.NewReader(bytes.NewReader(b)))
	require.NoError(t, err)
	return string(raw)
}

// A string no page writes is cursor-invalid (G34).
func TestACursorNoPageWroteIsRefused(t *testing.T) {
	t.Parallel()
	good := pageCursor{window: resolvedWindow{resolvedAt: at(time.Hour)}, dir: logline.Newer}.encode()
	goodBytes, err := base64.RawURLEncoding.DecodeString(good)
	require.NoError(t, err)
	const (
		window  = `"window":{"before":{},"after":{},"resolvedAt":"2026-10-08T11:00:00Z"}`
		head    = `{"schemaVersion":1,"direction":"newer",` + window
		since   = `{"schemaVersion":1,"direction":"newer","window":{"since":"2026-10-08T10:00:00Z","before":{},"after":{},"resolvedAt":"2026-10-08T11:00:00Z"}`
		counted = `{"schemaVersion":1,"direction":"newer","window":{"since":"2026-10-08T10:00:00Z","before":{"lines":3},"after":{},"resolvedAt":"2026-10-08T11:00:00Z"},"start":{"at":"2026-10-08T10:00:00Z","inclusive":true}`
		// fromEnd is counted's window read from its end: its Before lies ahead of the
		// first page, which finds no edge of it.
		fromEnd = `{"schemaVersion":1,"direction":"newer","fromLast":true,"window":{"since":"2026-10-08T10:00:00Z","before":{"lines":3},"after":{},"resolvedAt":"2026-10-08T11:00:00Z"},"start":{"at":"2026-10-08T10:00:00Z","inclusive":true}`
		// both counts a padding on each side and is read from its first line; after
		// counts its After and is read from its end.
		both      = `{"schemaVersion":1,"direction":"newer","window":{"since":"2026-10-08T10:00:03Z","before":{"lines":1},"after":{"lines":2},"resolvedAt":"2026-10-08T11:00:00Z"},"start":{"at":"2026-10-08T10:00:03Z","inclusive":true}`
		after     = `{"schemaVersion":1,"direction":"older","fromLast":true,"window":{"until":"2026-10-08T10:01:00Z","before":{},"after":{"lines":2},"resolvedAt":"2026-10-08T11:00:00Z"},"start":{"at":"2026-10-08T10:01:00Z","inclusive":true}`
		until     = `{"schemaVersion":1,"direction":"older","window":{"until":"2026-10-08T10:01:00Z","before":{},"after":{},"resolvedAt":"2026-10-08T11:00:00Z"}`
		names     = `"namespace":"prod","pod":"web-1","container":"app","containerID":"containerd://a"`
		line      = names + `,"time":"2026-10-08T10:00:05Z","ordinal":0`
		exclusion = `"ns":"prod","pod":"web-1","c":"app","id":"containerd://a","reason":"read-failed"`
	)
	for _, tc := range []struct {
		name, cursor string
	}{
		{"not base64url", "not a cursor!"},
		{"not deflated", base64.RawURLEncoding.EncodeToString([]byte(`{"schemaVersion":1}`))},
		{"cut short", good[:len(good)/2]},
		{"bytes past the deflated stream", base64.RawURLEncoding.EncodeToString(append(goodBytes, 0))},
		{"too long", strings.Repeat("A", maxCursorBytes+1)},
		{"too long inflated", deflated(t, head+`,"scope":{"grep":"`+strings.Repeat("a", maxCursorBytes)+`"}}`)},
		{"not JSON", deflated(t, `{"schemaVersion":1,`)},
		{"no version", deflated(t, `{"direction":"newer",`+window+`}`)},
		{"a field no page writes", deflated(t, head+`,"x":1}`)},
		{"a second value", deflated(t, head+`} {}`)},
		{"no direction", deflated(t, `{"schemaVersion":1,`+window+`}`)},
		{"no clock", deflated(t, `{"schemaVersion":1,"direction":"newer","window":{"before":{},"after":{}}}`)},
		{"a clock past year 9999 in UTC", deflated(t, `{"schemaVersion":1,"direction":"newer","window":{"before":{},"after":{},"resolvedAt":"9999-12-31T23:59:59-01:00"}}`)},
		{"crossed bounds", deflated(t, `{"schemaVersion":1,"direction":"newer","window":{"since":"2026-10-08T10:01:00Z","until":"2026-10-08T10:00:00Z","before":{},"after":{},"resolvedAt":"2026-10-08T11:00:00Z"}}`)},
		{"a bound no line can have", deflated(t, `{"schemaVersion":1,"direction":"newer","window":{"since":"1500-01-01T00:00:00Z","before":{},"after":{},"resolvedAt":"2026-10-08T11:00:00Z"}}`)},
		{"padding owed past its limit", deflated(t, head+`,"paddingLeft":501}`)},
		{"padding passed past its limit", deflated(t, head+`,"paddingPassed":501}`)},
		{"padding owed past its window's count", deflated(t, `{"schemaVersion":1,"direction":"newer","window":{"until":"2026-10-08T10:01:00Z","before":{},"after":{"lines":1},"resolvedAt":"2026-10-08T11:00:00Z"},"paddingLeft":2}`)},
		{"padding owed on a side with no count", deflated(t, fromEnd+`,"paddingLeft":1}`)},
		{"padding passed past its window's count", deflated(t, fromEnd+`,"paddingPassed":4}`)},
		{"padding passed on a side with no count", deflated(t, head+`,"paddingPassed":1}`)},
		{"padding passed on a side whose edge it holds", deflated(t, counted+`,"paddingPassed":1,"paddingEdge":{}}`)},
		{"a padding's edge on a side with no count", deflated(t, counted+`,"paddingEdge":{"after":true}}`)},
		{"no edge of the counted before its first page read", deflated(t, counted+`}`)},
		{"no edge, and a line moved between the counters", deflated(t, both+`,"paddingLeft":1,"paddingPassed":1}`)},
		{"an edge of a padding its first page read ahead", deflated(t, fromEnd+`,"paddingEdge":{}}`)},
		{"an after's edge past the clock", deflated(t, after+`,"paddingEdge":{"after":true,"line":{`+names+`,"time":"2026-10-08T11:00:01Z","ordinal":0}}}`)},
		{"an after's edge past an until in the future", deflated(t, strings.Replace(after, "11:00:00Z", "10:00:30Z", 1)+`,"paddingEdge":{"after":true,"line":{`+names+`,"time":"2026-10-08T10:01:01Z","ordinal":0}}}`)},
		{"a padding's edge in the range", deflated(t, counted+`,"paddingEdge":{"line":{`+line+`}}}`)},
		{"a padding's edge that is no line", deflated(t, counted+`,"paddingEdge":{"line":{`+names+`,"time":"2026-10-08T09:59:59Z","ordinal":0,"atCut":true}}}`)},
		{"a padding's edge with no ordinal", deflated(t, counted+`,"paddingEdge":{"line":{`+names+`,"time":"2026-10-08T09:59:59Z"}}}`)},
		{"a padding's edge with no instance", deflated(t, counted+`,"paddingEdge":{"line":{"namespace":"prod","pod":"web-1","container":"app","containerID":"","time":"2026-10-08T09:59:59Z","ordinal":0}}}`)},
		{"a negative count of moves", deflated(t, head+`,"moves":-1}`)},
		{"a start no line can have", deflated(t, head+`,"start":{"at":"1500-01-01T00:00:00Z"}}`)},
		{"a start with an open since", deflated(t, head+`,"start":{"at":"2026-10-08T10:00:00Z","inclusive":true}}`)},
		{"no start with a since", deflated(t, since+`}`)},
		{"a start before its since", deflated(t, since+`,"start":{"at":"2026-10-08T09:59:00Z","inclusive":true}}`)},
		{"a start past its since", deflated(t, since+`,"start":{"at":"2026-10-08T10:00:01Z","inclusive":true}}`)},
		{"a start that leaves out its since", deflated(t, since+`,"start":{"at":"2026-10-08T10:00:00Z"}}`)},
		{"no start with an until, going older", deflated(t, until+`}`)},
		{"a start before its until, going older", deflated(t, until+`,"start":{"at":"2026-10-08T10:00:00Z","inclusive":true}}`)},
		{"a start with an open until, going older", deflated(t, `{"schemaVersion":1,"direction":"older",`+window+`,"start":{"at":"2026-10-08T10:01:00Z","inclusive":true}}`)},
		{"a start that leaves out its until, going older", deflated(t, until+`,"start":{"at":"2026-10-08T10:01:00Z"}}`)},
		{"a position before its since", deflated(t, `{"schemaVersion":1,"direction":"newer","window":{"since":"2026-10-08T10:00:05Z","until":"2026-10-08T10:01:00Z","before":{},"after":{},"resolvedAt":"2026-10-08T11:00:00Z"},"start":{"at":"2026-10-08T10:00:05Z","inclusive":true},"positions":[{`+names+`,"time":"2026-10-08T10:00:01Z","ordinal":0}]}`)},
		{"a position past its until", deflated(t, `{"schemaVersion":1,"direction":"newer","window":{"since":"2026-10-08T10:00:05Z","until":"2026-10-08T10:01:00Z","before":{},"after":{},"resolvedAt":"2026-10-08T11:00:00Z"},"start":{"at":"2026-10-08T10:00:05Z","inclusive":true},"positions":[{`+names+`,"time":"2026-10-08T10:01:01Z","ordinal":0}]}`)},
		{"a since past the clock with an open until and after", deflated(t, `{"schemaVersion":1,"direction":"newer","window":{"since":"2026-10-08T10:00:12Z","before":{},"after":{"lines":1},"resolvedAt":"2026-10-08T10:00:10Z"},"start":{"at":"2026-10-08T10:00:12Z","inclusive":true}}`)},
		{"a start inside its span before", deflated(t, `{"schemaVersion":1,"direction":"newer","window":{"since":"2026-10-08T10:00:00Z","before":{"span":30000000000},"after":{},"resolvedAt":"2026-10-08T11:00:00Z"},"start":{"at":"2026-10-08T10:00:00Z","inclusive":true}}`)},
		{"a start an open until's span leaves out, going older", deflated(t, `{"schemaVersion":1,"direction":"older","window":{"before":{},"after":{"span":60000000000},"resolvedAt":"2026-10-08T10:00:10Z"},"start":{"at":"2026-10-08T10:01:00Z","inclusive":true}}`)},
		{"an open start behind a counted before", deflated(t, `{"schemaVersion":1,"direction":"newer","window":{"since":"2026-10-08T10:00:00Z","before":{"lines":3},"after":{},"resolvedAt":"2026-10-08T11:00:00Z"}}`)},
		{"an open start behind a counted after, going older", deflated(t, `{"schemaVersion":1,"direction":"older","window":{"until":"2026-10-08T10:01:00Z","before":{},"after":{"lines":2},"resolvedAt":"2026-10-08T11:00:00Z"}}`)},
		{"an open start with no count behind", deflated(t, `{"schemaVersion":1,"direction":"newer","window":{"since":"2026-10-08T10:00:00Z","before":{"span":1000000000},"after":{"lines":2},"resolvedAt":"2026-10-08T11:00:00Z"}}`)},
		{"a position before its span before", deflated(t, `{"schemaVersion":1,"direction":"newer","window":{"since":"2026-10-08T10:00:05Z","before":{"span":1000000000},"after":{},"resolvedAt":"2026-10-08T11:00:00Z"},"start":{"at":"2026-10-08T10:00:04Z","inclusive":true},"positions":[{`+names+`,"time":"2026-10-08T10:00:01Z","ordinal":0}]}`)},
		{"a position past its span after", deflated(t, `{"schemaVersion":1,"direction":"newer","window":{"until":"2026-10-08T10:01:00Z","before":{},"after":{"span":1000000000},"resolvedAt":"2026-10-08T11:00:00Z"},"positions":[{`+names+`,"time":"2026-10-08T10:01:02Z","ordinal":0}]}`)},
		{"a count of moves at its bound", deflated(t, head+`,"moves":`+strconv.Itoa(maxMoves)+`}`)},
		{"a scope that escapes past its bound", deflated(t, head+`,"scope":{"sources":[{"namespace":"prod","kind":"pod","name":"web-1","containers":["app","`+strings.Repeat("\u2028", 50_000)+`"]}]}}`)},
		{"a position that is no line", deflated(t, head+`,"positions":[{"time":"2026-10-08T10:00:05Z","ordinal":0}]}`)},
		{"a position with no ordinal", deflated(t, head+`,"positions":[{`+names+`,"time":"2026-10-08T10:00:05Z"}]}`)},
		{"a position with a null ordinal", deflated(t, head+`,"positions":[{`+names+`,"time":"2026-10-08T10:00:05Z","ordinal":null}]}`)},
		{"a position before the file's first moment", deflated(t, head+`,"positions":[{`+names+`,"time":"1500-01-01T00:00:00Z","ordinal":0}]}`)},
		{"a position past the file's last moment", deflated(t, head+`,"positions":[{`+names+`,"time":"2500-01-01T00:00:00Z","ordinal":0}]}`)},
		{"a hole past the file's last moment", deflated(t, head+`,"positions":[{`+line+`,"hole":{"after":"2026-10-08T10:00:01Z","before":"2500-01-01T00:00:00Z"}}]}`)},
		{"one instance twice", deflated(t, head+`,"positions":[{`+line+`},{`+line+`}]}`)},
		{"a cut with a sum", deflated(t, until+`,"start":{"at":"2026-10-08T10:01:00Z","inclusive":true},"positions":[{`+line+`,"sum":5,"atCut":true}]}`)},
		{"a position at the ordinal bound", deflated(t, until+`,"start":{"at":"2026-10-08T10:01:00Z","inclusive":true},"positions":[{`+names+`,"time":"2026-10-08T10:00:05Z","ordinal":`+strconv.Itoa(math.MaxInt)+`}]}`)},
		{"a cut between two lines of its timestamp", deflated(t, until+`,"start":{"at":"2026-10-08T10:01:00Z","inclusive":true},"positions":[{`+names+`,"time":"2026-10-08T10:00:05Z","ordinal":1,"atCut":true}]}`)},
		{"a cut that is no instance's", deflated(t, until+`,"start":{"at":"2026-10-08T10:01:00Z","inclusive":true},"positions":[{"time":"2026-10-08T10:00:05Z","ordinal":`+strconv.Itoa(math.MaxInt)+`,"atCut":true}]}`)},
		{"a hole in reverse", deflated(t, head+`,"positions":[{`+line+`,"hole":{"after":"2026-10-08T10:00:05Z","before":"2026-10-08T10:00:01Z"}}]}`)},
		{"an exclusion no page writes", deflated(t, head+`,"excluded":[{"ns":"prod","pod":"web-1","c":"app","id":"containerd://a","reason":"too-loud"}]}`)},
		{"an exclusion with a field no page writes", deflated(t, head+`,"excluded":[{`+exclusion+`,"x":1}]}`)},
		{"an exclusion stamped with its version", deflated(t, head+`,"excluded":[{"schemaVersion":1,`+exclusion+`}]}`)},
		{"one instance excluded twice", deflated(t, head+`,"excluded":[{`+exclusion+`},{`+exclusion+`}]}`)},
		{"an exclusion with a message", deflated(t, head+`,"excluded":[{"ns":"prod","pod":"web-1","c":"app","id":"containerd://a","reason":"denied","message":""}]}`)},
		{"an exclusion with no reason", deflated(t, head+`,"excluded":[{"ns":"prod","pod":"web-1","c":"app","id":"containerd://a"}]}`)},
		{"an exclusion with a null reason", deflated(t, head+`,"excluded":[{"ns":"prod","pod":"web-1","c":"app","id":"containerd://a","reason":null}]}`)},
		{"an exclusion with a null name", deflated(t, head+`,"excluded":[{"ns":null,"pod":"web-1","c":"app","id":"containerd://a","reason":"denied"}]}`)},
		{"an exclusion's keys out of order", deflated(t, head+`,"excluded":[{"pod":"web-1","ns":"prod","c":"app","id":"containerd://a","reason":"denied"}]}`)},
		{"excluded as an object", deflated(t, head+`,"excluded":{}}`)},
		{"an exclusion that is not an object", deflated(t, head+`,"excluded":[1]}`)},
		{"a null list of exclusions", deflated(t, head+`,"excluded":null}`)},
		{"a second list of exclusions", deflated(t, head+`,"excluded":[{`+exclusion+`}],"excluded":[]}`)},
		{"a second list after an empty one", deflated(t, head+`,"excluded":[],"excluded":[{`+exclusion+`}]}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := decodeCursor(tc.cursor)
			assert.Equal(t, errBadCursor, err)
		})
	}
}

// A cursor a page could write decodes: a position at ordinal 0, the edge a reader cut
// before its first line reads back from, a start that padding moves outward, and the
// positions of a counted padding.
func TestACursorAPageCouldWriteDecodes(t *testing.T) {
	t.Parallel()
	const (
		names = `"namespace":"prod","pod":"web-1","container":"app","containerID":"containerd://a"`
		line  = names + `,"time":"2026-10-08T10:00:05Z","ordinal":0`
	)
	for _, tc := range []struct {
		name, json string
	}{
		{"a position at ordinal 0", `{"schemaVersion":1,"direction":"newer","window":{"before":{},"after":{},"resolvedAt":"2026-10-08T11:00:00Z"},"positions":[{` + line + `}]}`},
		{"a cut's edge going newer", `{"schemaVersion":1,"direction":"newer","window":{"before":{},"after":{},"resolvedAt":"2026-10-08T11:00:00Z"},"positions":[{` + line + `,"atCut":true}]}`},
		{"a start an open until's padding widens, going older", `{"schemaVersion":1,"direction":"older","window":{"before":{},"after":{"span":60000000000},"resolvedAt":"2026-10-08T10:00:10Z"},"start":{"at":"2026-10-08T10:01:10Z","inclusive":true}}`},
		{"a position before a since moved to the clock, in its padding", `{"schemaVersion":1,"direction":"newer","window":{"since":"2026-10-08T10:00:10Z","before":{"span":1000000000},"after":{"lines":1},"resolvedAt":"2026-10-08T10:00:10Z"},"start":{"at":"2026-10-08T10:00:09Z","inclusive":true},"positions":[{"namespace":"prod","pod":"web-1","container":"app","containerID":"containerd://a","time":"2026-10-08T10:00:09Z","ordinal":0}]}`},
		{"a position in the span padding", `{"schemaVersion":1,"direction":"newer","window":{"since":"2026-10-08T10:00:05Z","before":{"span":5000000000},"after":{},"resolvedAt":"2026-10-08T11:00:00Z"},"start":{"at":"2026-10-08T10:00:00Z","inclusive":true},"positions":[{` + line + `}]}`},
		{"padding owed and passed of an after still filling", `{"schemaVersion":1,"direction":"newer","fromLast":true,"window":{"since":"2026-10-08T10:00:00Z","until":"2026-10-08T10:01:00Z","before":{"lines":3},"after":{"lines":2},"resolvedAt":"2026-10-08T11:00:00Z"},"start":{"at":"2026-10-08T10:00:00Z","inclusive":true},"paddingLeft":1,"paddingPassed":3}`},
		{"the edge of the before its first page read, and the after owed", `{"schemaVersion":1,"direction":"newer","window":{"since":"2026-10-08T10:00:03Z","before":{"lines":1},"after":{"lines":2},"resolvedAt":"2026-10-08T11:00:00Z"},"start":{"at":"2026-10-08T10:00:03Z","inclusive":true},"paddingLeft":2,"paddingEdge":{}}`},
		{"an after's edge at the clock", `{"schemaVersion":1,"direction":"older","fromLast":true,"window":{"until":"2026-10-08T10:01:00Z","before":{},"after":{"lines":2},"resolvedAt":"2026-10-08T11:00:00Z"},"start":{"at":"2026-10-08T10:01:00Z","inclusive":true},"paddingEdge":{"after":true,"line":{` + names + `,"time":"2026-10-08T11:00:00Z","ordinal":0}}}`},
		{"an after's edge at the clock past an open until", `{"schemaVersion":1,"direction":"older","fromLast":true,"window":{"before":{},"after":{"lines":2},"resolvedAt":"2026-10-08T11:00:00Z"},"start":{"at":"2026-10-08T11:00:00Z"},"paddingEdge":{"after":true,"line":{` + names + `,"time":"2026-10-08T11:00:00Z","ordinal":0}}}`},
		{"a position far into a counted after", `{"schemaVersion":1,"direction":"newer","window":{"until":"2026-10-08T10:01:00Z","before":{},"after":{"lines":2},"resolvedAt":"2026-10-08T11:00:00Z"},"positions":[{"namespace":"prod","pod":"web-1","container":"app","containerID":"containerd://a","time":"2026-10-08T10:30:00Z","ordinal":0}]}`},
		{"a start padding moves outward", `{"schemaVersion":1,"direction":"newer","window":{"since":"2026-10-08T10:00:00Z","before":{"span":30000000000},"after":{},"resolvedAt":"2026-10-08T11:00:00Z"},"start":{"at":"2026-10-08T09:59:30Z","inclusive":true}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := decodeCursor(deflated(t, tc.json))
			assert.NoError(t, err)
		})
	}
}

// scopeOfSize is a scope whose JSON, as a cursor carries it, is n bytes: one source
// whose last container's name pads it out.
func scopeOfSize(n int) Scope {
	s := Scope{Sources: []ScopeSource{{Namespace: "prod", Kind: SourcePod, Name: "web-1", Containers: []string{""}}}}
	s.Sources[0].Containers[0] = strings.Repeat("a", n-len(marshalCursor(scopeJSONOf(s))))
	return s
}

// A scope whose JSON is over maxScopeBytes is bad-scope, before a first page reads;
// one at it is read.
func TestAScopeTooLargeForACursorIsRefused(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		size int
		err  error
	}{{maxScopeBytes, nil}, {maxScopeBytes + 1, errScopeTooLarge}} {
		_, err := firstCursor(FetchRequest{Scope: scopeOfSize(tc.size), PageFrom: PageFromFirst}, at(time.Hour))
		assert.Equal(t, tc.err, err, "%d bytes", tc.size)
	}
}

// randomText is n bytes drawn from chars, which deflate cannot shrink much.
func randomText(r *rand.Rand, chars string, n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = chars[r.IntN(len(chars))]
	}
	return string(b)
}

// The largest cursor a page writes fits maxCursorBytes, its JSON and its string: a
// scope at maxScopeBytes, counted paddings at their largest with the Before's edge
// held, and a position and an exclusion for each of MaxStreams containers' two
// instances, with every field at its longest. So encode never writes a cursor decodeCursor refuses.
func TestTheLargestCursorAPageWritesFits(t *testing.T) {
	t.Parallel()
	const nameChars = "abcdefghijklmnopqrstuvwxyz0123456789-."
	const labelChars = "abcdefghijklmnopqrstuvwxyz0123456789"
	for _, tc := range []struct {
		name string
		// textChars is what the ids, the messages and the grep are drawn from.
		textChars string
	}{
		{"text JSON writes in twice its bytes", `"\`},
		{"text deflate cannot shrink much", `<>&"\` + "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789:/-_."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := rand.New(rand.NewChaCha8([32]byte{}))
			scope := Scope{Grep: randomText(r, tc.textChars, logline.MaxGrep)}
			for {
				src := ScopeSource{
					Namespace: randomText(r, nameChars, 253), Kind: SourcePod, Name: randomText(r, nameChars, 253),
					Containers: []string{randomText(r, nameChars, 253)}, UID: randomText(r, tc.textChars, 36),
				}
				scope.Sources = append(scope.Sources, src)
				if checkScopeSize(scope) != nil {
					scope.Sources = scope.Sources[:len(scope.Sources)-1]
					break
				}
			}
			c, err := firstCursor(FetchRequest{
				Scope: scope, PageFrom: PageFromFirst,
				Since: timeAt(0), Until: timeAt(time.Minute),
				Before: Padding{Lines: MaxPageSize}, After: Padding{Lines: MaxPageSize},
			}, at(time.Hour))
			require.NoError(t, err)
			c.positions = map[instanceKey]position{}
			for range 2 * MaxStreams {
				p := position{
					Namespace: randomText(r, nameChars, 253), PodName: randomText(r, nameChars, 253),
					ContainerName: randomText(r, nameChars, 253),
					ContainerID:   randomText(r, tc.textChars, 256), Timestamp: at(30*time.Second + 123456789), Ordinal: math.MaxInt - 1,
					sum: math.MaxUint32, hasSum: true,
					hole: &logline.Gap{After: minBound, Before: maxBound},
				}
				c.positions[instanceKey{ContainerKey: p.ContainerKey, ContainerID: p.ContainerID}] = p
				// An exclusion names what Kubernetes could hold: labels of 63 bytes, and a
				// subdomain of 253 for the pod.
				label := func() string { return randomText(r, labelChars, 63) }
				c.excluded = append(c.excluded, Exclusion{
					Stream: refusal.Stream{
						Namespace: label(), PodName: label() + "." + label() + "." + label() + "." + randomText(r, labelChars, 61),
						ContainerName: label(),
					},
					Instance: p.ContainerID, Reason: refusal.CodeReadFailed,
				})
			}
			c.excluded = mergeExclusions(c.excluded, nil)
			// The first page found the Before's edge, which bounds it in place of
			// paddingPassed, and its line is longer than a count.
			c.padEdge = &paddingEdge{line: &logline.Cursor{
				Namespace: randomText(r, nameChars, 253), PodName: randomText(r, nameChars, 253),
				ContainerName: randomText(r, nameChars, 253),
				ContainerID:   randomText(r, tc.textChars, 256), Timestamp: at(-time.Second + 123456789), Ordinal: math.MaxInt - 1,
			}}
			c.padLeft, c.moves = MaxPageSize, maxMoves-1

			s := c.encode()
			assert.LessOrEqual(t, len(c.json()), maxCursorBytes)
			assert.LessOrEqual(t, len(s), maxCursorBytes)
			back, err := decodeCursor(s)
			require.NoError(t, err)
			assert.Equal(t, s, back.encode())
		})
	}
}

// A cursor's JSON escapes nothing for HTML, so it writes no character in more than
// twice its bytes: the bound TestTheLargestCursorAPageWritesFits stands on.
func TestACursorsJSONEscapesNothingForHTML(t *testing.T) {
	t.Parallel()
	assert.Equal(t, `"<a&b>\u2028\"\\"`, string(marshalCursor("<a&b>\u2028\"\\")))
}

// A cursor with no exclusions decodes to an empty set, and one with exclusions in any
// order to the set in the order of instances, which encodes to one string. (G31)
func TestACursorsExclusionsDecodeToASet(t *testing.T) {
	t.Parallel()
	c, err := firstCursor(FetchRequest{Scope: webScope, PageFrom: PageFromFirst, Until: timeAt(time.Minute)}, at(time.Hour))
	require.NoError(t, err)
	back, err := decodeCursor(c.encode())
	require.NoError(t, err)
	assert.Nil(t, back.excluded)

	web1, web2 := exclusionOf(webStream), exclusionOf(web2Stream)
	c.excluded = []Exclusion{web2, web1}
	back, err = decodeCursor(c.encode())
	require.NoError(t, err)
	assert.Equal(t, []Exclusion{web1, web2}, back.excluded)
	c.excluded = back.excluded
	assert.Equal(t, c.encode(), back.encode())
}

// A first page's clock outside the moments a line can be stamped at is brought inside
// them, so its cursor decodes again.
func TestAFirstPagesClockIsOneACursorHolds(t *testing.T) {
	t.Parallel()
	for _, now := range []time.Time{time.Date(1500, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2500, 1, 1, 0, 0, 0, 0, time.UTC)} {
		c, err := firstCursor(FetchRequest{Scope: web1Scope, PageFrom: PageFromFirst}, now)
		require.NoError(t, err)
		back, err := decodeCursor(c.encode())
		require.NoError(t, err, "%s", now)
		assert.Equal(t, c, back)
	}
}

// Every cursor decodeCursor takes encodes again within maxCursorBytes, to a string that
// decodes to the same cursor, so encode drops nothing a decoded cursor holds. The
// fuzzer varies the JSON a cursor carries, since a changed deflated byte rarely
// inflates: the seeds are the golden cursors' JSON.
func FuzzDecodeCursor(f *testing.F) {
	data, err := os.ReadFile(cursorsFile)
	require.NoError(f, err)
	var golden []namedCursor
	require.NoError(f, json.Unmarshal(data, &golden))
	for _, g := range golden {
		f.Add(string(g.JSON))
	}
	f.Fuzz(func(t *testing.T, raw string) {
		c, err := decodeCursor(deflated(t, raw))
		if err != nil {
			return
		}
		s := c.encode()
		require.LessOrEqual(t, len(c.json()), maxCursorBytes)
		require.LessOrEqual(t, len(s), maxCursorBytes)
		back, err := decodeCursor(s)
		require.NoError(t, err)
		require.Equal(t, withoutEmptyLists(c), back)
	})
}

// withoutEmptyLists is c with each empty list in its scope as none: a cursor writes
// neither, so the two decode alike.
func withoutEmptyLists(c pageCursor) pageCursor {
	scope := Scope{Grep: c.scope.Grep}
	for _, src := range c.scope.Sources {
		if len(src.Containers) == 0 {
			src.Containers = nil
		}
		scope.Sources = append(scope.Sources, src)
	}
	for _, f := range c.scope.Filters {
		if len(f.Values) == 0 {
			f.Values = nil
		}
		scope.Filters = append(scope.Filters, f)
	}
	c.scope = scope
	return c
}
