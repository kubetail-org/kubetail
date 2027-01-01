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

// Package logstest is the fake log server the logs service's tests read from, and
// the lines they feed it.
package logstest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing/iotest"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
)

// Server is the API server's log endpoint over containers' logs held in memory,
// honouring the parameters the fetcher sends. Hold Mu to read or write a field.
type Server struct {
	Mu sync.Mutex
	// logs is each container's log, keyed "<ns>/<pod>/<container>", with
	// "/previous" for the instance before. A line is "<ts> <message>", or a message
	// in parts as Split writes it. A follow streams the lines added after its read,
	// so a line reaches every follow still open, and one opened later reads it as
	// part of the log: a follow the client has abandoned, whose handler has not
	// noticed yet, cannot take a line from the follow that replaced it.
	logs map[string]*history
	// Refuse answers a container's requests with a status and a message, and
	// RefuseReads its requests that follow nothing. Refuse wins over RefuseReads.
	// With neither, a previous log no call wrote is a 400, as the kubelet answers
	// for a container that has not restarted.
	Refuse, RefuseReads map[string]Denial
	// Queries is every request's query, in order, and Keys each one's container.
	Queries []url.Values
	Keys    []string
	// Opened and Closed count each container's follows that have opened and ended,
	// by key. A follow opens as its log is read, before its first line is written, so
	// no follow can be serving while the two are equal.
	Opened, Closed map[string]int
	// OnRequest, when set, runs before each request is served, with its index, and
	// OnOpen once each follow has opened, with its key. Set either before any request.
	OnRequest func(n int)
	OnOpen    func(key string)
	// Part is the most bytes of a message one line of the runtime's file holds: a
	// longer one is split into parts at its time, and tailLines counts each part.
	// Zero splits none; it starts at 16 KiB, the runtime's default. A message Split
	// wrote has the parts it was given. It applies to the lines added after it is
	// set.
	Part int
	// Broken, when set, is how many lines the next read that follows nothing serves
	// before its body fails.
	Broken *int
	// Refused builds the error Get answers a refused request with, from the
	// refusal. Unset, Get answers the Denial itself.
	Refused func(Denial) error
}

// ErrBroken is a body that failed under its read, as a dropped connection does.
var ErrBroken = errors.New("connection reset")

// Denial is a refusal the server answers with: an HTTP status and a message.
// PodGone is the API server's own answer that the pod does not exist: a Status
// of reason NotFound naming the pod. Late is a failure the kubelet met once its answer
// had begun: the status is a 200, and the message ends the body, after the log's lines.
// RetryAfter, whole seconds, is the wait the refusal's Retry-After asks for, none for
// zero.
type Denial struct {
	Code       int
	Message    string
	PodGone    bool
	Late       bool
	RetryAfter time.Duration
}

func (d Denial) Error() string { return fmt.Sprintf("%d %s", d.Code, d.Message) }

// refusal is the error refused builds from d, or d when refused is nil.
func refusal(refused func(Denial) error, d Denial) error {
	if refused == nil {
		return d
	}
	return refused(d)
}

// defaultPart is the most bytes of a message the runtime writes as one part.
const defaultPart = 16 << 10

// New is an empty server whose Part is the runtime's 16 KiB.
func New() *Server {
	return &Server{Part: defaultPart, logs: map[string]*history{}, Refuse: map[string]Denial{}, RefuseReads: map[string]Denial{}, Opened: map[string]int{}, Closed: map[string]int{}}
}

// record is one line of the runtime's file: a whole message, or one part of a
// message the runtime split. partial is the runtime's mark on a part that is not
// its message's last.
type record struct {
	at      time.Time
	stamp   string
	text    string
	partial bool
}

