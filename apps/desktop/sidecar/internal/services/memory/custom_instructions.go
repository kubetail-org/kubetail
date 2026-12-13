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

package memory

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/apimeta"
	"github.com/kubetail-org/kubetail/apps/desktop/sidecar/internal/lib/safe"
)

// CustomInstructionsBudget is the most one scope's custom instructions may take
// in the section, as it encodes them, so a question carries at most two of it.
const CustomInstructionsBudget = 2 << 10

// GetCustomInstructions is one scope's custom instructions, a cluster's or every
// cluster's for nil: "" when the user has written none.
func (s *service) GetCustomInstructions(ctx context.Context, cluster *apimeta.ClusterID) (string, error) {
	return instructions(ctx, s.store.Stmts(), cluster)
}

// SetCustomInstructions replaces one scope's custom instructions, a cluster's or
// every cluster's for nil. Empty clears them. Only the user writes them, from the
// dialog.
func (s *service) SetCustomInstructions(ctx context.Context, cluster *apimeta.ClusterID, body string) error {
	if err := checkCustomInstructions(body); err != nil {
		return err
	}
	at := millis(s.now())
	return s.store.InTx(ctx, func(st stmts) error {
		if cluster != nil {
			if err := checkCluster(ctx, st, *cluster); err != nil {
				return err
			}
		}
		if body == "" {
			if _, err := st.Exec(ctx, stmtDeleteCustomInstructions, scopeKey(cluster)); err != nil {
				return fmt.Errorf("delete instructions: %w", err)
			}
			return nil
		}
		if _, err := st.Exec(ctx, stmtUpsertCustomInstructions, nullable(cluster), body, at, at); err != nil {
			return fmt.Errorf("write instructions: %w", err)
		}
		return nil
	})
}

// checkCustomInstructions is the one check of custom instructions: nil,
// ErrBadInput wrapping the *FieldError for ones past CustomInstructionsBudget,
// or ErrSecret.
func checkCustomInstructions(body string) error {
	switch {
	case sectionSize(body) > CustomInstructionsBudget:
		return badField("instructions")
	case safe.HasSecret(body):
		return ErrSecret
	}
	return nil
}

// instructions is one scope's instructions, "" when it holds none.
func instructions(ctx context.Context, st stmts, cluster *apimeta.ClusterID) (string, error) {
	var body string
	err := st.QueryRow(ctx, stmtSelectCustomInstructions, scopeKey(cluster)).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("select instructions: %w", err)
	}
	return body, nil
}
