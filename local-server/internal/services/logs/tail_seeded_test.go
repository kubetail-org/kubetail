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
	"maps"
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
	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstest"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logsync"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// The seeded view tests run a live tail of web-1's and web-2's app containers through
// TailFromCursor while a script made from a seed has them write, restart, fail, leave
// the view and come back, and be deleted, and check what the tail sent against what
// the script did. Each step waits for the tail where what it owes is settled, so that
// what the script knows is what the tail knows.

// twoPodsScope reads the app container of the pods web-1 and web-2, on the nodes of the
// zones they run in: a node moved to eu-1c takes its pod out of the view.
var twoPodsScope = Scope{
	Sources: []ScopeSource{
		{Namespace: "prod", Kind: SourcePod, Name: "web-1", Containers: []string{"app"}},
		{Namespace: "prod", Kind: SourcePod, Name: "web-2", Containers: []string{"app"}},
	},
	Filters: []ScopeFilter{{Field: FilterZone, Values: []string{"eu-1a", "eu-1b"}}},
}

// scriptPod is what the script did to one pod of the view.
type scriptPod struct {
	name, uid string
	// wrote is the seconds each instance wrote that the node still serves, in restart
	// order, and starts the second each started in. Only web-1 restarts.
	wrote  [][]int
	starts []int
	// out is a pod whose node the script moved out of the view's zones, and left the
	// lines each instance had written once the tail let go of it: the tail sends no
	// more of them until the pod is back, nor when it is deleted out of the view.
	out  bool
	left map[int]int
	// holeAt is the second of the line of each instance, by its index, that follows the
	// lines a rotation dropped while the pod was out, and dropped those lines. The tail
	// lets go of a follow a grace after the pod leaves, so the file may hold some of
	// them, which the tail then sends. The line carries the hole of the rest.
	holeAt  map[int]int
	dropped map[int][]int
	// deleted is a deleted pod, and trimmed one whose deletion the mirror forgot since.
	// saved is how many lines of each instance, by its index, the file held as the pod
	// was deleted: the tail sends them all.
	deleted, trimmed bool
	saved            map[int]int
	// excluded is the reason of each instance the tail must have excluded, by its
	// index.
	excluded map[int]refusal.Code
	// pending is a 403 the pod left the view with, which its rejoin meets.
	pending bool
}

// key is the pod's app container, as the log server keys it.
func (p *scriptPod) key() string { return "prod/" + p.name + "/app" }

// instance is the key of the pod's ith instance of app.
func (p *scriptPod) instance(i int) InstanceKey { return appInstance(p.name, i) }

// current is the index of the instance the pod runs.
func (p *scriptPod) current() int { return len(p.wrote) - 1 }

// body is the pod as the mirror holds it now.
func (p *scriptPod) body() map[string]any {
	if p.name == "web-1" {
		return web1Started(p.starts)
	}
	return webPod(p.name, "node-b", container{name: "app"}, container{name: "istio-proxy"})
}

// nodeIn is the pod's node in zone.
func (p *scriptPod) nodeIn(zone string) map[string]any {
	if p.name == "web-1" {
		return node("node-a", "eu", zone, "linux", "amd64")
	}
	return node("node-b", "eu", zone, "linux", "arm64")
}

// node is the pod's node as the mirror holds it now.
func (p *scriptPod) node() map[string]any {
	if p.out {
		return p.nodeIn("eu-1c")
	}
	if p.name == "web-1" {
		return p.nodeIn("eu-1a")
	}
	return p.nodeIn("eu-1b")
}

// owed is whether the tail owes every line instance i of p wrote by now: the pod
// stands in the view, and the instance is neither excluded nor about to be. The
// instances before the previous one were sent whole before the restart that dropped
// them.
func (p *scriptPod) owed(i int) bool {
	_, excluded := p.excluded[i]
	return !p.deleted && !p.out && !p.pending && !excluded && i >= p.current()-1
}

// lines is what instance i of p owes, given got, what the tail sent of it: the lines
// it wrote, and as many of those a rotation dropped as the tail sent. A follow reads
// in order, so the file holds the first of them, if any.
func (p *scriptPod) lines(i int, got []int) []int {
	dropped := p.dropped[i]
	held := len(slices.DeleteFunc(slices.Clone(dropped), func(s int) bool { return !slices.Contains(got, s) }))
	want := append(slices.Clone(p.wrote[i]), dropped[:held]...)
	slices.Sort(want)
	return want
}

// spent is whether nothing more can come of p: it is deleted, and the mirror still
// records it, or the instance it runs is excluded. An exclusion spends nothing while
// p is out of the view: the tail drops the sources of a reader it does not read, and
// waits for p to come back.
func (p *scriptPod) spent() bool {
	_, excluded := p.excluded[p.current()]
	return (p.deleted && !p.trimmed) || (!p.deleted && !p.out && excluded)
}

