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
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// An object's status as its kind's table draws it, and the verdict on it, read once per write
// into status_label, status_verdict and status_cluster_at. The rules are the ADR's
// (docs/adr/2026-12-06-judge-each-objects-status-with-labels-and-verdicts-that-agree-across-kinds.md); a pod's are
// podstatus.go's.

// What a status amounts to, as status_verdict stores it. The set is the same for every kind.
const (
	VerdictOK      = "ok"
	VerdictPending = "pending"
	VerdictFailing = "failing"
	// VerdictPaused is an object stopped on purpose: neither healthy, on its way, nor broken.
	VerdictPaused = "paused"
)

// LabelTerminating is the status of an object being deleted.
const LabelTerminating = "Terminating"

// objectStatus is one object's status. Label and Verdict are both empty for an object with
// none. ClusterAt is a time the cluster recorded on the fact the reading came from, in unix
// milliseconds: a condition's lastTransitionTime, a deletionTimestamp, a container's finishedAt.
// It is copied, never derived, and 0 when that fact carries none. It is a hint, not when the
// verdict began.
type objectStatus struct {
	Label     string
	Verdict   string
	ClusterAt int64
}

// objectStatusReaders maps a built-in's api group and kind to its status reader. A kind with
// no reader has no status.
var objectStatusReaders = map[[2]string]func(obj map[string]any, conditions []conditionRow) objectStatus{
	{"", "Pod"}:                   podStatus,
	{"", "Node"}:                  nodeStatus,
	{"", "Namespace"}:             phaseStatus(map[string]string{"Active": VerdictOK}),
	{"", "PersistentVolume"}:      persistentVolumeStatus,
	{"", "PersistentVolumeClaim"}: phaseStatus(map[string]string{"Bound": VerdictOK, "Lost": VerdictFailing}),
	{"batch", "Job"}:              jobStatus,
	{"batch", "CronJob"}:          cronJobStatus,
	{"apps", "Deployment"}:        deploymentStatus,
	{"apps", "StatefulSet"}:       statefulSetStatus,
	{"apps", "DaemonSet"}:         daemonSetStatus,
	{"apps", "ReplicaSet"}:        replicaSetStatus,
	{"", "ReplicationController"}: replicaSetStatus,
	{"certificates.k8s.io", "CertificateSigningRequest"}: csrStatus,
	{"apiextensions.k8s.io", "CustomResourceDefinition"}: crdStatus,
	{"apiregistration.k8s.io", "APIService"}:             apiServiceStatus,
	{"networking.k8s.io", "ServiceCIDR"}:                 serviceCIDRStatus,
	{"storage.k8s.io", "VolumeAttachment"}:               volumeAttachmentStatus,
	{"resource.k8s.io", "ResourceClaim"}:                 resourceClaimStatus,
	{"", "ComponentStatus"}:                              componentStatus,
}

// readObjectStatus reads a body's status by its group and kind.
func readObjectStatus(u *unstructured.Unstructured, conditions []conditionRow) objectStatus {
	read, ok := objectStatusReaders[groupKindOf(u)]
	if !ok {
		return objectStatus{}
	}
	return read(u.Object, conditions)
}

// nodeStatus is kubectl's: the Ready condition, then SchedulingDisabled for a cordoned node. A
// cordon pauses a ready node; a node that is not ready is failing whatever else holds.
func nodeStatus(obj map[string]any, conditions []conditionRow) objectStatus {
	ready, at := conditionOf(conditions, "Ready")
	s := objectStatus{Label: "Unknown", Verdict: VerdictFailing, ClusterAt: at}
	switch ready {
	case conditionTrue:
		s.Label, s.Verdict = "Ready", VerdictOK
	case "False":
		s.Label = "NotReady"
	}
	if cordoned, _, _ := unstructured.NestedBool(obj, "spec", "unschedulable"); cordoned {
		s.Label += ",SchedulingDisabled"
		if s.Verdict == VerdictOK {
			// The reading comes from the cordon, which carries no time.
			s.Verdict, s.ClusterAt = VerdictPaused, 0
		}
	}
	return s
}

