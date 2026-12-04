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

package kubestore

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/watch"
)

func TestARecoveryContainerIsReadOffThePodBody(t *testing.T) {
	t.Parallel()

	u := jsonBody(t, `{
		"spec":{"restartPolicy":"OnFailure",
			"initContainers":[{"name":"setup"},{"name":"proxy","restartPolicy":"Always","readinessProbe":{}}],
			"containers":[{"name":"api","readinessProbe":{}},{"name":"worker","restartPolicy":"Never"}]},
		"status":{
			"initContainerStatuses":[
				{"name":"setup","state":{"terminated":{"exitCode":0}}},
				{"name":"proxy","ready":true,"containerID":"containerd://p2","state":{"running":{}}}],
			"containerStatuses":[
				{"name":"api","restartCount":4,"state":{"waiting":{"reason":"CrashLoopBackOff"}},
					"lastState":{"terminated":{"exitCode":1,"containerID":"containerd://a1",
						"startedAt":"2026-12-01T10:00:00Z","finishedAt":"2026-12-01T10:00:30Z"}}},
				{"name":"worker","state":{"terminated":{"exitCode":2,"containerID":"containerd://w1",
					"finishedAt":"2026-12-01T10:01:00Z"}}}]}}`)

	got := recoveryContainersOf(u.Object)

	none := termination{run: -1}
	assert.Equal(t, []recoveryContainer{
		{name: "proxy", policy: "Always", probed: true, state: "running", ready: true, instance: "containerd://p2",
			last: none, prior: none},
		{name: "api", policy: "OnFailure", probed: true, state: "waiting", reason: "CrashLoopBackOff", restarts: 4,
			exitCode: new(int64(1)), last: termination{instance: "containerd://a1", run: 30_000}, prior: none},
		{name: "worker", policy: "Never", state: "terminated", exitCode: new(int64(2)),
			last: termination{instance: "containerd://w1", run: -1}, prior: none},
	}, got)
}

// A terminated container's body holds two instances that ended: its own state, and the one
// before it.
func TestATerminatedContainerShowsTheRunBeforeItsLast(t *testing.T) {
	t.Parallel()

	u := jsonBody(t, `{"spec":{"containers":[{"name":"api"}]},"status":{"containerStatuses":[
		{"name":"api","restartCount":3,
			"state":{"terminated":{"exitCode":1,"startedAt":"2026-12-01T10:14:00Z","finishedAt":"2026-12-01T10:14:04Z"}},
			"lastState":{"terminated":{"exitCode":2,"startedAt":"2026-12-01T10:00:00Z","finishedAt":"2026-12-01T10:14:00Z"}}}]}}`)

	c := recoveryContainersOf(u.Object)[0]

	assert.Equal(t, termination{run: 4000}, c.last)
	assert.Equal(t, termination{run: 14 * 60 * 1000}, c.prior)
	assert.Equal(t, int64(1), *c.exitCode)
	assert.Equal(t, int64(4), c.ended(), "the newest instance has ended too")
}

func TestARestartRuleDecidesAnExitBeforeThePolicy(t *testing.T) {
	t.Parallel()

	u := jsonBody(t, `{"spec":{"containers":[
		{"name":"in","restartPolicy":"Never","restartPolicyRules":[{"action":"Restart","exitCodes":{"operator":"In","values":[42]}}]},
		{"name":"notIn","restartPolicy":"Never","restartPolicyRules":[{"action":"Restart","exitCodes":{"operator":"NotIn","values":[0]}}]},
		{"name":"all","restartPolicy":"Never","restartPolicyRules":[{"action":"RestartAllContainers","exitCodes":{"operator":"In","values":[42]}}]},
		{"name":"other","restartPolicy":"Never","restartPolicyRules":[{"action":"Later","exitCodes":{"operator":"In","values":[42]}}]}]}}`)
	containers := recoveryContainersOf(u.Object)
	require.Len(t, containers, 4)
	exited := func(c recoveryContainer, code int64) recoveryContainer {
		c.state, c.exitCode = "terminated", new(code)
		return c
	}

	assert.True(t, exited(containers[0], 42).crashed(), "a code the rule restarts on")
	assert.False(t, exited(containers[0], 1).crashed(), "a code the rule leaves to the policy")
	assert.True(t, exited(containers[1], 1).crashed())
	assert.False(t, exited(containers[1], 0).crashed())
	assert.True(t, exited(containers[2], 42).crashed(), "restarting every container restarts this one")
	assert.False(t, exited(containers[3], 42).crashed(), "an action this build does not know")
}

func TestAPodsRestartPolicyIsAlwaysUnlessItSaysOtherwise(t *testing.T) {
	t.Parallel()

	u := jsonBody(t, `{"spec":{"containers":[{"name":"api"}]}}`)

	assert.Equal(t, "Always", recoveryContainersOf(u.Object)[0].policy)
}

// apiCrashed is a container whose instance numbered restarts ended with code.
func apiCrashed(restarts, code int64) recoveryContainer {
	return recoveryContainer{name: "api", policy: "Always", state: "terminated", restarts: restarts,
		exitCode: new(code), last: termination{run: -1}, prior: termination{run: -1}}
}

// apiBackingOff is a container waiting to restart after its instance numbered restarts.
func apiBackingOff(restarts int64) recoveryContainer {
	return recoveryContainer{name: "api", policy: "Always", state: "waiting", reason: "CrashLoopBackOff",
		restarts: restarts, exitCode: new(int64(1)), last: termination{run: -1}, prior: termination{run: -1}}
}

