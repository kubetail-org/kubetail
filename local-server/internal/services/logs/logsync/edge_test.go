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

package logsync

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstest"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// These tests hold the two parts of a tail to the edge between them: catching up reads
// each instance up to its edge (a demand whose far bound is the edge), and the follow
// starts there. A line is either up to the edge or past it, so it is sent once.

// placeAt is the place of the ordinal-th line at d past 10:00.
func placeAt(d time.Duration, ordinal int) logstore.Pos {
	return logstore.Pos{TS: at(d).UnixNano(), Ord: ordinal}
}

// newWeb1 is web-1's log holding lines, its refusals the kubelet's status errors.
func newWeb1(lines ...string) *logstest.Backend {
	b := logstest.NewBackend()
	b.Add(lines...)
	b.Refused = func(d logstest.Denial) error {
		return &kubelet.StatusError{Code: d.Code, Message: d.Message, PodGone: d.PodGone, RetryAfter: d.RetryAfter}
	}
	return b
}

// tailingWith is get, with the kubelet's answer to tailLines=1 replaced by newest.
func tailingWith(get kubelet.Getter, newest string) kubelet.Getter {
	return func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
		if q.Get("tailLines") == "1" {
			return io.NopCloser(strings.NewReader(newest + "\n")), nil
		}
		return get(ctx, path, q)
	}
}

// probeOn is h's edge from a probe through get that must not fail.
func probeOn(t *testing.T, h *Handle, get kubelet.Getter) (Edge, bool) {
	t.Helper()
	e, ok, err := h.ProbeEdge(t.Context(), get)
	require.NoError(t, err)
	return e, ok
}

// catchUpTo reads web-1 from its log's beginning up to e, as a tail's catching up does.
func catchUpTo(t *testing.T, h *Handle, e Edge) {
	t.Helper()
	_, err := h.Cover(t.Context(), Demand{At: logstore.Oldest, Dir: logline.Newer, Far: &e.At, Want: 1 << 20, Keep: keepAll})
	require.NoError(t, err)
}

// messagesIn is the messages of lines up to e, and of those past it.
func messagesIn(lines []logstore.Line, e Edge) (upTo, past []string) {
	upTo, past = []string{}, []string{}
	for _, l := range lines {
		if l.Pos.Compare(e.At) > 0 {
			past = append(past, l.Message)
		} else {
			upTo = append(upTo, l.Message)
		}
	}
	return upTo, past
}

// edgeRun is one tail's parts over web-1's log b: the probe through get, catching up
// to the edge, then between, then the follow from the edge. It answers the edge, the
// messages caught up, those the follow saved past the edge, and web-1's chunks.
func edgeRun(t *testing.T, b *logstest.Backend, get kubelet.Getter, beforeCatchUp, between func()) (Edge, []string, []string, []logstore.Chunk) {
	t.Helper()
	file, row := testFile(t, noJanitor)
	reg, _ := followRegistry(t, file, b, servesWeb1, noGrace)
	h := handleOn(t, reg, row, b)
	e, ok := probeOn(t, h, get)
	require.True(t, ok)
	if beforeCatchUp != nil {
		beforeCatchUp()
	}
	catchUpTo(t, h, e)
	_, lines := saved(t, reg, row)
	caught, _ := messagesIn(lines, e)
	if between != nil {
		between()
	}
	followOn(t, h, &e)
	tick()
	chunks, lines := saved(t, reg, row)
	_, live := messagesIn(lines, e)
	return e, caught, live, chunks
}