// viewScript is one seeded run of a live tail of web-1 and web-2.
type viewScript struct {
	t   *testing.T
	rng *rand.Rand
	f   *fakeService
	s   *logstest.Server
	// file is the tail's log file, for the script to read what it holds.
	file *logstore.Store
	// resolves fires as each of the tail's resolves reads the mirror.
	resolves *testutil.Probe[struct{}]
	pods     []*scriptPod
	// second is the next line's, past 10:00.
	second int
	// noNodes is whether the script took every node from the mirror.
	noNodes bool
	// recovers is whether a 5xx the script sets is lifted before the tail's outage
	// limit, which is drawn with it.
	recovers bool
	// cancel cancels the tail, and done closes once it has ended.
	cancel func()
	done   <-chan struct{}
	// news pings as a frame comes or the tail ends, and parked as a refused answer
	// waits at its gate.
	news, parked chan struct{}
	steps        []string
	// found is what the script found wrong as it ran.
	found problems

	// mu guards what the fake and the tail's goroutines write below.
	mu sync.Mutex
	// late is the delay of each refused answer, by key, gates what holds each until the
	// tail lets go of its pod, and refusals how many the node answered.
	late      map[string]time.Duration
	gates     map[string]*refusalGate
	refusals  map[string]int
	gateStuck bool
	// frames is what the tail sent, in order, and closed whether it ended, with err its
	// error.
	frames []TailFrame
	closed bool
	err    error
	// taken is the row of each handle the tail took, and released how often it gave
	// back each. follows and followsReleased are the same of its follows.
	taken           map[*logsync.Handle]int64
	released        map[*logsync.Handle]int
	follows         map[*logsync.Following]int64
	followsReleased map[*logsync.Following]int
}

// refusalGate holds the refused answers of a pod until the tail gives back the follow
// of its running instance.
type refusalGate struct {
	rows map[int64]bool
	open chan struct{}
}

// step records what the script did, for a failure to show.
func (c *viewScript) step(format string, args ...any) {
	c.steps = append(c.steps, fmt.Sprintf(format, args...))
}

// snapshot is what the tail sent so far, and whether it ended.
func (c *viewScript) snapshot() ([]TailFrame, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.frames), c.closed, c.err
}

// until waits for cond over what the tail sent, failing the test if the tail ends
// first or sends nothing more for the failsafe's time.
func (c *viewScript) until(what string, cond func(frames []TailFrame) bool) {
	c.t.Helper()
	for {
		frames, closed, err := c.snapshot()
		if cond(frames) {
			return
		}
		if closed {
			c.t.Fatalf("the tail ended while the script waited for %s: %v\n%s", what, err, c)
		}
		select {
		case <-c.news:
		case <-time.After(testutil.Timeout): // coverage:ignore the failsafe arm: reaching it waits out Timeout
			c.t.Fatalf("the tail never sent %s\n%s", what, c)
		}
	}
}

// tell sends frame on a watch's channel, ch, unless the tail has ended.
func (c *viewScript) tell(ch chan<- cluster.ClusterCachedDataObjectCollectionWatchFrame, frame cluster.ClusterCachedDataObjectCollectionWatchFrame) {
	c.t.Helper()
	select {
	case ch <- frame:
	case <-c.done:
	case <-time.After(testutil.Timeout): // coverage:ignore the failsafe arm: reaching it waits out Timeout
		c.t.Fatalf("no watch took the frame\n%s", c)
	}
}

// awaitResolve waits for the tail's next resolve to read the mirror, unless the tail
// has ended.
func (c *viewScript) awaitResolve(what string) {
	c.t.Helper()
	select {
	case <-c.resolves.Chan():
	case <-c.done:
	case <-time.After(testutil.Timeout): // coverage:ignore the failsafe arm: reaching it waits out Timeout
		c.t.Fatalf("the tail never resolved its view %s\n%s", what, c)
	}
}

// ServeHTTP serves the log server's answer to r, holding a refused one as the script
// asks (answerRefused).
func (c *viewScript) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	key := ""
	if len(parts) == 7 && r.URL.Query().Get("previous") != "true" {
		key = parts[3] + "/" + parts[5] + "/" + r.URL.Query().Get("container")
	}
	c.s.ServeHTTP(refusedAnswer{ResponseWriter: w, c: c, key: key}, r)
}

// refusedAnswer is a response whose refusal the script holds before it goes.
type refusedAnswer struct {
	http.ResponseWriter
	c   *viewScript
	key string
}

func (a refusedAnswer) WriteHeader(code int) {
	if code >= http.StatusBadRequest {
		a.c.answerRefused(a.key)
	}
	a.ResponseWriter.WriteHeader(code)
}

func (a refusedAnswer) Flush() { a.ResponseWriter.(http.Flusher).Flush() }

// answerRefused holds a refused answer of key: at its gate until the gate opens, then
// for its delay. The node has decided the refusal by then, so a lift that comes while
// the answer waits does not turn it into a success.
func (c *viewScript) answerRefused(key string) {
	c.mu.Lock()
	gate, late := c.gates[key], c.late[key]
	c.mu.Unlock()
	if gate != nil {
		select {
		case c.parked <- struct{}{}:
		default:
		}
		select {
		case <-gate.open:
		case <-time.After(testutil.Timeout): // coverage:ignore the failsafe arm: reaching it waits out Timeout
			c.mu.Lock()
			c.gateStuck = true
			c.mu.Unlock()
		}
	}
	// Latency injected into the fake to make a race determinate: a refused answer comes
	// late, so the tail meets it after what the script does next.
	time.Sleep(late)
	c.mu.Lock()
	c.refusals[key]++
	c.mu.Unlock()
}

// refused is how many refusals the node answered for p.
func (c *viewScript) refused(p *scriptPod) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.refusals[p.key()]
}

// rowsOf is the file's row of each of p's instances, by its runtime id.
func (c *viewScript) rowsOf(p *scriptPod) map[string]int64 {
	return rowsOf(c.t, c.f, "prod", p.name)
}