// apiRunning is a container running its instance numbered restarts.
func apiRunning(restarts int64, ready bool) recoveryContainer {
	return recoveryContainer{name: "api", policy: "Always", state: "running", restarts: restarts,
		instance: "a" + strconv.FormatInt(restarts, 10), ready: ready, exitCode: new(int64(1)), last: termination{run: -1}, prior: termination{run: -1}}
}

// ranFor is c with the termination it shows first having run for run by the kubelet's clock.
// That termination is the instance apiRunning numbers one below the last to end.
func ranFor(c recoveryContainer, run int64) recoveryContainer {
	c.last = termination{instance: "a" + strconv.FormatInt(c.ended()-1, 10), run: run}
	return c
}

func TestAFirstSightOpensAnEpisodeOnARetriedCrashOrABackOff(t *testing.T) {
	t.Parallel()

	withPolicy := func(c recoveryContainer, policy string) recoveryContainer {
		c.policy = policy
		return c
	}
	tests := []struct {
		name string
		c    recoveryContainer
		open bool
	}{
		{"a crash under Always", apiCrashed(0, 1), true},
		{"a clean exit under Always", apiCrashed(0, 0), true},
		{"a crash under OnFailure", withPolicy(apiCrashed(0, 1), "OnFailure"), true},
		{"a clean exit under OnFailure", withPolicy(apiCrashed(0, 0), "OnFailure"), false},
		{"a crash under Never", withPolicy(apiCrashed(0, 1), "Never"), false},
		{"a back-off whose termination was missed", apiBackingOff(4), true},
		{"an old termination under a running instance", apiRunning(4, false), false},
		{"creating a container", recoveryContainer{name: "api", policy: "Always", state: "waiting", reason: "ContainerCreating"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ep := stepRecovery(nil, tt.c, -1, 1000, false)
			if !tt.open {
				assert.Nil(t, ep)
				return
			}
			if assert.NotNil(t, ep) {
				assert.Equal(t, 1, ep.crashes, "a first sight counts only the crash it shows")
			}
		})
	}
}

// A first restart has no back-off, so the cache can see one instance running and then the next:
// the restarts it held for the container show the crash between them.
func TestARestartTheCacheDidNotSeeOpensAnEpisode(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		stored  int64
		c       recoveryContainer
		crashes int
	}{
		{"one restart since", 0, apiRunning(1, false), 1},
		{"two restarts since", 0, apiRunning(2, false), 2},
		{"a restart and a crash since", 1, apiBackingOff(2), 2},
		{"no restart since", 4, apiRunning(4, false), 0},
		{"a restart count that fell", 4, apiRunning(1, false), 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ep := stepRecovery(nil, tt.c, tt.stored, 1000, false)
			if tt.crashes == 0 {
				assert.Nil(t, ep)
				return
			}
			if assert.NotNil(t, ep) {
				assert.Equal(t, tt.crashes, ep.crashes)
			}
		})
	}
}

// stepAll steps an episode through each observation in turn, a second apart.
func stepAll(ep *recoveryEpisode, observations ...recoveryContainer) *recoveryEpisode {
	for i, c := range observations {
		ep = stepRecovery(ep, c, -1, int64(1000*(i+1)), false)
	}
	return ep
}

func TestAnEpisodeCountsEachInstanceThatEndedOnce(t *testing.T) {
	t.Parallel()

	ep := stepAll(nil, apiCrashed(0, 1), apiBackingOff(0), apiRunning(1, false), apiRunning(1, true))
	assert.Equal(t, 1, ep.crashes, "an exit, its back-off and the next run are one crash")

	ep = stepAll(ep, apiCrashed(1, 1), apiBackingOff(1), apiRunning(2, false))
	assert.Equal(t, 2, ep.crashes)

	ep = stepAll(ep, apiRunning(3, false))
	assert.Equal(t, 3, ep.crashes, "a run after a crash the cache missed counts it")

	ep = stepAll(ep, apiBackingOff(5))
	assert.Equal(t, 6, ep.crashes, "as a back-off counts every crash missed before it")

	ep = stepAll(ep, apiBackingOff(5), apiCrashed(5, 1), apiBackingOff(5))
	assert.Equal(t, 6, ep.crashes, "a body seen again adds none")
}

// A node whose runtime lost its state numbers the container's instances from zero again.
func TestARestartCountThatFallsKeepsTheCount(t *testing.T) {
	t.Parallel()

	ep := stepAll(nil, apiCrashed(0, 1), apiCrashed(1, 1), apiRunning(2, false))
	require.Equal(t, 2, ep.crashes)

	ep = stepAll(ep, apiRunning(0, false))
	assert.Equal(t, 2, ep.crashes)

	ep = stepAll(ep, apiRunning(0, true), apiCrashed(0, 1))
	assert.Equal(t, 3, ep.crashes, "and the next crash is counted from the new number")
}

// An exit nothing retries releases the episode and keeps its count, since a pod-wide restart can
// start the container again.
func TestAnExitNothingRetriesReleasesTheEpisode(t *testing.T) {
	t.Parallel()

	ep := stepAll(nil, never42(apiCrashed(0, 42)), never42(apiCrashed(1, 42)), never42(apiRunning(2, false)))
	require.Equal(t, 2, ep.crashes)

	ep = stepAll(ep, never42(apiCrashed(3, 137)))
	if assert.NotNil(t, ep) {
		assert.True(t, ep.released)
		assert.Equal(t, 2, ep.crashes)
		assert.Zero(t, ep.deadline(false))
	}

	ep = stepAll(ep, never42(apiRunning(4, false)))
	assert.Equal(t, 2, ep.crashes, "the restart after the pod-wide one is no crash")
	ep = stepAll(ep, never42(apiCrashed(4, 42)))
	assert.Equal(t, recoveryFailingAt, ep.crashes, "the next exit the rule retries is")
	assert.False(t, ep.released)
}

