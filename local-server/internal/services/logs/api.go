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
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// A page's limits.
const (
	// MaxPageSize is the most lines one page holds, and DefaultPageSize the lines a
	// page holds when the request names none.
	MaxPageSize     = 500
	DefaultPageSize = 100
	// MaxPageBytesCap is the most a page's messages may sum to.
	MaxPageBytesCap = 1 << 20
	// MaxMessageBytesCap is the longest message a page carries: the file's own cap
	// plus the ellipsis clean writes, so a line the file cut arrives whole at the
	// default cap.
	MaxMessageBytesCap = logline.MaxMessage + len("…")
	// MaxPaddingSpan is the most a span of padding may be, and MaxPaddingLines the most
	// lines.
	MaxPaddingSpan  = 7 * 24 * time.Hour
	MaxPaddingLines = 100
)

// PageFrom is where a window's first page comes from.
type PageFrom string

const (
	PageFromFirst PageFrom = "first" // the window's oldest lines
	PageFromLast  PageFrom = "last"  // the window's newest lines
)

// Padding is how far a window extends past one end of its range, to show the
// lines around it: a number of lines, up to MaxPaddingLines, or a span of time, up to
// MaxPaddingSpan, at most one set and zero for none. Lines are the nearest the range over
// every container, whatever the grep, on the page that reaches that end of it. Fetch reads
// them as pages of their own; a page cursor never holds a count.
type Padding struct {
	Lines int
	Span  time.Duration
}

// Window is when a read looks: Since and Until, the range's bounds, each a moment
// that includes every line at it, nil for open; and Before and After, its padding.
type Window struct {
	Since, Until  *time.Time
	Before, After Padding
}

// Notice is something this page wants the caller to know: a Code, and a Message
// for people. It is about this page alone; a continuation carries none forward,
// and raises its own. Stream is the container it names, nil for none. Reason is
// why a stream-skipped notice skipped its container, or why a padding-short
// notice's padding ended where a limit or a failed read ended it, empty on every other.
// Exclusion is set on a stream-excluded notice alone: the instance the page or tail
// excluded. Dir is set on the padding-short notice of a count, and on the stream-excluded
// notice of an instance only a read of context left out, as the side read: Older for
// Before, Newer for After. It is empty on every other.
type Notice struct {
	Code      refusal.Code
	Message   string
	Stream    *refusal.Stream
	Reason    refusal.Code
	Exclusion *Exclusion
	Dir       logline.Direction
}

// FetchRequest is one page. A first page sets Scope, what is read, Window, when, and
// PageFrom; with no padding it may set Seen, a line the caller has of each stream,
// so that stream reads from strictly past its line (PageFromFirst) or before it
// (PageFromLast), and every other from the window's edge. A continuation sets
// Cursor, one of a page's Prev, Next or Follow as it came: the cursor holds the
// scope and the window. Beside a Next or Follow it may set Seen, merged into the
// cursor's entries, the newer line standing. An entry outside the window positions
// nothing. Beside any Cursor, Before and After may each be a number of lines, which no
// cursor holds, so a caller sends them again with each. PageSize is the lines of the range a
// page holds, 1 to MaxPageSize, 0 for DefaultPageSize; lines of context are past it.
// MaxMessageBytes cuts each message, 0 for the service's own cap.
// MaxPageBytes caps the sum of a page's messages, 0 for MaxPageBytesCap. The three
// are read on every page.
// ForModel, read on every page too, passes each message through logline.ForModel
// before the cut, so the cut falls on the redacted text. ServerUID, read on every
// page, is the one server the page may read, "" for the one the cluster cache was
// taken from: a page that finds the cluster on another is cluster.ErrIdentityMismatch.
// Excluded, with a cursor or without, is the exclusions the caller holds for the
// view, each an Exclusion's Encode: merged with the cursor's, an instance in either
// is read no more.
type FetchRequest struct {
	Scope
	Window
	Seen     []string
	PageFrom PageFrom
	Cursor   *string
	Excluded []string

	PageSize        int
	MaxMessageBytes int
	MaxPageBytes    int
	ForModel        bool
	ServerUID       string

	// named is each previous log a page before named as unserved, beside the cursor's:
	// a side of counted context reads with the range's.
	named []InstanceKey
}

// Page is the page's place in the window, each a page cursor, nil where there is
// none: Prev goes on toward older lines, Next toward newer, and Follow polls a
// live window's end for lines written since.
type Page struct {
	Prev   *string
	Next   *string
	Follow *string
}

// FetchResponse is one page of the window, oldest first. Request is the request as it
// ran: defaults filled, caps applied, ServerUID the server the page read, and for a
// continuation the Scope and Window the page cursor holds. Its Before and After keep a
// number of lines as asked, read or not; a line of context is one stamped outside the
// echoed bounds. ResolvedAt is the first page's clock. Notices is never nil: empty with
// nothing to say. Excluded is every exclusion in effect, the request's, its cursor's and
// the page's own, nil with none. An instance only the read of a counted padding left out is
// not in it, nor in the page's cursors: its stream-excluded notice alone names it. One of
// an instance the view no longer reads is in effect nowhere, and is left out. Dir is the
// way the page read: a page of fewer lines keeps those at the end it read from, the oldest
// going Newer and the newest going Older.
type FetchResponse struct {
	Request    FetchRequest
	ResolvedAt time.Time
	Dir        logline.Direction
	Page       Page
	Records    []logline.Record
	Notices    []Notice
	Excluded   []Exclusion
	// bytesCut is whether MaxPageBytes left out a line the page would otherwise show,
	// which a side of counted context reports as its read limit.
	bytesCut bool
	// named is each previous log the page's cursors carry as named unserved.
	named []InstanceKey
	// refused is the refusal of a page that excludes every instance it reads and shows
	// no line (G35), nil for any other: a line of counted context makes it an answer.
	refused error
}

// TailRequest is one tail. It starts from Since, that moment's lines included, or from
// Cursor, a page's Next or Follow: each stream reads past where the page left it, and
// the scope is the cursor's. One with both, or with neither, is refused. Seen, sent
// with either, is the last line the caller has of each container: that container reads
// past its line, and one not in Seen reads from the start. Excluded, beside either, is
// the exclusions the caller holds for the view, as a page's: merged with the cursor's,
// an instance in either is not read. MaxMessageBytes cuts each message, 0 for the
// service's own cap; ForModel redacts it first, as a page's.
type TailRequest struct {
	Scope
	Since           *time.Time
	Seen            []string
	Cursor          *string
	Excluded        []string
	MaxMessageBytes int
	ForModel        bool
}

// TailResponse is a tail as it opened: Request as it ran, the scope decoded from
// the cursor on a token start; ResolvedAt, the first page's clock the cursor carries,
// or now; and Frames, the tail itself.
type TailResponse struct {
	Request    TailRequest
	ResolvedAt time.Time
	Frames     *cluster.Stream[TailFrame]
}

// TailFrame is one frame of a tail, exactly one field set. Record is a line.
// Notice is something the tail wants the caller to know. Ended is why the
// tail ended, and is the last frame: tailing again would end the same way.
type TailFrame struct {
	Record *logline.Record
	Notice *Notice
	Ended  *refusal.Refusal
}
