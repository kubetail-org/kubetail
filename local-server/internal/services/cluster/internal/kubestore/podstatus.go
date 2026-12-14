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

// A pod's status, and the verdict on it: what the dashboard draws for a pod. Kubernetes defines
// no such status, so a query reads the phase, conditions and containers instead. The rules are
// the ADR's (docs/adr/2026-12-07-read-a-status-per-container-and-the-pods-from-its-worst.md):
// a pod-level fact, else the init container the pod waits on, else its worst container's
// status (containerstatus.go). The labels are the words kubectl prints; the choice among
// them is not kubectl's.

// LabelInitPrefix prefixes a pod's status that is an init container's.
const LabelInitPrefix = "Init:"

// okLabels are the labels of a pod that runs or has finished cleanly.
var okLabels = map[string]bool{"Running": true, "Completed": true, "Succeeded": true}

// pendingLabels are the labels of a pod on its way up: the phase before it runs, a scheduling
// gate, the kubelet's waiting reasons for a container it is still starting, a pod not yet ready,
// a proven retry (podrecovery.go) and one being deleted. Every other label is a failure: a
// terminated container's reason (Completed aside), the kubelet's reason for a container it
// cannot start or keeps restarting, a retry not yet proven, a pod-level reason, and a phase of
// Failed or Unknown.
var pendingLabels = map[string]bool{
	"Pending":                 true,
	"SchedulingGated":         true,
	"ContainerCreating":       true,
	"PodInitializing":         true,
	"Unallocated":             true,
	"RestartingAllContainers": true,
	"NotReady":                true,
	LabelRecoveringRunning:    true,
	LabelTerminating:          true,
}

// podReading is what a pod's status is read from: its body's pod-level facts, and its
// containers in the order of its containerStatuses lists.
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

// readPod reads a pod body's pod-level facts and each container's status, ordinary: a retry is
// not yet resolved against the stored rows (podrecovery.go).
func readPod(pod map[string]any, conditions []conditionRow) podReading {
	return readPodWith(pod, conditions, readKubeContainerStatuses(pod))
}

// readPodWith is readPod given kubeStatuses, the body's own containerStatuses lists.
func readPodWith(pod map[string]any, conditions []conditionRow, kubeStatuses kubeContainerStatuses) podReading {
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

	// Each list is read in its spec's order, each container's entry found by name, as its
	// containers row is written (readContainerRows): an entry the spec does not list reads
	// nowhere, and the last of two under one name is the one read.
	initSpecs := nestedSlice(pod, "spec", "initContainers")
	p.initTotal = len(initSpecs)
	p.inits = readContainers(initSpecs, kubeStatuses.inits, true, retries)
	p.regulars = readContainers(nestedSlice(pod, "spec", "containers"), kubeStatuses.regulars, false, retries)
	return p
}

// podStatus reads a pod body's status, empty for a pod with no status yet, with no retry
// resolved: what the body alone says.
func podStatus(pod map[string]any, conditions []conditionRow) objectStatus {
	return readPod(pod, conditions).status()
}

// status is the pod's status, read from its containers' ordinary statuses, as the body alone
// says.
func (p podReading) status() objectStatus {
	return p.statusWith(ordinaryStatuses(p.inits), ordinaryStatuses(p.regulars))
}

// statusWith is the pod's status, read from its pod-level facts and from inits and regulars,
// its containers' statuses in the order of p.inits and p.regulars, and from nothing else in a
// container. A running pod that is not ready reads NotReady, and a pod in phase Failed is
// failing whatever its label. Its time is the one on the fact the label came from: the Ready
// condition's for a status readiness decides.
func (p podReading) statusWith(inits, regulars []objectStatus) objectStatus {
	s := p.baseStatus(inits, regulars)
	if s.Label == "" {
		return objectStatus{}
	}
	if s.Label == "Running" && !p.ready {
		s.Label, s.Verdict = "NotReady", VerdictPending
	}
	if p.phase == "Failed" {
		s.Verdict = VerdictFailing
	}
	// Readiness decides only these labels; any other the Ready time may predate by hours.
	if s.Label == "Running" || s.Label == "NotReady" {
		s.ClusterAt = p.readyAt
	}
	return s
}

