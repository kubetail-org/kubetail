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
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// The reference model says which lines the contract (README.md) owes a page, in the
// simplest code that can say it, with no file and no kubelet. It knows nothing of
// chunks, gaps, windows of time or limits: those are how the engine gets the lines,
// not which lines it owes. The seeded tests check the engine against it.
//
// The model is exact over a stable world: nothing in it changes while a traversal
// runs, so a traversal's lines are one list cut into pages. Where history changes,
// the contract promises properties rather than pages (G12, G17, G47), and the seeded
// tests check those against the facts the model gives: which lines are readable,
// which instances the view reads, where a hole is and where a read can join.

// A world is every line each container instance has written, and what the kubelet
// still serves of it. It holds the view's containers alone: which pods a scope
// resolves to is resolve.go's, with its own tests.
type world struct{ instances []instance }

// instance is one start of one container: restarts is its restart count, which
// orders a container's instances; podGone is whether its pod is deleted;
// previousOnly whether its source reads the container's previous instance alone
// (ScopeSource.Previous); and waiting whether its container waits to start again
// after it, so no instance runs and a plain request serves this one.
type instance struct {
	logline.ContainerKey
	id           string
	restarts     int
	podGone      bool
	previousOnly bool
	waiting      bool
	lines        []worldLine
}

// worldLine is one line an instance wrote, as the file stores it. served is whether
// the kubelet serves it, saved whether the file was given it; a line with neither is
// lost. The kubelet serves the newest lines of a log, so the lines it serves are the
// instance's last. stored is the ordinal the file holds a saved line at, nil to
// number it as a read now would: a line of its moment lost after it was stored still
// counts.
type worldLine struct {
	ts      time.Time
	message string
	served  bool
	saved   bool
	stored  *int
}

func (l worldLine) readable() bool { return l.served || l.saved }

// storedAt is l saved at ordinal.
func (l worldLine) storedAt(ordinal int) worldLine {
	l.stored = &ordinal
	return l
}

// key is the instance as the service names it: its container and its id.
func (in instance) key() instanceKey {
	return instanceKey{ContainerKey: in.ContainerKey, ContainerID: in.id}
}

// realizable is whether in's lines are a state a log can be in: the kubelet serves
// its newest lines alone.
func (in instance) realizable() bool {
	first := slices.IndexFunc(in.lines, func(l worldLine) bool { return l.served })
	return first < 0 || !slices.ContainsFunc(in.lines[first:], func(l worldLine) bool { return !l.served })
}

// lineKey is a line's place in G11's order: its timestamp, its container, its
// instance's restart count, then its place among its instance's lines.
type lineKey struct {
	ts time.Time
	logline.ContainerKey
	restarts int
	place    int
}

// compareKeys is G11's order.
func compareKeys(a, b lineKey) int {
	return cmp.Or(
		a.ts.Compare(b.ts),
		logline.CompareNames(a.ContainerKey, b.ContainerKey),
		cmp.Compare(a.restarts, b.restarts),
		cmp.Compare(a.place, b.place),
	)
}

// lineRef is one line of a world: the i-th of in's lines.
type lineRef struct {
	in *instance
	i  int
}

func (l lineRef) line() worldLine { return l.in.lines[l.i] }

func (l lineRef) key() lineKey {
	return lineKey{l.line().ts, l.in.ContainerKey, l.in.restarts, l.i}
}

// ordinal is l's ordinal as a page gives it: where the file stored it, else as a read
// numbers it now.
func (l lineRef) ordinal() int {
	if l.line().stored != nil {
		return *l.line().stored
	}
	return ordinalOf(l.in, l.i, worldLine.readable)
}

// cursor is l's line cursor, as its record carries it.
func (l lineRef) cursor() logline.Cursor {
	return logline.Cursor{
		ContainerKey: l.in.ContainerKey,
		ContainerID:  l.in.id, Timestamp: l.line().ts, Ordinal: l.ordinal(),
	}
}

// worldCursor is where a traversal of the model stands: the way it goes, the first
// page's clock, the line the last page ended at (nil before the first page), the
// instances the view excluded and the line each instance goes on past, each by
// instance (instance.key): the caller's line of it (Seen), or on a way back, the first
// line of it the page ahead owed. A page gives it as a value of its own.
type worldCursor struct {
	dir        logline.Direction
	resolvedAt time.Time
	last       *lineKey
	excluded   map[instanceKey]bool
	positions  map[instanceKey]logstore.Pos
}

// firstWorldCursor is the cursor of req's first page at now. Each Excluded entry
// excludes the instance it names, by its names and its id. Each Seen entry the
// range holds places its instance, the farther of two the way the pages go standing;
// one outside the range places nothing. Seen goes with no padding (G29, G33).
func firstWorldCursor(req FetchRequest, now time.Time) worldCursor {
	cur := worldCursor{dir: logline.Newer, resolvedAt: now, excluded: map[instanceKey]bool{}, positions: map[instanceKey]logstore.Pos{}}
	if req.PageFrom == PageFromLast {
		cur.dir = logline.Older
	}
	for _, s := range req.Excluded {
		if e, err := decodeExclusion(s); err == nil {
			cur.excluded[e.key()] = true
		}
	}
	since, until := rangeStart(req.Window, now), rangeEnd(req.Window, now)
	for _, s := range req.Seen {
		c, err := logline.Decode(s)
		if err != nil || since != nil && c.Timestamp.Before(*since) || until != nil && c.Timestamp.After(*until) {
			continue
		}
		key := instanceKey{ContainerKey: c.ContainerKey, ContainerID: c.ContainerID}
		if p, ok := cur.positions[key]; !ok || comparePosIn(cur.dir, c.Pos(), p) > 0 {
			cur.positions[key] = c.Pos()
		}
	}
	return cur
}

// due is whether a page from cur owes l: past the line the last page ended at, and
// past the line l's instance goes on past.
func (cur worldCursor) due(l lineRef) bool {
	if cur.last != nil && !beyond(l.key(), *cur.last, cur.dir) {
		return false
	}
	p, ok := cur.positions[l.in.key()]
	return !ok || comparePosIn(cur.dir, l.cursor().Pos(), p) > 0
}

// worldPage is one page of the model: its records, oldest first; next, the cursor
// that goes on in the page's direction; more, whether an eligible line lies past the
// page that way; and live, whether lines may still arrive inside the window (G5). A
// newer page with no more lines of a live window owes a Follow.
type worldPage struct {
	records []logline.Record
	next    worldCursor
	more    bool
	live    bool
}

