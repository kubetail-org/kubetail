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

package bell

// The counter's SQL, which a source's statements embed so that each change
// takes its position in the transaction that makes it visible. app.db has one
// writer, so the positions follow the order the transactions commit.
const (
	// LastSeqSQL is bell_seq's last position, 0 before the first: a subquery.
	LastSeqSQL = `(SELECT coalesce(max(last), 0) FROM bell_seq)`
	// TakeSeqSQL takes the next position and returns it.
	TakeSeqSQL = `INSERT INTO bell_seq (id, last) VALUES (1, 1)
	ON CONFLICT (id) DO UPDATE SET last = last + 1 RETURNING last`
)

// RaiseSeqSQL is a statement that raises bell_seq's last to highest, a subquery
// of one value that is NULL when there is none. A statement that numbers many
// rows past LastSeqSQL runs it next, in the same transaction.
func RaiseSeqSQL(highest string) string {
	return `INSERT INTO bell_seq (id, last) SELECT 1, ` + highest + ` WHERE ` + highest + ` IS NOT NULL
	ON CONFLICT (id) DO UPDATE SET last = max(last, excluded.last)`
}
