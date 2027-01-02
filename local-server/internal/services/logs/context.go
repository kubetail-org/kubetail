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

package logs

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/iso8601"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// pageFetcher reads one page whose padding is no count: Service.fetchPage, or a test's.
type pageFetcher func(ctx context.Context, id cluster.ClusterID, req FetchRequest) (FetchResponse, error)

// contextSide is one side of a range a request counts lines of context on: asked lines
// past bound, before it going Older and after it going Newer. span is the cursor's own
// padding there, token the range page's cursor that way, and live whether the range can
// still grow there. read is whether a page of the side was asked for. records are the lines
// read, oldest first, and short the notice of fewer than asked.
type contextSide struct {
	dir     logline.Direction
	asked   int
	bound   *time.Time
	span    time.Duration
	token   *string
	live    bool
	read    bool
	records []logline.Record
	short   *Notice
}

// fetchWithContext is the page fetch reads for req, with the lines of context req counts
// around the range. The range's page is read first, and each side whose end it reaches is
// one more first page (contextSide.request). A page read from a cursor reads only the side
// it reads toward, or each poll of a quiet range would give the lines before it again. The
// sides share what the range left of MaxPageBytes evenly, and the second has what the first
// left too. A side's failed read is its padding-short notice; a server move, a close or a
// cancel fails the whole page. Each side is read without every instance a side before it
// left out, and one notice names each. The answer's cursors and its Excluded are the
// range's: an instance a side alone left out is read again from them, and only the side's
// notices name it. A previous log named unserved is named once across the range, its
// sides and the pages after: each side reads with the logs named before it, and the
// answer's cursors carry those the sides name. A range that excludes every instance it
// reads, with no line to show, is refused only where no side has a line either (G35).
func fetchWithContext(ctx context.Context, id cluster.ClusterID, req FetchRequest, fetch pageFetcher) (FetchResponse, error) {
	if err := checkCounts(req); err != nil {
		return FetchResponse{}, err
	}
	before, after := req.Before.Lines, req.After.Lines
	if before == 0 && after == 0 {
		return orRefusal(fetch(ctx, id, req))
	}
	held, err := heldExclusions(req)
	if err != nil {
		return FetchResponse{}, err
	}
	req.Before.Lines, req.After.Lines = 0, 0
	resp, err := fetch(ctx, id, req)
	if err != nil {
		return resp, err
	}

	w := resp.Request.Window
	older := &contextSide{dir: logline.Older, asked: before, bound: w.Since, span: w.Before.Span, token: resp.Page.Prev}
	newer := &contextSide{dir: logline.Newer, asked: after, bound: w.Until, span: w.After.Span, token: resp.Page.Next, live: resp.Page.Follow != nil}
	var due []*contextSide
	// The newer side is read first: its read saves lines the older one sizes its windows from.
	for _, c := range []*contextSide{newer, older} {
		if c.asked == 0 {
			continue
		}
		if why := c.blocked(req.Cursor != nil, resp.Dir); why != "" {
			c.setShort(why, "")
			continue
		}
		if c.atLastMoment() {
			c.setShort("no "+c.beyond()+" line can be read", "")
			continue
		}
		due = append(due, c)
	}

	// The range's Excluded drops an instance out of its view, which may be back by the time
	// a side resolves: the sides read none the caller excluded (G29).
	excluded := mergeExclusions(resp.Excluded, held)
	// leftOut is each instance a side's read excluded, by the side's place in due: its notice
	// names the sides read after it, known once every side is done.
	type sideExclusion struct {
		at int
		e  Exclusion
	}
	var leftOut []sideExclusion
	named := resp.named
	left := resp.Request.MaxPageBytes - messageBytes(resp.Records)
	for i, c := range due {
		// Never a cap of 0, which a page takes as the service's own.
		if left <= 0 {
			c.setShort("the lines already read took all of the page's bytes: lower the message cap or the page size, or raise the page's byte cap", refusal.CodeReadLimit)
			continue
		}
		c.read = true
		sides := len(due) - i
		page, err := orRefusal(fetch(ctx, id, c.request(resp, excluded, named, (left+sides-1)/sides)))
		switch {
		case errors.Is(err, cluster.ErrIdentityMismatch), errors.Is(err, errServiceClosed), err != nil && errors.Is(ctx.Err(), context.Canceled):
			return FetchResponse{}, err
		case err != nil:
			c.setShort(contextFailure(ctx, err))
			continue
		}
		c.fill(page, left)
		named = mergeInstances(named, page.named)
		left -= messageBytes(c.records)
		for _, n := range page.Notices {
			if n.Code == refusal.CodeStreamExcluded && n.Exclusion != nil {
				// A page's Excluded drops an instance that left its view, though its notice
				// stands: the later sides must not read it either.
				e := *n.Exclusion
				if !slices.ContainsFunc(leftOut, func(x sideExclusion) bool { return x.e.Key() == e.Key() }) {
					leftOut = append(leftOut, sideExclusion{i, e})
				}
				excluded = mergeExclusions(excluded, []Exclusion{e})
				continue
			}
			// The cap a side's page names is its share, which fill words. A notice the answer
			// already holds is not given twice.
			if n.Code != refusal.CodePageByteLimitExceeded && !slices.ContainsFunc(resp.Notices, func(m Notice) bool { return reflect.DeepEqual(m, n) }) {
				resp.Notices = append(resp.Notices, n)
			}
		}
		excluded = mergeExclusions(excluded, page.Excluded)
	}

	// A side's line is a line to show (G35).
	if resp.refused != nil && len(older.records)+len(newer.records) == 0 {
		return FetchResponse{}, resp.refused
	}
	resp.refused = nil

	for _, x := range leftOut {
		n := due[x.at].excludedNotice(x.e, due[x.at+1:])
		if !slices.ContainsFunc(resp.Notices, func(m Notice) bool { return reflect.DeepEqual(m, n) }) {
			resp.Notices = append(resp.Notices, n)
		}
	}

	if len(named) > len(resp.named) {
		resp.Page = withNamed(resp.Page, named)
	}
	resp.Records = slices.Concat(older.records, resp.Records, newer.records)
	notices := []Notice{}
	for _, c := range []*contextSide{older, newer} {
		if c.short != nil {
			notices = append(notices, *c.short)
		}
	}
	resp.Notices = append(notices, resp.Notices...)
	// The echo keeps the counts as asked, but for a side the cursor pads by a span.
	if older.span == 0 {
		resp.Request.Before.Lines = before
	}
	if newer.span == 0 {
		resp.Request.After.Lines = after
	}
	return resp, nil
}

