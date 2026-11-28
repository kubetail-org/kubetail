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

// A pod's status as kubectl's printPod reads it, and its tone. The Pods table and the
// Overview both draw this one reading, so they always agree.

// The tones a status is drawn in, as status_tone stores them.
const (
	ToneOK      = "ok"
	TonePending = "pending"
	ToneFailing = "failing"
)

// failingReasons are the statuses that mean a pod is broken rather than on its way
// somewhere. An init container's carries an "Init:" prefix.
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

// podStatus is the pod's label and tone, both empty for a body that carries no phase or
// reason yet. A running pod is ok only once it is Ready, and a pod in phase Failed is
// failing whatever its label (DeadlineExceeded).
func podStatus(u *unstructured.Unstructured) (label, tone string) {
	label = podReason(u)
	switch {
	case label == "":
		return "", ""
	case podPhase(u) == "Failed":
		return label, ToneFailing
	case label == "Running" && !hasPodCondition(u, "Ready"):
		return label, TonePending
	}
	return label, labelTone(label)
}

// labelTone is the tone a label alone implies.
func labelTone(label string) string {
	if label == "Running" || label == "Completed" || label == "Succeeded" {
		return ToneOK
	}
	reason := strings.TrimPrefix(label, "Init:")
	if failingReasons[reason] || strings.HasPrefix(reason, "Signal:") || strings.HasPrefix(reason, "ExitCode:") {
		return ToneFailing
	}
	return TonePending
}

func podPhase(u *unstructured.Unstructured) string {
	phase, _, _ := unstructured.NestedString(u.Object, "status", "phase")
	return phase
}

func hasPodCondition(u *unstructured.Unstructured, condition string) bool {
	status, _, _ := unstructured.NestedString(podCondition(u, condition), "status")
	return status == conditionTrue
}

// podCondition is the pod's condition of type condition, nil when it has none.
func podCondition(u *unstructured.Unstructured, condition string) map[string]any {
	for _, c := range nestedSlice(u.Object, "status", "conditions") {
		m, _ := c.(map[string]any)
		if t, _, _ := unstructured.NestedString(m, "type"); t == condition {
			return m
		}
	}
	return nil
}

// podReason mirrors printPod: the bare phase misreads a crash-looping pod (phase
// Running), an initializing one and a terminating one, whose status lives in container
// state.
func podReason(u *unstructured.Unstructured) string {
	statusReason, _, _ := unstructured.NestedString(u.Object, "status", "reason")
	phase := podPhase(u)
	reason := statusReason
	if reason == "" {
		reason = phase
	}

	// Init containers first: the first one not cleanly finished decides the status.
	initStatuses := nestedSlice(u.Object, "status", "initContainerStatuses")
	initSpecs := nestedSlice(u.Object, "spec", "initContainers")
	initTotal := len(initSpecs)
	if initTotal == 0 {
		initTotal = len(initStatuses)
	}
	initializing := false
	for i, c := range initStatuses {
		m, _ := c.(map[string]any)
		term, hasTerm := containerState(m, "terminated")
		exitCode, hasExitCode, _ := unstructured.NestedInt64(term, "exitCode")
		started, _, _ := unstructured.NestedBool(m, "started")
		// A native sidecar (an init container with restartPolicy Always) keeps running past
		// initialization, so one that started does not hold the pod.
		if (hasExitCode && exitCode == 0) || (started && isRestartableInit(initSpecs, m)) {
			continue
		}
		waiting, _ := containerState(m, "waiting")
		termReason, _, _ := unstructured.NestedString(term, "reason")
		signal, _, _ := unstructured.NestedInt64(term, "signal")
		waitReason, _, _ := unstructured.NestedString(waiting, "reason")
		switch {
		case hasTerm && termReason != "":
			reason = "Init:" + termReason
		case hasTerm && signal != 0:
			reason = "Init:Signal:" + strconv.FormatInt(signal, 10)
		case hasTerm:
			reason = "Init:ExitCode:" + strconv.FormatInt(exitCode, 10)
		case waitReason != "" && waitReason != "PodInitializing":
			reason = "Init:" + waitReason
		default:
			reason = "Init:" + strconv.Itoa(i) + "/" + strconv.Itoa(initTotal)
		}
		initializing = true
		break
	}

	// Regular containers: the last one wins, as kubectl scans them in reverse.
	if !initializing || hasPodCondition(u, "Initialized") {
		hasRunning := false
		statuses := nestedSlice(u.Object, "status", "containerStatuses")
		for _, c := range slices.Backward(statuses) {
			m, _ := c.(map[string]any)
			term, hasTerm := containerState(m, "terminated")
			waiting, _ := containerState(m, "waiting")
			_, running := containerState(m, "running")
			isReady, _, _ := unstructured.NestedBool(m, "ready")
			waitReason, _, _ := unstructured.NestedString(waiting, "reason")
			termReason, _, _ := unstructured.NestedString(term, "reason")
			switch {
			case waitReason != "":
				reason = waitReason
			case termReason != "":
				reason = termReason
			case hasTerm:
				if signal, _, _ := unstructured.NestedInt64(term, "signal"); signal != 0 {
					reason = "Signal:" + strconv.FormatInt(signal, 10)
				} else {
					exitCode, _, _ := unstructured.NestedInt64(term, "exitCode")
					reason = "ExitCode:" + strconv.FormatInt(exitCode, 10)
				}
			case isReady && running:
				hasRunning = true
			}
		}
		// A container that restarted and recovered leaves a stale Completed from its last
		// termination.
		if reason == "Completed" && hasRunning {
			reason = "NotReady"
			if hasPodCondition(u, "Ready") {
				reason = "Running"
			}
		}
	}

	// Deletion wins over everything but a pod already in a terminal phase.
	if u.GetDeletionTimestamp() != nil {
		switch {
		case statusReason == "NodeLost":
			reason = "Unknown"
		case phase != "Succeeded" && phase != "Failed":
			reason = "Terminating"
		}
	}
	return reason
}

// containerState is one of a container status's states, and whether it is set.
func containerState(status map[string]any, state string) (map[string]any, bool) {
	v, found, _ := unstructured.NestedFieldNoCopy(status, "state", state)
	m, _ := v.(map[string]any)
	return m, found
}

func isRestartableInit(specs []any, status map[string]any) bool {
	name, _, _ := unstructured.NestedString(status, "name")
	for _, s := range specs {
		m, _ := s.(map[string]any)
		n, _, _ := unstructured.NestedString(m, "name")
		policy, _, _ := unstructured.NestedString(m, "restartPolicy")
		if n == name && policy == "Always" {
			return true
		}
	}
	return false
}
