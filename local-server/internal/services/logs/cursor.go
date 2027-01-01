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
	"bytes"
	"cmp"
	"compress/flate"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/schemaversion"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/refusal"
)

// pageCursor is everything a continuation needs and nothing of the file: the scope,
// the window and its clock, the way the pages go, one position per container
// instance, and the view's exclusions. On the wire it is deflated, versioned JSON in
// base64url, and never expires.
type pageCursor struct {
	scope  Scope
	window resolvedWindow
	dir    logline.Direction
	// positions is the last line each instance passed, which it goes on from. One with
	// none starts at the window's edge the pages go from (startOf).
	positions map[InstanceKey]position
	// moves counts the pages in a row that passed no line, so each hands on a cursor
	// of its own.
	moves int
	// excluded is the view's exclusions, in the order of instances
	// (mergeExclusions), nil for none.
	excluded []Exclusion
	// named is each previous instance whose log a page before named as one the
	// cluster no longer serves (G22), in the order of instances, nil for none. The
	// pages after serve the file's lines of it and name it no more.
	named []InstanceKey
	// held is each instance the request's Seen names a line of, where that entry
	// counts (mergeSeen). No continuation carries it: it is what the caller holds.
	held map[InstanceKey]bool
}

// firstCursor is the cursor of req's first page at now, the page's clock: the scope,
// the window and PageFrom's direction. A bound no line can be stamped at is brought to
// the nearest moment one can.
func firstCursor(req FetchRequest, now time.Time) (pageCursor, error) {
	// Checked as sent: two bounds brought to one moment would hide a Since after its Until.
	if err := checkWindow(req.Window); err != nil {
		return pageCursor{}, err
	}
	if err := checkScopeSize(req.Scope); err != nil {
		return pageCursor{}, err
	}
	c := pageCursor{
		scope:  req.Scope,
		window: resolveWindow(req.Window, now),
		dir:    logline.Newer,
	}
	if req.PageFrom == PageFromLast {
		c.dir = logline.Older
	}
	return c, nil
}

// pageCursorVersion is the schemaVersion a page cursor's JSON carries.
const pageCursorVersion = 2

// maxCursorBytes bounds a page cursor's string and its JSON, above any cursor a page
// writes (maxScopeBytes).
const maxCursorBytes = 1 << 20

// maxMoves bounds pageCursor.moves, which counts modulo it: a count need only differ
// from the one the page was given.
const maxMoves = 1 << 20

// maxScopeBytes bounds a scope's JSON as a cursor carries it. A cursor holds its scope
// whole, and nothing else in it is unbounded: its positions, its exclusions and named are
// of instances its view reads (exclusionsIn, instancesIn), and its JSON writes a character in at most
// twice its bytes (marshalCursor). So with this a cursor a page writes always fits
// maxCursorBytes, its string and its JSON alike.
const maxScopeBytes = 256 << 10

// errScopeTooLarge refuses a scope too large for a cursor to carry.
var errScopeTooLarge = refusal.New(refusal.CodeBadScope, fmt.Sprintf("this view's scope is over %d KiB; name fewer sources, containers or filter values", maxScopeBytes>>10))

// checkScopeSize refuses a scope whose JSON, as a cursor carries it, is over
// maxScopeBytes.
func checkScopeSize(s Scope) error {
	if len(marshalCursor(scopeJSONOf(s))) > maxScopeBytes {
		return errScopeTooLarge
	}
	return nil
}

// marshalCursor is v as a cursor's JSON. Unlike json.Marshal it escapes nothing for
// HTML, which takes six bytes for one: a runtime's id or a message full of '<' would
// take a cursor past maxCursorBytes.
func marshalCursor(v any) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil { // coverage:ignore plain values always marshal
		panic(err)
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}

var (
	// errBadCursor refuses a page cursor this version did not write.
	errBadCursor = refusal.New(refusal.CodeCursorInvalid, "this is not a page cursor a page handed back")
	// errCursorVersion refuses a page cursor another version wrote.
	errCursorVersion = refusal.New(refusal.CodeCursorInvalid, "this cursor is from another version of Kubetail; read again without it")
)

