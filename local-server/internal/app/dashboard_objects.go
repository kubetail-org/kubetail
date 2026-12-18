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

package app

import (
	"context"
	"errors"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/agent/chat"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/apimeta"
	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster"
)

// The bounds of each statement of a dashboard reading: one row of names, a
// label and an event's message.
const (
	dashboardMaxRows  = 1
	dashboardMaxBytes = 64 << 10
)

// The statements of a dashboard reading, on the cache's own connection. Every
// table is named main., since that connection carries KubeQuery's TEMP views. A
// kind has listed when it has a cookie. An object's kind is matched through the
// catalog, which maps its resource to the kind its row names; a core Event's row
// is in events, which keeps its own namespace only in its body.
const (
	selectDashboardKind = `SELECT k.kind, EXISTS (SELECT 1 FROM main.kind_cookies c WHERE c.api_version = k.api_version AND c.resource = k.resource)
  FROM main.kind_catalog k WHERE k.api_version = ? AND k.resource = ?`
	selectDashboardKindListed = `SELECT 1 FROM main.kind_cookies WHERE api_version = ? AND resource = ?`
	selectDashboardObject     = `SELECT o.api_version, o.kind, o.namespace, o.name, o.status_label, o.status_verdict
  FROM main.objects o JOIN main.kind_catalog k ON k.api_version = o.api_version AND k.kind = o.kind
  WHERE o.uid = ? AND o.api_version = ? AND k.resource = ?`
	selectDashboardEvent = `SELECT name, json_extract(body(raw_json), '$.metadata.namespace'), type, reason, message, count, last_seen_at,
    involved_kind, involved_namespace, involved_name
  FROM main.events WHERE uid = ?`
)

// dashboardObjects is chat's DashboardObjects over the cluster service.
type dashboardObjects struct{ svc cluster.Service }

// Read is what the chat's cluster's active cache holds of d's KIND page kind
// and open object, on one snapshot of a cache whose rows are trusted, and the
// server that cache mirrors. A cache that cannot answer, a gone cluster's
// included, reads nothing: the send's own transaction says a cluster is gone.
func (d dashboardObjects) Read(ctx context.Context, clusterID apimeta.ClusterID, dc chat.DashboardContext) (chat.DashboardReading, error) {
	var r chat.DashboardReading
	err := d.svc.CachedData().ReadActive(ctx, clusterID, "", dashboardMaxRows, dashboardMaxBytes, func(reading cluster.CacheReading, a cluster.ActiveCluster) error {
		r = chat.DashboardReading{}
		if uid := a.Cluster.Status.Server.UID; uid != nil {
			r.ServerUID = *uid
		}
		if v := dc.View; v != nil && v.Page == chat.DashboardPageKind {
			var err error
			if r.Kind, r.KindRead, err = readDashboardKind(reading, v.APIVersion, v.Resource); err != nil {
				return err
			}
		}
		if o := dc.Object; o != nil {
			var err error
			if r.Object, r.ObjectRead, err = readDashboardObject(reading, *o); err != nil {
				return err
			}
		}
		return nil
	})
	if errors.Is(err, cluster.ErrNoCache) || errors.Is(err, cluster.ErrSyncing) {
		return chat.DashboardReading{}, nil
	}
	if err != nil {
		return chat.DashboardReading{}, err
	}
	return r, nil
}

// readDashboardKind is the kind as the catalog names it, found once its list
// has committed. Anything else is unread: a kind the catalog lacks may be one a
// partial sweep or a clear left out, and a row past the byte bound says nothing.
func readDashboardKind(reading cluster.CacheReading, apiVersion, resource string) (chat.DashboardKind, chat.DashboardRead, error) {
	res, err := reading.Query(selectDashboardKind, apiVersion, resource)
	if err != nil || len(res.Rows) == 0 {
		return chat.DashboardKind{}, chat.DashboardUnread, err
	}
	row := res.Rows[0]
	if cluster.CellInteger(row[1]) == 0 {
		return chat.DashboardKind{}, chat.DashboardUnread, nil
	}
	return chat.DashboardKind{APIVersion: apiVersion, Resource: resource, Kind: cluster.CellText(row[0])}, chat.DashboardFound, nil
}

// readDashboardObject is the row ref names, if it is of ref's kind. A miss is
// absent only once that kind's list has committed; a row past the byte bound is
// unread.
func readDashboardObject(reading cluster.CacheReading, ref chat.DashboardObjectRef) (chat.DashboardObject, chat.DashboardRead, error) {
	var res cluster.ClusterCachedDataQueryResult
	var err error
	event := ref.APIVersion == "v1" && ref.Resource == "events"
	if event {
		res, err = reading.Query(selectDashboardEvent, ref.UID)
	} else {
		res, err = reading.Query(selectDashboardObject, ref.UID, ref.APIVersion, ref.Resource)
	}
	switch {
	case err != nil:
		return chat.DashboardObject{}, chat.DashboardUnread, err
	case len(res.Rows) > 0 && event:
		return dashboardEventOf(res.Rows[0]), chat.DashboardFound, nil
	case len(res.Rows) > 0:
		return dashboardObjectOf(res.Rows[0]), chat.DashboardFound, nil
	case res.More:
		return chat.DashboardObject{}, chat.DashboardUnread, nil
	}
	listed, err := reading.Query(selectDashboardKindListed, ref.APIVersion, ref.Resource)
	if err != nil || len(listed.Rows) == 0 {
		return chat.DashboardObject{}, chat.DashboardUnread, err
	}
	return chat.DashboardObject{}, chat.DashboardAbsent, nil
}

func dashboardObjectOf(row []any) chat.DashboardObject {
	return chat.DashboardObject{
		APIVersion: cluster.CellText(row[0]), Kind: cluster.CellText(row[1]),
		Namespace: cluster.CellText(row[2]), Name: cluster.CellText(row[3]),
		StatusLabel: cluster.CellText(row[4]), StatusVerdict: cluster.CellText(row[5]),
	}
}

func dashboardEventOf(row []any) chat.DashboardObject {
	event := &chat.DashboardEvent{
		Type: cluster.CellText(row[2]), Reason: cluster.CellText(row[3]), Message: cluster.CellText(row[4]),
		Count:        int(cluster.CellInteger(row[5])),
		InvolvedKind: cluster.CellText(row[7]), InvolvedNamespace: cluster.CellText(row[8]), InvolvedName: cluster.CellText(row[9]),
	}
	if at := cluster.CellInteger(row[6]); at != 0 {
		event.LastSeen = time.UnixMilli(at).UTC()
	}
	return chat.DashboardObject{APIVersion: "v1", Kind: "Event", Namespace: cluster.CellText(row[1]), Name: cluster.CellText(row[0]), Event: event}
}
