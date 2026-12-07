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
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utiljson "k8s.io/apimachinery/pkg/util/json"
	"k8s.io/apimachinery/pkg/watch"
)

// The times the bodies carry.
const (
	created      = "2026-11-30T01:00:00Z"
	transitioned = "2026-11-30T03:00:00Z"
	deleting     = "2026-11-30T04:00:00Z"
)

// jsonBody decodes a body written as JSON, as client-go decodes one: its numbers are int64.
func jsonBody(t testing.TB, body string) *unstructured.Unstructured {
	t.Helper()
	var obj map[string]any
	require.NoError(t, utiljson.Unmarshal([]byte(body), &obj))
	return &unstructured.Unstructured{Object: obj}
}

// podBody is a pod body from JSON, through withContainerSpecs.
func podBody(t testing.TB, body string) *unstructured.Unstructured {
	t.Helper()
	return withContainerSpecs(t, jsonBody(t, body))
}

// withContainerSpecs gives a pod body that lists container statuses a spec for each status in
// a list it has no spec for, as the API server requires of a pod.
func withContainerSpecs(t testing.TB, u *unstructured.Unstructured) *unstructured.Unstructured {
	t.Helper()
	for specs, statuses := range map[string]string{"containers": "containerStatuses", "initContainers": "initContainerStatuses"} {
		if _, found, _ := unstructured.NestedSlice(u.Object, "spec", specs); found {
			continue
		}
		var list []any
		for _, item := range nestedSlice(u.Object, "status", statuses) {
			c, _ := item.(map[string]any)
			list = append(list, map[string]any{"name": stringField(c, "name")})
		}
		if list != nil {
			require.NoError(t, unstructured.SetNestedSlice(u.Object, list, "spec", specs))
		}
	}
	return u
}

// conditionAt is a condition as JSON, last changed at transitioned.
func conditionAt(conditionType, status string) string {
	return `{"type":"` + conditionType + `","status":"` + status + `","lastTransitionTime":"` + transitioned + `"}`
}

// ms is an RFC 3339 time in unix milliseconds.
func ms(t testing.TB, s string) int64 {
	t.Helper()
	at, err := time.Parse(time.RFC3339, s)
	require.NoError(t, err)
	return at.UnixMilli()
}

// statusCase is one body of a kind and the status read off it. at is the RFC 3339 time the
// status carries, empty for none.
type statusCase struct {
	name    string
	body    string
	label   string
	verdict string
	at      string
}

// assertStatuses reads each case's body as an object of the kind and checks its status.
func assertStatuses(t *testing.T, apiVersion, kind string, tests []statusCase) {
	t.Helper()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			u := jsonBody(t, tt.body)
			if kind == "Pod" {
				u = podBody(t, tt.body)
			}
			u.SetAPIVersion(apiVersion)
			u.SetKind(kind)
			want := objectStatus{Label: tt.label, Verdict: tt.verdict}
			if tt.at != "" {
				want.ClusterAt = ms(t, tt.at)
			}
			assert.Equal(t, want, readObjectStatus(u, conditionsOf(u)))
		})
	}
}

func TestANodesStatusIsItsReadyConditionAndACordonPausesIt(t *testing.T) {
	t.Parallel()

	assertStatuses(t, "v1", "Node", []statusCase{
		{"ready", `{"status":{"conditions":[` + conditionAt("Ready", "True") + `]}}`,
			"Ready", verdictOK, transitioned},
		{"not ready", `{"status":{"conditions":[` + conditionAt("Ready", "False") + `]}}`,
			"NotReady", verdictFailing, transitioned},
		{"unknown", `{"status":{"conditions":[{"type":"Ready","status":"Unknown"}]}}`, "Unknown", verdictFailing, ""},
		{"no Ready condition", `{"status":{}}`, "Unknown", verdictFailing, ""},
		{"cordoned", `{"spec":{"unschedulable":true},"status":{"conditions":[` + conditionAt("Ready", "True") + `]}}`,
			"Ready,SchedulingDisabled", verdictPaused, ""},
		{"cordoned and not ready", `{"spec":{"unschedulable":true},"status":{"conditions":[` + conditionAt("Ready", "False") + `]}}`,
			"NotReady,SchedulingDisabled", verdictFailing, transitioned},
	})
}