// read is the instances the view reads (G20, G29): the previous and the current
// instance of each container of a living pod, or the previous alone, but those
// excluded. A container that waits to start again has no current instance: its last
// is the one read, with or without previous.
func (w world) read(excluded map[instanceKey]bool) []*instance {
	newest := map[logline.ContainerKey]*instance{}
	for i := range w.instances {
		in := &w.instances[i]
		if n := newest[in.ContainerKey]; !in.podGone && (n == nil || in.restarts > n.restarts) {
			newest[in.ContainerKey] = in
		}
	}
	var read []*instance
	for i := range w.instances {
		in := &w.instances[i]
		n := newest[in.ContainerKey]
		if in.podGone || excluded[in.key()] {
			continue
		}
		switch {
		case n.waiting && in.restarts == n.restarts,
			!n.waiting && in.restarts == n.restarts-1,
			!n.waiting && !in.previousOnly && in.restarts == n.restarts:
			read = append(read, in)
		}
	}
	return read
}

// windowLines is the view's readable lines on each side of the window's range, each
// in G11's order: inRange those that pass the grep, before and after the padding.
type windowLines struct {
	before, inRange, after []lineRef
	// afterFound is how many lines lie past the range, before a count cuts them.
	afterFound int
	// rejected is the lines in the range the grep rejects.
	rejected map[lineRef]bool
}

// eligible is every line the window holds, in G11's order.
func (s windowLines) eligible() []lineRef { return slices.Concat(s.before, s.inRange, s.after) }

// paddingEnd is the newer edge of a span of After padding: the span past Until, or
// with Until open, past resolvedAt itself (G4). nil when the window's end is open.
func paddingEnd(window Window, resolvedAt time.Time) *time.Time {
	switch {
	case window.Until != nil:
		end := window.Until.Add(window.After.Span)
		return &end
	case window.After != (Padding{}):
		end := resolvedAt.Add(window.After.Span)
		return &end
	}
	return nil
}

// countedAfterEnd is the farthest moment the pages read a counted After to before they
// poll: the first page's clock, or Until where that is later. Past it the count fills
// by polls as its lines arrive (G5).
func countedAfterEnd(window Window, resolvedAt time.Time) time.Time {
	if window.Until != nil && window.Until.After(resolvedAt) {
		return *window.Until
	}
	return resolvedAt
}

// rangeStart is the range's older bound, nil when open: Since, or resolvedAt where an
// open Until and After set leave the range empty, which Before counts back from (G2).
func rangeStart(window Window, resolvedAt time.Time) *time.Time {
	if window.Since != nil && window.Until == nil && window.After != (Padding{}) && !window.Since.Before(resolvedAt) {
		return &resolvedAt
	}
	return window.Since
}

// rangeEnd is the range's newer bound, nil when open: with an open Until and After
// set, the nanosecond before resolvedAt (G2).
func rangeEnd(window Window, resolvedAt time.Time) *time.Time {
	if window.Until == nil && window.After != (Padding{}) {
		end := resolvedAt.Add(-time.Nanosecond)
		return &end
	}
	return window.Until
}

// sides is the view's readable lines by where they stand against the window (G1 to
// G6): a span cuts its side by time, a count to the lines nearest the range. A counted
// After counts no line past countedAfterEnd. The grep reads a message without its
// colors.
func (w world) sides(window Window, grep string, cur worldCursor) windowLines {
	var all []lineRef
	for _, in := range w.read(cur.excluded) {
		for i, l := range in.lines {
			if l.readable() {
				all = append(all, lineRef{in, i})
			}
		}
	}
	slices.SortFunc(all, func(a, b lineRef) int { return compareKeys(a.key(), b.key()) })

	var re *regexp.Regexp
	if grep != "" {
		re = regexp.MustCompile(grep)
	}
	since, until := rangeStart(window, cur.resolvedAt), rangeEnd(window, cur.resolvedAt)
	s := windowLines{rejected: map[lineRef]bool{}}
	for _, l := range all {
		ts := l.line().ts
		switch {
		case since != nil && ts.Before(*since):
			if window.Before.Lines > 0 || !ts.Before(since.Add(-window.Before.Span)) {
				s.before = append(s.before, l)
			}
		case until != nil && ts.After(*until):
			if window.After.Lines > 0 && ts.After(countedAfterEnd(window, cur.resolvedAt)) {
				// Past it the count fills by polls (G5), which the model leaves out.
				continue
			}
			s.afterFound++
			if window.After.Lines > 0 || !ts.After(*paddingEnd(window, cur.resolvedAt)) {
				s.after = append(s.after, l)
			}
		case re == nil || re.MatchString(logline.StripControl(l.line().message)):
			s.inRange = append(s.inRange, l)
		default:
			s.rejected[l] = true
		}
	}
	if n := window.Before.Lines; n > 0 {
		s.before = s.before[len(s.before)-min(n, len(s.before)):]
	}
	if n := window.After.Lines; n > 0 {
		s.after = s.after[:min(n, len(s.after))]
	}
	return s
}

// page is the lines req's page must return from cur at now: the eligible lines past
// cur's last, cut to the page size and the byte cap (G9, G18). The byte cap counts
// each message as the page gives it, after ForModel; the model leaves MaxMessageBytes
// to its own tests.
func (w world) page(req FetchRequest, cur worldCursor, now time.Time) worldPage {
	for _, in := range w.instances {
		if !in.realizable() {
			panic(fmt.Sprintf("the kubelet serves no log as %s's", in.id))
		}
	}
	s := w.sides(req.Window, req.Grep, cur)
	eligible := s.eligible()
	if cur.dir == logline.Older {
		slices.Reverse(eligible)
	}
	var due []lineRef
	for _, l := range eligible {
		if cur.due(l) {
			due = append(due, l)
		}
	}

	size := cmp.Or(req.PageSize, DefaultPageSize)
	maxBytes := min(cmp.Or(req.MaxPageBytes, MaxPageBytesCap), MaxPageBytesCap)
	var taken []lineRef
	bytes := 0
	for _, l := range due {
		bytes += len(messageOf(req, l))
		if len(taken) == size || (len(taken) > 0 && bytes > maxBytes) {
			break
		}
		taken = append(taken, l)
	}

	next := cur
	next.excluded = maps.Clone(cur.excluded)
	if len(taken) > 0 {
		last := taken[len(taken)-1].key()
		next.last = &last
	}
	if cur.dir == logline.Older {
		slices.Reverse(taken)
	}
	records := make([]logline.Record, len(taken))
	for k, l := range taken {
		records[k] = w.record(l, s)
		records[k].Message = messageOf(req, l)
	}
	afterOwed := max(req.After.Lines-s.afterFound, 0)
	return worldPage{records: records, next: next, more: len(due) > len(taken), live: live(req.Window, cur.resolvedAt, now, afterOwed)}
}

// beyond is whether k lies past p in dir.
func beyond(k, p lineKey, dir logline.Direction) bool {
	if dir == logline.Newer {
		return compareKeys(k, p) > 0
	}
	return compareKeys(k, p) < 0
}

