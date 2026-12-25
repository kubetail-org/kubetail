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
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	set "github.com/deckarep/golang-set/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	k8shelpersmock "github.com/kubetail-org/kubetail/libs/go-common/k8shelpers/mock"
)

func reconnectTestPod(containerName, containerID string, running bool) *corev1.Pod {
	state := corev1.ContainerState{}
	if running {
		state.Running = &corev1.ContainerStateRunning{}
	} else {
		state.Terminated = &corev1.ContainerStateTerminated{}
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "pod-1", Namespace: "ns"},
		Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{{
				Name:        containerName,
				ContainerID: containerID,
				State:       state,
			}},
		},
	}
}

// scriptedPodLog serves a follow request from a test-provided function and
// records every PodLogOptions it receives.
type scriptedPodLog struct {
	mu          sync.Mutex
	followReqs  []corev1.PodLogOptions
	followCount int
	onFollow    func(call int, opts *corev1.PodLogOptions) ([]byte, error)
}

func (f *scriptedPodLog) clientset(pod *corev1.Pod) *fake.Clientset {
	cs := fake.NewClientset(pod)
	cs.PrependReactor("get", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		ga, ok := action.(k8stesting.GenericAction)
		if !ok || action.GetSubresource() != "log" {
			return false, nil, nil
		}
		opts := ga.GetValue().(*corev1.PodLogOptions)
		if !opts.Follow {
			return true, &runtime.Unknown{Raw: nil}, nil
		}

		f.mu.Lock()
		f.followCount++
		call := f.followCount
		f.followReqs = append(f.followReqs, *opts)
		fn := f.onFollow
		f.mu.Unlock()

		if fn == nil {
			return true, &runtime.Unknown{Raw: nil}, nil
		}
		body, err := fn(call, opts)
		if err != nil {
			return true, nil, err
		}
		return true, &runtime.Unknown{Raw: body}, nil
	})
	return cs
}

func (f *scriptedPodLog) requests() []corev1.PodLogOptions {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.followReqs)
}

func encodeLogRecords(records []LogRecord) []byte {
	var b strings.Builder
	for _, r := range records {
		fmt.Fprintf(&b, "%s %s\n", r.Timestamp.Format(time.RFC3339Nano), r.Message)
	}
	return []byte(b.String())
}

func filteredSince(records []LogRecord, since *metav1.Time) []LogRecord {
	if since == nil {
		return records
	}
	truncated := since.Truncate(time.Second)
	out := make([]LogRecord, 0, len(records))
	for _, r := range records {
		if !r.Timestamp.Before(truncated) {
			out = append(out, r)
		}
	}
	return out
}

func newReconnectTestStream(t *testing.T, sourceWatcher SourceWatcher, opts ...Option) *stream {
	t.Helper()
	cm := &k8shelpersmock.MockConnectionManager{}
	cm.On("GetOrCreateClientset", mock.Anything).Return(&fake.Clientset{}, nil)
	cm.On("GetDefaultNamespace", mock.Anything).Return("default")

	stream, err := NewStream(t.Context(), cm, []string{}, opts...)
	require.NoError(t, err)
	stream.sw = sourceWatcher
	return stream
}

func startReconnectTestStream(t *testing.T, stream *stream) {
	t.Helper()
	require.NoError(t, stream.Start(context.Background()))
}

func waitForMessages(t *testing.T, stream *stream, n int, timeout time.Duration) []LogRecord {
	t.Helper()
	records := make([]LogRecord, 0, n)
	deadline := time.After(timeout)
	for len(records) < n {
		select {
		case r, ok := <-stream.Records():
			if !ok {
				t.Fatalf("stream closed after %d records (%v), error: %v", len(records), recordMessages(records), stream.Err())
			}
			records = append(records, r)
		case <-deadline:
			t.Fatalf("timed out after %d/%d records (%v)", len(records), n, recordMessages(records))
		}
	}
	return records
}

