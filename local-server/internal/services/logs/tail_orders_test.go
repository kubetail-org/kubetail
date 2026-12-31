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
	"math"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstest"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// The order tests run a live tail of web-1 and web-2 through TailFromCursor while a
// script made from a seed drives the events its readers meet, in an order the seed
// draws: lines written, web-1's restart, a refusal of either pod's log, web-2 leaving
// the view and joining again or being deleted, the mirror trimming that deletion, the
// mirror holding no nodes for a while, and demands slow to return. The script ends the
// tail one of four ways, then checks every frame the tail sent against what it did.

// orderPod is one pod of an order script.
type orderPod struct {
	name, key, uid string
	// instances are the pod's app instances, in restart order.
	instances []*orderInstance
	// refused is the refusal its running instance's log answers with, nil with none.
	refused *logstest.Denial
	// out is whether its node is out of the view's zones, deleted whether the pod is
	// deleted, and trimmed whether the mirror has forgotten that.
	out, deleted, trimmed bool
	// windows are the stretches of lines it wrote while out of the view.
	windows []outWindow
}

// orderInstance is one instance of a pod's app container.
type orderInstance struct {
	// wrote is the seconds of the lines it wrote, in order.
	wrote []int
	// reasons are the exclusion reasons a refusal it met allows.
	reasons []refusal.Code
	// refused is whether it met a refusal, and deleted whether its pod was deleted
	// while it ran.
	refused, deleted bool
	// mustExclude is whether the script waited for its stream-excluded notice.
	mustExclude bool
}

// healthy is whether every line in wrote must come: the instance met no refusal and
// its pod was not deleted.
func (in *orderInstance) healthy() bool {
	return !in.refused && !in.deleted
}

// outWindow is the lines a pod wrote while out of the view, seconds from up to before
// to, zero while it is out: none of them may come before the frame sent, len(frames)
// as the pod joined again, or ever where it did not.
type outWindow struct {
	from, to, sent int
}

// orderScript is one seeded run of a live tail of web-1 and web-2.
type orderScript struct {
	t        *testing.T
	rng      *rand.Rand
	f        *fakeService
	s        *logstest.Server
	resolves *testutil.Probe[struct{}]
	cancel   context.CancelFunc
	pods     []*orderPod
	// second is the next line's, past 10:00. nodes is whether the mirror holds the
	// nodes.
	second int
	nodes  bool
	steps  []string

	// mu guards frames, closed and err, what the tail sent. news pings for each.
	mu     sync.Mutex
	frames []TailFrame
	closed bool
	err    error
	news   chan struct{}

	// handles is how many times the tail gave back each handle it took.
	handlesMu sync.Mutex
	handles   map[*logsync.Handle]int
}

// orderOutage is how long an order script's tail tries a failing instance: well past
// a try's wait, so only the failure the script made excludes it.
const orderOutage = 2 * time.Second

// orderScope is web-1 and web-2, each named by itself, on the nodes of two zones.
var orderScope = Scope{Sources: web1Web2.Sources, Filters: []ScopeFilter{{Field: FilterZone, Values: []string{"eu-1a", "eu-1b"}}}}

// step records what the script did, for a failure to show.
func (c *orderScript) step(format string, args ...any) {
	c.steps = append(c.steps, fmt.Sprintf(format, args...))
}

// running is p's running instance.
func (p *orderPod) running() *orderInstance {
	return p.instances[len(p.instances)-1]
}

// write has p's running instance write up to most lines, one a second, at least one.
func (c *orderScript) write(p *orderPod, most int) {
	n := 1 + c.rng.IntN(most)
	c.s.Add(p.key, stampedLines(c.next(p, n)...)...)
}

// next is the seconds of p's next n lines, which its running instance has then
// written.
func (c *orderScript) next(p *orderPod, n int) []int {
	seconds := make([]int, n)
	for i := range seconds {
		seconds[i] = c.second
		c.second++
	}
	in := p.running()
	in.wrote = append(in.wrote, seconds...)
	c.step("%s/%d writes %v", p.name, len(p.instances)-1, seconds)
	return seconds
}

