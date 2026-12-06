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
// from an ordinary start, so each write replays every retrying container's
// container_status_history into an episode, and reads the pod's status through them. A pod
// that reads recovering has a pod_incidents row, which says when time alone will recover it.
// The rules are the object status ADR's
// (docs/adr/2026-12-01-judge-each-objects-status-in-the-sidecar.md).
//
// The history holds only the bodies the cache saw, so it misses some of what happened between
// two of them. Where the evidence is short the rules hold a pod pending or failing too long,
// never too briefly: only the kubelet's own times for a crashed instance lower a count, and
// only where a body proves which crashes came after it.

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
	// missing says the observation carries no status for the container, so restarts reads 0
	// and says nothing of its instances.
	missing bool
	// state is running, waiting or terminated, empty when the kubelet has reported none.
	state string
	// reason is the waiting state's.
	reason string
	ready  bool
	// containerID is the running instance's.
	containerID string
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

// termination is one ended instance as a body shows it: its container ID, and how long it ran
// by the kubelet's clock, -1 when unknown.
type termination struct {
	containerID string
	run         int64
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

// recoveryContainersOf reads a pod body's restarted containers, each as its status shows it:
// restartable init sidecars, then regular containers, each in spec order.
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
				probed: probed}
			var status containerRow
			if st, ok := statuses[c.name]; ok {
				readStatus(&status, st)
			}
			out = append(out, c.observe(status))
		}
	}
	return out
}

// observe is the container as status shows it: a containers row, or a container_status_history
// row. Neither carries a status for a container the body had none for. Only c's spec is kept.
func (c recoveryContainer) observe(status containerRow) recoveryContainer {
	out := recoveryContainer{name: c.name, policy: c.policy, rules: c.rules, probed: c.probed,
		last: termination{run: -1}, prior: termination{run: -1}}
	if status.State == nil && status.Restarts == nil {
		out.missing = true
		return out
	}
	out.state = deref(status.State)
	out.ready = status.Ready != nil && *status.Ready == 1
	if status.Restarts != nil {
		out.restarts = *status.Restarts
	}
	last := terminationOf(status.LastContainerID, status.LastStartedAt, status.LastFinishedAt)
	switch out.state {
	case "running":
		out.containerID = deref(status.ContainerID)
	case "waiting":
		out.reason = deref(status.Reason)
	case "terminated":
		out.lost = deref(status.Reason) == "ContainerStatusUnknown"
		out.exitCode = status.ExitCode
		out.last, out.prior = terminationOf(status.ContainerID, status.StartedAt, status.FinishedAt), last
		return out
	}
	out.exitCode, out.last = status.LastExitCode, last
	return out
}

// terminationOf is the termination of the instance containerID names, which ran from started
// to finished.
func terminationOf(containerID *string, started, finished *int64) termination {
	t := termination{containerID: deref(containerID), run: -1}
	if started != nil && finished != nil {
		t.run = *finished - *started
	}
	return t
}

// deref is the string s points to, empty for none.
func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// terminationCount is how many of the container's instances the body proves have terminated.
// The newest has terminated too once its state is terminated or backing off, but for one the
// runtime lost, which the kubelet's count already takes in. It is a floor: an instance that
// terminated behind another waiting reason is not counted until the next one starts.
func (c recoveryContainer) terminationCount() int64 {
	if c.state == "terminated" && !c.lost || c.backingOff() {
		return c.restarts + 1
	}
	return c.restarts
}

// recoveryEpisode is one container's recovery: how many of its instances crashed since one last
// ran ten minutes, and the windows its current instance is timed by, on the cache's clock. Each
// write replays it from the container's history, so it outlives a recovery and the next crash is
// counted from it.
type recoveryEpisode struct {
	crashCount int
	// crashCountInferred says crashCount was inferred from a first sight mid-loop rather than
	// counted.
	crashCountInferred bool
	// terminationCount is how many of the container's instances had terminated at the last
	// observation, which the next is counted from.
	terminationCount int64
	// runningID is the container ID of the running instance the windows time; runningSeenAt
	// and readySeenAt are when the cache first saw it running and ready, 0 for not.
	runningID                  string
	runningSeenAt, readySeenAt int64
	// failingSeenAt is when the cache counted the crash that made the episode failing, 0 while
	// it is not. A recovery keeps it, so a pod that fails again is dated from here.
	failingSeenAt int64
	// recovered says the pod reads as usual: a pending retry has shown its stable window, or an
	// instance has run ten minutes. The next crash counted takes it back.
	recovered bool
}