// cursorJSON is a page cursor as JSON, its keys in the order written. encode writes
// every time in UTC and the positions in instance order, so one cursor has one
// string; decodeCursor takes them in any zone and order.
type cursorJSON struct {
	SchemaVersion int               `json:"schemaVersion"`
	Scope         scopeJSON         `json:"scope"`
	Window        windowJSON        `json:"window"`
	Direction     logline.Direction `json:"direction"`
	Positions     []positionJSON    `json:"positions,omitempty"`
	Moves         int               `json:"moves,omitempty"`
	Excluded      cursorExclusions  `json:"excluded,omitempty"`
	Named         cursorNamed       `json:"named,omitempty"`
}

// instanceJSON is an InstanceKey as JSON, spelled as an exclusion spells it.
type instanceJSON struct {
	Namespace     string `json:"ns"`
	PodName       string `json:"pod"`
	ContainerName string `json:"c"`
	ID            string `json:"id"`
}

// cursorExclusions is a cursor's exclusions, decoded as a cursor list
// (unmarshalCursorList).
type cursorExclusions []exclusionJSON

func (es *cursorExclusions) UnmarshalJSON(b []byte) error {
	return unmarshalCursorList((*[]exclusionJSON)(es), b)
}

// cursorNamed is a cursor's previous logs named unserved, decoded as a cursor list
// (unmarshalCursorList).
type cursorNamed []instanceJSON

func (ns *cursorNamed) UnmarshalJSON(b []byte) error {
	return unmarshalCursorList((*[]instanceJSON)(ns), b)
}

// unmarshalCursorList decodes b into list, a list a cursor carries. Each entry is taken
// only as a page spells it, so a field left out, null or out of place, which would read
// as its zero value, is a cursor no page wrote. The list is too: a null list, or a
// second one, which would replace the first, is refused. A cursor without the list has
// none.
func unmarshalCursorList[T any](list *[]T, b []byte) error {
	if *list != nil || bytes.Equal(b, []byte("null")) {
		return errBadCursor
	}
	var raws []json.RawMessage
	if err := json.Unmarshal(b, &raws); err != nil {
		return err
	}
	*list = make([]T, len(raws))
	for i, raw := range raws {
		if err := json.Unmarshal(raw, &(*list)[i]); err != nil {
			return err
		}
		if !bytes.Equal(marshalCursor((*list)[i]), raw) {
			return errBadCursor
		}
	}
	return nil
}

// scopeJSON is a Scope as JSON. It is the cursor's own shape, so a change to Scope's
// JSON leaves the cursors already handed out readable.
type scopeJSON struct {
	Sources []sourceJSON `json:"sources,omitempty"`
	Filters []filterJSON `json:"filters,omitempty"`
	Grep    string       `json:"grep,omitempty"`
}

// sourceJSON is a ScopeSource as JSON.
type sourceJSON struct {
	Namespace     string     `json:"namespace"`
	Kind          SourceKind `json:"kind"`
	Name          string     `json:"name"`
	Containers    []string   `json:"containers,omitempty"`
	AllContainers bool       `json:"allContainers,omitempty"`
	Previous      bool       `json:"previous,omitempty"`
	UID           string     `json:"uid,omitempty"`
}

// filterJSON is a ScopeFilter as JSON.
type filterJSON struct {
	Field  FilterField `json:"field"`
	Values []string    `json:"values"`
}

// windowJSON is a resolvedWindow as JSON.
type windowJSON struct {
	Since      *time.Time  `json:"since,omitempty"`
	Until      *time.Time  `json:"until,omitempty"`
	Before     paddingJSON `json:"before"`
	After      paddingJSON `json:"after"`
	ResolvedAt time.Time   `json:"resolvedAt"`
}

