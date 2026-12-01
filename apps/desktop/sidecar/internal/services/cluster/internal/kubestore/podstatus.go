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
// draws for a pod, and nothing else reads. Kubernetes defines no such status, so a query reads the phase,
// conditions and containers instead.

// What a pod's status amounts to, as status_verdict stores it.
const (
	verdictOK      = "ok"
	verdictPending = "pending"
	verdictFailing = "failing"
)

// failingReasons are the statuses that mean a pod is broken, rather than on its way somewhere.
// An init container's carries an `Init:` prefix.
var failingReasons = map[string]bool{
	"CrashLoopBackOff":           true,
	"Error":                      true,
	"Failed":                     true,
	"Evicted":                    true,
	"OOMKilled":                  true,
	"ImagePullBackOff":           true,
	"ErrImagePull":               true,
	"InvalidImageName":           true,
	"CreateContainerError":       true,
	"CreateContainerConfigError": true,
	"RunContainerError":          true,
	"ContainerStatusUnknown":     true,
}

// readPodStatus reads a pod body's status and the verdict on it, both empty for a pod with no
// status yet. The verdict is the status's, except that a running pod is healthy only once it is
// ready, and a pod in phase Failed is failing whatever its reason (DeadlineExceeded).
func readPodStatus(pod map[string]any, conditions []conditionRow) (reason, verdict string) {
	reason = podReason(pod, conditions)
	if reason == "" {
		return "", ""
	}
	phase, _, _ := unstructured.NestedString(pod, "status", "phase")
	switch {
	case phase == "Failed":
		return reason, verdictFailing
	case reason == "Running" && !conditionIsTrue(conditions, "Ready"):
		return reason, verdictPending
	}
	return reason, podStatusVerdict(reason)
}

// podStatusVerdict is the verdict on a status alone.
func podStatusVerdict(status string) string {
	if status == "Running" || status == "Completed" || status == "Succeeded" {
		return verdictOK
	}
	reason := strings.TrimPrefix(status, "Init:")
	if failingReasons[reason] || strings.HasPrefix(reason, "Signal:") || strings.HasPrefix(reason, "ExitCode:") {
		return verdictFailing
	}
	return verdictPending
}

// podReason mirrors kubectl's printPod. The bare status.phase misreads a crash-looping pod
// (phase Running), an initializing one and a terminating one: the status that matters lives in
// the containers' states.
func podReason(pod map[string]any, conditions []conditionRow) string {
	phase, _, _ := unstructured.NestedString(pod, "status", "phase")
	reason, _, _ := unstructured.NestedString(pod, "status", "reason")
	label := reason
	if label == "" {
		label = phase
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
			switch {
			case stringField(waiting, "reason") != "":
				label = stringField(waiting, "reason")
			case stringField(term, "reason") != "":
				label = stringField(term, "reason")
			case terminated && signalOf(term) != 0:
				label = "Signal:" + strconv.FormatInt(signalOf(term), 10)
			case terminated:
				exitCode, _, _ := unstructured.NestedInt64(term, "exitCode")
				label = "ExitCode:" + strconv.FormatInt(exitCode, 10)
			case ready && running:
				hasRunning = true
			}
		}
		// A restarted-and-recovered container leaves a stale Completed from its last
		// termination.
		if label == "Completed" && hasRunning {
			label = "NotReady"
			if conditionIsTrue(conditions, "Ready") {
				label = "Running"
			}
		}
	}

	// Deletion wins over everything except a pod already in a terminal phase.
	if deleting, _, _ := unstructured.NestedString(pod, "metadata", "deletionTimestamp"); deleting != "" {
		switch {
		case reason == "NodeLost":
			label = "Unknown"
		case phase != "Succeeded" && phase != "Failed":
			label = "Terminating"
		}
	}
	return label
}

// statusChangedAt is when a pod's Ready condition last changed, else when it started, else when it
// was created, in unix milliseconds: when its problem, if it has one, can be said to have
// begun. Kubernetes records no time for a container's waiting state. 0 is no time at all.
func statusChangedAt(pod *unstructured.Unstructured, conditions []conditionRow) int64 {
	for _, c := range conditions {
		if c.Type == "Ready" && c.TransitionedAt != nil {
			return *c.TransitionedAt
		}
	}
	if started := timeAt(pod.Object, "status", "startTime"); started != nil {
		return *started
	}
	if created := pod.GetCreationTimestamp(); !created.IsZero() {
		return created.UnixMilli()
	}
	return 0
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

// nestedMap reads a map without a copy, and whether it is there.
func nestedMap(obj map[string]any, fields ...string) (map[string]any, bool) {
	v, found, err := unstructured.NestedFieldNoCopy(obj, fields...)
	if !found || err != nil {
		return nil, false
	}
	m, ok := v.(map[string]any)
	return m, ok
}

// stringField is a map's string field, "" when it is absent or not a string.
func stringField(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}