// The edge is the last line at the newest time, so catching up takes every line up to
// it. The follow starts at the top of the edge's second, reads that second's lines
// again, and saves none of them: it joins the edge, and only what is written after is
// live (G37).
func TestTheEdgeIsTheLastLineAtTheNewestTime(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		log    []string
		edge   Edge
		caught []string
	}{
		"several lines share it": {
			[]string{stamped(0, "a"), stamped(1500*time.Millisecond, "b"), stamped(1500*time.Millisecond, "c"), stamped(1500*time.Millisecond, "d")},
			Edge{At: placeAt(1500*time.Millisecond, 2), Message: "d"},
			[]string{"a", "b", "c", "d"},
		},
		"every line shares it": {
			[]string{stamped(time.Second, "a"), stamped(time.Second, "b"), stamped(time.Second, "c")},
			Edge{At: placeAt(time.Second, 2), Message: "c"},
			[]string{"a", "b", "c"},
		},
		"other lines share its second": {
			[]string{stamped(1200*time.Millisecond, "a"), stamped(1500*time.Millisecond, "b"), stamped(1700*time.Millisecond, "c")},
			Edge{At: placeAt(1700*time.Millisecond, 0), Message: "c"},
			[]string{"a", "b", "c"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				b := newWeb1(tc.log...)

				e, caught, live, chunks := edgeRun(t, b, b.Get, nil, func() { b.Add(stamped(1900*time.Millisecond, "live")) })

				assert.Equal(t, tc.edge, e)
				assert.Equal(t, tc.caught, caught)
				assert.Equal(t, []string{"live"}, live)
				assert.Len(t, chunks, 1, "the follow joins the edge")
				assert.Equal(t, "2026-10-18T10:00:01Z", b.Requests()[len(b.Requests())-1].Get("sinceTime"))
			})
		})
	}
}

// Two finished lines and a message still being written share one timestamp. The edge
// is the last finished line, and the message is live once it is finished (case 35,
// G37, G38).
func TestAnUnfinishedNewestMessageIsLive(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := newWeb1(stamped(1500*time.Millisecond, "a"), stamped(1500*time.Millisecond, "b"))
		b.AddPart(stamped(1500*time.Millisecond, "xxx"))

		e, caught, live, chunks := edgeRun(t, b, b.Get, nil, func() { b.Add(stamped(1500*time.Millisecond, "yyy")) })

		assert.Equal(t, Edge{At: placeAt(1500*time.Millisecond, 1), Message: "b"}, e)
		assert.Equal(t, []string{"a", "b"}, caught)
		assert.Equal(t, []string{"xxxyyy"}, live)
		assert.Len(t, chunks, 1)
	})
}

// A line stamped with the edge's own time after the probe is past the edge by its
// ordinal, so it is live, once (G37, G38).
func TestALineAtTheEdgesTimeWrittenAfterTheProbeIsLive(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := newWeb1(stamped(0, "a"), stamped(1500*time.Millisecond, "b"))

		e, caught, live, chunks := edgeRun(t, b, b.Get, func() { b.Add(stamped(1500*time.Millisecond, "late")) }, nil)

		assert.Equal(t, placeAt(1500*time.Millisecond, 0), e.At)
		assert.Equal(t, []string{"a", "b"}, caught)
		assert.Equal(t, []string{"late"}, live)
		assert.Len(t, chunks, 1)
	})
}

// Lines written between the probe and catching up lie past the edge, so catching up
// takes none of them and the follow saves each (G37, case 14).
func TestLinesWrittenWhileCatchingUpAreLive(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := newWeb1(web1Text(0), web1Text(1), web1Text(2), web1Text(3))

		_, caught, live, chunks := edgeRun(t, b, b.Get, func() { b.Add(web1Text(4), web1Text(5)) }, nil)

		assert.Equal(t, []string{"line 0", "line 1", "line 2", "line 3"}, caught)
		assert.Equal(t, []string{"line 4", "line 5"}, live)
		assert.Len(t, chunks, 1)
	})
}