// live is whether lines may still arrive inside the window at now (G5): its end is
// open, or later than now, or its counted After still owes afterOwed lines. With an
// open Until, an After gives the window an end past resolvedAt.
func live(window Window, resolvedAt, now time.Time, afterOwed int) bool {
	end := rangeEnd(window, resolvedAt)
	switch {
	case end == nil:
		return true
	case window.After.Lines > 0:
		return end.After(now) || afterOwed > 0
	}
	return paddingEnd(window, resolvedAt).After(now)
}

// messageOf is l's message as req's page gives it.
func messageOf(req FetchRequest, l lineRef) string {
	if req.ForModel {
		return logline.ForModel(l.line().message)
	}
	return l.line().message
}

// record is l as a page gives it, of a window whose lines are s, with the hole before
// it (G21). It is the same whichever way the pages go.
func (w world) record(l lineRef, s windowLines) logline.Record {
	in := l.in
	current := true
	for _, other := range w.instances {
		if other.ContainerKey == in.ContainerKey && !other.podGone && other.restarts > in.restarts {
			current = false
		}
	}
	// The hole runs from the newest readable line in wrote before it, else from its
	// first readable line: lines lost before the file held any line of the instance
	// leave no hole. A line in the range the grep rejects passes its hole on. A line
	// written later, which a clock set back can stamp older, hides none.
	from := slices.IndexFunc(in.lines, worldLine.readable)
	for j, line := range in.lines[:l.i] {
		if line.readable() && !s.rejected[lineRef{in, j}] {
			from = j
		}
	}
	return logline.Record{
		Timestamp:   l.line().ts,
		Message:     l.line().message,
		Stream:      logline.StreamKey{Namespace: in.Namespace, PodName: in.PodName, ContainerName: in.ContainerName, Previous: !current},
		ContainerID: in.id,
		Ordinal:     l.ordinal(),
		Gap:         holeBetween(in, from, l.i),
	}
}

// holeBetween is the hole between in's lines from and to: from the line before the
// first lost line between them, which is readable or from itself, to the line after
// the last. nil when none is lost.
func holeBetween(in *instance, from, to int) *logline.Gap {
	first, last := -1, -1
	for i := from + 1; i < to; i++ {
		if !in.lines[i].readable() {
			last = i
			if first < 0 {
				first = i
			}
		}
	}
	if first < 0 {
		return nil
	}
	return &logline.Gap{After: in.lines[first-1].ts, Before: in.lines[last+1].ts}
}

// ordinalOf is the i-th line's place among in's lines with its timestamp that keep
// counts, as a read numbers it now: a line before it the kubelet and the file have
// both lost no longer counts. A clock set back can part lines of one timestamp.
func ordinalOf(in *instance, i int, keeps func(worldLine) bool) int {
	n := 0
	for _, l := range in.lines[:i] {
		if l.ts.Equal(in.lines[i].ts) && keeps(l) {
			n++
		}
	}
	return n
}

// joins is whether a read that goes on from the i-th line of in, delivered at ordinal,
// can join it: the kubelet still serves it, at that ordinal (G47). A rotation drops a
// log's oldest lines, so a line at that ordinal is the line itself. Where a read
// cannot join, its first line may carry a hole and the lines at the meeting timestamp
// may come again; where it can, neither may.
func joins(in *instance, i, ordinal int) bool {
	return in.lines[i].served && ordinalOf(in, i, func(l worldLine) bool { return l.served }) == ordinal
}

// traverse is every page of req's traversal from its first page at now, in the
// order they are read. A traversal that runs past a page per line fails t: it is
// not moving (G19).
func (w world) traverse(t testing.TB, req FetchRequest, now time.Time) [][]logline.Record {
	t.Helper()
	lines := 0
	for _, in := range w.instances {
		lines += len(in.lines)
	}
	var pages [][]logline.Record
	cur := firstWorldCursor(req, now)
	for {
		p := w.page(req, cur, now)
		pages = append(pages, p.records)
		if !p.more {
			return pages
		}
		require.LessOrEqual(t, len(pages), lines, "the traversal does not move")
		cur = p.next
	}
}

// webWorld is the contract's example: web-1 writes at 10:00:00 and 10:00:05, web-2
// at 10:00:03 and 10:00:12, every line served.
func webWorld() world {
	return world{instances: []instance{
		webInstance("web-1", 0, served(0, "a"), served(5*time.Second, "b")),
		webInstance("web-2", 0, served(3*time.Second, "c"), served(12*time.Second, "d")),
	}}
}

// instanceIDs numbers the instances the fixtures build, each an id of its own: two
// pods of one name, or a pod recreated under its name, are other instances (G20,
// G28).
var instanceIDs atomic.Int64

// webInstance is the restarts-th instance of pod's app container in prod, and
// instanceOf the restarts-th of any container.
func webInstance(pod string, restarts int, lines ...worldLine) instance {
	return instanceOf("prod", pod, "app", restarts, lines...)
}

func instanceOf(namespace, pod, container string, restarts int, lines ...worldLine) instance {
	return instance{
		Namespace: namespace, PodName: pod, ContainerName: container,
		id:       fmt.Sprintf("containerd://instance-%d", instanceIDs.Add(1)),
		restarts: restarts,
		lines:    lines,
	}
}

// served is a line at d past 10:00 the kubelet serves; saved one the file holds
// alone, and lost one neither holds.
func served(d time.Duration, msg string) worldLine {
	return worldLine{ts: at(d), message: msg, served: true}
}

func saved(d time.Duration, msg string) worldLine {
	return worldLine{ts: at(d), message: msg, saved: true}
}

func lost(d time.Duration, msg string) worldLine {
	return worldLine{ts: at(d), message: msg}
}

// stamps is each record's offset past 10:00 and message, as "5s b".
func stamps(records []logline.Record) []string {
	out := make([]string, len(records))
	for i, r := range records {
		out[i] = r.Timestamp.Sub(at(0)).String() + " " + r.Message
	}
	return out
}

// pagesOf is each page's stamps.
func pagesOf(pages [][]logline.Record) [][]string {
	out := make([][]string, len(pages))
	for i, p := range pages {
		out[i] = stamps(p)
	}
	return out
}

func timeAt(d time.Duration) *time.Time {
	t := at(d)
	return &t
}

// firstPage is req's first page of w at now.
func (w world) firstPage(req FetchRequest, now time.Time) worldPage {
	return w.page(req, firstWorldCursor(req, now), now)
}

