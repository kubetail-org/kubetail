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

package logsread

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/safe"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/iso8601"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/tools"
	"github.com/kubetail-org/kubetail/local-server/internal/tools/internal/logsinput"
)

// notesBudget is the most bytes of notes on the sources a header prints.
const notesBudget = 4 << 10

// sample is a page as the model reads it: the response and its records, each
// message through logline.ForModel. The service ran it already and it changes
// nothing run again; it stays the one gate a line reaches the model through.
type sample struct {
	resp    logs.FetchResponse
	records []logline.Record
}

func sampleOf(resp logs.FetchResponse) sample {
	s := sample{resp: resp, records: make([]logline.Record, len(resp.Records))}
	for i, rec := range resp.Records {
		rec.Message = logline.ForModel(rec.Message)
		s.records[i] = rec
	}
	return s
}

// lines is each record as the model reads it, marked with its place in the window.
func (s sample) lines() []string {
	lines := make([]string, len(s.records))
	for i, rec := range s.records {
		lines[i] = logsinput.LineText(rec, logsinput.PlaceOf(rec, s.resp))
	}
	return lines
}

// output is the sample as the model reads it: header, then one line per record.
func (s sample) output(header string) string {
	return strings.Join(append([]string{header}, s.lines()...), "\n")
}

// fitting is how many of the sample's records print within room bytes, each with the
// newline before it, counted from the end a page of fewer lines keeps
// (logs.FetchResponse.Dir). It counts a record whole: its hole's line, timestamp,
// stream and marks as well as its message.
func (s sample) fitting(room int) int {
	lines := s.lines()
	if s.resp.Dir == logline.Older {
		slices.Reverse(lines)
	}
	for i, line := range lines {
		room -= len("\n") + len(line)
		if room < 0 {
			return i
		}
	}
	return len(lines)
}

// header is the lines before the records: the read in words, the request as it
// ran, the page's tokens, its notices and the instances the read left out, which a
// continuation's token carries on. The words and the notices are cluster
// text, redacted as a receipt is; the tokens go after the redaction, which could
// change them.
func (s sample) header(in input, notes []logsinput.Note) string {
	scope := s.resp.Request.Scope
	typed := in.Sources
	if in.cursor != nil {
		typed = logsinput.SourcesOf(scope.Sources)
	}
	var b strings.Builder
	switch n := len(s.records); n {
	case 0:
		b.WriteString("No lines of ")
	case 1:
		b.WriteString("Read 1 line of ")
	default:
		fmt.Fprintf(&b, "Read %d lines of ", n)
	}
	b.WriteString(logsinput.SourcesText(typed))
	if scope.Grep != "" {
		b.WriteString(", matching /" + scope.Grep + "/")
	}
	b.WriteString(".")
	b.WriteString(notesText(typed, scope.Sources, notes))
	lines := []string{safe.Redact(b.String()), s.requestText(), s.pageText()}
	var notices logsinput.Notices
	for _, n := range s.resp.Notices {
		notices.Add(n)
	}
	for _, e := range s.resp.Excluded {
		notices.AddExcluded(e)
	}
	return strings.Join(append(lines, notices.Lines()...), "\n")
}

// notesText is what the header says of each source beyond its name, up to
// notesBudget; the sources past it are counted.
func notesText(typed []logsinput.Source, sources []tools.LogsViewSource, notes []logsinput.Note) string {
	var b strings.Builder
	for i, text := range logsinput.NotesText(typed, sources, notes) {
		if b.Len()+len(text) > notesBudget {
			fmt.Fprintf(&b, " Notes on %d more sources left out.", len(notes)-i)
			break
		}
		b.WriteString(text)
	}
	return b.String()
}

// requestText is the request as the service ran it, under the call's own keys:
// an open bound open, a padding of nothing 0, and page_from left out on a
// continuation. With until open and after set, resolved_at is where the after
// padding starts.
func (s sample) requestText() string {
	req := s.resp.Request
	parts := []string{"since=" + boundText(req.Since), "until=" + boundText(req.Until)}
	if req.Until == nil && req.After != (logs.Padding{}) {
		parts = append(parts, "resolved_at="+logsinput.Stamp(s.resp.ResolvedAt))
	}
	parts = append(parts, "before="+paddingText(req.Before), "after="+paddingText(req.After))
	if req.PageFrom != "" {
		parts = append(parts, "page_from="+string(req.PageFrom))
	}
	parts = append(parts, "page_size="+strconv.Itoa(req.PageSize), "max_message_bytes="+strconv.Itoa(req.MaxMessageBytes),
		"max_page_bytes="+strconv.Itoa(req.MaxPageBytes))
	return "request: " + strings.Join(parts, " ")
}

func boundText(at *time.Time) string {
	if at == nil {
		return "open"
	}
	return logsinput.Stamp(*at)
}

func paddingText(p logs.Padding) string {
	if p.Span > 0 {
		return iso8601.Format(p.Span)
	}
	return strconv.Itoa(p.Lines)
}

// pageText is the page's three tokens, none for each the page has not.
func (s sample) pageText() string {
	token := func(c *string) string {
		if c == nil {
			return "none"
		}
		return *c
	}
	p := s.resp.Page
	return "page: prev=" + token(p.Prev) + " next=" + token(p.Next) + " follow=" + token(p.Follow)
}

// action is the sample as the row keeps it: the window the service ran, the lines
// the model read, whether the page had more either way, its notices, and the view
// View around this opens at the first line's moment.
func (s sample) action() tools.LogsReadAction {
	req := s.resp.Request
	read := tools.LogsReadAction{
		LogsScopeInput: req.Scope, Since: req.Since, Until: req.Until, Before: tools.LogsPaddingOf(req.Before), After: tools.LogsPaddingOf(req.After),
		ResolvedAt: s.resp.ResolvedAt, Lines: []tools.LogsReadLine{}, OlderMore: s.resp.Page.Prev != nil,
		NewerMore: s.resp.Page.Next != nil, Notices: []tools.LogsNotice{},
	}
	if req.PageFrom != "" {
		read.PageFrom = &req.PageFrom
	}
	for _, rec := range s.records {
		read.Lines = append(read.Lines, logsinput.ReadLine(rec))
	}
	for _, n := range s.resp.Notices {
		row := logs.Notice{Code: n.Code, Message: logline.ForModel(n.Message), Stream: n.Stream, Reason: n.Reason}
		read.Notices = append(read.Notices, tools.LogsNoticeOf(row))
	}
	if len(s.records) > 0 {
		read.ViewAround = logsinput.ViewAround(req.Scope, s.records[0].Timestamp, s.resp.ResolvedAt)
	}
	return read
}