func TestANamespacesStatusIsItsPhase(t *testing.T) {
	t.Parallel()

	assertStatuses(t, "v1", "Namespace", []statusCase{
		{"active", `{"status":{"phase":"Active"}}`, "Active", verdictOK, ""},
		{"terminating", `{"metadata":{"deletionTimestamp":"` + deleting + `"},"status":{"phase":"Terminating"}}`,
			"Terminating", verdictPending, deleting},
		{"terminating within a grace period", `{"metadata":{"deletionTimestamp":"` + deleting + `","deletionGracePeriodSeconds":3600},
			"status":{"phase":"Terminating"}}`, "Terminating", verdictPending, transitioned},
		{"no phase yet", `{}`, "", "", ""},
	})
}

func TestAVolumesStatusIsItsPhaseAndARetainedReleasePausesIt(t *testing.T) {
	t.Parallel()

	assertStatuses(t, "v1", "PersistentVolume", []statusCase{
		{"bound", `{"status":{"phase":"Bound","lastPhaseTransitionTime":"` + transitioned + `"}}`, "Bound", verdictOK, transitioned},
		{"available", `{"status":{"phase":"Available"}}`, "Available", verdictOK, ""},
		{"released to be deleted", `{"spec":{"persistentVolumeReclaimPolicy":"Delete"},"status":{"phase":"Released"}}`,
			"Released", verdictPending, ""},
		{"released and retained", `{"spec":{"persistentVolumeReclaimPolicy":"Retain"},
			"status":{"phase":"Released","lastPhaseTransitionTime":"` + transitioned + `"}}`, "Released", verdictPaused, transitioned},
		{"retained while bound", `{"spec":{"persistentVolumeReclaimPolicy":"Retain"},"status":{"phase":"Bound"}}`, "Bound", verdictOK, ""},
		{"failed", `{"status":{"phase":"Failed"}}`, "Failed", verdictFailing, ""},
		{"terminating while bound", `{"metadata":{"deletionTimestamp":"` + deleting + `"},"status":{"phase":"Bound"}}`,
			"Terminating", verdictPending, deleting},
	})
}

func TestAClaimsStatusIsItsPhase(t *testing.T) {
	t.Parallel()

	assertStatuses(t, "v1", "PersistentVolumeClaim", []statusCase{
		{"bound", `{"status":{"phase":"Bound"}}`, "Bound", verdictOK, ""},
		{"pending", `{"status":{"phase":"Pending"}}`, "Pending", verdictPending, ""},
		{"lost", `{"status":{"phase":"Lost"}}`, "Lost", verdictFailing, ""},
		{"terminating while bound", `{"metadata":{"deletionTimestamp":"` + deleting + `"},"status":{"phase":"Bound"}}`,
			"Terminating", verdictPending, deleting},
	})
}

func TestAJobsStatusIsKubectlsAndASuspendPausesIt(t *testing.T) {
	t.Parallel()

	assertStatuses(t, "batch/v1", "Job", []statusCase{
		{"running", `{"status":{"startTime":"` + transitioned + `"}}`, "Running", verdictOK, transitioned},
		{"complete", `{"status":{"conditions":[` + conditionAt("Complete", "True") + `]}}`, "Complete", verdictOK, transitioned},
		{"complete wins over failed", `{"status":{"conditions":[` + conditionAt("Failed", "True") + `,` + conditionAt("Complete", "True") + `]}}`,
			"Complete", verdictOK, transitioned},
		{"failed", `{"status":{"conditions":[` + conditionAt("Failed", "True") + `]}}`, "Failed", verdictFailing, transitioned},
		{"a finished job being deleted keeps its condition", `{"metadata":{"deletionTimestamp":"` + deleting + `"},
			"status":{"conditions":[` + conditionAt("Complete", "True") + `]}}`, "Complete", verdictOK, transitioned},
		{"terminating", `{"metadata":{"deletionTimestamp":"` + deleting + `"},"status":{"conditions":[` + conditionAt("Suspended", "True") + `]}}`,
			"Terminating", verdictPending, deleting},
		{"failing", `{"status":{"conditions":[` + conditionAt("FailureTarget", "True") + `]}}`, "FailureTarget", verdictFailing, transitioned},
		// Its pods are still winding down.
		{"succeeding", `{"status":{"conditions":[` + conditionAt("SuccessCriteriaMet", "True") + `]}}`, "SuccessCriteriaMet", verdictPending, transitioned},
		{"suspended", `{"status":{"conditions":[` + conditionAt("Suspended", "True") + `]}}`, "Suspended", verdictPaused, transitioned},
		// A finished job's time is its final condition's, not the one that came before it.
		{"failed after failing", `{"status":{"conditions":[{"type":"FailureTarget","status":"True","lastTransitionTime":"` + created + `"},` + conditionAt("Failed", "True") + `]}}`,
			"Failed", verdictFailing, transitioned},
		{"complete after succeeding", `{"status":{"conditions":[{"type":"SuccessCriteriaMet","status":"True","lastTransitionTime":"` + created + `"},` + conditionAt("Complete", "True") + `]}}`,
			"Complete", verdictOK, transitioned},
		{"a condition that no longer holds", `{"status":{"conditions":[{"type":"Suspended","status":"False"}]}}`, "Running", verdictOK, ""},
	})
}

