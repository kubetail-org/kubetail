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

// The kubelet table, testdata/kubelet.json, is how the kubelet answers the log
// endpoint: each row writes a container's log step by step and reads it back. This
// file runs it against Server and Backend on every test run, and
// kubelet_table_kind_test.go runs it against real kubelets. So both fakes answer as
// the kubelets checked do wherever a row reaches.
//
// A row's step does one thing:
//
//   - write: text to the container's stdout, or to stream. The runtime reads it up
//     to a newline or 4 KiB at a time, and cuts it into records at a newline or
//     once a message passes 16 KiB. It holds a shorter rest until its newline, or
//     until the instance ends, when the rest is a last part.
//   - next_second: wait until the next second has begun.
//   - rotate: rotate the log file, as the kubelet does past its size limit.
//   - restart: start the container's next instance.
//   - wait: end the container's instance, and hold it waiting to start again.
//   - lose_previous: delete the previous instance's log file from the node.
//   - follow: open a follow with the query given; followed: wait until its body
//     is the template given, then check it stays so, with the follow open.
//   - read: a GET with the query given, answered with status (200 unless said)
//     and body, or a Status whose message is the template given.
//
// A row marked by_hand cannot be run on kind, and says why.
//
// In a template, {name} is a time as the kubelet writes it, with nine fractional
// digits, the same wherever the row names it again; {...} is any text up to a
// line's end; <c*n> is n copies of the character c, and <c...> any number of
// them. A write's text is expanded for <c*n>, and a query's values for the times
// the row has named.
//
// A step's before is what a kubelet older than each key answers instead, or a
// list of the answers it may give when it gives either. A key is the releases
// that changed the answer, one per minor version where it was backported
// ("1.23.14 1.24.8 1.25.4 1.26"). The fakes answer as the newest.
//
// The table is read strictly: a key no step has, a step that does not do exactly
// one thing, or a template that names a time no earlier one did fails every test
// that reads it.

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
)

// kubeletTable is testdata/kubelet.json.
type kubeletTable struct {
	Rows []tableRow `json:"rows"`
}

// tableRow is one row of the kubelet table.
type tableRow struct {
	ID     string      `json:"id"`
	Name   string      `json:"name"`
	ByHand string      `json:"by_hand"`
	Steps  []tableStep `json:"steps"`
}

// tableStep is one step of a row: the one field it sets says what it does.
type tableStep struct {
	Write        *string           `json:"write"`
	Stream       string            `json:"stream"`
	NextSecond   bool              `json:"next_second"`
	Rotate       bool              `json:"rotate"`
	Restart      bool              `json:"restart"`
	Wait         bool              `json:"wait"`
	LosePrevious bool              `json:"lose_previous"`
	Follow       map[string]string `json:"follow"`
	Followed     *string           `json:"followed"`
	Read         map[string]string `json:"read"`
	Status       int               `json:"status"`
	Body         *string           `json:"body"`
	Message      *string           `json:"message"`
	Before       befores           `json:"before"`
}

// answers is the templates a step accepts: one in the table, or a list of them.
type answers []string

func (a *answers) UnmarshalJSON(data []byte) error {
	var one *string
	if json.Unmarshal(data, &one) == nil && one != nil {
		*a = answers{*one}
		return nil
	}
	var list []*string
	if err := json.Unmarshal(data, &list); err != nil {
		return err
	}
	if len(list) == 0 || slices.Contains(list, nil) {
		return fmt.Errorf("%s is no answer", data)
	}
	*a = nil
	for _, tmpl := range list {
		*a = append(*a, *tmpl)
	}
	return nil
}

// before is what a kubelet older than releases answers: one release per minor
// version the change was backported to, oldest first.
type before struct {
	releases []version
	answers  answers
}

// befores is a step's before, oldest change first.
type befores []before

func (b *befores) UnmarshalJSON(data []byte) error {
	var byReleases map[string]answers
	if err := json.Unmarshal(data, &byReleases); err != nil {
		return err
	}
	if len(byReleases) == 0 {
		return errors.New("a before names no release")
	}
	for key, a := range byReleases {
		var releases []version
		for r := range strings.FieldsSeq(key) {
			// A key is written exactly: a suffix a kubelet reports is a typo here.
			v, err := parseVersion(r)
			if err != nil || !releaseKey.MatchString(r) {
				return fmt.Errorf("before %q: %q is no release", key, r)
			}
			releases = append(releases, v)
		}
		slices.SortFunc(releases, version.compare)
		sameMinor := func(v, w version) bool { return v[:2].compare(w[:2]) == 0 }
		if len(releases) == 0 || len(slices.CompactFunc(slices.Clone(releases), sameMinor)) < len(releases) {
			return fmt.Errorf("before %q names no release, or two of one minor version", key)
		}
		*b = append(*b, before{releases: releases, answers: a})
	}
	oldest := func(x, y before) int { return x.releases[0].compare(y.releases[0]) }
	slices.SortFunc(*b, oldest)
	if len(slices.CompactFunc(slices.Clone(*b), func(x, y before) bool { return oldest(x, y) == 0 })) < len(*b) {
		return errors.New("two of a before's keys start at one release")
	}
	return nil
}

