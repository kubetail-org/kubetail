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
	"fmt"
	"slices"
	"strconv"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// A pod's recovery from a container's crashes. One body cannot tell a retry in a crash loop
// from an ordinary start, so the cache keeps an episode per retrying container, keyed by the
// Pod's uid and the container's name, and reads the pod's status through it. The rules are the
// object status ADR's (docs/adr/2026-12-01-judge-each-objects-status-in-the-sidecar.md).
//
// A pod body has no history, so the cache misses some of what happened between two of them.
// Where the evidence is short the rules hold a pod pending or failing too long, never too
// briefly: only the kubelet's own times for a crashed instance lower a count, and only where
// the body proves which crashes came after it.

// The episode's timings, in milliseconds.
const (
	// recoveryResetAfter is how long an instance must run for the kubelet to forget its
	// back-off, and for the episode's count to start again.
	recoveryResetAfter = 10 * 60 * 1000
	// recoveryStableAfter is how long a pending retry must stay ready, or running when it has
	// no readiness probe, before the pod reads as usual again.
	recoveryStableAfter = 60 * 1000
)

// recoveryFailingAt is the crash from which an episode holds its pod failing.
const recoveryFailingAt = 3

// recoveryContainer is one container that the kubelet restarts, as the episode rules read it
// off a pod body: a regular container, or a restartable init sidecar. A plain init container
// is left out; the ordinary init rules follow it to its successful exit.
type recoveryContainer struct {
	name string
	// policy is the effective restart policy: the container's own, else the pod's, else Always.
	policy string
	// rules are the container's restartPolicyRules, which decide an exit before policy does.
	rules []restartRule
	// probed says the container has a readiness probe.
	probed bool
	// state is running, waiting or terminated, empty when the kubelet has reported none.
	state string
	// reason is the waiting state's.
	reason string
	ready  bool
	// instance is the running instance's container id.
	instance string
	// restarts is the kubelet's restartCount: the number it gave the newest instance, counted
	// from zero. It can fall, when a node's runtime loses its state.
	restarts int64
	// exitCode is the exit code of the termination the body shows first: its terminated state,
	// else its last termination. lost says the kubelet made that state up for an instance its
	// runtime could not find, and counted it in restarts already.
	exitCode *int64
	lost     bool
	// last is that termination, and prior the last termination while the state is terminated
	// too. The kubelet can carry a last termination over from an older instance, so neither is
	// known to be the newest to end but a terminated state.
	last, prior termination
}

// termination is one ended instance as a body shows it: its container id, and how long it ran
// by the kubelet's clock, -1 when unknown.
type termination struct {
	instance string
	run      int64
}

// restartRule is one of a container's restartPolicyRules: restart the container on an exit code
// in codes, or not in them.
type restartRule struct {
	notIn bool
	codes []int64
}

// matches says the rule restarts a container that exited with code.
func (r restartRule) matches(code int64) bool {
	return slices.Contains(r.codes, code) != r.notIn
}

// restartRulesOf reads a container spec's restartPolicyRules. Both of the API's actions restart
// the container that exited: Restart alone, RestartAllContainers with its pod's others.
func restartRulesOf(spec map[string]any) []restartRule {
	var out []restartRule
	for _, item := range nestedSlice(spec, "restartPolicyRules") {
		rule, _ := item.(map[string]any)
		codes, _ := nestedMap(rule, "exitCodes")
		action := stringField(rule, "action")
		if action != "Restart" && action != "RestartAllContainers" || codes == nil {
			continue
		}
		r := restartRule{notIn: stringField(codes, "operator") == "NotIn"}
		values, _, _ := unstructured.NestedSlice(codes, "values")
		for _, v := range values {
			if n, ok := v.(int64); ok {
				r.codes = append(r.codes, n)
			}
		}
		out = append(out, r)
	}
	return out
}