// jobStatus follows kubectl's order: a finished job's condition wins over its deletion, which
// wins over the conditions a job holds on its way to finishing. A running job is ok, as a
// running pod is; one that has met its success criteria is still winding down its pods.
func jobStatus(obj map[string]any, conditions []conditionRow) objectStatus {
	for _, c := range []struct{ conditionType, verdict string }{
		{"Complete", VerdictOK},
		{"Failed", VerdictFailing},
	} {
		if status, at := conditionOf(conditions, c.conditionType); status == conditionTrue {
			return objectStatus{Label: c.conditionType, Verdict: c.verdict, ClusterAt: at}
		}
	}
	if s, ok := terminating(obj); ok {
		return s
	}
	for _, c := range []struct{ conditionType, verdict string }{
		{"FailureTarget", VerdictFailing},
		{"SuccessCriteriaMet", VerdictPending},
		{"Suspended", VerdictPaused},
	} {
		if status, at := conditionOf(conditions, c.conditionType); status == conditionTrue {
			return objectStatus{Label: c.conditionType, Verdict: c.verdict, ClusterAt: at}
		}
	}
	return objectStatus{Label: "Running", Verdict: VerdictOK, ClusterAt: millisAt(obj, "status", "startTime")}
}

// cronJobStatus is Scheduled unless suspended: kubectl prints a CronJob no status. A CronJob
// records no time for a suspend.
func cronJobStatus(obj map[string]any, _ []conditionRow) objectStatus {
	if s, ok := terminating(obj); ok {
		return s
	}
	if suspended, _, _ := unstructured.NestedBool(obj, "spec", "suspend"); suspended {
		return objectStatus{Label: "Suspended", Verdict: VerdictPaused}
	}
	return objectStatus{Label: "Scheduled", Verdict: VerdictOK}
}

// deploymentStatus is `kubectl rollout status`'s reading. Until the controller has seen the
// current spec, the status describes the one before, an earlier rollout's failure included.
// Failed is what kubectl gives up on. Done is every desired replica updated, no old one left,
// and every updated one available: availableReplicas alone also counts the old pods. A
// deployment scaled to zero is stopped on purpose; a paused one still serves, but nothing rolls
// it out until a person resumes it.
func deploymentStatus(obj map[string]any, conditions []conditionRow) objectStatus {
	if intAt(obj, "status", "observedGeneration") < intAt(obj, "metadata", "generation") {
		return objectStatus{Label: "Progressing", Verdict: VerdictPending}
	}
	if progressing, at := conditionOf(conditions, "Progressing"); progressing == "False" {
		return objectStatus{Label: "Failed", Verdict: VerdictFailing, ClusterAt: at}
	}
	if failure, at := conditionOf(conditions, "ReplicaFailure"); failure == conditionTrue {
		return objectStatus{Label: "Failed", Verdict: VerdictFailing, ClusterAt: at}
	}
	if paused, _, _ := unstructured.NestedBool(obj, "spec", "paused"); paused {
		return objectStatus{Label: "Paused", Verdict: VerdictPaused}
	}
	desired := intAt(obj, "spec", "replicas")
	if desired == 0 {
		return scaledToZero
	}
	updated := intAt(obj, "status", "updatedReplicas")
	if updated >= desired && intAt(obj, "status", "replicas") <= updated && intAt(obj, "status", "availableReplicas") >= updated {
		// The Available condition is minimum availability, which can come first: the rollout's
		// end has no time of its own.
		return objectStatus{Label: "Available", Verdict: VerdictOK}
	}
	return objectStatus{Label: "Progressing", Verdict: VerdictPending}
}

// scaledToZero is a workload whose desired count is zero: stopped on purpose.
var scaledToZero = objectStatus{Label: "Scaled to zero", Verdict: VerdictPaused}