// version is a Kubernetes version as numbers: 1.29.3 is {1, 29, 3}.
type version []int

// releaseKey is a release as a before's key names it.
var releaseKey = regexp.MustCompile(`^[1-9]\d*\.(0|[1-9]\d*)(\.(0|[1-9]\d*))?$`)

// parseVersion reads "1.29", "v1.29.3" or, as a kubelet may report itself,
// "v1.29.3+k3s1" or "v1.30.0-rc.1".
func parseVersion(text string) (version, error) {
	numbers := strings.TrimPrefix(text, "v")
	if i := strings.IndexAny(numbers, "+-"); i >= 0 {
		numbers = numbers[:i]
	}
	var v version
	for part := range strings.SplitSeq(numbers, ".") {
		n, err := strconv.Atoi(part)
		if err != nil {
			return nil, fmt.Errorf("%q is no Kubernetes version", text)
		}
		v = append(v, n)
	}
	if len(v) < 2 || len(v) > 3 {
		return nil, fmt.Errorf("%q is no Kubernetes version", text)
	}
	return v, nil
}

func (v version) compare(w version) int { return slices.Compare(v, w) }

// older is whether a kubelet at v predates the change releases made: v is before
// the first of them in its own minor version or a later one.
func (v version) older(releases []version) bool {
	for _, r := range releases {
		if r[:2].compare(v[:2]) >= 0 {
			return v.compare(r) < 0
		}
	}
	return false
}

// expected is the templates s accepts in place of tmpl from a kubelet at version
// kubelet: what the oldest change it predates says. A fake has no version, and
// answers as the newest.
func (s tableStep) expected(tmpl string, kubelet version) answers {
	if kubelet != nil {
		for _, b := range s.Before {
			if kubelet.older(b.releases) {
				return b.answers
			}
		}
	}
	return answers{tmpl}
}

// check is why no run could follow s, given the times earlier steps named, which
// it adds its own to.
func (s tableStep) check(known times) error {
	actions := 0
	for _, set := range []bool{s.Write != nil, s.NextSecond, s.Rotate, s.Restart, s.Wait, s.LosePrevious, s.Follow != nil, s.Followed != nil, s.Read != nil} {
		if set {
			actions++
		}
	}
	switch {
	case actions != 1:
		return fmt.Errorf("does %d things", actions)
	case s.Stream != "" && s.Write == nil:
		return errors.New("only a write has a stream")
	case s.Read == nil && (s.Body != nil || s.Message != nil || s.Status != 0):
		return errors.New("only a read has a status, a body or a message")
	case s.Read != nil && (s.Body != nil) == (s.Message != nil):
		return errors.New("a read has a body or a message")
	case s.Before != nil && s.Followed == nil && s.Body == nil:
		return errors.New("only a body or a followed has a before")
	}

	sent := []string{}
	if s.Write != nil {
		sent = append(sent, *s.Write)
	}
	for _, params := range []map[string]string{s.Follow, s.Read} {
		for _, v := range params {
			sent = append(sent, v)
		}
	}
	for _, text := range sent {
		if _, err := known.expanded(text); err != nil {
			return err
		}
	}
	if s.Write != nil {
		if text, _ := known.expanded(*s.Write); text == "" {
			return errors.New("writes nothing")
		}
	}

	var answered answers
	for _, tmpl := range []*string{s.Followed, s.Body, s.Message} {
		if tmpl != nil {
			answered = append(answered, *tmpl)
		}
	}
	for _, b := range s.Before {
		answered = append(answered, b.answers...)
	}
	// A kubelet gives one of the answers, so a later step may use only a time
	// every one of them names.
	var named []string
	for i, tmpl := range answered {
		_, names, err := known.pattern(tmpl)
		if err != nil {
			return err
		}
		if i == 0 {
			named = names
		}
		named = slices.DeleteFunc(named, func(name string) bool { return !slices.Contains(names, name) })
	}
	for _, name := range named {
		known[name] = "a time"
	}
	return nil
}

// check is why no run could follow row.
func (row tableRow) check() error {
	if (row.ByHand != "") == (len(row.Steps) > 0) {
		return errors.New("has steps or is checked by hand, one of the two")
	}
	known := times{}
	for i, step := range row.Steps {
		if err := step.check(known); err != nil {
			return fmt.Errorf("step %d: %w", i, err)
		}
	}
	return nil
}