func TestStreamFollowReconnectsRunningContainer(t *testing.T) {
	source := LogSource{Namespace: "ns", PodName: "pod-1", ContainerName: "app", ContainerID: "containerd://abc"}
	base := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	line0 := LogRecord{Source: source, Timestamp: base.Add(1 * time.Second), Message: "line 0"}
	line1 := LogRecord{Source: source, Timestamp: base.Add(1*time.Second + 500*time.Millisecond), Message: "line 1"}

	logs := []LogRecord{line0}
	fl := &scriptedPodLog{}
	fl.onFollow = func(call int, opts *corev1.PodLogOptions) ([]byte, error) {
		if call == 1 {
			// The first connection delivers line 0, then closes cleanly.
			logs = append(logs, line1)
			return encodeLogRecords([]LogRecord{line0}), nil
		}
		// The reconnect replays from the last timestamp (second precision),
		// so line 0 is returned again along with the new line.
		return encodeLogRecords(filteredSince(logs, opts.SinceTime)), nil
	}

	sw := &mockSourceWatcher{}
	sw.On("Start", mock.Anything).Return(nil)
	sw.On("Set").Return(set.NewSet(source))
	sw.On("Subscribe", mock.Anything, mock.Anything).Return()

	stream := newReconnectTestStream(t, sw, WithAll(), WithFollow(true), WithLogFetcher(NewKubeLogFetcher(fl.clientset(reconnectTestPod("app", "containerd://abc", true)))))
	defer stream.Close()
	startReconnectTestStream(t, stream)

	records := waitForMessages(t, stream, 2, 3*time.Second)
	assert.Equal(t, []string{"line 0", "line 1"}, recordMessages(records))
	assert.NoError(t, stream.Err())

	// Give a possible extra reconnect a moment to reveal duplicates.
	time.Sleep(50 * time.Millisecond)
	select {
	case r := <-stream.Records():
		t.Fatalf("unexpected extra record: %q", r.Message)
	default:
	}

	reqs := fl.requests()
	require.GreaterOrEqual(t, len(reqs), 2)
	assert.True(t, reqs[0].Follow)
	assert.NotNil(t, reqs[0].TailLines)
	assert.Equal(t, int64(0), *reqs[0].TailLines)
	require.NotNil(t, reqs[1].SinceTime)
	assert.True(t, line0.Timestamp.Equal(reqs[1].SinceTime.Time))
}

// reconnectTestFetcher serves one scripted channel per StreamForward call for
// each source. It reports every container as running.
type reconnectTestFetcher struct {
	mu      sync.Mutex
	calls   map[LogSource]int
	streams map[LogSource]map[int]<-chan LogRecord
	checks  map[LogSource]bool
}

func (f *reconnectTestFetcher) IsContainerRunning(_ context.Context, source LogSource) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if running, ok := f.checks[source]; ok {
		return running, nil
	}
	return true, nil
}

func (f *reconnectTestFetcher) StreamForward(_ context.Context, source LogSource, _ FetcherOptions) (<-chan LogRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls == nil {
		f.calls = map[LogSource]int{}
	}
	f.calls[source]++
	call := f.calls[source]
	if f.streams[source] != nil {
		if ch, ok := f.streams[source][call]; ok {
			return ch, nil
		}
	}
	ch := make(chan LogRecord)
	close(ch)
	return ch, nil
}

func (f *reconnectTestFetcher) StreamBackward(_ context.Context, _ LogSource, _ FetcherOptions) (<-chan LogRecord, error) {
	ch := make(chan LogRecord)
	close(ch)
	return ch, nil
}

func closedChannel(records ...LogRecord) <-chan LogRecord {
	ch := make(chan LogRecord, len(records))
	for _, r := range records {
		ch <- r
	}
	close(ch)
	return ch
}

func TestStreamFollowBrokenConnectionKeepsOtherContainers(t *testing.T) {
	sourceA := LogSource{Namespace: "ns", PodName: "pod-a", ContainerName: "app"}
	sourceB := LogSource{Namespace: "ns", PodName: "pod-b", ContainerName: "app"}
	base := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)

	a0 := LogRecord{Source: sourceA, Timestamp: base.Add(1 * time.Second), Message: "a-0"}
	a1 := LogRecord{Source: sourceA, Timestamp: base.Add(3 * time.Second), Message: "a-1"}
	b0 := LogRecord{Source: sourceB, Timestamp: base.Add(2 * time.Second), Message: "b-0"}

	chA1 := make(chan LogRecord, 2)
	chA1 <- a0
	chA1 <- LogRecord{Source: sourceA, err: io.ErrUnexpectedEOF}
	close(chA1)

	chB := make(chan LogRecord, 1)
	chB <- b0

	fetcher := &reconnectTestFetcher{
		streams: map[LogSource]map[int]<-chan LogRecord{
			sourceA: {1: chA1, 2: closedChannel(a1)},
			sourceB: {1: chB},
		},
	}

	sw := &mockSourceWatcher{}
	sw.On("Start", mock.Anything).Return(nil)
	sw.On("Set").Return(set.NewSet[LogSource]())

	stream := newReconnectTestStream(t, sw, WithFollow(true), WithLogFetcher(fetcher))
	defer stream.Close()
	startReconnectTestStream(t, stream)

	stream.handleSourceAdd(sourceA)
	stream.handleSourceAdd(sourceB)

	records := waitForMessages(t, stream, 3, 3*time.Second)
	assert.ElementsMatch(t, []string{"a-0", "a-1", "b-0"}, recordMessages(records))
	assert.NoError(t, stream.Err())
}