// reconcile has the tail resolve its view again.
func (c *orderScript) reconcile() {
	c.t.Helper()
	tell(c.t, c.f.pods, bookmark)
}

// resolved has the tail resolve its view again after change, a change of the mirror,
// and waits for the resolve that reads it. The tail's loop takes nothing else until
// the reconcile that follows has run.
func (c *orderScript) resolved(change func()) {
	c.t.Helper()
	c.f.betweenReadings(func() {
		change()
		c.resolves.Drain()
	})
	c.reconcile()
	select {
	case <-c.resolves.Chan():
	case <-time.After(testutil.Timeout): // coverage:ignore the failsafe arm: reaching it waits out Timeout
		c.t.Fatalf("the tail never resolved its view again\n%s", c)
	}
}

// awaitHealthy waits for every line written by an instance that must send them all,
// of a pod in the view, and answers whether they all came.
func (c *orderScript) awaitHealthy() bool {
	return c.await("every line of the healthy instances", func(frames []TailFrame) bool {
		for _, p := range c.pods {
			if p.out {
				continue
			}
			for i, in := range p.instances {
				if !in.healthy() {
					continue
				}
				if !sentAll(in.wrote, c.sentOf(frames, p, i)) {
					return false
				}
			}
		}
		return true
	})
}

// sentAll is whether every second of want is in got.
func sentAll(want, got []int) bool {
	for _, s := range want {
		if !slices.Contains(got, s) {
			return false
		}
	}
	return true
}

// awaitExcluded waits for the stream-excluded notice of p's running instance.
func (c *orderScript) awaitExcluded(p *orderPod) bool {
	instance := containerID(p.uid, "app", len(p.instances)-1)
	return c.await("the notice of "+instance, func(frames []TailFrame) bool {
		return slices.ContainsFunc(frames, func(f TailFrame) bool {
			return f.Notice != nil && f.Notice.Exclusion != nil && f.Notice.Exclusion.Instance == instance
		})
	})
}

// await waits until done holds of the frames sent, and answers whether it did before
// the tail ended. It fails the test past the failsafe.
func (c *orderScript) await(what string, done func([]TailFrame) bool) bool {
	c.t.Helper()
	timeout := time.After(testutil.Timeout)
	for {
		c.mu.Lock()
		ok, closed := done(c.frames), c.closed
		c.mu.Unlock()
		switch {
		case ok:
			return true
		case closed:
			return false
		}
		select {
		case <-c.news:
		case <-timeout: // coverage:ignore the failsafe arm: reaching it waits out Timeout
			c.t.Fatalf("the tail never sent %s\n%s", what, c)
		}
	}
}

// sentOf is the seconds of the lines frames hold of p's ith instance, in order.
func (c *orderScript) sentOf(frames []TailFrame, p *orderPod, i int) []int {
	id := containerID(p.uid, "app", i)
	var seconds []int
	for _, f := range frames {
		if f.Record != nil && f.Record.ContainerID == id {
			seconds = append(seconds, secondOf(*f.Record))
		}
	}
	return seconds
}

// secondOf is rec's second past 10:00.
func secondOf(rec logline.Record) int {
	return int(rec.Timestamp.Sub(at(0)) / time.Second)
}

// collect takes every frame of frames into the script until they close, then keeps
// how the tail ended.
func (c *orderScript) collect(frames <-chan TailFrame, failed func() error) {
	ping := func() {
		select {
		case c.news <- struct{}{}:
		default:
		}
	}
	for f := range frames {
		c.mu.Lock()
		c.frames = append(c.frames, f)
		c.mu.Unlock()
		ping()
	}
	c.mu.Lock()
	c.closed, c.err = true, failed()
	c.mu.Unlock()
	ping()
}

