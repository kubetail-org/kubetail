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
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// The seeded tests generate a random world from a seed, read it through a pager and
// check what the pages give against the model (model_test.go). They run against a
// pager built from the model itself (model_pager_test.go), which proves the generator
// and the checks; each check has a test that breaks that pager and expects it to fail.

// pager is what the seeded tests read pages through: the model, or the Service.
type pager interface {
	Fetch(ctx context.Context, id cluster.ClusterID, req FetchRequest) (FetchResponse, error)
}

// answer is one answer of a hookedPager, for its hook to change: page counts the
// answers from 0, sent is the request as the caller sent it, and the records and
// notices are the hook's own.
type answer struct {
	page int
	sent FetchRequest
	*FetchResponse
	err *error
}

// hookedPager runs hooks around its pager's pages: before a request on its way in,
// after each answer. A check's own tests break the pager through them, as a broken
// engine would, and a seeded run checks the file between pages.
type hookedPager struct {
	pager
	before func(*FetchRequest)
	after  func(answer)
	pages  int
}

func (h *hookedPager) Fetch(ctx context.Context, id cluster.ClusterID, req FetchRequest) (FetchResponse, error) {
	sent := req
	if h.before != nil {
		h.before(&req)
	}
	resp, err := h.pager.Fetch(ctx, id, req)
	if h.after != nil {
		resp.Records, resp.Notices = slices.Clone(resp.Records), slices.Clone(resp.Notices)
		h.after(answer{h.pages, sent, &resp, &err})
	}
	h.pages++
	return resp, err
}

// features is what the engine under test builds. The generator makes only what it
// names, so a seeded test never asks the engine for a behaviour no step has built. A
// step that builds one adds it here, with what the generator makes of it.
type features struct {
	several   bool // several containers merged by time, on nodes whose clocks disagree
	backward  bool // pages from the end, and Prev
	live      bool // windows whose end is open or past the clock, and Follow
	span      bool // padding by span
	count     bool // padding by count
	seen      bool // Seen on a first page
	excluded  bool // Excluded on a first page
	restarts  bool // containers that restarted or wait to start again, Previous and deleted pods
	rotations bool // a node rotating a log away, before a traversal and between its pages
}

var everything = features{several: true, backward: true, live: true, span: true, count: true, seen: true, excluded: true, restarts: true, rotations: true}

// built is what the Service's page engine builds, which the seeded runs against it
// generate. Its pages pad by span alone: countedPager (context_test.go) joins counted
// context above them, as Fetch does.
var built = features{several: true, backward: true, live: true, span: true, seen: true, excluded: true, restarts: true, rotations: true}

// seeds is how many worlds a seeded test generates: fewer under -short.
func seeds(full int) int {
	if testing.Short() {
		return full / 10
	}
	return full
}

// gen makes random worlds and requests from one seed, within what is built. Padding,
// Seen, Excluded, restarts and rotations are each drawn from a stream of their own, so
// a seed makes one world but for its restarts and rotations, and one request but for
// its padding, its Seen and its Excluded, whether they are built or not. A restart's
// lines are also moments the request's bounds fall on.
type gen struct {
	*rand.Rand
	built     features
	pad       *rand.Rand
	seen      *rand.Rand
	excluded  *rand.Rand
	restarts  *rand.Rand
	rotations *rand.Rand
}

func newGen(seed uint64, built features) gen {
	return gen{
		rand.New(rand.NewPCG(seed, 0)), built,
		rand.New(rand.NewPCG(seed, 1)), rand.New(rand.NewPCG(seed, 2)), rand.New(rand.NewPCG(seed, 3)),
		rand.New(rand.NewPCG(seed, 4)), rand.New(rand.NewPCG(seed, 5)),
	}
}

// from is g drawing from r.
func (g gen) from(r *rand.Rand) gen {
	g.Rand = r
	return g
}

func (g gen) chance(p float64) bool { return g.Float64() < p }

