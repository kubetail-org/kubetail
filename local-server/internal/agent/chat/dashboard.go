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

// The View section's dashboard part: the page, scope, tab and filter the user's
// dashboard showed as they sent, and the object open in its detail, so the model
// can resolve "this pod" or "these". The kind and the object are what the chat's
// cluster's cache holds, never what the webview spells.
package chat

import (
	"context"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/apimeta"
	"github.com/kubetail-org/kubetail/local-server/internal/services/logs/logline"
)

// DashboardPage is a dashboard page, spelled as the wire spells it.
type DashboardPage string

const (
	DashboardPageOverview DashboardPage = "OVERVIEW"
	DashboardPageEvents   DashboardPage = "EVENTS"
	DashboardPageKind     DashboardPage = "KIND"
)

// DashboardStatusTab is a KIND page's status tab, spelled as the wire spells it.
type DashboardStatusTab string

const (
	DashboardStatusAll     DashboardStatusTab = "ALL"
	DashboardStatusOK      DashboardStatusTab = "OK"
	DashboardStatusFailing DashboardStatusTab = "FAILING"
	DashboardStatusPending DashboardStatusTab = "PENDING"
	DashboardStatusPaused  DashboardStatusTab = "PAUSED"
)

// DashboardContext is what the user's dashboard shows as they send. View is nil
// when the user removed its chip; Object is nil with none open, or when they
// removed its chip.
type DashboardContext struct {
	View   *DashboardView
	Object *DashboardObjectRef
}

// DashboardView is a page and its controls. APIVersion and Resource are a KIND
// page's kind, empty on any other; Namespace is the scope, empty for every
// namespace; Status is the tab, empty where the page has none; Filter is the
// text filter as typed.
type DashboardView struct {
	Page                 DashboardPage
	APIVersion, Resource string
	Namespace            string
	Status               DashboardStatusTab
	Filter               string
}

// DashboardObjectRef is an object by its identity alone.
type DashboardObjectRef struct {
	APIVersion, Resource, UID string
}

// DashboardRead is what a read of the cache answered for a kind or an object.
type DashboardRead int

const (
	// DashboardUnread is a cache that cannot say: the cluster has none yet, its
	// listing has not finished, it went under the read, or the read ran out of
	// time. A kind the catalog lacks is unread too: a partial sweep or a clear
	// can leave out a kind the cluster serves.
	DashboardUnread DashboardRead = iota
	// DashboardFound is a kind the cache lists, or an object it holds.
	DashboardFound
	// DashboardAbsent is an object the cache no longer holds.
	DashboardAbsent
)

// DashboardKind is a kind as the cache lists it. Kind is empty when the
// catalog names none for it.
type DashboardKind struct {
	APIVersion, Resource, Kind string
}

// DashboardObject is an object as the cache holds it: its row's identity and
// status, never its body. Event is set for a core Event, whose row is the
// event's. Cluster text, all of it.
type DashboardObject struct {
	APIVersion, Kind, Namespace, Name string
	StatusLabel, StatusVerdict        string
	Event                             *DashboardEvent
}

// DashboardEvent is an event's row. LastSeen is zero when the event carried
// no time.
type DashboardEvent struct {
	Type, Reason, Message                         string
	Count                                         int
	LastSeen                                      time.Time
	InvolvedKind, InvolvedNamespace, InvolvedName string
}

// The checks' bounds, in bytes as the webview sends them.
const (
	maxDashboardKindName = 253
	maxDashboardFilter   = 256
	maxDashboardUID      = 64
)

// The dashboard part's caps, in bytes as the section spells them, quotes
// included: after fencejson's escapes, where an angle bracket, an ampersand or a
// backtick takes six.
const (
	// dashboardShare is the whole dashboard part of the View section.
	dashboardShare = 2 << 10
	// maxDashboardName is a name: an object's, its kind's, its namespace's, or
	// what an event is about.
	maxDashboardName = 253
	// maxDashboardLabel is a status label, and an event's type and reason.
	maxDashboardLabel = 128
	// maxDashboardMessage is an event's message.
	maxDashboardMessage = 512
	// maxDashboardFilterShown is the filter.
	maxDashboardFilterShown = 256
)

// dashboardReadTimeout bounds a send's reads of the cache: every read is a
// local file, so one that takes longer is left out rather than slows the send.
const dashboardReadTimeout = 2 * time.Second