// A page from either end of the contract's example holds the oldest or the newest
// three lines, merged by time (G11, G18).
func TestTheModelPagesFromEitherEnd(t *testing.T) {
	t.Parallel()
	w := webWorld()
	for _, tc := range []struct {
		from PageFrom
		want []string
	}{
		{PageFromFirst, []string{"0s a", "3s c", "5s b"}},
		{PageFromLast, []string{"3s c", "5s b", "12s d"}},
	} {
		t.Run(string(tc.from), func(t *testing.T) {
			p := w.firstPage(FetchRequest{PageFrom: tc.from, PageSize: 3}, at(time.Minute))
			assert.Equal(t, tc.want, stamps(p.records))
			assert.True(t, p.more)
		})
	}
}

// A traversal gives every line once, in order, in either direction and at every
// page size and byte cap (G9, G18). A first line over the cap is kept, and the next
// page goes on after it.
func TestTheModelTraversesEachLineOnce(t *testing.T) {
	t.Parallel()
	w := webWorld()
	long := world{instances: []instance{webInstance("web-1", 0,
		served(0, "aaaaa"), served(time.Second, "b"), served(2*time.Second, "c"),
	)}}
	// 70 messages as long as the file keeps: 64 fill 1 MiB.
	var full []worldLine
	for i := range 70 {
		full = append(full, served(time.Duration(i)*time.Second, strings.Repeat("a", logline.MaxMessage)))
	}
	big := world{instances: []instance{webInstance("web-1", 0, full...)}}
	for _, tc := range []struct {
		name string
		w    world
		req  FetchRequest
		want [][]string
	}{
		{"forward by one", w, FetchRequest{PageFrom: PageFromFirst, PageSize: 1},
			[][]string{{"0s a"}, {"3s c"}, {"5s b"}, {"12s d"}}},
		{"backward by one", w, FetchRequest{PageFrom: PageFromLast, PageSize: 1},
			[][]string{{"12s d"}, {"5s b"}, {"3s c"}, {"0s a"}}},
		{"backward by three", w, FetchRequest{PageFrom: PageFromLast, PageSize: 3},
			[][]string{{"3s c", "5s b", "12s d"}, {"0s a"}}},
		{"forward by two bytes", w, FetchRequest{PageFrom: PageFromFirst, MaxPageBytes: 2},
			[][]string{{"0s a", "3s c"}, {"5s b", "12s d"}}},
		{"a first line over the cap", long, FetchRequest{PageFrom: PageFromFirst, MaxPageBytes: 2},
			[][]string{{"0s aaaaa"}, {"1s b", "2s c"}}},
		{"a first line over the cap, backward", long, FetchRequest{PageFrom: PageFromLast, MaxPageBytes: 2},
			[][]string{{"1s b", "2s c"}, {"0s aaaaa"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, pagesOf(tc.w.traverse(t, tc.req, at(time.Minute))))
		})
	}

	t.Run("a cap over the most is lowered to it", func(t *testing.T) {
		pages := big.traverse(t, FetchRequest{PageFrom: PageFromFirst, MaxPageBytes: 2 << 20}, at(2*time.Minute))
		require.Len(t, pages, 2)
		assert.Len(t, pages[0], 64)
		assert.Len(t, pages[1], 6)
	})
}

// Lines at one moment come by namespace, pod, container and restart count, then in
// the order their instance wrote them, each with its place among them (G11, G14).
func TestTheModelBreaksTiesAsG11Says(t *testing.T) {
	t.Parallel()
	ts := 20 * time.Second
	w := world{instances: []instance{
		instanceOf("prod", "a", "app", 0, served(ts, "prod/a")),
		webInstance("web-2", 0, served(ts, "x0"), served(ts, "x1"), served(ts, "x2")),
		instanceOf("prod", "web-1", "sidecar", 0, served(ts, "sidecar")),
		webInstance("web-1", 1, served(ts, "b")),
		webInstance("web-1", 0, served(ts, "a")),
		instanceOf("default", "z", "z", 0, served(ts, "default/z")),
	}}
	p := w.firstPage(FetchRequest{PageFrom: PageFromFirst}, at(time.Minute))

	assert.Equal(t, []string{"20s default/z", "20s prod/a", "20s a", "20s b", "20s sidecar", "20s x0", "20s x1", "20s x2"}, stamps(p.records))
	var ordinals []int
	for _, r := range p.records {
		ordinals = append(ordinals, r.Ordinal)
	}
	assert.Equal(t, []int{0, 0, 0, 0, 0, 0, 1, 2}, ordinals)
	assert.True(t, p.records[2].Stream.Previous, "web-1's first instance is its previous")
	assert.False(t, p.records[3].Stream.Previous)
}

// A view reads the previous and the current instance of each container of a living
// pod: not an older instance, not a deleted pod, not an excluded instance, and the
// previous alone for a source that asks for it (G20, G29). A line is readable from
// the kubelet or from the file.
func TestTheModelReadsWhatTheViewHolds(t *testing.T) {
	t.Parallel()
	gone := webInstance("web-3", 0, served(4*time.Second, "gone"))
	gone.podGone = true
	w := world{instances: []instance{
		webInstance("web-1", 0, served(1*time.Second, "A")),
		webInstance("web-1", 1, served(2*time.Second, "B")),
		webInstance("web-1", 2, served(3*time.Second, "C")),
		webInstance("web-2", 0, saved(5*time.Second, "saved"), lost(6*time.Second, "lost"), served(7*time.Second, "served")),
		gone,
	}}
	req := FetchRequest{PageFrom: PageFromFirst}
	now := at(time.Minute)

	cur := firstWorldCursor(req, now)
	assert.Equal(t, []string{"2s B", "3s C", "5s saved", "7s served"}, stamps(w.page(req, cur, now).records))

	cur.excluded[w.instances[2].key()] = true
	assert.Equal(t, []string{"2s B", "5s saved", "7s served"}, stamps(w.page(req, cur, now).records),
		"an excluded current instance leaves its previous one read")

	for i := range 3 {
		w.instances[i].previousOnly = true
	}
	assert.Equal(t, []string{"2s B", "5s saved", "7s served"}, stamps(w.firstPage(req, now).records))
}

// A cursor keeps the exclusions it was made with: one added to a later cursor leaves
// an earlier one reading the instance (G29, G31).
func TestTheModelKeepsEachCursorsExclusions(t *testing.T) {
	t.Parallel()
	w := webWorld()
	req := FetchRequest{PageFrom: PageFromFirst, PageSize: 1}
	now := at(time.Minute)
	first := w.firstPage(req, now)
	second := w.page(req, first.next, now)

	second.next.excluded[w.instances[0].key()] = true
	req.PageSize = 2
	assert.Equal(t, []string{"3s c", "5s b"}, stamps(w.page(req, first.next, now).records))
	assert.Equal(t, []string{"12s d"}, stamps(w.page(req, second.next, now).records))
}