func TestACronJobsStatusIsScheduledUnlessSuspended(t *testing.T) {
	t.Parallel()

	assertStatuses(t, "batch/v1", "CronJob", []statusCase{
		{"scheduled", `{"spec":{"schedule":"* * * * *"}}`, "Scheduled", verdictOK, ""},
		{"suspended", `{"spec":{"suspend":true}}`, "Suspended", verdictPaused, ""},
		{"terminating", `{"metadata":{"deletionTimestamp":"` + deleting + `"},"spec":{"suspend":true}}`,
			"Terminating", verdictPending, deleting},
	})
}

func TestADeploymentsStatusIsItsRolloutsAndAPausePausesIt(t *testing.T) {
	t.Parallel()

	assertStatuses(t, "apps/v1", "Deployment", []statusCase{
		// Available is minimum availability, which can come before the rollout is done: its
		// time is not the verdict's.
		{"available", `{"metadata":{"generation":2},"spec":{"replicas":2},"status":{"observedGeneration":2,
			"replicas":2,"updatedReplicas":2,"availableReplicas":2,
			"conditions":[` + conditionAt("Available", "True") + `]}}`,
			"Available", verdictOK, ""},
		{"rolling out", `{"spec":{"replicas":2},"status":{"replicas":3,"updatedReplicas":2,"availableReplicas":3}}`,
			"Progressing", verdictPending, ""},
		{"a spec the controller has not seen", `{"metadata":{"generation":3},"spec":{"replicas":2},
			"status":{"observedGeneration":2,"conditions":[{"type":"Progressing","status":"False"}]}}`,
			"Progressing", verdictPending, ""},
		{"stalled", `{"spec":{"replicas":2},"status":{"conditions":[
			` + conditionAt("Progressing", "False") + `]}}`,
			"Failed", verdictFailing, transitioned},
		{"failing to create pods", `{"spec":{"replicas":2},"status":{"conditions":[
			` + conditionAt("ReplicaFailure", "True") + `]}}`,
			"Failed", verdictFailing, transitioned},
		{"paused", `{"spec":{"replicas":2,"paused":true}}`, "Paused", verdictPaused, ""},
		{"scaled to zero", `{"spec":{"replicas":0}}`, "Scaled to zero", verdictPaused, ""},
		{"no desired count", `{}`, "Scaled to zero", verdictPaused, ""},
		{"a new pod not yet ready beside the old one it replaces", `{"spec":{"replicas":1},
			"status":{"replicas":2,"updatedReplicas":1,"availableReplicas":1}}`, "Progressing", verdictPending, ""},
		{"updated but not yet available", `{"spec":{"replicas":2},"status":{"updatedReplicas":2}}`,
			"Progressing", verdictPending, ""},
	})
}

func TestAReplicatedWorkloadsStatusIsItsReadyReplicasAndScalingToZeroPausesIt(t *testing.T) {
	t.Parallel()

	replicas := []statusCase{
		{"ready", `{"spec":{"replicas":2},"status":{"readyReplicas":2}}`, "Ready", verdictOK, ""},
		{"progressing", `{"spec":{"replicas":2},"status":{"readyReplicas":1}}`, "Progressing", verdictPending, ""},
		{"scaled to zero", `{"spec":{"replicas":0}}`, "Scaled to zero", verdictPaused, ""},
	}
	assertStatuses(t, "apps/v1", "StatefulSet", replicas)
	failing := append(slices.Clone(replicas), statusCase{"failing to create pods", `{"spec":{"replicas":2},
		"status":{"conditions":[` + conditionAt("ReplicaFailure", "True") + `]}}`,
		"Failed", verdictFailing, transitioned})
	assertStatuses(t, "apps/v1", "ReplicaSet", failing)
	assertStatuses(t, "v1", "ReplicationController", failing)
	assertStatuses(t, "apps/v1", "DaemonSet", []statusCase{
		{"ready", `{"status":{"desiredNumberScheduled":3,"numberReady":3}}`, "Ready", verdictOK, ""},
		{"progressing", `{"status":{"desiredNumberScheduled":3,"numberReady":2}}`, "Progressing", verdictPending, ""},
		// No node wanting one is not a stop anyone asked for.
		{"no nodes", `{"status":{"desiredNumberScheduled":0}}`, "No nodes", verdictOK, ""},
	})
}