// The newest line is a split message's last part, which tailLines=1 stamps with that
// part's time. The edge is the message whole, at its first part's time: catching up
// takes it, and the follow does not (G37, G51).
func TestTheEdgeOfASplitMessageIsTheMessage(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := newWeb1(stamped(0, "a"), stamped(900*time.Millisecond, "long"))

		e, caught, live, _ := edgeRun(t, b, tailingWith(b.Get, stamped(1100*time.Millisecond, "ong")), nil, func() { b.Add(stamped(2*time.Second, "b")) })

		assert.Equal(t, Edge{At: placeAt(900*time.Millisecond, 0), Message: "long"}, e)
		assert.Equal(t, []string{"a", "long"}, caught)
		assert.Equal(t, []string{"b"}, live)
	})
}

// The probe's second GET returns no line, so the edge is the newest time alone: a
// rotation between the two GETs took the newest line, or the newest message's parts
// were stamped over a second apart. Catching up takes every line before the moment,
// and the live part every line from it on: a line stamped with that time after the
// probe is live, once. The follow cannot join a moment, so its first chunk links to
// nothing, the hole its first live line carries (G21, G37).
func TestAnEdgeWithNoLineIsAMoment(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		log    []string
		newest string
		after  string
		moment time.Duration
		caught []string
		live   []string
	}{
		"a rotation between the probes": {
			[]string{stamped(3*time.Second, "c")}, stamped(2*time.Second, "b"), stamped(4*time.Second, "d"),
			2 * time.Second, []string{}, []string{"c", "d"},
		},
		"a message split over a second": {
			[]string{stamped(0, "a"), stamped(1500*time.Millisecond, "long")}, stamped(3100*time.Millisecond, "ong"), stamped(3100*time.Millisecond, "at the edge"),
			3100 * time.Millisecond, []string{"a", "long"}, []string{"at the edge"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				b := newWeb1(tc.log...)

				e, caught, live, chunks := edgeRun(t, b, tailingWith(b.Get, tc.newest), func() { b.Add(tc.after) }, nil)

				assert.Equal(t, Edge{At: placeAt(tc.moment, 0).Prev(), Moment: true}, e)
				assert.Equal(t, tc.caught, caught)
				assert.Equal(t, tc.live, live)
				assert.Nil(t, chunks[len(chunks)-1].Prev)
			})
		})
	}
}

// A rotation after the edge is fixed and before the follow opens: a follow that still
// reads the edge joins it; one that does not cannot know what the rotation took, so it
// links to nothing, a hole, and nothing is saved twice (G21, G37).
func TestARotationBeforeTheFollowOpens(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		kept   []string
		joined bool
	}{
		{"keeps the edge", []string{web1Text(2)}, true},
		{"drops the edge", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				b := newWeb1(web1Text(0), web1Text(1), web1Text(2))

				_, caught, live, chunks := edgeRun(t, b, b.Get, nil, func() {
					b.Clear()
					b.Add(tc.kept...)
					b.Add(web1Text(3), web1Text(4))
				})

				assert.Equal(t, []string{"line 0", "line 1", "line 2"}, caught)
				assert.Equal(t, []string{"line 3", "line 4"}, live)
				if tc.joined {
					assert.Len(t, chunks, 1)
				} else {
					require.Len(t, chunks, 2)
					assert.Nil(t, chunks[1].Prev)
				}
			})
		})
	}
}

// A log with no finished line has no edge: nothing is caught up, and the follow starts
// at the log's beginning, so every line is live (G37, case 15).
func TestALogWithNoFinishedLineHasNoEdge(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		part string
		then []string
		want []string
	}{
		"an empty log":                {"", []string{stamped(0, "a"), stamped(0, "b")}, []string{"a", "b"}},
		"an unfinished message alone": {stamped(0, "xxx"), []string{stamped(0, "yyy")}, []string{"xxxyyy"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				b := newWeb1()
				if tc.part != "" {
					b.AddPart(tc.part)
				}
				file, row := testFile(t, noJanitor)
				reg, _ := followRegistry(t, file, b, servesWeb1, noGrace)
				h := handleOn(t, reg, row, b)

				_, ok := probeOn(t, h, b.Get)
				require.False(t, ok)
				followOn(t, h, nil)
				b.Add(tc.then...)
				tick()

				_, lines := saved(t, reg, row)
				_, live := messagesIn(lines, Edge{At: logstore.Oldest})
				assert.Equal(t, tc.want, live)
				assert.Empty(t, b.Requests()[len(b.Requests())-1].Get("sinceTime"))
			})
		})
	}
}

