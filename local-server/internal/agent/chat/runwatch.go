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

// A chat's runs as they are read: each run whole, with the settings it works
// under, and the watch that serves them.
package chat

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ChatRun is a run of a chat as the reads serve it. Comparable by value, since
// the watch diff is ==.
type ChatRun struct {
	ID     RunID
	ChatID ChatID
	// ParentID is the run that started a subagent's, and AgentCallID the Agent
	// call it is under; "" on every other run.
	ParentID    RunID
	AgentCallID ToolCallID
	Status      RunStatus
	// Active is whether the run is unfinished or a task it started still runs: a
	// command works under its run's settings past the run's end.
	Active     bool
	ProviderID string
	ModelID    string
	Effort     string
	RunSettings
	// Revision moves up with each set of the run's settings, so a watch frame at or
	// past the revision a set returned holds that set or a later one.
	Revision  int64
	CreatedAt time.Time
	// StartedAt and FinishedAt are zero until the run starts and finishes.
	StartedAt  time.Time
	FinishedAt time.Time
}

// ParentRunID is the run that started this one, nil for a run a message or a
// notice started.
func (r ChatRun) ParentRunID() *RunID {
	if r.ParentID == "" {
		return nil
	}
	return &r.ParentID
}

// ParentToolCallID is the Agent call that started a subagent's run, nil for every
// other.
func (r ChatRun) ParentToolCallID() *ToolCallID {
	if r.AgentCallID == "" {
		return nil
	}
	return &r.AgentCallID
}

func scanChatRun(s scanner) (ChatRun, error) {
	var (
		r                     ChatRun
		sandbox, mode         string
		createdAt             int64
		startedAt, finishedAt sql.NullInt64
	)
	if err := s.Scan(&r.ID, &r.ChatID, &r.ParentID, &r.AgentCallID, &r.Status, &r.Active, &r.ProviderID, &r.ModelID, &r.Effort,
		&sandbox, &mode, &r.Revision, &createdAt, &startedAt, &finishedAt); err != nil {
		return ChatRun{}, err
	}
	r.RunSettings = decodeRunSettings(sandbox, mode)
	r.CreatedAt = fromMillis(createdAt)
	if startedAt.Valid {
		r.StartedAt = fromMillis(startedAt.Int64)
	}
	if finishedAt.Valid {
		r.FinishedAt = fromMillis(finishedAt.Int64)
	}
	return r, nil
}

// listChatRuns is every run of the chat, oldest first.
func listChatRuns(ctx context.Context, st stmts, id ChatID) ([]ChatRun, error) {
	rows, err := st.Query(ctx, stmtSelectChatRuns, string(id))
	if err != nil {
		return nil, fmt.Errorf("chat runs: %w", err)
	}
	defer rows.Close()

	var out []ChatRun
	for rows.Next() {
		r, err := scanChatRun(rows)
		if err != nil {
			return nil, fmt.Errorf("chat runs: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("chat runs: %w", err)
	}
	return out, nil
}

// requireChatRun is the run as the watch serves it: ErrRunGone for a monitor's
// and one that is gone.
func requireChatRun(ctx context.Context, st stmts, id RunID) (ChatRun, error) {
	r, err := scanChatRun(st.QueryRow(ctx, stmtSelectChatRun, string(id)))
	if errors.Is(err, sql.ErrNoRows) {
		return ChatRun{}, ErrRunGone
	}
	if err != nil {
		return ChatRun{}, fmt.Errorf("chat run: %w", err)
	}
	return r, nil
}

// WatchRunCollection streams every run of one chat, then every change to them.
func (s *service) WatchRunCollection(ctx context.Context, chatID ChatID) (*Stream[ChatRunCollectionWatchFrame], error) {
	return newStream(s, ctx, func(ctx context.Context, out chan<- ChatRunCollectionWatchFrame) error {
		return pumpCollection(ctx, s, out, runsKey(chatID), newRunFold(), func(ctx context.Context) ([]ChatRun, error) {
			return listChatRuns(ctx, s.store.Stmts(), chatID)
		})
	}), nil
}