// recoveryContainersOf reads a pod body's restarted containers: restartable init sidecars, then
// regular containers, each in spec order.
func recoveryContainersOf(pod map[string]any) []recoveryContainer {
	podPolicy, _, _ := unstructured.NestedString(pod, "spec", "restartPolicy")
	if podPolicy == "" {
		podPolicy = "Always"
	}
	var out []recoveryContainer
	for _, list := range []struct {
		init          bool
		field, status string
	}{{true, "initContainers", "initContainerStatuses"}, {false, "containers", "containerStatuses"}} {
		statuses := statusesByName(nestedSlice(pod, "status", list.status))
		for _, item := range nestedSlice(pod, "spec", list.field) {
			spec, _ := item.(map[string]any)
			policy := stringField(spec, "restartPolicy")
			if list.init && policy != "Always" {
				continue
			}
			if policy == "" {
				policy = podPolicy
			}
			_, probed := nestedMap(spec, "readinessProbe")
			c := recoveryContainer{name: stringField(spec, "name"), policy: policy, rules: restartRulesOf(spec),
				probed: probed, last: termination{run: -1}, prior: termination{run: -1}}
			if st, ok := statuses[c.name]; ok {
				c.readStatus(st)
			}
			out = append(out, c)
		}
	}
	return out
}

// readStatus fills the container's state from its status.
func (c *recoveryContainer) readStatus(st map[string]any) {
	for _, state := range containerStates {
		if _, ok := nestedMap(st, "state", state); ok {
			c.state = state
			break
		}
	}
	c.ready, _, _ = unstructured.NestedBool(st, "ready")
	c.restarts, _, _ = unstructured.NestedInt64(st, "restartCount")
	waiting, _ := nestedMap(st, "state", "waiting")
	c.reason = stringField(waiting, "reason")
	if c.state == "running" {
		c.instance = stringField(st, "containerID")
	}

	term, _ := nestedMap(st, "state", "terminated")
	last, _ := nestedMap(st, "lastState", "terminated")
	c.lost = stringField(term, "reason") == "ContainerStatusUnknown"
	if term == nil {
		term, last = last, nil
	}
	if term == nil {
		return
	}
	c.exitCode = nestedInt64Ptr(term, "exitCode")
	c.last, c.prior = terminationOf(term), terminationOf(last)
}

// terminationOf reads a terminated state, which may be missing.
func terminationOf(term map[string]any) termination {
	t := termination{instance: stringField(term, "containerID"), run: -1}
	if started, finished := millisAt(term, "startedAt"), millisAt(term, "finishedAt"); started != 0 && finished != 0 {
		t.run = finished - started
	}
	return t
}

// ended is how many of the container's instances the body proves have ended. The newest
// instance has ended too once it is terminated or backing off, but for one the runtime lost,
// which the kubelet's count already takes in. It is a floor: an instance that ended behind
// another waiting reason is not counted until the next one starts.
func (c recoveryContainer) ended() int64 {
	if c.state == "terminated" && !c.lost || c.backingOff() {
		return c.restarts + 1
	}
	return c.restarts
}

// recoveryEpisode is one container's recovery: how many of its instances crashed since one last
// ran ten minutes, and the windows its current instance is timed by, on the cache's clock. It
// outlives the recovery, so the next crash is counted from it.
type recoveryEpisode struct {
	crashes int
	// seeded says crashes was inferred from a first sight mid-loop rather than counted.
	seeded bool
	// ended is how many of the container's instances had ended at the last observation, which
	// the next is counted from.
	ended int64
	// failingSince is when the cache counted the crash that made the episode failing, 0 while
	// it is not. A release keeps it, so a pod that fails again is dated from here.
	failingSince int64
	// instance is the running instance the windows time; runningSince and readySince are when
	// the cache first saw it running and ready, 0 for not.
	instance                 string
	runningSince, readySince int64
	// released says the pod reads as usual: a pending retry has shown its stable window, or an
	// instance has run ten minutes. The next crash counted takes it back.
	released bool
}