func TestACertificateRequestsStatusIsKubectls(t *testing.T) {
	t.Parallel()

	assertStatuses(t, "certificates.k8s.io/v1", "CertificateSigningRequest", []statusCase{
		{"pending", `{"status":{}}`, "Pending", verdictPending, ""},
		// Still pending, so a first sight starts from the creation and counts the wait.
		{"approved", `{"status":{"conditions":[` + conditionAt("Approved", "True") + `]}}`, "Approved", verdictPending, ""},
		// The approval's time is not the issue's, and a request records none for it.
		{"issued", `{"status":{"certificate":"Q0VSVA==","conditions":[` + conditionAt("Approved", "True") + `]}}`,
			"Approved,Issued", verdictOK, ""},
		{"denied", `{"status":{"conditions":[` + conditionAt("Denied", "True") + `]}}`, "Denied", verdictFailing, transitioned},
		{"failed", `{"status":{"conditions":[{"type":"Approved","status":"True"},` + conditionAt("Failed", "True") + `]}}`,
			"Approved,Failed", verdictFailing, transitioned},
	})
}

func TestADefinitionsStatusIsWhetherItServesItsKind(t *testing.T) {
	t.Parallel()

	assertStatuses(t, "apiextensions.k8s.io/v1", "CustomResourceDefinition", []statusCase{
		{"established", `{"status":{"conditions":[` + conditionAt("Established", "True") + `]}}`,
			"Established", verdictOK, transitioned},
		{"names taken", `{"status":{"conditions":[` + conditionAt("NamesAccepted", "False") + `,
			{"type":"Established","status":"False"}]}}`, "Names not accepted", verdictFailing, transitioned},
		{"pending", `{"status":{}}`, "Pending", verdictPending, ""},
		{"terminating", `{"metadata":{"deletionTimestamp":"` + deleting + `"},"status":{}}`, "Terminating", verdictPending, deleting},
	})
}

func TestAnAPIServicesStatusIsItsAvailableCondition(t *testing.T) {
	t.Parallel()

	assertStatuses(t, "apiregistration.k8s.io/v1", "APIService", []statusCase{
		{"available", `{"status":{"conditions":[` + conditionAt("Available", "True") + `]}}`,
			"Available", verdictOK, transitioned},
		{"unavailable", `{"status":{"conditions":[{"type":"Available","status":"False","reason":"MissingEndpoints",
			"lastTransitionTime":"` + transitioned + `"}]}}`, "Unavailable (MissingEndpoints)", verdictFailing, transitioned},
		{"unavailable for no reason given", `{"status":{"conditions":[{"type":"Available","status":"False"}]}}`,
			"Unavailable", verdictFailing, ""},
		{"not yet judged", `{"status":{"conditions":[{"type":"Available","status":"Unknown"}]}}`, "Unavailable", verdictPending, ""},
		{"no condition yet", `{"status":{}}`, "", "", ""},
	})
}

func TestAServiceCIDRsStatusIsItsReadyCondition(t *testing.T) {
	t.Parallel()

	assertStatuses(t, "networking.k8s.io/v1", "ServiceCIDR", []statusCase{
		{"ready", `{"status":{"conditions":[` + conditionAt("Ready", "True") + `]}}`,
			"Ready", verdictOK, transitioned},
		{"not ready", `{"status":{"conditions":[` + conditionAt("Ready", "False") + `]}}`,
			"NotReady", verdictFailing, transitioned},
		{"pending", `{"status":{}}`, "Pending", verdictPending, ""},
		{"unknown", `{"status":{"conditions":[` + conditionAt("Ready", "Unknown") + `]}}`, "Pending", verdictPending, transitioned},
		{"terminating", `{"metadata":{"deletionTimestamp":"` + deleting + `"}}`, "Terminating", verdictPending, deleting},
	})
}

