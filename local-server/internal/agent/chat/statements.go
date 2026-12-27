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

// Every statement chat issues, named once and prepared once on the app's DB
// (sqlstmt.Set). The text lives here and never at a call site.
package chat

import (
	"github.com/kubetail-org/kubetail/local-server/internal/lib/sqlstmt"
	"github.com/kubetail-org/kubetail/local-server/internal/services/settings"
)

// stmtID indexes statements.
type stmtID int

const (
	stmtInsertChat stmtID = iota
	stmtTouchChat
	stmtRenameChat
	stmtSetSandbox
	stmtSetPermissionMode
	stmtSetModel
	stmtDeleteChat
	stmtSelectChat
	stmtSelectChats
	stmtSelectChatIDsByCluster

	stmtNextSeq
	stmtBumpRevision
	stmtInsertMessage
	stmtInsertRun
	stmtInsertSubagentRun
	stmtInsertMonitorRun
	stmtSelectRunSettings
	stmtSelectChatRuns
	stmtSelectChatRun
	stmtSetRunSettings
	stmtDeleteRun
	stmtClaimRun
	stmtWriteContent
	stmtFlipRun
	stmtSettleRun
	stmtFailStrandedRuns
	stmtSelectMessages
	stmtSelectChatRevision
	stmtSelectAnswerByRequestKey
	stmtSelectNewestContext
	stmtSelectQuestion
	stmtSelectTailRuns
	stmtRequeueTailNotices
	stmtInsertRewoundRequests
	stmtSelectRewoundRequest
	stmtDeleteTailAnswers
	stmtDeleteTailRuns
	stmtDeleteTail

	stmtInsertLLMCall
	stmtCloseLLMCall
	stmtCloseStrandedLLMCalls

	stmtUpsertToolCall
	stmtCloseStrandedToolCalls
	stmtUpsertApproval
	stmtSelectToolCalls
	stmtSelectRunToolCalls
	stmtSelectViewCall
	stmtSelectSandboxActions
	stmtSelectRunSandboxActions

	stmtInsertTask
	stmtDeleteTask
	stmtFinishTask
	stmtMarkLostTasks
	stmtSelectWaitingNotices
	stmtMarkNotified

	stmtSelectNewestRun
	stmtSelectLastContextUse

	stmtSelectClusterAccepts
	stmtSelectMarkedClusterIDs
	stmtSelectClusterLive
	stmtSelectLiveClusterIDs

	stmtSelectToolSettings
	stmtSelectSandboxDefaultsRevision

	stmtSelectChatRules
	stmtInsertChatRule
	stmtDeleteChatRule
	stmtSelectAccountModes
	stmtSelectAlwaysRules
	stmtSelectAllowRules
	stmtSelectRuleUses
	numStmts int = iota
)

// chatColumns is the projection every chat read scans, in the
// order scanChat scans it. title and effort are nullable in the table and
// strings in Go. The last is whether any run of the chat waits on the user.
const chatColumns = `id, COALESCE(title, ''), mode, cluster_id, sandbox_json, permission_mode,
	provider, model, COALESCE(effort, ''), revision, created_at, updated_at,
	EXISTS (SELECT 1 FROM agent_runs w WHERE w.chat_id = chats.id AND w.status = 'waiting_approval')`

// The insert projections, in the order the helpers bind them.
const (
	messageColumns = `id, chat_id, seq, role, content_json, request_key, run_id, commit_revision, created_at`
	runColumns     = `id, agent_type, app_version, trigger, chat_id, trigger_message_id,
	provider, model, effort, dialect, sandbox_json, permission_mode, status, created_at`
	llmCallColumns  = `id, run_id, seq, provider, model, effort, started_at`
	toolCallColumns = `id, llm_call_id, position, runs_on, tool_name, contract_name, tool_use_id, arguments_json, working_directory, sandbox_json, environment_json, result, error_json,
	is_mutating, spawned_run_id, status, created_at, started_at, finished_at, shown_action_json`
	approvalColumns = `id, tool_call_id, kind, request_json, status, duration, reason, rule_id, created_at, decided_at`
)