// recordsOf is line as the runtime writes it: the parts Split gave it, or its
// message cut every part bytes, each at the line's time.
func recordsOf(line string, part int) []record {
	var out []record
	if strings.Contains(line, "\n") {
		for p := range strings.SplitSeq(line, "\n") {
			stamp, text, _ := strings.Cut(p, " ")
			out = append(out, record{at: timeOf(p), stamp: kubeletStamp(stamp), text: text, partial: true})
		}
	} else {
		stamp, text, _ := strings.Cut(line, " ")
		stamp = kubeletStamp(stamp)
		if part <= 0 || len(text) <= part {
			return []record{{at: timeOf(line), stamp: stamp, text: text}}
		}
		for chunk := range slices.Chunk([]byte(text), part) {
			out = append(out, record{at: timeOf(line), stamp: stamp, text: string(chunk), partial: true})
		}
	}
	out[len(out)-1].partial = false
	return out
}

// history is one instance's log: every record it was written with, those a
// rotation dropped included, and from which one the log file starts, so a follow
// open across a rotation still sends what it dropped. Its owner's lock guards it.
type history struct {
	records []record
	start   int
	// ended is whether its follows end, and any opened after. An ended instance's
	// follows send its first end records and no more.
	ended bool
	end   int
	// changed is closed and replaced when records grows or ended changes.
	changed chan struct{}
}

// newHistory is a running instance that has written lines, split every part bytes.
func newHistory(part int, lines ...string) *history {
	h := &history{changed: make(chan struct{})}
	h.add(part, lines...)
	return h
}

// wake tells h's follows that it changed.
func (h *history) wake() {
	close(h.changed)
	h.changed = make(chan struct{})
}

// add appends lines, split every part bytes, as a running container writes them.
func (h *history) add(part int, lines ...string) {
	for _, line := range lines {
		h.records = append(h.records, recordsOf(line, part)...)
	}
	h.wake()
}

// addPart appends one part of a message the runtime has yet to finish: the
// record written next goes on with it.
func (h *history) addPart(line string) {
	stamp, text, _ := strings.Cut(line, " ")
	h.records = append(h.records, record{at: timeOf(line), stamp: kubeletStamp(stamp), text: text, partial: true})
	h.wake()
}

// rotate drops the file's oldest records, up to the first one written at or
// after t, as a rotation drops the oldest file. The file may then open inside a
// message.
func (h *history) rotate(t time.Time) {
	for h.start < len(h.records) && h.records[h.start].at.Before(t) {
		h.start++
	}
}

// stop ends h's follows at what it has written, as a container that stopped. An
// instance that has ended keeps the end it has.
func (h *history) stop() {
	if h.ended {
		return
	}
	h.ended, h.end = true, len(h.records)
	h.wake()
}

// read is a copy of the records a request answers from; how many of h's records
// that answer covers, where a follow goes on from; and whether the answer is all
// a follow gets. A read answers from the log file. A follow of an ended instance
// stops where the instance ended, whatever happens to the instance after.
func (h *history) read(follow bool) ([]record, int, bool) {
	last := len(h.records)
	if follow && h.ended {
		last = max(h.end, h.start)
	}
	return slices.Clone(h.records[h.start:last]), len(h.records), h.ended
}

// after is a copy of the records a follow that has read h's first n has yet to
// send, whether h's follows have ended, and a channel closed when either changes.
func (h *history) after(n int) ([]record, bool, <-chan struct{}) {
	last := len(h.records)
	if h.ended {
		last = h.end
	}
	return slices.Clone(h.records[min(n, last):last]), h.ended, h.changed
}

// unread is after for a follow whose request is ctx, read under mu. The context
// is checked under the lock that guards h, so a line added once the request has
// ended is never sent.
func unread(ctx context.Context, mu sync.Locker, h *history, n int) ([]record, bool, <-chan struct{}, error) {
	mu.Lock()
	defer mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, false, nil, err
	}
	recs, ended, changed := h.after(n)
	return recs, ended, changed, nil
}

// log_UNSAFE is key's log, made running and empty on first use.
func (s *Server) log_UNSAFE(key string) *history {
	if s.logs[key] == nil {
		s.logs[key] = newHistory(s.Part)
	}
	return s.logs[key]
}

// End ends key's follows, and any opened after, at what the log holds.
func (s *Server) End(key string) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	s.log_UNSAFE(key).stop()
}

// Exit has key's container exit ahead of its next instance: End, and the log is
// served as the previous one from now, as it is once the pod's status names the
// next instance. Restart then runs that instance.
func (s *Server) Exit(key string) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	h := s.log_UNSAFE(key)
	h.stop()
	s.logs[key+"/previous"] = h
}

