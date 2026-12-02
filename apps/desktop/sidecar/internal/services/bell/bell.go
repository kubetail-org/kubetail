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

// Package bell serves what is new since the bell was last opened. Every source
// numbers its changes from one counter, bell_seq, which the package owns, and
// the bell's mark is where that counter stood when the bell was last opened. It
// imports none of its sources: each implements Source.
package bell

import "context"

// Source is one kind of item the bell lists.
type Source interface {
	// GetBellSection is what of the source is new past mark, bell_seq's last
	// when the bell was last opened; 0 before the first.
	GetBellSection(ctx context.Context, mark Position) (Section, error)
	// ListenForBellSectionChanges receives when GetBellSection may answer
	// differently, with notices coalesced, until ctx ends.
	ListenForBellSectionChanges(ctx context.Context) <-chan struct{}
}

// Section is what a source's section of the bell holds that is new.
type Section struct {
	NewSeverity Severity // "" when nothing is new
}

// Severity is how loud what is new is.
type Severity string

const (
	SeverityCritical Severity = "critical"
	SeverityWarning  Severity = "warning"
	SeverityInfo     Severity = "info"
)

// rank orders the severities, quietest first; "" is none.
func (s Severity) rank() int {
	switch s {
	case SeverityInfo:
		return 1
	case SeverityWarning:
		return 2
	case SeverityCritical:
		return 3
	}
	return 0
}

// State is what is new since the bell was last opened.
type State struct {
	NewSeverity Severity // the highest among the new items; "" when nothing is new
}