// message is a short message from a small alphabet, so a grep matches some lines and
// lines repeat; now and then colored or long.
func (g gen) message() string {
	msg := fmt.Sprintf("%c%d", 'a'+g.IntN(4), g.IntN(10))
	switch {
	case g.chance(0.1):
		return "\x1b[31m" + msg + "\x1b[0m"
	case g.chance(0.05):
		return msg + strings.Repeat("x", 200+g.IntN(3000))
	}
	return msg
}

// step is how far a container's next line is stamped past its last: often the same
// moment, often less than a second, now and then seconds.
func (g gen) step() time.Duration {
	switch n := g.IntN(4); n {
	case 0:
		return 0
	case 1, 2:
		return time.Duration(g.Int64N(int64(time.Second)))
	default:
		return time.Duration(1+g.IntN(5)) * time.Second
	}
}

// lines is n lines from start, every one served.
func (g gen) lines(start time.Time, n int) []worldLine {
	out := make([]worldLine, n)
	ts := start
	for i := range out {
		out[i] = worldLine{ts: ts, message: g.message(), served: true}
		ts = ts.Add(g.step())
	}
	return out
}

// stableCase is a world for a stable traversal, the request to page it with and a
// name for the case, which a failure prints.
type stableCase struct {
	name string
	w    world
	req  FetchRequest
	now  time.Time
	// then is the caps the pages after the first ask with, in turn.
	then []FetchRequest
}

// stableCase is a random world and request, or now and then one of the hard cases.
// Nothing in it changes while it is paged.
func (g gen) stableCase() stableCase {
	hard := []func() stableCase{g.identicalLines}
	if g.built.several {
		hard = append(hard, g.grepOverManyContainers)
	}
	if g.chance(0.2) {
		return hard[g.IntN(len(hard))]()
	}

	pods := 1
	if g.built.several {
		pods = 1 + g.IntN(4)
	}
	restarts := g.from(g.restarts)
	var w world
	for p := range pods {
		// A node's clock disagrees with the others by up to five seconds.
		start := at(0)
		if g.built.several {
			start = start.Add(time.Duration(g.Int64N(int64(10*time.Second))) - 5*time.Second)
		}
		namespace := "prod"
		if g.chance(0.1) {
			namespace = "default"
		}
		containers := []string{"app"}
		if g.built.several && g.chance(0.3) {
			containers = append(containers, "sidecar")
		}
		for _, c := range containers {
			n := 1 + g.IntN(8)
			if g.chance(0.1) {
				n = 0 // a silent container
			}
			ins := []instance{instanceOf(namespace, fmt.Sprintf("web-%d", p+1), c, 0, g.lines(start, n)...)}
			if g.built.restarts {
				ins = restarts.history(ins[0])
			}
			w.instances = append(w.instances, ins...)
		}
	}
	if g.built.restarts && restarts.chance(0.2) {
		w.instances = append(w.instances, restarts.deletedPod(w))
	}
	// A clock inside the lines leaves the window live.
	now := at(time.Hour)
	if g.chance(0.2) && g.built.live {
		now = at(time.Duration(g.Int64N(int64(30 * time.Second))))
	}
	return stableCase{name: "random", w: w, req: g.request(w), now: now, then: g.then()}
}

// history is first and the instances its container ran after it, most often none: one
// or two, each writing on from the last line before it. Now and then the container
// waits to start again after the last, or its source reads the previous instance alone
// (G20).
func (g gen) history(first instance) []instance {
	ins := []instance{first}
	if g.chance(0.7) {
		return ins
	}
	start := at(0)
	for n := range 1 + g.IntN(2) {
		if last := ins[n].lines; len(last) > 0 {
			start = last[len(last)-1].ts.Add(g.step())
		}
		ins = append(ins, instanceOf(first.Namespace, first.PodName, first.ContainerName, n+1, g.lines(start, g.IntN(6))...))
	}
	ins[len(ins)-1].waiting = g.chance(0.2)
	if g.chance(0.3) {
		for i := range ins {
			ins[i].previousOnly = true
		}
	}
	return ins
}

