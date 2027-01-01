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
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstest"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// The seeded tail tests run a tail of web-1's app through TailFromCursor while a
// script made from a seed has the container write and restart, and check what the
// tail sent against what the script wrote.

// restartScript is one seeded run of web-1's app under a live tail: what each of its
// instances wrote, by the second past 10:00, and what the tail sent.
type restartScript struct {
	t      *testing.T
	rng    *rand.Rand
	f      *fakeService
	s      *logstest.Server
	frames <-chan TailFrame
	// failed is the error the tail ended with, for a failure to show.
	failed func() error
	// wrote is the seconds each instance wrote, in restart order, and second the next
	// line's.
	wrote  [][]int
	second int
	// starts is the second each instance started in.
	starts []int
	// lag is how long after the node the mirror shows a restart.
	lag time.Duration
	// sent is the tail's records so far, and steps what the script did, for a failure
	// to show.
	sent  []logline.Record
	steps []string
}

const restartKey = "prod/web-1/app"

// write has the running instance write up to most lines, one a second.
func (c *restartScript) write(most int) {
	n := c.rng.IntN(most + 1)
	if n == 0 {
		return
	}
	c.s.Add(restartKey, stampedLines(c.next(n)...)...)
}

// next is the seconds of the running instance's next n lines, which it has then
// written.
func (c *restartScript) next(n int) []int {
	seconds := make([]int, n)
	for i := range seconds {
		seconds[i] = c.second
		c.second++
	}
	at := len(c.wrote) - 1
	c.wrote[at] = append(c.wrote[at], seconds...)
	c.steps = append(c.steps, fmt.Sprintf("instance %d writes %v", at, seconds))
	return seconds
}

// restart has the container run its next instance, which writes up to two lines at
// once. The node keeps one previous log, so the tail first has every line of the
// instances before the running one: a later step builds the notice for a log the node
// no longer serves. Container times are whole seconds, and a restart within the second
// its instance finished in may lose or repeat a line, so the next instance starts two
// seconds on.
//
// The node restarts the container the script's lag before the mirror shows it, as a
// cluster does, and the status gives each instance's times. No read of the node's logs
// tells an instance that wrote no line past the second it started in from the next
// (restartedPast), so the mirror shows such an instance's restart first.
//
// Now and then the container restarts twice before the mirror tells of it, so the
// tail first sees the middle instance as the previous one, and joins it and the
// running one together. The node then serves the running instance's log no more
// either, so the tail first has its lines too.
func (c *restartScript) restart() {
	times := 1 + c.rng.IntN(4)/3
	c.await(len(c.wrote)+times-2, "the lines the node is about to drop")
	for range times {
		told := c.wroteAfterStart(len(c.wrote) - 1)
		c.second += 2
		c.starts = append(c.starts, c.second)
		c.wrote = append(c.wrote, nil)
		c.steps = append(c.steps, fmt.Sprintf("restart into instance %d", len(c.wrote)-1))
		if !told {
			c.f.store.Apply(c.t, web1Started(c.starts))
		}
		c.s.Restart(restartKey, stampedLines(c.next(c.rng.IntN(3))...)...)
		if told {
			// Latency injected into the mirror to make a race determinate: a real
			// mirror shows a restart a watch round trip after the node made it.
			time.Sleep(c.lag)
			c.f.store.Apply(c.t, web1Started(c.starts))
		}
	}
	tell(c.t, c.f.pods, bookmark)
	sendPod(c.t, c.f, "web-1")
}

// wroteAfterStart is whether instance i wrote a line past the second it started in.
func (c *restartScript) wroteAfterStart(i int) bool {
	return slices.ContainsFunc(c.wrote[i], func(second int) bool { return second > c.starts[i] })
}

// web1Started is web-1 running its app container's last instance of starts, the second
// each started in, with the times a cluster's status gives: an instance finished two
// seconds before the next started.
func web1Started(starts []int) map[string]any {
	n := len(starts) - 1
	stamp := func(second int) string { return at(time.Duration(second) * time.Second).Format(time.RFC3339) }
	body := web1At(n)
	app := appStatus(body)
	app["state"] = map[string]any{"running": map[string]any{"startedAt": stamp(starts[n])}}
	if n > 0 {
		last := app["lastState"].(map[string]any)["terminated"].(map[string]any)
		last["startedAt"], last["finishedAt"] = stamp(starts[n-1]), stamp(starts[n]-2)
	}
	return body
}

// await takes the tail's frames until it has sent every line of the first n
// instances.
func (c *restartScript) await(n int, what string) {
	c.t.Helper()
	want := 0
	for _, seconds := range c.wrote[:n] {
		want += len(seconds)
	}
	for c.sentOf(n) < want {
		select {
		case f, ok := <-c.frames:
			require.True(c.t, ok, "the tail ended while the test waited for %s: %v\n%s", what, c.failed(), c)
			require.NotNil(c.t, f.Record, "a frame that is not a record: %s\n%s", describeFrame(f), c)
			c.sent = append(c.sent, *f.Record)
		case <-time.After(testutil.Timeout): // coverage:ignore the failsafe arm: reaching it waits out Timeout
			c.t.Fatalf("the tail never sent %s\n%s", what, c)
		}
	}
}

// sentOf is how many lines the tail has sent of the first n instances.
func (c *restartScript) sentOf(n int) int {
	count := 0
	for _, rec := range c.sent {
		for i := range n {
			if rec.ContainerID == containerID("uid-web-1", "app", i) {
				count++
			}
		}
	}
	return count
}