// saved is how many lines of p's instance i the file holds.
func (c *viewScript) saved(p *scriptPod, i int) int {
	row, ok := c.rowsOf(p)[p.instance(i).ContainerID]
	if !ok {
		return 0
	}
	n := 0
	require.NoError(c.t, c.file.Read(c.t.Context(), func(rd logstore.Reader) error {
		return rd.Lines(row, logstore.Newest, logstore.Oldest, func(logstore.Line) bool {
			n++
			return true
		})
	}))
	return n
}

// write has p's running instance write up to most lines, one a second, and at times
// waits for the tail to send them.
func (c *viewScript) write(p *scriptPod, most int) {
	n := c.rng.IntN(most + 1)
	if n == 0 {
		return
	}
	c.s.Add(p.key(), stampedLines(c.next(p, n)...)...)
	if c.rng.IntN(2) == 0 {
		c.awaitOwed("what " + p.name + " wrote")
	}
}

// next is the seconds of p's running instance's next n lines, which it has then
// written.
func (c *viewScript) next(p *scriptPod, n int) []int {
	seconds := make([]int, n)
	for i := range seconds {
		seconds[i] = c.second
		c.second++
	}
	at := p.current()
	p.wrote[at] = append(p.wrote[at], seconds...)
	c.step("%s instance %d writes %v", p.name, at, seconds)
	return seconds
}

// awaitOwed waits until the tail has sent every line it owes now (scriptPod.owed). No
// reader takes a turn while the view has no nodes to resolve against, so the script
// waits only while it has.
func (c *viewScript) awaitOwed(what string) {
	c.t.Helper()
	if c.noNodes {
		return
	}
	c.until(what, func(frames []TailFrame) bool {
		records := recordsOfFrames(frames)
		for _, p := range c.pods {
			for i := range p.wrote {
				got := secondsOfInstance(records, p.instance(i))
				if p.owed(i) && len(got) < len(p.lines(i, got)) {
					return false
				}
			}
		}
		return true
	})
}

// restart has web-1 run its next instance, which writes up to two lines at once. The
// node keeps one previous log, so the tail first has every line it owes: a later step
// builds the notice for a log the node no longer serves. The mirror shows the restart
// as the node makes it, as restartScript's does when no read can tell the instances
// apart.
func (c *viewScript) restart(p *scriptPod) {
	c.awaitOwed("the lines the node is about to drop")
	c.second += 2
	p.starts = append(p.starts, c.second)
	p.wrote = append(p.wrote, nil)
	c.step("%s restarts into instance %d", p.name, p.current())
	lines := stampedLines(c.next(p, c.rng.IntN(3))...)
	c.s.RestartAfter(p.key(), func() { c.f.store.Apply(c.t, p.body()) }, lines...)
	c.tell(c.f.pods, bookmark)
	c.tell(c.f.pods, podFrame(cluster.CollectionWatchFrameModified, p.name))
}

// refuse has the node refuse p's running instance with status, its answers delayed or
// not, and ends the follow that reads it, whose next try meets the refusal. A 403
// excludes the instance at once; a 5xx does once the tail's outage limit runs out,
// unless the script lifts it after two refusals; a 401 ends the tail. Now and then p
// leaves the view with its 403 in flight, held until the tail lets go of p: its rejoin
// meets it.
func (c *viewScript) refuse(p *scriptPod, status int) {
	// Only an instance that reads on a follow leaves with its 403: a join's follow would
	// wait at the gate for its own answer.
	pending := status == http.StatusForbidden && c.rng.IntN(3) == 0 && len(p.wrote[p.current()]) > 0
	if pending {
		c.awaitOwed("the lines before " + p.name + "'s 403")
	}
	if !pending && c.rng.IntN(2) == 0 {
		c.mu.Lock()
		c.late[p.key()] = time.Duration(1+c.rng.IntN(3)) * 10 * time.Millisecond
		c.mu.Unlock()
	}
	if pending {
		// Only the running instance's: a follow of the one before given back meanwhile
		// would let a join's late 403 exclude the instance that left (excludeLeft).
		rows := map[int64]bool{c.rowsOf(p)[p.instance(p.current()).ContainerID]: true}
		c.mu.Lock()
		c.gates[p.key()] = &refusalGate{rows: rows, open: make(chan struct{})}
		c.mu.Unlock()
	}
	c.step("the node refuses %s's instance %d with a %d", p.name, p.current(), status)
	c.s.SetRefusal(p.key(), &logstest.Denial{Code: status, Message: http.StatusText(status)})
	refused := c.refused(p)
	c.s.End(p.key())
	i := p.current()
	switch {
	case status == http.StatusUnauthorized:
		return
	case pending:
		select {
		case <-c.parked:
		case <-time.After(testutil.Timeout): // coverage:ignore the failsafe arm: reaching it waits out Timeout
			c.t.Fatalf("%s's follow never met its refusal\n%s", p.name, c)
		}
		p.pending = true
		c.leave(p)
		return
	case status == http.StatusForbidden:
		p.excluded[i] = refusal.CodeDenied
	case !c.recovers:
		p.excluded[i] = refusal.CodeReadFailed
	default:
		require.Eventually(c.t, func() bool { return c.refused(p) >= refused+2 }, testutil.Timeout, time.Millisecond, "%s's follow failing\n%s", p.name, c)
		c.step("the node serves %s again", p.name)
		c.lift(p)
		return
	}
	c.awaitExcluded(p, i)
	c.lift(p)
}

