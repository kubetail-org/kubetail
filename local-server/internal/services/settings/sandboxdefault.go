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
	"errors"
	"fmt"

	"github.com/kubetail-org/kubetail/local-server/internal/appdb"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/apimeta"
	"github.com/kubetail-org/kubetail/local-server/internal/run/permissions"
)

// SettingDefault is a setting's value in one scope and where it comes from.
type SettingDefault struct {
	Value  bool
	Source SettingSource
}

// SandboxDefault is where a new chat's sandbox starts, in one scope: its switch
// and each capability. The new-chat composer reads it; nothing reads it for a
// chat that exists.
type SandboxDefault struct {
	Enabled                              SettingDefault
	FullNetwork, AWS, GitHub, GCP, Azure SettingDefault
}

// SandboxDefaultPatch names some of a scope's defaults, nil leaving one out: the
// values a set writes, or the ones a clear's caller saw it would land on.
type SandboxDefaultPatch struct {
	Enabled                              *bool
	FullNetwork, AWS, GitHub, GCP, Azure *bool
}

// ErrSandboxDefaultChanged is a clear that would land on a default other than
// the one its caller saw, so the caller would not have confirmed the one it
// lands on. Nothing is written.
var ErrSandboxDefaultChanged = errors.New("settings: the default a clear lands on changed")

// sandboxDefaultEntry is one default: its setting, and its field in a read and in
// a patch.
type sandboxDefaultEntry struct {
	Entry[bool]
	field func(*SandboxDefault) *SettingDefault
	named func(SandboxDefaultPatch) *bool
}

// sandboxDefaultEntries is every default, each declared once. The strictest is
// the confined one: in the sandbox, with a capability off.
var sandboxDefaultEntries = []sandboxDefaultEntry{
	{
		Key: "sandbox.default.enabled", Default: true, Strictest: new(true), PerCluster: true,
		field: func(d *SandboxDefault) *SettingDefault { return &d.Enabled },
		named: func(p SandboxDefaultPatch) *bool { return p.Enabled },
	},
	sandboxCapabilityDefault("fullNetwork", false,
		func(d *SandboxDefault) *SettingDefault { return &d.FullNetwork },
		func(p SandboxDefaultPatch) *bool { return p.FullNetwork }),
	sandboxCapabilityDefault(string(permissions.AWS), true,
		func(d *SandboxDefault) *SettingDefault { return &d.AWS },
		func(p SandboxDefaultPatch) *bool { return p.AWS }),
	sandboxCapabilityDefault(string(permissions.GitHub), true,
		func(d *SandboxDefault) *SettingDefault { return &d.GitHub },
		func(p SandboxDefaultPatch) *bool { return p.GitHub }),
	sandboxCapabilityDefault(string(permissions.GCP), true,
		func(d *SandboxDefault) *SettingDefault { return &d.GCP },
		func(p SandboxDefaultPatch) *bool { return p.GCP }),
	sandboxCapabilityDefault(string(permissions.Azure), true,
		func(d *SandboxDefault) *SettingDefault { return &d.Azure },
		func(p SandboxDefaultPatch) *bool { return p.Azure }),
}

// sandboxCapabilityDefault is a capability's default, under the key the sandbox
// record stores it by.
func sandboxCapabilityDefault(key string, value bool, field func(*SandboxDefault) *SettingDefault, named func(SandboxDefaultPatch) *bool) sandboxDefaultEntry {
	return sandboxDefaultEntry{
		Key: "sandbox.default.capabilities." + key, Default: value, Strictest: new(false), PerCluster: true,
		field: field,
		named: named,
	}
}

// GetSandboxDefault is the default for cluster, "" for every cluster.
func (s *Store) GetSandboxDefault(ctx context.Context, cluster apimeta.ClusterID) (SandboxDefault, error) {
	return readSandboxDefault(ctx, s.stmts.Stmts(), cluster)
}

// SetSandboxDefault writes each default patch names for cluster, "" for every
// cluster, and answers the scope's defaults as it left them. A cluster that is
// gone or awaiting deletion is ErrClusterGone.
func (s *Store) SetSandboxDefault(ctx context.Context, cluster apimeta.ClusterID, patch SandboxDefaultPatch) (SandboxDefault, error) {
	return s.writeSandboxDefault(ctx, cluster, func(st stmts) error {
		for _, e := range sandboxDefaultEntries {
			if value := e.named(patch); value != nil {
				if err := writeSetting(ctx, st, e.Entry, cluster, *value, s.now().UnixMilli()); err != nil {
					return err
				}
			}
		}
		return nil
	}, nil)
}