// decodeTable is the table data holds. It refuses a key the table does not have
// and a row no run could follow.
func decodeTable(data []byte) (kubeletTable, error) {
	var table kubeletTable
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&table); err != nil {
		return table, err
	}
	seen := map[string]bool{}
	for _, row := range table.Rows {
		if row.ID == "" || seen[row.ID] {
			return table, fmt.Errorf("row %q has no id of its own", row.ID)
		}
		seen[row.ID] = true
		if err := row.check(); err != nil {
			return table, fmt.Errorf("row %s: %w", row.ID, err)
		}
	}
	return table, nil
}

// readKubeletTable is the kubelet table.
func readKubeletTable(t *testing.T) kubeletTable {
	t.Helper()
	data, err := os.ReadFile("testdata/kubelet.json")
	require.NoError(t, err)
	table, err := decodeTable(data)
	require.NoError(t, err)
	return table
}

// Server answers every row of the kubelet table as the kubelet does.
func TestTheServerAnswersAsTheKubeletDoes(t *testing.T) {
	t.Parallel()
	runTable(t, newTableServer)
}

// Backend answers every row of the kubelet table as the kubelet does.
func TestTheBackendAnswersAsTheKubeletDoes(t *testing.T) {
	t.Parallel()
	runTable(t, newTableBackend)
}

// runTable runs each row of the kubelet table against a fake of its own.
func runTable(t *testing.T, newFake func(t *testing.T, row tableRow) fakeLog) {
	for _, row := range readKubeletTable(t).Rows {
		t.Run(row.ID, func(t *testing.T) {
			t.Parallel()
			skipByHand(t, row)
			runRow(t, row, tableRun{kubelet: newFakeKubelet(newFake(t, row), row), wait: testutil.Timeout, quiet: fakeQuiet})
		})
	}
}

// skipByHand skips a row no run can set up.
func skipByHand(t *testing.T, row tableRow) {
	if row.ByHand != "" {
		t.Skip("checked by hand: " + row.ByHand)
	}
}

// fakeQuiet is how long a followed step watches a fake's follow that matched. The
// fakes send at once.
const fakeQuiet = 100 * time.Millisecond

// tableNamespace is the namespace the table's pods are in, on kind and in the fakes.
const tableNamespace = "kubelet-table"

// tableLogPath is the log endpoint's path for row's pod.
func tableLogPath(row tableRow) string {
	return "/api/v1/namespaces/" + tableNamespace + "/pods/" + row.ID + "/log"
}

// tableRun is how a row runs against one kubelet.
type tableRun struct {
	kubelet tableKubelet
	// version is the kubelet's, nil for a fake.
	version version
	// wait is how long a followed step waits for the follow's body, and quiet how
	// long it then watches the follow for a line it should not send or an end.
	wait, quiet time.Duration
}

// tableKubelet is one container's log on a kubelet, a fake or a real one: what a
// step does to it.
type tableKubelet interface {
	write(t *testing.T, stream, text string)
	nextSecond(t *testing.T)
	rotate(t *testing.T)
	restart(t *testing.T)
	wait(t *testing.T)
	losePrevious(t *testing.T)
	// read is a GET's status and its body, or the message of the Status it is
	// refused with.
	read(t *testing.T, q url.Values) (int, string)
	follow(t *testing.T, q url.Values) *followBody
}