// deletedPod is the app container of a deleted pod, with lines the file holds and no
// view reads: a pod of a name of its own, or of the name of one of w's pods (G20).
func (g gen) deletedPod(w world) instance {
	namespace, name := "prod", "web-9"
	if g.chance(0.5) {
		living := w.instances[g.IntN(len(w.instances))]
		namespace, name = living.Namespace, living.PodName
	}
	gone := instanceOf(namespace, name, "app", 0, g.lines(at(0), 1+g.IntN(4))...)
	gone.podGone = true
	return gone
}

// changingCase is a stable case whose world changes while it is paged: the node
// rotates a log away between two pages (rotations). With rotations built, the node
// has also rotated some logs before the first page, after an earlier view saved part
// of them, so a page meets a lost gap or a replaced timestamp where it reads on from
// what the file holds (G21, G47).
type changingCase struct {
	stableCase
	rotations []rotation
}

// rotation is the node rotating away the oldest lines of the log of the case's
// instance in, once page has been read: every line before keep is served no more.
type rotation struct {
	page, in, keep int
}

// rotated is whether the node rotates any log of c's world, before or while it is
// paged.
func (c changingCase) rotated() bool {
	return len(c.rotations) > 0 || slices.ContainsFunc(c.w.instances, func(in instance) bool {
		return slices.ContainsFunc(in.lines, func(l worldLine) bool { return !l.served })
	})
}

// changingCase is a random case from stableCase, its request with no counted padding,
// Seen or Excluded: which lines a count or a placed instance owes is a property of a
// stable world. Each line's message is its own, so no join by position alone takes one
// line for another (G48).
func (g gen) changingCase() changingCase {
	c := changingCase{stableCase: g.stableCase()}
	if !g.built.rotations || c.name != "random" {
		return c
	}
	c.req.Before.Lines, c.req.After.Lines, c.req.Seen, c.req.Excluded = 0, 0, nil, nil
	r := g.from(g.rotations)
	for i := range c.w.instances {
		in := &c.w.instances[i]
		for j := range in.lines {
			in.lines[j].message += fmt.Sprintf(" %d", j)
		}
		if len(in.lines) > 1 && r.chance(0.4) {
			r.rotateEarlier(in)
		}
	}
	read := c.w.read(nil)
	for range r.IntN(3) {
		if len(read) == 0 {
			break
		}
		in := read[r.IntN(len(read))]
		first := slices.IndexFunc(in.lines, func(l worldLine) bool { return l.served })
		if first < 0 || first >= len(in.lines)-1 {
			continue
		}
		i := slices.IndexFunc(c.w.instances, func(o instance) bool { return o.id == in.id })
		c.rotations = append(c.rotations, rotation{page: r.IntN(3), in: i, keep: first + 1 + r.IntN(len(in.lines)-1-first)})
	}
	return c
}

// rotateEarlier is in after the node rotated its log away before the first page: its
// lines before a random one are served no more, often inside a moment. An earlier view
// may have saved a run of them, and of the lines after.
func (g gen) rotateEarlier(in *instance) {
	keep := 1 + g.IntN(len(in.lines)-1)
	for j := range keep {
		in.lines[j].served = false
	}
	if g.chance(0.3) {
		return
	}
	from := g.IntN(keep)
	for j := from; j < from+1+g.IntN(len(in.lines)-from); j++ {
		in.lines[j].saved = true
	}
}

// identicalLines is 500 identical lines at one moment, paged one by one (G11, G18).
func (g gen) identicalLines() stableCase {
	lines := make([]worldLine, 500)
	for i := range lines {
		lines[i] = served(10*time.Second, "same")
	}
	req := FetchRequest{PageFrom: PageFromFirst, PageSize: 1}
	if !g.built.live {
		req.Until = timeAt(30 * time.Minute)
	}
	if g.built.backward && g.chance(0.5) {
		req.PageFrom = PageFromLast
	}
	then := g.then()
	for k := range then {
		then[k].PageSize = 1
	}
	return stableCase{name: "500 identical lines at one moment", w: world{instances: []instance{webInstance("web-1", 0, lines...)}}, req: req, now: at(time.Hour), then: then}
}