// orRefusal is a page fetch's answer, with the page's refusal as the error: a page read
// on its own has no side to give it a line.
func orRefusal(resp FetchResponse, err error) (FetchResponse, error) {
	if err == nil && resp.refused != nil {
		return FetchResponse{}, resp.refused
	}
	return resp, err
}

// checkCounts refuses a count of padding that cannot be read: one below 0, over
// MaxPaddingLines or beside a span is bad-padding, and one beside a first page's Seen is
// conflicting-parameters, as any padding is.
func checkCounts(req FetchRequest) error {
	for _, p := range []Padding{req.Before, req.After} {
		switch {
		case p.Lines < 0 || p.Lines > MaxPaddingLines:
			return refusal.New(refusal.CodeBadPadding, fmt.Sprintf("padding is 0 to %d lines", MaxPaddingLines))
		case p.Lines > 0 && p.Span != 0:
			return refusal.New(refusal.CodeBadPadding, "padding is a number of lines or a span of time, not both")
		case p.Lines > 0 && len(req.Seen) > 0 && req.Cursor == nil:
			return refusal.New(refusal.CodeConflictingParameters, "seen goes with a first page with no padding")
		}
	}
	return nil
}

// heldExclusions is the exclusions req carries, in its cursor and its Excluded.
func heldExclusions(req FetchRequest) ([]Exclusion, error) {
	excluded, err := decodeExclusions(req.Excluded)
	if err != nil || req.Cursor == nil {
		return excluded, err
	}
	c, err := decodeCursor(*req.Cursor)
	if err != nil {
		return nil, err
	}
	return mergeExclusions(c.excluded, excluded), nil
}

// blocked is why the side has no lines to read past the range's page, "" when it may: the
// range has no end there to count from, or lines of it may still lie between. A request
// with a cursor, whose page read going read, is told where the side shows, not to turn back
// for it.
func (c *contextSide) blocked(onCursor bool, read logline.Direction) string {
	place, bound, token, last := "before", "since", "prev", "prev is none"
	if c.dir == logline.Newer {
		place, bound, token, last = "after", "until", "next", "next and follow are none"
	}
	switch {
	case c.span > 0:
		return "the cursor already names a padding of " + iso8601.Format(c.span) + " there"
	case c.bound == nil:
		return bound + " is open, so no line lies " + place + " the range"
	case c.token == nil && !c.live && onCursor && c.dir != read:
		return "this page read the other way: it prints on the page that reached that end"
	case c.token == nil && !c.live:
		return ""
	case onCursor:
		return "it prints on the page whose " + last
	case c.live:
		return "until has not passed, so the range can still grow"
	}
	return "lines of the range may lie between: read on with " + token + " and send " + place + " again"
}

// atLastMoment is whether no moment lies past the side's bound: a page from there would
// read the bound's own lines, which are the range's.
func (c *contextSide) atLastMoment() bool {
	if c.dir == logline.Newer {
		return !c.bound.Before(logline.MaxTime)
	}
	return !c.bound.After(logline.MinTime)
}