// stepRecovery is the episode after one observation of c at now, nil for none: what it records,
// then what the clock makes of it. stored and relisted are recordRecovery's.
func stepRecovery(ep *recoveryEpisode, c recoveryContainer, stored, now int64, relisted bool) *recoveryEpisode {
	ep = recordRecovery(ep, c, stored, now, relisted)
	if ep != nil {
		ep.judge(c.probed, now)
	}
	return ep
}

// recordRecovery is the episode with one observation of c at now counted and timed, nil for
// none. Each instance that ended since the last observation is a crash, seen or not. stored is
// the restarts the cache holds for the container, -1 for one it has not seen. relisted says the
// observation came from a list, whose sight of readiness cannot prove it held since the last.
func recordRecovery(ep *recoveryEpisode, c recoveryContainer, stored, now int64, relisted bool) *recoveryEpisode {
	if c.state == "terminated" && !c.crashed() {
		// The kubelet does not restart this exit, so nothing is recovering: a clean one under
		// OnFailure, or one no rule or policy retries. A pod-wide restart can still start the
		// container again, so an episode keeps its count, released.
		if ep == nil {
			return nil
		}
		ep.ended, ep.released = c.ended(), true
		ep.time(c, now, relisted)
		return ep
	}
	// A first sight counts only the crash it shows, and so does a restart count that fell.
	ended, since := c.ended(), stored
	if ep != nil {
		since = ep.ended
	}
	var crashes int64
	if since >= 0 {
		crashes = ended - since
	}
	if crashes < 1 && (ep == nil || c.restarts < stored) && (c.crashed() || c.backingOff()) {
		crashes = 1
	}
	if ep == nil {
		if crashes < 1 {
			return nil
		}
		ep = &recoveryEpisode{}
	}
	if crashes > 0 {
		ep.crashes += int(crashes)
		ep.released = false
	}
	// A list that finds a container backing off after several short runs has come in on an
	// established loop: an inference, so the detail names no count.
	if since < 0 && relisted && !ep.failing() && c.backingOff() && c.restarts >= recoveryFailingAt &&
		c.last.run >= 0 && c.last.run < recoveryResetAfter {
		ep.crashes, ep.seeded = recoveryFailingAt, true
	}
	ep.ended = ended
	ep.startAgain(c, int(crashes))
	switch {
	case !ep.failing():
		ep.failingSince = 0
	case ep.failingSince == 0:
		ep.failingSince = now
	}
	ep.time(c, now, relisted)
	return ep
}

// startAgain lowers the count to the crashes since a run of ten minutes, where c proves one,
// crashes being how many this observation counted. The kubelet's times decide it, so a crash
// the cache hears of late counts as one it heard at once, and an instance with no times lowers
// nothing.
//
// A terminated state is the newest instance to end, so its long run leaves one crash. A last
// termination may be carried over from an older instance, so it lowers the count only when it is
// the instance the episode last saw running: the crashes just counted are its own and those
// after it.
func (ep *recoveryEpisode) startAgain(c recoveryContainer, crashes int) {
	carried := c.last
	if c.state == "terminated" {
		carried = c.prior
	}
	since := ep.crashes
	switch {
	case c.state == "terminated" && c.last.run >= recoveryResetAfter:
		since = 1
	case carried.run >= recoveryResetAfter && ep.instance != "" && carried.instance == ep.instance && crashes > 0:
		since = crashes
	}
	if since < ep.crashes {
		ep.crashes, ep.seeded = since, false
	}
}

// judge releases the episode once its deadline has passed at now.
func (ep *recoveryEpisode) judge(probed bool, now int64) {
	if at := ep.deadline(probed); at != 0 && now >= at {
		ep.released = true
	}
}

// failing says the episode holds its pod failing.
func (ep *recoveryEpisode) failing() bool {
	return ep.crashes >= recoveryFailingAt
}

// stableSince is when the instance's stable window began, 0 for not: when it became ready, or
// started running when it has no readiness probe.
func (ep *recoveryEpisode) stableSince(probed bool) int64 {
	if probed {
		return ep.readySince
	}
	return ep.runningSince
}