// toolCallReadColumns is what a read of the calls scans, in toolCallsByRun's order:
// the run, the row with the subagent run it spawned, its approval's id, status and duration,
// NULL on an ungated call, then the task it started, NULL on every other, with a
// completed agent's report off the run sr it started, then what the call's run
// showed and a finished watch's result. The reads alias tool_calls
// t, llm_calls c, a call's own approval a and background_tasks b; order is the model's,
// (c.seq, t.position).
const toolCallReadColumns = `c.run_id, t.id, t.runs_on, t.tool_use_id, t.tool_name, t.contract_name, t.arguments_json, t.working_directory, t.sandbox_json, COALESCE(t.environment_json, ''), t.result, t.error_json,
	t.status, t.started_at, t.spawned_run_id, a.id, a.status, COALESCE(a.duration, ''), b.status, b.exit_code,
	CASE WHEN b.status = 'completed' THEN sr.result END, t.shown_action_json, b.result_json`

const toolCallReadFrom = ` FROM tool_calls t JOIN llm_calls c ON c.id = t.llm_call_id
	LEFT JOIN approvals a ON a.tool_call_id = t.id AND a.kind = 'call'
	LEFT JOIN background_tasks b ON b.tool_call_id = t.id
	LEFT JOIN agent_runs sr ON sr.id = t.spawned_run_id`

// sandboxActionReadColumns is what a read of the actions scans, in
// sandboxActionsByCall's order, over approvals a joined up to their run r. Only a
// pending action's body and diff are read: no other is served. A request that is
// not JSON is read as it is, for the read to refuse alone.
const sandboxActionReadColumns = `a.tool_call_id, a.id, a.status, COALESCE(a.duration, ''),
	CASE WHEN a.status = 'pending' OR NOT json_valid(a.request_json) THEN a.request_json
	ELSE json_remove(a.request_json, '$.write.body', '$.write.contentType', '$.diff', '$.cloud.body', '$.cloud.contentType') END,
	COALESCE(a.reason, ''), a.created_at, a.decided_at`

const sandboxActionReadFrom = ` FROM approvals a JOIN tool_calls t ON t.id = a.tool_call_id
	JOIN llm_calls c ON c.id = t.llm_call_id JOIN agent_runs r ON r.id = c.run_id`

// messageReadColumns is the public projection of a message: its row and the
// revision it was committed at, then what its run says — status, error, what it
// was asked to run, when it finished — NULL on a user message, which has no run; then the run's latest stop reason, a correlated
// subselect over its llm_calls; then the run's dialect, which reads the content's
// citations; then whether its run or a subagent's under it waits on the user. The
// reads alias messages as m and agent_runs as r.
const messageReadColumns = `m.id, m.chat_id, m.seq, m.role, m.content_json, m.run_id, m.commit_revision,
	r.status, r.error, r.provider, r.model, r.effort, r.finished_at, m.created_at,
	(SELECT c.stop_reason FROM llm_calls c WHERE c.run_id = m.run_id AND c.stop_reason IS NOT NULL ORDER BY c.seq DESC LIMIT 1),
	r.dialect,
	EXISTS (SELECT 1 FROM agent_runs w WHERE (w.id = m.run_id OR w.parent_run_id = m.run_id) AND w.status = 'waiting_approval')`

const messageReadFrom = ` FROM messages m LEFT JOIN agent_runs r ON r.id = m.run_id`

