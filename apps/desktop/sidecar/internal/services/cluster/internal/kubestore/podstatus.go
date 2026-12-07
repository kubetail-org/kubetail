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

// A pod's status, and the verdict on it: what the dashboard draws for a pod. Kubernetes defines
// no such status, so a query reads the phase, conditions and containers instead. The rules are
// the ADR's (docs/adr/2026-12-07-read-a-status-per-container-and-the-pods-from-its-worst.md):
// a pod-level fact, else the init container the pod waits on, else its worst container's
// status (containerstatus.go). The labels are the words kubectl prints; the choice among
// them is not kubectl's.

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

// podReading is what a pod's status is read from: its body's pod-level facts, and its
// containers in the order of their status lists.
type podReading struct {
	phase, reason string
	// deleting says the pod has a deletionTimestamp, requested at deletionAt.
	deleting   bool
	deletionAt int64
	// gated says a scheduling gate holds the pod, since gatedAt.
	gated   bool
	gatedAt int64
	// initialized and ready are the pod's conditions; readyAt is when Ready last changed.
	initialized, ready bool
	readyAt            int64
	// initTotal is how many init containers the pod has, by its spec.
	initTotal       int
	inits, regulars []podContainer
}

// readPod reads a pod body's status facts and each container's status, ordinary: a retry is
// not yet resolved against the stored rows (podrecovery.go).
func readPod(pod map[string]any, conditions []conditionRow) podReading {
	p := podReading{
		initialized: conditionIsTrue(conditions, "Initialized"),
		ready:       conditionIsTrue(conditions, "Ready"),
	}
	p.phase, _, _ = unstructured.NestedString(pod, "status", "phase")
	p.reason, _, _ = unstructured.NestedString(pod, "status", "reason")
	if deleting, _, _ := unstructured.NestedString(pod, "metadata", "deletionTimestamp"); deleting != "" {
		p.deleting, p.deletionAt = true, deletionRequestedAt(pod)
	}
	if scheduled, _ := findCondition(conditions, "PodScheduled"); scheduled.Reason != nil && *scheduled.Reason == "SchedulingGated" {
		p.gated, p.gatedAt = true, millisOf(scheduled.TransitionedAt)
	}
	_, p.readyAt = conditionOf(conditions, "Ready")
	// A pod being deleted or finished is never recovering.
	retries := !p.deleting && p.phase != "Succeeded" && p.phase != "Failed"

	// Each list is read in its spec's order, each container's status found by name, as its
	// containers row is written (containersOf): a status the spec does not list reads nowhere,
	// and the last of two under one name is the one read.
	initSpecs := nestedSlice(pod, "spec", "initContainers")
	p.initTotal = len(initSpecs)
	p.inits = readContainers(initSpecs, nestedSlice(pod, "status", "initContainerStatuses"), true, retries)
	p.regulars = readContainers(nestedSlice(pod, "spec", "containers"), nestedSlice(pod, "status", "containerStatuses"), false, retries)
	return p
}

// podStatus reads a pod body's status, empty for a pod with no status yet, with no retry
// resolved: what the body alone says.
func podStatus(pod map[string]any, conditions []conditionRow) objectStatus {
	return readPod(pod, conditions).status()
}

// status is the pod's status, read from its pod-level facts and its containers' statuses as
// they now read, and from nothing else in a container. A running pod that is not ready reads
// NotReady, and a pod in phase Failed is failing whatever its label. Its time is the one on
// the fact the label came from: the Ready condition's for a reading readiness decides.
func (p podReading) status() objectStatus {
	label, at := p.reading()
	if label == "" {
		return objectStatus{}
	}
	if label == "Running" && !p.ready {
		label = "NotReady"
	}
	s := objectStatus{Label: label, Verdict: podStatusVerdict(label), ClusterAt: at}
	if p.phase == "Failed" {
		s.Verdict = verdictFailing
	}
	// Readiness decides only these readings; any other the Ready time may predate by hours.
	if s.Label == "Running" || s.Label == "NotReady" {
		s.ClusterAt = p.readyAt
	}
	return s
}

// reading is the pod's label and the time on the fact it came from, 0 for a fact with none.
// A pod-level fact decides outright: a deletion, a pod-level reason or the phase Unknown.
// Then the init container an initializing pod waits on, behind `Init:`. Then the regular
// containers and the native sidecars not started: the worst of a pod still running, the
// failure of one that failed and the completion of one that succeeded. A pod none of these
// speaks for reads its scheduling gate, else its phase.
func (p podReading) reading() (string, int64) {
	finished := p.phase == "Succeeded" || p.phase == "Failed"
	switch {
	case p.deleting && p.reason == "NodeLost":
		return "Unknown", p.deletionAt
	case p.deleting && !finished:
		return "Terminating", p.deletionAt
	case p.reason != "":
		return p.reason, 0
	case p.phase == "Unknown":
		return p.phase, 0
	}
	if !p.initialized {
		for _, c := range p.inits {
			if !c.holdsPod {
				continue
			}
			switch c.status.Label {
			// A container that runs, or waits its turn, reads its place in the order.
			case "", "Running", "NotReady", "PodInitializing", "Completed":
				return "Init:" + strconv.Itoa(c.position) + "/" + strconv.Itoa(p.initTotal), 0
			}
			return "Init:" + c.status.Label, c.status.ClusterAt
		}
	}
	worst, ok := p.worstContainer()
	switch {
	case p.phase == "Succeeded":
		if i := slices.IndexFunc(p.regulars, func(c podContainer) bool { return c.status.Label == "Completed" }); i >= 0 {
			return "Completed", p.regulars[i].status.ClusterAt
		}
	case p.phase == "Failed":
		if ok && worst.Verdict == verdictFailing {
			return worst.Label, worst.ClusterAt
		}
	case ok:
		return worst.Label, worst.ClusterAt
	case p.gated:
		return "SchedulingGated", p.gatedAt
	}
	return p.phase, 0
}

// worstContainer is the worst-ranked status among the regular containers and the native
// sidecars not started, the first in that order among equals, and whether any has one. A
// sidecar that has not started in an initialized pod is restarting, and no init step reads it.
func (p podReading) worstContainer() (objectStatus, bool) {
	candidates := slices.Clone(p.regulars)
	for _, c := range p.inits {
		if c.isSidecar && c.holdsPod {
			candidates = append(candidates, c)
		}
	}
	var worst objectStatus
	for _, c := range candidates {
		if c.status.Label != "" && (worst.Label == "" || rankOf(c.status) < rankOf(worst)) {
			worst = c.status
		}
	}
	return worst, worst.Label != ""
}

// rankOf orders a container's status from worst to best, for the pod's reading: failing for
// its own reason, a retry not yet proven, a proven one, pending for its own reason, not
// ready, running, then finished, so a pod with a container still running never reads Completed.
func rankOf(s objectStatus) int {
	switch {
	case s.Label == recoveringStarting:
		return 1
	case s.Label == recoveringRunning:
		return 2
	case s.Verdict == verdictFailing:
		return 0
	case s.Label == "NotReady":
		return 4
	case s.Verdict == verdictPending:
		return 3
	case s.Label == "Running":
		return 5
	}
	return 6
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
