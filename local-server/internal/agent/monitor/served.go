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
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/apimeta"
)

// The ids the reads serve, each a UUID string.
type (
	MonitorTargetID      string
	IncidentID           string
	IncidentOccurrenceID string
)

// ReadState is what a target's last reading could judge.
type ReadState string

const (
	ReadStateNeverRead ReadState = "never_read" // no reading has committed
	ReadStateOk        ReadState = "ok"         // every signal was judged
	ReadStatePartial   ReadState = "partial"    // some signals were not
	ReadStateFailed    ReadState = "failed"     // no signal was
)

// The served records are compared by value, so a re-read that changed nothing
// sends nothing: a nullable value is a zero value beside a flag, never a
// pointer.

// MonitorTarget is a target as the targets watch serves it.
type MonitorTarget struct {
	ID          MonitorTargetID
	Integration string
	Key         string
	Label       string
	CurrentUID  string // "" before a reading named one
	Enabled     bool
	ReadState   ReadState
	// UnknownSignals is each registered signal the last reading could not judge,
	// sorted by name.
	UnknownSignals []UnknownSignal
	CanTriage      bool // its integration has a Triager
}

// Equal reports whether t and u hold the same values.
func (t MonitorTarget) Equal(u MonitorTarget) bool {
	return t.ID == u.ID && t.Integration == u.Integration && t.Key == u.Key && t.Label == u.Label &&
		t.CurrentUID == u.CurrentUID && t.Enabled == u.Enabled && t.ReadState == u.ReadState &&
		slices.Equal(t.UnknownSignals, u.UnknownSignals) && t.CanTriage == u.CanTriage
}

// UnknownSignal is a signal a reading could not judge, and why.
type UnknownSignal struct {
	Name   string
	Reason ReadErrorCode
}

// MonitorSignal is a registered signal as the list serves it.
type MonitorSignal struct {
	Name        string
	Integration string
	Label       string
	Severity    Severity
}

// Incident is an incident as the incidents watch serves it.
type Incident struct {
	ID           IncidentID
	TargetID     MonitorTargetID
	TargetUID    string
	SubjectLabel string
	// SubjectAttributes is the subject's label–value pairs, sorted by label.
	SubjectAttributes []Attribute
	Signal            string
	SignalLabel       string
	Severity          Severity
	FirstSeenAt       time.Time
	Open              bool
	OccurrenceCount   int
	LastStartedAt     time.Time // its newest occurrence's start
	LastSeenAt        time.Time // zero while open
	LastEndReason     EndReason // "" while open
	Triage            IncidentTriage
}

// Equal reports whether i and j hold the same values.
func (i Incident) Equal(j Incident) bool {
	return i.ID == j.ID && i.TargetID == j.TargetID && i.TargetUID == j.TargetUID &&
		i.SubjectLabel == j.SubjectLabel && slices.Equal(i.SubjectAttributes, j.SubjectAttributes) &&
		i.Signal == j.Signal && i.SignalLabel == j.SignalLabel && i.Severity == j.Severity &&
		i.FirstSeenAt.Equal(j.FirstSeenAt) && i.Open == j.Open && i.OccurrenceCount == j.OccurrenceCount &&
		i.LastStartedAt.Equal(j.LastStartedAt) && i.LastSeenAt.Equal(j.LastSeenAt) &&
		i.LastEndReason == j.LastEndReason && i.Triage == j.Triage
}

// Attribute is one label–value pair describing an incident's subject.
type Attribute struct {
	Label string
	Value string
}

// ParseAttributes is a stored JSON object of strings as label–value pairs,
// sorted by label.
func ParseAttributes(stored string) ([]Attribute, error) {
	var m map[string]string
	if err := json.Unmarshal([]byte(stored), &m); err != nil {
		return nil, fmt.Errorf("read attributes: %w", err)
	}
	out := make([]Attribute, 0, len(m))
	for _, label := range slices.Sorted(maps.Keys(m)) {
		out = append(out, Attribute{Label: label, Value: m[label]})
	}
	return out, nil
}

// IncidentOccurrence is an occurrence as the occurrence feed serves it.
type IncidentOccurrence struct {
	ID         IncidentOccurrenceID
	IncidentID IncidentID
	Seq        int
	StartedAt  time.Time
	EndedAt    time.Time // zero while open
	EndReason  EndReason // "" while open
	DetailJSON string    // incident_occurrences.detail_json
}