// selectChatRuns selects the runs where matches, off agent_runs r, as scanChatRun
// reads them; chat is the SQL for their chat's id. A run is active while it is
// unfinished, or a task one of its calls started still runs. CROSS JOIN fixes the
// order, so the read starts from the chat's few tasks and not its every call.
func selectChatRuns(chat, where string) string {
	return `SELECT r.id, r.chat_id, COALESCE(r.parent_run_id, ''),
	COALESCE((SELECT t.id FROM tool_calls t WHERE t.spawned_run_id = r.id), ''), r.status,
	r.finished_at IS NULL OR r.id IN (SELECT c.run_id FROM background_tasks b
		CROSS JOIN tool_calls t ON t.id = b.tool_call_id CROSS JOIN llm_calls c ON c.id = t.llm_call_id
		WHERE b.chat_id = ` + chat + ` AND b.status = 'running'),
	r.provider, r.model, COALESCE(r.effort, ''), r.sandbox_json, r.permission_mode, r.revision, r.created_at, r.started_at, r.finished_at
	FROM agent_runs r WHERE ` + where
}

// tailRunIDs is every run under the chat ?1's messages from seq ?2 on: each
// turn's, then its subagents'. Depth is one, since a subagent is offered no Agent.
const tailRunIDs = `SELECT r.id FROM agent_runs r JOIN messages m ON m.id = r.trigger_message_id
	WHERE m.chat_id = ?1 AND m.seq >= ?2
	UNION ALL
	SELECT c.id FROM agent_runs c JOIN agent_runs r ON c.parent_run_id = r.id JOIN messages m ON m.id = r.trigger_message_id
	WHERE m.chat_id = ?1 AND m.seq >= ?2`