// paddingJSON is a Padding as JSON, its span in nanoseconds.
type paddingJSON struct {
	Lines int           `json:"lines,omitempty"`
	Span  time.Duration `json:"span,omitempty"`
}

// positionJSON is a position as JSON: its line, or with AtCut a place that is no line
// (position.atCut), the line's sum and the hole owed. The ordinal is a pointer so a
// cursor that leaves it out is refused, not read as 0.
type positionJSON struct {
	Namespace   string    `json:"namespace"`
	Pod         string    `json:"pod"`
	Container   string    `json:"container"`
	ContainerID string    `json:"containerID"`
	Time        time.Time `json:"time"`
	Ordinal     *int      `json:"ordinal"`
	Sum         *uint32   `json:"sum,omitempty"`
	AtCut       bool      `json:"atCut,omitempty"`
	Hole        *holeJSON `json:"hole,omitempty"`
}

// holeJSON is a position's hole as JSON.
type holeJSON struct {
	After  time.Time `json:"after"`
	Before time.Time `json:"before"`
}

// deflaters reuses flate writers: each holds several hundred KB of state, and a page
// encodes up to three cursors.
var deflaters = sync.Pool{New: func() any {
	w, _ := flate.NewWriter(nil, flate.BestCompression) // a valid level never fails
	return w
}}

// decodeCursor is the page cursor s encodes. A cursor of another version, or any
// string this version did not write, is cursor-invalid, and the viewer reloads. Its
// scope is not checked here: the page resolves it, and keeps that refusal's code.
func decodeCursor(s string) (pageCursor, error) {
	if len(s) > maxCursorBytes {
		return pageCursor{}, errBadCursor
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return pageCursor{}, errBadCursor
	}
	// The inflate stops at the end of the deflated stream: a byte past it is one no
	// page wrote.
	compressed := bytes.NewReader(b)
	raw, err := io.ReadAll(io.LimitReader(flate.NewReader(compressed), maxCursorBytes+1))
	if err != nil || len(raw) > maxCursorBytes || compressed.Len() > 0 {
		return pageCursor{}, errBadCursor
	}
	// The stamp is read alone, so another version's fields refuse it as that. It is 0
	// for anything but one JSON object that carries a stamp.
	switch schemaversion.Of(raw) {
	case 0:
		return pageCursor{}, errBadCursor
	case pageCursorVersion:
	default:
		return pageCursor{}, errCursorVersion
	}
	var j cursorJSON
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&j); err != nil {
		return pageCursor{}, errBadCursor
	}
	return j.cursor()
}