// deadline is when the episode is released with no new observation, 0 for never: the end of a
// pending retry's stable window, or of an instance's ten-minute run.
func (ep *recoveryEpisode) deadline(probed bool) int64 {
	if ep.released || ep.runningSince == 0 {
		return 0
	}
	at := ep.runningSince + recoveryResetAfter
	if start := ep.stableSince(probed); !ep.failing() && start != 0 {
		at = min(at, start+recoveryStableAfter)
	}
	return at
}

// time moves the instance's windows to what c shows at now.
func (ep *recoveryEpisode) time(c recoveryContainer, now int64, relisted bool) {
	if c.state != "running" {
		ep.instance, ep.runningSince, ep.readySince = "", 0, 0
		return
	}
	if ep.runningSince == 0 || c.instance != ep.instance {
		ep.instance, ep.runningSince, ep.readySince = c.instance, now, 0
	}
	switch {
	case !c.ready:
		ep.readySince = 0
	case ep.readySince == 0 || relisted:
		ep.readySince = now
	}
}

// crashed says the container's instance ended and the kubelet will start another.
func (c recoveryContainer) crashed() bool {
	if c.state != "terminated" {
		return false
	}
	if c.exitCode != nil {
		for _, r := range c.rules {
			if r.matches(*c.exitCode) {
				return true
			}
		}
	}
	switch c.policy {
	case "Always":
		return true
	case "OnFailure":
		return c.exitCode == nil || *c.exitCode != 0
	}
	return false
}

// backingOff says the kubelet is holding the container's next start back after crashes.
func (c recoveryContainer) backingOff() bool {
	return c.state == "waiting" && c.reason == "CrashLoopBackOff"
}

// recoveryStage is what a container's retry is doing, in the order the pod's reading prefers
// them at one verdict.
type recoveryStage int

const (
	recoveryWaiting recoveryStage = iota
	recoveryStarting
	recoveryRunning
)

// recoveryLabels is the label of a recovering pod at each stage.
var recoveryLabels = [...]string{
	recoveryWaiting:  "Recovering · Waiting",
	recoveryStarting: "Recovering · Starting",
	recoveryRunning:  "Recovering · Running",
}

// stage is what the container's retry is doing.
func (c recoveryContainer) stage() recoveryStage {
	switch {
	case c.state != "running":
		return recoveryWaiting
	case c.probed && !c.ready:
		return recoveryStarting
	}
	return recoveryRunning
}

// recovering says an episode holds its pod's reading: one not released.
func recovering(episodes map[string]*recoveryEpisode) bool {
	for _, ep := range episodes {
		if !ep.released {
			return true
		}
	}
	return false
}

// podRecoveryStatus is a pod's status read through its containers' episodes, keyed by container
// name. A pod with no status, a finished or deleted one, and one with no episode in view read as
// ordinary. A sibling failing for its own reason wins over any episode, labelled with that
// reason. The reason stays the ordinary one, so a query on it finds what kubectl would show, and
// the reading carries no cluster time: none dates the episode.
func podRecoveryStatus(pod map[string]any, ordinary objectStatus, containers []recoveryContainer, episodes map[string]*recoveryEpisode) objectStatus {
	if ordinary.Reason == "" || finishedOrDeleted(pod) {
		return ordinary
	}
	// The episode the pod reads through: a failing one first, then the earliest stage, then
	// spec order.
	var (
		lead  *recoveryEpisode
		leadC recoveryContainer
	)
	for _, c := range containers {
		ep := episodes[c.name]
		if ep == nil || ep.released {
			continue
		}
		if lead == nil || ep.failing() && !lead.failing() ||
			ep.failing() == lead.failing() && c.stage() < leadC.stage() {
			lead, leadC = ep, c
		}
	}
	if lead == nil {
		return ordinary
	}
	if name, reason, ok := independentFailure(pod, episodes); ok {
		return objectStatus{Reason: ordinary.Reason, Verdict: verdictFailing, Label: reason,
			Detail: fmt.Sprintf("%s reads %s.", name, reason)}
	}
	status := objectStatus{Reason: ordinary.Reason, Verdict: verdictPending, Label: recoveryLabels[leadC.stage()],
		Detail: leadC.recoveryDetail(lead)}
	if lead.failing() {
		status.Verdict, status.FirstSeenAt = verdictFailing, lead.failingSince
	}
	return status
}