// The window's bounds include their moment, padding by count is counted over the
// merged lines, and the grep applies to the range alone, read without colors (G1 to
// G6).
func TestTheModelAppliesTheWindow(t *testing.T) {
	t.Parallel()
	w := webWorld()
	colored := world{instances: []instance{webInstance("web-1", 0, served(0, "\x1b[31merror\x1b[0m"))}}
	atSpanEnd := world{instances: []instance{webInstance("web-1", 0, served(5*time.Second, "a"), served(11*time.Second, "b"))}}
	// A counted After counts no line past the first page's clock, 10:00:10 (G5).
	atClock := world{instances: []instance{webInstance("web-1", 0, served(0, "a"), served(10*time.Second, "d"), served(12*time.Second, "e"))}}
	for _, tc := range []struct {
		name string
		w    world
		req  FetchRequest
		want [][]string
	}{
		{"inclusive bounds", w, FetchRequest{Since: timeAt(3 * time.Second), Until: timeAt(5 * time.Second)},
			[][]string{{"3s c", "5s b"}}},
		{"counted After, page by page", w,
			FetchRequest{Until: timeAt(4 * time.Second), After: Padding{Lines: 1}, PageSize: 1},
			[][]string{{"0s a"}, {"3s c"}, {"5s b"}}},
		{"counted After, up to the clock", w,
			FetchRequest{Until: timeAt(4 * time.Second), After: Padding{Lines: 2}},
			[][]string{{"0s a", "3s c", "5s b"}}},
		{"counted After, from the end", w,
			FetchRequest{Until: timeAt(4 * time.Second), After: Padding{Lines: 1}, PageFrom: PageFromLast},
			[][]string{{"0s a", "3s c", "5s b"}}},
		{"counted Before, from the end, page by page", w,
			FetchRequest{Since: timeAt(4 * time.Second), Before: Padding{Lines: 1}, PageFrom: PageFromLast, PageSize: 1},
			[][]string{{"12s d"}, {"5s b"}, {"3s c"}}},
		{"padding around a grep", w,
			FetchRequest{Grep: "^c$",
				Since: timeAt(time.Second), Until: timeAt(4 * time.Second),
				Before: Padding{Lines: 1}, After: Padding{Lines: 1}},
			[][]string{{"0s a", "3s c", "5s b"}}},
		{"padding by span", w,
			FetchRequest{Since: timeAt(4 * time.Second), Until: timeAt(5 * time.Second), Before: Padding{Span: time.Second}, After: Padding{Span: 7 * time.Second}},
			[][]string{{"3s c", "5s b", "12s d"}}},
		{"no padding before an open Since", w,
			FetchRequest{Until: timeAt(4 * time.Second), Before: Padding{Lines: 3}},
			[][]string{{"0s a", "3s c"}}},
		{"an open Until with After ends before ResolvedAt", atClock,
			FetchRequest{Grep: "^a$", Since: timeAt(0), After: Padding{Lines: 5}},
			[][]string{{"0s a", "10s d"}}},
		{"an open Until with a span of After takes the line at its end", atSpanEnd,
			FetchRequest{Since: timeAt(0), After: Padding{Span: time.Second}},
			[][]string{{"5s a", "11s b"}}},
		{"a Since past ResolvedAt leaves the range empty", world{instances: []instance{webInstance("web-1", 0,
			served(9*time.Second, "w"), served(11*time.Second, "x"), served(13*time.Second, "y"),
		)}}, FetchRequest{Since: timeAt(12 * time.Second), Before: Padding{Lines: 1}, After: Padding{Lines: 1}},
			// 10:00:11 lies past the clock: a poll fills the After with it (G5).
			[][]string{{"9s w"}}},
		{"a grep reads a message without its colors", colored, FetchRequest{Grep: "^error$"},
			[][]string{{"0s \x1b[31merror\x1b[0m"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, pagesOf(tc.w.traverse(t, tc.req, at(10*time.Second))))
		})
	}
}

// A window is live while its end is open or later than now, or its counted After is
// not filled (G5).
func TestTheModelSaysWhetherAWindowIsLive(t *testing.T) {
	t.Parallel()
	w := webWorld()
	for _, tc := range []struct {
		name       string
		window     Window
		resolvedAt time.Duration
		now        time.Duration
		want       bool
	}{
		{"an open end", Window{}, time.Minute, time.Minute, true},
		{"an end past now", Window{Until: timeAt(2 * time.Minute)}, time.Minute, time.Minute, true},
		{"a span past now", Window{Until: timeAt(30 * time.Second), After: Padding{Span: time.Hour}}, time.Minute, time.Minute, true},
		{"an end before now", Window{Until: timeAt(30 * time.Second)}, time.Minute, time.Minute, false},
		{"a count not filled", Window{Until: timeAt(4 * time.Second), After: Padding{Lines: 3}}, time.Minute, time.Minute, true},
		{"a count filled", Window{Until: timeAt(4 * time.Second), After: Padding{Lines: 2}}, time.Minute, time.Minute, false},
		{"an open Until with a count not filled", Window{After: Padding{Lines: 2}}, 10 * time.Second, 10 * time.Second, true},
		{"an open Until with a count filled", Window{After: Padding{Lines: 1}}, 12 * time.Second, 12 * time.Second, false},
		{"an open Until with a count past the clock", Window{After: Padding{Lines: 1}}, 10 * time.Second, time.Minute, true},
		{"a count whose lines lie past the clock", Window{Until: timeAt(4 * time.Second), After: Padding{Lines: 1}}, 4 * time.Second, time.Minute, true},
		{"an open Until with a span not passed", Window{After: Padding{Span: time.Second}}, 10 * time.Second, 10 * time.Second, true},
		{"an open Until with a span passed", Window{After: Padding{Span: time.Second}}, 10 * time.Second, 20 * time.Second, false},
		{"an open Until with a span ending past now", Window{After: Padding{Span: time.Second}}, 10 * time.Second, 11*time.Second - time.Nanosecond, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := FetchRequest{Window: tc.window}
			assert.Equal(t, tc.want, w.page(req, firstWorldCursor(req, at(tc.resolvedAt)), at(tc.now)).live)
		})
	}
}

// ForModel strips colors and redacts before the byte cap counts a message (G8, G9).
func TestTheModelCountsAMessageAsThePageGivesIt(t *testing.T) {
	t.Parallel()
	w := world{instances: []instance{webInstance("web-1", 0,
		served(0, "\x1b[31ma\x1b[0m"), served(time.Second, "\x1b[31mb\x1b[0m"),
	)}}
	now := at(time.Minute)
	assert.Equal(t, [][]string{{"0s a", "1s b"}}, pagesOf(w.traverse(t, FetchRequest{MaxPageBytes: 2, ForModel: true}, now)))
	assert.Len(t, w.traverse(t, FetchRequest{MaxPageBytes: 2}, now), 2)
}