// replicaStatus reads a set of replicas converging on a desired count: ready once all are,
// progressing until then, and scaled to zero when none are wanted.
func replicaStatus(desired, ready int64) objectStatus {
	switch {
	case desired == 0:
		return scaledToZero
	case ready >= desired:
		return objectStatus{Label: "Ready", Verdict: VerdictOK}
	}
	return objectStatus{Label: "Progressing", Verdict: VerdictPending}
}

// statefulSetStatus is the ready replicas against the desired count.
func statefulSetStatus(obj map[string]any, _ []conditionRow) objectStatus {
	return replicaStatus(intAt(obj, "spec", "replicas"), intAt(obj, "status", "readyReplicas"))
}

// daemonSetStatus counts nodes: a DaemonSet has no spec.replicas, and the controller decides
// how many nodes want one. No node wanting one is not a stop anyone asked for, so it is ok.
func daemonSetStatus(obj map[string]any, _ []conditionRow) objectStatus {
	desired := intAt(obj, "status", "desiredNumberScheduled")
	if desired == 0 {
		return objectStatus{Label: "No nodes", Verdict: VerdictOK}
	}
	return replicaStatus(desired, intAt(obj, "status", "numberReady"))
}

// replicaSetStatus is a ReplicaSet's or a ReplicationController's: ReplicaFailure is the
// controller failing to create pods, such as over a quota.
func replicaSetStatus(obj map[string]any, conditions []conditionRow) objectStatus {
	if failure, at := conditionOf(conditions, "ReplicaFailure"); failure == conditionTrue {
		return objectStatus{Label: "Failed", Verdict: VerdictFailing, ClusterAt: at}
	}
	return replicaStatus(intAt(obj, "spec", "replicas"), intAt(obj, "status", "readyReplicas"))
}

// csrStatus is kubectl's extractCSRStatus: Approved, Denied or Pending, then Failed and
// Issued. Only an issued certificate is done; a denial or failure never will be. kubectl reads
// a condition's type alone.
func csrStatus(obj map[string]any, conditions []conditionRow) objectStatus {
	s := objectStatus{Label: "Pending", Verdict: VerdictPending}
	if denied, ok := findCondition(conditions, "Denied"); ok {
		s = objectStatus{Label: "Denied", Verdict: VerdictFailing, ClusterAt: millisOf(denied.TransitionedAt)}
	} else if _, ok := findCondition(conditions, "Approved"); ok {
		// Still pending, as it was before the approval: a first sight starts from the creation.
		s = objectStatus{Label: "Approved", Verdict: VerdictPending}
	}
	if failed, ok := findCondition(conditions, "Failed"); ok {
		s = objectStatus{Label: s.Label + ",Failed", Verdict: VerdictFailing, ClusterAt: millisOf(failed.TransitionedAt)}
	}
	if certificate, _, _ := unstructured.NestedString(obj, "status", "certificate"); certificate != "" {
		s.Label += ",Issued"
		// The issue decides the verdict, and a request records no time for it.
		if s.Verdict == VerdictPending {
			s.Verdict, s.ClusterAt = VerdictOK, 0
		}
	}
	return s
}

// crdStatus is whether a definition serves its kind, which it does once Established; names a
// sibling already took never will.
func crdStatus(obj map[string]any, conditions []conditionRow) objectStatus {
	if s, ok := terminating(obj); ok {
		return s
	}
	if accepted, at := conditionOf(conditions, "NamesAccepted"); accepted == "False" {
		return objectStatus{Label: "Names not accepted", Verdict: VerdictFailing, ClusterAt: at}
	}
	if established, at := conditionOf(conditions, "Established"); established == conditionTrue {
		return objectStatus{Label: "Established", Verdict: VerdictOK, ClusterAt: at}
	}
	return objectStatus{Label: "Pending", Verdict: VerdictPending}
}

