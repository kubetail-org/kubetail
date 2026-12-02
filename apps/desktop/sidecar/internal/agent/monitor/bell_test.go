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

package monitor

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/bell"
)

// down is a critical signal of the fake integration.
var down = Signal{Name: "fake.down", Label: "Down", Severity: SeverityCritical}

// bellBench is a monitor never started, over the fake integration's target t,
// whose incidents a test writes through the store.
type bellBench struct {
	t        *testing.T
	m        *Monitor
	fake     *fakeIntegration
	targetID string
	occ      map[string]int // each incident's occurrences so far
	// automatic is whether the triage setting is on: an ordinary open then
	// queues an automatic triage, and alerts only by its outcome.
	automatic bool
}

func newBellBench(t *testing.T) *bellBench {
	t.Helper()
	fake := newFake(Target{Key: "t", Label: "t"})
	m := newTestMonitor(t, Registration{Name: "fake", Cadence: cadence, Signals: []Signal{crash, flip, down}, Integration: fake})
	return &bellBench{t: t, m: m, fake: fake, targetID: targetOf(t, m.store, "t"), occ: map[string]int{}}
}

// section is the monitor's bell section past mark.
func (b *bellBench) section(mark bell.Position) bell.Section {
	b.t.Helper()
	sec, err := b.m.GetBellSection(b.t.Context(), mark)
	require.NoError(b.t, err)
	return sec
}

// severity is the severity new past mark.
func (b *bellBench) severity(mark bell.Position) bell.Severity {
	b.t.Helper()
	return b.section(mark).NewSeverity
}

// lastPosition is bell_seq's last.
func (b *bellBench) lastPosition() bell.Position {
	b.t.Helper()
	return bell.Position(count(b.t, b.m.store.db, `SELECT `+bell.LastSeqSQL))
}

// open starts incident id's next occurrence on sig, baseline or ordinary.
func (b *bellBench) open(id string, sig Signal, baseline bool) {
	b.t.Helper()
	b.occ[id]++
	n := b.occ[id]
	s := start{occurrenceID: id + "-" + strconv.Itoa(n), incidentID: id, number: n, startedAt: t0, seenAt: t0, baseline: baseline}
	if n == 1 {
		s.open = &newIncident{uid: "u1", subject: Subject{Key: id}, signal: sig}
	}
	b.commit(changes{starts: []start{s}})
}

// end ends incident id's open occurrence for reason.
func (b *bellBench) end(id string, reason EndReason) {
	b.t.Helper()
	b.commit(changes{ends: []end{{occurrenceID: id + "-" + strconv.Itoa(b.occ[id]), incidentID: id, at: t0, reason: reason}}})
}

func (b *bellBench) commit(ch changes) {
	b.t.Helper()
	_, err := b.m.store.commit(b.t.Context(), b.targetID, 0, ch, t0, b.automatic)
	require.NoError(b.t, err)
}

// automate turns the triage setting on.
func (b *bellBench) automate() {
	b.t.Helper()
	require.NoError(b.t, b.m.store.setTriageModel(b.t.Context(), &testModel))
	b.automatic = true
}

// triage finishes a triage of incident id asked for by trigger as o.
func (b *bellBench) triage(id string, trigger triageTrigger, o triageOutcome) {
	b.t.Helper()
	_, err := b.m.store.db.Write.Exec(`UPDATE incidents SET triage_state = 'queued', triage_request_id = 'r', triage_trigger = ?,
		triage_verdict = NULL, triage_error = NULL WHERE id = ?`, string(trigger), id)
	require.NoError(b.t, err)
	require.NoError(b.t, b.m.store.finishTriage(b.t.Context(), triageRequest{id: "r", trigger: trigger, incidentID: IncidentID(id)}, o))
}

// Nothing is new on a fresh app.db; an incident that alerts is new at its own
// severity, and the highest among the new wins.
func TestTheBellSectionTakesTheHighestSeverityNew(t *testing.T) {
	b := newBellBench(t)
	assert.Equal(t, bell.Section{}, b.section(0))

	b.open("critical", down, false)
	assert.Equal(t, bell.SeverityCritical, b.severity(0))
	b.open("warning", crash, false)
	assert.Equal(t, bell.SeverityCritical, b.severity(0), "a warning beside it leaves Critical")
	assert.Equal(t, bell.SeverityWarning, b.severity(2), "alone it is Warning")
	assert.Equal(t, bell.Position(4), b.lastPosition())
	assert.Equal(t, bell.Severity(""), b.severity(4))
}