// cursor is the page cursor j spells, checked: a cursor no page writes is
// cursor-invalid.
func (j cursorJSON) cursor() (pageCursor, error) {
	w := Window{
		Since: inUTC(j.Window.Since), Until: inUTC(j.Window.Until),
		Before: Padding(j.Window.Before), After: Padding(j.Window.After),
	}
	// Every time is checked in bounds: a time past year 9999 in UTC would not marshal
	// again, and the file holds none outside them.
	rw := resolvedWindow{Window: w, resolvedAt: j.Window.ResolvedAt.UTC()}
	switch {
	case j.Direction != logline.Newer && j.Direction != logline.Older,
		!inBounds(&j.Window.ResolvedAt),
		!inBounds(w.Since), !inBounds(w.Until),
		checkWindow(w) != nil,
		sincePastClock(w, rw.resolvedAt),
		j.Moves < 0 || j.Moves >= maxMoves:
		return pageCursor{}, errBadCursor
	}
	// A scope only firstCursor checked could still grow past maxScopeBytes as JSON
	// marshals it again, escaping what the cursor spelled plainly.
	scope := j.Scope.scope()
	if checkScopeSize(scope) != nil {
		return pageCursor{}, errBadCursor
	}
	c := pageCursor{
		scope:  scope,
		window: rw,
		dir:    j.Direction,
		moves:  j.Moves,
	}
	if len(j.Positions) > 0 {
		c.positions = make(map[InstanceKey]position, len(j.Positions))
	}
	for _, pj := range j.Positions {
		if pj.Ordinal == nil || !inBounds(&pj.Time) || !rw.holds(pj.Time) || pj.Hole != nil && !validHole(*pj.Hole) {
			return pageCursor{}, errBadCursor
		}
		p := position{
			Namespace: pj.Namespace, PodName: pj.Pod, ContainerName: pj.Container,
			ContainerID: pj.ContainerID, Timestamp: pj.Time.UTC(), Ordinal: *pj.Ordinal,
		}
		key := InstanceKey{ContainerKey: p.ContainerKey, ContainerID: p.ContainerID}
		_, twice := c.positions[key]
		named := p.IsLine() && !pj.AtCut || pj.AtCut && isCutPlace(p.Cursor)
		// A cut names no line to sum.
		cutFits := !pj.AtCut || pj.Sum == nil
		if !named || !cutFits || twice {
			return pageCursor{}, errBadCursor
		}
		p.atCut, p.sum = pj.AtCut, pj.Sum
		if pj.Hole != nil {
			p.hole = &logline.Gap{After: pj.Hole.After.UTC(), Before: pj.Hole.Before.UTC()}
		}
		c.positions[key] = p
	}
	excluded := make([]Exclusion, len(j.Excluded))
	for i, ej := range j.Excluded {
		e, err := ej.exclusion()
		if err != nil {
			return pageCursor{}, errBadCursor
		}
		excluded[i] = e
	}
	// Sorted on the way in, so a cursor written in another order encodes to the one
	// string; an instance excluded twice is a cursor no page wrote.
	c.excluded = mergeExclusions(excluded, nil)
	if len(c.excluded) < len(excluded) {
		return pageCursor{}, errBadCursor
	}
	for _, ij := range j.Named {
		if !validContainerName(ij.Namespace, ij.PodName, ij.ContainerName) || !logline.ValidContainerID(ij.ID) {
			return pageCursor{}, errBadCursor
		}
		c.named = append(c.named, InstanceKey{
			Namespace: ij.Namespace, PodName: ij.PodName, ContainerName: ij.ContainerName,
			ContainerID: ij.ID,
		})
	}
	// Sorted on the way in too; an instance named twice is a cursor no page wrote.
	n := len(c.named)
	c.named = mergeInstances(c.named, nil)
	if len(c.named) < n {
		return pageCursor{}, errBadCursor
	}
	return c, nil
}

// encode is c on the wire: its JSON, deflated, base64url with no padding. One window
// named in two time zones encodes to one string.
func (c pageCursor) encode() string {
	raw := c.json()
	var b bytes.Buffer
	fw := deflaters.Get().(*flate.Writer)
	defer deflaters.Put(fw)
	fw.Reset(&b)
	_, _ = fw.Write(raw) // a bytes.Buffer never fails
	_ = fw.Close()
	return base64.RawURLEncoding.EncodeToString(b.Bytes())
}

// json is c as the JSON encode deflates.
func (c pageCursor) json() []byte {
	w := c.window
	j := cursorJSON{
		SchemaVersion: pageCursorVersion, Scope: scopeJSONOf(c.scope), Direction: c.dir,
		Window: windowJSON{
			Since: inUTC(w.Since), Until: inUTC(w.Until),
			Before: paddingJSON(w.Before), After: paddingJSON(w.After),
			ResolvedAt: w.resolvedAt.UTC(),
		},
		Moves: c.moves,
	}
	keys := slices.SortedFunc(maps.Keys(c.positions), compareInstances)
	for _, key := range keys {
		p := c.positions[key]
		pj := positionJSON{
			Namespace: p.Namespace, Pod: p.PodName, Container: p.ContainerName,
			ContainerID: p.ContainerID, Time: p.Timestamp.UTC(), Ordinal: new(p.Ordinal),
			Sum: p.sum, AtCut: p.atCut,
		}
		if p.hole != nil {
			pj.Hole = &holeJSON{After: p.hole.After.UTC(), Before: p.hole.Before.UTC()}
		}
		j.Positions = append(j.Positions, pj)
	}
	for _, e := range c.excluded {
		j.Excluded = append(j.Excluded, exclusionJSONOf(e))
	}
	for _, key := range c.named {
		j.Named = append(j.Named, instanceJSON{Namespace: key.Namespace, PodName: key.PodName, ContainerName: key.ContainerName, ID: key.ContainerID})
	}
	return marshalCursor(j)
}