// Resume lets key's follows run again after End.
func (s *Server) Resume(key string) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	h := s.log_UNSAFE(key)
	h.ended = false
	h.wake()
}

// Next is a copy of key's records from the nth, each as a line, counted from the
// first one the log was written with, those Rotate dropped included; whether its
// follows have ended; and a channel closed when either changes.
func (s *Server) Next(key string, n int) ([]string, bool, <-chan struct{}) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	recs, ended, changed := s.log_UNSAFE(key).after(n)
	var lines []string
	for _, r := range recs {
		lines = append(lines, r.stamp+" "+r.text)
	}
	return lines, ended, changed
}

// Add appends lines to key's log, as a running container writes them.
func (s *Server) Add(key string, lines ...string) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	s.log_UNSAFE(key).add(s.Part, lines...)
}

// AddPart appends one part of a message to key's log, "<ts> <text>", as the
// runtime writes a message it has yet to finish: a read serves the parts so far
// with no newline, and the next line added goes on with them.
func (s *Server) AddPart(key, line string) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	s.log_UNSAFE(key).addPart(line)
}

// Restart has key's container run its next instance, writing lines: the log it had
// becomes its previous one. An open follow of the old instance sends what is left
// of it and ends.
func (s *Server) Restart(key string, lines ...string) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	s.restart_UNSAFE(key, lines...)
}

// RestartAfter is Restart with show run first, under the same hold of Mu, so no
// request is served between the two. show tells the mirror of the new instance: a
// kubelet runs an instance before its status names it, so no read may find the old
// instance's log served under the new one's status. show must not take Mu.
func (s *Server) RestartAfter(key string, show func(), lines ...string) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	show()
	s.restart_UNSAFE(key, lines...)
}

func (s *Server) restart_UNSAFE(key string, lines ...string) {
	old := s.log_UNSAFE(key)
	old.stop()
	s.logs[key+"/previous"], s.logs[key] = old, newHistory(s.Part, lines...)
}

// Rotate drops key's oldest records from every later read, up to the first one
// written at or after d past 10:00, as a rotation drops the oldest file. A follow
// open across it still sends them.
func (s *Server) Rotate(key string, d time.Duration) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	s.log_UNSAFE(key).rotate(at(d))
}

// BreakNext fails the body of the next read that follows nothing after n lines.
func (s *Server) BreakNext(n int) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	s.Broken = &n
}

// Clear empties key's log, as a rotation that drops every record: a follow open
// across it goes on with the lines added after.
func (s *Server) Clear(key string) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	h := s.log_UNSAFE(key)
	h.start = len(h.records)
}

// SetRefusal answers key's requests with r from now on, nil for none.
func (s *Server) SetRefusal(key string, r *Denial) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	if r == nil {
		delete(s.Refuse, key)
		return
	}
	s.Refuse[key] = *r
}

// FollowsOpened is how many of key's follows have opened.
func (s *Server) FollowsOpened(key string) int {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	return s.Opened[key]
}

// FollowsClosed is how many of key's follows have ended.
func (s *Server) FollowsClosed(key string) int {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	return s.Closed[key]
}

// Requests is every query so far.
func (s *Server) Requests() []url.Values {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	return append([]url.Values(nil), s.Queries...)
}

// RequestsOf is every query for key's container, in order. A follow's containers
// read concurrently, so a test about one container reads its requests alone.
func (s *Server) RequestsOf(key string) []url.Values {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	var out []url.Values
	for i, k := range s.Keys {
		if k == key {
			out = append(out, s.Queries[i])
		}
	}
	return out
}

// keyOf is the container a log path and query name, "" for a path that is no log's.
func keyOf(path string, q url.Values) string {
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if len(parts) != 7 || parts[0] != "api" || parts[6] != "log" {
		return ""
	}
	key := parts[3] + "/" + parts[5] + "/" + q.Get("container")
	if q.Get("previous") == "true" {
		key += "/previous"
	}
	return key
}