// apiServiceStatus is the Available condition: Available when it is True, else Unavailable
// with the condition's reason. Only a False condition is failing; an Unknown one is still
// being judged.
func apiServiceStatus(_ map[string]any, conditions []conditionRow) objectStatus {
	available, _ := findCondition(conditions, "Available")
	if available.Status == nil {
		return objectStatus{}
	}
	status, at := *available.Status, millisOf(available.TransitionedAt)
	if status == conditionTrue {
		return objectStatus{Label: "Available", Verdict: VerdictOK, ClusterAt: at}
	}
	s := objectStatus{Label: "Unavailable", Verdict: VerdictPending, ClusterAt: at}
	if status == "False" {
		s.Verdict = VerdictFailing
	}
	if available.Reason != nil {
		s.Label += " (" + *available.Reason + ")"
	}
	return s
}

// serviceCIDRStatus is the Ready condition, which the allocator sets once it serves the range.
func serviceCIDRStatus(obj map[string]any, conditions []conditionRow) objectStatus {
	if s, ok := terminating(obj); ok {
		return s
	}
	switch ready, at := conditionOf(conditions, "Ready"); ready {
	case conditionTrue:
		return objectStatus{Label: "Ready", Verdict: VerdictOK, ClusterAt: at}
	case "False":
		return objectStatus{Label: "NotReady", Verdict: VerdictFailing, ClusterAt: at}
	default:
		// An Unknown condition carries its time; with none, at is 0.
		return objectStatus{Label: "Pending", Verdict: VerdictPending, ClusterAt: at}
	}
}

// volumeAttachmentStatus is whether the volume is attached. An error on either side is the
// attacher giving up for now; it retries.
func volumeAttachmentStatus(obj map[string]any, _ []conditionRow) objectStatus {
	for _, e := range []struct{ field, label string }{
		{"attachError", "Attach failed"},
		{"detachError", "Detach failed"},
	} {
		if failure, failed := nestedMap(obj, "status", e.field); failed {
			return objectStatus{Label: e.label, Verdict: VerdictFailing, ClusterAt: millisAt(failure, "time")}
		}
	}
	if attached, _, _ := unstructured.NestedBool(obj, "status", "attached"); attached {
		return objectStatus{Label: "Attached", Verdict: VerdictOK}
	}
	return objectStatus{Label: "Attaching", Verdict: VerdictPending}
}

// resourceClaimStatus is kubectl's State, capitalised as every other label is: what holds of
// Allocated, Reserved and Deleted, else Pending. Only an allocation that is not being deleted
// is done.
func resourceClaimStatus(obj map[string]any, _ []conditionRow) objectStatus {
	allocation, allocated := nestedMap(obj, "status", "allocation")
	deleted := timeAt(obj, "metadata", "deletionTimestamp") != nil
	var states []string
	if allocated {
		states = append(states, "Allocated")
	}
	if len(nestedSlice(obj, "status", "reservedFor")) > 0 {
		states = append(states, "Reserved")
	}
	if deleted {
		states = append(states, "Deleted")
	}
	label := "Pending"
	if len(states) > 0 {
		label = strings.Join(states, ",")
	}
	switch {
	case deleted:
		return objectStatus{Label: label, Verdict: VerdictPending, ClusterAt: deletionRequestedAt(obj)}
	case allocated:
		return objectStatus{Label: label, Verdict: VerdictOK, ClusterAt: millisAt(allocation, "allocationTimestamp")}
	}
	return objectStatus{Label: label, Verdict: VerdictPending}
}

// componentStatus is a component's Healthy condition, which it keeps at the top level, not
// under status, and with no time.
func componentStatus(obj map[string]any, _ []conditionRow) objectStatus {
	for _, item := range nestedSlice(obj, "conditions") {
		c, _ := item.(map[string]any)
		if stringField(c, "type") != "Healthy" {
			continue
		}
		switch stringField(c, "status") {
		case "":
			return objectStatus{}
		case conditionTrue:
			return objectStatus{Label: "Healthy", Verdict: VerdictOK}
		}
		return objectStatus{Label: "Unhealthy", Verdict: VerdictFailing}
	}
	return objectStatus{}
}