// A record carries every lost line between it and the line of its instance before
// it that the caller was given, paging either way; lines lost before any readable
// one leave no hole (G21).
func TestTheModelPutsEachHoleOnTheLaterLine(t *testing.T) {
	t.Parallel()
	w := world{instances: []instance{webInstance("web-1", 0,
		lost(0, "dropped first"),
		saved(9*time.Second, "kept"),
		lost(10*time.Second, "dropped"),
		lost(39*time.Second, "dropped"),
		saved(40*time.Second, "next"),
		lost(41*time.Second, "dropped"),
		served(42*time.Second, "other"),
		served(43*time.Second, "match"),
	)}}

	for _, tc := range []struct {
		name string
		req  FetchRequest
		want []*logline.Gap
	}{
		{"forward", FetchRequest{PageFrom: PageFromFirst, PageSize: 1},
			[]*logline.Gap{nil, gapOf(9*time.Second, 40*time.Second), gapOf(40*time.Second, 42*time.Second), nil}},
		{"backward", FetchRequest{PageFrom: PageFromLast, PageSize: 1},
			[]*logline.Gap{nil, gapOf(9*time.Second, 40*time.Second), gapOf(40*time.Second, 42*time.Second), nil}},
		{"a grep carries a hole to the next match",
			FetchRequest{Grep: "^(match|next)$", PageFrom: PageFromFirst},
			[]*logline.Gap{gapOf(9*time.Second, 40*time.Second), gapOf(40*time.Second, 42*time.Second)}},
		{"a first line from inside the window",
			FetchRequest{Since: timeAt(40 * time.Second), PageFrom: PageFromFirst},
			[]*logline.Gap{gapOf(9*time.Second, 40*time.Second), gapOf(40*time.Second, 42*time.Second), nil}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var records []logline.Record
			pages := w.traverse(t, tc.req, at(time.Minute))
			if tc.req.PageFrom == PageFromLast {
				slices.Reverse(pages)
			}
			for _, p := range pages {
				records = append(records, p...)
			}
			assert.Equal(t, tc.want, holesOf(records), strings.Join(stamps(records), ", "))
		})
	}
}

func gapOf(after, before time.Duration) *logline.Gap {
	return &logline.Gap{After: at(after), Before: at(before)}
}

// holesOf is each record's Gap.
func holesOf(records []logline.Record) []*logline.Gap {
	var out []*logline.Gap
	for _, r := range records {
		out = append(out, r.Gap)
	}
	return out
}

// A read joins a delivered line while the kubelet serves it at its place. A rotation
// that drops it, or an older line of its moment, leaves a read that cannot (G47).
func TestTheModelSaysWhereAReadJoins(t *testing.T) {
	t.Parallel()
	ts := 9*time.Second + 500*time.Millisecond
	for _, tc := range []struct {
		name    string
		lines   []worldLine
		i       int
		ordinal int
		want    bool
	}{
		{"served", []worldLine{served(ts, "x"), served(ts, "y")}, 1, 1, true},
		{"an older line of its moment rotated away", []worldLine{saved(ts, "x"), served(ts, "y")}, 1, 1, false},
		{"rotated away itself", []worldLine{saved(ts, "x"), served(ts, "y")}, 0, 0, false},
		{"an older moment rotated away", []worldLine{saved(time.Second, "w"), served(ts, "x")}, 1, 0, true},
		{"delivered after its moment's older line rotated away", []worldLine{lost(ts, "x"), served(ts, "y")}, 1, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := webInstance("web-1", 0, tc.lines...)
			assert.Equal(t, tc.want, joins(&in, tc.i, tc.ordinal))
		})
	}
}

// Two pods of one name in two namespaces are two instances: an exclusion of one
// leaves the other read (G28).
func TestTheModelTellsPodsOfOneNameApart(t *testing.T) {
	t.Parallel()
	w := world{instances: []instance{
		instanceOf("a", "web", "app", 0, served(0, "a")),
		instanceOf("b", "web", "app", 0, served(time.Second, "b")),
	}}
	require.NotEqual(t, w.instances[0].id, w.instances[1].id)
	req := FetchRequest{}
	cur := firstWorldCursor(req, at(time.Minute))
	cur.excluded[w.instances[0].key()] = true
	assert.Equal(t, []string{"1s b"}, stamps(w.page(req, cur, at(time.Minute)).records))
}

// A line looks back for its hole from the exact line a counted Before ends at: a
// line of its moment before that edge is outside the window, the same either way
// the pages go (G21).
func TestTheModelLooksBackFromTheCountedEdge(t *testing.T) {
	t.Parallel()
	w := world{instances: []instance{webInstance("web-1", 0,
		saved(time.Second, "s"), lost(2*time.Second, "l"),
		served(5*time.Second, "r1"), served(5*time.Second, "r2"), served(20*time.Second, "q"),
	)}}
	window := Window{Since: timeAt(10 * time.Second), Before: Padding{Lines: 1}}
	for _, from := range []PageFrom{PageFromFirst, PageFromLast} {
		t.Run(string(from), func(t *testing.T) {
			var records []logline.Record
			for _, p := range w.traverse(t, FetchRequest{Window: window, PageFrom: from, PageSize: 1}, at(time.Minute)) {
				records = append(records, p...)
			}
			assert.ElementsMatch(t, []string{"5s r2", "20s q"}, stamps(records))
			assert.Equal(t, []*logline.Gap{nil, nil}, holesOf(records))
		})
	}
}

// Every fixture instance has an id of its own, whatever its names: a pod recreated
// under its name is another instance (G20, G28).
func TestTheModelsInstancesHaveIDsOfTheirOwn(t *testing.T) {
	t.Parallel()
	assert.NotEqual(t, instanceOf("a-b", "c", "app", 0).id, instanceOf("a", "b-c", "app", 0).id)
	assert.NotEqual(t, webInstance("web-1", 0).id, webInstance("web-1", 0).id)
}

// A clock set back parts lines of one timestamp: each still has a place of its own
// among them, and a read cannot join one whose earlier namesake rotated away (G17,
// G47).
func TestTheModelCountsTiesAClockPartedThem(t *testing.T) {
	t.Parallel()
	in := webInstance("web-1", 0, served(5*time.Second, "a"), served(3*time.Second, "b"), served(5*time.Second, "c"))
	readable := worldLine.readable
	assert.Equal(t, []int{0, 0, 1}, []int{ordinalOf(&in, 0, readable), ordinalOf(&in, 1, readable), ordinalOf(&in, 2, readable)})
	assert.True(t, joins(&in, 2, 1))

	in.lines[0].served = false
	assert.False(t, joins(&in, 2, 1))
}

