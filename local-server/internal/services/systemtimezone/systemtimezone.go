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

// Package systemtimezone reads the machine's time zone and tells its listeners
// when it changes. It imports nothing else of Local-Server's, so it can move
// when another component needs it.
package systemtimezone

import (
	"context"
	"log/slog"
	"sync"
	"time"
	// A Windows machine has no zone database, and LoadLocation needs one.
	_ "time/tzdata"

	"github.com/amorey/gochan/broadcast"
)

// hubCapacity is how many changes a listener may fall behind before it skips
// the oldest.
const hubCapacity = 2

// Zone is the machine's time zone.
type Zone struct {
	// Name is the zone's IANA name, "" when nothing on the machine names it.
	Name string
	// Location is the zone, never nil.
	Location *time.Location
	// source is what the zone was read from: it differs when the zone does.
	source string
}

// Reader reads the machine's zone afresh on each call, and watches the OS for
// a change of it.
type Reader struct {
	readZone func() Zone
	// watch starts the OS's notification of a change, which signals on the
	// channel it returns until its stop. The channel never closes.
	watch func() (<-chan struct{}, func(), error)

	hub *broadcast.Hub[Zone]
	tx  *broadcast.Sender[Zone]

	mu sync.Mutex
	// lastSource is the source of the zone last read, by any caller; hasRead
	// is whether there has been a read.
	lastSource string
	hasRead    bool
}

// New returns a reader of this machine's zone. It watches nothing until Start.
func New() *Reader {
	return newReader(readMachineZone, watchMachineZone)
}

// newReader is New over a stand-in for the machine.
func newReader(read func() Zone, watch func() (<-chan struct{}, func(), error)) *Reader {
	hub := broadcast.New[Zone](hubCapacity)
	return &Reader{readZone: read, watch: watch, hub: hub, tx: hub.Sender()}
}

// Zone reads the machine's zone now, and notifies the listeners when it
// changed since the last read. Every read counts, so a zone a caller was told
// cannot change back unnoticed.
func (r *Reader) Zone() Zone {
	r.mu.Lock()
	defer r.mu.Unlock()
	z := r.readZone()
	if r.hasRead && z.source != r.lastSource {
		_ = r.tx.Send(z)
	}
	r.lastSource, r.hasRead = z.source, true
	return z
}

// ListenForChanges returns a channel that receives the zone once per change,
// and its cancel, which is required. A listener more than hubCapacity changes
// behind skips the older ones, never the latest.
func (r *Reader) ListenForChanges() (<-chan Zone, func()) {
	rx := r.hub.Receiver()
	return rx.Chan(), rx.Close
}

// Reread reads the zone, as Zone does, for its notice alone. The app calls it
// on each poke, since a watch can miss a change made while the machine slept.
func (r *Reader) Reread() {
	r.Zone()
}

// Start watches the OS for a change of zone, and returns the stop that ends
// the watch and waits for it, bounded by its own context. A watch the OS
// refuses is logged: the zone is then read again on Reread alone.
func (r *Reader) Start(context.Context) (func(context.Context) error, error) {
	// The watch starts before the first read, so a change between the two is
	// read again rather than lost.
	changes, stopWatch, err := r.watch()
	if err != nil {
		slog.Info("system time zone watch unavailable, reading it again on pokes only", "err", err)
		stopWatch = func() {}
	}
	r.Reread()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer stopWatch()
		for {
			select {
			case <-ctx.Done():
				return
			case <-changes:
				r.Reread()
			}
		}
	}()
	return func(stopCtx context.Context) error {
		cancel()
		select {
		case <-done:
			return nil
		case <-stopCtx.Done(): // coverage:ignore the loop returns as soon as cancel runs
			return stopCtx.Err()
		}
	}, nil
}

// Close ends every listener's channel. Call it after Start's stop.
func (r *Reader) Close() error {
	r.hub.Close()
	return nil
}

// signal sends on ch unless a signal already waits there.
func signal(ch chan<- struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}