// String is what the script did and what the tail sent.
func (c *restartScript) String() string {
	var b strings.Builder
	for _, step := range c.steps {
		b.WriteString(step + "\n")
	}
	b.WriteString("sent:")
	for _, rec := range c.sent {
		fmt.Fprintf(&b, " %s@%d", rec.ContainerID[len(rec.ContainerID)-4:], int(rec.Timestamp.Sub(at(0))/time.Second))
	}
	return b.String()
}

// check is what is wrong with what the tail sent, complete when every line the script
// wrote must have come. The lines of one instance come once each, in the order written
// and with none skipped, and no instance's come before an earlier one's. A healthy node
// loses nothing, so no line carries a hole.
func (c *restartScript) check(complete bool) (found problems) {
	var want []string
	for i, seconds := range c.wrote {
		for _, second := range seconds {
			want = append(want, fmt.Sprintf("%d/%d", i, second))
		}
	}
	got := make([]string, len(c.sent))
	// sentBy is how many lines the tail sent of each instance.
	sentBy := make([]int, len(c.wrote))
	instance := map[string]int{}
	for i := range c.wrote {
		instance[containerID("uid-web-1", "app", i)] = i
	}
	for i, rec := range c.sent {
		got[i] = fmt.Sprintf("%d/%d", instance[rec.ContainerID], int(rec.Timestamp.Sub(at(0))/time.Second))
		sentBy[instance[rec.ContainerID]]++
		if rec.Gap != nil {
			found.add("%s carries a hole, %v", got[i], rec.Gap)
		}
	}
	// A pod deleted under the tail takes the lines its follow had not saved with it:
	// the newest of the running instance and of the one before. What the tail sent of
	// each is then the first lines it wrote, with none skipped.
	if !complete {
		want = nil
		for i, seconds := range c.wrote {
			if i >= len(c.wrote)-2 {
				seconds = seconds[:min(len(seconds), sentBy[i])]
			}
			for _, second := range seconds {
				want = append(want, fmt.Sprintf("%d/%d", i, second))
			}
		}
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		found.add("the tail sent %v, want %v\n%s", got, want, c)
	}
	return found
}

// runRestartScript runs the script of seed: web-1's app writes and restarts up to
// three times under a live tail from 10:00, the test waiting for the tail between
// steps or not. It ends with a last line the tail must send, or with the pod's deletion,
// which ends the tail.
func runRestartScript(t *testing.T, seed uint64) problems {
	rng := rand.New(rand.NewPCG(seed, 6))
	s := newLogServer()
	f := webMirror(t)
	f.store.Apply(t, web1Started([]int{0}))
	svc, _ := movingService(t, f, s)
	// Latency injected into the fake to make a race determinate: on some seeds a
	// previous log answers late, so a later instance's follow is taken first.
	if late := time.Duration(rng.IntN(3)) * 10 * time.Millisecond; late > 0 {
		s.OnRequest = func(n int) {
			s.Mu.Lock()
			previous := strings.HasSuffix(s.Keys[n], "/previous")
			s.Mu.Unlock()
			if previous {
				time.Sleep(late)
			}
		}
	}
	// The mirror's lag, 25 or 50 ms, is drawn from a stream of its own, so a seed runs
	// one script whatever the lag.
	lag := time.Duration(1+rand.New(rand.NewPCG(seed, 7)).IntN(2)) * 25 * time.Millisecond
	c := &restartScript{t: t, rng: rng, f: f, s: s, wrote: [][]int{nil}, starts: []int{0}, lag: lag}
	c.s.Add(restartKey, stampedLines(c.next(rng.IntN(3))...)...)
	tl, _ := tailOf(t, svc, TailRequest{Scope: web1Scope, Since: timeAt(0)})
	c.frames, c.failed = tl.Frames.Frames, tl.Frames.Err
	// A line sent live: a restart while a tail catches up is a later step's.
	c.s.Add(restartKey, stampedLines(c.next(1)...)...)
	c.await(1, "its first live line")

	for range 1 + rng.IntN(3) {
		c.write(3)
		if rng.IntN(2) == 0 {
			c.await(len(c.wrote), "what the running instance wrote")
		}
		c.restart()
		c.write(3)
	}

	if rng.IntN(3) == 0 {
		c.steps = append(c.steps, "the pod is deleted")
		f.store.Delete(t, web1At(len(c.wrote)-1))
		// One frame: the resolve it brings ends the tail, which then takes no other. A
		// resolve the last restart brought can end it first, and close the watch.
		ended := make(chan struct{})
		defer close(ended)
		go func() {
			select {
			case f.pods <- bookmark:
			case <-ended:
			}
		}()
		for {
			select {
			case fr, ok := <-c.frames:
				if !ok {
					require.NoError(t, tl.Frames.Err(), c)
					return c.check(false)
				}
				switch {
				case fr.Record != nil:
					c.sent = append(c.sent, *fr.Record)
				case fr.Ended != nil:
					require.Equal(t, refusal.CodeFinished, fr.Ended.Code, c)
				default:
					t.Fatalf("an unexpected frame: %+v, notice %+v\n%s", fr, fr.Notice, c)
				}
			case <-time.After(testutil.Timeout): // coverage:ignore the failsafe arm: reaching it waits out Timeout
				t.Fatalf("the tail did not end\n%s", c)
			}
		}
	}
	c.s.Add(restartKey, stampedLines(c.next(1)...)...)
	c.await(len(c.wrote), "every line")
	return c.check(true)
}

// Whatever web-1's app writes and however it restarts, a live tail sends each
// instance's lines once, in order, an earlier instance's before a later one's, and
// loses none a healthy node still serves (G16, G38, G41).
func TestATailSendsEveryLineAcrossRestarts(t *testing.T) {
	t.Parallel()
	for seed := range uint64(seeds(200)) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			require.Empty(t, runRestartScript(t, seed))
		})
	}
}