// A clock set back inside an instance parts its lines in G11's order, and each page
// moves on (G17, G19).
func TestTheModelMovesOnPastAClockSetBack(t *testing.T) {
	t.Parallel()
	w := world{instances: []instance{webInstance("web-1", 0,
		served(5*time.Second, "a"), served(3*time.Second, "b"), served(7*time.Second, "c"),
	)}}
	pages := w.traverse(t, FetchRequest{PageSize: 1}, at(time.Minute))
	assert.Equal(t, [][]string{{"3s b"}, {"5s a"}, {"7s c"}}, pagesOf(pages))
}

// A record's ordinal is its place among its moment's lines as the read numbered it:
// one lost before any read does not count (G47).
func TestTheModelNumbersALineAsItIsRead(t *testing.T) {
	t.Parallel()
	w := world{instances: []instance{webInstance("web-1", 0, lost(time.Second, "x"), served(time.Second, "y"))}}
	p := w.firstPage(FetchRequest{}, at(time.Minute))
	require.Equal(t, []string{"1s y"}, stamps(p.records))
	assert.Equal(t, 0, p.records[0].Ordinal)
	assert.True(t, joins(&w.instances[0], 1, p.records[0].Ordinal))
}

// A container that waits to start again has no current instance: a plain source and
// one with previous both read its last (G20).
func TestTheModelReadsTheLastInstanceOfAWaitingContainer(t *testing.T) {
	t.Parallel()
	for _, previous := range []bool{false, true} {
		for _, restarts := range []int{0, 1} {
			var ins []instance
			for r := range restarts + 1 {
				in := webInstance("web-1", r, served(time.Duration(r)*time.Second, "line"))
				in.previousOnly = previous
				ins = append(ins, in)
			}
			ins[restarts].waiting = true
			p := world{instances: ins}.firstPage(FetchRequest{}, at(time.Minute))
			require.Len(t, p.records, 1, "previous %v, %d restarts", previous, restarts)
			assert.Equal(t, ins[restarts].id, p.records[0].ContainerID)
			assert.False(t, p.records[0].Stream.Previous, "a plain request serves it")
		}
	}
}

// Over a stable world a traversal is one list of lines cut into pages: from either
// end and at any page size it gives the same records, each with the same hole (G18,
// G21).
func TestTheModelTraversesOneListFromEitherEnd(t *testing.T) {
	t.Parallel()
	w := world{instances: []instance{
		webInstance("web-1", 0, saved(time.Second, "a"), lost(2*time.Second, "x"), served(3*time.Second, "b"), served(9*time.Second, "c")),
		webInstance("web-1", 1, lost(4*time.Second, "x"), saved(5*time.Second, "d"), saved(5*time.Second, "e"), lost(6*time.Second, "x"), served(11*time.Second, "f")),
		webInstance("web-2", 0, saved(3*time.Second, "g"), saved(7*time.Second, "h"), lost(8*time.Second, "x"), served(12*time.Second, "i")),
	}}
	now := at(time.Minute)
	for _, window := range []Window{
		{},
		{Since: timeAt(4 * time.Second), Until: timeAt(10 * time.Second), Before: Padding{Lines: 2}, After: Padding{Lines: 1}},
		{Since: timeAt(4 * time.Second), Before: Padding{Span: 2 * time.Second}},
	} {
		for _, grep := range []string{"", "^[bdfi]$"} {
			req := FetchRequest{Window: window, Grep: grep}
			want := w.firstPage(req, now).records
			for size := 1; size <= 3; size++ {
				for _, from := range []PageFrom{PageFromFirst, PageFromLast} {
					req.PageSize, req.PageFrom = size, from
					pages := w.traverse(t, req, now)
					if from == PageFromLast {
						slices.Reverse(pages)
					}
					assert.Equal(t, want, slices.Concat(pages...), "%+v, size %d, from %s", window, size, from)
				}
			}
		}
	}
}

// Padding lines count as lines the caller is given: a hole runs from the padding
// line before it, and the oldest line of a counted Before looks back past the edge
// for its own (G3, G21).
func TestTheModelPutsHolesAmongThePadding(t *testing.T) {
	t.Parallel()
	w := world{instances: []instance{webInstance("web-1", 0,
		saved(time.Second, "o"), lost(2*time.Second, "x"), saved(3*time.Second, "p1"),
		lost(4*time.Second, "x"), served(5*time.Second, "p2"), served(11*time.Second, "r"),
	)}}
	for _, tc := range []struct {
		name   string
		window Window
		want   []*logline.Gap
	}{
		{"from the padding line before", Window{Since: timeAt(10 * time.Second), Before: Padding{Lines: 2}},
			[]*logline.Gap{gapOf(time.Second, 3*time.Second), gapOf(3*time.Second, 5*time.Second), nil}},
		{"past the counted edge", Window{Since: timeAt(10 * time.Second), Before: Padding{Lines: 1}},
			[]*logline.Gap{gapOf(3*time.Second, 5*time.Second), nil}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, holesOf(w.firstPage(FetchRequest{Window: tc.window}, at(time.Minute)).records))
		})
	}
}

// A saved line keeps the ordinal the file stored it at, though a line of its moment
// was lost since; one lost before the read leaves it the first (G11, G47).
func TestTheModelKeepsAStoredOrdinal(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		y    worldLine
		want int
	}{
		{"stored after x", saved(time.Second, "y").storedAt(1), 1},
		{"read after x was lost", saved(time.Second, "y"), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := world{instances: []instance{webInstance("web-1", 0, lost(time.Second, "x"), tc.y)}}
			p := w.firstPage(FetchRequest{}, at(time.Minute))
			require.Len(t, p.records, 1)
			assert.Equal(t, tc.want, p.records[0].Ordinal)
		})
	}
}

// The kubelet serves a suffix of each instance's log: a world with a line it does not
// serve after one it does is no state a log can be in, and the model refuses it.
func TestTheModelRefusesAWorldNoLogCanBeIn(t *testing.T) {
	t.Parallel()
	assert.True(t, webInstance("web-1", 0, saved(0, "a"), lost(time.Second, "x"), served(2*time.Second, "b")).realizable())
	w := world{instances: []instance{webInstance("web-1", 0, served(0, "a"), lost(time.Second, "x"), served(2*time.Second, "b"))}}
	assert.Panics(t, func() { w.firstPage(FetchRequest{}, at(time.Minute)) })
}