// runRow runs row's steps as r says.
func runRow(t *testing.T, row tableRow, r tableRun) {
	k := r.kubelet
	ts := times{}
	var follow *followBody

	for i, step := range row.Steps {
		switch {
		case step.Write != nil:
			k.write(t, cmp.Or(step.Stream, "stdout"), ts.expand(t, *step.Write))
		case step.NextSecond:
			k.nextSecond(t)
		case step.Rotate:
			k.rotate(t)
		case step.Restart:
			k.restart(t)
		case step.Wait:
			k.wait(t)
		case step.LosePrevious:
			k.losePrevious(t)
		case step.Follow != nil:
			follow = k.follow(t, ts.query(t, step.Follow))
		case step.Followed != nil:
			require.NotNil(t, follow, "step %d waits on a follow no step opened", i)
			want := step.expected(*step.Followed, r.version)
			// open is whether the follow has sent what the step says. A follow that
			// has ended fails the step at once, with how it ended.
			open := func() bool {
				select {
				case <-follow.done:
					t.Fatalf("step %d: the follow ended (%v) after %q", i, follow.err, shown(follow.String()))
				default:
				}
				return ts.matchAny(t, want, follow.String())
			}
			waitFor(t, r.wait, 10*time.Millisecond, open, func() string {
				return fmt.Sprintf("step %d's follow, which sent %q", i, shown(follow.String()))
			})
			// A bounded wait, for a negative assertion: the follow sends nothing
			// more and stays open. A body that changed meanwhile, to a step's next
			// answer or by a piece of a line, has until settleBy to be an answer
			// again and stay so.
			settleBy := time.Now().Add(r.wait)
			for settled := false; !settled; {
				body := follow.String()
				select {
				case <-follow.done:
				case <-time.After(r.quiet):
				}
				waitFor(t, time.Until(settleBy), 10*time.Millisecond, open, func() string {
					return fmt.Sprintf("step %d's follow, which went on to send %q", i, shown(follow.String()))
				})
				settled = follow.String() == body
				require.True(t, settled || time.Now().Before(settleBy), "step %d: the follow is still sending: %q", i, shown(follow.String()))
			}
		case step.Read != nil:
			status, text := k.read(t, ts.query(t, step.Read))
			require.Equal(t, cmp.Or(step.Status, http.StatusOK), status, "step %d: %s", i, shown(text))
			var want answers
			if step.Message != nil {
				want = answers{*step.Message}
			} else {
				want = step.expected(*step.Body, r.version)
			}
			require.True(t, ts.matchAny(t, want, text), "step %d: the read answered %q", i, shown(text))
		}
	}
}

// waitFor polls check until it is true, and fails the test past wait, saying
// what() it waited for. A kubelet gives no signal to wait on.
func waitFor(t *testing.T, wait, every time.Duration, check func() bool, what func() string) {
	t.Helper()
	deadline := time.After(wait)
	tick := time.NewTicker(every)
	defer tick.Stop()
	for !check() {
		select {
		case <-deadline:
			t.Fatalf("waited %v for %s", wait, what())
		case <-tick.C:
		}
	}
}

// shown is text as a failure prints it: whole, or its two ends when it is long.
func shown(text string) string {
	if len(text) <= 2000 {
		return text
	}
	return text[:1000] + " ... " + text[len(text)-1000:]
}

// logClient reads a log endpoint as it answers: a redirect is the answer, not
// followed, and an endpoint that sends no response header in time fails the read.
// An open follow's body has no deadline.
var logClient = &http.Client{
	Transport:     &http.Transport{ResponseHeaderTimeout: testutil.Timeout},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// getLog is the status and body of a GET of a log endpoint.
func getLog(t *testing.T, logURL string, q url.Values) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), testutil.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, logURL+"?"+q.Encode(), nil)
	require.NoError(t, err)
	resp, err := logClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(data)
}

// statusMessage is the message of the Status a refusal's body is.
func statusMessage(t *testing.T, body string) string {
	t.Helper()
	var st struct{ Message string }
	require.NoError(t, json.Unmarshal([]byte(body), &st), "a refusal's body is a Status: %s", shown(body))
	return st.Message
}

// followLog opens a follow of a log endpoint.
func followLog(t *testing.T, logURL string, q url.Values) *followBody {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	q.Set("follow", "true")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, logURL+"?"+q.Encode(), nil)
	require.NoError(t, err)
	resp, err := logClient.Do(req)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	return copyFollow(t, cancel, resp.Body)
}

// fakeLog is one container's log in a fake, and the log endpoint that reads it.
type fakeLog interface {
	add(line string)
	addPart(line string)
	rotate()
	restart()
	wait()
	// losePrevious deletes the previous instance's log file, so a read of it
	// answers d.
	losePrevious(d Denial)
	read(t *testing.T, q url.Values) (int, string)
	follow(t *testing.T, q url.Values) *followBody
}

// tableServer is a Server read over HTTP.
type tableServer struct {
	s      *Server
	key    string
	logURL string
}

func newTableServer(t *testing.T, row tableRow) fakeLog {
	s := New()
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return &tableServer{s: s, key: tableNamespace + "/" + row.ID + "/app", logURL: srv.URL + tableLogPath(row)}
}

func (k *tableServer) add(line string)     { k.s.Add(k.key, line) }
func (k *tableServer) addPart(line string) { k.s.AddPart(k.key, line) }
func (k *tableServer) rotate()             { k.s.Clear(k.key) }
func (k *tableServer) restart()            { k.s.Restart(k.key) }
func (k *tableServer) wait()               { k.s.Exit(k.key) }

func (k *tableServer) losePrevious(d Denial) {
	k.s.Clear(k.key + "/previous")
	k.s.SetRefusal(k.key+"/previous", &d)
}

func (k *tableServer) read(t *testing.T, q url.Values) (int, string) {
	status, body := getLog(t, k.logURL, q)
	if status != http.StatusOK {
		body = statusMessage(t, body)
	}
	return status, body
}