// MonitorTargetCollectionWatchFrame is one frame on the targets watch. Target is
// nil on the Bookmark.
type MonitorTargetCollectionWatchFrame struct {
	Type   apimeta.CollectionWatchFrameType
	Target *MonitorTarget
}

// ID is the item's id, nil on a Bookmark. It keys every change, a Deleted
// included, whose item is not read.
func (f MonitorTargetCollectionWatchFrame) ID() *MonitorTargetID {
	if f.Target == nil {
		return nil
	}
	return &f.Target.ID
}

// IncidentCollectionWatchFrame is one frame on the incidents watch. Incident is
// nil on the Bookmark.
type IncidentCollectionWatchFrame struct {
	Type     apimeta.CollectionWatchFrameType
	Incident *Incident
}

// ID is the item's id, nil on a Bookmark. It keys every change, a Deleted
// included, whose item is not read.
func (f IncidentCollectionWatchFrame) ID() *IncidentID {
	if f.Incident == nil {
		return nil
	}
	return &f.Incident.ID
}

// IncidentOccurrenceEventFeedFrameType classifies a frame on the occurrence feed.
type IncidentOccurrenceEventFeedFrameType string

const (
	// IncidentOccurrenceEventFeedFrameOccurrence carries an occurrence to upsert by id.
	IncidentOccurrenceEventFeedFrameOccurrence IncidentOccurrenceEventFeedFrameType = "Occurrence"
	// IncidentOccurrenceEventFeedFrameBookmark closes the snapshot, once, carrying none.
	IncidentOccurrenceEventFeedFrameBookmark IncidentOccurrenceEventFeedFrameType = "Bookmark"
)

// IncidentOccurrenceEventFeedFrame is one frame on an incident's occurrence feed.
// IncidentID is the feed's scope, on every frame; Occurrence is nil on the Bookmark.
type IncidentOccurrenceEventFeedFrame struct {
	Type       IncidentOccurrenceEventFeedFrameType
	IncidentID IncidentID
	Occurrence *IncidentOccurrence
}

// ListSignals is every registered signal, in registration order.
func (m *Monitor) ListSignals() []MonitorSignal {
	out := []MonitorSignal{}
	for _, reg := range m.regs {
		for _, s := range reg.Signals {
			out = append(out, MonitorSignal{Name: s.Name, Integration: reg.Name, Label: s.Label, Severity: s.Severity})
		}
	}
	return out
}

// SetEnabled turns a target's monitoring on or off, in its own transaction, and
// answers the target as the switch left it. ErrNoTarget for no such target, or
// one whose integration the build lacks.
func (m *Monitor) SetEnabled(ctx context.Context, id MonitorTargetID, enabled bool) (MonitorTarget, error) {
	row, err := m.store.setEnabled(ctx, string(id), enabled)
	if err != nil {
		return MonitorTarget{}, err
	}
	return m.servedTarget(row)
}

// servedTarget is row as served: its unknown signals and read state derived
// against the signals its integration registers, so an entry for a signal the
// build lacks is left out.
func (m *Monitor) servedTarget(row storedTarget) (MonitorTarget, error) {
	var stored map[string]ReadErrorCode
	if err := json.Unmarshal([]byte(row.unknown), &stored); err != nil {
		return MonitorTarget{}, fmt.Errorf("read unknown signals: %w", err)
	}
	reg := m.byName[row.integration]
	unknown := []UnknownSignal{}
	for _, name := range slices.Sorted(maps.Keys(stored)) {
		if reg.names[name] {
			unknown = append(unknown, UnknownSignal{Name: name, Reason: stored[name]})
		}
	}
	var state ReadState
	switch {
	case !row.read:
		state = ReadStateNeverRead
	case len(unknown) == 0:
		state = ReadStateOk
	case len(unknown) == len(reg.names):
		state = ReadStateFailed
	default:
		state = ReadStatePartial
	}
	return MonitorTarget{
		ID: MonitorTargetID(row.id), Integration: row.integration, Key: row.key, Label: row.label,
		CurrentUID: row.uid, Enabled: row.enabled, ReadState: state, UnknownSignals: unknown,
		CanTriage: reg.Triager != nil,
	}, nil
}
