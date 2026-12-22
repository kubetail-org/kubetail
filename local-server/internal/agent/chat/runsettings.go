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

package chat

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/kubetail-org/kubetail/local-server/internal/run/permissions"
)

// RunSettings is what a run works under, on its own row from its insert. Only a
// set of that row changes it.
type RunSettings struct {
	Sandbox        SandboxSettings
	PermissionMode permissions.Mode
}

// monitorSettings is every monitor run's: the narrowest there are.
var monitorSettings = RunSettings{Sandbox: SandboxSettings{Enabled: true}, PermissionMode: permissions.ModeReadOnly}

// runSettingsOfChat is what c's next run starts with.
func runSettingsOfChat(c Chat) RunSettings {
	return RunSettings{Sandbox: c.Sandbox, PermissionMode: c.PermissionMode}
}

// decodeRunSettings is a row's two columns, a value Kubetail cannot use read as
// the narrower.
func decodeRunSettings(sandbox, mode string) RunSettings {
	return RunSettings{Sandbox: storedSandbox(sandbox), PermissionMode: storedPermissionMode(mode)}
}

// requireRunSettings is the run's settings as they are now: ErrRunGone for a run
// that is gone.
func requireRunSettings(ctx context.Context, st stmts, id RunID) (RunSettings, error) {
	var sandbox, mode string
	err := st.QueryRow(ctx, stmtSelectRunSettings, string(id)).Scan(&sandbox, &mode)
	if errors.Is(err, sql.ErrNoRows) {
		return RunSettings{}, ErrRunGone
	}
	if err != nil {
		return RunSettings{}, fmt.Errorf("run settings: %w", err)
	}
	return decodeRunSettings(sandbox, mode), nil
}

// storedRunSettings is requireRunSettings outside any transaction.
func (s *service) storedRunSettings(ctx context.Context, id RunID) (RunSettings, error) {
	return requireRunSettings(ctx, s.store.Stmts(), id)
}

// requireActiveRun is the settings of a run a set can change: ErrRunGone for a
// monitor's and one that is gone, ErrRunNotActive for one with nothing left
// working under its settings.
func requireActiveRun(ctx context.Context, st stmts, id RunID) (RunSettings, error) {
	var sandbox, mode string
	var active bool
	err := st.QueryRow(ctx, stmtSelectChatRunSettings, string(id)).Scan(&sandbox, &mode, &active)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return RunSettings{}, ErrRunGone
	case err != nil:
		return RunSettings{}, fmt.Errorf("active run settings: %w", err)
	case !active:
		return RunSettings{}, ErrRunNotActive
	}
	return decodeRunSettings(sandbox, mode), nil
}

// SetRunSandbox writes the fields of the run's sandbox the patch names and
// returns the settings it committed. Once the write commits, the run's commands
// waiting on the side it left are withdrawn.
func (s *service) SetRunSandbox(ctx context.Context, id RunID, patch SandboxSettingsPatch) (RunSettings, error) {
	if err := s.checkSandboxPatch(patch); err != nil {
		return RunSettings{}, err
	}
	// A withdrawal that ran after a later set would end requests opened under it.
	s.setRunSandboxMu.Lock()
	defer s.setRunSandboxMu.Unlock()
	set, err := s.setRunSettings(ctx, id, func(r *RunSettings) { r.Sandbox = patch.appliedTo(r.Sandbox) })
	if err != nil {
		return RunSettings{}, err
	}
	if s.beforeWithdraw != nil {
		s.beforeWithdraw()
	}
	s.withdrawLeft(id, set.Sandbox)
	return set, nil
}

// SetRunPermissionMode writes the run's permission mode and returns the settings
// it committed.
func (s *service) SetRunPermissionMode(ctx context.Context, id RunID, mode permissions.Mode) (RunSettings, error) {
	if err := checkPermissionMode(mode); err != nil {
		return RunSettings{}, err
	}
	return s.setRunSettings(ctx, id, func(r *RunSettings) { r.PermissionMode = mode })
}

// setRunSettings applies change to an active run's settings, checked, read and
// written in one transaction, so a set that meets the run's end lands before it
// or is refused.
func (s *service) setRunSettings(ctx context.Context, id RunID, change func(*RunSettings)) (RunSettings, error) {
	var set RunSettings
	err := s.store.InTx(ctx, func(st stmts) (err error) {
		if set, err = requireActiveRun(ctx, st, id); err != nil {
			return err
		}
		change(&set)
		if _, err = st.Exec(ctx, stmtSetRunSettings, marshalSandbox(set.Sandbox), string(set.PermissionMode), string(id)); err != nil {
			return fmt.Errorf("set run settings: %w", err)
		}
		return nil
	})
	if err != nil {
		return RunSettings{}, err
	}
	return set, nil
}