// scopeJSONOf is s as a cursor carries it.
func scopeJSONOf(s Scope) scopeJSON {
	j := scopeJSON{Grep: s.Grep}
	for _, src := range s.Sources {
		j.Sources = append(j.Sources, sourceJSON(src))
	}
	for _, f := range s.Filters {
		j.Filters = append(j.Filters, filterJSON(f))
	}
	return j
}

// scope is the Scope j spells.
func (j scopeJSON) scope() Scope {
	s := Scope{Grep: j.Grep}
	for _, src := range j.Sources {
		s.Sources = append(s.Sources, ScopeSource(src))
	}
	for _, f := range j.Filters {
		s.Filters = append(s.Filters, ScopeFilter(f))
	}
	return s
}

// compareInstances orders two instances by namespace, pod, container, then the
// runtime's id.
func compareInstances(a, b InstanceKey) int {
	return cmp.Or(logline.CompareNames(a.ContainerKey, b.ContainerKey), cmp.Compare(a.ContainerID, b.ContainerID))
}

// mergeInstances is the union of a and b, each instance once, in the order of
// instances, nil for none.
func mergeInstances(a, b []InstanceKey) []InstanceKey {
	out := slices.Concat(a, b)
	slices.SortFunc(out, compareInstances)
	return slices.Compact(out)
}

// withNamed is page with named added to each of its cursors' previous logs named
// unserved.
func withNamed(page Page, named []InstanceKey) Page {
	return Page{Prev: addNamed(page.Prev, named), Next: addNamed(page.Next, named), Follow: addNamed(page.Follow, named)}
}

// addNamed is the cursor token encodes with named added to its previous logs named
// unserved, nil for nil.
func addNamed(token *string, named []InstanceKey) *string {
	if token == nil {
		return nil
	}
	c, err := decodeCursor(*token)
	if err != nil { // coverage:ignore a page's own cursor decodes
		return token
	}
	c.named = mergeInstances(c.named, named)
	return new(c.encode())
}

// instancesIn is those of keys that one of streams reads.
func instancesIn(keys []InstanceKey, streams []stream) []InstanceKey {
	var out []InstanceKey
	for _, key := range keys {
		if slices.ContainsFunc(streams, func(st stream) bool { return keyOf(st) == key }) {
			out = append(out, key)
		}
	}
	return out
}

// inUTC is t in UTC, nil for nil.
func inUTC(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	return new(t.UTC())
}

// inBounds is whether t, nil for open, is a moment a line can be stamped at.
func inBounds(t *time.Time) bool {
	return t == nil || !t.Before(minBound) && !t.After(maxBound)
}

// validHole is whether h is a hole a reader can owe: both edges in bounds, in order.
func validHole(h holeJSON) bool {
	return inBounds(&h.After) && inBounds(&h.Before) && !h.Before.Before(h.After)
}

// isCutPlace is whether c is a place a page writes that is no line (position.atCut):
// at its timestamp, before every line or past every line, never between two. At the
// first moment a line can be stamped at, the place before every line going newer is
// before ordinal 0 (logstore.StartOf).
func isCutPlace(c logline.Cursor) bool {
	first := c.Ordinal == -1 && c.Timestamp.Equal(logline.MinTime)
	if c.Ordinal != 0 && c.Ordinal != math.MaxInt && !first {
		return false
	}
	c.Ordinal = 0
	return c.IsLine()
}