// With an open Until and After set, a Since at or after ResolvedAt moves to it: the
// range is empty, Before's span counts back from ResolvedAt, and the first padding
// line looks back from there for its hole (G2, G3, G21).
func TestTheModelMovesALateSinceToResolvedAt(t *testing.T) {
	t.Parallel()
	w := world{instances: []instance{webInstance("web-1", 0,
		saved(8*time.Second, "a"), lost(8500*time.Millisecond, "x"), saved(9*time.Second, "b"), lost(9500*time.Millisecond, "x"), served(10*time.Second, "c"),
	)}}
	since := timeAt(12 * time.Second)
	for _, tc := range []struct {
		name   string
		window Window
		want   []string
		holes  []*logline.Gap
	}{
		{"a span of Before", Window{Since: since, Before: Padding{Span: time.Second}, After: Padding{Lines: 1}},
			[]string{"9s b", "10s c"}, []*logline.Gap{gapOf(8*time.Second, 9*time.Second), gapOf(9*time.Second, 10*time.Second)}},
		{"no Before", Window{Since: since, After: Padding{Lines: 1}},
			[]string{"10s c"}, []*logline.Gap{gapOf(9*time.Second, 10*time.Second)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := w.firstPage(FetchRequest{Window: tc.window}, at(10*time.Second))
			assert.Equal(t, tc.want, stamps(p.records))
			assert.Equal(t, tc.holes, holesOf(p.records))
		})
	}
}

// A line written after a record, which a clock set back stamps before the window,
// hides no hole the record carries (G17, G21).
func TestTheModelLooksBackOnlyAtLinesWrittenBefore(t *testing.T) {
	t.Parallel()
	w := world{instances: []instance{webInstance("web-1", 0,
		saved(time.Second, "a"), lost(2*time.Second, "x"), saved(4*time.Second, "b"), served(0, "c"),
	)}}
	p := w.firstPage(FetchRequest{Since: timeAt(3 * time.Second)}, at(time.Minute))
	require.Equal(t, []string{"4s b"}, stamps(p.records))
	assert.Equal(t, []*logline.Gap{gapOf(time.Second, 4*time.Second)}, holesOf(p.records))
}

// A record's hole runs from the newest line its instance wrote before it that lies
// outside the window on either side: a clock set back can write a line past Until
// before one inside it, and a hole beyond that line is not the record's (G17, G21).
func TestTheModelLooksBackToALineOnEitherSide(t *testing.T) {
	t.Parallel()
	req := FetchRequest{Until: timeAt(2 * time.Second)}
	for _, tc := range []struct {
		name  string
		lines []worldLine
		want  *logline.Gap
	}{
		{"a hole past Until", []worldLine{saved(5*time.Second, "a"), lost(6*time.Second, "x"), saved(7*time.Second, "b"), served(2*time.Second, "c")}, nil},
		{"a hole after the line past Until", []worldLine{
			saved(5*time.Second, "a"), lost(6*time.Second, "x"), saved(7*time.Second, "b"), lost(8*time.Second, "x"), served(2*time.Second, "c"),
		}, gapOf(7*time.Second, 2*time.Second)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := world{instances: []instance{webInstance("web-1", 0, tc.lines...)}}
			for _, from := range []PageFrom{PageFromFirst, PageFromLast} {
				req.PageFrom = from
				p := w.firstPage(req, at(time.Minute))
				require.Equal(t, []string{"2s c"}, stamps(p.records))
				assert.Equal(t, []*logline.Gap{tc.want}, holesOf(p.records), string(from))
			}
		})
	}
}

// Seen starts each instance it names past the caller's line, the way the pages go, and
// every other from the window's edge. Of two entries for one instance the farther
// stands; one outside the range, or for an instance the view does not read, places
// nothing (G33).
func TestTheModelReadsPastTheCallersLines(t *testing.T) {
	t.Parallel()
	w := webWorld()
	web1, web2 := &w.instances[0], &w.instances[1]
	other := webInstance("web-3", 0, served(0, "z"))
	seen := func(in *instance, i int) string { return logline.Encode(lineRef{in, i}.cursor()) }
	// web-1's 10:00:05, named as web-3's: an instance is its names and its id (G20).
	line := lineRef{web1, 1}.cursor()
	line.PodName = "web-3"
	renamed := logline.Encode(line)
	for _, tc := range []struct {
		name string
		req  FetchRequest
		want []string
	}{
		{"from the start", FetchRequest{Seen: []string{seen(web1, 0)}}, []string{"3s c", "5s b", "12s d"}},
		{"from the end", FetchRequest{Seen: []string{seen(web2, 1)}, PageFrom: PageFromLast}, []string{"0s a", "3s c", "5s b"}},
		{"the farther of two", FetchRequest{Seen: []string{seen(web1, 1), seen(web1, 0)}}, []string{"3s c", "12s d"}},
		{"an instance the view does not read", FetchRequest{Seen: []string{seen(&other, 0)}}, []string{"0s a", "3s c", "5s b", "12s d"}},
		{"another pod's name on an instance's id", FetchRequest{Seen: []string{renamed}}, []string{"0s a", "3s c", "5s b", "12s d"}},
		{"outside the range", FetchRequest{Seen: []string{seen(web2, 1)}, Until: timeAt(4 * time.Second)}, []string{"0s a", "3s c"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, [][]string{tc.want}, pagesOf(w.traverse(t, tc.req, at(time.Minute))))
		})
	}
}

// Excluded leaves out every line of each instance it names, on the first page and
// past it. An exclusion is of an instance's names and its id together: one naming
// another pod excludes nothing (G28, G29).
func TestTheModelReadsTheCallersExclusions(t *testing.T) {
	t.Parallel()
	w := webWorld()
	web1, web2 := w.instances[0], w.instances[1]
	renamed := web1
	renamed.PodName = "web-3"
	seen := logline.Encode(lineRef{&w.instances[1], 0}.cursor())
	for _, tc := range []struct {
		name string
		req  FetchRequest
		want [][]string
	}{
		{"one instance", FetchRequest{Excluded: []string{web1.exclusion(refusal.CodeReadFailed)}, PageSize: 1}, [][]string{{"3s c"}, {"12s d"}}},
		{"beside Seen", FetchRequest{Excluded: []string{web1.exclusion(refusal.CodeReadFailed)}, Seen: []string{seen}, Until: timeAt(time.Minute)}, [][]string{{"12s d"}}},
		{"from the end", FetchRequest{Excluded: []string{web2.exclusion(refusal.CodeDenied)}, PageFrom: PageFromLast}, [][]string{{"0s a", "5s b"}}},
		{"another pod's name on an instance's id", FetchRequest{Excluded: []string{renamed.exclusion(refusal.CodeReadFailed)}}, [][]string{{"0s a", "3s c", "5s b", "12s d"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, pagesOf(w.traverse(t, tc.req, at(time.Minute))))
		})
	}
}

// exclusion is the token of an exclusion of in for reason, as a page hands it back.
func (in instance) exclusion(reason refusal.Code) string {
	e := Exclusion{
		Stream:   refusal.Stream{Namespace: in.Namespace, PodName: in.PodName, ContainerName: in.ContainerName},
		Instance: in.id, Reason: reason,
	}
	return e.Encode()
}
