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

package logstest

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/kubelet"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
)

// newBackend is a backend over lines whose refusals read as "<code> <message>".
func newBackend(lines ...string) *Backend {
	b := NewBackend(lines...)
	b.Refused = func(d Denial) error { return fmt.Errorf("%d %s", d.Code, d.Message) }
	return b
}

// readBackend is the body b answers for q, and the error reading it ended on.
func readBackend(t *testing.T, b *Backend, q map[string][]string) (string, error) {
	t.Helper()
	r, err := b.Get(t.Context(), webPath, q)
	require.NoError(t, err)
	defer r.Close()
	data, err := io.ReadAll(r)
	return string(data), err
}

// With no script a backend answers with its log, cut by the request's parameters,
// and records every request.
func TestABackendAnswersWithItsLog(t *testing.T) {
	t.Parallel()
	lines := LineEvery(4)
	b := newBackend(lines...)

	text, err := readBackend(t, b, query())
	require.NoError(t, err)
	assert.Equal(t, body(lines...), text)
	text, err = readBackend(t, b, query("tailLines=1"))
	require.NoError(t, err)
	assert.Equal(t, body(lines[3]), text)
	_, err = b.Get(t.Context(), webPath, query("previous=true"))
	require.EqualError(t, err, `400 previous terminated container "app" in pod "web-1" not found`, "no restart left a previous log")

	assert.Equal(t, []map[string][]string{query(), query("tailLines=1"), query("previous=true")}, toMaps(b.Requests()))
}

// A script answers the requests in order, one answer each: a status, a body cut
// after its lines, or a late failure after the lines. Past the script, the log.
func TestAScriptAnswersTheNextRequests(t *testing.T) {
	t.Parallel()
	lines := LineEvery(3)
	b := newBackend(lines...)
	b.Script(
		Answer{Deny: &Denial{Code: http.StatusServiceUnavailable, Message: "busy"}},
		Answer{Cut: true, After: 2},
	)
	b.Script(Answer{Deny: &Denial{Late: true, Message: "failed to read log file"}})

	_, err := b.Get(t.Context(), webPath, query())
	require.EqualError(t, err, "503 busy")
	text, err := readBackend(t, b, query())
	require.ErrorIs(t, err, ErrBroken)
	assert.Equal(t, body(lines[:2]...), text)
	text, err = readBackend(t, b, query())
	require.NoError(t, err)
	assert.Equal(t, body(lines...)+"failed to read log file", text)
	text, err = readBackend(t, b, query())
	require.NoError(t, err)
	assert.Equal(t, body(lines...), text)
	assert.Len(t, b.Requests(), 4, "a scripted request is recorded like any other")
}

// A denial reaches the kubelet's read as the error Refused builds, so the read
// classes it as it would the API server's.
func TestADenialIsTheErrorRefusedBuilds(t *testing.T) {
	t.Parallel()
	b := NewBackend(LineEvery(3)...)
	b.Refused = func(d Denial) error { return &kubelet.StatusError{Code: d.Code, Message: d.Message} }
	b.Script(Answer{Deny: &Denial{Code: http.StatusServiceUnavailable, Message: "busy"}})
	web := kubelet.Log{Key: logline.StreamKey{Namespace: "prod", PodName: "web-1", ContainerName: "app"}, Instance: "containerd://web-1"}

	_, end := readThrough(t, b.Get, web, false, kubelet.Options{})

	se, ok := errors.AsType[*kubelet.StatusError](end.Err)
	require.True(t, ok, "%v", end.Err)
	assert.Equal(t, http.StatusServiceUnavailable, se.Code)
}

// With no Refused, each fake answers a refusal with the Denial itself.
func TestARefusalIsTheDenialWithNoRefused(t *testing.T) {
	t.Parallel()
	want := Denial{Code: http.StatusBadRequest, Message: `previous terminated container "app" in pod "web-1" not found`}
	_, err := NewBackend(LineEvery(1)...).Get(t.Context(), webPath, query("previous=true"))
	assert.Equal(t, want, err, "the backend")
	s := New()
	s.Add(webKey, LineEvery(1)...)
	_, err = s.Get(t.Context(), webPath, query("previous=true"))
	assert.Equal(t, want, err, "the server")
	assert.EqualError(t, err, `400 previous terminated container "app" in pod "web-1" not found`)
}