// lift has the node serve p again, at once.
func (c *viewScript) lift(p *scriptPod) {
	c.mu.Lock()
	delete(c.late, p.key())
	c.mu.Unlock()
	c.s.SetRefusal(p.key(), nil)
	c.s.Resume(p.key())
}

// awaitExcluded waits for the notice that excludes p's instance i.
func (c *viewScript) awaitExcluded(p *scriptPod, i int) {
	c.t.Helper()
	id := p.instance(i).ContainerID
	c.until(fmt.Sprintf("the exclusion of %s's instance %d", p.name, i), func(frames []TailFrame) bool {
		return slices.ContainsFunc(frames, func(f TailFrame) bool {
			return f.Notice != nil && f.Notice.Exclusion != nil && f.Notice.Exclusion.Instance == id
		})
	})
}

// leave moves p's node out of the view's zones once the tail has every line it owes,
// and waits for the tail to let go of p: it has given back every handle it took on
// p's rows. What p wrote by then is all the tail may send of it until it is back.
func (c *viewScript) leave(p *scriptPod) {
	c.awaitOwed("the lines before " + p.name + " leaves")
	c.step("%s leaves the view", p.name)
	p.out = true
	c.moveNode(p)
	// Until a reconcile reads p out, an exclusion of p counts toward the tail's ending.
	c.awaitResolve("after " + p.name + " left")
	rows := map[int64]bool{}
	for _, row := range c.rowsOf(p) {
		rows[row] = true
	}
	require.Eventually(c.t, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		for h, row := range c.taken {
			if rows[row] && c.released[h] == 0 {
				return false
			}
		}
		return true
	}, testutil.Timeout, time.Millisecond, "the tail letting go of %s\n%s", p.name, c)
	frames, _, _ := c.snapshot()
	records := recordsOfFrames(frames)
	p.left = map[int]int{}
	for i := range p.wrote {
		p.left[i] = len(p.lines(i, secondsOfInstance(records, p.instance(i))))
	}
}

// checkLeft notes each line of p, which is out of the view, the tail sent past those
// p had written as the tail let go of it.
func (c *viewScript) checkLeft(p *scriptPod, frames []TailFrame) {
	records := recordsOfFrames(frames)
	for i, n := range p.left {
		if got := secondsOfInstance(records, p.instance(i)); len(got) > n {
			c.found.add("the tail sent %v of %s's instance %d while it was out of the view, past its first %d\n%s", got, p.name, i, n, c)
		}
	}
}

// rejoin moves p's node back into the view's zones. Now and then the node rotates away
// what p wrote while it was out first: the tail cannot send those lines, and the line
// after them carries their hole. A 403 p left with excludes its instance now.
func (c *viewScript) rejoin(p *scriptPod) {
	frames, _, _ := c.snapshot()
	c.checkLeft(p, frames)
	i := p.current()
	_, excluded := p.excluded[i]
	_, rotated := p.holeAt[i]
	sent := len(secondsOfInstance(recordsOfFrames(frames), p.instance(i)))
	if n := p.left[i]; !p.pending && !excluded && !rotated && n > 0 && sent == n && len(p.wrote[i]) > n && c.rng.IntN(2) == 0 {
		lost := slices.Clone(p.wrote[i][n:])
		after := c.next(p, 1)[0]
		c.s.Add(p.key(), stampedLines(after)...)
		c.step("the node rotates away %s's lines before %d", p.name, after)
		c.s.Rotate(p.key(), time.Duration(after)*time.Second)
		p.wrote[i] = slices.DeleteFunc(p.wrote[i], func(s int) bool { return slices.Contains(lost, s) })
		p.holeAt[i], p.dropped[i] = after, lost
	}
	c.step("%s rejoins the view", p.name)
	p.out, p.left = false, nil
	c.moveNode(p)
	// The tail reads p again only once a resolve reads it back. A mirror that loses its
	// nodes before then keeps p out until they are back, and a deletion meanwhile ends
	// it with no more sent (G39).
	c.awaitResolve("after " + p.name + " rejoined")
	if p.pending {
		p.pending, p.excluded[i] = false, refusal.CodeDenied
		c.awaitExcluded(p, i)
		c.lift(p)
	}
}

// moveNode applies p's node to the mirror and tells the nodes watch. A resolve after
// reads the node where it is now.
func (c *viewScript) moveNode(p *scriptPod) {
	body := p.node()
	c.f.betweenReadings(func() { c.f.store.Apply(c.t, body) })
	c.resolves.Drain()
	c.tell(c.f.nodes, bookmark)
	c.tell(c.f.nodes, nodeFrame(cluster.CollectionWatchFrameModified, body))
}

// delete deletes p. The tail sends every line the file held of an instance it read:
// at once, or while the view has no nodes, at the retry that finds them. Now and then
// the script waits for the file to hold every line first.
func (c *viewScript) delete(p *scriptPod) {
	var reading []int
	for i := range p.wrote {
		if p.owed(i) {
			reading = append(reading, i)
		}
	}
	if len(reading) > 0 && c.rng.IntN(2) == 0 {
		require.Eventually(c.t, func() bool {
			return !slices.ContainsFunc(reading, func(i int) bool { return c.saved(p, i) < len(p.wrote[i]) })
		}, testutil.Timeout, time.Millisecond, "the file holding what %s wrote\n%s", p.name, c)
	}
	p.saved = map[int]int{}
	for _, i := range reading {
		p.saved[i] = c.saved(p, i)
	}
	c.step("%s is deleted, the file holding %v of its lines by instance", p.name, p.saved)
	p.deleted = true
	c.f.betweenReadings(func() { c.f.store.Delete(c.t, p.body()) })
	c.resolves.Drain()
	c.tell(c.f.pods, bookmark)
	c.tell(c.f.pods, uidFrame(cluster.CollectionWatchFrameDeleted, p.name, p.uid))
	// A trim before any resolve read the deletion would leave a pod the mirror lacks,
	// not a deleted one.
	c.awaitResolve("after the deletion")
	c.awaitDrained()
}

