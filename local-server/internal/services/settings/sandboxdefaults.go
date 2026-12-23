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

package settings

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/kubetail-org/kubetail/local-server/internal/appdb"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/apimeta"
	"github.com/kubetail-org/kubetail/local-server/internal/run/permissions"
)

// ResolvedSetting is a setting's value in one scope and where it comes from.
type ResolvedSetting struct {
	Value  bool
	Source SettingSource
}

// SandboxDefaults is where a new chat's sandbox starts, in one scope: its switch
// and each capability. The new-chat composer reads it; nothing reads it for a
// chat that exists.
type SandboxDefaults struct {
	Enabled                              ResolvedSetting
	FullNetwork, AWS, GitHub, GCP, Azure ResolvedSetting
	// Revision counts the writes of every scope's defaults, so a read at or past
	// the revision a write answered holds that write or a later one.
	Revision int64
}

// SandboxDefaultsPatch names some of a scope's defaults, nil leaving one out: the
// values a set writes, or the ones a clear's caller saw it would land on.
type SandboxDefaultsPatch struct {
	Enabled                              *bool
	FullNetwork, AWS, GitHub, GCP, Azure *bool
}

// ErrSandboxDefaultsChanged is a clear that would land on a default other than
// the one its caller saw, so the caller would not have confirmed the one it
// lands on. Nothing is written.
var ErrSandboxDefaultsChanged = errors.New("settings: the default a clear lands on changed")

// sandboxDefaultsEntry is one default: its setting, and its field in a read and in
// a patch.
type sandboxDefaultsEntry struct {
	Entry[bool]
	field func(*SandboxDefaults) *ResolvedSetting
	named func(SandboxDefaultsPatch) *bool
}

// sandboxDefaultsEntries is every default, each declared once. The strictest is
// the confined one: in the sandbox, with a capability off.
var sandboxDefaultsEntries = []sandboxDefaultsEntry{
	{
		Key: "sandbox.defaults.enabled", Default: true, Strictest: new(true), PerCluster: true,
		field: func(d *SandboxDefaults) *ResolvedSetting { return &d.Enabled },
		named: func(p SandboxDefaultsPatch) *bool { return p.Enabled },
	},
	sandboxCapabilityDefault("fullNetwork", false,
		func(d *SandboxDefaults) *ResolvedSetting { return &d.FullNetwork },
		func(p SandboxDefaultsPatch) *bool { return p.FullNetwork }),
	sandboxCapabilityDefault(string(permissions.AWS), true,
		func(d *SandboxDefaults) *ResolvedSetting { return &d.AWS },
		func(p SandboxDefaultsPatch) *bool { return p.AWS }),
	sandboxCapabilityDefault(string(permissions.GitHub), true,
		func(d *SandboxDefaults) *ResolvedSetting { return &d.GitHub },
		func(p SandboxDefaultsPatch) *bool { return p.GitHub }),
	sandboxCapabilityDefault(string(permissions.GCP), true,
		func(d *SandboxDefaults) *ResolvedSetting { return &d.GCP },
		func(p SandboxDefaultsPatch) *bool { return p.GCP }),
	sandboxCapabilityDefault(string(permissions.Azure), true,
		func(d *SandboxDefaults) *ResolvedSetting { return &d.Azure },
		func(p SandboxDefaultsPatch) *bool { return p.Azure }),
}

// SandboxDefaultsRevisionKey is the key of the defaults' revision.
const SandboxDefaultsRevisionKey = "sandbox.defaults.revision"

// SelectSandboxDefaultsRevision reads the defaults' revision, for a create that
// compares it in its own transaction; SandboxDefaultsRevisionOf reads its rows.
const SelectSandboxDefaultsRevision = `SELECT key, value FROM settings
	WHERE ifnull(cluster_id, '') = '' AND key = '` + SandboxDefaultsRevisionKey + `'`