// stepRecovery is the episode after one observation of c at now, nil for none: what the clock
// made of it since the last, what the observation records, then what the clock makes of that.
// stored is recordRecovery's.
func stepRecovery(ep *recoveryEpisode, c recoveryContainer, stored, now int64) *recoveryEpisode {
	if ep != nil {
		ep.judge(c.probed, now)
	}
	ep = recordRecovery(ep, c, stored, now)
	if ep != nil {
		ep.judge(c.probed, now)
	}
	return ep
}

// recordRecovery is the episode with one observation of c at now counted and timed, nil for
// none. Each instance that terminated since the last observation is a crash, seen or not. stored is
// the restarts the last observation showed, -1 for none.
func recordRecovery(ep *recoveryEpisode, c recoveryContainer, stored, now int64) *recoveryEpisode {
	if c.missing {
		// A body without the container's status proves nothing terminated and nothing reset, so the
		// count keeps what the next status is counted from.
		if ep != nil {
			ep.time(c, now)
		}
		return ep
	}
	if c.state == "terminated" && !c.crashed() {
		// The kubelet does not restart this exit, so nothing is recovering: a clean one under
		// OnFailure, or one no rule or policy retries. A pod-wide restart can still start the
		// container again, so an episode keeps its count, recovered.
		if ep == nil {
			return nil
		}
		ep.terminationCount, ep.recovered = c.terminationCount(), true
		ep.time(c, now)
		return ep
	}
	// A first sight counts only the crash it shows, and so does a restart count that fell.
	terminated, since := c.terminationCount(), stored
	if ep != nil {
		since = ep.terminationCount
	}
	var crashes int64
	if since >= 0 {
		crashes = terminated - since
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
		ep.crashCount += int(crashes)
		ep.recovered = false
	}
	// A first sight of a container backing off after several short runs has come in on an
	// established loop: an inference, so the detail names no count.
	if since < 0 && !ep.failing() && c.backingOff() && c.restarts >= recoveryFailingAt &&
		c.last.run >= 0 && c.last.run < recoveryResetAfter {
		ep.crashCount, ep.crashCountInferred = recoveryFailingAt, true
	}
	// A waiting reason other than a back-off shows one fewer terminated instance under the same
	// restartCount, so only a count that fell lowers what the next crash is counted from.
	if terminated > ep.terminationCount || c.restarts < stored {
		ep.terminationCount = terminated
	}
	if ep.startAgain(c, int(crashes)) {
		// A run of ten minutes ended the failure before it: a new one is dated afresh.
		ep.failingSeenAt = 0
	}
	switch {
	case !ep.failing():
		ep.failingSeenAt = 0
	case ep.failingSeenAt == 0:
		ep.failingSeenAt = now
	}
	if crashes > 0 {
		// A crash ended the instance being timed, whatever ID the next one shows.
		ep.runningID, ep.runningSeenAt, ep.readySeenAt = "", 0, 0
	}
	ep.time(c, now)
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
// after it. It says whether it lowered the count.
func (ep *recoveryEpisode) startAgain(c recoveryContainer, crashes int) bool {
	carried := c.last
	if c.state == "terminated" {
		carried = c.prior
	}
	since := ep.crashCount
	switch {
	case c.state == "terminated" && c.last.run >= recoveryResetAfter:
		since = 1
	case carried.run >= recoveryResetAfter && ep.runningID != "" && carried.containerID == ep.runningID && crashes > 0:
		since = crashes
	}
	if since >= ep.crashCount {
		return false
	}
	ep.crashCount, ep.crashCountInferred = since, false
	return true
}

// judge recovers the episode once recoversAt has passed at now.
func (ep *recoveryEpisode) judge(probed bool, now int64) {
	if at := ep.recoversAt(probed); at != 0 && now >= at {
		ep.recovered = true
	}
}

// failing says the episode holds its pod failing.
func (ep *recoveryEpisode) failing() bool {
	return ep.crashCount >= recoveryFailingAt
}

// stableSince is when the instance's stable window began, 0 for not: when it became ready, or
// started running when it has no readiness probe.
func (ep *recoveryEpisode) stableSince(probed bool) int64 {
	if probed {
		return ep.readySeenAt
	}
	return ep.runningSeenAt
}

// recoversAt is when the episode recovers with no new observation, 0 for never: the end of a
// pending retry's stable window, or of an instance's ten-minute run.
func (ep *recoveryEpisode) recoversAt(probed bool) int64 {
	if ep.recovered || ep.runningSeenAt == 0 {
		return 0
	}
	at := ep.runningSeenAt + recoveryResetAfter
	if start := ep.stableSince(probed); !ep.failing() && start != 0 {
		at = min(at, start+recoveryStableAfter)
	}
	return at
}

// time moves the instance's windows to what c shows at now.
func (ep *recoveryEpisode) time(c recoveryContainer, now int64) {
	if c.state != "running" {
		ep.runningID, ep.runningSeenAt, ep.readySeenAt = "", 0, 0
		return
	}
	if ep.runningSeenAt == 0 || c.containerID != ep.runningID {
		ep.runningID, ep.runningSeenAt, ep.readySeenAt = c.containerID, now, 0
	}
	switch {
	case !c.ready:
		ep.readySeenAt = 0
	case ep.readySeenAt == 0:
		ep.readySeenAt = now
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

// recovering says an episode holds its pod's reading: one not recovered.
func recovering(episodes map[string]*recoveryEpisode) bool {
	for _, ep := range episodes {
		if !ep.recovered {
			return true
		}
	}
	return false
}

// podRecoveryStatus is a pod's status read through its containers' episodes, keyed by container
// name. A pod with no status, a finished or deleted one, and one with no episode in view read as
// ordinary. A sibling failing for its own reason wins over any episode, labelled with that
// reason and dated by its termination. A recovery reading carries no cluster time: none dates
// the episode.
func podRecoveryStatus(pod map[string]any, ordinary objectStatus, containers []recoveryContainer, episodes map[string]*recoveryEpisode) objectStatus {
	if ordinary.Label == "" || finishedOrDeleted(pod) {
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
		if ep == nil || ep.recovered {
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
	if name, reason, at, ok := independentFailure(pod, episodes); ok {
		return objectStatus{Label: reason, Verdict: verdictFailing, ClusterAt: at,
			Detail: fmt.Sprintf("%s reads %s.", name, reason)}
	}
	status := objectStatus{Label: recoveryLabels[leadC.stage()], Verdict: verdictPending,
		Detail: leadC.recoveryDetail(lead)}
	if lead.failing() {
		status.Verdict, status.FirstSeenAt = verdictFailing, lead.failingSeenAt
	}
	return status
}

// recoveryDetail is the sentence explaining the container's retry. It names no time, so it
// stays true until the next write.
func (c recoveryContainer) recoveryDetail(ep *recoveryEpisode) string {
	switch c.stage() {
	case recoveryWaiting:
		switch {
		case ep.crashCountInferred:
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
// back-off its episode in view already reads. at is its termination's finishedAt, as the pod
// reader dates it, 0 for a waiting reason.
func independentFailure(pod map[string]any, episodes map[string]*recoveryEpisode) (name, reason string, at int64, ok bool) {
	for _, list := range []struct{ field, prefix string }{{"initContainerStatuses", "Init:"}, {"containerStatuses", ""}} {
		for _, item := range nestedSlice(pod, "status", list.field) {
			st, _ := item.(map[string]any)
			name := stringField(st, "name")
			if ep := episodes[name]; ep != nil && !ep.recovered && crashedOrBackingOff(st) {
				continue
			}
			if reason := containerStatusReason(st); reason != "" && podStatusVerdict(list.prefix+reason) == verdictFailing {
				term, _ := nestedMap(st, "state", "terminated")
				return name, list.prefix + reason, millisAt(term, "finishedAt"), true
			}
		}
	}
	return "", "", 0, false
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

// statusChange is one container_status_history row: the container's status as a body showed
// it, at the cache's clock.
type statusChange struct {
	name   string
	at     int64
	status containerRow
}

// statusChangesOf reads a pod's container_status_history, by container name, oldest first.
func statusChangesOf(ctx context.Context, st stmts, podUID string) (map[string][]statusChange, error) {
	rows, err := st.Query(ctx, stmtSelectContainerStatusHistoryOfPod, podUID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]statusChange{}
	for rows.Next() {
		var h statusChange
		s := &h.status
		if err := rows.Scan(&h.name, &h.at, &s.State, &s.Reason, &s.ExitCode, &s.StartedAt, &s.FinishedAt,
			&s.Ready, &s.Restarts, &s.LastExitCode, &s.LastContainerID, &s.LastStartedAt, &s.LastFinishedAt,
			&s.ContainerID); err != nil { // coverage:ignore each column is the type it scans into
			return nil, err
		}
		out[h.name] = append(out[h.name], h)
	}
	return out, rows.Err()
}

// replayRecovery is c's episode at now, nil for none: each of its history's changes observed in
// turn, oldest first, then what the clock makes of the last. The observation before each is what
// the next is counted from; the first has none.
func replayRecovery(c recoveryContainer, history []statusChange, now int64) *recoveryEpisode {
	var ep *recoveryEpisode
	stored := int64(-1)
	for _, h := range history {
		seen := c.observe(h.status)
		ep = stepRecovery(ep, seen, stored, h.at)
		stored = -1
		if !seen.missing {
			stored = seen.restarts
		}
	}
	if ep != nil {
		ep.judge(c.probed, now)
	}
	return ep
}

// mayBeRecovering says c's history may hold an episode: it has restarted or crashed, or the
// body has no status to say.
func mayBeRecovering(c recoveryContainer) bool {
	return c.missing || c.restarts > 0 || c.crashed() || c.backingOff()
}

// recoversAt is when time alone recovers a pod whose episodes are these, 0 for never: the
// earliest end of a window that has begun.
func recoversAt(containers []recoveryContainer, episodes map[string]*recoveryEpisode) int64 {
	var at int64
	for _, c := range containers {
		if ep := episodes[c.name]; ep != nil {
			if next := ep.recoversAt(c.probed); next != 0 && (at == 0 || next < at) {
				at = next
			}
		}
	}
	return at
}

// hasPodIncident says the pod has an open incident: it read recovering at its last write.
func hasPodIncident(ctx context.Context, st stmts, podUID string) (bool, error) {
	var n int
	err := st.QueryRow(ctx, stmtCountPodIncidents, podUID).Scan(&n)
	return n > 0, err
}

// writePodRecovery replays the pod's episodes from its history at the write's clock, records
// whether it is recovering in pod_incidents, and returns its status read through them. It runs
// after the write's history, which holds the body being written. incident says the pod has one
// open. A pod with none, whose containers show no restart, has no episode to read.
func writePodRecovery(ctx context.Context, st stmts, row objectRow, stamp writeStamp, incident bool) (objectStatus, error) {
	if !incident && !slices.ContainsFunc(row.recovery, mayBeRecovering) {
		return row.objectStatus, nil
	}
	history, err := statusChangesOf(ctx, st, row.UID)
	if err != nil {
		return objectStatus{}, err
	}
	episodes := map[string]*recoveryEpisode{}
	for _, c := range row.recovery {
		if ep := replayRecovery(c, history[c.name], stamp.wall); ep != nil {
			episodes[c.name] = ep
		}
	}
	if recovering(episodes) {
		_, err = st.Exec(ctx, stmtUpsertPodIncident, row.UID, stamp.wall, nullableInt64(recoversAt(row.recovery, episodes)))
	} else {
		_, err = st.Exec(ctx, stmtDeletePodIncidentOfPod, row.UID)
	}
	if err != nil {
		return objectStatus{}, err
	}
	return podRecoveryStatus(row.podBody, row.objectStatus, row.recovery, episodes), nil
}