func TestStreamFollowDoesNotReconnectFinishedContainer(t *testing.T) {
	source := LogSource{Namespace: "ns", PodName: "pod-1", ContainerName: "app", ContainerID: "containerd://abc"}
	base := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	line0 := LogRecord{Source: source, Timestamp: base, Message: "line 0"}

	fl := &scriptedPodLog{}
	fl.onFollow = func(call int, opts *corev1.PodLogOptions) ([]byte, error) {
		return encodeLogRecords([]LogRecord{line0}), nil
	}

	sw := &mockSourceWatcher{}
	sw.On("Start", mock.Anything).Return(nil)
	sw.On("Set").Return(set.NewSet(source))
	sw.On("Subscribe", mock.Anything, mock.Anything).Return()

	stream := newReconnectTestStream(t, sw, WithAll(), WithFollow(true), WithLogFetcher(NewKubeLogFetcher(fl.clientset(reconnectTestPod("app", "containerd://abc", false)))))
	defer stream.Close()
	startReconnectTestStream(t, stream)

	records := waitForMessages(t, stream, 1, 3*time.Second)
	assert.Equal(t, []string{"line 0"}, recordMessages(records))
	assert.NoError(t, stream.Err())

	time.Sleep(100 * time.Millisecond)
	assert.Len(t, fl.requests(), 1)
}

func TestStreamCloseDuringReconnectStopsGoroutines(t *testing.T) {
	source := LogSource{Namespace: "ns", PodName: "pod-1", ContainerName: "app", ContainerID: "containerd://abc"}
	base := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	line0 := LogRecord{Source: source, Timestamp: base, Message: "line 0"}

	fl := &scriptedPodLog{}
	fl.onFollow = func(call int, opts *corev1.PodLogOptions) ([]byte, error) {
		if call == 1 {
			return encodeLogRecords([]LogRecord{line0}), nil
		}
		return nil, io.ErrUnexpectedEOF
	}

	sw := &mockSourceWatcher{}
	sw.On("Start", mock.Anything).Return(nil)
	sw.On("Set").Return(set.NewSet(source))
	sw.On("Subscribe", mock.Anything, mock.Anything).Return()

	stream := newReconnectTestStream(t, sw, WithAll(), WithFollow(true), WithLogFetcher(NewKubeLogFetcher(fl.clientset(reconnectTestPod("app", "containerd://abc", true)))))
	startReconnectTestStream(t, stream)

	records := waitForMessages(t, stream, 1, 3*time.Second)
	assert.Equal(t, []string{"line 0"}, recordMessages(records))

	// Let at least one retry start, then close while it is retrying.
	require.Eventually(t, func() bool { return len(fl.requests()) >= 2 }, time.Second, 5*time.Millisecond)
	stream.Close()

	done := make(chan struct{})
	go func() {
		stream.futureWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("follow goroutines still running after Close")
	}
}

func TestStreamFollowStopsOnForbiddenReconnect(t *testing.T) {
	source := LogSource{Namespace: "ns", PodName: "pod-1", ContainerName: "app", ContainerID: "containerd://abc"}
	base := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	line0 := LogRecord{Source: source, Timestamp: base, Message: "line 0"}

	fl := &scriptedPodLog{}
	fl.onFollow = func(call int, opts *corev1.PodLogOptions) ([]byte, error) {
		if call == 1 {
			return encodeLogRecords([]LogRecord{line0}), nil
		}
		return nil, apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "pod-1", errors.New("denied"))
	}

	sw := &mockSourceWatcher{}
	sw.On("Start", mock.Anything).Return(nil)
	sw.On("Set").Return(set.NewSet(source))
	sw.On("Subscribe", mock.Anything, mock.Anything).Return()

	stream := newReconnectTestStream(t, sw, WithAll(), WithFollow(true), WithLogFetcher(NewKubeLogFetcher(fl.clientset(reconnectTestPod("app", "containerd://abc", true)))))
	defer stream.Close()
	startReconnectTestStream(t, stream)

	records := waitForMessages(t, stream, 1, 3*time.Second)
	assert.Equal(t, []string{"line 0"}, recordMessages(records))

	require.Eventually(t, func() bool {
		return stream.Err() != nil
	}, time.Second, 5*time.Millisecond)
	assert.ErrorContains(t, stream.Err(), "forbidden")
	assert.Len(t, fl.requests(), 2)
}