// drained is whether frames hold every line the file held of each deleted pod.
func (c *viewScript) drained(frames []TailFrame) bool {
	records := recordsOfFrames(frames)
	for _, p := range c.pods {
		for i, n := range p.saved {
			if len(secondsOfInstance(records, p.instance(i))) < n {
				return false
			}
		}
	}
	return true
}

// awaitDrained waits for the tail to send every line the file held of each deleted pod,
// unless the view has no nodes.
func (c *viewScript) awaitDrained() {
	c.t.Helper()
	if !c.noNodes {
		c.until("the lines the file held of the deleted pods", c.drained)
	}
}

// trim has the mirror forget p's deletion, and waits for the tail to resolve its view
// again: a trim sends no frame, and until then the tail judges p gone by its last
// resolve.
func (c *viewScript) trim(p *scriptPod) {
	c.step("the mirror forgets %s's deletion", p.name)
	p.trimmed = true
	c.f.betweenReadings(func() { trimDeleted(c.t, c.f, p.uid) })
	// Every resolve that read the mirror before the trim has fired.
	c.resolves.Drain()
	c.tell(c.f.pods, bookmark)
	c.tell(c.f.pods, podFrame(cluster.CollectionWatchFrameModified, p.name))
	c.awaitResolve("after the trim")
}

// dropNodes takes every node from the mirror, once every instance the view shows is
// read, and waits for a resolve that finds none: the tail's resolves retry for want of
// them.
func (c *viewScript) dropNodes() {
	c.awaitOwed("the lines before the nodes go")
	c.step("the mirror holds no nodes")
	c.noNodes = true
	c.f.betweenReadings(func() {
		for _, p := range c.pods {
			c.f.store.Delete(c.t, p.node())
		}
	})
	c.resolves.Drain()
	c.tell(c.f.nodes, bookmark)
	c.awaitResolve("without nodes")
}

// restoreNodes gives the mirror its nodes back, telling no watch, and waits for the
// retry that finds them.
func (c *viewScript) restoreNodes() {
	c.step("the mirror holds its nodes again")
	c.noNodes = false
	// Drained with no resolve reading: the retry that finds the nodes is the last, and
	// one that fired before the drain would be lost.
	c.f.betweenReadings(func() {
		for _, p := range c.pods {
			c.f.store.Apply(c.t, p.node())
		}
		c.resolves.Drain()
	})
	c.awaitResolve("in a retry")
	c.awaitDrained()
}

// spent is whether the view can give nothing more (G42). A resolve that finds no nodes
// still finds a pod deleted, but says nothing of the others.
func (c *viewScript) spent() bool {
	if c.noNodes && slices.ContainsFunc(c.pods, func(p *scriptPod) bool { return !p.deleted }) {
		return false
	}
	return !slices.ContainsFunc(c.pods, func(p *scriptPod) bool { return !p.spent() })
}

// spentEnding is the code of the ending a spent view ends with: finished where a pod is
// deleted, else the exclusions', unauthorized where the cluster denied each.
func (c *viewScript) spentEnding() refusal.Code {
	denied := true
	for _, p := range c.pods {
		if p.deleted {
			return refusal.CodeFinished
		}
		for i, reason := range p.excluded {
			if i >= p.current()-1 && reason != refusal.CodeDenied {
				denied = false
			}
		}
	}
	if denied {
		return refusal.CodeUnauthorized
	}
	return refusal.CodeReadFailed
}

// living is the pods the script may still act on, and owing those whose running
// instance the tail reads now.
func (c *viewScript) living() (living, owing []*scriptPod) {
	for _, p := range c.pods {
		if p.deleted {
			continue
		}
		living = append(living, p)
		if p.owed(p.current()) {
			owing = append(owing, p)
		}
	}
	return living, owing
}

// pick is one of pods, nil for none.
func (c *viewScript) pick(pods []*scriptPod) *scriptPod {
	if len(pods) == 0 {
		return nil
	}
	return pods[c.rng.IntN(len(pods))]
}

// act takes one step the script's state allows, and answers whether it took one.
func (c *viewScript) act() bool {
	living, owing := c.living()
	pending := slices.ContainsFunc(living, func(p *scriptPod) bool { return p.pending })
	switch c.rng.IntN(8) {
	case 0, 1:
		if p := c.pick(living); p != nil {
			c.write(p, 3)
			return true
		}
	case 2:
		// A restart while the view has no nodes, or web-1 is out of it, would drop lines
		// the tail cannot have sent yet.
		p := c.pods[0]
		if !p.deleted && !p.out && !c.noNodes && len(p.starts) < 3 {
			c.restart(p)
			return true
		}
	case 3:
		// One pod at a time leaves with a 403.
		if p := c.pick(owing); p != nil && !c.noNodes && !pending {
			c.refuse(p, []int{http.StatusForbidden, http.StatusServiceUnavailable, http.StatusInternalServerError}[c.rng.IntN(3)])
			return true
		}
	case 4:
		if p := c.pick(living); p != nil && !c.noNodes {
			if p.out {
				c.rejoin(p)
			} else {
				c.leave(p)
			}
			return true
		}
	case 5:
		if p := c.pick(living); p != nil {
			c.delete(p)
			return true
		}
	case 6:
		deleted := slices.DeleteFunc(slices.Clone(c.pods), func(p *scriptPod) bool { return !p.deleted || p.trimmed })
		if p := c.pick(deleted); p != nil {
			c.trim(p)
			return true
		}
	case 7:
		if c.noNodes {
			c.restoreNodes()
		} else {
			c.dropNodes()
		}
		return true
	}
	return false
}