// String is what the script did and what the tail sent.
func (c *orderScript) String() string {
	var b strings.Builder
	for _, step := range c.steps {
		b.WriteString(step + "\n")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	b.WriteString("sent:")
	for _, f := range c.frames {
		switch {
		case f.Record != nil:
			fmt.Fprintf(&b, " %s@%d", f.Record.ContainerID[len("containerd://"):], secondOf(*f.Record))
			if f.Record.Gap != nil {
				b.WriteString("(hole)")
			}
		case f.Notice != nil && f.Notice.Exclusion != nil:
			e := f.Notice.Exclusion
			fmt.Fprintf(&b, " [%s %s %s: %s]", f.Notice.Code, e.Instance[len("containerd://"):], e.Reason, e.Message)
		case f.Notice != nil:
			fmt.Fprintf(&b, " [%s %s]", f.Notice.Code, f.Notice.Stream.PodName)
		case f.Ended != nil:
			fmt.Fprintf(&b, " [ended %s: %v]", f.Ended.Code, *f.Ended)
		}
	}
	if c.closed {
		fmt.Fprintf(&b, "\nclosed, err %v", c.err)
	}
	return b.String()
}

// pod is the script's pod name.
func (c *orderScript) pod(name string) *orderPod {
	return c.pods[slices.IndexFunc(c.pods, func(p *orderPod) bool { return p.name == name })]
}

// readable is whether p's running instance reads on: in the view, its pod standing and
// its log not refused.
func (p *orderPod) readable() bool {
	return !p.out && !p.deleted && p.refused == nil
}

// anchor is whether some pod but p reads on, so the view keeps a source that can give
// more whatever becomes of p.
func (c *orderScript) anchor(p *orderPod) bool {
	return slices.ContainsFunc(c.pods, func(o *orderPod) bool { return o != p && o.readable() })
}

// refuse has p's running instance's log answer d from now on, its follow cut so its
// next try meets it.
func (c *orderScript) refuse(p *orderPod, d logstest.Denial) {
	in := p.running()
	p.refused, in.refused = &d, true
	reason := refusal.CodeReadFailed
	if d.Code == http.StatusForbidden {
		reason = refusal.CodeDenied
	}
	in.reasons = append(in.reasons, reason)
	c.step("%s/%d's log answers %d (late %v)", p.name, len(p.instances)-1, d.Code, d.Late)
	c.s.SetRefusal(p.key, &d)
	c.s.End(p.key)
}

// denial is a refusal with code, answered at once or, for a failure the kubelet can
// meet once its answer has begun, past the lines: the API server refuses a 403 before
// any line.
func (c *orderScript) denial(code int) logstest.Denial {
	return logstest.Denial{Code: code, Message: "no", Late: code != http.StatusForbidden && c.rng.IntN(2) == 0}
}

// placeNode moves web-2's node into the view's zones or out of them.
func (c *orderScript) placeNode(out bool) {
	zone := "eu-1b"
	if out {
		zone = "eu-1c"
	}
	c.f.store.Apply(c.t, node("node-b", "eu", zone, "linux", "arm64"))
}

// orderAction is one step a script may take, when it can.
type orderAction struct {
	can func() bool
	do  func()
}

// actions is every step the script may take next.
func (c *orderScript) actions() []orderAction {
	web1, web2 := c.pod("web-1"), c.pod("web-2")
	codes := []int{http.StatusForbidden, http.StatusBadRequest, http.StatusServiceUnavailable}
	return []orderAction{
		// Lines written.
		{func() bool { return true }, func() {
			p := c.pods[c.rng.IntN(len(c.pods))]
			if !p.deleted {
				c.write(p, 3)
			}
		}},
		// The tail sends what it must so far.
		{func() bool { return c.nodes }, func() {
			c.step("await the healthy lines")
			c.awaitHealthy()
		}},
		// web-1 restarts once. A refusal of its running log is lifted, so the instance
		// after it reads.
		{func() bool { return len(web1.instances) == 1 && !web1.deleted }, func() {
			if web1.refused != nil {
				c.s.SetRefusal(web1.key, nil)
				c.s.Resume(web1.key)
				web1.refused = nil
			}
			c.second += 2
			web1.instances = append(web1.instances, &orderInstance{})
			c.step("web-1 restarts")
			c.f.store.Apply(c.t, web1At(1))
			c.s.Restart(web1.key, stampedLines(c.next(web1, c.rng.IntN(3))...)...)
			c.reconcile()
		}},
		// A pod's log is refused, at once or past its lines, while the other reads.
		{func() bool {
			return web1.readable() && c.anchor(web1) || web2.readable() && c.anchor(web2)
		}, func() {
			p := web1
			if !web1.readable() || !c.anchor(web1) || web2.readable() && c.anchor(web2) && c.rng.IntN(2) == 0 {
				p = web2
			}
			c.refuse(p, c.denial(codes[c.rng.IntN(len(codes))]))
			if c.nodes && c.rng.IntN(2) == 0 {
				c.step("await %s's exclusion", p.name)
				p.running().mustExclude = true
				c.awaitExcluded(p)
			}
		}},
		// web-2 leaves the view while web-1 reads.
		{func() bool { return c.nodes && !web2.out && !web2.deleted && web1.readable() }, func() {
			c.step("web-2 leaves the view")
			c.resolved(func() { c.placeNode(true) })
			web2.out = true
			web2.windows = append(web2.windows, outWindow{from: c.second, sent: math.MaxInt})
		}},
		// web-2 joins the view again.
		{func() bool { return c.nodes && web2.out && !web2.deleted }, func() {
			c.step("web-2 joins the view again")
			w := &web2.windows[len(web2.windows)-1]
			c.mu.Lock()
			w.to, w.sent = c.second, len(c.frames)
			c.mu.Unlock()
			web2.out = false
			c.placeNode(false)
			c.reconcile()
		}},
		// web-2 is deleted while web-1 reads, the tail told at once or not.
		{func() bool { return !web2.deleted && web1.readable() }, func() {
			c.step("web-2 is deleted")
			c.f.betweenReadings(func() { c.f.store.Delete(c.t, webObjects()[3]) })
			web2.deleted, web2.running().deleted = true, true
			if web2.out {
				w := &web2.windows[len(web2.windows)-1]
				w.to = c.second
			}
			if c.rng.IntN(2) == 0 {
				c.reconcile()
			}
		}},
		// The mirror trims web-2's deletion.
		{func() bool { return web2.deleted && !web2.trimmed }, func() {
			c.step("the mirror trims web-2's deletion")
			web2.trimmed = true
			c.f.betweenReadings(func() { trimDeleted(c.t, c.f, web2.uid) })
			c.reconcile()
		}},
		// The mirror holds no nodes for a while: each resolve retries.
		{func() bool { return c.nodes }, func() {
			c.step("the mirror holds no nodes")
			c.f.betweenReadings(func() {
				for _, n := range webNodes() {
					c.f.store.Delete(c.t, n)
				}
			})
			c.nodes = false
			c.reconcile()
		}},
		{func() bool { return !c.nodes }, c.nodesBack},
	}
}

// nodesBack has the mirror hold the nodes again, node-b in the zone web-2 stands in.
func (c *orderScript) nodesBack() {
	c.step("the mirror holds the nodes again")
	c.f.betweenReadings(func() {
		c.f.store.Apply(c.t, webNodes()[0])
		c.placeNode(c.pod("web-2").out)
	})
	c.nodes = true
	c.reconcile()
}

// orderEnding is how a script ends its tail.
type orderEnding int

const (
	// endCancel cancels the tail.
	endCancel orderEnding = iota
	// endUnauthorized has web-1's log answer 401, which ends the tail.
	endUnauthorized
	// endSpent deletes every pod still standing.
	endSpent
	// endExcluded refuses every pod's log still read.
	endExcluded
)

// end ends the tail the way the seed draws among those the script's state allows.
func (c *orderScript) end() orderEnding {
	web1, web2 := c.pod("web-1"), c.pod("web-2")
	endings := []orderEnding{endCancel}
	// A pod whose deletion the mirror forgot is not gone (G42), so its view never ends
	// spent.
	if !web2.trimmed {
		endings = append(endings, endSpent)
	}
	if web1.readable() {
		endings = append(endings, endUnauthorized)
	}
	if !web2.out && !web2.deleted && !web1.deleted {
		endings = append(endings, endExcluded)
	}
	ending := endings[c.rng.IntN(len(endings))]
	switch ending {
	case endCancel:
		c.step("the tail is cancelled")
		c.cancel()
	case endUnauthorized:
		c.step("web-1's log answers 401")
		c.s.SetRefusal(web1.key, &logstest.Denial{Code: http.StatusUnauthorized, Message: "Unauthorized"})
		c.s.End(web1.key)
	case endSpent:
		c.step("every pod is deleted")
		c.f.betweenReadings(func() {
			if !web1.deleted {
				c.f.store.Delete(c.t, web1At(len(web1.instances)-1))
				web1.deleted, web1.running().deleted = true, true
			}
			if !web2.deleted {
				c.f.store.Delete(c.t, webObjects()[3])
				web2.deleted, web2.running().deleted = true, true
			}
		})
		c.reconcile()
	case endExcluded:
		code := []int{http.StatusForbidden, http.StatusServiceUnavailable}[c.rng.IntN(2)]
		for _, p := range c.pods {
			if p.refused == nil {
				c.refuse(p, c.denial(code))
			}
		}
	}
	return ending
}

// check is what is wrong with what the tail sent, and how it ended, given ending.
func (c *orderScript) check(ending orderEnding) (found problems) {
	c.mu.Lock()
	frames, err := slices.Clone(c.frames), c.err
	c.mu.Unlock()
	if err != nil {
		found.add("the tail ended with an error: %v", err)
	}
	type place struct {
		pod      *orderPod
		instance int
	}
	places := map[string]place{}
	for _, p := range c.pods {
		for i := range p.instances {
			places[containerID(p.uid, "app", i)] = place{p, i}
		}
	}
	// last is the frame of each instance's last line, and notice its stream-excluded
	// notice's, -1 with none. first is the frame of each instance's first line.
	last, first, notice := map[string]int{}, map[string]int{}, map[string]int{}
	sent := map[string][]int{}
	var ended *refusal.Refusal
	var reasons []refusal.Code
	for i, f := range frames {
		if ended != nil {
			found.add("frame %d comes after the ended frame", i)
		}
		switch {
		case f.Record != nil:
			id := f.Record.ContainerID
			pl, ok := places[id]
			if !ok {
				found.add("a line of an unknown instance %s", id)
				continue
			}
			in, second := pl.pod.instances[pl.instance], secondOf(*f.Record)
			got := sent[id]
			if len(got) > 0 && second <= got[len(got)-1] {
				found.add("%s's line %d comes after its line %d", id, second, got[len(got)-1])
			}
			wroteAt := slices.Index(in.wrote, second)
			switch {
			case wroteAt < 0:
				found.add("%s sent a line it did not write, %d", id, second)
			case f.Record.Gap == nil:
				// Every line written before it and not sent is a hole the line carries.
				before := 0
				if len(got) > 0 {
					before = slices.Index(in.wrote, got[len(got)-1]) + 1
				}
				if wroteAt != before {
					found.add("%s skips %v with no hole before %d", id, in.wrote[before:wroteAt], second)
				}
			case in.healthy():
				found.add("%s's line %d carries a hole, %v", id, second, f.Record.Gap)
			}
			if n, ok := notice[id]; ok {
				found.add("%s's line %d comes after its notice at frame %d", id, second, n)
			}
			for _, w := range pl.pod.windows {
				if second >= w.from && (w.to == 0 || second < w.to) && i < w.sent {
					found.add("%s's line %d, written out of the view, comes at frame %d while it is out", id, second, i)
				}
			}
			sent[id] = append(got, second)
			last[id] = i
			if _, ok := first[id]; !ok {
				first[id] = i
			}
		case f.Notice != nil && f.Notice.Code == refusal.CodeStreamExcluded:
			e := f.Notice.Exclusion
			if e == nil {
				found.add("a stream-excluded notice with no exclusion at frame %d", i)
				continue
			}
			pl, ok := places[e.Instance]
			if !ok {
				found.add("an exclusion of an unknown instance %s", e.Instance)
				continue
			}
			if n, ok := notice[e.Instance]; ok {
				found.add("%s is excluded twice, at frames %d and %d", e.Instance, n, i)
			}
			notice[e.Instance] = i
			if in := pl.pod.instances[pl.instance]; !slices.Contains(in.reasons, e.Reason) {
				found.add("%s is excluded as %s, but met %v", e.Instance, e.Reason, in.reasons)
			}
			reasons = append(reasons, e.Reason)
		case f.Notice != nil && f.Notice.Code == refusal.CodeStreamSkipped:
			p := c.pod(f.Notice.Stream.PodName)
			if !slices.ContainsFunc(p.instances, func(in *orderInstance) bool { return !in.healthy() }) && len(p.windows) == 0 {
				found.add("a stream-skipped notice of %s, which met nothing: %s", p.name, f.Notice.Message)
			}
		case f.Notice != nil:
			found.add("an unexpected notice at frame %d: %+v", i, *f.Notice)
		case f.Ended != nil:
			ended = f.Ended
		}
	}
	for _, p := range c.pods {
		for i, in := range p.instances {
			id := containerID(p.uid, "app", i)
			if _, ok := notice[id]; in.mustExclude && !ok {
				found.add("%s is never excluded", id)
			}
			if i == 0 {
				continue
			}
			// Restart order: the instance before sends its lines and its notice first.
			before := containerID(p.uid, "app", i-1)
			if f, ok := first[id]; ok {
				if l, ok := last[before]; ok && l > f {
					found.add("%s's line at frame %d comes after %s's first at frame %d", before, l, id, f)
				}
				if n, ok := notice[before]; ok && n > f {
					found.add("%s's notice at frame %d comes after %s's first line at frame %d", before, n, id, f)
				}
			}
		}
	}
	want := ""
	switch ending {
	case endUnauthorized:
		want = string(refusal.CodeUnauthorized)
	case endSpent:
		want = string(refusal.CodeFinished)
	case endExcluded:
		want = string(refusal.CodeUnauthorized)
		if slices.ContainsFunc(reasons, func(r refusal.Code) bool { return r != refusal.CodeDenied }) {
			want = string(refusal.CodeReadFailed)
		}
	}
	got := ""
	if ended != nil {
		got = string(ended.Code)
	}
	if got != want {
		found.add("the tail ended as %q, want %q", got, want)
	}
	if len(found) > 0 {
		found.add("%s", c)
	}
	return found
}

// gaveBack is whether the tail has given back each handle it took once, and its every
// follow.
func (c *orderScript) gaveBack() bool {
	c.handlesMu.Lock()
	defer c.handlesMu.Unlock()
	for _, n := range c.handles {
		if n != 1 {
			return false
		}
	}
	for _, key := range []string{"prod/web-1/app", "prod/web-1/app/previous", "prod/web-2/app"} {
		if c.s.FollowsOpened(key) != c.s.FollowsClosed(key) {
			return false
		}
	}
	return true
}

// runOrderScript runs the script of seed.
func runOrderScript(t *testing.T, seed uint64) problems {
	rng := rand.New(rand.NewPCG(seed, 7))
	s := newLogServer()
	f := webMirror(t)
	svc, resolves := movingService(t, f, s)
	// A refusal the tail tries again is excluded within orderOutage. No answer comes late
	// but for one the script makes so: a stall under load fails no try.
	svc.set.retry = 5 * time.Millisecond
	svc.set.outageLimit = orderOutage
	svc.set.timing.Retry, svc.set.timing.RetryCap = time.Millisecond, 5*time.Millisecond
	svc.set.timing.AnswerWait = testutil.Timeout
	svc.set.pageTries = logsync.Tries{AnswerWait: testutil.Timeout, StallWait: testutil.Timeout, Waits: []time.Duration{time.Millisecond, time.Millisecond}}
	c := &orderScript{
		t: t, rng: rng, f: f, s: s, resolves: resolves, nodes: true,
		news:    make(chan struct{}, 1),
		handles: map[*logsync.Handle]int{},
		pods: []*orderPod{
			{name: "web-1", key: "prod/web-1/app", uid: "uid-web-1", instances: []*orderInstance{{}}},
			{name: "web-2", key: "prod/web-2/app", uid: "uid-web-2", instances: []*orderInstance{{}}},
		},
	}
	svc.tookHandle = func(h *logsync.Handle) {
		c.handlesMu.Lock()
		defer c.handlesMu.Unlock()
		c.handles[h] = 0
	}
	svc.gaveHandle = func(h *logsync.Handle) {
		c.handlesMu.Lock()
		defer c.handlesMu.Unlock()
		c.handles[h]++
	}
	// Latency injected into the fake to make a race determinate: on some seeds a
	// demand's read returns late, so an exclusion's settle waits for it.
	if late := time.Duration(rng.IntN(3)) * 10 * time.Millisecond; late > 0 {
		c.step("each read but a follow answers %v late", late)
		s.OnRequest = func(n int) {
			s.Mu.Lock()
			follow := s.Queries[n].Get("follow") == "true"
			s.Mu.Unlock()
			if !follow {
				time.Sleep(late)
			}
		}
	}
	for _, p := range c.pods {
		c.s.Add(p.key, stampedLines(c.next(p, 1+rng.IntN(2))...)...)
	}
	ctx, cancel := context.WithCancel(t.Context())
	c.cancel = cancel
	resp, err := svc.TailFromCursor(ctx, "7", TailRequest{Scope: orderScope, Since: timeAt(0)})
	require.NoError(t, err)
	collected := make(chan struct{})
	go func() {
		defer close(collected)
		c.collect(resp.Frames.Frames, resp.Frames.Err)
	}()
	t.Cleanup(func() {
		cancel()
		<-collected
	})
	for _, p := range c.pods {
		c.write(p, 1)
	}
	if !c.awaitHealthy() {
		return problems{"the tail ended before its first live lines\n" + c.String()}
	}

	actions := c.actions()
	for range 3 + rng.IntN(8) {
		var can []orderAction
		for _, a := range actions {
			if a.can() {
				can = append(can, a)
			}
		}
		can[rng.IntN(len(can))].do()
	}
	if !c.nodes {
		c.nodesBack()
	}
	c.step("await the healthy lines")
	if !c.awaitHealthy() {
		return problems{"the tail ended before the script ended it\n" + c.String()}
	}
	ending := c.end()
	select {
	case <-collected:
	case <-time.After(testutil.Timeout): // coverage:ignore the failsafe arm: reaching it waits out Timeout
		t.Fatalf("the tail did not end\n%s", c)
	}
	found := c.check(ending)
	if !assert.Eventually(t, c.gaveBack, testutil.Timeout, time.Millisecond) {
		found.add("the tail did not give back each handle once and every follow: %v\n%s", c.handleCounts(), c)
	}
	return found
}

// handleCounts is how many times the tail gave back each handle it took, in no order.
func (c *orderScript) handleCounts() []int {
	c.handlesMu.Lock()
	defer c.handlesMu.Unlock()
	var counts []int
	for _, n := range c.handles {
		counts = append(counts, n)
	}
	return counts
}

// Whatever order a live tail's readers meet their events in, each container's
// instances are sent in restart order, each instance's lines once and in order, none
// lost that a healthy node still serves; an excluded instance's notice follows its
// lines, names it once with its failure's reason and precedes the next instance's; a
// pod out of the view sends nothing written meanwhile (G39); the tail ends as its
// events call for, and gives back each follow and handle once.
func TestALiveTailsReadersKeepTheirGuaranteesInAnyOrder(t *testing.T) {
	t.Parallel()
	for seed := range uint64(seeds(200)) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			require.Empty(t, runOrderScript(t, seed))
		})
	}
}