// SandboxDefaultsRevisionOf is the revision SelectSandboxDefaultsRevision's rows
// hold. It closes rows.
func SandboxDefaultsRevisionOf(rows *sql.Rows) (int64, error) {
	stored, err := scanSettings[string](rows)
	if err != nil { // coverage:ignore scanSettings fails only past a row that read
		return 0, err
	}
	return sandboxDefaultsRevision.valueIn(stored), nil
}

// sandboxDefaultsRevision is the defaults' revision, one for every scope: a
// cluster's default moves when every cluster's does, so their revisions must
// compare.
var sandboxDefaultsRevision = Entry[int64]{
	Key: SandboxDefaultsRevisionKey,
	Check: func(v int64) error {
		if v < 0 {
			return errors.New("a revision is never negative")
		}
		return nil
	},
}

// sandboxCapabilityDefault is a capability's default, under the key the sandbox
// record stores it by.
func sandboxCapabilityDefault(key string, value bool, field func(*SandboxDefaults) *ResolvedSetting, named func(SandboxDefaultsPatch) *bool) sandboxDefaultsEntry {
	return sandboxDefaultsEntry{
		Key: "sandbox.defaults.capabilities." + key, Default: value, Strictest: new(false), PerCluster: true,
		field: field,
		named: named,
	}
}

// GetSandboxDefaults is the default for cluster, "" for every cluster.
func (s *Store) GetSandboxDefaults(ctx context.Context, cluster apimeta.ClusterID) (SandboxDefaults, error) {
	return readSandboxDefaults(ctx, s.stmts.Stmts(), cluster)
}

// SetSandboxDefaults writes each default patch names for cluster, "" for every
// cluster, and answers the scope's defaults as it left them. A cluster that is
// gone or awaiting deletion is ErrClusterGone.
func (s *Store) SetSandboxDefaults(ctx context.Context, cluster apimeta.ClusterID, patch SandboxDefaultsPatch) (SandboxDefaults, error) {
	return s.writeSandboxDefaults(ctx, cluster, func(st stmts) error {
		for _, e := range sandboxDefaultsEntries {
			if value := e.named(patch); value != nil {
				if err := writeSetting(ctx, st, e.Entry, cluster, *value, s.now().UnixMilli()); err != nil {
					return err
				}
			}
		}
		return nil
	}, nil)
}

// ClearSandboxDefaults takes cluster back to every cluster's value of each
// default expected names, and answers the scope's defaults as it left them. A
// clear that lands on a value other than expected's is ErrSandboxDefaultsChanged,
// since its caller confirmed for another.
func (s *Store) ClearSandboxDefaults(ctx context.Context, cluster apimeta.ClusterID, expected SandboxDefaultsPatch) (SandboxDefaults, error) {
	return s.writeSandboxDefaults(ctx, cluster, func(st stmts) error {
		for _, e := range sandboxDefaultsEntries {
			if e.named(expected) != nil {
				if err := resetSetting(ctx, st, e.Entry, cluster, s.now().UnixMilli()); err != nil {
					return err
				}
			}
		}
		return nil
	}, func(d SandboxDefaults) error {
		for _, e := range sandboxDefaultsEntries {
			if value := e.named(expected); value != nil && e.field(&d).Value != *value {
				return ErrSandboxDefaultsChanged
			}
		}
		return nil
	})
}

// writeSandboxDefaults runs fn against cluster's rows, reads back the default it
// left and raises the revision, in one transaction, so the answer is the
// write's. A non-nil check refuses the default it left, and the write with it.
func (s *Store) writeSandboxDefaults(ctx context.Context, cluster apimeta.ClusterID, fn func(stmts) error, check func(SandboxDefaults) error) (SandboxDefaults, error) {
	var d SandboxDefaults
	err := s.write(ctx, appdb.KeySandboxDefaults, func(st stmts) error {
		if err := requireCluster(ctx, st, cluster); err != nil {
			return err
		}
		if err := fn(st); err != nil {
			return err
		}
		var err error
		if d, err = readSandboxDefaults(ctx, st, cluster); err != nil { // coverage:ignore fn reached the table in this transaction
			return err
		}
		d.Revision++
		if err := writeSetting(ctx, st, sandboxDefaultsRevision, "", d.Revision, s.now().UnixMilli()); err != nil { // coverage:ignore the read above reached the table, and the check passes a revision past it
			return err
		}
		if check == nil {
			return nil
		}
		return check(d)
	})
	return d, err
}