// ClearSandboxDefault takes cluster back to every cluster's value of each
// default expected names, and answers the scope's defaults as it left them. A
// clear that lands on a value other than expected's is ErrSandboxDefaultChanged,
// since its caller confirmed for another.
func (s *Store) ClearSandboxDefault(ctx context.Context, cluster apimeta.ClusterID, expected SandboxDefaultPatch) (SandboxDefault, error) {
	return s.writeSandboxDefault(ctx, cluster, func(st stmts) error {
		for _, e := range sandboxDefaultEntries {
			if e.named(expected) != nil {
				if err := resetSetting(ctx, st, e.Entry, cluster, s.now().UnixMilli()); err != nil {
					return err
				}
			}
		}
		return nil
	}, func(d SandboxDefault) error {
		for _, e := range sandboxDefaultEntries {
			if value := e.named(expected); value != nil && e.field(&d).Value != *value {
				return ErrSandboxDefaultChanged
			}
		}
		return nil
	})
}

// writeSandboxDefault runs fn against cluster's rows and reads back the default
// it left, in one transaction, so the answer is the write's. A non-nil check
// refuses the default it left, and the write with it.
func (s *Store) writeSandboxDefault(ctx context.Context, cluster apimeta.ClusterID, fn func(stmts) error, check func(SandboxDefault) error) (SandboxDefault, error) {
	var d SandboxDefault
	err := s.write(ctx, appdb.KeySandboxDefaults, func(st stmts) error {
		if err := requireCluster(ctx, st, cluster); err != nil {
			return err
		}
		if err := fn(st); err != nil {
			return err
		}
		var err error
		if d, err = readSandboxDefault(ctx, st, cluster); err != nil || check == nil {
			return err
		}
		return check(d)
	})
	return d, err
}

// readSandboxDefault is cluster's defaults, every setting's rows in one read.
func readSandboxDefault(ctx context.Context, st stmts, cluster apimeta.ClusterID) (SandboxDefault, error) {
	rows, err := st.Query(ctx, stmtSelectSandboxDefaults, cluster)
	if err != nil {
		return SandboxDefault{}, fmt.Errorf("select sandbox defaults: %w", err)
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
		return SandboxDefault{}, fmt.Errorf("scan sandbox defaults: %w", err)
	}
	stored := map[string]map[apimeta.ClusterID]any{}
	for _, r := range all {
		if stored[r.key] == nil {
			stored[r.key] = map[apimeta.ClusterID]any{}
		}
		stored[r.key][r.cluster] = r.raw
	}
	return sandboxDefaultIn(stored, cluster), nil
}

// sandboxDefaultIn is cluster's defaults in stored, each setting's stored values
// by key and cluster.
func sandboxDefaultIn(stored map[string]map[apimeta.ClusterID]any, cluster apimeta.ClusterID) SandboxDefault {
	var d SandboxDefault
	for _, e := range sandboxDefaultEntries {
		value, source := e.valueFor(stored[e.Key], cluster)
		*e.field(&d) = SettingDefault{Value: value, Source: source}
	}
	return d
}

// ListenForSandboxDefaultChanges notifies after each write of a default, in
// any scope. Listen before the first read.
func (s *Store) ListenForSandboxDefaultChanges() ChangeNotifications {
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

// GetSandboxDefault is the default for cluster; on a machine with no sandbox
// every scope's is the declared one, whatever a row says.
func (s *Service) GetSandboxDefault(ctx context.Context, cluster apimeta.ClusterID) (SandboxDefault, error) {
	if s.boundaries == nil {
		return sandboxDefaultIn(nil, cluster), nil
	}
	return s.Store.GetSandboxDefault(ctx, cluster)
}

// SetSandboxDefault writes the defaults, ErrNoSandbox on a machine with none.
func (s *Service) SetSandboxDefault(ctx context.Context, cluster apimeta.ClusterID, patch SandboxDefaultPatch) (SandboxDefault, error) {
	if s.boundaries == nil {
		return SandboxDefault{}, ErrNoSandbox
	}
	return s.Store.SetSandboxDefault(ctx, cluster, patch)
}

// ClearSandboxDefault clears the defaults, ErrNoSandbox on a machine with none.
func (s *Service) ClearSandboxDefault(ctx context.Context, cluster apimeta.ClusterID, expected SandboxDefaultPatch) (SandboxDefault, error) {
	if s.boundaries == nil {
		return SandboxDefault{}, ErrNoSandbox
	}
	return s.Store.ClearSandboxDefault(ctx, cluster, expected)
}