// recoveryDetail is the sentence explaining the container's retry. It names no time, so it
// stays true until the next write.
func (c recoveryContainer) recoveryDetail(ep *recoveryEpisode) string {
	switch c.stage() {
	case recoveryWaiting:
		switch {
		case ep.seeded:
			return c.name + " is repeatedly restarting. Kubernetes will retry."
		case c.exitCode != nil:
			return c.name + " exited with code " + strconv.FormatInt(*c.exitCode, 10) + ". Kubernetes will retry."
		}
		return c.name + " stopped. Kubernetes will retry."
	case recoveryStarting:
		return c.name + " restarted and is waiting to become ready."
	}
	if c.probed {
		return c.name + " is ready. Checking that this instance stays stable."
	}
	return c.name + " restarted. Checking that this instance keeps running."
}

// finishedOrDeleted says the pod is in a terminal phase or being deleted, whose ordinary
// reading wins.
func finishedOrDeleted(pod map[string]any) bool {
	phase, _, _ := unstructured.NestedString(pod, "status", "phase")
	deleting, _, _ := unstructured.NestedString(pod, "metadata", "deletionTimestamp")
	return phase == "Succeeded" || phase == "Failed" || deleting != ""
}

// independentFailure is the first container, init containers first, failing for a reason of
// its own: one whose state reads failing as the pod reader reads it, other than a crash or
// back-off its episode in view already reads.
func independentFailure(pod map[string]any, episodes map[string]*recoveryEpisode) (name, reason string, ok bool) {
	for _, list := range []struct{ field, prefix string }{{"initContainerStatuses", "Init:"}, {"containerStatuses", ""}} {
		for _, item := range nestedSlice(pod, "status", list.field) {
			st, _ := item.(map[string]any)
			name := stringField(st, "name")
			if ep := episodes[name]; ep != nil && !ep.released && crashedOrBackingOff(st) {
				continue
			}
			if reason := containerStatusReason(st); reason != "" && podStatusVerdict(list.prefix+reason) == verdictFailing {
				return name, list.prefix + reason, true
			}
		}
	}
	return "", "", false
}

// crashedOrBackingOff says a container status is a terminated instance or the back-off after one.
func crashedOrBackingOff(st map[string]any) bool {
	if _, ok := nestedMap(st, "state", "terminated"); ok {
		return true
	}
	waiting, _ := nestedMap(st, "state", "waiting")
	return stringField(waiting, "reason") == "CrashLoopBackOff"
}

// containerStatusReason is one container's status as the pod reader words it, empty for a
// container running, with no state, or that exited cleanly.
func containerStatusReason(st map[string]any) string {
	if waiting, _ := nestedMap(st, "state", "waiting"); stringField(waiting, "reason") != "" {
		return stringField(waiting, "reason")
	}
	term, ok := nestedMap(st, "state", "terminated")
	switch {
	case !ok:
		return ""
	case stringField(term, "reason") != "":
		return stringField(term, "reason")
	case signalOf(term) != 0:
		return "Signal:" + strconv.FormatInt(signalOf(term), 10)
	}
	exitCode, _, _ := unstructured.NestedInt64(term, "exitCode")
	if exitCode == 0 {
		return ""
	}
	return "ExitCode:" + strconv.FormatInt(exitCode, 10)
}