func TestACrashAfterATenMinuteRunStartsTheCountAgain(t *testing.T) {
	t.Parallel()

	// looping is an episode at its third crash, seeded, failing since 500, whose retry the
	// cache first saw running at 10000.
	looping := func() *recoveryEpisode {
		ep := &recoveryEpisode{crashes: recoveryFailingAt, seeded: true, ended: 3, failingSince: 500}
		return stepRecovery(ep, apiRunning(3, true), -1, 10_000, false)
	}
	const late = 10_000 + 2*recoveryResetAfter

	ep := stepRecovery(looping(), ranFor(apiCrashed(3, 1), recoveryResetAfter), -1, 20_000, false)
	assert.Equal(t, 1, ep.crashes, "the kubelet timed a run of ten minutes")
	assert.False(t, ep.seeded, "a count started again is counted")
	assert.Zero(t, ep.failingSince)

	ep = stepRecovery(looping(), ranFor(apiCrashed(3, 1), recoveryResetAfter-1), -1, late, false)
	assert.Equal(t, recoveryFailingAt+1, ep.crashes, "a short run the cache heard of late is still a short run")
	assert.True(t, ep.seeded)
	assert.Equal(t, int64(500), ep.failingSince)

	ep = stepRecovery(looping(), apiCrashed(3, 1), -1, late, false)
	assert.Equal(t, recoveryFailingAt+1, ep.crashes, "a crash with no times lowers nothing, however long the cache timed it")

	ep = stepRecovery(ep, ranFor(apiCrashed(3, 1), recoveryResetAfter), -1, late+1000, false)
	assert.Equal(t, 1, ep.crashes, "its times count when a later body carries them")

	ep = stepRecovery(looping(), ranFor(apiBackingOff(3), recoveryResetAfter), -1, late, false)
	assert.Equal(t, 1, ep.crashes, "a back-off shows the crash before it")

	ep = stepRecovery(looping(), ranFor(apiRunning(4, false), recoveryResetAfter), -1, late, false)
	assert.Equal(t, 1, ep.crashes, "as the next run does")
}

// A body whose state is terminated shows two crashes: its own, and the one before it.
func TestATenMinuteRunBeforeTheLastCrashLeavesTwo(t *testing.T) {
	t.Parallel()

	// looping is an episode at its third crash whose retry, a3, the cache saw running.
	looping := func() *recoveryEpisode {
		return stepRecovery(&recoveryEpisode{crashes: recoveryFailingAt, ended: 3}, apiRunning(3, false), -1, 1000, false)
	}
	twice := ranFor(apiCrashed(4, 1), 4000)
	twice.prior = termination{instance: "a3", run: recoveryResetAfter}

	ep := stepRecovery(looping(), twice, -1, 2000, false)
	assert.Equal(t, 2, ep.crashes)

	ep = stepRecovery(ep, ranFor(apiRunning(5, false), 4000), -1, 3000, false)
	assert.Equal(t, 2, ep.crashes, "the next body, which no longer shows that run, keeps them")
}

// The kubelet can carry a last termination over from an older instance, so a long one lowers the
// count only when it is the instance the episode last saw running.
func TestALongRunCarriedOverFromAnOlderInstanceErasesNoCrash(t *testing.T) {
	t.Parallel()

	// first ran ten minutes as a0; the cache never saw it running.
	first := ranFor(apiCrashed(0, 1), recoveryResetAfter)
	ep := stepAll(nil, first, apiBackingOff(1), apiBackingOff(2))
	require.Equal(t, recoveryFailingAt, ep.crashes)

	carried := apiRunning(4, false)
	carried.last = first.last
	ep = stepRecovery(ep, carried, -1, 10_000, false)
	assert.Equal(t, recoveryFailingAt+1, ep.crashes, "however late its times arrive")

	ep = stepRecovery(nil, carried, 0, 1000, false)
	assert.Equal(t, 4, ep.crashes, "a long run of unknown place leaves every crash counted with it")
}

// A node whose runtime lost its state numbers the container's instances from zero again, so a
// lower number that shows a crash proves one more. stored is the restarts the previous body
// held.
func TestARestartCountThatFallsOnACrashCountsIt(t *testing.T) {
	t.Parallel()

	looping := func() *recoveryEpisode {
		return stepAll(nil, apiCrashed(0, 1), apiCrashed(1, 1), apiRunning(2, false))
	}
	require.Equal(t, 2, looping().crashes)

	ep := stepRecovery(looping(), apiCrashed(0, 1), 2, 1000, false)
	assert.Equal(t, 3, ep.crashes)
	ep = stepRecovery(ep, apiCrashed(0, 1), 0, 2000, false)
	ep = stepRecovery(ep, apiBackingOff(0), 0, 3000, false)
	assert.Equal(t, 3, ep.crashes, "once")

	ep = stepRecovery(looping(), apiCrashed(1, 1), 2, 1000, false)
	assert.Equal(t, 3, ep.crashes, "a fall of one, which leaves as many instances ended")

	ep = stepRecovery(nil, apiCrashed(1, 1), 8, 1000, false)
	if assert.NotNil(t, ep, "with no episode too") {
		assert.Equal(t, 1, ep.crashes)
	}
}

// A container under Never with a rule that restarts exit code 42.
func never42(c recoveryContainer) recoveryContainer {
	c.policy, c.rules = "Never", []restartRule{{codes: []int64{42}}}
	return c
}