// grepOverManyContainers is a grep that matches nothing over 100 containers (G19).
func (g gen) grepOverManyContainers() stableCase {
	var w world
	for p := range 100 {
		w.instances = append(w.instances, webInstance(fmt.Sprintf("web-%d", p+1), 0, g.lines(at(time.Duration(p)*time.Second), 1+g.IntN(3))...))
	}
	req := g.request(w)
	req.Grep = "^nothing$"
	return stableCase{name: "a grep that matches nothing over 100 containers", w: w, req: req, now: at(time.Hour), then: g.then()}
}

// request is a random first page of w: a window whose bounds fall on its lines or
// between them, a grep, either end and small caps.
func (g gen) request(w world) FetchRequest {
	var stamps []time.Time
	for _, in := range w.instances {
		for _, l := range in.lines {
			stamps = append(stamps, l.ts)
		}
	}
	bound := func() *time.Time {
		if len(stamps) == 0 || g.chance(0.4) {
			return nil
		}
		ts := stamps[g.IntN(len(stamps))]
		if g.chance(0.5) {
			ts = ts.Add(time.Duration(g.Int64N(int64(time.Second))) - time.Second/2)
		}
		return &ts
	}
	req := FetchRequest{PageFrom: PageFromFirst}
	req.Since, req.Until = bound(), bound()
	if req.Since != nil && req.Until != nil && req.Since.After(*req.Until) {
		req.Since, req.Until = req.Until, req.Since
	}
	// Every line is stamped within minutes of 10:00, and the clock is an hour past it.
	if req.Until == nil && !g.built.live {
		req.Until = timeAt(30 * time.Minute)
	}
	if g.chance(0.3) {
		req.Grep = []string{"^a", "[bc]", "^d1", "^zz"}[g.IntN(4)]
	}
	var excluded map[InstanceKey]bool
	if g.built.excluded && g.excluded.Float64() < 0.2 {
		excluded = g.exclusions(w)
	}
	// Never Before an open Since: its page says empty-padding (G4), and the checks take
	// no notice but a byte cap's.
	if g.built.span && req.Since != nil && g.pad.Float64() < 0.3 {
		req.Before = g.padding(5)
	}
	// A counted After that the lines past Until do not fill keeps the window live (G5):
	// an excluded instance's lines fill none of it.
	if g.built.span && (req.Until != nil || g.built.live) && g.pad.Float64() < 0.3 {
		most := 5
		if !g.built.live {
			most = min(most, w.linesAfter(*req.Until, excluded))
		}
		req.After = g.padding(most)
	}
	if g.built.backward && g.chance(0.5) {
		req.PageFrom = PageFromLast
	}
	// Seen goes with a first page with no padding (G33).
	if g.built.seen && req.Before == (Padding{}) && req.After == (Padding{}) && g.seen.Float64() < 0.3 {
		req.Seen = g.seenLines(w)
	}
	for _, in := range w.instances {
		if excluded[in.key()] {
			req.Excluded = append(req.Excluded, in.exclusion(g.exclusionReason()))
		}
	}
	g.caps(&req)
	return req
}

// exclusions is about a third of the instances w's view reads, never every one: a view
// whose every instance is excluded is an error (G35).
func (g gen) exclusions(w world) map[InstanceKey]bool {
	out := map[InstanceKey]bool{}
	read := w.read(nil)
	for _, in := range read {
		if g.excluded.Float64() < 0.3 {
			out[in.key()] = true
		}
	}
	if len(out) == len(read) {
		return nil
	}
	return out
}

// exclusionReason is read-failed or denied, at even odds.
func (g gen) exclusionReason() refusal.Code {
	if g.excluded.Float64() < 0.5 {
		return refusal.CodeDenied
	}
	return refusal.CodeReadFailed
}