// recoveryEpisodesOf reads a pod's episodes by container name, none for a pod with none.
func recoveryEpisodesOf(ctx context.Context, st stmts, podUID string) (map[string]*recoveryEpisode, error) {
	rows, err := st.Query(ctx, stmtSelectRecoveryEpisodes, podUID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out map[string]*recoveryEpisode
	for rows.Next() {
		var name string
		ep := &recoveryEpisode{}
		if err := rows.Scan(&name, &ep.crashes, &ep.seeded, &ep.ended, &ep.failingSince, &ep.instance,
			&ep.runningSince, &ep.readySince, &ep.released); err != nil { // coverage:ignore each column is the type it scans into
			return nil, err
		}
		if out == nil {
			out = map[string]*recoveryEpisode{}
		}
		out[name] = ep
	}
	return out, rows.Err()
}

// recoveryEpisodeRow is one pod_recovery_episodes row as stmtInsertRecoveryEpisodes binds it. A
// zero value is left out, which the statement reads as NULL.
type recoveryEpisodeRow struct {
	Name         string `json:"name"`
	Crashes      int    `json:"crashes"`
	Seeded       bool   `json:"seeded"`
	Ended        int64  `json:"ended"`
	FailingSince int64  `json:"failing_since,omitempty"`
	Instance     string `json:"instance,omitempty"`
	RunningSince int64  `json:"running_since,omitempty"`
	ReadySince   int64  `json:"ready_since,omitempty"`
	Released     bool   `json:"released"`
	Deadline     int64  `json:"deadline,omitempty"`
}

// storedRestartsOf is the restarts the cache holds for each of the pod's containers, by name,
// before this write replaces them. It is read only for a pod with an episode, where a restart
// count can fall, or a restarted container, where a crash the cache did not see shows.
func storedRestartsOf(ctx context.Context, st stmts, row objectRow, episodes map[string]*recoveryEpisode) (map[string]int64, error) {
	if !slices.ContainsFunc(row.recovery, func(c recoveryContainer) bool {
		return episodes[c.name] != nil || c.restarts > 0
	}) {
		return nil, nil
	}
	rows, err := st.Query(ctx, stmtSelectContainerRestarts, row.UID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var name string
		var restarts int64
		if err := rows.Scan(&name, &restarts); err != nil { // coverage:ignore each column is the type it scans into
			return nil, err
		}
		out[name] = restarts
	}
	return out, rows.Err()
}

// writeRecoveryEpisodes steps the pod's episodes, before, through the row's containers at the
// write's clock, stores what they become, and returns the pod's status read through them.
func writeRecoveryEpisodes(ctx context.Context, st stmts, row objectRow, before map[string]*recoveryEpisode, stamp writeStamp) (objectStatus, error) {
	stored, err := storedRestartsOf(ctx, st, row, before)
	if err != nil {
		return objectStatus{}, err
	}
	after := map[string]*recoveryEpisode{}
	var rows []recoveryEpisodeRow
	for _, c := range row.recovery {
		seen, ok := stored[c.name]
		if !ok {
			seen = -1
		}
		ep := stepRecovery(before[c.name], c, seen, stamp.wall, stamp.relisted)
		if ep == nil {
			continue
		}
		after[c.name] = ep
		rows = append(rows, recoveryEpisodeRow{
			Name: c.name, Crashes: ep.crashes, Seeded: ep.seeded,
			Ended: ep.ended, FailingSince: ep.failingSince, Instance: ep.instance,
			RunningSince: ep.runningSince, ReadySince: ep.readySince, Released: ep.released,
			Deadline: ep.deadline(c.probed),
		})
	}
	if len(before) > 0 {
		if _, err := st.Exec(ctx, stmtDeleteRecoveryEpisodesOfPod, row.UID); err != nil {
			return objectStatus{}, err
		}
	}
	if len(rows) > 0 {
		episodesJSON, err := rowsJSON(rows)
		if err != nil { // coverage:ignore plain values always marshal
			return objectStatus{}, err
		}
		if _, err := st.Exec(ctx, stmtInsertRecoveryEpisodes, row.UID, episodesJSON); err != nil {
			return objectStatus{}, err
		}
	}
	return podRecoveryStatus(row.podBody, row.objectStatus, row.recovery, after), nil
}