// Get reads s in memory, as a claim's get reads the API server, so a read's
// bytes arrive as the server wrote them. It never follows.
func (s *Server) Get(_ context.Context, path string, q url.Values) (io.ReadCloser, error) {
	a := s.serve(keyOf(path, q), q, false)
	if a.refused != nil && !a.refused.Late {
		return nil, refusal(s.Refused, *a.refused)
	}
	if a.broken {
		return brokenBody(a.text), nil
	}
	return io.NopCloser(strings.NewReader(a.text)), nil
}

// brokenBody is a body that fails with ErrBroken after text.
func brokenBody(text string) io.ReadCloser {
	return io.NopCloser(io.MultiReader(strings.NewReader(text), iotest.ErrReader(ErrBroken)))
}

// ServeHTTP serves the log endpoint over HTTP, following while follow=true until
// the instance ends, limitBytes is spent or the client leaves; any other path is a
// 404.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	key := keyOf(r.URL.Path, q)
	if key == "" {
		http.NotFound(w, r)
		return
	}
	follows := q.Get("follow") == "true"
	a := s.serve(key, q, follows)
	if a.refused != nil && !a.refused.Late {
		w.Header().Set("Content-Type", "application/json")
		if a.refused.RetryAfter > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(int(a.refused.RetryAfter/time.Second)))
		}
		w.WriteHeader(a.refused.Code)
		if a.refused.PodGone {
			pod := strings.Split(r.URL.Path, "/")[6]
			_, _ = fmt.Fprintf(w, `{"kind":"Status","message":%q,"reason":"NotFound","details":{"name":%q,"kind":"pods"}}`, a.refused.Message, pod)
		} else {
			_, _ = fmt.Fprintf(w, `{"kind":"Status","message":%q}`, a.refused.Message)
		}
		return
	}
	if follows && a.refused == nil {
		defer func() {
			s.Mu.Lock()
			defer s.Mu.Unlock()
			s.Closed[key]++
		}()
	}
	_, _ = w.Write([]byte(a.text))
	if a.broken {
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}
	if a.refused != nil || !follows {
		return
	}
	w.(http.Flusher).Flush()
	if s.OnOpen != nil {
		s.OnOpen(key)
	}
	n, left, from, open := a.sent, a.left, sinceOf(q), a.open
	for !left.spent() && !a.done {
		recs, ended, changed, err := unread(r.Context(), &s.Mu, a.log, n)
		if err != nil {
			return
		}
		var text string
		text, open = write(recs, from, open)
		_, _ = w.Write([]byte(left.take(text)))
		w.(http.Flusher).Flush()
		n += len(recs)
		if ended || left.spent() {
			return
		}
		select {
		case <-changed:
		case <-r.Context().Done():
		}
	}
}

// answer is how serve answers one request.
type answer struct {
	// text is the log as the request's parameters cut it, with a late refusal's
	// message after it. broken is whether the body breaks after it, and open
	// whether it ends inside a message, which a follow goes on with.
	text   string
	broken bool
	open   bool
	// refused is the refusal set for the container, nil for none.
	refused *Denial
	// log is the instance read, and sent how many of its records the answer
	// covers, those rotated away included: where a follow goes on from. done is
	// whether a follow ends with this answer, and left what text left of
	// limitBytes.
	log  *history
	sent int
	done bool
	left budget
}