// seenLines is a Seen entry for about half of w's instances, each a line of the
// instance in or outside the window, and now and then a second for one instance, of
// which the farther stands (G33).
func (g gen) seenLines(w world) []string {
	var out []string
	for i := range w.instances {
		in := &w.instances[i]
		if len(in.lines) == 0 || g.seen.Float64() < 0.5 {
			continue
		}
		n := 1
		if g.seen.Float64() < 0.2 {
			n = 2
		}
		for range n {
			out = append(out, logline.Encode(lineRef{in, g.seen.IntN(len(in.lines))}.cursor()))
		}
	}
	return out
}

// padding is a count of up to most lines, where counts are built and most is one or
// more, or else a span.
func (g gen) padding(most int) Padding {
	if g.built.count && most > 0 && g.pad.Float64() < 0.5 {
		return Padding{Lines: 1 + g.pad.IntN(most)}
	}
	return Padding{Span: g.span()}
}

// linesAfter is how many lines of every instance the view reads, but those excluded,
// are stamped after t.
func (w world) linesAfter(t time.Time, excluded map[InstanceKey]bool) int {
	n := 0
	for _, in := range w.read(excluded) {
		for _, l := range in.lines {
			if l.readable() && l.ts.After(t) {
				n++
			}
		}
	}
	return n
}

// span is a span of padding of up to five seconds: often across a line or two, now and
// then to a line's very moment.
func (g gen) span() time.Duration {
	if g.pad.Float64() < 0.2 {
		return time.Duration(1+g.pad.IntN(5)) * time.Second
	}
	return 1 + time.Duration(g.pad.Int64N(int64(5*time.Second)))
}

// then is the caps of three pages after a first.
func (g gen) then() []FetchRequest {
	then := make([]FetchRequest, 3)
	for k := range then {
		g.caps(&then[k])
	}
	return then
}

// caps gives req caps of its own: a page's caps are its request's, never its
// cursor's (G2).
func (g gen) caps(req *FetchRequest) {
	req.PageSize, req.MaxPageBytes = 0, 0
	if g.chance(0.8) {
		req.PageSize = 1 + g.IntN(5)
	}
	if g.chance(0.2) {
		req.MaxPageBytes = 1 + g.IntN(64)
	}
}

// problems is what a seeded check found wrong, in words a failure prints.
type problems []string

func (p *problems) add(format string, args ...any) {
	*p = append(*p, fmt.Sprintf(format, args...))
}

// has is whether p holds a problem that contains one of subs.
func (p problems) has(subs ...string) bool {
	return slices.ContainsFunc(p, func(f string) bool {
		return slices.ContainsFunc(subs, func(sub string) bool { return strings.Contains(f, sub) })
	})
}

// checkRan checks the request a page says it ran: view's window and grep, and req's
// caps with their defaults filled (G2). It checks that the page is resolved at
// resolvedAt, the clock when its view's first page ran, and that its notices are a
// list.
func checkRan(view, req FetchRequest, resolvedAt time.Time, resp FetchResponse, found *problems) {
	if !resp.ResolvedAt.Equal(resolvedAt) || !windowsEqual(resp.Request.Window, view.Window) {
		found.add("a page is resolved at %v over %+v, want %v over %+v (G2)", resp.ResolvedAt, resp.Request.Window, resolvedAt, view.Window)
	}
	ran := resp.Request
	if ran.Grep != view.Grep {
		found.add("a page ran with the grep %q, want the view's, %q (G6)", ran.Grep, view.Grep)
	}
	if ran.PageSize != capOf(req.PageSize, DefaultPageSize, MaxPageSize) || ran.MaxPageBytes != capOf(req.MaxPageBytes, MaxPageBytesCap, MaxPageBytesCap) {
		found.add("a page ran as %d lines and %d bytes: its request's caps filled are otherwise (G2)", ran.PageSize, ran.MaxPageBytes)
	}
	if resp.Notices == nil {
		found.add("a page's notices are nil")
	}
}

// capOf is a request's cap n as its page runs it: byDefault for none, and most at
// most. The checks fill a cap here, apart from the pager they judge.
func capOf(n, byDefault, most int) int { return min(cmp.Or(n, byDefault), most) }