// A second tail opening while a follow of the instance runs finds its edge inside what
// the follow has read. Both read the edge's moment from its top, so they give each of
// its lines one position, and a line the follow saves after the probe is past the edge
// (G37, G38).
func TestASecondTailsEdgeAgreesWithARunningFollow(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := newWeb1(web1Text(0))
		file, row := testFile(t, noJanitor)
		reg, _ := followRegistry(t, file, b, servesWeb1, noGrace)
		followOn(t, handleOn(t, reg, row, b), nil)
		b.Add(stamped(2*time.Second, "x"), stamped(2*time.Second, "x"))
		tick()

		e, ok := probeOn(t, handleOn(t, reg, row, b), b.Get)
		require.True(t, ok)
		b.Add(stamped(2*time.Second, "x"))
		tick()

		_, lines := saved(t, reg, row)
		require.Len(t, lines, 4)
		assert.Equal(t, Edge{At: lines[2].Pos, Message: "x"}, e)
		assert.Equal(t, placeAt(2*time.Second, 2), lines[3].Pos)
	})
}

// A probe that fails is tried again whole under the caller's tries, so a passing
// failure costs no edge. Spent, the failure is the probe's: none reads as an empty log
// or an older edge (G26, G40, case 33).
func TestAFailedProbeIsTriedThenFails(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		fails int32
		ok    bool
	}{
		{"once", 1, true},
		{"on every try", 3, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				b := newWeb1(web1Text(0), web1Text(1))
				reg, row := testRegistry(t, noJanitor, servesWeb1)
				h, err := reg.Handle(row, web1, Caller{Backend: kubelet.New(b.Get), Tries: PageTries})
				require.NoError(t, err)
				defer h.Release()
				var n atomic.Int32
				get := func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
					if q.Has("sinceTime") && n.Add(1) <= tc.fails {
						return nil, &kubelet.StatusError{Code: http.StatusServiceUnavailable}
					}
					return b.Get(ctx, path, q)
				}

				e, ok, err := h.ProbeEdge(t.Context(), get)

				assert.Equal(t, tc.ok, ok)
				if tc.ok {
					require.NoError(t, err)
					assert.Equal(t, Edge{At: posAt(1), Message: "line 1"}, e)
					return
				}
				assert.Equal(t, kubelet.FailTransient, kubelet.FailureKind(err))
			})
		})
	}
}

// A probe whose context ends while it waits to try a failure again ends with the
// context, and tries no more (G26).
func TestAProbeWhoseContextEndsWhileWaitingToTryAgainFails(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := newWeb1(web1Text(0))
		reg, row := testRegistry(t, noJanitor, servesWeb1)
		h, err := reg.Handle(row, web1, Caller{Backend: kubelet.New(b.Get), Tries: PageTries})
		require.NoError(t, err)
		defer h.Release()
		var n atomic.Int32
		get := func(context.Context, string, url.Values) (io.ReadCloser, error) {
			n.Add(1)
			return nil, &kubelet.StatusError{Code: http.StatusServiceUnavailable}
		}
		// It ends before the first wait does.
		ctx, cancel := context.WithTimeout(t.Context(), PageTries.Waits[0]/2)
		defer cancel()

		_, ok, err := h.ProbeEdge(ctx, get)

		assert.False(t, ok)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, int32(1), n.Load())
	})
}