// check refuses a dashboard context the webview never builds, on a send whose
// chat is in mode: its stored mode, or a create's.
func (d DashboardContext) check(mode Mode) error {
	if mode != ModeDashboard || (d.View == nil && d.Object == nil) {
		return ErrBadRequest
	}
	if d.View != nil {
		if err := d.View.check(); err != nil {
			return err
		}
	}
	if d.Object != nil {
		return d.Object.check()
	}
	return nil
}

func (v DashboardView) check() error {
	switch v.Page {
	case DashboardPageKind:
		if !isKindRef(v.APIVersion, v.Resource) {
			return ErrBadRequest
		}
	case DashboardPageOverview, DashboardPageEvents:
		if v.APIVersion != "" || v.Resource != "" || v.Status != "" {
			return ErrBadRequest
		}
	default:
		return ErrBadRequest
	}
	switch v.Status {
	case "", DashboardStatusAll, DashboardStatusOK, DashboardStatusFailing, DashboardStatusPending, DashboardStatusPaused:
	default:
		return ErrBadRequest
	}
	if v.Namespace != "" && len(validation.IsDNS1123Label(v.Namespace)) > 0 {
		return ErrBadRequest
	}
	if len(v.Filter) > maxDashboardFilter {
		return ErrBadRequest
	}
	return nil
}

func (o DashboardObjectRef) check() error {
	if !isKindRef(o.APIVersion, o.Resource) {
		return ErrBadRequest
	}
	if o.UID == "" || len(o.UID) > maxDashboardUID || strings.Trim(o.UID, "0123456789abcdefABCDEF-") != "" {
		return ErrBadRequest
	}
	return nil
}

// What a resource name spells, and an apiVersion, whose group and version a
// slash parts.
const (
	resourceChars   = "abcdefghijklmnopqrstuvwxyz0123456789-."
	apiVersionChars = resourceChars + "/"
)

// isKindRef is whether apiVersion and resource each spell only what theirs
// use, within a DNS subdomain's length.
func isKindRef(apiVersion, resource string) bool {
	return isSpelledIn(apiVersion, apiVersionChars) && isSpelledIn(resource, resourceChars)
}

// isSpelledIn is whether s is of chars alone, neither empty nor longer than
// maxDashboardKindName.
func isSpelledIn(s, chars string) bool {
	return s != "" && len(s) <= maxDashboardKindName && strings.Trim(s, chars) == ""
}

// DashboardReading is what the cache answered for a dashboard context, on one
// snapshot: the KIND page's kind and the open object, each with what its read
// found, and the server the cache mirrors, "" when it read nothing. The zero
// value read nothing.
type DashboardReading struct {
	ServerUID  string
	Kind       DashboardKind
	KindRead   DashboardRead
	Object     DashboardObject
	ObjectRead DashboardRead
}

// readDashboard is what the cache holds of d, read for the send to clusterID
// within timeout. A read that runs out of time reads nothing; a failed read, or
// a send whose own context ended, fails.
func readDashboard(ctx context.Context, objects DashboardObjects, clusterID apimeta.ClusterID, d DashboardContext, timeout time.Duration) (DashboardReading, error) {
	if (d.View == nil || d.View.Page != DashboardPageKind) && d.Object == nil {
		return DashboardReading{}, nil
	}
	readCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	r, err := objects.Read(readCtx, clusterID, d)
	switch {
	case err != nil && readCtx.Err() != nil && ctx.Err() == nil:
		return DashboardReading{}, nil
	case err != nil:
		return DashboardReading{}, err
	}
	return r, nil
}