// A baseline incident, and one an automatic triage dismissed before it alerted,
// light nothing. A manual dismiss takes an alerted incident out; an automatic one
// never does, and a later manual attention brings it back.
func TestOnlyACountedIncidentIsNew(t *testing.T) {
	b := newBellBench(t)
	b.open("baseline", crash, true)
	b.automate()
	b.open("quiet", crash, false)
	b.triage("quiet", triggerAutomatic, dismissed)
	assert.Equal(t, bell.Severity(""), b.severity(0))

	b.open("alerted", crash, false)
	b.triage("alerted", triggerAutomatic, attention)
	b.triage("alerted", triggerAutomatic, dismissed)
	assert.Equal(t, bell.SeverityWarning, b.severity(0), "an automatic dismiss of an alerted incident leaves it counted")

	b.triage("alerted", triggerManual, dismissed)
	assert.Equal(t, bell.Severity(""), b.severity(0))
	b.end("alerted", EndResolved)
	b.open("alerted", crash, false)
	b.triage("alerted", triggerAutomatic, attention)
	assert.Equal(t, bell.Severity(""), b.severity(0), "the dismissal stands through later occurrences and their automatic triages")

	mark := b.lastPosition()
	b.triage("alerted", triggerManual, attention)
	assert.Equal(t, bell.SeverityWarning, b.severity(0), "a later manual attention counts it again")
	assert.Equal(t, bell.SeverityInfo, b.severity(mark), "its triage's done is new past the mark")
}

// A resolution is new as Info past the mark, whenever the mark was taken; a stop
// or a stale end is not. A new occurrence's open is new at the incident's
// severity.
func TestAnEndAndAnOpenAreNewPastTheMark(t *testing.T) {
	b := newBellBench(t)
	b.open("resolved", crash, false)
	b.open("stopped", crash, false)
	b.open("stale", crash, false)
	mark := b.lastPosition()
	b.end("resolved", EndResolved)
	b.end("stopped", EndStopped)
	b.end("stale", EndStale)
	assert.Equal(t, bell.SeverityInfo, b.severity(0), "resolved before any mark")
	assert.Equal(t, bell.SeverityInfo, b.severity(mark), "resolved past the mark taken before it")
	assert.Equal(t, bell.Severity(""), b.severity(b.lastPosition()))

	mark = b.lastPosition()
	b.open("resolved", crash, false)
	assert.Equal(t, bell.SeverityWarning, b.severity(mark), "the open of a seen incident's new occurrence")
	b.open("stopped", down, true)
	assert.Equal(t, bell.SeverityWarning, b.severity(b.lastPosition()-1), "a baseline occurrence opening on a counted incident is new too")
}

// A done triage of a counted incident is new as Info, open or ended; a failed
// one is not.
func TestADoneTriageIsNewAsInfo(t *testing.T) {
	b := newBellBench(t)
	b.open("open", crash, false)
	b.open("ended", crash, false)
	b.end("ended", EndStopped)
	b.open("failed", crash, false)
	mark := b.lastPosition()

	b.triage("failed", triggerManual, failedOutcome(TriageCodeRunFailed))
	assert.Equal(t, bell.Severity(""), b.severity(mark))
	b.triage("open", triggerManual, attention)
	b.triage("ended", triggerManual, attention)
	assert.Equal(t, bell.SeverityInfo, b.severity(mark))
	assert.Equal(t, bell.SeverityInfo, b.severity(b.lastPosition()-1), "the ended one's alone")
}

// Failing stranded triages at start alerts each incident that had not alerted,
// each new at its severity, which one mark clears; one that had alerted is not
// new again.
func TestStrandedTriagesAreNewUntilTheNextMark(t *testing.T) {
	b := newBellBench(t)
	b.open("alerted", crash, false)
	b.automate()
	b.open("a", down, false)
	b.open("c", crash, false)
	mark := b.lastPosition()
	queueAs(t, b.m.store.db, "alerted", "r", triggerAutomatic, nil)

	require.NoError(t, b.m.store.failStrandedTriages(t.Context()))

	assert.Equal(t, bell.SeverityCritical, b.severity(mark))
	assert.Equal(t, bell.SeverityWarning, b.severity(mark+1))
	assert.Equal(t, bell.Severity(""), b.severity(b.lastPosition()))
	assert.Equal(t, mark+2, b.lastPosition(), "one number each, none for the one that had alerted")
}

