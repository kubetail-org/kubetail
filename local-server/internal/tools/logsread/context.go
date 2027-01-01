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
	"context"
	"errors"
	"slices"

	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// contextReserve is what a range with a count beside it leaves of the inline limit, for the
// counts in the request line and the tool's own notices, one a side.
const contextReserve = 512

// noRoom is why lines of context are left out of an answer that is full.
const noRoom = "the answer has no room for more: lower max_message_bytes or page_size"

// withContext is the range held shows, read again by req with the lines of context it
// counts, those farthest from the range dropped until the answer prints within the inline
// limit beside header. Where that read runs out of time, or its range no longer fits, as a
// live one that grew, it is held with a notice for each side.
func (t *Tool) withContext(ctx context.Context, id cluster.ClusterID, req logs.FetchRequest, held sample, header func(sample) string) (sample, error) {
	resp, err := t.logs.Fetch(ctx, id, req)
	switch {
	case err != nil && !errors.Is(err, cluster.ErrIdentityMismatch) && errors.Is(ctx.Err(), context.DeadlineExceeded):
		held.withoutContext(req, func(dir logline.Direction, asked int) logs.Notice {
			return logs.PaddingShort(dir, 0, asked, "the read ran out of time", refusal.CodeReadFailed)
		})
		return held, nil
	case err != nil:
		return sample{}, err
	}
	fits := func(s sample) bool { return len(s.output(header(s))) <= t.inlineLimit }
	s := sampleOf(resp)
	if s.trimContext(fits) {
		return s, nil
	}
	// The range grew, or the read's notices did. held keeps which side's read failed and the
	// containers the context alone left out, where that fits: what the read said of those
	// holds whatever cursors it would have handed on.
	kept := held
	kept.resp.Notices = slices.Concat(held.resp.Notices, s.contextExclusions(held.resp.Excluded))
	kept.withoutContext(req, s.heldShort)
	if fits(kept) {
		return kept, nil
	}
	held.withoutContext(req, func(dir logline.Direction, asked int) logs.Notice {
		return logs.PaddingShort(dir, 0, asked, noRoom, refusal.CodeReadLimit)
	})
	return held, nil
}

// withoutContext puts on s, a range read alone, the counts req asks for and, for each side,
// short: why it shows none of its lines.
func (s *sample) withoutContext(req logs.FetchRequest, short func(dir logline.Direction, asked int) logs.Notice) {
	echo := &s.resp.Request
	for _, c := range []struct {
		dir   logline.Direction
		asked int
		echo  *logs.Padding
	}{{logline.Newer, req.After.Lines, &echo.After}, {logline.Older, req.Before.Lines, &echo.Before}} {
		if c.asked == 0 {
			continue
		}
		if c.echo.Span == 0 {
			c.echo.Lines = c.asked
		}
		s.replaceShort(short(c.dir, c.asked))
	}
}

// trimContext drops the line of context farthest from the range, from the side that prints
// more, until fits holds of s, and answers whether it does. A side that loses any says so in
// place of what the service said of it. That notice changes the header, so each drop is
// measured whole.
func (s *sample) trimContext(fits func(sample) bool) bool {
	req := s.resp.Request
	for !fits(*s) {
		switch {
		case len(s.before) == 0 && len(s.after) == 0:
			return false
		case len(s.after) == 0 || s.size(s.before) > s.size(s.after):
			s.before = s.before[1:]
			s.replaceShort(logs.PaddingShort(logline.Older, len(s.before), req.Before.Lines, noRoom, refusal.CodeReadLimit))
		default:
			s.after = s.after[:len(s.after)-1]
			s.replaceShort(logs.PaddingShort(logline.Newer, len(s.after), req.After.Lines, noRoom, refusal.CodeReadLimit))
		}
	}
	return true
}

// heldShort is why the side going dir, asked lines, shows none beside the range as first
// read: the service's padding-short notice where the side's read failed, else no room.
func (s sample) heldShort(dir logline.Direction, asked int) logs.Notice {
	for _, n := range s.resp.Notices {
		if n.Code == refusal.CodePaddingShort && n.Dir == dir && (n.Reason == refusal.CodeReadFailed || n.Reason == refusal.CodeDenied) {
			return n
		}
	}
	return logs.PaddingShort(dir, 0, asked, noRoom, refusal.CodeReadLimit)
}

// contextExclusions is the stream-excluded notices of the instances only the read of
// context left out, each marked with its side's Dir, but those also holds.
func (s sample) contextExclusions(also []logs.Exclusion) []logs.Notice {
	var out []logs.Notice
	for _, n := range s.resp.Notices {
		if n.Code != refusal.CodeStreamExcluded || n.Exclusion == nil || n.Dir == "" {
			continue
		}
		if !slices.ContainsFunc(also, func(e logs.Exclusion) bool { return e.Key() == n.Exclusion.Key() }) {
			out = append(out, n)
		}
	}
	return out
}

// replaceShort puts short in place of the same side's notice, with the padding-short
// notices first, the older side's ahead, as the service orders them.
func (s *sample) replaceShort(short logs.Notice) {
	rest := slices.DeleteFunc(slices.Clone(s.resp.Notices), func(n logs.Notice) bool {
		return n.Code == short.Code && n.Dir == short.Dir
	})
	at := 0
	if short.Dir == logline.Newer && len(rest) > 0 && rest[0].Code == refusal.CodePaddingShort {
		at = 1
	}
	s.resp.Notices = slices.Insert(rest, at, short)
}