// A previous log asked for by a path that names no pod is refused, not a panic.
func TestAPreviousLogOfNoPodIsRefused(t *testing.T) {
	t.Parallel()
	want := Denial{Code: http.StatusBadRequest, Message: `previous terminated container "" in pod "" not found`}
	_, err := NewBackend().Get(t.Context(), "", query("previous=true"))
	assert.Equal(t, want, err, "the backend")
	_, err = New().Get(t.Context(), "", query("previous=true"))
	assert.Equal(t, want, err, "the server")
}

// A cut follow waits for the lines its first answer lacks, sends them, then
// breaks.
func TestACutFollowBreaksAfterItsLines(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		lines := LineEvery(4)
		b := newBackend(lines[0])
		b.Script(Answer{Cut: true, After: 3})
		r, err := b.Get(t.Context(), webPath, query("follow=true"))
		require.NoError(t, err)
		defer r.Close()
		br := bufio.NewReader(r)
		assert.Equal(t, lines[0], readLine(t, br))

		read := make(chan string)
		go func() { read <- readLine(t, br) }()
		synctest.Wait()
		b.Add(lines[1])
		assert.Equal(t, lines[1], <-read)
		b.Add(lines[2:]...)
		assert.Equal(t, lines[2], readLine(t, br), "the lines are counted across the follow")
		_, err = br.ReadByte()
		assert.ErrorIs(t, err, ErrBroken)
	})
}

// A body that reaches limitBytes ends clean, whether a scripted cut falls at the
// same line or after it, and whether its lines were there at the request or came
// later.
func TestTheLimitEndsACutBodyClean(t *testing.T) {
	t.Parallel()
	line := LineEvery(1)[0]
	for _, tc := range []struct {
		name  string
		limit int
		want  string
		err   error
	}{
		{"the limit inside the line", 3, line[:3], nil},
		{"the limit at the cut", len(body(line)), body(line), nil},
		{"the limit past the cut", len(body(line)) + 1, body(line), ErrBroken},
	} {
		for _, when := range []string{"at the request", "later"} {
			t.Run(tc.name+", the line there "+when, func(t *testing.T) {
				t.Parallel()
				b := newBackend()
				b.Script(Answer{Cut: true, After: 1})
				if when == "at the request" {
					b.Add(line)
				}
				r, err := b.Get(t.Context(), webPath, query("follow=true", fmt.Sprint("limitBytes=", tc.limit)))
				require.NoError(t, err)
				defer r.Close()
				if when == "later" {
					b.Add(line)
				}
				data, err := io.ReadAll(r)
				assert.Equal(t, tc.want, string(data))
				assert.ErrorIs(t, err, tc.err)
			})
		}
	}
}

// A read that follows nothing, cut by its script, breaks unless limitBytes ends
// it first.
func TestACutReadBreaksUnlessItsLimitEndsIt(t *testing.T) {
	t.Parallel()
	lines := LineEvery(2)
	b := newBackend(lines...)
	b.Script(Answer{Cut: true, After: 1}, Answer{Cut: true, After: 1})

	text, err := readBackend(t, b, query())
	require.ErrorIs(t, err, ErrBroken)
	assert.Equal(t, body(lines[0]), text)
	text, err = readBackend(t, b, query("limitBytes=3"))
	require.NoError(t, err)
	assert.Equal(t, lines[0][:3], text)

	b.Script(Answer{Deny: &Denial{Late: true, Message: "failed"}})
	text, err = readBackend(t, b, query("limitBytes=3"))
	require.NoError(t, err)
	assert.Equal(t, lines[0][:3]+"failed", text, "a late failure comes past the limit")
}

// A read into no space returns at once, on a follow with nothing to send too.
func TestAReadIntoNoSpaceDoesNotWait(t *testing.T) {
	t.Parallel()
	b := newBackend()
	r, err := b.Get(t.Context(), webPath, query("follow=true"))
	require.NoError(t, err)
	defer r.Close()

	n, err := r.Read(nil)
	require.NoError(t, err)
	assert.Zero(t, n)
}

