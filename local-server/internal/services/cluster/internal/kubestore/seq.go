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

// The file's write counter: the position a row is stamped with.
package kubestore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// nextSeq takes the next position. One per write transaction, taken before anything it
// stamps or logs, so rows committed together share a number. The counter is in the file
// rather than in memory, so there is nothing to initialize at open and nothing to reason
// about between goroutines — the writer pool's single connection serializes it.
//
// It is ours, and it is **not** resource_version: that is Kubernetes' own string from the
// cluster's etcd, neither ours nor ordered.
func nextSeq(ctx context.Context, st stmts) (int64, error) {
	var seq int64
	if err := st.QueryRow(ctx, stmtNextSeq).Scan(&seq); err != nil {
		return 0, fmt.Errorf("take write position: %w", err)
	}
	return seq, nil
}

// head is the counter itself — the position everything committed is at or below. A
// rolled-back transaction leaves a gap below it, which costs a reader nothing: it asks
// for positions ABOVE its cursor, and nothing is ever stamped above the head.
//
// A missing counter is an error, not a zero. The migration seeds it, so absence means
// the file is not one we wrote — and a head of 0 says nothing has ever been written,
// which leaves a reader asking for nothing and serving a stale table forever.
func head(ctx context.Context, st stmts) (int64, error) {
	var seq int64
	err := st.QueryRow(ctx, stmtSelectSeq).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errors.New("read write position: the counter is missing")
	}
	if err != nil {
		return 0, fmt.Errorf("read write position: %w", err)
	}
	return seq, nil
}