// A probe the cluster refuses is not tried again: its failure says how the instance
// ends (G27).
func TestARefusedProbeIsNotTriedAgain(t *testing.T) {
	t.Parallel()
	b := newWeb1(web1Text(0))
	reg, row := testRegistry(t, noJanitor, servesWeb1)
	h, err := reg.Handle(row, web1, Caller{Backend: kubelet.New(b.Get), Tries: PageTries})
	require.NoError(t, err)
	defer h.Release()
	var n atomic.Int32
	get := func(context.Context, string, url.Values) (io.ReadCloser, error) {
		n.Add(1)
		return nil, &kubelet.StatusError{Code: http.StatusForbidden}
	}

	_, ok, err := h.ProbeEdge(t.Context(), get)

	assert.False(t, ok)
	assert.Equal(t, kubelet.FailDenied, kubelet.FailureKind(err))
	assert.Equal(t, int32(1), n.Load())
}

// A probe that a status under 500 fails is stale where the status does not answer for
// the instance: its container waits to start again.
func TestAProbeOfAWaitingContainerIsStale(t *testing.T) {
	t.Parallel()
	b := newWeb1(web1Text(0))
	reg, row := testRegistry(t, noJanitor, func(context.Context, Instance) (kubelet.Log, bool, error) {
		log := web1Log
		log.Waiting = true
		return log, true, nil
	})
	h, err := reg.Handle(row, web1, Caller{Backend: kubelet.New(b.Get), Tries: PageTries})
	require.NoError(t, err)
	defer h.Release()
	get := func(context.Context, string, url.Values) (io.ReadCloser, error) {
		return nil, &kubelet.StatusError{Code: http.StatusBadRequest}
	}

	_, ok, err := h.ProbeEdge(t.Context(), get)

	assert.False(t, ok)
	require.ErrorIs(t, err, ErrStale)
	assert.Equal(t, kubelet.FailEnded, kubelet.FailureKind(err))
}

// A probe of a previous log the node removed fails as stream-skipped, by the request
// that failed: the same answer on the current log is a failed read (G22).
func TestAProbeOfAPreviousLogTheNodeRemovedFailsAsSkipped(t *testing.T) {
	t.Parallel()
	for name, previous := range map[string]bool{"the previous log": true, "the current log": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newWeb1(web1Text(0))
			locate := func(context.Context, Instance) (kubelet.Log, bool, error) {
				log := web1Log
				log.Previous = previous
				return log, true, nil
			}
			reg, row := testRegistry(t, noJanitor, locate)
			h := handleOn(t, reg, row, b)
			get := func(context.Context, string, url.Values) (io.ReadCloser, error) {
				return nil, &kubelet.StatusError{Code: http.StatusBadRequest}
			}

			_, ok, err := h.ProbeEdge(t.Context(), get)

			assert.False(t, ok)
			assert.Equal(t, kubelet.FailEnded, kubelet.FailureKind(err))
			rf, _ := refusal.As(err)
			assert.Equal(t, previous, rf.Code == refusal.CodeStreamSkipped)
		})
	}
}

// A 403 on a probe's GET a restart moved the instance under is the next instance's:
// the probe asks again as the mirror shows, and finds the instance's edge. An
// exclusion names one instance (G28).
func TestAProbeDeniedAsItsInstanceMovesProbesAgain(t *testing.T) {
	t.Parallel()
	b := newWeb1(web1Text(0))
	b.Restart(web1Text(5))
	var located atomic.Int32
	reg, row := testRegistry(t, noJanitor, func(context.Context, Instance) (kubelet.Log, bool, error) {
		log := web1Log
		log.Previous = located.Add(1) > 1
		return log, true, nil
	})
	h := handleOn(t, reg, row, b)
	var denied atomic.Int32
	get := func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
		if q.Get("previous") != "true" {
			denied.Add(1)
			return nil, &kubelet.StatusError{Code: http.StatusForbidden, Message: "forbidden"}
		}
		return b.Get(ctx, path, q)
	}

	e, ok := probeOn(t, h, get)

	require.True(t, ok)
	assert.Equal(t, at(0).UnixNano(), e.At.TS)
	assert.EqualValues(t, 1, denied.Load())
}