// end ends the tail as the seed draws it, unless its view is spent already: it deletes
// every pod left, has the node answer a pod the tail reads with a 401, or cancels. It
// answers the code of the ending the tail must send, "" for none.
func (c *viewScript) end() refusal.Code {
	if c.noNodes {
		c.restoreNodes()
	}
	if c.rng.IntN(2) == 0 {
		c.awaitOwed("every line")
	}
	if c.spent() {
		c.step("the view is spent")
		return c.spentEnding()
	}
	living, owing := c.living()
	trimmed := slices.ContainsFunc(c.pods, func(p *scriptPod) bool { return p.trimmed })
	switch c.rng.IntN(3) {
	case 0:
		// A pod whose deletion the mirror forgot is not gone: the view never spends.
		if !trimmed {
			for _, p := range living {
				c.delete(p)
			}
			return c.spentEnding()
		}
	case 1:
		if p := c.pick(owing); p != nil {
			c.refuse(p, http.StatusUnauthorized)
			return refusal.CodeUnauthorized
		}
	}
	c.step("the tail is cancelled")
	c.cancel()
	return ""
}

// String is what the script did and what the tail sent.
func (c *viewScript) String() string {
	var b strings.Builder
	for _, step := range c.steps {
		b.WriteString(step + "\n")
	}
	frames, _, err := c.snapshot()
	b.WriteString("sent:")
	for _, f := range frames {
		switch {
		case f.Record != nil:
			rec := f.Record
			fmt.Fprintf(&b, " %s/%s@%d", rec.Stream.PodName, rec.ContainerID[len(rec.ContainerID)-1:], int(rec.Timestamp.Sub(at(0))/time.Second))
			if rec.Gap != nil {
				fmt.Fprintf(&b, "(hole %s-%s)", rec.Gap.After.Format(time.TimeOnly), rec.Gap.Before.Format(time.TimeOnly))
			}
		case f.Notice != nil && f.Notice.Exclusion != nil:
			e := f.Notice.Exclusion
			fmt.Fprintf(&b, " [%s/%s excluded, %s: %s]", e.Stream.PodName, e.Instance[len(e.Instance)-1:], e.Reason, e.Message)
		default:
			fmt.Fprintf(&b, " [%s]", describeFrame(f))
		}
	}
	fmt.Fprintf(&b, "\nerr: %v", err)
	return b.String()
}

// check is what is wrong with what the tail sent, once it has ended with want, the
// code of its Ended frame, "" for none.
func (c *viewScript) check(want refusal.Code) (found problems) {
	frames, _, err := c.snapshot()
	if err != nil {
		found.add("the tail ended with the error %v\n%s", err, c)
	}
	ended := slices.IndexFunc(frames, func(f TailFrame) bool { return f.Ended != nil })
	switch {
	case want == "" && ended >= 0:
		found.add("a cancelled tail ended with %s\n%s", describeFrame(frames[ended]), c)
	case want != "" && ended < 0:
		found.add("the tail ended with no Ended frame, want %s\n%s", want, c)
	case want != "" && frames[ended].Ended.Code != want:
		found.add("the tail ended %s, want %s\n%s", describeFrame(frames[ended]), want, c)
	case ended >= 0 && ended != len(frames)-1:
		found.add("the tail sent a frame after its Ended frame\n%s", c)
	}
	for _, p := range c.pods {
		if p.out {
			c.checkLeft(p, frames)
		}
	}
	if !c.drained(frames) {
		found.add("the tail never sent every line the file held of a deleted pod\n%s", c)
	}
	// noticed is the index of each instance's stream-excluded notice, by its runtime id,
	// and holes of each stream-skipped notice, by its pod.
	noticed, holes := map[string]int{}, map[string][]int{}
	for n, f := range frames {
		switch {
		case f.Record != nil:
			if at, ok := noticed[f.Record.ContainerID]; ok {
				found.add("a line of %s came after its exclusion's notice, at %d\n%s", f.Record.ContainerID, at, c)
			}
		case f.Notice != nil && f.Notice.Code == refusal.CodeStreamExcluded && f.Notice.Exclusion != nil:
			id := f.Notice.Exclusion.Instance
			if _, ok := noticed[id]; ok {
				found.add("the tail excluded %s twice\n%s", id, c)
			}
			noticed[id] = n
		case f.Notice != nil && f.Notice.Code == refusal.CodeStreamSkipped && f.Notice.Stream != nil:
			holes[f.Notice.Stream.PodName] = append(holes[f.Notice.Stream.PodName], n)
		case f.Notice != nil:
			found.add("an unexpected notice: %s\n%s", describeFrame(f), c)
		}
	}
	records, checked := recordsOfFrames(frames), 0
	for _, p := range c.pods {
		owed, paid := 0, 0
		for i := range p.wrote {
			got := secondsOfInstance(records, p.instance(i))
			want := p.lines(i, got)
			checked += len(got)
			// What the tail sent of an instance is the first lines it wrote, with none
			// skipped or repeated: the lines after are those of an instance that left the
			// view, was excluded or deleted, or of a tail that ended before they came.
			if len(got) > len(want) || !slices.Equal(got, want[:len(got)]) {
				found.add("the tail sent %v of %s's instance %d, want %v\n%s", got, p.name, i, want, c)
			}
			owes, pays := c.checkHoles(&found, p, i, got, records)
			owed, paid = owed+owes, paid+pays
			id := p.instance(i).ContainerID
			at, excluded := noticed[id]
			delete(noticed, id)
			reason, must := p.excluded[i]
			switch {
			case must && !excluded:
				found.add("the tail never excluded %s's instance %d\n%s", p.name, i, c)
			case excluded && !must:
				found.add("the tail excluded %s's instance %d\n%s", p.name, i, c)
			case must && frames[at].Notice.Exclusion.Reason != reason:
				found.add("the tail excluded %s's instance %d as %s, want %s\n%s", p.name, i, frames[at].Notice.Exclusion.Reason, reason, c)
			}
			// A hole the reader owes goes in a notice right before its exclusion's.
			for _, h := range holes[p.name] {
				if excluded && h < at && h != at-1 && !slices.ContainsFunc(frames[h+1:at], func(f TailFrame) bool {
					return f.Record != nil && f.Record.ContainerID == id
				}) {
					found.add("the hole at %d of %s's instance %d is not right before its exclusion at %d\n%s", h, p.name, i, at, c)
				}
			}
		}
		// A notice pays a hole no line carried, which only a rotation makes.
		if n := len(holes[p.name]); n > owed-paid {
			found.add("the tail sent %d notices of holes in %s, which owes %d\n%s", n, p.name, owed-paid, c)
		}
	}
	if checked != len(records) {
		found.add("the tail sent %d lines of no instance the script ran\n%s", len(records)-checked, c)
	}
	for id := range noticed {
		found.add("the tail excluded %s, which the script never ran\n%s", id, c)
	}
	return found
}