// Closing a follow's body ends it: a read waiting on it returns, and no line
// added after is read.
func TestAClosedFollowReadsNothingMore(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := newBackend()
		r, err := b.Get(t.Context(), webPath, query("follow=true"))
		require.NoError(t, err)

		read := make(chan error)
		go func() {
			_, err := io.ReadAll(r)
			read <- err
		}()
		synctest.Wait()
		require.NoError(t, r.Close())
		require.NoError(t, r.Close())
		assert.ErrorIs(t, <-read, http.ErrBodyReadAfterClose)

		b.Add(LineEvery(1)...)
		b.End()
		data, err := io.ReadAll(r)
		assert.ErrorIs(t, err, http.ErrBodyReadAfterClose)
		assert.Empty(t, data)
	})
}

// A closed body gives up what it had yet to hand over, whether it follows or
// not.
func TestAClosedBodyKeepsNothingBack(t *testing.T) {
	t.Parallel()
	for _, q := range []url.Values{query(), query("follow=true")} {
		b := newBackend(LineEvery(2)...)
		r, err := b.Get(t.Context(), webPath, q)
		require.NoError(t, err)
		_, err = r.Read(make([]byte, 1))
		require.NoError(t, err)

		require.NoError(t, r.Close())
		data, err := io.ReadAll(r)
		assert.ErrorIs(t, err, http.ErrBodyReadAfterClose)
		assert.Empty(t, data)
	}
}

// A request is recorded as it was sent, and a follow keeps the parameters it was
// opened with: a caller that reuses its query changes neither.
func TestABackendKeepsACopyOfEachQuery(t *testing.T) {
	t.Parallel()
	b := newBackend()
	q := query("follow=true")
	r, err := b.Get(t.Context(), webPath, q)
	require.NoError(t, err)
	defer r.Close()

	q.Set("sinceTime", at(2*time.Second).Format(time.RFC3339))
	q["follow"][0] = "false"
	b.Add(LineEvery(1)...)
	b.End()
	data, err := io.ReadAll(r)
	require.NoError(t, err)
	assert.Equal(t, body(LineEvery(1)...), string(data))
	assert.Equal(t, query("follow=true"), b.Requests()[0])
}

// Rotate drops lines in the order they were written, and may leave a file that
// opens inside a message, as Server's does. The previous log is the instance
// before the current one, however many restarts there were.
func TestABackendRotatesAndRestartsAsTheServerDoes(t *testing.T) {
	t.Parallel()
	lines := []string{Stamped(0, "a"), Stamped(5*time.Second, "b"), Stamped(time.Second, "c")}
	b := newBackend(lines...)
	b.Rotate(2 * time.Second)
	text, err := readBackend(t, b, query())
	require.NoError(t, err)
	assert.Equal(t, body(lines[1:]...), text)

	b.Restart(Split(Stamped(time.Second, "ab"), Stamped(3*time.Second, "cd")))
	b.Rotate(2 * time.Second)
	text, err = readBackend(t, b, query())
	require.NoError(t, err)
	assert.Equal(t, body(Stamped(3*time.Second, "cd")), text)

	b.Restart()
	text, err = readBackend(t, b, query("previous=true"))
	require.NoError(t, err)
	assert.Equal(t, body(Stamped(3*time.Second, "cd")), text)

	b.ClearPrevious()
	text, err = readBackend(t, b, query("previous=true"))
	require.NoError(t, err)
	assert.Empty(t, text)
	NewBackend().ClearPrevious()
}

// A waiting container's log answers a request for the previous log too, and its
// follows end.
func TestAWaitingBackendServesItsLogAsThePreviousToo(t *testing.T) {
	t.Parallel()
	lines := []string{Stamped(0, "a"), Stamped(time.Second, "b")}
	b := newBackend(lines...)

	b.Wait()

	for _, q := range []string{"previous=true", "follow=true"} {
		text, err := readBackend(t, b, query(q))
		require.NoError(t, err)
		assert.Equal(t, body(lines...), text, q)
	}
}