// readSandboxDefaults is cluster's defaults, every setting's rows in one read.
func readSandboxDefaults(ctx context.Context, st stmts, cluster apimeta.ClusterID) (SandboxDefaults, error) {
	rows, err := st.Query(ctx, stmtSelectSandboxDefaults, cluster)
	if err != nil {
		return SandboxDefaults{}, fmt.Errorf("select sandbox defaults: %w", err)
	}
	type row struct {
		key     string
		cluster apimeta.ClusterID
		raw     any
	}
	all, err := scanAll(rows, func() (r row, err error) {
		err = rows.Scan(&r.key, &r.cluster, &r.raw)
		return r, err
	})
	if err != nil { // coverage:ignore the key and the cluster are STRICT TEXT, and value scans into any
		return SandboxDefaults{}, fmt.Errorf("scan sandbox defaults: %w", err)
	}
	stored := map[string]map[apimeta.ClusterID]any{}
	for _, r := range all {
		if stored[r.key] == nil {
			stored[r.key] = map[apimeta.ClusterID]any{}
		}
		stored[r.key][r.cluster] = r.raw
	}
	return sandboxDefaultsIn(stored, cluster), nil
}

// sandboxDefaultsIn is cluster's defaults in stored, each setting's stored values
// by key and cluster.
func sandboxDefaultsIn(stored map[string]map[apimeta.ClusterID]any, cluster apimeta.ClusterID) SandboxDefaults {
	var d SandboxDefaults
	for _, e := range sandboxDefaultsEntries {
		value, source := e.valueFor(stored[e.Key], cluster)
		*e.field(&d) = ResolvedSetting{Value: value, Source: source}
	}
	d.Revision, _ = sandboxDefaultsRevision.valueFor(stored[sandboxDefaultsRevision.Key], cluster)
	return d
}

// ListenForSandboxDefaultsChanges notifies after each write of a default, in
// any scope. Listen before the first read.
func (s *Store) ListenForSandboxDefaultsChanges() ChangeNotifications {
	return s.db.ListenForChanges(appdb.KeySandboxDefaults)
}

// requireCluster refuses a cluster that is gone or awaiting deletion; ""
// names every cluster and passes.
func requireCluster(ctx context.Context, st stmts, cluster apimeta.ClusterID) error {
	if cluster == "" {
		return nil
	}
	_, err := clusterHasKubeContext(ctx, st, cluster)
	return err
}

// GetSandboxDefaults is the default for cluster; on a machine with no sandbox
// every scope's is the declared one, whatever a row says, at the stored
// revision a create compares.
func (s *Service) GetSandboxDefaults(ctx context.Context, cluster apimeta.ClusterID) (SandboxDefaults, error) {
	d, err := s.Store.GetSandboxDefaults(ctx, cluster)
	if err != nil || s.boundaries != nil {
		return d, err
	}
	declared := sandboxDefaultsIn(nil, cluster)
	declared.Revision = d.Revision
	return declared, nil
}

// SetSandboxDefaults writes the defaults, ErrNoSandbox on a machine with none.
func (s *Service) SetSandboxDefaults(ctx context.Context, cluster apimeta.ClusterID, patch SandboxDefaultsPatch) (SandboxDefaults, error) {
	if s.boundaries == nil {
		return SandboxDefaults{}, ErrNoSandbox
	}
	return s.Store.SetSandboxDefaults(ctx, cluster, patch)
}

// ClearSandboxDefaults clears the defaults, ErrNoSandbox on a machine with none.
func (s *Service) ClearSandboxDefaults(ctx context.Context, cluster apimeta.ClusterID, expected SandboxDefaultsPatch) (SandboxDefaults, error) {
	if s.boundaries == nil {
		return SandboxDefaults{}, ErrNoSandbox
	}
	return s.Store.ClearSandboxDefaults(ctx, cluster, expected)
}