// dashboardPart is the dashboard part as the model reads it: d's view, with
// the kind r found in place of the KIND page's spelling, and d's object as r
// found it, not found when the cache no longer holds it. Every value but the
// uid, the enums, the namespace and the filter is the cache's; the namespace is
// a cluster's name too, so it is redacted as one. A kind or an
// object the cache could not say is left out, as is a field that does not fit
// under dashboardShare, fields going in in order; either way the part says it
// was cut.
func dashboardPart(d DashboardContext, r DashboardReading) map[string]any {
	part := map[string]any{}
	var fields []dashboardField
	if d.View != nil {
		view := map[string]any{"page": strings.ToLower(string(d.View.Page))}
		part["view"] = view
		if d.View.Page == DashboardPageKind {
			if r.KindRead == DashboardFound {
				k := map[string]any{"apiVersion": clusterText(r.Kind.APIVersion, maxDashboardName), "resource": clusterText(r.Kind.Resource, maxDashboardName)}
				if r.Kind.Kind != "" {
					k["kind"] = clusterText(r.Kind.Kind, maxDashboardName)
				}
				fields = append(fields, dashboardField{view, "kind", k})
			} else {
				part["cut"] = true
			}
		}
		if d.View.Namespace != "" {
			fields = append(fields, dashboardField{view, "namespace", clusterText(d.View.Namespace, maxDashboardName)})
		} else {
			fields = append(fields, dashboardField{view, "allNamespaces", true})
		}
		if d.View.Status != "" {
			fields = append(fields, dashboardField{view, "status", strings.ToLower(string(d.View.Status))})
		}
		if d.View.Filter != "" {
			fields = append(fields, dashboardField{view, "filter", cutTo(d.View.Filter, maxDashboardFilterShown)})
		}
	}
	if d.Object != nil {
		obj := map[string]any{"uid": d.Object.UID}
		part["object"] = obj
		switch r.ObjectRead {
		case DashboardFound:
			fields = append(fields, objectFields(obj, r.Object)...)
		case DashboardAbsent:
			obj["found"] = false
		default:
			part["cut"] = true
		}
	}
	for _, f := range fields {
		f.into[f.key] = f.value
		if marshalledLen(part) > dashboardShare-len(`,"cut":true`) {
			delete(f.into, f.key)
			part["cut"] = true
		}
	}
	return part
}

// dashboardField is one field of the dashboard part, into the map it goes in.
type dashboardField struct {
	into  map[string]any
	key   string
	value any
}

// objectFields is o's fields, into obj, most telling first: its identity, its
// status, then an event's row, its message last.
func objectFields(obj map[string]any, o DashboardObject) []dashboardField {
	fields := []dashboardField{
		{obj, "kind", clusterText(o.Kind, maxDashboardName)},
		{obj, "name", clusterText(o.Name, maxDashboardName)},
	}
	if o.Namespace != "" {
		fields = append(fields, dashboardField{obj, "namespace", clusterText(o.Namespace, maxDashboardName)})
	}
	fields = append(fields, dashboardField{obj, "apiVersion", clusterText(o.APIVersion, maxDashboardName)})
	if o.StatusLabel != "" || o.StatusVerdict != "" {
		status := map[string]any{}
		if o.StatusLabel != "" {
			status["label"] = clusterText(o.StatusLabel, maxDashboardLabel)
		}
		if o.StatusVerdict != "" {
			status["verdict"] = clusterText(o.StatusVerdict, maxDashboardLabel)
		}
		fields = append(fields, dashboardField{obj, "status", status})
	}
	if e := o.Event; e != nil {
		if e.Type != "" {
			fields = append(fields, dashboardField{obj, "type", clusterText(e.Type, maxDashboardLabel)})
		}
		if e.Reason != "" {
			fields = append(fields, dashboardField{obj, "reason", clusterText(e.Reason, maxDashboardLabel)})
		}
		fields = append(fields, dashboardField{obj, "count", e.Count})
		if !e.LastSeen.IsZero() {
			fields = append(fields, dashboardField{obj, "lastSeen", stamp(e.LastSeen)})
		}
		if e.InvolvedKind != "" || e.InvolvedName != "" {
			involved := map[string]any{"kind": clusterText(e.InvolvedKind, maxDashboardName), "name": clusterText(e.InvolvedName, maxDashboardName)}
			if e.InvolvedNamespace != "" {
				involved["namespace"] = clusterText(e.InvolvedNamespace, maxDashboardName)
			}
			fields = append(fields, dashboardField{obj, "involved", involved})
		}
		if e.Message != "" {
			fields = append(fields, dashboardField{obj, "message", clusterText(e.Message, maxDashboardMessage)})
		}
	}
	return fields
}

// clusterText is text the cluster wrote, a name included, as the model may read it: its
// controls stripped and redacted, as a log line is, then cut to limit.
func clusterText(s string, limit int) string {
	return cutTo(logline.ForModel(s), limit)
}