// A held answer waits for its gate, then answers with the log as it is then; a
// request whose context ends first fails with it.
func TestAHeldAnswerWaitsForItsGate(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := newBackend(LineEvery(1)...)
		gate := make(chan struct{})
		b.Script(Answer{Hold: gate})

		answered := make(chan string)
		go func() {
			text, err := readBackend(t, b, query())
			assert.NoError(t, err)
			answered <- text
		}()
		synctest.Wait()
		select {
		case <-answered:
			t.Fatal("answered before the gate closed")
		default:
		}
		b.Add(Stamped(time.Second, "late"))
		close(gate)
		assert.Equal(t, body(append(LineEvery(1), Stamped(time.Second, "late"))...), <-answered)

		b.Script(Answer{Hold: make(chan struct{})})
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		_, err := b.Get(ctx, webPath, query())
		assert.ErrorIs(t, err, context.DeadlineExceeded)
	})
}

// A follow answers the log, then each line added after its request, until End.
func TestAFollowGoesOnUntilEnd(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		lines := LineEvery(3)
		b := newBackend(lines[0])
		r, err := b.Get(t.Context(), webPath, query("follow=true"))
		require.NoError(t, err)
		defer r.Close()
		br := bufio.NewReader(r)
		assert.Equal(t, lines[0], readLine(t, br))

		read := make(chan string)
		go func() { read <- readLine(t, br) }()
		synctest.Wait()
		b.Add(lines[1:]...)
		assert.Equal(t, lines[1], <-read, "a waiting follow wakes for the line")
		assert.Equal(t, lines[2], readLine(t, br))
		b.End()
		_, err = br.ReadByte()
		assert.ErrorIs(t, err, io.EOF)

		text, err := readBackend(t, b, query("follow=true"))
		require.NoError(t, err)
		assert.Equal(t, body(lines...), text, "a follow opened after End ends at once")
	})
}

// A follow runs straight through a rotation, the lines it dropped before the
// follow sent them included, while a later read starts at the new file.
func TestABackendsFollowRunsThroughARotation(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		lines := LineEvery(4)
		b := newBackend(lines[0])
		r, err := b.Get(t.Context(), webPath, query("follow=true"))
		require.NoError(t, err)
		defer r.Close()
		br := bufio.NewReader(r)
		assert.Equal(t, lines[0], readLine(t, br))

		b.Add(lines[1:3]...)
		b.Rotate(2 * time.Second)
		b.Add(lines[3])
		b.End()
		for _, want := range lines[1:] {
			assert.Equal(t, want, readLine(t, br))
		}
		text, err := readBackend(t, b, query())
		require.NoError(t, err)
		assert.Equal(t, body(lines[2:]...), text)
	})
}

// A restart ends the follows of the instance before, which a request for the
// previous log then reads.
func TestARestartEndsTheFollowsOfTheInstanceBefore(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		lines := LineEvery(3)
		b := newBackend(lines[0])
		r, err := b.Get(t.Context(), webPath, query("follow=true"))
		require.NoError(t, err)
		defer r.Close()

		b.Restart(lines[1:]...)
		data, err := io.ReadAll(r)
		require.NoError(t, err)
		assert.Equal(t, body(lines[0]), string(data))
		text, err := readBackend(t, b, query("previous=true"))
		require.NoError(t, err)
		assert.Equal(t, body(lines[0]), text)
		text, err = readBackend(t, b, query())
		require.NoError(t, err)
		assert.Equal(t, body(lines[1:]...), text)
	})
}

// A follow waiting for a line wakes when its instance ends, by End or by a
// restart.
func TestAWaitingFollowWakesWhenItsInstanceEnds(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(*Backend){
		"End":     func(b *Backend) { b.End() },
		"Restart": func(b *Backend) { b.Restart() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				b := newBackend()
				read := make(chan string)
				go func() {
					text, err := readBackend(t, b, query("follow=true"))
					assert.NoError(t, err)
					read <- text
				}()
				synctest.Wait()

				end(b)
				assert.Empty(t, <-read)
			})
		})
	}
}

// The instance after an ended one runs: its follow waits for the next line.
func TestTheInstanceAfterAnEndedOneRuns(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		lines := LineEvery(3)
		b := newBackend(lines[0])
		b.End()
		b.Restart(lines[1])
		r, err := b.Get(t.Context(), webPath, query("follow=true"))
		require.NoError(t, err)
		defer r.Close()
		br := bufio.NewReader(r)
		assert.Equal(t, lines[1], readLine(t, br))

		read := make(chan string)
		go func() { read <- readLine(t, br) }()
		synctest.Wait()
		select {
		case <-read:
			t.Fatal("the follow ended with the instance before")
		default:
		}
		b.Add(lines[2])
		assert.Equal(t, lines[2], <-read)
	})
}

