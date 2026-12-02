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

package monitor

import (
	"context"
	"encoding/json"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/appdb"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/services/bell"
)

// BellSourceName is the monitor's name among the bell's sources: the section
// it fills.
const BellSourceName = "incidents"

var _ bell.Source = (*Monitor)(nil)

// GetBellSection implements bell.Source over the incidents of the targets each
// integration shows, counted by stmtSelectBellSection's rule.
func (m *Monitor) GetBellSection(ctx context.Context, mark bell.Position) (bell.Section, error) {
	shownJSON, err := m.shownTargetsJSON(ctx)
	if err != nil {
		return bell.Section{}, err
	}
	return m.store.bellSection(ctx, mark, shownJSON)
}

// shownTargetsJSON is every registered integration's shown targets, as a JSON
// array of [integration, key] pairs.
func (m *Monitor) shownTargetsJSON(ctx context.Context) (string, error) {
	pairs := [][2]string{}
	for _, reg := range m.regs {
		keys, err := reg.Integration.ListShownTargetKeys(ctx)
		if err != nil {
			return "", err
		}
		for _, k := range keys {
			pairs = append(pairs, [2]string{reg.Name, k})
		}
	}
	b, _ := json.Marshal(pairs) // pairs of strings always marshal
	return string(b), nil
}

// ListenForBellSectionChanges receives when GetBellSection may answer
// differently: an incidents or targets commit, or an integration's notice that
// its targets changed, which may change what it shows. Notices coalesce, until
// ctx ends or the monitor stops; a stopping monitor sends none.
func (m *Monitor) ListenForBellSectionChanges(ctx context.Context) <-chan struct{} {
	if err := m.enter(); err != nil {
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(m.ctx, cancel)
	others := make([]<-chan struct{}, 0, len(m.regs))
	for _, reg := range m.regs {
		others = append(others, reg.Integration.ListenForTargetChanges(ctx))
	}
	notices, wait := m.store.db.ListenForNotices(ctx, []string{appdb.KeyIncidents, appdb.KeyMonitorTargets}, others...)
	go func() {
		defer m.wg.Done()
		<-ctx.Done()
		stop()
		wait()
	}()
	return notices
}
