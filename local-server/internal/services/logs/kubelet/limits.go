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

package kubelet

// Quota is the limits a page's reads keep to, as bytes the body carries.
type Quota struct {
	// Second is the most of one second of one stream's log a page reads: a louder
	// second stops the stream there.
	Second int64
	// Stream and Gets are the bytes one stream downloads and the GETs it sends for
	// one query, and Query the bytes all its streams download together.
	Stream int64
	Gets   int
	Query  int64
	// Window is a quarter of the most a wide window of time reads before it is
	// stopped, and MinWindow the least a stream has left for one: under it the stream
	// is cut, and a stopped window is read again as the one-second window.
	Window, MinWindow int64
	// Part is the runtime's part size, the most a line of tailLines counts holds.
	Part int64
}

var DefaultQuota = Quota{
	Second: 1 << 20, Stream: 16 << 20, Gets: 16, Query: 64 << 20,
	Window: 4 << 20, MinWindow: 64 << 10, Part: 16 << 10,
}

// Limits is one stream's budget for one query. Its read alone touches it while the
// read runs, and its fill once the read has ended. A nil Limits is no limit.
type Limits struct {
	caps Quota
	// budget is the bytes the stream may download, fixed when the query starts.
	budget int64
	// Spent and Gets are what the stream has downloaded and sent.
	Spent int64
	Gets  int
	// WholeSeconds is a follow's fill, which reads every second whole: no second
	// stops it, and it is cut only at a second's end.
	WholeSeconds bool
}

// QueryLimits is the limits of one of a query's n streams: a budget of the smaller of
// c.Stream and c.Query ÷ n.
func QueryLimits(c Quota, n int) *Limits {
	return &Limits{caps: c, budget: min(c.Stream, c.Query/int64(n))}
}

// FollowLimits is the limits of a follow's gap fill, one of n streams, or of one alone
// where n is none: a round of fills reads no more than one query.
func FollowLimits(c Quota, n int) *Limits {
	l := QueryLimits(c, max(n, 1))
	l.WholeSeconds = true
	return l
}

// charge counts n bytes downloaded.
func (l *Limits) charge(n int64) {
	if l != nil {
		l.Spent += n
	}
}

// get counts a GET.
func (l *Limits) get() {
	if l != nil {
		l.Gets++
	}
}

// left is the bytes the stream may still download, below zero once a read has passed
// its budget.
func (l *Limits) left() int64 { return l.budget - l.Spent }

// windowCap is the bytes a wide window of time is stopped at.
func (l *Limits) windowCap() int64 {
	if l == nil {
		return 4 * DefaultQuota.Window
	}
	return min(4*l.caps.Window, l.left())
}

// UsedUp is whether the stream has spent its bytes or sent its GETs, after which its
// fill reads no further gap. Its first GET always runs, so a stream whose budget is
// zero still moves.
func (l *Limits) UsedUp() bool {
	return l != nil && (l.Gets >= l.caps.Gets || l.Gets > 0 && l.Spent >= l.budget)
}

// reached is whether the stream is cut at the end of a window: it is used up, or has
// less left than the least window.
func (l *Limits) reached() bool {
	return l != nil && (l.UsedUp() || l.left() < l.caps.MinWindow)
}

// forwardSpent is whether a forward read is cut: the stream has spent its bytes.
func (l *Limits) forwardSpent() bool {
	return l != nil && l.Spent >= l.budget
}

// tailLines is the lines the tailLines window asks for to hold need: no more than
// what is left of the budget holds at a part a line, and at least minBatch.
func (l *Limits) tailLines(need int64) int64 {
	if l != nil {
		need = min(need, l.left()/l.caps.Part)
	}
	return max(need, minBatch)
}

// second is the most one second of the log may hold before it stops the read, zero
// for a read no second stops: one under no limits, or a follow's fill.
func (l *Limits) second() int64 {
	if l == nil || l.WholeSeconds {
		return 0
	}
	return l.caps.Second
}