// An instance its runtime lost is judged by the exit code the kubelet made up for it, and is
// already in the restart count.
func TestAnInstanceTheRuntimeLostIsJudgedByItsPolicy(t *testing.T) {
	t.Parallel()

	u := jsonBody(t, `{"spec":{"containers":[{"name":"api"}]},"status":{"containerStatuses":[
		{"name":"api","restartCount":3,"state":{"terminated":{"reason":"ContainerStatusUnknown","exitCode":137}}}]}}`)
	lost := recoveryContainersOf(u.Object)[0]
	require.True(t, lost.lost)
	looping := func() *recoveryEpisode {
		return stepAll(nil, apiCrashed(0, 1), apiCrashed(1, 1), apiRunning(2, false))
	}

	ep := stepAll(looping(), lost)
	assert.Equal(t, 3, ep.crashes, "Always retries it")

	ep = stepAll(looping(), never42(lost))
	if assert.NotNil(t, ep) {
		assert.True(t, ep.released, "Never does not")
		assert.Equal(t, int64(3), ep.ended)
	}
}

// A restart the cache did not see opens no episode on an exit the kubelet will not retry.
func TestAnExitNothingRetriesIsNotRecovering(t *testing.T) {
	t.Parallel()

	assert.Nil(t, stepRecovery(nil, never42(apiCrashed(1, 1)), 0, 1000, false))
}

func TestAListMidLoopSeedsTheFailingThreshold(t *testing.T) {
	t.Parallel()

	loop := func(restarts, lastRun int64) recoveryContainer {
		return ranFor(apiBackingOff(restarts), lastRun)
	}
	tests := []struct {
		name     string
		c        recoveryContainer
		relisted bool
		crashes  int
		seeded   bool
	}{
		{"an established loop", loop(3, 30_000), true, recoveryFailingAt, true},
		{"too few restarts", loop(2, 30_000), true, 1, false},
		{"a last run of ten minutes", loop(5, recoveryResetAfter), true, 1, false},
		{"an unknown last run", loop(5, -1), true, 1, false},
		{"seen by a watch", loop(5, 30_000), false, 1, false},
		{"a crash, not a back-off", ranFor(apiCrashed(5, 1), 30_000), true, 1, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ep := stepRecovery(nil, tt.c, -1, 1000, tt.relisted)
			assert.Equal(t, tt.crashes, ep.crashes)
			assert.Equal(t, tt.seeded, ep.seeded)
		})
	}
}

func TestAnEpisodeIsFailingSinceTheCrashThatMadeItSo(t *testing.T) {
	t.Parallel()

	ep := stepAll(nil, apiCrashed(0, 1), apiCrashed(1, 1))
	assert.Zero(t, ep.failingSince)

	ep = stepAll(ep, apiRunning(2, false), apiRunning(2, false), apiCrashed(2, 1), apiCrashed(3, 1))
	assert.Equal(t, int64(3000), ep.failingSince, "the third crash, and no later one")
}

func TestAnInstanceIsTimedFromTheCachesFirstSightOfIt(t *testing.T) {
	t.Parallel()

	step := func(ep *recoveryEpisode, c recoveryContainer, now int64, relisted bool) *recoveryEpisode {
		return stepRecovery(ep, c, -1, now, relisted)
	}
	ep := step(nil, apiCrashed(0, 1), 1000, false)
	ep = step(ep, apiRunning(1, false), 2000, false)
	assert.Equal(t, "a1", ep.instance)
	assert.Equal(t, int64(2000), ep.runningSince)
	assert.Zero(t, ep.readySince)

	ep = step(ep, apiRunning(1, true), 3000, false)
	ep = step(ep, apiRunning(1, true), 4000, false)
	assert.Equal(t, int64(2000), ep.runningSince)
	assert.Equal(t, int64(3000), ep.readySince, "readiness is timed from its first sight")

	ep = step(ep, apiRunning(1, false), 5000, false)
	assert.Zero(t, ep.readySince, "losing readiness restarts its window")
	ep = step(ep, apiRunning(1, true), 6000, false)
	assert.Equal(t, int64(6000), ep.readySince)

	ep = step(ep, apiRunning(1, true), 7000, true)
	assert.Equal(t, int64(2000), ep.runningSince, "a relist keeps an instance it finds again")
	assert.Equal(t, int64(7000), ep.readySince, "a relist cannot prove readiness held")

	ep = step(ep, apiBackingOff(1), 8000, false)
	assert.Empty(t, ep.instance)
	assert.Zero(t, ep.runningSince)
	assert.Zero(t, ep.readySince)
}

func TestAPendingRetryIsReleasedAfterAStableMinute(t *testing.T) {
	t.Parallel()

	step := func(ep *recoveryEpisode, c recoveryContainer, now int64) *recoveryEpisode {
		return stepRecovery(ep, c, -1, now, false)
	}
	ep := step(nil, apiCrashed(0, 1), 0)
	ep = step(ep, apiRunning(1, false), 1000)
	ep = step(ep, apiRunning(1, false), 1000+recoveryStableAfter-1)
	assert.False(t, ep.released)
	ep = step(ep, apiRunning(1, false), 1000+recoveryStableAfter)
	assert.True(t, ep.released, "an unprobed retry needs a minute running")

	probed := func(c recoveryContainer) recoveryContainer {
		c.probed = true
		return c
	}
	ep = step(nil, apiCrashed(0, 1), 0)
	ep = step(ep, probed(apiRunning(1, false)), 1000)
	ep = step(ep, probed(apiRunning(1, true)), 5000)
	ep = step(ep, probed(apiRunning(1, true)), 1000+recoveryStableAfter)
	assert.False(t, ep.released, "a probed retry needs a minute ready")
	ep = step(ep, probed(apiRunning(1, true)), 5000+recoveryStableAfter)
	assert.True(t, ep.released)

	ep = step(ep, probed(apiRunning(1, false)), 70_000)
	assert.True(t, ep.released, "a released episode stays released until a crash")
	assert.Equal(t, 1, ep.crashes, "and keeps its count")
	ep = step(ep, apiCrashed(1, 1), 90_000)
	assert.False(t, ep.released)
	assert.Equal(t, 2, ep.crashes)
}

