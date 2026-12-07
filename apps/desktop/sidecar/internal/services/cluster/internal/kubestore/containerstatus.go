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
	"slices"
	"strconv"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// A container's own status, in the words a pod's status uses, with no `Init:` prefix: its
// waiting or terminated reason as kubectl prints it, Running, NotReady, or a retry's
// Recovering label (podrecovery.go). The pod's status is read from these alone (podstatus.go),
// and each is stored on its containers row.

// podContainer is one entry of a pod's container status lists, as its status is read.
type podContainer struct {
	name string
	// position is the container's place in its spec's list.
	position int
	// holdsPod says an init container keeps its pod initializing: it has not finished
	// cleanly, and is not a native sidecar that has started.
	holdsPod bool
	// isSidecar says an init container is a native sidecar (restartPolicy Always).
	isSidecar bool
	// restartCount is the container's restartCount, and containerID the id of the instance it
	// runs, "" for none: together they tell a stored reading of an earlier run from one of the
	// run it is on now.
	restartCount int64
	containerID  string
	// retry is the run the container is retrying, when retrying says it is on one.
	retry    retry
	retrying bool
	// status is the container's status, empty for a container with no state yet, and
	// statusExpiresAt when it stops being true, 0 for a status that holds until the next
	// update.
	status          objectStatus
	statusExpiresAt int64
	// retryFirstSeenAt is when the cache first saw its retry, by its clock, 0 for none.
	retryFirstSeenAt int64
	// isCrashLoopRetry is 1 for a container that reads as recovering on a crash loop's retry
	// (retry.crashLoop).
	isCrashLoopRetry int64
}

// readContainers reads each container of specs, a spec list, that has a status in statuses, its
// status list; isInit says they are init containers. retries says the pod can be recovering.
func readContainers(specs, statuses []any, isInit, retries bool) []podContainer {
	byName := statusesByName(statuses)
	var out []podContainer
	for i, item := range specs {
		spec, _ := item.(map[string]any)
		if c, ok := byName[stringField(spec, "name")]; ok {
			out = append(out, readContainer(c, spec, i, isInit, retries))
		}
	}
	return out
}

// readContainer reads one entry of status.containerStatuses, or of initContainerStatuses for
// isInit, given its container's spec and its place in the spec's list. retries says the pod can
// be recovering.
func readContainer(c, spec map[string]any, position int, isInit, retries bool) podContainer {
	out := podContainer{name: stringField(c, "name"), position: position, restartCount: intAt(c, "restartCount")}
	waiting, _ := nestedMap(c, "state", "waiting")
	term, terminated := nestedMap(c, "state", "terminated")
	_, running := nestedMap(c, "state", "running")
	ready, _, _ := unstructured.NestedBool(c, "ready")

	reason, at := stringField(waiting, "reason"), int64(0)
	if reason == "" && terminated {
		reason, at = terminatedLabel(term), millisAt(term, "finishedAt")
	}
	if isInit {
		// A native sidecar (restartPolicy Always) keeps running past initialization, and only
		// it can be ready: any other init container that runs reads Running.
		out.isSidecar = stringField(spec, "restartPolicy") == "Always"
		started, _, _ := unstructured.NestedBool(c, "started")
		exitCode, hasExitCode, _ := unstructured.NestedInt64(term, "exitCode")
		out.holdsPod = !(terminated && hasExitCode && exitCode == 0) && !(out.isSidecar && started)
		out.status = containerStatusOf(reason, at, running, ready || !out.isSidecar)
	} else {
		out.status = containerStatusOf(reason, at, running, ready)
	}
	if running {
		out.containerID = stringField(c, "containerID")
	}
	if retries {
		_, probed := nestedMap(spec, "readinessProbe")
		out.retry, out.retrying = retryOf(c, probed, ready)
	}
	return out
}

// containerStatusOf is a container's ordinary status: its waiting or terminated reason, else
// Running when it runs ready and NotReady when it runs not ready, else none.
func containerStatusOf(reason string, at int64, running, ready bool) objectStatus {
	switch {
	case reason != "":
		return objectStatus{Label: reason, Verdict: podStatusVerdict(reason), ClusterAt: at}
	case running && ready:
		return objectStatus{Label: "Running", Verdict: verdictOK}
	case running:
		return objectStatus{Label: "NotReady", Verdict: verdictPending}
	}
	return objectStatus{}
}

// terminatedLabel is a terminated state's label as kubectl prints it: its reason, else the
// signal that killed it, else its exit code. A stated exit code of 0 with neither reads
// Completed, since a runtime may leave the reason out.
func terminatedLabel(term map[string]any) string {
	if reason := stringField(term, "reason"); reason != "" {
		return reason
	}
	if signal, _, _ := unstructured.NestedInt64(term, "signal"); signal != 0 {
		return "Signal:" + strconv.FormatInt(signal, 10)
	}
	exitCode, hasExitCode, _ := unstructured.NestedInt64(term, "exitCode")
	if hasExitCode && exitCode == 0 {
		return "Completed"
	}
	return "ExitCode:" + strconv.FormatInt(exitCode, 10)
}

// containers is the pod's containers, init containers first, each list in its order.
func (p podReading) containers() []podContainer {
	return slices.Concat(p.inits, p.regulars)
}

// withStatuses is rows with each container's status columns set from its status by name. A
// row with no status beside it keeps none.
func (p podReading) withStatuses(rows []containerRow) []containerRow {
	byName := make(map[string]podContainer, len(p.inits)+len(p.regulars))
	for _, c := range p.containers() {
		byName[c.name] = c
	}
	out := slices.Clone(rows)
	for i := range out {
		c := byName[out[i].Name]
		out[i].StatusLabel = nonEmpty(c.status.Label)
		out[i].StatusVerdict = nonEmpty(c.status.Verdict)
		out[i].StatusExpiresAt = nonZero(c.statusExpiresAt)
		out[i].RetryFirstSeenAt = nonZero(c.retryFirstSeenAt)
		out[i].IsCrashLoopRetry = c.isCrashLoopRetry
	}
	return out
}

// nonEmpty is s, nil for "".
func nonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// nonZero is n, nil for 0.
func nonZero(n int64) *int64 {
	if n == 0 {
		return nil
	}
	return &n
}