func TestAVolumeAttachmentsStatusIsWhetherItIsAttached(t *testing.T) {
	t.Parallel()

	assertStatuses(t, "storage.k8s.io/v1", "VolumeAttachment", []statusCase{
		{"attached", `{"status":{"attached":true}}`, "Attached", verdictOK, ""},
		{"attaching", `{"status":{}}`, "Attaching", verdictPending, ""},
		{"attach failed", `{"status":{"attachError":{"message":"no","time":"` + transitioned + `"}}}`,
			"Attach failed", verdictFailing, transitioned},
		{"detach failed", `{"status":{"attached":true,"detachError":{"message":"no","time":"` + transitioned + `"}}}`,
			"Detach failed", verdictFailing, transitioned},
	})
}

func TestAResourceClaimsStatusIsKubectlsState(t *testing.T) {
	t.Parallel()

	assertStatuses(t, "resource.k8s.io/v1", "ResourceClaim", []statusCase{
		{"pending", `{"status":{}}`, "Pending", verdictPending, ""},
		{"allocated", `{"status":{"allocation":{}}}`, "Allocated", verdictOK, ""},
		{"allocated at a time", `{"status":{"allocation":{"allocationTimestamp":"` + transitioned + `"}}}`,
			"Allocated", verdictOK, transitioned},
		{"allocated and reserved", `{"status":{"allocation":{},"reservedFor":[{"name":"web"}]}}`, "Allocated,Reserved", verdictOK, ""},
		{"deleted", `{"metadata":{"deletionTimestamp":"` + deleting + `"},"status":{"allocation":{}}}`,
			"Allocated,Deleted", verdictPending, deleting},
		{"deleted before allocation", `{"metadata":{"deletionTimestamp":"` + deleting + `"},"status":{}}`,
			"Deleted", verdictPending, deleting},
	})
}

func TestAComponentsStatusIsItsHealthyCondition(t *testing.T) {
	t.Parallel()

	assertStatuses(t, "v1", "ComponentStatus", []statusCase{
		{"healthy", `{"conditions":[{"type":"Healthy","status":"True"}]}`, "Healthy", verdictOK, ""},
		{"unhealthy", `{"conditions":[{"type":"Healthy","status":"False"}]}`, "Unhealthy", verdictFailing, ""},
		{"no condition", `{}`, "", "", ""},
		{"another condition first", `{"conditions":[{"type":"Other","status":"False"},{"type":"Healthy","status":"True"}]}`,
			"Healthy", verdictOK, ""},
		{"a Healthy condition with no status", `{"conditions":[{"type":"Healthy"}]}`, "", "", ""},
	})
}

func TestAStoredObjectCarriesItsKindsStatus(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	openFileOf(t, s).now = func() int64 { return 1000 }
	crashing := podBody(t, `{"apiVersion":"v1","kind":"Pod","metadata":{"uid":"p","name":"web","namespace":"shop","resourceVersion":"1"},
		"status":{"phase":"Running","conditions":[`+conditionAt("Ready", "False")+`],
			"containerStatuses":[{"name":"web","state":{"waiting":{"reason":"CrashLoopBackOff"}}}]}}`)
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, crashing))
	require.NoError(t, s.ApplyChange(ctx, deploymentKind, watch.Added, jsonBody(t,
		`{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"uid":"d","name":"web","namespace":"shop","resourceVersion":"1"},
			"spec":{"replicas":1,"paused":true},"status":{}}`)))
	require.NoError(t, s.ApplyChange(ctx, configMapKind, watch.Added, jsonBody(t,
		`{"apiVersion":"v1","kind":"ConfigMap","metadata":{"uid":"c","name":"web","namespace":"shop","resourceVersion":"1"}}`)))

	rows := rowsOf(t, s, `SELECT uid, status_label, status_verdict, status_first_seen_at, status_cluster_at FROM objects ORDER BY uid`)
	assert.Equal(t, [][]any{
		{"c", nil, nil, nil, nil},
		{"d", "Paused", verdictPaused, int64(1000), nil},
		{"p", "CrashLoopBackOff", verdictFailing, int64(1000), nil},
	}, rows)
}