// checkHoles notes in found a hole on any line of p's instance i but the one after a
// rotation, and that one carrying none when the tail did not send every line the
// rotation dropped. Sent every one, the line may still carry a hole: the file cannot
// tell they join up. It answers how many holes the instance may owe, and how many its
// lines paid. got is what the tail sent of it.
func (c *viewScript) checkHoles(found *problems, p *scriptPod, i int, got []int, records []logline.Record) (owed, paid int) {
	after, rotated := p.holeAt[i]
	lost := slices.ContainsFunc(p.dropped[i], func(s int) bool { return !slices.Contains(got, s) })
	if rotated {
		owed = 1
	}
	for _, rec := range records {
		if rec.ContainerID != p.instance(i).ContainerID {
			continue
		}
		second := int(rec.Timestamp.Sub(at(0)) / time.Second)
		switch {
		case lost && second == after && rec.Gap == nil:
			found.add("the line of %s at %d after a rotation carries no hole\n%s", p.name, second, c)
		case rotated && second == after && rec.Gap != nil:
			paid++
		case rec.Gap != nil:
			found.add("the line of %s at %d carries a hole, %v\n%s", p.name, second, rec.Gap, c)
		}
	}
	return owed, paid
}

// checkGivenBack is what the ended tail did not give back: a follow still open, or a
// handle or follow given back other than once.
func (c *viewScript) checkGivenBack() (found problems) {
	c.s.Mu.Lock()
	keys := slices.Collect(maps.Keys(c.s.Opened))
	c.s.Mu.Unlock()
	for _, key := range keys {
		// A follow's connection closes on the server's goroutine once the tail has let
		// go of it.
		closed := func() bool { return c.s.FollowsOpened(key) == c.s.FollowsClosed(key) }
		if !assert.Eventually(c.t, closed, testutil.Timeout, time.Millisecond) {
			found.add("the tail left %d of %s's follows open\n%s", c.s.FollowsOpened(key)-c.s.FollowsClosed(key), key, c)
		}
	}
	// Copied, since a problem's text reads the frames under mu.
	c.mu.Lock()
	taken, released := maps.Clone(c.taken), maps.Clone(c.released)
	follows, followsReleased := maps.Clone(c.follows), maps.Clone(c.followsReleased)
	stuck := c.gateStuck
	c.mu.Unlock()
	if stuck {
		found.add("a refused answer waited at its gate for the failsafe's time\n%s", c)
	}
	givenBackOnce(&found, "handle", taken, released, c)
	givenBackOnce(&found, "follow", follows, followsReleased, c)
	return found
}

// givenBackOnce notes in found each of taken given back other than once, and each
// given back that was never taken.
func givenBackOnce[T comparable](found *problems, what string, taken map[T]int64, released map[T]int, c *viewScript) {
	for x := range taken {
		if n := released[x]; n != 1 {
			found.add("the tail gave back a %s %d times\n%s", what, n, c)
		}
	}
	for x := range released {
		if _, ok := taken[x]; !ok {
			found.add("the tail gave back a %s it never took\n%s", what, c)
		}
	}
}

