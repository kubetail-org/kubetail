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
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstest"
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
	// wrote is the seconds each instance wrote, in restart order, and starts the second
	// each started in. Only web-1 restarts.
	wrote  [][]int
	starts []int
	// out is a pod whose node the script moved out of the view's zones.
	out bool
	// deleted is a deleted pod, and trimmed one whose deletion the mirror forgot since.
	deleted, trimmed bool
	// excluded is the reason of each instance the tail must have excluded, by its
	// index, and maybe each it may have: a 403 its pod left the view with, which the
	// tail meets only if a read of it was out.
	excluded map[int]refusal.Code
	maybe    map[int]bool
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
	return !p.deleted && !p.out && !p.pending && !excluded && !p.maybe[i] && i >= p.current()-1
}

// spent is whether nothing more can come of p: it is deleted, and the mirror still
// records it, or the instance it runs is excluded.
func (p *scriptPod) spent() bool {
	_, excluded := p.excluded[p.current()]
	return (p.deleted && !p.trimmed) || (!p.deleted && excluded)
}

// viewScript is one seeded run of a live tail of web-1 and web-2.
type viewScript struct {
	t   *testing.T
	rng *rand.Rand
	f   *fakeService
	s   *logstest.Server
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
	// news pings as a frame comes or the tail ends.
	news  chan struct{}
	steps []string

	// mu guards what the fake and the tail's goroutines write below.
	mu sync.Mutex
	// late is the delay of each refused answer, by key.
	late map[string]time.Duration
	// frames is what the tail sent, in order, and closed whether it ended, with err its
	// error.
	frames []TailFrame
	closed bool
	err    error
	// taken is each handle the tail took, and released how often it gave back each.
	taken    map[*logsync.Handle]bool
	released map[*logsync.Handle]int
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
			for i, want := range p.wrote {
				if p.owed(i) && len(secondsOfInstance(records, p.instance(i))) < len(want) {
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
// unless the script lifts it first; a 401 ends the tail. Now and then p leaves the
// view with its 403 in flight: the tail meets it late, or at the rejoin.
func (c *viewScript) refuse(p *scriptPod, status int) {
	if c.rng.IntN(2) == 0 {
		c.mu.Lock()
		c.late[p.key()] = time.Duration(1+c.rng.IntN(3)) * 10 * time.Millisecond
		c.mu.Unlock()
	}
	c.step("the node refuses %s's instance %d with a %d", p.name, p.current(), status)
	c.s.SetRefusal(p.key(), &logstest.Denial{Code: status, Message: http.StatusText(status)})
	tried := len(c.s.RequestsOf(p.key()))
	c.s.End(p.key())
	i := p.current()
	switch {
	case status == http.StatusUnauthorized:
		return
	case status == http.StatusForbidden && c.rng.IntN(3) == 0 && c.othersRead(p):
		p.pending, p.maybe[i] = true, true
		c.leave(p)
		return
	case status == http.StatusForbidden:
		p.excluded[i] = refusal.CodeDenied
	case !c.recovers:
		p.excluded[i] = refusal.CodeReadFailed
	default:
		require.Eventually(c.t, func() bool { return len(c.s.RequestsOf(p.key())) >= tried+2 }, testutil.Timeout, time.Millisecond, "%s's follow failing\n%s", p.name, c)
		c.step("the node serves %s again", p.name)
		c.lift(p)
		return
	}
	c.awaitExcluded(p, i)
	c.lift(p)
}

// othersRead is whether every pod but p stands, with its running instance read: the
// view goes on whether or not the tail meets a 403 p leaves with.
func (c *viewScript) othersRead(p *scriptPod) bool {
	return !slices.ContainsFunc(c.pods, func(o *scriptPod) bool {
		_, excluded := o.excluded[o.current()]
		return o != p && (o.deleted || excluded)
	})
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

// leave moves p's node out of the view's zones.
func (c *viewScript) leave(p *scriptPod) {
	c.step("%s leaves the view", p.name)
	p.out = true
	c.moveNode(p)
}

// rejoin moves p's node back into the view's zones. A 403 p left with excludes its
// instance now, if no read met it before.
func (c *viewScript) rejoin(p *scriptPod) {
	c.step("%s rejoins the view", p.name)
	p.out = false
	c.moveNode(p)
	if p.pending {
		i := p.current()
		p.pending, p.excluded[i] = false, refusal.CodeDenied
		delete(p.maybe, i)
		c.awaitExcluded(p, i)
		c.lift(p)
	}
}

// moveNode applies p's node to the mirror and tells the nodes watch.
func (c *viewScript) moveNode(p *scriptPod) {
	body := p.node()
	c.f.store.Apply(c.t, body)
	c.tell(c.f.nodes, bookmark)
	c.tell(c.f.nodes, nodeFrame(cluster.CollectionWatchFrameModified, body))
}

// delete deletes p, whose lines the tail has not saved go with it.
func (c *viewScript) delete(p *scriptPod) {
	c.step("%s is deleted", p.name)
	p.deleted = true
	c.f.betweenReadings(func() { c.f.store.Delete(c.t, p.body()) })
	c.tell(c.f.pods, bookmark)
	c.tell(c.f.pods, uidFrame(cluster.CollectionWatchFrameDeleted, p.name, p.uid))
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
	select {
	case <-c.resolves.Chan():
	case <-c.done:
	case <-time.After(testutil.Timeout): // coverage:ignore the failsafe arm: reaching it waits out Timeout
		c.t.Fatalf("the tail never resolved its view after the trim\n%s", c)
	}
}

// dropNodes takes every node from the mirror: the tail's resolves retry for want of
// them.
func (c *viewScript) dropNodes() {
	c.step("the mirror holds no nodes")
	c.noNodes = true
	c.f.betweenReadings(func() {
		for _, p := range c.pods {
			c.f.store.Delete(c.t, p.node())
		}
	})
	c.tell(c.f.nodes, bookmark)
}

// restoreNodes gives the mirror its nodes back, which a retry finds.
func (c *viewScript) restoreNodes() {
	c.step("the mirror holds its nodes again")
	c.noNodes = false
	c.f.betweenReadings(func() {
		for _, p := range c.pods {
			c.f.store.Apply(c.t, p.node())
		}
	})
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
	maybe := slices.ContainsFunc(living, func(p *scriptPod) bool { return p.pending })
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
		if !p.deleted && !p.out && !p.pending && !c.noNodes && len(p.starts) < 3 {
			c.restart(p)
			return true
		}
	case 3:
		// A refusal that could end the view waits for a pod that may be excluded to
		// settle, so the script knows the ending.
		if p := c.pick(owing); p != nil && !c.noNodes && !maybe {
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
		if p := c.pick(living); p != nil && (!maybe || p.pending) {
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
	maybe := slices.ContainsFunc(living, func(p *scriptPod) bool { return p.pending })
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
		if p := c.pick(owing); p != nil && !maybe {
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

// check is what is wrong with what the tail sent and gave back, once it has ended with
// want, the code of its Ended frame, "" for none.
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
	// noticed is the index of each instance's stream-excluded notice, by its runtime id.
	noticed := map[string]int{}
	for n, f := range frames {
		switch {
		case f.Record != nil && f.Record.Gap != nil:
			found.add("the line at %s carries a hole, %v\n%s", f.Record.Timestamp, f.Record.Gap, c)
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
		case f.Notice != nil:
			found.add("an unexpected notice: %s\n%s", describeFrame(f), c)
		}
	}
	records, checked := recordsOfFrames(frames), 0
	for _, p := range c.pods {
		for i, want := range p.wrote {
			got := secondsOfInstance(records, p.instance(i))
			checked += len(got)
			// What the tail sent of an instance is the first lines it wrote, with none
			// skipped or repeated: the lines after are those of an instance that left the
			// view, was excluded or deleted, or of a tail that ended before they came.
			if len(got) > len(want) || !slices.Equal(got, want[:len(got)]) {
				found.add("the tail sent %v of %s's instance %d, want %v\n%s", got, p.name, i, want, c)
			}
			id := p.instance(i).ContainerID
			at, excluded := noticed[id]
			delete(noticed, id)
			reason, must := p.excluded[i]
			switch {
			case must && !excluded:
				found.add("the tail never excluded %s's instance %d\n%s", p.name, i, c)
			case excluded && !must && !p.maybe[i]:
				found.add("the tail excluded %s's instance %d\n%s", p.name, i, c)
			case must && frames[at].Notice.Exclusion.Reason != reason:
				found.add("the tail excluded %s's instance %d as %s, want %s\n%s", p.name, i, frames[at].Notice.Exclusion.Reason, reason, c)
			}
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

// checkGivenBack is what the ended tail did not give back: a follow still open, or a
// handle given back other than once.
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
	c.mu.Unlock()
	for h := range taken {
		if n := released[h]; n != 1 {
			found.add("the tail gave back a handle %d times\n%s", n, c)
		}
	}
	for h := range released {
		if !taken[h] {
			found.add("the tail gave back a handle it never took\n%s", c)
		}
	}
	return found
}

// runViewScript runs the script of seed: web-1 and web-2 write, fail, leave and rejoin
// the view, are deleted and forgotten, and web-1 restarts, under a live tail from
// 10:00, until the tail ends as the seed draws it.
func runViewScript(t *testing.T, seed uint64) problems {
	rng := rand.New(rand.NewPCG(seed, 8))
	s := newLogServer()
	f := webMirror(t)
	f.store.Apply(t, web1Started([]int{0}))
	svc, resolves := movingService(t, f, s)
	// A follow tries again at once, and a resolve that found no nodes soon.
	svc.set.timing.Retry, svc.set.timing.RetryCap, svc.set.retry = time.Millisecond, time.Millisecond, 5*time.Millisecond
	c := &viewScript{
		t: t, rng: rng, f: f, s: s, resolves: resolves, late: map[string]time.Duration{}, news: make(chan struct{}, 1),
		taken: map[*logsync.Handle]bool{}, released: map[*logsync.Handle]int{},
		pods: []*scriptPod{
			{name: "web-1", uid: "uid-web-1", wrote: [][]int{nil}, starts: []int{0}, excluded: map[int]refusal.Code{}, maybe: map[int]bool{}},
			{name: "web-2", uid: "uid-web-2", wrote: [][]int{nil}, starts: []int{0}, excluded: map[int]refusal.Code{}, maybe: map[int]bool{}},
		},
	}
	// The outage limit is drawn from a stream of its own, so a seed runs one script
	// whatever the limit, but for how its 5xx ends.
	c.recovers = rand.New(rand.NewPCG(seed, 9)).IntN(2) == 0
	// A refused answer's delay and the follow's failed tries as the script ends its GET
	// stay well inside the limit: only a 5xx runs it out.
	svc.set.outageLimit = time.Second
	if c.recovers {
		svc.set.outageLimit = time.Hour
	}
	// Latency injected into the fake to make a race determinate: a refused answer comes
	// late, so the tail meets it after what the script does next.
	s.OnRequest = func(n int) {
		s.Mu.Lock()
		key := s.Keys[n]
		s.Mu.Unlock()
		c.mu.Lock()
		late := c.late[key]
		c.mu.Unlock()
		time.Sleep(late)
	}
	svc.covering = func(_ int64, cov coverer) coverer {
		if h, ok := cov.(*logsync.Handle); ok {
			c.mu.Lock()
			c.taken[h] = true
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
	found := c.check(want)
	return append(found, c.checkGivenBack()...)
}

// Whatever the order of what happens to its pods, a live tail sends each instance's
// lines once, in order, and loses none a healthy node still serves; sends no line of an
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
