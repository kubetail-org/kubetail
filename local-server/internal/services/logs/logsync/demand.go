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
	"hash/crc32"

	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logstore"
)

// PassedLine is a line a reader has passed: its position, and with HasSum the checksum
// of its message as the file stores it. The sum tells the line from another that has
// taken its position since. Two messages with one sum pass for the same line.
type PassedLine struct {
	Pos    logstore.Pos
	Sum    uint32
	HasSum bool
}

// PassedLineOf is l as a reader passes it, with the sum of its message as the file
// stores it.
func PassedLineOf(l logstore.Line) PassedLine {
	return PassedLine{Pos: l.Pos, Sum: sum(l.Message), HasSum: true}
}

// sum is the checksum a PassedLine carries of message.
func sum(message string) uint32 { return crc32.ChecksumIEEE([]byte(message)) }

// Demand asks a syncer to read one gap of its instance's log: "read this gap, from
// here, this way".
type Demand struct {
	// At is the place in the gap the reader stands at, and Dir the way it reads on.
	At  logstore.Pos
	Dir logline.Direction
	// From is the line the reader goes on from, nil when it started at no line. A read
	// joins by its sum where the file no longer holds the line.
	From *PassedLine
	// Far is the reader's far bound, nil with none. A read never asks for a line past
	// it, though the chunk that ended the reader's gap may be gone when the read runs.
	Far *logstore.Pos
	// Want is the kept lines the reader still needs, and Keep its test of a line: a
	// backward read sizes its windows from them, and reads on until the file holds
	// Want kept lines past At, plus one.
	Want int
	Keep func(ts int64, message string) bool
	// Pad is the counted padding the reader moves into, nil with none. A forward read
	// stops once it has written the padding's lines too. A backward read reads by
	// window, whatever the padding.
	Pad *PadCount
	// Up is the saved line a backward read links its first window up to, nil with
	// none: the line just past the gap, where a read proved the stretch from At to it
	// empty. A first page's read going newer proves it for the one going older from the
	// same place (G3), and an earlier try for the empty windows it read below the line.
	// A read links up only while the line is the gap's newer edge.
	Up *logstore.Pos
	// Saved, where set, is called on the read's goroutine after each batch of lines the
	// demand's own read writes: a try that saves a line has worked, though the demand
	// may still be reading or fail later. A demand answered from the follow's stretch
	// writes nothing of its own.
	Saved func()
}

// saved tells d's caller that its read wrote f (Saved), where f holds a line.
func (d Demand) saved(f logstore.Fill) {
	if d.Saved != nil && len(f.Lines) > 0 {
		d.Saved()
	}
}

// PadCount is a counted padding a reader moves into: Beyond is whether a line stamped
// ts lies in it, and Left the lines of it the reader still needs.
type PadCount struct {
	Beyond func(ts int64) bool
	Left   int
}

// less is p with n fewer lines left, nil for no padding.
func (p *PadCount) less(n int) *PadCount {
	if p == nil {
		return nil
	}
	return &PadCount{Beyond: p.Beyond, Left: max(p.Left-n, 0)}
}

// Ending is how a demand ended.
type Ending int

const (
	// Covered is the file holding the gap up to an edge: the reader walks again.
	Covered Ending = iota
	// Live is the demand standing at the live end: the follow is connected, has saved
	// every line it received, and nothing newer is known.
	Live
	// Cut is the read stopping at an edge it reports, a limit or a loud second, and
	// going no further for this demand.
	Cut
	// Ended is the instance giving no more this way, for a reason that is an answer:
	// the pod is gone, a 403, a previous log the node removed.
	Ended
	// Failed is the read failing with its tries spent.
	Failed
	// Replaced is the mirror no longer showing the instance where the read asked for
	// it: it restarted, or its pod was created again under its name. What was written
	// stays, up to Edge. It is not an end: the page is cut at Edge, so the next page
	// resolves the instances again and reads both (G20).
	Replaced
)

// Outcome is how a demand ended, and what its read proved that the file cannot hold.
type Outcome struct {
	Ending Ending
	// Edge is where a Cut, a Failed or a Replaced read stopped, or an Ended one that
	// wrote lines first: the last place it proved, nil when it proved none, as when a
	// restart came before its first write. Forward, every line up to it is saved;
	// backward, every line from it on. A loud second's edge is the one exception: it
	// lies past the lines the read left of that second.
	Edge *logstore.Pos
	// Proved is the ranges the read proved empty, oldest first, and with them the
	// stretch of a loud second a Cut read left unread. The walk that follows the demand
	// crosses them, once, and nothing writes them to the file.
	Proved []Proved
	// Cause is why a Cut, an Ended or a Failed demand stopped. It carries a
	// refusal.Code where one applies (too-loud, denied, read-failed,
	// stream-skipped).
	Cause error
	// Stale is a Failed read whose status, one under 500, does not answer for the
	// instance: its container waits to start again, a restart moved it under the GET,
	// or the mirror could not say. A caller that would exclude the instance for the
	// status resolves it again first.
	Stale bool
}

// Proved is a range of an instance's log the walk after a read may cross, From and
// To both included: one the read proved holds no line, or the stretch of a loud second
// it left unread. No chunk records it: a chunk starts and ends at a line. Lost is the
// lines that lay there rotated away, with the line the read went on from: the walk
// crosses the range with a hole.
type Proved struct {
	From, To logstore.Pos
	Lost     bool
}

// cutAt is a read cut at edge, for cause. It takes edge as a value: every cut has one.
func cutAt(edge logstore.Pos, cause error) Outcome {
	return Outcome{Ending: Cut, Edge: &edge, Cause: cause}
}

// replacedAt is a read whose instance moved, stopped at edge: nil where it proved no
// place.
func replacedAt(edge *logstore.Pos) Outcome {
	return Outcome{Ending: Replaced, Edge: edge}
}

// prove adds the range from from to to, both included, to what the walk after o's
// read may cross. A range that holds no place adds nothing.
func (o *Outcome) prove(from, to logstore.Pos) {
	if from.Compare(to) <= 0 {
		o.Proved = append(o.Proved, Proved{From: from, To: to})
	}
}

// proveLost adds the range from from to to as prove does, its lines rotated away.
func (o *Outcome) proveLost(from, to logstore.Pos) {
	if from.Compare(to) <= 0 {
		o.Proved = append(o.Proved, Proved{From: from, To: to, Lost: true})
	}
}