func (k *tableServer) follow(t *testing.T, q url.Values) *followBody {
	return followLog(t, k.logURL, q)
}

// tableBackend is a Backend read by its Get.
type tableBackend struct {
	b    *Backend
	path string
}

func newTableBackend(_ *testing.T, row tableRow) fakeLog {
	return &tableBackend{b: NewBackend(), path: tableLogPath(row)}
}

func (k *tableBackend) add(line string)     { k.b.Add(line) }
func (k *tableBackend) addPart(line string) { k.b.AddPart(line) }
func (k *tableBackend) rotate()             { k.b.Clear() }
func (k *tableBackend) restart()            { k.b.Restart() }
func (k *tableBackend) wait()               { k.b.Wait() }

// losePrevious empties the previous log and scripts d. A Backend refuses only
// by its script, so d answers the next read alone.
func (k *tableBackend) losePrevious(d Denial) {
	k.b.ClearPrevious()
	k.b.Script(Answer{Deny: &d})
}

func (k *tableBackend) read(t *testing.T, q url.Values) (int, string) {
	r, err := k.b.Get(t.Context(), k.path, q)
	if refused, ok := errors.AsType[Denial](err); ok {
		return refused.Code, refused.Message
	}
	require.NoError(t, err)
	defer r.Close()
	data, err := io.ReadAll(r)
	require.NoError(t, err)
	return http.StatusOK, string(data)
}

func (k *tableBackend) follow(t *testing.T, q url.Values) *followBody {
	ctx, cancel := context.WithCancel(t.Context())
	q.Set("follow", "true")
	r, err := k.b.Get(ctx, k.path, q)
	require.NoError(t, err)
	return copyFollow(t, cancel, r)
}

// fakeKubelet writes a row's log to a fake as containerd writes a container's
// output. It reads each stream as bufio.Reader.ReadLine does, up to a newline or
// 4 KiB at a time, and writes a message once it ends, or its first 16 KiB as a
// part once it holds more. Each record is stamped as it is written, a millisecond
// apart.
type fakeKubelet struct {
	log fakeLog
	pod string
	now time.Time
	// unread is each stream's output containerd has yet to read, and message
	// what it has read of the message it is writing.
	unread, message map[string]string
}

// readSize is the most bytes containerd reads of a stream at once.
const readSize = 4 << 10

func newFakeKubelet(log fakeLog, row tableRow) *fakeKubelet {
	k := &fakeKubelet{log: log, pod: row.ID, now: at(500 * time.Millisecond)}
	k.clear()
	return k
}

func (k *fakeKubelet) write(_ *testing.T, stream, text string) {
	k.unread[stream] += text
	for k.readOutput(stream, false) {
	}
}

// readOutput has containerd read stream's next piece: up to a "\n" or "\r\n", which
// it drops, or 4 KiB, or once the output has closed whatever is left. It is false
// when none is ready.
func (k *fakeKubelet) readOutput(stream string, closed bool) bool {
	unread := k.unread[stream]
	n := min(len(unread), readSize)
	if i := strings.IndexByte(unread[:n], '\n'); i >= 0 {
		n = i + 1
	} else if n == 0 || (n < readSize && !closed) {
		return false
	} else if n == readSize && unread[n-1] == '\r' {
		// ReadLine leaves a "\r" that fills its buffer for the next read, in case
		// a "\n" follows it.
		n--
	}
	k.unread[stream] = unread[n:]
	text, ended := strings.CutSuffix(unread[:n], "\n")
	if ended {
		text = strings.TrimSuffix(text, "\r")
	}
	message := k.message[stream] + text
	if len(message) > defaultPart {
		k.log.addPart(k.stamp(message[:defaultPart]))
		message = message[defaultPart:]
	}
	if ended {
		k.log.add(k.stamp(message))
		message = ""
	}
	k.message[stream] = message
	return true
}

// close closes the instance's output as containerd does: it reads what is left of
// each stream and writes a message with no newline yet as a part with no end. It
// closes stdout first, one of the orders containerd's two streams can close in.
func (k *fakeKubelet) close() {
	for _, stream := range []string{"stdout", "stderr"} {
		for k.readOutput(stream, true) {
		}
		if message := k.message[stream]; message != "" {
			k.log.addPart(k.stamp(message))
		}
	}
	k.clear()
}

// clear empties what containerd holds of either stream.
func (k *fakeKubelet) clear() {
	k.unread, k.message = map[string]string{}, map[string]string{}
}

// stamp is text as a record written now.
func (k *fakeKubelet) stamp(text string) string {
	k.now = k.now.Add(time.Millisecond)
	return k.now.Format(time.RFC3339Nano) + " " + text
}