// beyond is the lines past the side's bound, in words.
func (c *contextSide) beyond() string {
	if c.dir == logline.Newer {
		return "newer"
	}
	return "older"
}

// excludedNotice is the notice of e, an instance the side's read left out, which the
// range's cursors do not exclude: the range's next pages read it again. Its Dir is the
// side's. Each side of later that was read, was read without it too.
func (c *contextSide) excludedNotice(e Exclusion, later []*contextSide) Notice {
	sides := c.place()
	for _, l := range later {
		if l.read {
			sides += " and " + l.place()
		}
	}
	n := excludedNotice(e)
	n.Dir = c.dir
	n.Message = "reading the lines " + c.place() + " the range failed for this container, so it is left out of the lines " +
		sides + " the range; the range's next pages read it again: " + e.Message
	return n
}

// place is where the side's lines lie against the range.
func (c *contextSide) place() string {
	if c.dir == logline.Newer {
		return "after"
	}
	return "before"
}

// request is the first page that reads the side around ran, the range's page, within
// maxBytes: from a nanosecond past the bound, on the server ran read, with its scope and its
// caps, and with the exclusions of every page before it, so a container that failed is not
// waited for again, and the previous logs they named unserved, so none is named again.
func (c *contextSide) request(ran FetchResponse, excluded []Exclusion, named []InstanceKey, maxBytes int) FetchRequest {
	req := ran.Request
	req.Cursor, req.Seen, req.Excluded = nil, nil, nil
	req.PageSize, req.MaxPageBytes = c.asked, maxBytes
	// The scope carries the range's grep, which context is read without.
	req.Grep = ""
	if c.dir == logline.Newer {
		req.Window, req.PageFrom = Window{Since: new(c.bound.Add(1))}, PageFromFirst
	} else {
		req.Window, req.PageFrom = Window{Until: new(c.bound.Add(-1))}, PageFromLast
	}
	for _, e := range excluded {
		req.Excluded = append(req.Excluded, e.Encode())
	}
	req.named = named
	return req
}

// fill puts on the side the lines of page, its own, and why they are fewer than asked. A
// page keeps its first line though it is over the page's share of bytes, but the side
// drops one over left, what the other lines left of the whole answer's.
func (c *contextSide) fill(page FetchResponse, left int) {
	if messageBytes(page.Records) > left {
		c.setShort("its nearest line is over what the lines already read left of the page's bytes: lower the message cap", refusal.CodeReadLimit)
		return
	}
	c.records = page.Records
	more := page.Page.Next
	if c.dir == logline.Older {
		more = page.Page.Prev
	}
	overShare := slices.ContainsFunc(page.Notices, func(n Notice) bool { return n.Code == refusal.CodePageByteLimitExceeded })
	switch {
	case len(c.records) == c.asked:
	case more != nil && overShare:
		c.setShort("its nearest line alone is over its share of the page's bytes: lower the message cap", refusal.CodeReadLimit)
	case more != nil && page.bytesCut:
		c.setShort("the lines read took its share of the page's bytes: lower the message cap or the page size, or raise the page's byte cap", refusal.CodeReadLimit)
	case more != nil:
		// A page hands on a cursor too where its view changed as it read.
		c.setShort("the read stopped before the end, at a limit or because a container changed", "")
	case len(page.Excluded) > 0:
		c.setShort("no "+c.beyond()+" line of the containers that could be read", "")
	default:
		c.setShort("no "+c.beyond()+" line can be read", "")
	}
}

func (c *contextSide) setShort(why string, reason refusal.Code) {
	c.short = new(PaddingShort(c.dir, len(c.records), c.asked, why, reason))
}

// PaddingShort is the notice that the side of a range going dir shows got of the asked
// lines of context, and why.
func PaddingShort(dir logline.Direction, got, asked int, why string, reason refusal.Code) Notice {
	lines, place := "lines", "before"
	if asked == 1 {
		lines = "line"
	}
	if dir == logline.Newer {
		place = "after"
	}
	return Notice{
		Code: refusal.CodePaddingShort, Message: fmt.Sprintf("%d of the %d %s %s the range: %s", got, asked, lines, place, why),
		Reason: reason, Dir: dir,
	}
}

// contextFailure is why a side's read under ctx failed with err, in words and as a code.
func contextFailure(ctx context.Context, err error) (string, refusal.Code) {
	switch r, ok := refusal.As(err); {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return "the read ran out of time", refusal.CodeReadFailed
	case ok && r.Code == refusal.CodeUnauthorized:
		return "the read failed: " + r.Reason, refusal.CodeDenied
	case ok:
		return "the read failed: " + r.Reason, refusal.CodeReadFailed
	}
	return "the read failed", refusal.CodeReadFailed
}

// messageBytes is the sum of records' messages, as MaxPageBytes counts them.
func messageBytes(records []logline.Record) int {
	n := 0
	for _, rec := range records {
		n += len(rec.Message)
	}
	return n
}