// serve answers q for key, after the request is counted and the hook has run. A
// follow not refused opens under the same hold of Mu as its log is read, so a
// Restart cannot fall between the two.
func (s *Server) serve(key string, q url.Values, follows bool) answer {
	s.Mu.Lock()
	n := len(s.Queries)
	q = cloneQuery(q)
	s.Queries = append(s.Queries, q)
	s.Keys = append(s.Keys, key)
	hook := s.OnRequest
	s.Mu.Unlock()
	if hook != nil {
		hook(n)
	}
	s.Mu.Lock()
	refused, isRefused := s.Refuse[key]
	if read, ok := s.RefuseReads[key]; ok && !isRefused && q.Get("follow") != "true" {
		refused, isRefused = read, true
	}
	if !isRefused && q.Get("previous") == "true" && s.logs[key] == nil {
		refused, isRefused = noPrevious(key), true
	}
	if isRefused && !refused.Late {
		// A refusal reads no log, so it makes none: a previous log stays missing.
		s.Mu.Unlock()
		return answer{refused: &refused}
	}
	h := s.log_UNSAFE(key)
	recs, sent, ended := h.read(q.Get("follow") == "true")
	// The instance before has stopped, whichever call first wrote its log.
	a := answer{log: h, sent: sent, done: ended || q.Get("previous") == "true", left: budgetOf(q)}
	broken := -1
	if s.Broken != nil && !isRefused && q.Get("follow") != "true" {
		broken, s.Broken = *s.Broken, nil
	}
	if follows && !isRefused {
		s.Opened[key]++
	}
	s.Mu.Unlock()
	if isRefused {
		a.refused = &refused
	}
	a.text, a.open = cut(recs, q)
	if broken >= 0 {
		a.text, a.broken = firstLines(a.text, broken), true
	}
	a.text = a.left.take(a.text)
	if isRefused {
		// The kubelet writes its failure past limitBytes, which counts log bytes.
		a.text += refused.Message
	}
	return a
}

// noPrevious is the kubelet's answer for the previous log of key, a container that
// has not restarted.
func noPrevious(key string) Denial {
	var pod, container string
	// A key is "" for a path that names no pod's log.
	if parts := strings.Split(key, "/"); len(parts) >= 3 {
		pod, container = parts[1], parts[2]
	}
	return Denial{Code: http.StatusBadRequest, Message: fmt.Sprintf("previous terminated container %q in pod %q not found", container, pod)}
}

// Split is one message the runtime wrote in parts, each "<ts> <text>" with a time
// of its own, as a log line of Server or Backend: the kubelet serves it whole, at
// its first part's time, unless a read begins inside it.
func Split(parts ...string) string { return strings.Join(parts, "\n") }

// cut is recs as a read answers them, and whether that ends inside a message:
// tailLines keeps the last records, then the kubelet writes them.
func cut(recs []record, q url.Values) (string, bool) {
	if tail := q.Get("tailLines"); tail != "" {
		n, _ := strconv.Atoi(tail)
		recs = recs[len(recs)-min(max(n, 0), len(recs)):]
	}
	return write(recs, sinceOf(q), false)
}

// write is recs as the kubelet writes them to a body, after a line open says is
// unfinished, and whether the body then ends inside a message. Only a reader that
// wrote the message's earlier parts goes on with it: a new one starts a line. A
// record before from is dropped. A record is stamped only when it
// starts a line, and ends one only when it is its message's last part. So a
// message whose first part is dropped comes with no timestamp, and one whose last
// part is dropped runs into the next line. A part with no text starts a line, as
// the kubelet's does.
func write(recs []record, from time.Time, open bool) (string, bool) {
	var b strings.Builder
	newLine := !open
	for _, r := range recs {
		if !r.at.Before(from) {
			if newLine {
				b.WriteString(r.stamp + " ")
			}
			b.WriteString(r.text)
			if !r.partial {
				b.WriteByte('\n')
			}
		}
		newLine = !r.partial || r.text == ""
	}
	return b.String(), !newLine
}

// sinceOf is q's sinceTime, which the API server cuts to the whole second.
func sinceOf(q url.Values) time.Time {
	from, _ := time.Parse(time.RFC3339, q.Get("sinceTime"))
	return from.Truncate(time.Second)
}

// firstLines is text's first n lines, all of it when it holds fewer.
func firstLines(text string, n int) string {
	end := 0
	for range n {
		i := strings.IndexByte(text[end:], '\n')
		if i < 0 {
			return text
		}
		end += i + 1
	}
	return text[:end]
}

// cloneQuery is a copy of q that shares nothing with it, so a caller that reuses
// its query changes no request already made.
func cloneQuery(q url.Values) url.Values {
	out := make(url.Values, len(q))
	for k, v := range q {
		out[k] = slices.Clone(v)
	}
	return out
}

// budget is what is left of a request's limitBytes, which the whole body shares,
// a follow's later lines included.
type budget struct {
	limited bool
	left    int
}