// Switching a target off ends its occurrences stopped, which is no news.
func TestTheSwitchOffIsNoNews(t *testing.T) {
	b := newBellBench(t)
	b.open("i1", crash, false)
	mark := b.lastPosition()

	_, err := b.m.SetEnabled(t.Context(), MonitorTargetID(b.targetID), false)
	require.NoError(t, err)

	assert.Equal(t, bell.Severity(""), b.severity(mark))
	assert.Equal(t, mark, b.lastPosition())
}

// A target's delete takes what its incidents lit, and a later incident takes a
// number past theirs. A target the integration lists and does not show, as a
// cluster marked for deletion, lights nothing; nor does one it no longer lists.
func TestOnlyAShownTargetsIncidentsAreNew(t *testing.T) {
	b := newBellBench(t)
	b.open("i1", down, false)
	b.fake.set(func(f *fakeIntegration) { f.hidden = map[string]bool{"t": true} })
	assert.Equal(t, bell.Severity(""), b.severity(0), "marked: clear at once")

	b.fake.set(func(f *fakeIntegration) { f.hidden, f.targets = nil, nil })
	assert.Equal(t, bell.Severity(""), b.severity(0), "its row deleted: clear until the monitor drops the target")

	last := b.lastPosition()
	require.NoError(t, b.m.store.reconcile(t.Context(), "fake", nil))
	assert.Equal(t, bell.Section{}, b.section(0))
	assert.Equal(t, last, b.lastPosition(), "the delete frees no position")
	b.targetID = targetOf(t, b.m.store, "t")
	b.fake.set(func(f *fakeIntegration) { f.targets = []Target{{Key: "t", Label: "t"}} })
	b.open("i2", crash, false)
	assert.Equal(t, bell.SeverityWarning, b.severity(last), "a later incident takes a position past theirs")
}

// A failed listing of the shown targets fails the section.
func TestTheBellSectionFailsOnAFailedListing(t *testing.T) {
	b := newBellBench(t)
	b.fake.set(func(f *fakeIntegration) { f.shownErr = assert.AnError })

	_, err := b.m.GetBellSection(t.Context(), 0)

	assert.ErrorIs(t, err, assert.AnError)
}

// A failed read of the incidents fails the section.
func TestTheBellSectionFailsOnAFailedRead(t *testing.T) {
	b := newBellBench(t)
	_, err := b.m.store.db.Write.Exec(`ALTER TABLE incidents RENAME TO gone_incidents`)
	require.NoError(t, err)

	_, err = b.m.GetBellSection(t.Context(), 0)

	assert.ErrorContains(t, err, "read bell section")
}

// The section's notice fires on an incidents commit, a targets commit and the
// integration's own notice, and on nothing once ctx ends.
func TestTheBellSectionsNoticeFollowsItsInputs(t *testing.T) {
	b := newBellBench(t)
	ctx, cancel := context.WithCancel(t.Context())
	changed := b.m.ListenForBellSectionChanges(ctx)

	b.m.store.db.Notify(appdb.KeyIncidents)
	testutil.Recv(t, changed, "the incidents' notice")
	b.m.store.db.Notify(appdb.KeyMonitorTargets)
	testutil.Recv(t, changed, "the targets' notice")
	b.fake.notify()
	testutil.Recv(t, changed, "the integration's notice")

	cancel()
	b.m.wg.Wait() // the monitor never started: the listener alone is in the group
	select {
	case <-changed: // one the merge passed on as ctx ended
	default:
	}
	b.m.store.db.Notify(appdb.KeyIncidents)
	b.fake.notify()
	// Bounded: an ended listener must stay silent.
	testutil.NoRecv(t, changed, 50*time.Millisecond, "a notice after ctx ended")
}

// The listener joins the monitor's group and ends as the monitor stops; a
// stopping monitor gives none.
func TestTheBellSectionsNoticeEndsWithTheMonitor(t *testing.T) {
	b := newBellBench(t)
	b.m.ListenForBellSectionChanges(t.Context())

	b.m.halt()
	b.m.wg.Wait()

	assert.Nil(t, b.m.ListenForBellSectionChanges(t.Context()))
}