// windowsEqual is whether two windows are one: the same moments and padding.
func windowsEqual(a, b Window) bool {
	same := func(x, y *time.Time) bool { return (x == nil) == (y == nil) && (x == nil || x.Equal(*y)) }
	return same(a.Since, b.Since) && same(a.Until, b.Until) && a.Before == b.Before && a.After == b.After
}

// checkCaps checks one page against req's caps: no more lines than its size, and
// messages that sum to no more than its byte cap but for a first line alone over it,
// which a page-byte-limit-exceeded notice says (G9). No other notice is owed over
// stable history but padding-short and a padding's loud second, which the traversal
// checks (G3, G4).
func checkCaps(req FetchRequest, resp FetchResponse, found *problems) {
	size, most := capOf(req.PageSize, DefaultPageSize, MaxPageSize), capOf(req.MaxPageBytes, MaxPageBytesCap, MaxPageBytesCap)
	if len(resp.Records) > size {
		found.add("a page holds %d lines, over its size %d", len(resp.Records), size)
	}
	bytes := 0
	for _, r := range resp.Records {
		bytes += len(r.Message)
	}
	if len(resp.Records) > 1 && bytes > most {
		found.add("a page's messages sum to %d bytes, over its cap %d (G9)", bytes, most)
	}
	over, said := len(resp.Records) == 1 && bytes > most, 0
	for _, n := range resp.Notices {
		if n.Code == refusal.CodePaddingShort || paddingCutBy(n) {
			continue
		}
		if n.Code != refusal.CodePageByteLimitExceeded {
			found.add("a page says %s: %s", n.Code, n.Message)
			continue
		}
		said++
	}
	if said > 1 || over != (said == 1) {
		found.add("a page whose first line is over the byte cap %v says so %d times (G9)", over, said)
	}
}

// describe is r in a few words, for a failure.
func describe(r logline.Record) string {
	msg := r.Message
	if len(msg) > 12 {
		msg = msg[:12] + "…"
	}
	return fmt.Sprintf("%s/%s %s #%d %q (%s)", r.Stream.PodName, r.Stream.ContainerName, r.Timestamp.Sub(at(0)), r.Ordinal, msg, r.ContainerID)
}

// String is w in a few lines, for a failure: each instance and the stamps of its
// lines.
func (w world) String() string {
	var b strings.Builder
	for _, in := range w.instances {
		fmt.Fprintf(&b, "%s/%s/%s %s:", in.Namespace, in.PodName, in.ContainerName, in.id)
		for _, l := range in.lines {
			fmt.Fprintf(&b, " %s", l.ts.Sub(at(0)))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// sameRecords compares the records a traversal gave with the ones the model owes it,
// and names the first that differs. Place is the engine's to set, and the model
// leaves it out.
func sameRecords(got, want []logline.Record, found *problems) {
	for i := range max(len(got), len(want)) {
		switch {
		case i >= len(got):
			found.add("the traversal ends after %d records, before %s", len(got), describe(want[i]))
		case i >= len(want):
			found.add("the traversal gives %s past the last line it owes", describe(got[i]))
		case !recordsEqual(got[i], want[i]):
			found.add("record %d is %s, hole %v; want %s, hole %v", i, describe(got[i]), got[i].Gap, describe(want[i]), want[i].Gap)
		default:
			continue
		}
		return
	}
}

func recordsEqual(a, b logline.Record) bool {
	return gapsEqual(a.Gap, b.Gap) && a.Timestamp.Equal(b.Timestamp) && a.Message == b.Message && a.Stream == b.Stream &&
		a.ContainerID == b.ContainerID && a.Ordinal == b.Ordinal && a.TruncatedBytes == b.TruncatedBytes
}

// gapsEqual is whether a and b are one hole, or both none.
func gapsEqual(a, b *logline.Gap) bool {
	return (a == nil) == (b == nil) && (a == nil || a.After.Equal(b.After) && a.Before.Equal(b.Before))
}