// budgetOf is q's limitBytes.
func budgetOf(q url.Values) budget {
	n, _ := strconv.Atoi(q.Get("limitBytes"))
	return budget{limited: q.Has("limitBytes"), left: n}
}

// take is text cut at what is left, which it spends.
func (b *budget) take(text string) string {
	if !b.limited {
		return text
	}
	text = text[:min(b.left, len(text))]
	b.left -= len(text)
	return text
}

// spent is whether the body has reached its limit, where the kubelet ends it.
func (b *budget) spent() bool { return b.limited && b.left == 0 }

// kubeletStamp is stamp as the kubelet writes a time, with nine fractional digits,
// or stamp as it is when it is no time.
func kubeletStamp(stamp string) string {
	ts, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		return stamp
	}
	return ts.Format(logline.KubeletTimeFormat)
}

// timeOf is the time line opens with, zero with none.
func timeOf(line string) time.Time {
	ts, _ := time.Parse(time.RFC3339Nano, strings.SplitN(line, " ", 2)[0])
	return ts
}

// Stamped is a log line at d past 10:00 saying msg, stamped as the kubelet stamps it.
func Stamped(d time.Duration, msg string) string {
	return at(d).Format(logline.KubeletTimeFormat) + " " + msg
}

// LineEvery is n lines a second apart from 10:00, saying their index.
func LineEvery(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = Stamped(time.Duration(i)*time.Second, strconv.Itoa(i))
	}
	return out
}

// Tails is the tailLines of each request after the first, which finds the first
// line, "" for the read of the first moment.
func Tails(s *Server) []string {
	var out []string
	for _, q := range s.Requests()[1:] {
		out = append(out, q.Get("tailLines"))
	}
	return out
}

// WideLines is n lines a second apart from 10:00, each its index padded to size.
func WideLines(n, size int) []string {
	out := make([]string, n)
	for i := range out {
		msg := strconv.Itoa(i)
		out[i] = Stamped(time.Duration(i)*time.Second, msg+strings.Repeat("x", size-len(msg)))
	}
	return out
}

// LoudLine is the loud tests' message. They run under smallCaps, where a second
// holds 1 KiB: a loud second is a dozen lines of LoudLine, which the body carries
// in loudLineBytes each.
var LoudLine = strings.Repeat("x", loudLineBytes-len(Stamped(0, "")+"\n"))

const loudLineBytes = 126

// Pauser pauses the first body a getter it wraps answers, not counting a first line's
// read or a follow's, after its first N lines until Gate closes or the read's context
// ends.
type Pauser struct {
	N      int
	Gate   <-chan struct{}
	paused atomic.Bool
}

// On is get, paused as p says.
func (p *Pauser) On(get func(context.Context, string, url.Values) (io.ReadCloser, error)) func(context.Context, string, url.Values) (io.ReadCloser, error) {
	return func(ctx context.Context, path string, q url.Values) (io.ReadCloser, error) {
		body, err := get(ctx, path, q)
		if err != nil || q.Has("limitBytes") || q.Get("follow") == "true" || p.paused.Swap(true) {
			return body, err
		}
		data, err := io.ReadAll(body)
		body.Close()
		if err != nil {
			return nil, err
		}
		cut := 0
		for range p.N {
			if i := strings.IndexByte(string(data[cut:]), '\n'); i >= 0 {
				cut += i + 1
			}
		}
		rest := pausedReader{ctx: ctx, gate: p.Gate, r: strings.NewReader(string(data[cut:]))}
		return io.NopCloser(io.MultiReader(strings.NewReader(string(data[:cut])), &rest)), nil
	}
}

// pausedReader is r once gate closes; a read its context ended fails.
type pausedReader struct {
	ctx  context.Context
	gate <-chan struct{}
	r    io.Reader
}

func (p *pausedReader) Read(b []byte) (int, error) {
	select {
	case <-p.gate:
		return p.r.Read(b)
	case <-p.ctx.Done():
		return 0, p.ctx.Err()
	}
}

// at is a moment on 2026-10-08 at 10:00, offset by d.
func at(d time.Duration) time.Time {
	return time.Date(2026, 10, 8, 10, 0, 0, 0, time.UTC).Add(d)
}