// A probe locates its instance as a read does: one no request serves sends no GET and
// fails the probe as moved.
func TestAProbeOfAnUnservedInstanceFails(t *testing.T) {
	t.Parallel()
	b := newWeb1(web1Text(0))
	unserved := func(context.Context, Instance) (kubelet.Log, bool, error) { return kubelet.Log{}, false, nil }
	reg, row := testRegistry(t, noJanitor, unserved)
	h := handleOn(t, reg, row, b)

	_, ok, err := h.ProbeEdge(t.Context(), b.Get)

	assert.False(t, ok)
	require.ErrorIs(t, err, ErrMoved)
	assert.Empty(t, b.Requests())
}

// A restart during a probe's GETs makes the same request serve another instance. The
// probe locates its instance again after them, and probes it again where it moved.
func TestAProbeWhoseInstanceMovedIsMadeAgain(t *testing.T) {
	t.Parallel()
	b := newWeb1(web1Text(0))
	var moved atomic.Bool
	locate := func(ctx context.Context, inst Instance) (kubelet.Log, bool, error) {
		log, ok, err := servesWeb1(ctx, inst)
		log.Previous = moved.Load()
		return log, ok, err
	}
	reg, row := testRegistry(t, noJanitor, locate)
	h := handleOn(t, reg, row, b)
	var asked []string
	get := func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
		moved.Store(true)
		asked = append(asked, q.Get("previous"))
		q.Del("previous")
		return b.Get(ctx, path, q)
	}

	e, ok := probeOn(t, h, get)

	require.True(t, ok)
	assert.Equal(t, placeAt(0, 0), e.At)
	// Every GET of the first probe asks for the current log, and every GET of the
	// second for the previous one.
	require.Len(t, asked, 4)
	assert.Equal(t, []string{"", "", "true", "true"}, asked)
}

// A probe whose instance cannot be located after its GETs fails: its edge may be
// another instance's.
func TestAProbeThatCannotLocateItsInstanceAgainFails(t *testing.T) {
	t.Parallel()
	b := newWeb1(web1Text(0))
	var probed atomic.Bool
	errMirror := errors.New("no mirror")
	locate := func(ctx context.Context, inst Instance) (kubelet.Log, bool, error) {
		if probed.Load() {
			return kubelet.Log{}, false, errMirror
		}
		return servesWeb1(ctx, inst)
	}
	reg, row := testRegistry(t, noJanitor, locate)
	h := handleOn(t, reg, row, b)
	get := func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
		probed.Store(true)
		return b.Get(ctx, path, q)
	}

	_, ok, err := h.ProbeEdge(t.Context(), get)

	assert.False(t, ok)
	require.ErrorIs(t, err, errMirror)
}

// The registry's end cuts a probe in its GET, as it cuts a demand's read, and the
// probe answers the registry's cause: it does not read on under a closed file.
func TestAProbeCutByTheRegistrysEndGetsItsCause(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	file, row := testFile(t, noJanitor)
	reg := NewRegistry(file, servesWeb1, nil, DefaultTiming)
	t.Cleanup(func() { _ = reg.Close() })
	h, err := reg.Handle(row, web1, Caller{})
	require.NoError(t, err)
	t.Cleanup(h.Release)
	asked := make(chan struct{})
	get := func(ctx context.Context, _ string, _ url.Values) (io.ReadCloser, error) {
		close(asked)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	probed := make(chan error, 1)
	go func() {
		_, _, err := h.ProbeEdge(t.Context(), get)
		probed <- err
	}()
	testutil.Wait(t, asked, "the probe's GET")

	require.NoError(t, reg.CloseWith(boom))

	assert.Equal(t, boom, testutil.Recv(t, probed, "the probe"))
}
