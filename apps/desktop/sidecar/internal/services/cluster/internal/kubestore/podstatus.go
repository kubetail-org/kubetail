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
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// A pod's status as kubectl's `printPod` reads it, and the verdict on it: what the dashboard
// draws for a pod, and nothing else reads. Kubernetes defines no such status, so a query reads
// the phase, conditions and containers instead.

// okStatuses are the statuses of a pod that runs or has finished cleanly.
var okStatuses = map[string]bool{"Running": true, "Completed": true, "Succeeded": true}

// pendingReasons are the statuses of a pod on its way up: the phase before it runs, a scheduling
// gate, the kubelet's waiting reasons for a container it is still starting, a pod not yet ready,
// a proven retry (podrecovery.go) and one being deleted. Every other status is a failure: a
// terminated container's reason (Completed aside), the kubelet's reason for a container it
// cannot start or keeps restarting, a retry not yet proven, a pod-level reason, and a phase of
// Failed or Unknown. An init container's carries an `Init:` prefix.
var pendingReasons = map[string]bool{
	"Pending":                 true,
	"SchedulingGated":         true,
	"ContainerCreating":       true,
	"PodInitializing":         true,
	"Unallocated":             true,
	"RestartingAllContainers": true,
	"NotReady":                true,
	recoveringRunning:         true,
	"Terminating":             true,
}

// podStatus reads a pod body's status, empty for a pod with no status yet. The verdict is the
// label's, except that a running pod reads NotReady, and pending, until it is ready, and a pod
// in phase Failed is failing whatever its label. Its time is the one on the fact the label came
// from: the Ready condition's for a reading readiness decides.
func podStatus(pod map[string]any, conditions []conditionRow) objectStatus {
	label, at := podReason(pod, conditions)
	if label == "" {
		return objectStatus{}
	}
	verdict := podStatusVerdict(label)
	phase, _, _ := unstructured.NestedString(pod, "status", "phase")
	switch {
	case phase == "Failed":
		verdict = verdictFailing
	case label == "Running" && !conditionIsTrue(conditions, "Ready"):
		label, verdict = "NotReady", verdictPending
	}
	// Readiness decides only these readings; any other the Ready time may predate by hours.
	if label == "Running" || label == "NotReady" {
		_, at = conditionOf(conditions, "Ready")
	}
	return objectStatus{Label: label, Verdict: verdict, ClusterAt: at}
}

// podStatusVerdict is the verdict on a status alone: ok, pending for a pod on its way up or an
// init container's progress (`Init:1/2`), else failing.
func podStatusVerdict(status string) string {
	if okStatuses[status] {
		return verdictOK
	}
	reason, initializing := strings.CutPrefix(status, "Init:")
	if pendingReasons[reason] || (initializing && isInitProgress(reason)) {
		return verdictPending
	}
	return verdictFailing
}

// isInitProgress says a status is an init container's place in the order, `1/2`.
func isInitProgress(reason string) bool {
	done, total, ok := strings.Cut(reason, "/")
	_, doneErr := strconv.Atoi(done)
	_, totalErr := strconv.Atoi(total)
	return ok && doneErr == nil && totalErr == nil
}