func (k *fakeKubelet) nextSecond(*testing.T) {
	k.now = k.now.Truncate(time.Second).Add(1500 * time.Millisecond)
}

func (k *fakeKubelet) rotate(*testing.T) { k.log.rotate() }

func (k *fakeKubelet) restart(*testing.T) {
	k.close()
	k.log.restart()
}

func (k *fakeKubelet) wait(*testing.T) {
	k.close()
	k.log.wait()
}

func (k *fakeKubelet) losePrevious(*testing.T) {
	path := "/var/log/pods/" + tableNamespace + "_" + k.pod + "/app/0.log"
	k.log.losePrevious(Denial{Code: http.StatusOK, Late: true, Message: fmt.Sprintf("failed to try resolving symlinks in path %q: lstat %s: no such file or directory", path, path)})
}

func (k *fakeKubelet) read(t *testing.T, q url.Values) (int, string) { return k.log.read(t, q) }

func (k *fakeKubelet) follow(t *testing.T, q url.Values) *followBody { return k.log.follow(t, q) }

// followBody is a follow's body as it has arrived. done is closed once the body
// ends, and err is then how it ended. clean, when set, is applied to the body
// each time it is read.
type followBody struct {
	mu    sync.Mutex
	buf   strings.Builder
	done  chan struct{}
	err   error
	clean func(string) string
}

func (f *followBody) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.buf.Write(p)
}

func (f *followBody) String() string {
	f.mu.Lock()
	text := f.buf.String()
	f.mu.Unlock()
	if f.clean != nil {
		text = f.clean(text)
	}
	return text
}

// copyFollow copies body into a followBody until the test ends, then cancels the
// follow and closes body.
func copyFollow(t *testing.T, cancel context.CancelFunc, body io.ReadCloser) *followBody {
	f := &followBody{done: make(chan struct{})}
	go func() {
		defer close(f.done)
		_, f.err = io.Copy(f, body)
	}()
	t.Cleanup(func() {
		cancel()
		<-f.done
		body.Close()
	})
	return f
}

// times is the times a row's templates have named so far, by name.
type times map[string]string

// kubeletTime is a time as the kubelet writes it.
const kubeletTime = `\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{9}Z`

// templateToken is a template's {name}, {...}, <c*n> or <c...>.
var templateToken = regexp.MustCompile(`\{(\.\.\.|[a-z]+)\}|<(.)\*(\d+)>|<(.)\.\.\.>`)

// pattern is tmpl as a regular expression over a whole text, and the times it
// names that the row had not: the pattern's groups, in order. A template that
// names one of those twice is an error.
func (ts times) pattern(tmpl string) (*regexp.Regexp, []string, error) {
	var pattern strings.Builder
	var named []string
	last := 0
	for _, m := range templateToken.FindAllStringSubmatchIndex(tmpl, -1) {
		pattern.WriteString(regexp.QuoteMeta(tmpl[last:m[0]]))
		last = m[1]
		if m[4] >= 0 {
			text, err := repeat(tmpl[m[4]:m[5]], tmpl[m[6]:m[7]])
			if err != nil {
				return nil, nil, err
			}
			pattern.WriteString(regexp.QuoteMeta(text))
			continue
		}
		if m[8] >= 0 {
			pattern.WriteString(`(?:` + regexp.QuoteMeta(tmpl[m[8]:m[9]]) + `)*`)
			continue
		}
		switch name := tmpl[m[2]:m[3]]; {
		case name == "...":
			pattern.WriteString(`[^\n]*`)
		case ts[name] != "":
			pattern.WriteString(regexp.QuoteMeta(ts[name]))
		case slices.Contains(named, name):
			return nil, nil, fmt.Errorf("%q names a new time twice", tmpl)
		default:
			named = append(named, name)
			pattern.WriteString(`(` + kubeletTime + `)`)
		}
	}
	pattern.WriteString(regexp.QuoteMeta(tmpl[last:]))
	re, err := regexp.Compile(`\A` + pattern.String() + `\z`)
	return re, named, err
}

// match is whether text is tmpl. It records each time tmpl names that the row had
// not named.
func (ts times) match(t *testing.T, tmpl, text string) bool {
	t.Helper()
	re, named, err := ts.pattern(tmpl)
	require.NoError(t, err)
	m := re.FindStringSubmatch(text)
	if m == nil {
		return false
	}
	for i, name := range named {
		ts[name] = m[i+1]
	}
	return true
}

// matchAny is whether text is one of tmpls, recording the times the first it is
// names.
func (ts times) matchAny(t *testing.T, tmpls answers, text string) bool {
	t.Helper()
	return slices.ContainsFunc(tmpls, func(tmpl string) bool { return ts.match(t, tmpl, text) })
}

