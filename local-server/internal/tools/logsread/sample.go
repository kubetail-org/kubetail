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
// message through logline.ForModel. before and after are the lines of context counted
// around the range, apart from the page's own.
// The service ran ForModel already and it changes nothing run again; it stays the one
// gate a line reaches the model through.
type sample struct {
	resp                   logs.FetchResponse
	before, records, after []logline.Record
}

func sampleOf(resp logs.FetchResponse) sample {
	records := make([]logline.Record, len(resp.Records))
	for i, rec := range resp.Records {
		rec.Message = logline.ForModel(rec.Message)
		records[i] = rec
	}
	w, first, last := resp.Request.Window, 0, len(records)
	for w.Before.Lines > 0 && first < last && logsinput.PlaceOf(records[first], resp) == logsinput.PlaceBefore {
		first++
	}
	for w.After.Lines > 0 && first < last && logsinput.PlaceOf(records[last-1], resp) == logsinput.PlaceAfter {
		last--
	}
	return sample{resp: resp, before: records[:first], records: records[first:last], after: records[last:]}
}

// joined is every record the sample shows, oldest first: the page's between its context.
func (s sample) joined() []logline.Record {
	return slices.Concat(s.before, s.records, s.after)
}

// lines is each of records as the model reads it, marked with its place in the window.
func (s sample) lines(records []logline.Record) []string {
	lines := make([]string, len(records))
	for i, rec := range records {
		lines[i] = logsinput.LineText(rec, logsinput.PlaceOf(rec, s.resp))
	}
	return lines
}

// output is the sample as the model reads it: header, then one line per record.
func (s sample) output(header string) string {
	return strings.Join(append([]string{header}, s.lines(s.joined())...), "\n")
}

// fitting is how many of records, a page read dir, print within room bytes, each with
// the newline before it, counted from the end a page of fewer lines keeps
// (logs.FetchResponse.Dir). It counts a record whole: its hole's line, timestamp,
// stream and marks as well as its message.
func (s sample) fitting(records []logline.Record, dir logline.Direction, room int) int {
	lines := s.lines(records)
	if dir == logline.Older {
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

// size is the bytes records print in, each with the newline before it.
func (s sample) size(records []logline.Record) int {
	n := 0
	for _, line := range s.lines(records) {
		n += len("\n") + len(line)
	}
	return n
}

// countText is n lines in words.
func countText(n int) string {
	if n == 1 {
		return "1 line"
	}
	return strconv.Itoa(n) + " lines"
}

// header is the lines before the records: the read in words, the request as it
// ran, the page's tokens, its notices and the instances the read left out. A
// continuation's token carries on those of the response's Excluded; one that only a
// read of context left out is excluded from context alone, and is tried again. The words
// and the notices are cluster text, redacted as a receipt is; the tokens go after the
// redaction, which could change them.
func (s sample) header(in input, notes []logsinput.Note) string {
	scope := s.resp.Request.Scope
	typed := in.Sources
	if in.cursor != nil {
		typed = logsinput.SourcesOf(scope.Sources)
	}
	var b strings.Builder
	if n := len(s.records); n == 0 {
		b.WriteString("No lines of ")
	} else {
		b.WriteString("Read " + countText(n) + " of ")
	}
	b.WriteString(logsinput.SourcesText(typed))
	if scope.Grep != "" {
		b.WriteString(", matching /" + scope.Grep + "/")
	}
	var around []string
	if n := len(s.before); n > 0 {
		around = append(around, countText(n)+" before")
	}
	if n := len(s.after); n > 0 {
		around = append(around, countText(n)+" after")
	}
	if len(around) > 0 {
		b.WriteString(", with " + strings.Join(around, " and "))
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
	for _, n := range s.resp.Notices {
		// The notice's message does not name the container. One of an instance that left the
		// view is not in Excluded either: only a Dir says a read of context left it out.
		e := n.Exclusion
		switch {
		case e == nil || slices.ContainsFunc(s.resp.Excluded, func(x logs.Exclusion) bool { return x.Key() == e.Key() }):
		case n.Dir != "":
			notices.AddContextExcluded(*e)
		default:
			notices.AddExcluded(*e)
		}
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
// an open bound open, a side with no padding left out, and page_from left out on a
// continuation. Lines of context print as asked for, read or not, so a call made from the
// line asks again. With until open and after set, resolved_at is where the after
// padding starts.
func (s sample) requestText() string {
	req := s.resp.Request
	parts := []string{"since=" + boundText(req.Since), "until=" + boundText(req.Until)}
	if req.Until == nil && req.After.Span > 0 {
		parts = append(parts, "resolved_at="+logsinput.Stamp(s.resp.ResolvedAt))
	}
	if text := paddingText(req.Before); text != "" {
		parts = append(parts, "before="+text)
	}
	if text := paddingText(req.After); text != "" {
		parts = append(parts, "after="+text)
	}
	if req.PageFrom != "" {
		parts = append(parts, "page_from="+string(req.PageFrom))
	}
	parts = append(parts, "page_size="+strconv.Itoa(req.PageSize), "max_message_bytes="+strconv.Itoa(req.MaxMessageBytes),
		"max_page_bytes="+strconv.Itoa(req.MaxPageBytes))
	return "request: " + strings.Join(parts, " ")
}

// paddingText is one side's padding under the call's key, "" for none.
func paddingText(p logs.Padding) string {
	switch {
	case p.Span > 0:
		return iso8601.Format(p.Span)
	case p.Lines > 0:
		return strconv.Itoa(p.Lines)
	}
	return ""
}

func boundText(at *time.Time) string {
	if at == nil {
		return "open"
	}
	return logsinput.Stamp(*at)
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

// action is the sample as the row keeps it: the window the service ran, with a count of
// context only on a side that shows a line of it, since the chat's card takes padding after
// an open until as the range's end there; the lines the model read,
// whether the page had more either way, its notices, and the view View around this
// opens at the first line's moment.
func (s sample) action() tools.LogsReadAction {
	req := s.resp.Request
	read := tools.LogsReadAction{
		LogsScopeInput: req.Scope, Since: req.Since, Until: req.Until, Before: tools.LogsPaddingOf(req.Before), After: tools.LogsPaddingOf(req.After),
		ResolvedAt: s.resp.ResolvedAt, Lines: []tools.LogsReadLine{}, OlderMore: s.resp.Page.Prev != nil,
		NewerMore: s.resp.Page.Next != nil, Notices: []tools.LogsNotice{},
	}
	if len(s.before) == 0 {
		read.Before.Lines = 0
	}
	if len(s.after) == 0 {
		read.After.Lines = 0
	}
	if req.PageFrom != "" {
		read.PageFrom = &req.PageFrom
	}
	records := s.joined()
	for _, rec := range records {
		read.Lines = append(read.Lines, logsinput.ReadLine(rec))
	}
	for _, n := range s.resp.Notices {
		row := logs.Notice{Code: n.Code, Message: logline.ForModel(n.Message), Stream: n.Stream, Reason: n.Reason}
		read.Notices = append(read.Notices, tools.LogsNoticeOf(row))
	}
	if len(records) > 0 {
		read.ViewAround = logsinput.ViewAround(req.Scope, records[0].Timestamp, s.resp.ResolvedAt)
	}
	return read
}