// statements is the table: each id's text and the pool it is prepared on. A read
// that runs inside a write transaction is OnBoth — on the reader alone it would
// miss the transaction's own writes. statements_test.go refuses a write filed as a
// read.
var statements = []sqlstmt.Statement{
	stmtInsertChat: sqlstmt.OnWriter(`INSERT INTO chats (id, title, mode, cluster_id, sandbox_json, permission_mode, provider, model, effort, created_at, updated_at)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
	stmtTouchChat: sqlstmt.OnWriter(`UPDATE chats SET updated_at = ? WHERE id = ?`),
	// RETURNING, so the renamed row comes back from the write itself: a read beside it
	// is a second statement a concurrent delete can land between.
	stmtRenameChat: sqlstmt.OnWriter(`UPDATE chats SET title = ?, updated_at = ? WHERE id = ? RETURNING ` + chatColumns),
	// A set bumps the revision, so a window that made it knows its list watch
	// holds the write once it shows that revision or a later one.
	stmtSetSandbox:        sqlstmt.OnWriter(`UPDATE chats SET sandbox_json = ?, revision = revision + 1 WHERE id = ? RETURNING ` + chatColumns),
	stmtSetPermissionMode: sqlstmt.OnWriter(`UPDATE chats SET permission_mode = ?, revision = revision + 1 WHERE id = ? RETURNING ` + chatColumns),
	stmtSetModel:          sqlstmt.OnWriter(`UPDATE chats SET provider = ?, model = ?, effort = ?, revision = revision + 1 WHERE id = ? RETURNING ` + chatColumns),
	// The messages and runs go with the chat: ON DELETE CASCADE, and
	// foreign_keys(on) is in the writer's DSN. One statement, so the two tables'
	// references to each other are checked once both are gone.
	stmtDeleteChat:             sqlstmt.OnWriter(`DELETE FROM chats WHERE id = ?`),
	stmtSelectChat:             sqlstmt.OnBoth(`SELECT ` + chatColumns + ` FROM chats WHERE id = ?`),
	stmtSelectChats:            sqlstmt.OnReader(`SELECT ` + chatColumns + ` FROM chats ORDER BY updated_at DESC, id DESC`),
	stmtSelectChatIDsByCluster: sqlstmt.OnReader(`SELECT id FROM chats WHERE cluster_id = ?`),

	// Inside the send's transaction, so two sends cannot take one seq.
	stmtNextSeq: sqlstmt.OnBoth(`SELECT COALESCE(MAX(seq), -1) + 1 FROM messages WHERE chat_id = ?`),
	// Once per transaction that inserts or deletes the chat's message rows.
	stmtBumpRevision:  sqlstmt.OnWriter(`UPDATE chats SET revision = revision + 1 WHERE id = ? RETURNING revision`),
	stmtInsertMessage: sqlstmt.OnWriter(`INSERT INTO messages (` + messageColumns + `) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`),
	stmtInsertRun: sqlstmt.OnWriter(`INSERT INTO agent_runs (` + runColumns + `)
	VALUES (?, 'chat', ?, 'chat', ?, ?, ?, ?, ?, ?, ?, ?, 'queued', ?)`),
	// A subagent's run goes in running: the goroutine that runs it is the one
	// inserting it, so there is nothing to claim.
	stmtInsertSubagentRun: sqlstmt.OnWriter(`INSERT INTO agent_runs (id, parent_run_id, agent_type, app_version, trigger,
	chat_id, provider, model, effort, dialect, sandbox_json, permission_mode, task, status, created_at, started_at)
	VALUES (?, ?, ?, ?, 'agent', ?, ?, ?, ?, ?, ?, ?, ?, 'running', ?, ?)`),
	// A monitor's run goes in queued under its cluster, with no chat, and its
	// first round claims it as a turn's does.
	stmtInsertMonitorRun: sqlstmt.OnWriter(`INSERT INTO agent_runs (id, agent_type, app_version, trigger,
	cluster_id, provider, model, effort, dialect, sandbox_json, permission_mode, task, status, created_at)
	VALUES (?, 'monitor', ?, 'monitor', ?, ?, ?, ?, ?, ?, ?, ?, 'queued', ?)`),
	// OnBoth, since a subagent's insert reads its parent's in its transaction.
	stmtSelectRunSettings: sqlstmt.OnBoth(`SELECT sandbox_json, permission_mode FROM agent_runs WHERE id = ?`),
	stmtSelectChatRuns:    sqlstmt.OnReader(selectChatRuns(`?1`, `r.chat_id = ?1 ORDER BY r.created_at, r.id`)),
	// OnBoth, since a set reads the run in its transaction.
	stmtSelectChatRun:  sqlstmt.OnBoth(selectChatRuns(`r.chat_id`, `r.id = ?1 AND r.chat_id IS NOT NULL`)),
	stmtSetRunSettings: sqlstmt.OnWriter(`UPDATE agent_runs SET sandbox_json = ?, permission_mode = ?, revision = revision + 1 WHERE id = ?`),
	stmtDeleteRun:      sqlstmt.OnWriter(`DELETE FROM agent_runs WHERE id = ?`),
	// Guarded on queued, so a run a cancel settled first is not restarted.
	stmtClaimRun:     sqlstmt.OnWriter(`UPDATE agent_runs SET status = 'running', started_at = ? WHERE id = ? AND status = 'queued'`),
	stmtWriteContent: sqlstmt.OnWriter(`UPDATE messages SET content_json = ? WHERE id = ?`),
	// Between running and waiting_approval, while a command waits on the user.
	stmtFlipRun: sqlstmt.OnWriter(`UPDATE agent_runs SET status = ? WHERE id = ?`),
	// result is a subagent's final text, whole, before the call cuts it to fit; NULL
	// on a chat run.
	stmtSettleRun: sqlstmt.OnWriter(`UPDATE agent_runs SET status = ?, result = ?, error = ?, finished_at = ? WHERE id = ?`),
	// RETURNING the chat, so the watchers of each stranded chat can be told.
	stmtFailStrandedRuns: sqlstmt.OnWriter(`UPDATE agent_runs SET status = 'failed', error = ?, finished_at = ?
	WHERE status IN ('queued', 'running', 'waiting_approval') RETURNING chat_id`),
	stmtSelectMessages:     sqlstmt.OnReader(`SELECT ` + messageReadColumns + messageReadFrom + ` WHERE m.chat_id = ? ORDER BY m.seq`),
	stmtSelectChatRevision: sqlstmt.OnReader(`SELECT revision FROM chats WHERE id = ?`),
	// The message carrying the key, the run it triggered, and that run's answer — one
	// statement, so a delete committing between them cannot show a message with no
	// answer. The answer is aliased m so the projection is the transcript read's.
	stmtSelectAnswerByRequestKey: sqlstmt.OnBoth(`SELECT ` + messageReadColumns + `
	FROM messages u
	JOIN agent_runs r ON r.trigger_message_id = u.id
	JOIN messages m ON m.run_id = r.id
	WHERE u.request_key = ?`),
	// The context block is always its question's first: that is where it is read.
	// A block that opens with ?2, the Time section's heading, holds that alone.
	stmtSelectNewestContext: sqlstmt.OnBoth(`SELECT json_extract(q.content_json, '$[0].text'),
	EXISTS (SELECT 1 FROM messages a, json_each(a.content_json) b
		WHERE a.chat_id = ?1 AND a.role = 'assistant' AND a.seq > q.seq AND json_extract(b.value, '$.type') = 'context')
	FROM messages q
	WHERE q.chat_id = ?1 AND q.role = 'user' AND json_extract(q.content_json, '$[0].type') = 'context'
	AND instr(json_extract(q.content_json, '$[0].text'), ?2) != 1
	ORDER BY q.seq DESC LIMIT 1`),
	// A resend's: the question it asks again from, the runs it deletes, then the
	// tail itself.
	stmtSelectQuestion: sqlstmt.OnReader(`SELECT seq, role FROM messages WHERE id = ? AND chat_id = ?`),
	stmtSelectTailRuns: sqlstmt.OnReader(tailRunIDs),
	// A notice a tail run told reached the model only in rows the tail takes. A
	// tail task's row goes with its run; a kept one's notice waits again.
	stmtRequeueTailNotices: sqlstmt.OnWriter(`UPDATE background_tasks SET notified_at = NULL, notified_run_id = NULL
	WHERE chat_id = ?1 AND notified_run_id IN (` + tailRunIDs + `)`),
	stmtInsertRewoundRequests: sqlstmt.OnWriter(`INSERT INTO rewound_requests (request_key, chat_id)
	SELECT request_key, chat_id FROM messages WHERE chat_id = ? AND seq >= ? AND request_key IS NOT NULL`),
	// OnBoth, since a send's lookup runs inside its transaction too.
	stmtSelectRewoundRequest: sqlstmt.OnBoth(`SELECT 1 FROM rewound_requests WHERE request_key = ?`),
	// A tail goes in three statements, in the order the references run: the
	// answers, which name their runs; the runs, which name their questions and
	// take their calls, tasks and subagents with them; then the questions.
	stmtDeleteTailAnswers: sqlstmt.OnWriter(`DELETE FROM messages WHERE chat_id = ? AND seq >= ? AND run_id IS NOT NULL`),
	stmtDeleteTailRuns: sqlstmt.OnWriter(`DELETE FROM agent_runs
	WHERE trigger_message_id IN (SELECT id FROM messages WHERE chat_id = ? AND seq >= ?)`),
	stmtDeleteTail: sqlstmt.OnWriter(`DELETE FROM messages WHERE chat_id = ? AND seq >= ?`),

	stmtInsertLLMCall: sqlstmt.OnWriter(`INSERT INTO llm_calls (` + llmCallColumns + `) VALUES (?, ?, ?, ?, ?, ?, ?)`),
	stmtCloseLLMCall: sqlstmt.OnWriter(`UPDATE llm_calls SET model = ?, stop_reason = ?, error = ?, server_uses_json = ?,
	input_token_count = ?, cache_read_token_count = ?, cache_write_token_count = ?, output_token_count = ?, first_chunk_at = ?, finished_at = ?
	WHERE id = ?`),
	// A call still open at startup belongs to a process that is gone.
	stmtCloseStrandedLLMCalls: sqlstmt.OnWriter(`UPDATE llm_calls SET error = ?, finished_at = ? WHERE finished_at IS NULL`),

	// A tool call's row is written whole every time: the running row before the tool
	// runs, the outcome after, and again at settlement, which heals a write that was
	// lost. A call the loop refused without running has no earlier row, and the same
	// statement writes its first. working_directory and environment_json are written
	// with the first row and never after. sandbox_json is the entry's on every
	// write: confined with the first row, and what the call is authorized from the
	// row that marks it running, so every later write keeps both.
	// spawned_run_id is the entry's, which carries the link from the subagent's
	// insert on, so every later write keeps it.
	stmtUpsertToolCall: sqlstmt.OnWriter(`INSERT INTO tool_calls (` + toolCallColumns + `)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(id) DO UPDATE SET
	tool_name = excluded.tool_name, tool_use_id = excluded.tool_use_id, arguments_json = excluded.arguments_json, sandbox_json = excluded.sandbox_json,
	result = excluded.result, error_json = excluded.error_json, is_mutating = excluded.is_mutating,
	spawned_run_id = excluded.spawned_run_id, status = excluded.status,
	started_at = excluded.started_at, finished_at = excluded.finished_at, shown_action_json = excluded.shown_action_json`),
	stmtCloseStrandedToolCalls: sqlstmt.OnWriter(`UPDATE tool_calls SET status = 'failed', error_json = ?, finished_at = ?
	WHERE finished_at IS NULL AND runs_on = 'local_server'`),
	// An approval is written whole like its call: pending with the request, then the
	// decision, then again at the settle.
	stmtUpsertApproval: sqlstmt.OnWriter(`INSERT INTO approvals (` + approvalColumns + `) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(id) DO UPDATE SET status = excluded.status, duration = excluded.duration, reason = excluded.reason,
	rule_id = excluded.rule_id, decided_at = excluded.decided_at`),
	// A chat's calls, beside its messages. OnBoth, since the repeated send's read
	// runs inside the send's transaction.
	stmtSelectToolCalls: sqlstmt.OnBoth(`SELECT ` + toolCallReadColumns + toolCallReadFrom + `
	JOIN agent_runs r ON r.id = c.run_id WHERE r.chat_id = ? ORDER BY c.run_id, c.seq, t.position`),
	// A run's calls and its subagents', which its answer lists too.
	stmtSelectRunToolCalls: sqlstmt.OnBoth(`SELECT ` + toolCallReadColumns + toolCallReadFrom + `
	JOIN agent_runs r ON r.id = c.run_id WHERE r.id = ?1 OR r.parent_run_id = ?1 ORDER BY c.run_id, c.seq, t.position`),
	// A call of the chat by id, with what its run showed and, for a watch, its
	// task's result. OnBoth: Send reads it inside its write transaction.
	stmtSelectViewCall: sqlstmt.OnBoth(`SELECT COALESCE(t.tool_use_id, ''), t.tool_name, t.contract_name, t.shown_action_json, b.result_json FROM tool_calls t
	JOIN llm_calls l ON l.id = t.llm_call_id JOIN agent_runs r ON r.id = l.run_id
	LEFT JOIN background_tasks b ON b.tool_call_id = t.id
	WHERE t.id = ? AND r.chat_id = ?`),
	// The sandbox actions of the same calls, in the order asked.
	stmtSelectSandboxActions: sqlstmt.OnBoth(`SELECT ` + sandboxActionReadColumns + sandboxActionReadFrom + `
	WHERE a.kind = 'action' AND r.chat_id = ? ORDER BY a.created_at, a.id`),
	stmtSelectRunSandboxActions: sqlstmt.OnBoth(`SELECT ` + sandboxActionReadColumns + sandboxActionReadFrom + `
	WHERE a.kind = 'action' AND (r.id = ?1 OR r.parent_run_id = ?1) ORDER BY a.created_at, a.id`),

	// A task's row goes in running before its process starts, and is deleted when
	// the start fails, so no row stands for a process that never ran.
	stmtInsertTask: sqlstmt.OnWriter(`INSERT INTO background_tasks (id, chat_id, tool_call_id, output_path, status, started_at)
	VALUES (?, ?, ?, ?, 'running', ?)`),
	stmtDeleteTask: sqlstmt.OnWriter(`DELETE FROM background_tasks WHERE id = ?`),
	// A notice the model's TaskStop told is told only while that run is there: a
	// resend that deleted it, while the task was still ending, took the result.
	stmtFinishTask: sqlstmt.OnWriter(`UPDATE background_tasks SET status = ?1, stopped_by = ?2, exit_code = ?3, finished_at = ?4,
	notified_at = CASE WHEN ?6 IS NULL OR EXISTS (SELECT 1 FROM agent_runs WHERE id = ?6) THEN ?5 END,
	notified_run_id = (SELECT id FROM agent_runs WHERE id = ?6), result_json = ?7
	WHERE id = ?8`),
	// A task still running at startup belongs to a process that is gone. RETURNING the
	// chat, so the watchers of each chat can be told.
	stmtMarkLostTasks: sqlstmt.OnWriter(`UPDATE background_tasks SET status = 'lost', finished_at = ?
	WHERE status = 'running' RETURNING chat_id`),
	// A chat's finished tasks whose notices have not reached the model, with the
	// call that started each, for what it ran, the Agent call a that ran it when
	// a subagent's call did, the run r an Agent call started, which marks the task
	// an agent's, for its report and error, and whether the call's own run answered a question a user sent (its
	// trigger carries a request key), then what the call's run showed and a watch's
	// result; in the order they ended. The tool_use_id is
	// a's then, the one call of the two the model reading the notice saw. OnBoth,
	// since a send reads them inside its transaction.
	stmtSelectWaitingNotices: sqlstmt.OnBoth(`SELECT b.id, COALESCE(a.tool_use_id, t.tool_use_id), b.output_path, b.status,
	b.stopped_by, b.exit_code, t.id, t.tool_name, t.contract_name, t.arguments_json, t.working_directory, a.tool_name, a.contract_name, a.arguments_json,
	r.id IS NOT NULL, r.result, r.error,
	EXISTS (SELECT 1 FROM agent_runs p JOIN messages q ON q.id = p.trigger_message_id
		WHERE p.id = c.run_id AND q.request_key IS NOT NULL), t.shown_action_json, b.result_json
	FROM background_tasks b JOIN tool_calls t ON t.id = b.tool_call_id
	JOIN llm_calls c ON c.id = t.llm_call_id
	LEFT JOIN tool_calls a ON a.spawned_run_id = c.run_id
	LEFT JOIN agent_runs r ON r.id = t.spawned_run_id
	WHERE b.chat_id = ? AND b.status <> 'running' AND b.notified_at IS NULL
	ORDER BY b.finished_at, b.id`),
	stmtMarkNotified: sqlstmt.OnWriter(`UPDATE background_tasks SET notified_at = ?, notified_run_id = ?
	WHERE chat_id = ? AND status <> 'running' AND notified_at IS NULL`),
	// The chat's newest turn, and whether its first model call ended on an error. The join
	// through messages reaches the chat's own runs alone.
	stmtSelectNewestRun: sqlstmt.OnBoth(`SELECT r.status, COALESCE(r.error, ''), r.provider, r.model,
	EXISTS (SELECT 1 FROM llm_calls c WHERE c.run_id = r.id AND c.seq = 0 AND c.error IS NOT NULL)
	FROM agent_runs r JOIN messages m ON m.run_id = r.id
	WHERE m.chat_id = ? AND m.seq < ? ORDER BY m.seq DESC LIMIT 1`),
	// The newest reported call among the chat's succeeded turns on a provider that
	// ran no server tool: inside one request the provider samples again after each
	// server call, and whether its usage counts the chat once or once per sampling
	// is unverified. The join through messages reaches the chat's own runs alone: a
	// subagent's has no message.
	stmtSelectLastContextUse: sqlstmt.OnBoth(`SELECT c.input_token_count, c.cache_read_token_count, c.cache_write_token_count, c.output_token_count
	FROM llm_calls c JOIN agent_runs r ON r.id = c.run_id JOIN messages m ON m.run_id = r.id
	WHERE m.chat_id = ? AND m.seq < ? AND r.provider = ? AND r.status = 'succeeded' AND c.input_token_count IS NOT NULL
	AND NOT EXISTS (SELECT 1 FROM json_each(c.server_uses_json) WHERE value > 0)
	ORDER BY m.seq DESC, c.seq DESC LIMIT 1`),

	// A send lands under a cluster that exists and is not marked, and is refused
	// on one turned off; inside the send's transaction, so neither change can
	// commit between the check and the rows.
	stmtSelectClusterAccepts: sqlstmt.OnBoth(`SELECT is_enabled FROM clusters WHERE id = ? AND delete_requested_at IS NULL`),

	// The clusters whose chats the sweeper deletes.
	stmtSelectMarkedClusterIDs: sqlstmt.OnReader(`SELECT id FROM clusters WHERE delete_requested_at IS NOT NULL ORDER BY id`),
	// A monitor's run checks its cluster inside the transaction that inserts it,
	// as a send does.
	stmtSelectClusterLive: sqlstmt.OnBoth(`SELECT 1 FROM clusters WHERE id = ? AND delete_requested_at IS NULL`),
	// The clusters a monitor may be kept under: the sweeper ends every other.
	stmtSelectLiveClusterIDs: sqlstmt.OnReader(`SELECT id FROM clusters WHERE delete_requested_at IS NULL`),

	// Every tool's setting for every cluster (services/toolsettings writes
	// them). OnBoth, since a send reads them in the transaction that reserves
	// its turn.
	stmtSelectToolSettings: sqlstmt.OnBoth(settings.SelectToolSettings),
	// The sandbox defaults' revision (services/settings writes it). OnBoth,
	// since a create compares it in its transaction.
	stmtSelectSandboxDefaultsRevision: sqlstmt.OnBoth(settings.SelectSandboxDefaultsRevision),

	// OnBoth, since a rule's write reads the chat's rules in its transaction.
	stmtSelectChatRules: sqlstmt.OnBoth(`SELECT ` + settings.RuleColumns + ` FROM permission_rules WHERE chat_id = ? ORDER BY created_at, id`),
	stmtInsertChatRule: sqlstmt.OnWriter(`INSERT INTO permission_rules (` + settings.RuleColumns + `, chat_id, created_at, updated_at)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
	stmtDeleteChatRule: sqlstmt.OnWriter(`DELETE FROM permission_rules WHERE chat_id = ? AND id = ?`),
	// The account's mode and the always rules (services/settings writes them).
	// OnBoth, since a decision reads them with the chat's own mode and rules,
	// and an answer in the transaction that writes its rule.
	stmtSelectAccountModes: sqlstmt.OnBoth(settings.SelectAccountModes),
	stmtSelectAlwaysRules:  sqlstmt.OnBoth(settings.SelectAlwaysRules),
	// The chat's allow rules and the always ones, in the order written, each
	// with whether it is an always rule.
	stmtSelectAllowRules: sqlstmt.OnReader(`SELECT ` + settings.RuleColumns + `, chat_id IS NULL FROM permission_rules
	WHERE effect = 'allow' AND (chat_id = ? OR chat_id IS NULL) ORDER BY created_at, id`),
	// How often each rule allowed one of the chat's actions, its subagents'
	// included: what ran, allowed unasked or approved.
	stmtSelectRuleUses: sqlstmt.OnReader(`SELECT a.rule_id, COUNT(*)` + sandboxActionReadFrom + `
	WHERE r.chat_id = ? AND a.status IN ('allowed', 'approved') AND a.rule_id IS NOT NULL GROUP BY a.rule_id`),
}

// stmts issues the set's statements, on the pools or inside a transaction.
type stmts = sqlstmt.Stmts[stmtID]