// expanded is text with each <c*n> written out and each time it names filled in.
// A <c...>, or a time the row has not named, is an error.
func (ts times) expanded(text string) (string, error) {
	var failed error
	out := templateToken.ReplaceAllStringFunc(text, func(tok string) string {
		m := templateToken.FindStringSubmatch(tok)
		switch {
		case m[2] != "":
			rep, err := repeat(m[2], m[3])
			failed = cmp.Or(failed, err)
			return rep
		case ts[m[1]] == "":
			failed = cmp.Or(failed, fmt.Errorf("%q writes a <c...> or a time the row has not named", text))
		}
		return ts[m[1]]
	})
	return out, failed
}

// expand is expanded, for a text the table's check passed.
func (ts times) expand(t *testing.T, text string) string {
	t.Helper()
	out, err := ts.expanded(text)
	require.NoError(t, err)
	return out
}

// query is the query a read of the table's container sends: with timestamps,
// and params expanded.
func (ts times) query(t *testing.T, params map[string]string) url.Values {
	t.Helper()
	q := url.Values{"container": {"app"}, "timestamps": {"true"}}
	for k, v := range params {
		q.Set(k, ts.expand(t, v))
	}
	return q
}

// repeat is n copies of c.
func repeat(c, n string) (string, error) {
	count, err := strconv.Atoi(n)
	if err != nil {
		return "", err
	}
	return strings.Repeat(c, count), nil
}

// A template matches a time only as the kubelet writes it, and the same time
// wherever it names it again; {...} is any text on one line, and <c*n> n copies
// of c.
func TestATemplateMatchesAsTheTableSays(t *testing.T) {
	t.Parallel()
	ts := times{}
	assert.False(t, ts.match(t, "{a} a\n", "2026-10-08T10:00:00.5Z a\n"), "a time with fewer digits")
	assert.True(t, ts.match(t, "{a} a\n", "2026-10-08T10:00:00.500000000Z a\n"))
	assert.Equal(t, times{"a": "2026-10-08T10:00:00.500000000Z"}, ts)

	assert.False(t, ts.match(t, "{a} b\n", "2026-10-08T10:00:01.000000000Z b\n"), "another time where a is named again")
	assert.True(t, ts.match(t, "{a} <x*3>{...}\n{b} c\n", "2026-10-08T10:00:00.500000000Z xxxyz\n2026-10-08T10:00:01.000000000Z c\n"))
	assert.False(t, ts.match(t, "{...}", "a\nb"), "{...} ends at a line's end")
	assert.True(t, ts.match(t, "<x...>end", "end"))
	assert.True(t, ts.match(t, "<x...>end", "xxend"))
	assert.False(t, ts.match(t, "<x...>end", "xyend"))
	assert.False(t, ts.match(t, "a", "a\n"), "the whole text")

	assert.Equal(t, "xxx 2026-10-08T10:00:00.500000000Z", ts.expand(t, "<x*3> {a}"))
	assert.Equal(t, url.Values{"container": {"app"}, "timestamps": {"true"}, "sinceTime": {"2026-10-08T10:00:01.000000000Z"}},
		ts.query(t, map[string]string{"sinceTime": "{b}"}))
}