// baseStatus is the pod's label, its verdict and the time on the fact it came from, 0 for a fact
// with none, given its containers' statuses as statusWith takes them.
// A pod-level fact decides outright: a deletion, a pod-level reason or the phase Unknown.
// Then the init container an initializing pod waits on, behind `Init:`. Then the regular
// containers and the native sidecars not started: the worst of a pod still running, the
// failure of one that failed and the completion of one that succeeded. A pod none of these
// speaks for reads its scheduling gate, else its phase.
func (p podReading) baseStatus(inits, regulars []objectStatus) objectStatus {
	finished := p.phase == "Succeeded" || p.phase == "Failed"
	switch {
	case p.deleting && p.reason == "NodeLost":
		return objectStatus{Label: "Unknown", Verdict: VerdictFailing, ClusterAt: p.deletionAt}
	case p.deleting && !finished:
		return objectStatus{Label: LabelTerminating, Verdict: VerdictPending, ClusterAt: p.deletionAt}
	case p.reason != "":
		return objectStatus{Label: p.reason, Verdict: podStatusVerdict(p.reason)}
	case p.phase == "Unknown":
		return objectStatus{Label: p.phase, Verdict: VerdictFailing}
	}
	if !p.initialized {
		for i, c := range p.inits {
			if !c.holdsPod {
				continue
			}
			status := inits[i]
			switch status.Label {
			// A container that runs, or waits its turn, reads its place in the order.
			case "", "Running", "NotReady", "PodInitializing", "Completed":
				label := LabelInitPrefix + strconv.Itoa(c.position) + "/" + strconv.Itoa(p.initTotal)
				return objectStatus{Label: label, Verdict: VerdictPending}
			}
			// Any other init container blocks the pod: pending on its way up, else failing, even
			// for a reason that names a pod's success.
			s := objectStatus{Label: LabelInitPrefix + status.Label, Verdict: VerdictFailing, ClusterAt: status.ClusterAt}
			if status.Verdict == VerdictPending {
				s.Verdict = VerdictPending
			}
			return s
		}
	}
	worst, ok := p.worstContainer(inits, regulars)
	switch {
	case p.phase == "Succeeded":
		if i := slices.IndexFunc(regulars, func(s objectStatus) bool { return s.Label == "Completed" }); i >= 0 {
			return objectStatus{Label: "Completed", Verdict: VerdictOK, ClusterAt: regulars[i].ClusterAt}
		}
	case p.phase == "Failed":
		if ok && worst.Verdict == VerdictFailing {
			return worst
		}
	case ok:
		return worst
	case p.gated:
		return objectStatus{Label: "SchedulingGated", Verdict: VerdictPending, ClusterAt: p.gatedAt}
	}
	if p.phase == "" {
		return objectStatus{}
	}
	return objectStatus{Label: p.phase, Verdict: podStatusVerdict(p.phase)}
}

// worstContainer is the worst-ranked status among the regular containers and the native
// sidecars not started, of inits and regulars as statusWith takes them, the first in that
// order among equals, and whether any has one. A Local Server that has not started in an
// initialized pod is restarting, and no init step reads it.
func (p podReading) worstContainer(inits, regulars []objectStatus) (objectStatus, bool) {
	candidates := slices.Clone(regulars)
	for i, c := range p.inits {
		if c.isSidecar && c.holdsPod {
			candidates = append(candidates, inits[i])
		}
	}
	var worst objectStatus
	for _, s := range candidates {
		if s.Label != "" && (worst.Label == "" || rankOf(s) < rankOf(worst)) {
			worst = s
		}
	}
	return worst, worst.Label != ""
}

// statusRank orders a container's status for the pod's status, worst first: failing for its
// own reason, a retry not yet proven, a proven one, pending for its own reason, not ready,
// running, then finished, so a pod with a container still running never reads Completed.
type statusRank int

const (
	rankFailing statusRank = iota
	rankRecoveringStarting
	rankRecoveringRunning
	rankPending
	rankNotReady
	rankRunning
	rankFinished
)

// rankOf is a container status's rank. A retry's label decides before its verdict, which it
// shares with other statuses.
func rankOf(s objectStatus) statusRank {
	switch {
	case s.Label == LabelRecoveringStarting:
		return rankRecoveringStarting
	case s.Label == LabelRecoveringRunning:
		return rankRecoveringRunning
	case s.Verdict == VerdictFailing:
		return rankFailing
	case s.Label == "NotReady":
		return rankNotReady
	case s.Verdict == VerdictPending:
		return rankPending
	case s.Label == "Running":
		return rankRunning
	}
	return rankFinished
}

// podStatusVerdict is the verdict on a label alone: ok, pending for a pod on its way up, else
// failing.
func podStatusVerdict(label string) string {
	switch {
	case okLabels[label]:
		return VerdictOK
	case pendingLabels[label]:
		return VerdictPending
	}
	return VerdictFailing
}