// A follow whose context ends fails with it.
func TestAFollowEndsWithItsContext(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := newBackend()
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		r, err := b.Get(ctx, webPath, query("follow=true"))
		require.NoError(t, err)
		defer r.Close()
		_, err = io.ReadAll(r)
		assert.ErrorIs(t, err, context.DeadlineExceeded)
	})
}

// A follow whose context has ended sends no line added since, and fails with it
// even once the log has ended.
func TestAnEndedFollowSendsNothingMore(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		lines := LineEvery(2)
		b := newBackend(lines[0])
		ctx, cancel := context.WithCancel(t.Context())
		r, err := b.Get(ctx, webPath, query("follow=true"))
		require.NoError(t, err)
		defer r.Close()
		br := bufio.NewReader(r)
		assert.Equal(t, lines[0], readLine(t, br))

		cancel()
		b.Add(lines[1])
		b.End()
		_, err = br.ReadByte()
		assert.ErrorIs(t, err, context.Canceled)
	})
}

// A follow that has ended stays ended, whatever the log is written with after,
// and whether or not its context ends.
func TestAFollowStaysEnded(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		lines := LineEvery(2)
		b := newBackend(lines[0])
		ctx, cancel := context.WithCancel(t.Context())
		r, err := b.Get(ctx, webPath, query("follow=true"))
		require.NoError(t, err)
		defer r.Close()

		b.End()
		data, err := io.ReadAll(r)
		require.NoError(t, err)
		assert.Equal(t, body(lines[0]), string(data))
		b.Add(lines[1])
		cancel()
		data, err = io.ReadAll(r)
		require.NoError(t, err)
		assert.Empty(t, data)
	})
}

// A backend keeps a copy of the lines it is given, so a later Add leaves the
// caller's alone.
func TestABackendCopiesItsLines(t *testing.T) {
	t.Parallel()
	lines := LineEvery(2)

	b := newBackend(lines[:1]...)
	b.Add(Stamped(3*time.Second, "3"))
	b.Restart(lines[:1]...)
	b.Add(Stamped(4*time.Second, "4"))

	assert.Equal(t, LineEvery(2), lines)
}

// A follow's sinceTime cuts the lines added after its request too, as Server's.
func TestABackendsFollowKeepsItsSinceTime(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := newBackend()
		b.Add(Stamped(0, "old"), Split(Stamped(time.Second, "ab"), Stamped(2*time.Second, "cd")))
		r, err := b.Get(t.Context(), webPath, query("follow=true", "sinceTime="+at(2*time.Second).Format(time.RFC3339)))
		require.NoError(t, err)
		defer r.Close()
		br := bufio.NewReader(r)
		assert.Equal(t, "cd", readLine(t, br))

		b.Add(Stamped(time.Second, "older"), Split(Stamped(1500*time.Millisecond, "ef"), Stamped(3*time.Second, "gh")), Stamped(4*time.Second, "new"))
		b.End()
		data, err := io.ReadAll(br)
		require.NoError(t, err)
		assert.Equal(t, body("gh", Stamped(4*time.Second, "new")), string(data))
	})
}

// appLog is what a test does to one container's log, in either fake.
type appLog interface {
	Add(lines ...string)
	AddPart(line string)
	Rotate(d time.Duration)
	Restart(lines ...string)
	End()
}

// serverLog is the app container's log in a Server.
type serverLog struct{ s *Server }

func (l serverLog) Add(lines ...string)     { l.s.Add(webKey, lines...) }
func (l serverLog) AddPart(line string)     { l.s.AddPart(webKey, line) }
func (l serverLog) Rotate(d time.Duration)  { l.s.Rotate(webKey, d) }
func (l serverLog) Restart(lines ...string) { l.s.Restart(webKey, lines...) }
func (l serverLog) End()                    { l.s.End(webKey) }