func TestAFailingEpisodeIsReleasedByATenMinuteRunAndKeepsItsCount(t *testing.T) {
	t.Parallel()

	step := func(ep *recoveryEpisode, c recoveryContainer, now int64) *recoveryEpisode {
		return stepRecovery(ep, c, -1, now, false)
	}
	ep := stepAll(nil, apiCrashed(0, 1), apiCrashed(1, 1), apiCrashed(2, 1))
	ep = step(ep, apiRunning(3, true), 10_000)
	ep = step(ep, apiRunning(3, true), 10_000+recoveryStableAfter)
	assert.Equal(t, recoveryFailingAt, ep.crashes)
	assert.False(t, ep.released, "a failing episode is not released by a stable minute")

	ep = step(ep, apiRunning(3, true), 10_000+recoveryResetAfter-1)
	assert.False(t, ep.released)
	ep = step(ep, apiRunning(3, false), 10_000+recoveryResetAfter)
	assert.True(t, ep.released, "a ten-minute run releases it, ready or not")
	assert.Equal(t, recoveryFailingAt, ep.crashes, "the next crash is counted from it")

	ep = step(ep, ranFor(apiCrashed(3, 1), recoveryResetAfter-1), 10_000+recoveryResetAfter+1000)
	assert.False(t, ep.released, "a crash takes the release back")
	assert.True(t, ep.failing())
	assert.Equal(t, int64(3000), ep.failingSince, "and the episode has been failing since its third crash")
}

func TestAnEpisodesDeadlineIsWhenItIsReleased(t *testing.T) {
	t.Parallel()

	failing := &recoveryEpisode{crashes: recoveryFailingAt, instance: "a4", runningSince: 1000, readySince: 2000}
	tests := []struct {
		name   string
		ep     recoveryEpisode
		probed bool
		want   int64
	}{
		{"not running", recoveryEpisode{crashes: 1}, false, 0},
		{"pending and unprobed", recoveryEpisode{crashes: 1, runningSince: 1000}, false, 1000 + recoveryStableAfter},
		{"pending and not ready", recoveryEpisode{crashes: 1, runningSince: 1000}, true, 1000 + recoveryResetAfter},
		{"pending and ready", recoveryEpisode{crashes: 1, runningSince: 1000, readySince: 5000}, true, 5000 + recoveryStableAfter},
		{"released", recoveryEpisode{crashes: 1, runningSince: 1000, released: true}, false, 0},
		{"failing", *failing, true, 1000 + recoveryResetAfter},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, tt.ep.deadline(tt.probed))
		})
	}
}

