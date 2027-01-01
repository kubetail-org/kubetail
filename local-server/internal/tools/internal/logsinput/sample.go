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

package logsinput

import (
	"fmt"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/tools"
)

// A sample's sizes, in bytes. DefaultMessageBytes is where the tools cut each
// message by default. SampleBudget is LogsRead's default and most for the page's
// bytes, and LogsWatch's for the lines it holds.
const (
	DefaultMessageBytes = 2 << 10
	SampleBudget        = 16 << 10
)

// NoticesBudget is the most bytes of notices a header prints. A page can name
// every one of logs.MaxStreams streams in a stream-skipped notice, and a day-long
// follow raises one each time a stream restarts.
const NoticesBudget = 2 << 10

// Notices is a header's notices and the instances its read left out: one line each,
// its message through logline.ForModel, while they fit NoticesBudget, and the rest
// counted, the notices apart from the exclusions.
type Notices struct {
	lines                     []string
	size                      int
	noticesOut, exclusionsOut int
}

// Add keeps n's line, or counts it once the budget is spent.
func (ns *Notices) Add(n logs.Notice) {
	if ns.spent(&ns.noticesOut) {
		return
	}
	ns.add("notice: "+string(n.Code)+": "+logline.ForModel(n.Message), &ns.noticesOut)
}

// AddExcluded keeps the line of an instance the read left out, or counts it once
// the budget is spent: its container, then why. An exclusion a request or cursor
// carried has no message. A message is cut to the room left, so a long one never
// costs the line that names the container.
func (ns *Notices) AddExcluded(e logs.Exclusion) { ns.addExclusion("excluded", e) }

// AddContextExcluded is AddExcluded for an instance only a read of the lines of context
// left out: the range and its tokens still read it.
func (ns *Notices) AddContextExcluded(e logs.Exclusion) { ns.addExclusion("excluded from context", e) }

func (ns *Notices) addExclusion(label string, e logs.Exclusion) {
	if ns.spent(&ns.exclusionsOut) {
		return
	}
	named := label + ": " + streamOf(e.Stream) + ": " + string(e.Reason)
	line := named
	if e.Message != "" {
		line += ": " + logline.ForModel(e.Message)
	}
	// As much of the message as fits after the name, or the name alone.
	if room := NoticesBudget - ns.size - 1; len(line) > room {
		if cut := room - len(cutMark); cut > len(named) {
			line = line[:tools.RuneBoundary(line, cut)] + cutMark
		} else {
			line = named
		}
	}
	ns.add(line, &ns.exclusionsOut)
}

// cutMark ends an exclusion's message cut to the budget.
const cutMark = "…"

// Full is whether the budget is spent: a line added now is only counted.
func (ns *Notices) Full() bool { return ns.noticesOut+ns.exclusionsOut > 0 }

// spent counts one more line left out in out once the budget is spent, so a
// day-long follow's notices past it cost no formatting.
func (ns *Notices) spent(out *int) bool {
	if ns.Full() {
		*out++
	}
	return ns.Full()
}

func (ns *Notices) add(line string, out *int) {
	if ns.size+len(line)+1 > NoticesBudget {
		*out++
		return
	}
	ns.lines = append(ns.lines, line)
	ns.size += len(line) + 1
}

// Lines is the lines kept, then one counting the notices left out and one the
// exclusions, so an exclusion past the budget still reads as one.
func (ns *Notices) Lines() []string {
	lines := ns.lines
	if ns.noticesOut > 0 {
		lines = append(lines, fmt.Sprintf("notice: %d more notices left out", ns.noticesOut))
	}
	if ns.exclusionsOut > 0 {
		lines = append(lines, fmt.Sprintf("excluded: %d more exclusions left out", ns.exclusionsOut))
	}
	return lines
}

// The marks of a line outside a read's range, which LineText prints before its
// message.
const (
	PlaceBefore = "[before] "
	PlaceAfter  = "[after] "
)

// PlaceOf is rec's mark in resp's window: PlaceBefore before the echoed Since,
// PlaceAfter past the echoed Until, or, with Until open and a span After, at or past
// ResolvedAt, where the service ends an open range; "" inside the range. The
// bounds include their moment.
func PlaceOf(rec logline.Record, resp logs.FetchResponse) string {
	w := resp.Request.Window
	switch {
	case w.Since != nil && rec.Timestamp.Before(*w.Since):
		return PlaceBefore
	case w.Until != nil && rec.Timestamp.After(*w.Until):
		return PlaceAfter
	case w.Until == nil && w.After.Span > 0 && !rec.Timestamp.Before(resp.ResolvedAt):
		return PlaceAfter
	}
	return ""
}

// LineText is rec as the model reads it: the hole before it on a line of its own,
// then its timestamp, its stream, place, which is "" or a mark, and its message,
// saying the bytes the service cut from it. A message holds no newline, so every
// line a record writes starts with Local-Server's [ or a timestamp.
func LineText(rec logline.Record, place string) string {
	line := Stamp(rec.Timestamp) + " " + streamOf(rec.Stream) + " " + place + rec.Message
	if rec.TruncatedBytes > 0 {
		line += fmt.Sprintf(" … [%d bytes cut]", rec.TruncatedBytes)
	}
	if rec.Gap == nil {
		return line
	}
	return "[lines may be missing from " + streamOf(rec.Stream) + " between " + Stamp(rec.Gap.After) + " and " + Stamp(rec.Gap.Before) + "]\n" + line
}

// streamOf is a stream as a line names it.
func streamOf(k logline.StreamKey) string {
	s := k.Namespace + "/" + k.PodName + "/" + k.ContainerName
	if k.Previous {
		s += " (previous)"
	}
	return s
}

// stampLayout is RFC 3339 with nine fraction digits always, so a printed timestamp
// copied into since and until names that one nanosecond.
const stampLayout = "2006-01-02T15:04:05.000000000Z"

// Stamp is t in stampLayout, in UTC.
func Stamp(t time.Time) string { return t.UTC().Format(stampLayout) }

// ReadLine is rec as an action keeps it.
func ReadLine(rec logline.Record) tools.LogsReadLine {
	return tools.LogsReadLine{
		Timestamp: rec.Timestamp, Namespace: rec.Stream.Namespace, PodName: rec.Stream.PodName, ContainerName: rec.Stream.ContainerName,
		Previous: rec.Stream.Previous, Message: rec.Message, Gap: rec.Gap, TruncatedBytes: rec.TruncatedBytes,
	}
}

// ViewAround is the view View around this opens: view at the moment at, unpinned,
// resolved at resolvedAt.
func ViewAround(view tools.LogsScopeInput, at, resolvedAt time.Time) *tools.LogsViewAction {
	return &tools.LogsViewAction{
		LogsScopeInput: view, Anchor: tools.LogsViewAnchor{Kind: tools.LogsAnchorAt, At: &at}, ResolvedAt: resolvedAt,
	}
}
