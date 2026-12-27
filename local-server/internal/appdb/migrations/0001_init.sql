-- Copyright 2024 The Kubetail Authors
--
-- Licensed under the Apache License, Version 2.0 (the "License");
-- you may not use this file except in compliance with the License.
-- You may obtain a copy of the License at
--
--     http://www.apache.org/licenses/LICENSE-2.0
--
-- Unless required by applicable law or agreed to in writing, software
-- distributed under the License is distributed on an "AS IS" BASIS,
-- WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
-- See the License for the specific language governing permissions and
-- limitations under the License.

-- app.db is the durable, app-level SQLite database (one schema_migrations
-- sequence, owned by internal/appdb). Timestamps are unix millis. Every name
-- follows docs/schema-naming.md.
--
-- Edited in place until desktop/v0.1.0 ships it. From then on it is never
-- edited: a form change is the next numbered file here
-- (docs/adr/2026-11-08-a-shipped-schema-changes-only-by-a-new-migration.md).

-- clusters: every cluster the app knows. This table owns a cluster's identity and
-- the user's choices; the beehive store holds one runtime object per row (probe
-- status, caches, kinds), named by the row's id and kept in step by the mirror.
--
-- id is a UUIDv7 minted by appdb.NewID (a cloud row copies the cloud's id).
-- source says how the row was created and how its credentials resolve:
-- 'kubeconfig' is a context in this device's kubeconfig and source_key its name;
-- 'cloud' is a cluster in the user's cloud account, with a NULL source_key.
-- UNIQUE (source, source_key) claims a context once; NULLs are distinct in a
-- unique index, so cloud rows are not constrained by it.
--
-- name is the display name the user set; NULL shows the context name instead.
-- is_enabled and is_sync_enabled default on, so a found context appears in the picker
-- without being switched on first. Whether the monitor reads the cluster is its
-- target's switch, monitor_targets.is_enabled.
-- updated_at moves on every user edit and never on a reconcile.
--
-- delete_requested_at is set when the user deletes the cluster. The row stays,
-- marked, until the runtime object and its caches are gone and no chat references
-- it; meanwhile it holds its (source, source_key) claim, so the importer cannot
-- re-create the context mid-teardown. The mirror deletes the row last.
--
-- is_default marks the user's default cluster: a new window with no cluster of its
-- own opens on it. The partial unique index allows at most one marked row. A row
-- marked for deletion or disabled is never the default: the write that marks or
-- disables it clears is_default too.
--
-- Credentials are NOT stored here: a kubeconfig row resolves them through its
-- context.
CREATE TABLE clusters (
  id                  TEXT    PRIMARY KEY,
  source              TEXT    NOT NULL CHECK (source IN ('kubeconfig', 'cloud')),
  source_key          TEXT,
  name                TEXT,
  is_enabled          INTEGER NOT NULL DEFAULT 1 CHECK (is_enabled IN (0, 1)),
  is_sync_enabled     INTEGER NOT NULL DEFAULT 1 CHECK (is_sync_enabled IN (0, 1)),
  created_at          INTEGER NOT NULL,
  updated_at          INTEGER NOT NULL,
  delete_requested_at INTEGER,
  is_default          INTEGER NOT NULL DEFAULT 0 CHECK (is_default IN (0, 1)),
  UNIQUE (source, source_key)
) STRICT, WITHOUT ROWID;

CREATE UNIQUE INDEX clusters_is_default ON clusters (is_default) WHERE is_default = 1;

-- chats: a thread of messages and the runs they triggered. mode is which of
-- the app's two modes lists it, fixed at creation and checked by the column; cluster_id
-- is the clusters row it was started under, fixed at creation too. The cascade is the
-- backstop: the sweeper empties a marked cluster before its row goes. A chat has no
-- dialect of its own: each run records the one it ran on. title is NULL until
-- something sets one; the service reads it as ''. sandbox_json and permission_mode
-- are what the chat's next run starts with; an active run holds its own.
-- sandbox_json is the sandbox record, {"schemaVersion", "enabled", "capabilities": {"fullNetwork"}}:
-- enabled false runs commands outside the sandbox, each asking first, and a
-- capability is what sandboxed commands reach beyond it, kept while enabled is
-- false. The record carries its own version and is always written whole; one
-- Kubetail cannot use reads as in the sandbox. updated_at moves when a
-- message is posted or a run settles, never on a reconcile or a switch. revision
-- orders a read of the transcript against a commit: each transaction that inserts
-- or deletes a message row of the chat adds one to it, once. permission_mode is
-- by name, as permission_modes.mode spells it: a cluster's mode only starts a new
-- chat, and a cloud account's mode still caps a run's actions on that account. The schema enumerates nothing: a mode Kubetail cannot
-- use reads as read-only. provider / model / effort are the chat's model, what a
-- notice turn runs on; effort is NULL where the model has no such knob. Each run
-- records its own model.
CREATE TABLE chats (
  id                  TEXT    PRIMARY KEY,
  cluster_id          TEXT    NOT NULL REFERENCES clusters(id) ON DELETE CASCADE,
  mode                TEXT    NOT NULL CHECK (mode IN ('chat', 'dashboard')),
  title               TEXT,
  sandbox_json        TEXT    NOT NULL CHECK (json_valid(sandbox_json) AND json_type(sandbox_json) = 'object'),
  permission_mode     TEXT    NOT NULL,
  provider            TEXT    NOT NULL,
  model               TEXT    NOT NULL,
  effort              TEXT,
  revision            INTEGER NOT NULL DEFAULT 0,
  created_at          INTEGER NOT NULL,
  updated_at          INTEGER NOT NULL
) STRICT, WITHOUT ROWID;

-- The chat list's order, tiebreak included.
CREATE INDEX chats_updated_at ON chats (updated_at, id);
CREATE INDEX chats_cluster    ON chats (cluster_id);

-- agent_runs: one execution of an agent. A chat run answers the user message named
-- by trigger_message_id — UNIQUE, so a message starts at most one run however many
-- times its request is replayed; the request's own idempotency is messages.request_key.
-- Plain REFERENCES both ways between messages and runs: the pair goes with its
-- chat and neither is deleted alone.
--
-- provider / model / effort are what was requested; effort is NULL where the model
-- has no such knob. dialect is the llm.Dialect of the provider the run was sent to,
-- which reads the run's stored content (its citations and payloads) after that
-- provider has left the catalog. Its CHECK refuses the empty string alone: the set
-- of dialects is llm's to list. app_version is the build that ran, and agent_type names the
-- agent definition (prompt, tools) that ran, which lives in code; together they say
-- what produced the run.
--
-- sandbox_json and permission_mode are what the run works under, each as chats
-- holds it: its chat's when a send or a notice starts it, its parent run's for a
-- child agent, and read-only in the sandbox with every capability off for a
-- monitor. The insert names both, and only a set of the run changes them.
--
-- Lifecycle: queued -> running -> succeeded | failed | cancelled, and running <->
-- waiting_approval once a mutating tool call can wait on the user. The chat turn's
-- goroutine claims its own queued run (UPDATE ... WHERE status = 'queued'); there is
-- no worker queue yet. A cancel that lands before the claim settles the run cancelled
-- from queued. On startup every run still queued, running or waiting_approval is
-- failed: the process that owned it is gone and nothing resumes a queued run.
-- A child agent's run (trigger 'agent') is inserted running under its parent_run_id
-- and the parent's chat, with the task it was handed; result is its final
-- text. A monitor's run (trigger 'monitor') is inserted queued under its
-- cluster, with no chat and no message; task is its brief and result its
-- report. cluster_id is set on a monitor's run alone: a chat's and a subagent's
-- cluster is their chat's.
CREATE TABLE agent_runs (
  id              TEXT    PRIMARY KEY,
  parent_run_id   TEXT    REFERENCES agent_runs(id) ON DELETE CASCADE,
  agent_type      TEXT    NOT NULL,
  app_version     TEXT    NOT NULL,
  trigger         TEXT    NOT NULL CHECK (trigger IN ('chat', 'monitor', 'agent')),
  chat_id         TEXT    REFERENCES chats(id) ON DELETE CASCADE,
  cluster_id      TEXT    REFERENCES clusters(id) ON DELETE CASCADE,
  trigger_message_id
                  TEXT    UNIQUE REFERENCES messages(id),

  provider        TEXT    NOT NULL,
  model           TEXT    NOT NULL,
  effort          TEXT,
  dialect         TEXT    NOT NULL CHECK (dialect <> ''),
  sandbox_json    TEXT    NOT NULL CHECK (json_valid(sandbox_json) AND json_type(sandbox_json) = 'object'),
  permission_mode TEXT    NOT NULL,
  -- Counts the sets of sandbox_json and permission_mode since the insert.
  revision        INTEGER NOT NULL DEFAULT 0,

  task            TEXT,
  result          TEXT,
  error           TEXT,
  status          TEXT    NOT NULL DEFAULT 'queued'
                          CHECK (status IN ('queued', 'running', 'waiting_approval',
                                            'succeeded', 'failed', 'cancelled')),

  created_at      INTEGER NOT NULL,
  started_at      INTEGER,
  finished_at     INTEGER,

  CHECK ((trigger = 'monitor') = (chat_id IS NULL)),
  CHECK ((trigger = 'monitor') = (cluster_id IS NOT NULL))
) STRICT;

CREATE INDEX agent_runs_parent_run ON agent_runs (parent_run_id);
CREATE INDEX agent_runs_cluster    ON agent_runs (cluster_id);
CREATE INDEX agent_runs_chat       ON agent_runs (chat_id);
-- The startup sweep's runs, so it reads only what a crash left unfinished.
CREATE INDEX agent_runs_unfinished ON agent_runs (status) WHERE status IN ('queued', 'running', 'waiting_approval');
-- The chat list marks a chat with a run waiting on the user, on every read.
CREATE INDEX agent_runs_waiting_approval ON agent_runs (chat_id) WHERE status = 'waiting_approval';

-- messages: the transcript. A message is what a client posts; a run is what the
-- server does about it, so a message's streaming/failed state is its run's status
-- and there is no status column here.
--
-- content_json is the content blocks exactly as they went over the wire.
-- seq is the transcript order: a per-chat counter the posting transaction
-- assigns from MAX(seq). The single writer serializes it, so it needs no clock; ids
-- are identity alone. request_key is the client's idempotency key on every message a
-- client posts — a UUID the client minted, so a retry finds its first attempt — and
-- NULL on messages the server writes. run_id is the run that produced an assistant
-- message; NULL on a user message, whose run is found through
-- agent_runs.trigger_message_id.
--
-- A post inserts the user message, its queued run and the assistant row with
-- content_json '[]' in one transaction, so a replayed key never finds half of them.
-- commit_revision is the chat's revision that transaction committed, set at insert
-- and never written again.
CREATE TABLE messages (
  id              TEXT    PRIMARY KEY,
  chat_id         TEXT    NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
  seq             INTEGER NOT NULL,
  role            TEXT    NOT NULL CHECK (role IN ('user', 'assistant')),
  content_json    TEXT    NOT NULL,
  request_key     TEXT    UNIQUE,
  run_id          TEXT    REFERENCES agent_runs(id),
  commit_revision INTEGER NOT NULL DEFAULT 0,
  created_at      INTEGER NOT NULL,
  UNIQUE (chat_id, seq)
) STRICT;
CREATE INDEX messages_run ON messages (run_id);

-- rewound_requests: the request_key of each question a rewind deleted, so a
-- retry of it is told its turn is gone instead of asking it again. The keys go
-- with their chat, after which a retry is a fresh send.
CREATE TABLE rewound_requests (
  request_key TEXT PRIMARY KEY,
  chat_id     TEXT NOT NULL REFERENCES chats(id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;
CREATE INDEX rewound_requests_chat ON rewound_requests (chat_id);

-- llm_calls: one row per request to a model provider, under the run that made it.
-- The source of truth for token usage. The row is inserted before the provider is
-- contacted and written whole again when the call ends, so a call in flight has a
-- NULL finished_at; the next start closes one the process died under with error
-- 'stranded'. seq is the call's position in its run, assigned by the writer: a
-- run's call order is (run_id, seq), never its ids, which are minted wherever the
-- run happens to be running.
--
-- provider / effort are what was sent; model is what the provider said it served,
-- else what was asked for. stop_reason is the provider's, set only when a reply
-- arrived. error is the client side's, as safe plain text: a provider refusal, a
-- dropped stream, 'cancelled', 'stranded'. request, response and cost_usd_micros
-- are reserved and NULL.
--
-- input_token_count counts UNCACHED input only; the total the model read is the
-- three input columns summed. The four token counts are NULL together when the provider
-- reported no usage, when the reply broke off, or when the report was inconsistent
-- (cache counts past the input); a reported zero is 0. server_uses_json is how many
-- times the provider ran each server tool for the call, a JSON object from the
-- tool's name to its count, holding the tools its usage reports; NULL where it
-- reports none.
--
-- first_chunk_at is the first text or thinking chunk, NULL on a call that showed
-- nothing before it ended.
CREATE TABLE llm_calls (
  id                      TEXT    PRIMARY KEY,
  run_id                  TEXT    NOT NULL REFERENCES agent_runs(id) ON DELETE CASCADE,
  seq                     INTEGER NOT NULL,

  provider                TEXT    NOT NULL,
  model                   TEXT    NOT NULL,
  effort                  TEXT,
  request                 TEXT,
  response                TEXT,
  stop_reason             TEXT,
  error                   TEXT,

  input_token_count       INTEGER,
  cache_read_token_count  INTEGER,
  cache_write_token_count INTEGER,
  output_token_count      INTEGER,
  server_uses_json        TEXT,
  cost_usd_micros         INTEGER,

  started_at              INTEGER NOT NULL,
  first_chunk_at          INTEGER,
  finished_at             INTEGER
) STRICT;

CREATE UNIQUE INDEX llm_calls_run_seq ON llm_calls (run_id, seq);
-- The startup sweep's calls, so it reads only what a crash left unfinished.
CREATE INDEX llm_calls_unfinished ON llm_calls (id) WHERE finished_at IS NULL;

-- tool_calls: every tool the model invoked — the audit trail of what touched the
-- cluster. The owning run is reached through llm_call_id, the model call that
-- asked. A call that runs is inserted 'running' immediately before it executes,
-- and nothing runs when that write fails; it is written whole again with its
-- result or error. A call the loop refused without running it (budget, not-run,
-- unknown-tool) is 'failed' with no started_at, written at settlement.
-- arguments_json is the call's input; result is what the model read, plain text, on
-- every closed row, a refusal included; error_json is a JSON object, the loop's refusal
-- ({"error":"timeout"}, {"error":"cancelled"}, {"error":"stranded"}) or
-- {"error":"tool"} for a tool's own error. position is the call's place among
-- the tool_use blocks of the reply that asked, so (llm_call_id, position) is the order
-- the model called them in, refused calls included.
--
-- is_mutating is what the app treated the call as when it ran, stored per call
-- because definitions change across app versions: 1 on a gated call the user was
-- asked about, and 0 on every other, a gated call whose tool skipped the question
-- included. A gated call's first write is 'awaiting_approval' with no started_at,
-- in one transaction with its approvals row; it is written 'running' with
-- started_at the moment before the tool runs — so a NULL started_at says the call
-- never ran; 'denied' is the user's no. tool_use_id is the provider's id of the tool_use block the call
-- answers, what joins a row to its block. spawned_run_id is the child run an
-- Agent call created, written with the run's insert in one transaction, and
-- NULL on every other call.
--
-- working_directory is the absolute directory a gated call starts in, as its tool resolved it
-- at the gate, written with the call's first row and never changed; '' on a call
-- that did not reach the gate and on a tool that runs nowhere. It is stored
-- because the home it was resolved against can change between runs. sandbox_json
-- is the sandbox that confined the call, NULL for a call no sandbox confined:
-- {"schemaVersion", "fullNetwork", "aws", "github", "gcp", "azure"}, a key for
-- each capability the call was authorized, fixed at the gate whatever its run is
-- set to later. A key's value is why: 'setting' for the capability of the run's
-- record, or 'approved' for the call's own request. A cloud platform is one the
-- run's sandbox allowed whose switch was on. It is what the gate granted, not
-- what the command used: a switch turned off after the gate still stops a
-- platform the record names. The call's first row has no capability, and the row
-- that marks the call running sets them, so a call that waited or was denied
-- keeps none.
-- shown_action_json is what the run showed, for a tool whose action cannot be read
-- off the arguments alone (a view of logs: the mirror named the default
-- container and the clock made a duration a moment); written with the result,
-- NULL on every other call and on a refusal. Everything else a call does is read
-- again from arguments by its own tool.
--
-- tool_name is the tool's name in the box: a tool of ours by the name it is
-- offered under, a vendor's by its own name, never a provider's wire word.
-- contract_name is the shape the row's arguments, shown action and task result
-- are in, set at the row's first write and never after: 'bash/v1' for a tool of
-- ours, the vendor's own identifier ('web_search_20260318') for a vendor's, NULL
-- for a call of a tool the app does not know. A row is read only under its
-- tool's current contract.
--
-- runs_on is who ran the call: 'local_server' for every call above, 'model_provider'
-- for a call the model's provider ran on its own servers (a web search). A
-- model_provider row is written the moment the stream shows the call:
-- tool_use_id is the provider's id, arguments_json what it sent, and no result, since
-- the provider's results are the model's alone. status, started_at and
-- finished_at are the Local Server's lifecycle, so a model_provider row has none of
-- them: the app ran nothing, and the CHECKs below hold both shapes. It is never gated. position counts it among
-- the reply's calls: a reply's server calls all come before the tool_use blocks
-- that end it.
--
-- environment_json is the user's variables a gated command outside the sandbox was
-- shown with and runs with, a JSON array of NAME=value written with
-- working_directory; NULL on every other call.
CREATE TABLE tool_calls (
  id                TEXT    PRIMARY KEY,
  llm_call_id       TEXT    NOT NULL REFERENCES llm_calls(id) ON DELETE CASCADE,
  position          INTEGER NOT NULL,
  runs_on           TEXT    NOT NULL DEFAULT 'local_server' CHECK (runs_on IN ('local_server', 'model_provider')),

  tool_name         TEXT    NOT NULL,
  contract_name     TEXT,
  tool_use_id       TEXT,
  arguments_json    TEXT,
  working_directory TEXT    NOT NULL DEFAULT '',
  sandbox_json      TEXT    CHECK (sandbox_json IS NULL OR (json_valid(sandbox_json) AND json_type(sandbox_json) = 'object')),
  result            TEXT,
  error_json        TEXT,
  shown_action_json TEXT,

  is_mutating       INTEGER NOT NULL DEFAULT 0 CHECK (is_mutating IN (0, 1)),
  spawned_run_id    TEXT    REFERENCES agent_runs(id) ON DELETE SET NULL,
  status            TEXT    DEFAULT 'pending'
                            CHECK (status IN ('pending', 'awaiting_approval', 'running',
                                              'succeeded', 'failed', 'denied')),

  created_at        INTEGER NOT NULL,
  started_at        INTEGER,
  finished_at       INTEGER,
  environment_json  TEXT,

  CHECK ((runs_on = 'model_provider') = (status IS NULL)),
  CHECK (runs_on = 'local_server' OR (started_at IS NULL AND finished_at IS NULL))
) STRICT;

CREATE UNIQUE INDEX tool_calls_llm_call_position ON tool_calls (llm_call_id, position);
CREATE INDEX tool_calls_spawned_run ON tool_calls (spawned_run_id);
-- The startup sweep's calls. A model provider's call never has a finished_at, so the
-- index names runs_on too.
CREATE INDEX tool_calls_unfinished ON tool_calls (id) WHERE finished_at IS NULL AND runs_on = 'local_server';

-- approvals: the user's decisions on a tool call. A 'call' approval is the
-- decision on a mutating call, at most one per call, written with the call's
-- first row, before the approval request is shown; what the call does is its
-- tool_calls row's. The turn that waits on it writes the decision; a wait that
-- was cancelled or stranded leaves the row 'pending', the record of a question
-- nobody answered. An 'action' approval is a classified action a sandboxed
-- command's request asked for while its call ran — a change to the cluster —
-- held until the user decided, or 'abandoned' when its wait ended first;
-- request_json is the tools.ActionRequest, the action and the write's body
-- as sent. An action left 'pending' is one a crash stranded. An action the
-- permissions engine decided with nobody asked is 'allowed' or 'refused', and
-- reason names the mode or the rule that decided it. duration is how long an
-- approval holds, what the user chose: set on 'approved' alone, and 'once' on
-- a call's own. A command's request is 'withdrawn' when the chat's sandbox was turned
-- on or off before an approval committed: it was made for the other side.
-- rule_id is the allow rule in permission_rules an action ran under: the one
-- that allowed it unasked, the one its 'chat' or 'always' answer wrote or
-- found held, or one that allowed it by the time it was answered; NULL for
-- any other action. It is no foreign key: a removed rule keeps its history.
CREATE TABLE approvals (
  id           TEXT    PRIMARY KEY,
  tool_call_id TEXT    NOT NULL REFERENCES tool_calls(id) ON DELETE CASCADE,
  kind         TEXT    NOT NULL DEFAULT 'call' CHECK (kind IN ('call', 'action')),
  request_json TEXT,
  status       TEXT    NOT NULL DEFAULT 'pending'
                       CHECK (status IN ('pending', 'approved', 'denied', 'abandoned', 'allowed', 'refused', 'withdrawn')),
  duration     TEXT    CHECK (duration IN ('once', 'command', 'chat', 'always')),
  reason       TEXT,
  rule_id      TEXT,
  created_at   INTEGER NOT NULL,
  decided_at   INTEGER,

  CHECK ((kind = 'call') = (request_json IS NULL)),
  CHECK (rule_id IS NULL OR kind = 'action'),
  CHECK (status NOT IN ('abandoned', 'allowed', 'refused') OR kind = 'action'),
  CHECK (status <> 'withdrawn' OR kind = 'call'),
  CHECK (duration IS NULL OR status = 'approved')
) STRICT, WITHOUT ROWID;

CREATE UNIQUE INDEX approvals_call ON approvals (tool_call_id) WHERE kind = 'call';
-- Not partial: a foreign key's cascade cannot use a partial index, and without this one
-- deleting a chat scans approvals once per tool call.
CREATE INDEX approvals_tool_call ON approvals (tool_call_id);

-- memories: facts kept for later chats. cluster_id NULL is a memory for every
-- cluster.
CREATE TABLE memories (
  id          TEXT    PRIMARY KEY,
  cluster_id  TEXT    REFERENCES clusters(id) ON DELETE CASCADE,
  name        TEXT    NOT NULL,
  body        TEXT    NOT NULL,
  written_by  TEXT    NOT NULL CHECK (written_by IN ('model', 'user')),
  chat_id     TEXT    REFERENCES chats(id) ON DELETE SET NULL,
  created_at  INTEGER NOT NULL,
  updated_at  INTEGER NOT NULL
) STRICT;

-- One name per scope.
CREATE UNIQUE INDEX memories_cluster_name ON memories (ifnull(cluster_id, ''), name);
-- The foreign keys' own, since a cascade cannot use an expression index.
CREATE INDEX memories_cluster ON memories (cluster_id);
CREATE INDEX memories_chat    ON memories (chat_id);

-- custom_instructions: the user's standing instructions to every chat, a row per
-- scope that holds any. cluster_id NULL is every cluster's; set, it is that
-- cluster's alone and goes with the cluster. No row is no instructions.
CREATE TABLE custom_instructions (
  cluster_id TEXT    REFERENCES clusters(id) ON DELETE CASCADE,
  body       TEXT    NOT NULL CHECK (body <> ''),
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
) STRICT;

-- One row per scope.
CREATE UNIQUE INDEX custom_instructions_cluster ON custom_instructions (ifnull(cluster_id, ''));
CREATE INDEX custom_instructions_cluster_id ON custom_instructions (cluster_id);

-- background_tasks: one row per command started with run_in_background, per
-- agent an Agent call started and per watch a LogsWatch call started, written
-- running before any starts. output_path is the file the call's result named: a
-- command's output, an agent's report, a watch's, which stays empty. status ends
-- exited (a command; exit_code when it could be read), completed (an agent that
-- answered), failed (an agent that ended on its own error, or a watch on an error
-- or the follow's end with no line), matched or expired (a watch that ended holding
-- lines, or at its time with none), stopped (stopped_by: the model's TaskStop, the
-- user's Stop or a chat's delete, the app's own stop, or an agent's approval request
-- that went unanswered), or lost, which the next start writes on a row a crash left
-- running. result_json is a finished watch's one JSON object — its sample, its lines,
-- why it ended and the view around its first line — and NULL on every other row. A
-- finished row with a NULL notified_at is a waiting notice: it rides the chat's next
-- question, and an exit, or an agent's or a watch's end under a user's send, also
-- starts a turn of its own. A stop the model made is written notified, since its
-- TaskStop result told it, except a watch's, whose lines the notice carries.
-- notified_run_id is the run whose request told the model: the turn of the
-- question the notice rode, or the run whose TaskStop stopped the task. It is no
-- foreign key, since a question's notices are marked before its run is inserted.
CREATE TABLE background_tasks (
  id              TEXT    PRIMARY KEY,
  chat_id         TEXT    NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
  tool_call_id    TEXT    NOT NULL UNIQUE REFERENCES tool_calls(id) ON DELETE CASCADE,
  output_path     TEXT    NOT NULL,
  status          TEXT    NOT NULL CHECK (status IN ('running', 'exited', 'completed', 'failed', 'matched', 'expired', 'stopped', 'lost')),
  stopped_by      TEXT    CHECK (stopped_by IN ('model', 'user', 'app', 'unanswered')),
  exit_code       INTEGER,
  started_at      INTEGER NOT NULL,
  finished_at     INTEGER,
  notified_at     INTEGER,
  notified_run_id TEXT,
  result_json     TEXT
) STRICT, WITHOUT ROWID;

CREATE INDEX background_tasks_chat ON background_tasks (chat_id);

-- oauth_connections: one row per sign-in provider the user signs in to with
-- OAuth, a model provider ('chatgpt') or not ('kubetail-cloud', 'google'),
-- keyed by its connector's id. It holds no token: the refresh token is in the
-- OS keyring, in an entry that names its sign-in.
--
-- client_id is the OAuth client the provider issued this installation, NULL until
-- one is registered and for a provider whose client is fixed in code. subject and
-- email are the account that last signed in, email for display alone; both stay
-- across a sign-out, so the next sign-in can be held to the same account.
--
-- session_id is a random value minted at each sign-in and written to the keyring
-- entry beside the refresh token; NULL is signed out. A session exists only when
-- the two match, so an entry and a row that a crash, a lost commit or a restored
-- backup left apart never make one.
--
-- name is the account's display name from its verified ID token, kept beside
-- subject and email and dropped with them, for display alone. NULL when the
-- token named none.
--
-- provider_data_json is what one provider alone keeps, a JSON object in its service's
-- own shape (ChatGPT: {"hostID": ...}); NULL when it keeps nothing.
CREATE TABLE oauth_connections (
  provider           TEXT    PRIMARY KEY CHECK (provider <> ''),
  client_id          TEXT,
  subject            TEXT,
  email              TEXT,
  session_id         TEXT,
  provider_data_json TEXT,
  created_at         INTEGER NOT NULL,
  updated_at         INTEGER NOT NULL,
  name               TEXT
) STRICT, WITHOUT ROWID;

-- env_vars: the variables the user gives their commands, NAME=value. cluster_id
-- NULL is a variable for every cluster; set, it is that cluster's commands' alone
-- and goes with the cluster. target is where it reaches: commands in the sandbox,
-- commands outside it, or both. A value is not a secret: any command can print it.
CREATE TABLE env_vars (
  id         TEXT    PRIMARY KEY,
  cluster_id TEXT    REFERENCES clusters(id) ON DELETE CASCADE,
  name       TEXT    NOT NULL,
  value      TEXT    NOT NULL,
  target     TEXT    NOT NULL CHECK (target IN ('sandbox', 'outside', 'both')),
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
) STRICT;

-- One name per scope.
CREATE UNIQUE INDEX env_vars_cluster_name ON env_vars (ifnull(cluster_id, ''), name);
CREATE INDEX env_vars_cluster ON env_vars (cluster_id);

-- settings: the user's single-value settings, a row per setting and scope the
-- user has set. A setting with no row, or with a NULL value, has its default.
-- cluster_id NULL is the setting for every cluster; set, it is that cluster's
-- alone and goes with the cluster.
CREATE TABLE settings (
  key        TEXT    NOT NULL CHECK (key <> ''),
  cluster_id TEXT    REFERENCES clusters(id) ON DELETE CASCADE,
  value      ANY     CHECK (typeof(value) IN ('integer', 'text', 'null')),
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
) STRICT;

CREATE UNIQUE INDEX settings_cluster_key ON settings (ifnull(cluster_id, ''), key);
CREATE INDEX settings_cluster ON settings (cluster_id);

-- permission_rules: the user's rules over the actions sandboxed commands
-- send, each a permissions.Rule. chat_id NULL is an always rule; set, the
-- rule lasts for that chat and goes with it. No effect, level, principal or
-- target is enumerated here: settings.CheckRule refuses on write what Go
-- cannot apply, and a read turns a row it cannot read into a refusal.
CREATE TABLE permission_rules (
  id           TEXT    PRIMARY KEY CHECK (id <> ''),
  chat_id      TEXT    REFERENCES chats(id) ON DELETE CASCADE,
  effect       TEXT    NOT NULL,
  access_level TEXT    NOT NULL,
  principal    TEXT    NOT NULL,
  target       TEXT    NOT NULL,
  scope        TEXT    NOT NULL,
  service      TEXT    NOT NULL,
  operation    TEXT    NOT NULL,
  resource     TEXT    NOT NULL,
  created_at   INTEGER NOT NULL,
  updated_at   INTEGER NOT NULL
) STRICT;

-- A chat's rules, or the always ones, in the order they are read.
CREATE INDEX permission_rules_chat ON permission_rules (chat_id, created_at, id);

-- permission_modes: an account's mode, by target. account is the account a
-- scope's first segment names, or '*' for the target's default. A cloud
-- account has no record, so its row stays until the user removes it.
CREATE TABLE permission_modes (
  target     TEXT    NOT NULL,
  account    TEXT    NOT NULL,
  mode       TEXT    NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (target, account)
) STRICT;

-- A cluster's mode and rules go with it: the rules whose scope is the
-- cluster's id or starts with it and a '/'. substr, never LIKE, which reads
-- '_' and '%' in an id as wildcards.
CREATE TRIGGER clusters_permissions_delete AFTER DELETE ON clusters
BEGIN
  DELETE FROM permission_modes WHERE target = 'kubernetes' AND account = OLD.id;
  DELETE FROM permission_rules WHERE target = 'kubernetes'
    AND (scope = OLD.id OR substr(scope, 1, length(OLD.id) + 1) = OLD.id || '/');
END;

-- folder_grants: a folder the sandbox opens to a run. chat_id set, the grant
-- lasts for that chat and goes with it. chat_id NULL is an always grant:
-- cluster_id set, for every chat on that cluster, going with its record; NULL,
-- for every chat on every cluster. A chat's grant names no cluster: its chat's
-- is the one it applies on.
CREATE TABLE folder_grants (
  id         TEXT    PRIMARY KEY,
  chat_id    TEXT    REFERENCES chats(id) ON DELETE CASCADE,
  cluster_id TEXT    REFERENCES clusters(id) ON DELETE CASCADE,
  folder     TEXT    NOT NULL CHECK (folder <> ''),
  access     TEXT    NOT NULL CHECK (access IN ('read', 'write')),
  created_at INTEGER NOT NULL,
  CHECK (chat_id IS NULL OR cluster_id IS NULL)
) STRICT;

-- One grant per folder in each place: a chat, a cluster, or every cluster.
CREATE UNIQUE INDEX folder_grants_chat_cluster_folder ON folder_grants (ifnull(chat_id, ''), ifnull(cluster_id, ''), folder);

-- A chat's grants, or the always ones, in the order they are read.
CREATE INDEX folder_grants_chat ON folder_grants (chat_id, created_at, id);
CREATE INDEX folder_grants_cluster ON folder_grants (cluster_id);

-- executables: the programs the user asked the probe to check, in the order
-- added. A row is read ORDER BY created_at, rowid, since two can be added in
-- the same millisecond.
CREATE TABLE executables (
  name       TEXT    PRIMARY KEY,
  invocation TEXT    NOT NULL,
  created_at INTEGER NOT NULL
) STRICT;

-- shell_path: the login shell's PATH as the last read that answered gave it,
-- joined by ':', for a launch whose own read fails. Written by Kubetail alone.
-- No row before a first read answers.
CREATE TABLE shell_path (
  id   INTEGER PRIMARY KEY CHECK (id = 1),
  path TEXT    NOT NULL
) STRICT;

-- monitor_targets: each thing the monitor reads. Its integration lists it, and
-- the monitor's reconcile makes and deletes its row. integration is checked in
-- Go against the integrations the build has. key is the integration's own: for
-- kubernetes, the cluster's id. current_uid is what the target reached at its last
-- reading: for kubernetes, the server's UID.
--
-- is_enabled defaults on and gates detection alone: reading a target finds failures
-- and spends no model call. generation counts the switch's flips, the fold's guard
-- against a reading from before one. unknown_signals_json holds each signal the last
-- reading could not judge, with its code; last_read_at is NULL until the first
-- reading. label is the integration's, rewritten when it changes.
CREATE TABLE monitor_targets (
  id                   TEXT    PRIMARY KEY,
  integration          TEXT    NOT NULL,
  key                  TEXT    NOT NULL,
  label                TEXT    NOT NULL,
  is_enabled           INTEGER NOT NULL DEFAULT 1 CHECK (is_enabled IN (0, 1)),
  generation           INTEGER NOT NULL DEFAULT 0,
  current_uid          TEXT,
  unknown_signals_json TEXT    NOT NULL DEFAULT '{}' CHECK (json_valid(unknown_signals_json) AND json_type(unknown_signals_json) = 'object'),
  last_read_at         INTEGER,
  created_at           INTEGER NOT NULL,
  updated_at           INTEGER NOT NULL,
  UNIQUE (integration, key)
) STRICT;

-- incidents: a target under one UID, a subject and a signal, and the occurrences
-- it has held. subject_key is the integration's, compared to match an incident
-- and never parsed; subject_attributes_json is a JSON object of strings only the
-- integration reads. signal_label and severity are copied when the incident
-- opens. last_seen_at is the last time a reading saw its signal; occurrence_count
-- counts every occurrence the incident has had, trimmed ones included.
-- alerted_at is when the incident raised its alert, by the wall clock, set once:
-- the alert's notification is inserted as it is set.
--
-- The triage columns hold the incident's newest triage, which the user asks for.
-- triage_state is none, queued while its request waits or its run lasts, then
-- done or failed. triage_request_id names the request queued, set while queued
-- alone: a worker writes only while it holds that id. triage_run_id is the
-- request's run, linked in the transaction that inserts it; the run's result is
-- the report. triage_verdict is set on a done triage alone, triage_error, one of
-- the monitor's fixed codes, on a failed one. triage_trigger is who asked for it:
-- the user's press, manual, or the triage setting, automatic.
CREATE TABLE incidents (
  id                      TEXT    PRIMARY KEY,
  target_id               TEXT    NOT NULL REFERENCES monitor_targets(id) ON DELETE CASCADE,
  target_uid              TEXT    NOT NULL,
  subject_key             TEXT    NOT NULL,
  subject_label           TEXT    NOT NULL,
  subject_attributes_json TEXT    NOT NULL DEFAULT '{}' CHECK (json_valid(subject_attributes_json)),
  signal                  TEXT    NOT NULL,
  signal_label            TEXT    NOT NULL,
  severity                TEXT    NOT NULL CHECK (severity IN ('critical', 'warning', 'info')),
  first_seen_at           INTEGER NOT NULL,
  last_seen_at            INTEGER NOT NULL,
  occurrence_count        INTEGER NOT NULL CHECK (occurrence_count >= 1),
  alerted_at              INTEGER,
  triage_state            TEXT    NOT NULL DEFAULT 'none' CHECK (triage_state IN ('none', 'queued', 'done', 'failed')),
  triage_request_id       TEXT,
  triage_run_id           TEXT    REFERENCES agent_runs(id) ON DELETE SET NULL,
  triage_verdict          TEXT    CHECK (triage_verdict IN ('attention', 'dismiss')),
  triage_error            TEXT,
  triage_trigger          TEXT    CHECK (triage_trigger IN ('manual', 'automatic')),
  CHECK ((triage_state = 'none') = (triage_trigger IS NULL)),
  CHECK ((triage_state = 'queued') = (triage_request_id IS NOT NULL)),
  CHECK ((triage_state = 'done') = (triage_verdict IS NOT NULL)),
  CHECK ((triage_state = 'failed') = (triage_error IS NOT NULL))
) STRICT;

CREATE INDEX incidents_target_signal_subject ON incidents (target_id, target_uid, signal, subject_key);
CREATE INDEX incidents_last_seen_at ON incidents (last_seen_at);
-- A run's delete sets its triage's link to NULL through this index.
CREATE INDEX incidents_triage_run ON incidents (triage_run_id) WHERE triage_run_id IS NOT NULL;

-- incident_occurrences: one stretch an incident's signal held. seq is its order,
-- from 1 and never reused, so the newest is the one whose seq is the incident's
-- occurrence_count; started_at is the wall clock's and orders nothing. An
-- occurrence is open while ended_at is NULL; detail_json is what the reading that
-- started it saw, a JSON object of strings.
CREATE TABLE incident_occurrences (
  id          TEXT    PRIMARY KEY,
  incident_id TEXT    NOT NULL REFERENCES incidents(id) ON DELETE CASCADE,
  seq         INTEGER NOT NULL CHECK (seq >= 1),
  started_at  INTEGER NOT NULL,
  ended_at    INTEGER CHECK (ended_at >= started_at),
  end_reason  TEXT    CHECK (end_reason IN ('resolved', 'stopped', 'stale')),
  detail_json TEXT    NOT NULL DEFAULT '{}' CHECK (json_valid(detail_json)),
  UNIQUE (incident_id, seq),
  CHECK ((ended_at IS NULL) = (end_reason IS NULL))
) STRICT, WITHOUT ROWID;

CREATE UNIQUE INDEX incident_occurrences_open ON incident_occurrences (incident_id) WHERE ended_at IS NULL;

-- monitor_triage_starts: a row per automatic triage whose run was inserted, on
-- the monitor's clock, which caps a target's automatic triages an hour. Rows
-- past the hour are trimmed, and a target's go with it.
CREATE TABLE monitor_triage_starts (
  target_id  TEXT    NOT NULL REFERENCES monitor_targets(id) ON DELETE CASCADE,
  started_at INTEGER NOT NULL
) STRICT;

CREATE INDEX monitor_triage_starts_target ON monitor_triage_starts (target_id, started_at);

-- notifications: what the app has to tell the user, a row per event, from any
-- producer. category and event_type name the producer and its event, and
-- event_key is the producer's stable key for the event, so an event inserts
-- once. services/notifications checks the category, the event type and a
-- destination's type, so a new producer needs no migration. title and body are
-- text for the inbox; labels_json is a JSON object of bounded strings, what the
-- host's OS text is built from. source_type and source_id name the object behind it,
-- cluster_id the cluster it belongs to, NULL for none, and destination_json is
-- where a press goes, NULL for the details alone. occurred_at is when the event
-- happened and created_at when the row was stored, in ms. read_at is NULL until
-- the user reads it, then set once and never cleared: the one column a row
-- changes.
CREATE TABLE notifications (
  id               TEXT    PRIMARY KEY,
  category         TEXT    NOT NULL,
  event_type       TEXT    NOT NULL,
  event_key        TEXT    NOT NULL,
  severity         TEXT    NOT NULL CHECK (severity IN ('critical', 'warning', 'info')),
  title            TEXT    NOT NULL,
  body             TEXT    NOT NULL,
  source_type      TEXT,
  source_id        TEXT,
  cluster_id       TEXT,
  labels_json      TEXT    NOT NULL DEFAULT '{}' CHECK (json_valid(labels_json) AND json_type(labels_json) = 'object'),
  destination_json TEXT    CHECK (json_valid(destination_json)),
  occurred_at      INTEGER NOT NULL,
  created_at       INTEGER NOT NULL,
  read_at          INTEGER,
  CHECK ((source_type IS NULL) = (source_id IS NULL))
) STRICT;

CREATE UNIQUE INDEX notifications_event_key ON notifications (event_key);
-- The inbox's order, and the cap's.
CREATE INDEX notifications_created_at ON notifications (created_at, id);
CREATE INDEX notifications_unread ON notifications (created_at, id) WHERE read_at IS NULL;

-- os_notification_deliveries: the notifications this installation is to show
-- through the OS, shown or not, a row each. seq follows commit order and is
-- never given again, so the host's stored position stays true past a delete.
CREATE TABLE os_notification_deliveries (
  seq             INTEGER PRIMARY KEY AUTOINCREMENT,
  notification_id TEXT    NOT NULL UNIQUE REFERENCES notifications(id) ON DELETE CASCADE
) STRICT;