// A follow of the backend and one of Server over HTTP send the same body through
// the same changes to the log. Each change is made before the follow reads past
// its first answer, so every line added is one the follow has yet to send.
func TestTheBackendFollowsAsTheServerDoes(t *testing.T) {
	t.Parallel()
	lines := LineEvery(5)
	since := "sinceTime=" + at(2*time.Second).Format(time.RFC3339)

	for _, tc := range []struct {
		name string
		// before changes the log before the follow opens, and after once it has.
		// after ends the follow.
		before func(appLog)
		query  url.Values
		after  func(appLog)
		want   string
	}{
		{
			name:   "a message finished after its parts were sent",
			before: func(l appLog) { l.AddPart(Stamped(time.Second, "ab")) },
			query:  query("follow=true"),
			after:  func(l appLog) { l.Add(Stamped(2*time.Second, "cd")); l.End() },
			want:   body(Stamped(time.Second, "abcd")),
		},
		{
			name:   "opened past an unfinished part, it stamps the next part",
			before: func(l appLog) { l.AddPart(Stamped(time.Second, "ab")) },
			query:  query("follow=true", "tailLines=0"),
			after:  func(l appLog) { l.Add(Stamped(2*time.Second, "cd")); l.End() },
			want:   body(Stamped(2*time.Second, "cd")),
		},
		{
			name:   "opened after a rotation dropped an unfinished part, it stamps the next part",
			before: func(l appLog) { l.AddPart(Stamped(time.Second, "ab")); l.Rotate(2 * time.Second) },
			query:  query("follow=true"),
			after:  func(l appLog) { l.Add(Stamped(3*time.Second, "cd")); l.End() },
			want:   body(Stamped(3*time.Second, "cd")),
		},
		{
			name:   "lines added, then the end",
			before: func(l appLog) { l.Add(lines[0]) },
			query:  query("follow=true"),
			after:  func(l appLog) { l.Add(lines[1:]...); l.End() },
			want:   body(lines...),
		},
		{
			name:   "through a rotation",
			before: func(l appLog) { l.Add(lines[0]) },
			query:  query("follow=true"),
			after:  func(l appLog) { l.Add(lines[1:3]...); l.Rotate(2 * time.Second); l.Add(lines[3]); l.End() },
			want:   body(lines[:4]...),
		},
		{
			name:   "a restart ends it with what its instance wrote",
			before: func(l appLog) { l.Add(lines[0]) },
			query:  query("follow=true"),
			after:  func(l appLog) { l.Add(lines[1]); l.Restart(lines[2:]...) },
			want:   body(lines[:2]...),
		},
		{
			name:   "two restarts end it with what its instance wrote",
			before: func(l appLog) { l.Add(lines[0]) },
			query:  query("follow=true"),
			after:  func(l appLog) { l.Add(lines[1]); l.Restart(lines[2:4]...); l.Restart(lines[4]) },
			want:   body(lines[:2]...),
		},
		{
			name:   "a restart under the previous log's follow",
			before: func(l appLog) { l.Add(lines[0]); l.Restart(lines[1:3]...) },
			query:  query("follow=true", "previous=true"),
			after:  func(l appLog) { l.Restart(lines[3:]...) },
			want:   body(lines[:1]...),
		},
		{
			name:   "the previous log ends at once",
			before: func(l appLog) { l.Add(lines[0]); l.Restart(lines[1:]...) },
			query:  query("follow=true", "previous=true"),
			after:  func(appLog) {},
			want:   body(lines[:1]...),
		},
		{
			name:   "a line added after the end is not its instance's",
			before: func(l appLog) { l.Add(lines[0]) },
			query:  query("follow=true"),
			after:  func(l appLog) { l.End(); l.Add(lines[1]) },
			want:   body(lines[:1]...),
		},
		{
			name:   "a restart after the end leaves the end where it was",
			before: func(l appLog) { l.Add(lines[0]) },
			query:  query("follow=true"),
			after:  func(l appLog) { l.End(); l.Add(lines[1]); l.Restart(lines[2]) },
			want:   body(lines[:1]...),
		},
		{
			name:   "a second end leaves the end where it was",
			before: func(l appLog) { l.Add(lines[0]) },
			query:  query("follow=true"),
			after:  func(l appLog) { l.End(); l.Add(lines[1]); l.End() },
			want:   body(lines[:1]...),
		},
		{
			name:   "opened after the end, it sends what the instance held then",
			before: func(l appLog) { l.Add(lines[0]); l.End(); l.Add(lines[1]) },
			query:  query("follow=true"),
			after:  func(appLog) {},
			want:   body(lines[:1]...),
		},
		{
			name:   "opened after the end and a rotation past it, it sends nothing",
			before: func(l appLog) { l.Add(lines[0]); l.End(); l.Add(lines[1]); l.Rotate(2 * time.Second) },
			query:  query("follow=true"),
			after:  func(appLog) {},
			want:   "",
		},
		{
			name:   "an empty previous log ends at once",
			before: func(l appLog) { l.Restart() },
			query:  query("follow=true", "previous=true"),
			after:  func(appLog) {},
			want:   "",
		},
		{
			name:   "a rotation inside a message it has yet to send",
			before: func(appLog) {},
			query:  query("follow=true"),
			after: func(l appLog) {
				l.Add(Split(Stamped(time.Second, "ab"), Stamped(3*time.Second, "cd")))
				l.Rotate(2 * time.Second)
				l.End()
			},
			want: body(Stamped(time.Second, "abcd")),
		},
		{
			name:   "tailLines counts at the opening alone",
			before: func(l appLog) { l.Add(lines[:2]...) },
			query:  query("follow=true", "tailLines=1"),
			after:  func(l appLog) { l.Add(lines[2:]...); l.End() },
			want:   body(lines[1:]...),
		},
		{
			name:   "a message whose last part sinceTime drops runs into the next",
			before: func(appLog) {},
			query:  query("follow=true", since),
			after: func(l appLog) {
				l.Add(Split(Stamped(3*time.Second, "ab"), Stamped(time.Second, "cd")), Stamped(4*time.Second, "z"))
				l.End()
			},
			want: Stamped(3*time.Second, "ab") + body(Stamped(4*time.Second, "z")),
		},
		{
			name:   "limitBytes of zero ends it with nothing",
			before: func(l appLog) { l.Add(lines[0]) },
			query:  query("follow=true", "limitBytes=0"),
			after:  func(l appLog) { l.Add(lines[1]) },
			want:   "",
		},
		{
			name:   "limitBytes that is no number ends it with nothing",
			before: func(l appLog) { l.Add(lines[0]) },
			query:  query("follow=true", "limitBytes=abc"),
			after:  func(l appLog) { l.Add(lines[1]) },
			want:   "",
		},
		{
			name:   "sinceTime cuts the lines added",
			before: func(appLog) {},
			query:  query("follow=true", since),
			after:  func(l appLog) { l.Add(lines...); l.End() },
			want:   body(lines[2:]...),
		},
		{
			name:   "limitBytes ends it mid-line",
			before: func(l appLog) { l.Add(lines[0]) },
			query:  query("follow=true", fmt.Sprint("limitBytes=", len(body(lines[:2]...))+3)),
			after:  func(l appLog) { l.Add(lines[1:]...) },
			want:   body(lines[:2]...) + lines[2][:3],
		},
		{
			name:   "limitBytes spent by the first answer",
			before: func(l appLog) { l.Add(lines...) },
			query:  query("follow=true", "limitBytes=3"),
			after:  func(appLog) {},
			want:   lines[0][:3],
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), testutil.Timeout)
			defer cancel()

			s := newServer()
			srv := httptest.NewServer(s)
			t.Cleanup(srv.Close)
			tc.before(serverLog{s})
			s.OnOpen = func(string) { tc.after(serverLog{s}) }
			server, err := io.ReadAll(openFollow(t, srv, tc.query))
			require.NoError(t, err)

			b := newBackend()
			tc.before(b)
			fromBackend, err := b.Get(ctx, webPath, tc.query)
			require.NoError(t, err)
			defer fromBackend.Close()
			tc.after(b)
			backend, err := io.ReadAll(fromBackend)
			require.NoError(t, err)

			assert.Equal(t, tc.want, string(server), "the server")
			assert.Equal(t, tc.want, string(backend), "the backend")
		})
	}
}