func TestAPodReadsThroughItsVisibleEpisodes(t *testing.T) {
	t.Parallel()

	const (
		apiLooping = `{"name":"api","restartCount":2,"state":{"waiting":{"reason":"CrashLoopBackOff"}},
			"lastState":{"terminated":{"exitCode":1,"containerID":"a2"}}}`
		apiStarting = `{"name":"api","ready":false,"containerID":"a3","state":{"running":{}},
			"lastState":{"terminated":{"exitCode":1,"containerID":"a2"}}}`
		apiReady = `{"name":"api","ready":true,"containerID":"a3","state":{"running":{}},
			"lastState":{"terminated":{"exitCode":1,"containerID":"a2"}}}`
		webReady = `{"name":"web","ready":true,"containerID":"w2","state":{"running":{}}}`
	)
	pod := func(spec, statuses string) string {
		return `{"spec":{"containers":` + spec + `},"status":{"phase":"Running","containerStatuses":[` + statuses + `]}}`
	}
	probedAPI := `[{"name":"api","readinessProbe":{}},{"name":"web"}]`
	pending := &recoveryEpisode{crashes: 2}
	failing := &recoveryEpisode{crashes: recoveryFailingAt}
	ordinary := objectStatus{Reason: "CrashLoopBackOff", Verdict: verdictFailing, ClusterAt: 42}

	tests := []struct {
		name     string
		body     string
		episodes map[string]*recoveryEpisode
		want     objectStatus
	}{
		{"no episode", pod(probedAPI, apiLooping), nil, ordinary},
		{"a pending back-off", pod(probedAPI, apiLooping), map[string]*recoveryEpisode{"api": pending},
			objectStatus{Reason: "CrashLoopBackOff", Verdict: verdictPending, Label: "Recovering · Waiting",
				Detail: "api exited with code 1. Kubernetes will retry."}},
		{"a seeded back-off", pod(probedAPI, apiLooping), map[string]*recoveryEpisode{"api": {crashes: recoveryFailingAt, seeded: true}},
			objectStatus{Reason: "CrashLoopBackOff", Verdict: verdictFailing, Label: "Recovering · Waiting",
				Detail: "api is repeatedly restarting. Kubernetes will retry."}},
		{"a failing retry not yet ready", pod(probedAPI, apiStarting), map[string]*recoveryEpisode{"api": failing},
			objectStatus{Reason: "CrashLoopBackOff", Verdict: verdictFailing, Label: "Recovering · Starting",
				Detail: "api restarted and is waiting to become ready."}},
		{"a ready retry", pod(probedAPI, apiReady), map[string]*recoveryEpisode{"api": pending},
			objectStatus{Reason: "CrashLoopBackOff", Verdict: verdictPending, Label: "Recovering · Running",
				Detail: "api is ready. Checking that this instance stays stable."}},
		{"an unprobed retry", pod(`[{"name":"api"}]`, apiStarting), map[string]*recoveryEpisode{"api": pending},
			objectStatus{Reason: "CrashLoopBackOff", Verdict: verdictPending, Label: "Recovering · Running",
				Detail: "api restarted. Checking that this instance keeps running."}},
		{"a released episode", pod(probedAPI, apiReady), map[string]*recoveryEpisode{"api": {crashes: 1, released: true}}, ordinary},
		{"the more severe episode", pod(`[{"name":"api"},{"name":"web"}]`, apiLooping+`,`+webReady),
			map[string]*recoveryEpisode{"api": pending, "web": failing},
			objectStatus{Reason: "CrashLoopBackOff", Verdict: verdictFailing, Label: "Recovering · Running",
				Detail: "web restarted. Checking that this instance keeps running."}},
		{"waiting before running", pod(`[{"name":"web"},{"name":"api"}]`, webReady+`,`+apiLooping),
			map[string]*recoveryEpisode{"api": pending, "web": pending},
			objectStatus{Reason: "CrashLoopBackOff", Verdict: verdictPending, Label: "Recovering · Waiting",
				Detail: "api exited with code 1. Kubernetes will retry."}},
		{"spec order last", pod(`[{"name":"web"},{"name":"api"}]`, webReady+`,`+apiStarting),
			map[string]*recoveryEpisode{"api": pending, "web": pending},
			objectStatus{Reason: "CrashLoopBackOff", Verdict: verdictPending, Label: "Recovering · Running",
				Detail: "web restarted. Checking that this instance keeps running."}},
		{"a sibling's own failure", pod(`[{"name":"api"},{"name":"web"}]`,
			apiLooping+`,{"name":"web","state":{"waiting":{"reason":"ImagePullBackOff"}}}`),
			map[string]*recoveryEpisode{"api": failing},
			objectStatus{Reason: "CrashLoopBackOff", Verdict: verdictFailing, Label: "ImagePullBackOff",
				Detail: "web reads ImagePullBackOff."}},
		{"a recovering container's own new failure", pod(probedAPI,
			`{"name":"api","state":{"waiting":{"reason":"ImagePullBackOff"}},"lastState":{"terminated":{"exitCode":1,"containerID":"a2"}}}`),
			map[string]*recoveryEpisode{"api": pending},
			objectStatus{Reason: "CrashLoopBackOff", Verdict: verdictFailing, Label: "ImagePullBackOff",
				Detail: "api reads ImagePullBackOff."}},
		{"an init container that finished", `{"spec":{"initContainers":[{"name":"setup"}],"containers":[{"name":"api"}]},
			"status":{"phase":"Running","initContainerStatuses":[{"name":"setup","state":{"terminated":{"exitCode":0}}}],
			"containerStatuses":[` + apiLooping + `]}}`,
			map[string]*recoveryEpisode{"api": failing},
			objectStatus{Reason: "CrashLoopBackOff", Verdict: verdictFailing, Label: "Recovering · Waiting",
				Detail: "api exited with code 1. Kubernetes will retry."}},
		{"a pod being deleted", `{"metadata":{"deletionTimestamp":"` + deleting + `"},` + pod(probedAPI, apiLooping)[1:],
			map[string]*recoveryEpisode{"api": failing}, ordinary},
		{"a failed pod", `{"spec":{"containers":[{"name":"api"}]},"status":{"phase":"Failed","containerStatuses":[` + apiLooping + `]}}`,
			map[string]*recoveryEpisode{"api": failing}, ordinary},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			u := jsonBody(t, tt.body)
			got := podRecoveryStatus(u.Object, ordinary, recoveryContainersOf(u.Object), tt.episodes)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestAContainerStatusReadsAsThePodReaderWordsIt(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, status, want string
	}{
		{"waiting", `{"state":{"waiting":{"reason":"ImagePullBackOff"}}}`, "ImagePullBackOff"},
		{"running", `{"state":{"running":{}}}`, ""},
		{"terminated with a reason", `{"state":{"terminated":{"reason":"OOMKilled","exitCode":137}}}`, "OOMKilled"},
		{"terminated by a signal", `{"state":{"terminated":{"signal":9}}}`, "Signal:9"},
		{"terminated with a code", `{"state":{"terminated":{"exitCode":2}}}`, "ExitCode:2"},
		{"terminated cleanly", `{"state":{"terminated":{"exitCode":0}}}`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, containerStatusReason(jsonBody(t, tt.status).Object))
		})
	}
}

func TestAPodWithNoStatusHasNoRecoveryReading(t *testing.T) {
	t.Parallel()

	u := jsonBody(t, `{"spec":{"containers":[{"name":"api"}]}}`)

	assert.Equal(t, objectStatus{}, podRecoveryStatus(u.Object, objectStatus{}, recoveryContainersOf(u.Object),
		map[string]*recoveryEpisode{"api": {crashes: 1}}))
}

// apiPod is pod-1 with one container, api, in the state status says.
func apiPod(t *testing.T, rv, status string) *unstructured.Unstructured {
	t.Helper()
	u := jsonBody(t, `{"apiVersion":"v1","kind":"Pod",
		"metadata":{"uid":"pod-1","name":"api-0","namespace":"prod","resourceVersion":"`+rv+`"},
		"spec":{"containers":[{"name":"api"}]},
		"status":{"phase":"Running","containerStatuses":[`+status+`]}}`)
	return u
}