// statusTimes is one object's status_first_seen_at and status_cluster_at, nil for NULL.
func statusTimes(t *testing.T, s *Store, uid string) []any {
	t.Helper()
	rows := rowsOf(t, s, `SELECT status_first_seen_at, status_cluster_at FROM objects WHERE uid = ?`, uid)
	require.Len(t, rows, 1)
	return rows[0]
}

// nodeBody is a Node body at a resourceVersion, its Ready condition last changed at readyAt.
func nodeBody(t *testing.T, rv, ready, readyAt string, cordoned bool) *unstructured.Unstructured {
	t.Helper()
	u := jsonBody(t, `{"apiVersion":"v1","kind":"Node","metadata":{"uid":"n","name":"a","resourceVersion":"`+rv+`"},
		"status":{"conditions":[{"type":"Ready","status":"`+ready+`","lastTransitionTime":"`+readyAt+`"}]}}`)
	require.NoError(t, unstructured.SetNestedField(u.Object, cordoned, "spec", "unschedulable"))
	return u
}

// The cache's clock is the first sight's, whatever time the object carries.
func TestAWriteThatKeepsTheVerdictKeepsItsFirstSeenAt(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	f := openFileOf(t, s)
	f.now = func() int64 { return 1000 }
	require.NoError(t, s.ApplyChange(ctx, nodeKind, watch.Added, nodeBody(t, "1", "False", transitioned, false)))
	// Still failing, now cordoned too.
	f.now = func() int64 { return 2000 }
	require.NoError(t, s.ApplyChange(ctx, nodeKind, watch.Modified, nodeBody(t, "2", "False", transitioned, true)))

	assert.Equal(t, []any{int64(1000), ms(t, transitioned)}, statusTimes(t, s, "n"))
}

func TestAWriteThatChangesTheVerdictIsFirstSeenAtThatWrite(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	f := openFileOf(t, s)
	f.now = func() int64 { return 1000 }
	require.NoError(t, s.ApplyChange(ctx, nodeKind, watch.Added, nodeBody(t, "1", "True", created, false)))
	f.now = func() int64 { return 2000 }
	require.NoError(t, s.ApplyChange(ctx, nodeKind, watch.Modified, nodeBody(t, "2", "False", transitioned, false)))

	assert.Equal(t, []any{int64(2000), ms(t, transitioned)}, statusTimes(t, s, "n"))

	// A cordon's fact carries no time, so the cluster's time goes with the reading it was on.
	f.now = func() int64 { return 3000 }
	require.NoError(t, s.ApplyChange(ctx, nodeKind, watch.Modified, nodeBody(t, "3", "True", created, true)))

	assert.Equal(t, []any{int64(3000), nil}, statusTimes(t, s, "n"))
}

func TestAnObjectWhoseStatusGoesAwayKeepsNoTimes(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := newTestStore(t)
	pod := func(rv, status string) *unstructured.Unstructured {
		return jsonBody(t, `{"apiVersion":"v1","kind":"Pod","metadata":{"uid":"p","name":"web","namespace":"shop",
			"resourceVersion":"`+rv+`"},"status":`+status+`}`)
	}
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Added, pod("1",
		`{"phase":"Pending","conditions":[`+conditionAt("Ready", "False")+`]}`)))
	require.NoError(t, s.ApplyChange(ctx, podKind, watch.Modified, pod("2", `{}`)))

	assert.Equal(t, []any{nil, nil}, statusTimes(t, s, "p"))
}

// An older build stored no status for the kind: the relist that reads one is its first sight.
func TestARelistThatGivesAnOlderBuildsRowItsStatusIsFirstSeenThen(t *testing.T) {
	t.Parallel()

	s := newTestStore(t)
	f := openFileOf(t, s)
	f.now = func() int64 { return 1000 }
	applyAll(t, s, nodeKind, nodeBody(t, "1", "True", transitioned, false))
	_, err := db(t, s).ExecContext(context.Background(), `UPDATE objects SET writer_version = 0,
		status_label = NULL, status_verdict = NULL, status_first_seen_at = NULL, status_cluster_at = NULL`)
	require.NoError(t, err)

	f.now = func() int64 { return 2000 }
	relist(t, s, nodeKind, nodeBody(t, "1", "True", transitioned, false))

	assert.Equal(t, []any{int64(2000), ms(t, transitioned)}, statusTimes(t, s, "n"))
}