// The backend and Server give the kubelet's reads the same answers to the same
// requests, so a test over either reads one kubelet.
func TestTheBackendAnswersAsTheServerDoes(t *testing.T) {
	t.Parallel()
	web := kubelet.Log{Key: logline.StreamKey{Namespace: "prod", PodName: "web-1", ContainerName: "app"}, Instance: "containerd://web-1"}
	since := func(d time.Duration) logline.Bound {
		return logline.Bound{At: logline.MomentAt(at(d)), Inclusive: true}
	}
	split := Split(Stamped(5*time.Second, "ab"), Stamped(6500*time.Millisecond, "cd"), Stamped(7*time.Second, "ef"))
	withSplit := append(LineEvery(5), split, Stamped(8*time.Second, "z"))

	for _, tc := range []struct {
		name     string
		previous []string
		lines    []string
		rotate   time.Duration
		part     int
		backward bool
		o        kubelet.Options
	}{
		{name: "forward, the whole log", lines: LineEvery(20)},
		{name: "forward from a second", lines: LineEvery(20), o: kubelet.Options{Since: since(7 * time.Second)}},
		{name: "forward with an upper bound", lines: LineEvery(20), o: kubelet.Options{Since: since(3 * time.Second), Until: since(9 * time.Second)}},
		{name: "backward, the last lines", lines: LineEvery(40), backward: true, o: kubelet.Options{Batch: 10}},
		{name: "backward with an upper bound", lines: LineEvery(40), backward: true, o: kubelet.Options{Batch: 10, Until: since(20 * time.Second)}},
		{name: "the previous log", previous: LineEvery(6), lines: LineEvery(2)},
		{name: "after a rotation", lines: LineEvery(10), rotate: 4 * time.Second},
		{name: "forward from inside a split message", lines: withSplit, o: kubelet.Options{Since: since(6 * time.Second)}},
		{name: "backward over a split message", lines: withSplit, backward: true, o: kubelet.Options{Batch: 1}},
		{name: "backward over long lines", lines: WideLines(30, 12), part: 5, backward: true, o: kubelet.Options{Batch: 4}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := New()
			b := NewBackend()
			if tc.part > 0 {
				s.Part = tc.part
				b.SetPart(tc.part)
			}
			key := "prod/web-1/app"
			if tc.previous != nil {
				s.Add(key, tc.previous...)
				s.Restart(key, tc.lines...)
				b.Add(tc.previous...)
				b.Restart(tc.lines...)
			} else {
				s.Add(key, tc.lines...)
				b.Add(tc.lines...)
			}
			if tc.rotate > 0 {
				s.Rotate(key, tc.rotate)
				b.Rotate(tc.rotate)
			}
			l := web
			l.Previous = tc.previous != nil

			want, wantEnd := readThrough(t, s.Get, l, tc.backward, tc.o)
			got, gotEnd := readThrough(t, b.Get, l, tc.backward, tc.o)

			require.NotEmpty(t, want, "a case that reads nothing compares nothing")
			assert.Equal(t, want, got)
			assert.Equal(t, wantEnd, gotEnd)
			assert.Equal(t, toMaps(s.Requests()), toMaps(b.Requests()))
		})
	}
}

// readEnd is how a read ended.
type readEnd struct {
	Err         error
	Short       bool
	Stop        logline.Cursor
	AtBeginning bool
	AtEnd       bool
	Oldest      time.Time
}

// readThrough is every item the kubelet's read of l over get sends, and how it
// ended.
func readThrough(t *testing.T, get kubelet.Getter, l kubelet.Log, backward bool, o kubelet.Options) ([]kubelet.Item, readEnd) {
	t.Helper()
	k := kubelet.New(get)
	read := k.Forward
	if backward {
		read = k.Backward
	}
	r := read(t.Context(), l, o)
	var items []kubelet.Item
	for item := range r.Lines.Chan() {
		items = append(items, item)
	}
	return items, readEnd{r.Err, r.Short, r.Stop, r.AtBeginning, r.AtEnd, r.Oldest}
}

// toMaps is each query as a plain map, so two lists compare by value.
func toMaps[Q ~map[string][]string](qs []Q) []map[string][]string {
	out := make([]map[string][]string, len(qs))
	for i, q := range qs {
		out[i] = q
	}
	return out
}