// apiWebPod is pod-1 with two containers, api and web, each in the state its status says.
func apiWebPod(t *testing.T, rv, api, web string) *unstructured.Unstructured {
	t.Helper()
	return jsonBody(t, `{"apiVersion":"v1","kind":"Pod",
		"metadata":{"uid":"pod-1","name":"api-0","namespace":"prod","resourceVersion":"`+rv+`"},
		"spec":{"containers":[{"name":"api"},{"name":"web"}]},
		"status":{"phase":"Running","containerStatuses":[`+api+`,`+web+`]}}`)
}

// podStatusRow is pod-1's stored reason, verdict, label and detail, NULL read as "".
func podStatusRow(t *testing.T, s *Store) [4]string {
	t.Helper()
	var row [4]string
	require.NoError(t, db(t, s).QueryRowContext(context.Background(), `
		SELECT COALESCE(status_reason, ''), COALESCE(status_verdict, ''), COALESCE(status_label, ''),
		       COALESCE(status_detail, '') FROM objects WHERE uid = 'pod-1'`).Scan(&row[0], &row[1], &row[2], &row[3]))
	return row
}

// apiCrashedAs is api's status after its instance numbered restarts exited with code 1.
func apiCrashedAs(restarts int) string {
	return `{"name":"api","restartCount":` + strconv.Itoa(restarts) + `,"state":{"terminated":{"exitCode":1,"reason":"Error"}}}`
}

// apiRunningAs is api's status running its instance numbered restarts, after one that exited
// with code 1.
func apiRunningAs(restarts int, ready bool) string {
	n := strconv.Itoa(restarts)
	return `{"name":"api","restartCount":` + n + `,"ready":` + strconv.FormatBool(ready) + `,"containerID":"a` + n + `",
		"state":{"running":{}},"lastState":{"terminated":{"exitCode":1}}}`
}

func TestAWriteReadsAPodThroughItsEpisode(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	clock := int64(1000)
	openFileOf(t, s).now = func() int64 { return clock }

	applyAll(t, s, podKind, apiPod(t, "1", apiCrashedAs(0)))
	assert.Equal(t, [4]string{"Error", verdictPending, "Recovering · Waiting", "api exited with code 1. Kubernetes will retry."},
		podStatusRow(t, s))
	assert.Equal(t, 1, countRows(t, s, `SELECT crashes FROM pod_recovery_episodes WHERE pod_uid = 'pod-1' AND name = 'api'`))
	firstSeen := countRows(t, s, `SELECT status_first_seen_at FROM objects WHERE uid = 'pod-1'`)

	clock = 2000
	applyAll(t, s, podKind, apiPod(t, "2", apiCrashedAs(1)), apiPod(t, "3", apiCrashedAs(2)))
	assert.Equal(t, verdictFailing, podStatusRow(t, s)[1], "the third crash holds the pod failing")
	assert.Equal(t, 2000, countRows(t, s, `SELECT status_first_seen_at FROM objects WHERE uid = 'pod-1'`))
	assert.Equal(t, 1000, firstSeen)

	clock = 3000
	applyAll(t, s, podKind, apiPod(t, "4", apiRunningAs(3, true)))
	assert.Equal(t, [4]string{"NotReady", verdictFailing, "Recovering · Running",
		"api restarted. Checking that this instance keeps running."}, podStatusRow(t, s))
	assert.Equal(t, 2000, countRows(t, s, `SELECT status_first_seen_at FROM objects WHERE uid = 'pod-1'`),
		"a retry keeps the failing-since time")
	assert.Equal(t, int64(3000+recoveryResetAfter), int64(countRows(t, s, `SELECT deadline FROM pod_recovery_episodes`)))
}

func TestAnOrdinaryPodWritesNoEpisode(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	applyAll(t, s, podKind, apiPod(t, "1", apiRunningAs(4, true)), apiPod(t, "2", apiRunningAs(4, false)))

	assert.Equal(t, [4]string{"NotReady", verdictPending, "", ""}, podStatusRow(t, s))
	assert.Zero(t, countRows(t, s, `SELECT COUNT(*) FROM pod_recovery_episodes`))
}

// A first restart has no back-off, so a watch can show one instance running and then the next.
func TestARestartTheCacheDidNotSeeReadsAsRecovering(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	applyAll(t, s, podKind, apiPod(t, "1", apiRunningAs(0, true)), apiPod(t, "2", apiRunningAs(1, false)))

	assert.Equal(t, "Recovering · Running", podStatusRow(t, s)[2])
	assert.Equal(t, 1, countRows(t, s, `SELECT crashes FROM pod_recovery_episodes`))
}

// One body can hold two crashes the cache did not see: the instance that ended last, and the
// one before it, which the cache saw running and which ran ten minutes.
func TestABodyHoldingTwoMissedCrashesCountsFromTheLongRun(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	applyAll(t, s, podKind, apiPod(t, "1", apiCrashedAs(0)), apiPod(t, "2", apiCrashedAs(1)), apiPod(t, "3", apiRunningAs(2, false)))

	applyAll(t, s, podKind, apiPod(t, "4", `{"name":"api","restartCount":3,
		"state":{"terminated":{"exitCode":1,"reason":"Error","startedAt":"2026-12-01T10:14:00Z","finishedAt":"2026-12-01T10:14:04Z"}},
		"lastState":{"terminated":{"exitCode":1,"containerID":"a2","startedAt":"2026-12-01T10:00:00Z","finishedAt":"2026-12-01T10:14:00Z"}}}`))

	assert.Equal(t, 2, countRows(t, s, `SELECT crashes FROM pod_recovery_episodes`))
	assert.Equal(t, verdictPending, podStatusRow(t, s)[1])
}