// volumePhaseStatus is a PersistentVolume's phase.
var volumePhaseStatus = phaseStatus(map[string]string{
	"Bound": VerdictOK, "Available": VerdictOK, "Failed": VerdictFailing,
})

// persistentVolumeStatus is the volume's phase. A volume released under the Retain policy
// waits for a person to reclaim it, so it is paused; under any other policy the controller
// moves it on.
func persistentVolumeStatus(obj map[string]any, conditions []conditionRow) objectStatus {
	s := volumePhaseStatus(obj, conditions)
	policy, _, _ := unstructured.NestedString(obj, "spec", "persistentVolumeReclaimPolicy")
	if s.Label == "Released" && policy == "Retain" {
		s.Verdict = VerdictPaused
	}
	return s
}

// phaseStatus reads a status off status.phase, whose verdicts are named, any other phase
// pending. Deletion wins, as in kubectl: a claim held by its protection finalizer keeps the
// phase Bound.
func phaseStatus(verdicts map[string]string) func(map[string]any, []conditionRow) objectStatus {
	return func(obj map[string]any, _ []conditionRow) objectStatus {
		if s, ok := terminating(obj); ok {
			return s
		}
		phase, _, _ := unstructured.NestedString(obj, "status", "phase")
		if phase == "" {
			return objectStatus{}
		}
		verdict, ok := verdicts[phase]
		if !ok {
			verdict = VerdictPending
		}
		return objectStatus{Label: phase, Verdict: verdict, ClusterAt: millisAt(obj, "status", "lastPhaseTransitionTime")}
	}
}

// terminating is the status of an object being deleted, stamped with when its deletion
// began, and whether it is one.
func terminating(obj map[string]any) (objectStatus, bool) {
	if timeAt(obj, "metadata", "deletionTimestamp") == nil {
		return objectStatus{}, false
	}
	return objectStatus{Label: LabelTerminating, Verdict: VerdictPending, ClusterAt: deletionRequestedAt(obj)}, true
}

// deletionRequestedAt is when the object's deletion was requested, 0 for none. A graceful
// delete sets deletionTimestamp to its deadline, deletionGracePeriodSeconds after the request.
func deletionRequestedAt(obj map[string]any) int64 {
	deadline := millisAt(obj, "metadata", "deletionTimestamp")
	if deadline == 0 {
		return 0
	}
	return deadline - intAt(obj, "metadata", "deletionGracePeriodSeconds")*1000
}

// intAt is the integer at fields, 0 for none.
func intAt(obj map[string]any, fields ...string) int64 {
	n, _, _ := unstructured.NestedInt64(obj, fields...)
	return n
}

// millisAt is the time at fields in unix milliseconds, 0 for none.
func millisAt(obj map[string]any, fields ...string) int64 {
	return millisOf(timeAt(obj, fields...))
}

// millisOf is a stored time, 0 for none.
func millisOf(at *int64) int64 {
	if at == nil {
		return 0
	}
	return *at
}

// findCondition is the condition of conditionType, and whether the object has one.
func findCondition(conditions []conditionRow, conditionType string) (conditionRow, bool) {
	i := slices.IndexFunc(conditions, func(c conditionRow) bool { return c.Type == conditionType })
	if i < 0 {
		return conditionRow{}, false
	}
	return conditions[i], true
}

// conditionOf is a condition's status by type and when it last changed, in unix
// milliseconds: "" and 0 when the object has no such condition, 0 when it has no time.
func conditionOf(conditions []conditionRow, conditionType string) (status string, at int64) {
	c, _ := findCondition(conditions, conditionType)
	if c.Status != nil {
		status = *c.Status
	}
	return status, millisOf(c.TransitionedAt)
}