// podReason mirrors kubectl's printPod, and gives the time on the fact its label came from: a
// container's termination, a scheduling gate or the pod's deletion, 0 for any other. The bare
// status.phase misreads a crash-looping pod (phase Running), an initializing one and a
// terminating one: the status that matters lives in the containers' states.
func podReason(pod map[string]any, conditions []conditionRow) (label string, at int64) {
	phase, _, _ := unstructured.NestedString(pod, "status", "phase")
	reason, _, _ := unstructured.NestedString(pod, "status", "reason")
	label = reason
	if label == "" {
		label = phase
	}
	// A scheduling gate holds the pod before it has containers; kubectl lets their states
	// override it.
	if scheduled, _ := findCondition(conditions, "PodScheduled"); scheduled.Reason != nil && *scheduled.Reason == "SchedulingGated" {
		label, at = "SchedulingGated", millisOf(scheduled.TransitionedAt)
	}

	// Init containers first: the first one not cleanly finished decides the status.
	initStatuses := nestedSlice(pod, "status", "initContainerStatuses")
	initSpecs := nestedSlice(pod, "spec", "initContainers")
	initTotal := len(initSpecs)
	if initTotal == 0 {
		initTotal = len(initStatuses)
	}
	initializing := false
	for i, item := range initStatuses {
		c, _ := item.(map[string]any)
		term, terminated := nestedMap(c, "state", "terminated")
		waiting, _ := nestedMap(c, "state", "waiting")
		exitCode, hasExitCode, _ := unstructured.NestedInt64(term, "exitCode")
		started, _, _ := unstructured.NestedBool(c, "started")
		if (terminated && hasExitCode && exitCode == 0) || (started && isRestartableInit(initSpecs, c)) {
			continue
		}
		waitingReason := stringField(waiting, "reason")
		at = millisAt(term, "finishedAt")
		switch {
		case terminated && stringField(term, "reason") != "":
			label = "Init:" + stringField(term, "reason")
		case terminated && signalOf(term) != 0:
			label = "Init:Signal:" + strconv.FormatInt(signalOf(term), 10)
		case terminated:
			label = "Init:ExitCode:" + strconv.FormatInt(exitCode, 10)
		case waitingReason != "" && waitingReason != "PodInitializing":
			label = "Init:" + waitingReason
		default:
			label = "Init:" + strconv.Itoa(i) + "/" + strconv.Itoa(initTotal)
		}
		initializing = true
		break
	}

	// Regular containers: the last one wins, as kubectl scans them in reverse.
	if !initializing || conditionIsTrue(conditions, "Initialized") {
		hasRunning := false
		for _, item := range slices.Backward(nestedSlice(pod, "status", "containerStatuses")) {
			c, _ := item.(map[string]any)
			term, terminated := nestedMap(c, "state", "terminated")
			waiting, _ := nestedMap(c, "state", "waiting")
			_, running := nestedMap(c, "state", "running")
			ready, _, _ := unstructured.NestedBool(c, "ready")
			finishedAt := millisAt(term, "finishedAt")
			switch {
			case stringField(waiting, "reason") != "":
				label, at = stringField(waiting, "reason"), 0
			case stringField(term, "reason") != "":
				label, at = stringField(term, "reason"), finishedAt
			case terminated && signalOf(term) != 0:
				label, at = "Signal:"+strconv.FormatInt(signalOf(term), 10), finishedAt
			case terminated:
				exitCode, _, _ := unstructured.NestedInt64(term, "exitCode")
				label, at = "ExitCode:"+strconv.FormatInt(exitCode, 10), finishedAt
			case ready && running:
				hasRunning = true
			}
		}
		// A restarted-and-recovered container leaves a stale Completed from its last
		// termination.
		if label == "Completed" && hasRunning {
			label, at = "NotReady", 0
			if conditionIsTrue(conditions, "Ready") {
				label = "Running"
			}
		}
	}

	// Deletion wins over everything except a pod already in a terminal phase.
	if deleting, _, _ := unstructured.NestedString(pod, "metadata", "deletionTimestamp"); deleting != "" {
		switch {
		case reason == "NodeLost":
			label, at = "Unknown", deletionRequestedAt(pod)
		case phase != "Succeeded" && phase != "Failed":
			label, at = "Terminating", deletionRequestedAt(pod)
		}
	}
	return label, at
}

// isRestartableInit says an init container is a native sidecar (restartPolicy Always), which
// keeps running past initialization, so a started one does not hold the pod in an Init: state.
func isRestartableInit(specs []any, status map[string]any) bool {
	name := stringField(status, "name")
	for _, item := range specs {
		spec, _ := item.(map[string]any)
		if stringField(spec, "name") == name && stringField(spec, "restartPolicy") == "Always" {
			return true
		}
	}
	return false
}

// signalOf is a terminated state's signal, 0 for none.
func signalOf(term map[string]any) int64 {
	signal, _, _ := unstructured.NestedInt64(term, "signal")
	return signal
}