// The cache's own restart count shows a fall that leaves as many instances ended.
func TestARestartCountThatFallsByOneOnACrashReadsFailing(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	applyAll(t, s, podKind, apiPod(t, "1", apiCrashedAs(0)), apiPod(t, "2", apiCrashedAs(1)), apiPod(t, "3", apiRunningAs(2, false)))

	applyAll(t, s, podKind, apiPod(t, "4", apiCrashedAs(1)))

	assert.Equal(t, recoveryFailingAt, countRows(t, s, `SELECT crashes FROM pod_recovery_episodes`))
	assert.Equal(t, verdictFailing, podStatusRow(t, s)[1])
}

func TestAPodsEpisodesGoWithIt(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	ctx := context.Background()

	applyAll(t, s, podKind, apiPod(t, "1", apiCrashedAs(0)))
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Deleted, apiPod(t, "2", apiCrashedAs(0))))
	assert.Zero(t, countRows(t, s, `SELECT COUNT(*) FROM pod_recovery_episodes`), "a deletion")

	applyAll(t, s, podKind, apiPod(t, "3", apiCrashedAs(0)))
	require.NoError(t, s.ClearKind(ctx, podKind))
	assert.Zero(t, countRows(t, s, `SELECT COUNT(*) FROM pod_recovery_episodes`), "a clear")
}

func TestAnUnchangedRelistBodyRestartsAPodsReadinessWindow(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	clock := int64(1000)
	openFileOf(t, s).now = func() int64 { return clock }
	ready := apiPod(t, "2", apiRunningAs(1, true))

	applyAll(t, s, podKind, apiPod(t, "1", apiCrashedAs(0)), ready)
	clock = 30_000
	replace := beginReplace(t, s, podKind)
	require.NoError(t, replace.WritePage(context.Background(), []*unstructured.Unstructured{ready}))

	assert.Equal(t, 30_000, countRows(t, s, `SELECT ready_since FROM pod_recovery_episodes`))
	assert.Equal(t, 1000, countRows(t, s, `SELECT running_since FROM pod_recovery_episodes`))
}

// A released pod's unchanged body is touched as any other pod's is: only the stamp a relist
// prunes by moves.
func TestAnUnchangedRelistBodyOnlyTouchesAReleasedPod(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	clock := int64(1000)
	openFileOf(t, s).now = func() int64 { return clock }
	running := apiPod(t, "2", apiRunningAs(1, false))
	applyAll(t, s, podKind, apiPod(t, "1", apiCrashedAs(0)), running)
	clock = 1000 + recoveryStableAfter
	applyAll(t, s, podKind, apiPod(t, "3", apiRunningAs(1, true)))
	require.Equal(t, 1, countRows(t, s, `SELECT released FROM pod_recovery_episodes`))
	seq := countRows(t, s, `SELECT write_seq FROM objects WHERE uid = 'pod-1'`)

	clock += 30_000
	replace := beginReplace(t, s, podKind)
	require.NoError(t, replace.WritePage(context.Background(), []*unstructured.Unstructured{
		apiPod(t, "3", apiRunningAs(1, true))}))

	assert.Equal(t, seq, countRows(t, s, `SELECT write_seq FROM objects WHERE uid = 'pod-1'`))
	assert.Equal(t, 1000+recoveryStableAfter, countRows(t, s, `SELECT ready_since FROM pod_recovery_episodes`),
		"nor is its readiness window restarted")
}

// A pod with one container released and another still recovering is read again by a list.
func TestAnUnchangedRelistBodyRereadsAPodWithOneContainerStillRecovering(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	clock := int64(1000)
	openFileOf(t, s).now = func() int64 { return clock }
	web := func(state string) string {
		return `{"name":"web","restartCount":1,"ready":true,"containerID":"w1",` + state + `}`
	}
	const webCrashed, webRunning = `"state":{"terminated":{"exitCode":1}}`, `"state":{"running":{}}`
	applyAll(t, s, podKind, apiWebPod(t, "1", apiCrashedAs(0), web(webCrashed)), apiWebPod(t, "2", apiCrashedAs(0), web(webRunning)))
	clock = 1000 + recoveryStableAfter
	both := apiWebPod(t, "3", apiRunningAs(1, true), web(webRunning))
	applyAll(t, s, podKind, both)
	require.Equal(t, 1, countRows(t, s, `SELECT COUNT(*) FROM pod_recovery_episodes WHERE released`), "web alone")

	clock += 30_000
	replace := beginReplace(t, s, podKind)
	require.NoError(t, replace.WritePage(context.Background(), []*unstructured.Unstructured{both}))

	assert.Equal(t, int(clock), countRows(t, s, `SELECT ready_since FROM pod_recovery_episodes WHERE name = 'api'`))
}

func TestEveryReadCarriesARecoveringPodsLabelAndDetail(t *testing.T) {
	t.Parallel()
	s := overviewStore(t)
	ctx := context.Background()
	applyAll(t, s, podKind, apiPod(t, "1", apiCrashedAs(0)))
	const label, detail = "Recovering · Waiting", "api exited with code 1. Kubernetes will retry."

	rows, _, err := s.ObjectsWithCursor(ctx, "v1", "pods")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, [2]string{label, detail}, [2]string{rows[0].StatusLabel, rows[0].StatusDetail})

	body, ok, err := s.ObjectBody(ctx, "pod-1")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, [2]string{label, detail}, [2]string{body.StatusLabel, body.StatusDetail})

	o, err := s.GetOverviewByNamespace(ctx, "", time.Now())
	require.NoError(t, err)
	require.Len(t, o.ProblemPods, 1)
	assert.Equal(t, [2]string{label, detail}, [2]string{o.ProblemPods[0].StatusLabel, o.ProblemPods[0].StatusDetail})

	res := query(t, s, `SELECT status_label, status_detail FROM objects WHERE uid = 'pod-1'`)
	assert.Equal(t, [][]any{{label, detail}}, res.Rows)
}