// The table is refused for a key it does not have, and for a row no run could
// follow.
func TestTheTableRefusesWhatNoRunCouldFollow(t *testing.T) {
	t.Parallel()
	row := func(steps string) string { return `{"rows": [{"id": "r", "name": "n", "steps": [` + steps + `]}]}` }
	for name, data := range map[string]string{
		"a key no step has":                    row(`{"read": {}, "bdy": "a"}`),
		"a key no row has":                     `{"rows": [{"id": "r", "byhand": "why"}]}`,
		"a step that does nothing":             row(`{"stream": "stderr"}`),
		"a step that does two":                 row(`{"write": "a", "rotate": true}`),
		"a read with no answer":                row(`{"read": {}}`),
		"a read with two answers":              row(`{"read": {}, "body": "a", "message": "b"}`),
		"a body with no read":                  row(`{"write": "a", "body": "a"}`),
		"a before with no answer":              row(`{"write": "a", "before": {"1.29": "a"}}`),
		"a before for no release":              row(`{"read": {}, "body": "a", "before": {"": "a"}}`),
		"a before for no version":              row(`{"read": {}, "body": "a", "before": {"latest": "a"}}`),
		"a before for a major":                 row(`{"read": {}, "body": "a", "before": {"1": "a"}}`),
		"a before that is empty":               row(`{"read": {}, "body": "a", "before": {}}`),
		"a before of null":                     row(`{"read": {}, "body": "a", "before": null}`),
		"a before with a leading zero":         row(`{"read": {}, "body": "a", "before": {"1.029": "a"}}`),
		"a before with four numbers":           row(`{"read": {}, "body": "a", "before": {"1.29.4.1": "a"}}`),
		"two befores from one release":         row(`{"read": {}, "body": "a", "before": {"1.25.4 1.26": "a", "1.26 1.25.4": "b"}}`),
		"a before with a suffix":               row(`{"read": {}, "body": "a", "before": {"1.29oops": "a"}}`),
		"a before as a kubelet reports itself": row(`{"read": {}, "body": "a", "before": {"v1.29.3+k3s1": "a"}}`),
		"a before twice in a minor":            row(`{"read": {}, "body": "a", "before": {"1.25.3 1.25.4": "a"}}`),
		"a before that is null":                row(`{"read": {}, "body": "a", "before": {"1.29": null}}`),
		"a before with a null":                 row(`{"read": {}, "body": "a", "before": {"1.29": ["a", null]}}`),
		"a before with no answers":             row(`{"read": {}, "body": "a", "before": {"1.29": []}}`),
		"a write of nothing":                   row(`{"write": "<x*0>"}`),
		"a time only one answer names":         row(`{"read": {}, "body": "{a} x", "before": {"1.29": "x"}}, {"read": {"sinceTime": "{a}"}, "body": ""}`),
		"a before of the wrong type":           row(`{"read": {}, "body": "a", "before": {"1.29": 3}}`),
		"a before that is no map":              row(`{"read": {}, "body": "a", "before": "a"}`),
		"a time named twice":                   row(`{"read": {}, "body": "{a} {a}"}`),
		"a time no step named":                 row(`{"read": {"sinceTime": "{a}"}, "body": "a"}`),
		"a write of any number":                row(`{"write": "<x...>"}`),
		"a count too large":                    row(`{"write": "<x*99999999999999999999>"}`),
		"a count too large to read":            row(`{"read": {}, "body": "<x*99999999999999999999>"}`),
		"a row with no steps":                  `{"rows": [{"id": "r"}]}`,
		"a row by hand with steps":             `{"rows": [{"id": "r", "by_hand": "why", "steps": [{"rotate": true}]}]}`,
		"a row with no id":                     `{"rows": [{"by_hand": "why"}]}`,
		"an id used twice":                     `{"rows": [{"id": "r", "by_hand": "why"}, {"id": "r", "by_hand": "why"}]}`,
	} {
		_, err := decodeTable([]byte(data))
		assert.Error(t, err, name)
	}

	// A later step may name a time every answer of an earlier one names.
	_, err := decodeTable([]byte(row(`{"read": {}, "body": "{a}", "before": {"1.29": ["{b} {a}", "{a} x"]}}, {"read": {"sinceTime": "{a}"}, "message": "{a}"}`)))
	assert.NoError(t, err)
}

// A step's before is what a kubelet older than its releases answers, the oldest
// change first; a fake, and a kubelet at or past a release of its own minor
// version, answers as the step says.
func TestAnOlderKubeletAnswersAsBeforeSays(t *testing.T) {
	t.Parallel()
	var step tableStep
	require.NoError(t, json.Unmarshal([]byte(`{"before": {"1.29": ["either", "or"], "1.26 1.23.14 1.25.4 1.24.8": "old"}}`), &step))
	for kubelet, want := range map[string]answers{
		"v1.35.0":         {"new"},
		"v1.29.14":        {"new"},
		"v1.28.15":        {"either", "or"},
		"v1.26.0":         {"either", "or"},
		"v1.25.16":        {"either", "or"},
		"v1.25.3":         {"old"},
		"v1.24.8+k3s1":    {"either", "or"},
		"v1.25.4+build.5": {"either", "or"},
		"v1.25.4-rc.1":    {"either", "or"},
		"v1.21.14":        {"old"},
	} {
		v, err := parseVersion(kubelet)
		require.NoError(t, err)
		assert.Equal(t, want, step.expected("new", v), kubelet)
	}
	assert.Equal(t, answers{"new"}, step.expected("new", nil), "a fake")
}

// A wait polls until its check passes, and a long text is shown by its ends.
func TestAWaitPollsUntilItsCheckPasses(t *testing.T) {
	t.Parallel()
	polls := 0
	waitFor(t, testutil.Timeout, time.Millisecond, func() bool { polls++; return polls == 3 }, func() string { return "" })
	assert.Equal(t, 3, polls)
	assert.Len(t, shown(strings.Repeat("x", 5000)), 2005)
}

// A read takes a redirect as the endpoint's answer.
func TestAReadFollowsNoRedirect(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.RedirectHandler("/elsewhere", http.StatusFound))
	t.Cleanup(srv.Close)
	status, _ := getLog(t, srv.URL, url.Values{})
	assert.Equal(t, http.StatusFound, status)
}