// runViewScript runs the script of seed: web-1 and web-2 write, fail, leave and rejoin
// the view, are deleted and forgotten, and web-1 restarts, under a live tail from
// 10:00, until the tail ends as the seed draws it.
func runViewScript(t *testing.T, seed uint64) problems {
	rng := rand.New(rand.NewPCG(seed, 8))
	s := newLogServer()
	f := webMirror(t)
	f.store.Apply(t, web1Started([]int{0}))
	c := &viewScript{
		t: t, rng: rng, f: f, s: s, news: make(chan struct{}, 1), parked: make(chan struct{}, 1),
		late: map[string]time.Duration{}, gates: map[string]*refusalGate{}, refusals: map[string]int{},
		taken: map[*logsync.Handle]int64{}, released: map[*logsync.Handle]int{},
		follows: map[*logsync.Following]int64{}, followsReleased: map[*logsync.Following]int{},
		pods: []*scriptPod{
			{name: "web-1", uid: "uid-web-1", wrote: [][]int{nil}, starts: []int{0}, excluded: map[int]refusal.Code{}, holeAt: map[int]int{}, dropped: map[int][]int{}},
			{name: "web-2", uid: "uid-web-2", wrote: [][]int{nil}, starts: []int{0}, excluded: map[int]refusal.Code{}, holeAt: map[int]int{}, dropped: map[int][]int{}},
		},
	}
	svc, resolves := movingService(t, f, c)
	c.resolves, c.file = resolves, fileOf(t, svc, f)
	// A follow tries again at once, and a resolve that found no nodes soon.
	svc.set.timing.Retry, svc.set.timing.RetryCap, svc.set.retry = time.Millisecond, time.Millisecond, 5*time.Millisecond
	// The outage limit is drawn from a stream of its own, so a seed runs one script
	// whatever the limit, but for how its 5xx ends.
	c.recovers = rand.New(rand.NewPCG(seed, 9)).IntN(2) == 0
	// A refused answer's delay and the follow's failed tries as the script ends its GET
	// stay well inside the limit: only a 5xx runs it out.
	svc.set.outageLimit = time.Second
	if c.recovers {
		svc.set.outageLimit = time.Hour
	}
	svc.covering = func(row int64, cov coverer) coverer {
		if h, ok := cov.(*logsync.Handle); ok {
			c.mu.Lock()
			c.taken[h] = row
			c.mu.Unlock()
		}
		return cov
	}
	svc.releaseHandle = func(h *logsync.Handle) {
		h.Release()
		c.mu.Lock()
		c.released[h]++
		c.mu.Unlock()
	}
	svc.follow = func(ctx context.Context, h *logsync.Handle, from *logsync.Edge) (*logsync.Following, error) {
		following, err := h.Follow(ctx, from)
		if following != nil {
			c.mu.Lock()
			c.follows[following] = c.taken[h]
			c.mu.Unlock()
		}
		return following, err
	}
	svc.releaseFollowing = func(following *logsync.Following) {
		c.mu.Lock()
		c.followsReleased[following]++
		// The tail has let go of the pod: the refusals it left with may go.
		for key, gate := range c.gates {
			if gate.rows[c.follows[following]] {
				close(gate.open)
				delete(c.gates, key)
			}
		}
		c.mu.Unlock()
		following.Release()
	}

	for _, p := range c.pods {
		c.s.Add(p.key(), stampedLines(c.next(p, rng.IntN(3))...)...)
	}
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	resp, err := svc.TailFromCursor(ctx, "7", TailRequest{Scope: twoPodsScope, Since: timeAt(0)})
	require.NoError(t, err)
	c.cancel, c.done = cancel, resp.Frames.Done()
	go func() {
		for f := range resp.Frames.Frames {
			c.mu.Lock()
			c.frames = append(c.frames, f)
			c.mu.Unlock()
			select {
			case c.news <- struct{}{}:
			default:
			}
		}
		c.mu.Lock()
		c.closed, c.err = true, resp.Frames.Err()
		c.mu.Unlock()
		select {
		case c.news <- struct{}{}:
		default:
		}
	}()
	// A line of each sent live: what the tail meets later is its live part's.
	for _, p := range c.pods {
		c.s.Add(p.key(), stampedLines(c.next(p, 1)...)...)
	}
	c.awaitOwed("the first live lines")

	for steps := 4 + rng.IntN(12); steps > 0 && !c.spent(); {
		if c.act() {
			steps--
		}
	}
	want := c.end()
	select {
	case <-c.done:
	case <-time.After(testutil.Timeout): // coverage:ignore the failsafe arm: reaching it waits out Timeout
		t.Fatalf("the tail did not end\n%s", c)
	}
	// The frames' goroutine records the ending after the stream closes.
	c.until("its ending", func([]TailFrame) bool {
		_, closed, _ := c.snapshot()
		return closed
	})
	found := append(c.found, c.check(want)...)
	return append(found, c.checkGivenBack()...)
}

// Whatever the order of what happens to its pods, a live tail sends each instance's
// lines once, in order, and loses none a healthy node still serves; sends none of a pod
// out of the view, and every line the file holds of a deleted one; carries each hole
// once, on the line after it or in a notice before its exclusion's; sends no line of an
// instance past its exclusion's notice, and names each exclusion once with the failure
// that excluded it; ends as its view calls for; and gives back each follow and handle it
// took (G21, G29, G38 to G40, G42).
func TestATailsReadersPayWhatTheyOweInAnyOrder(t *testing.T) {
	t.Parallel()
	for seed := range uint64(seeds(200)) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			require.Empty(t, runViewScript(t, seed))
		})
	}
}
