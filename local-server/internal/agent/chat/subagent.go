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

// The subagent: an agent an Agent call starts as a background task of the chat.
// It runs on a goroutine of its own, as a run under the parent's, and owns its
// rows.
package chat

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/kubetail-org/kubetail/local-server/internal/agent/loop"
	"github.com/kubetail-org/kubetail/local-server/internal/lib/version"
	"github.com/kubetail-org/kubetail/local-server/internal/llm"
	"github.com/kubetail-org/kubetail/local-server/internal/run/session"
	"github.com/kubetail-org/kubetail/local-server/internal/tools"
)

var _ tools.Spawner = (*turn)(nil)

// Start is tools.Spawner: a subagent for the Agent call now running in t,
// started as a task of the chat. Its run, its task and the call's link to the
// run land in one transaction before it starts, and the call answers the task's
// id.
func (t *turn) Start(ctx context.Context, d tools.Delegation) (string, error) {
	target, err := t.subagentTarget(d.Model)
	if err != nil {
		return "", err
	}
	if t.openTool == nil {
		return "", errNoOpenCall
	}
	s := t.s
	card, _, err := newestContext(ctx, s.store.Stmts(), t.chatID)
	if err != nil {
		return "", err
	}
	// The subagent answers its parent's task, not the user's screen nor what
	// the user attached, which the parent hands on in the task when it needs.
	card = withoutQuestionSections(card)
	parent, err := s.storedRunSettings(ctx, t.runID)
	if err != nil {
		return "", err
	}
	// Read outside the insert, as a send reads its own.
	state, err := s.sandboxStateOf(ctx, parent.Sandbox, t.chatID, t.clusterID)
	if err != nil {
		return "", err
	}
	if s.onFoldersRead != nil {
		s.onFoldersRead()
	}
	run := agentRun{
		ID: newRunID(), ParentID: t.runID, AgentType: d.Type, ChatID: t.chatID,
		ProviderID: target.Provider.ID, ModelID: target.Model.ID, Effort: target.Effort,
		Dialect: target.Provider.Dialect, Task: d.Prompt, AppVersion: version.Version, CreatedAt: normalizeTime(s.now()),
	}
	linked := *t.openTool
	linked.SpawnedRunID = run.ID
	chatID := t.chatID
	c := &subagent{briefedRun{runJournal: &runJournal{
		s: s, chatID: chatID, runID: run.ID, target: target, agentCallID: linked.ID,
		unansweredLimit: s.unansweredLimit,
		// Every row it writes has landed before it publishes, so the watchers'
		// re-read finds it.
		publish: func(MessageStatus) { s.notify(messagesKey(chatID)) },
	}}}
	spec := loop.Turn{
		Target: target, SystemPrompt: SubagentSystemPrompt(),
		// Its prefix is its brief, not the chat's.
		AffinityKey: string(run.ID),
		Tools:       SubagentBox(s.boxFor(target, t.disabledTools)),
		Runtime: tools.Runtime{
			ClusterID: t.clusterID, ChatID: chatID, Session: session.Narrow(s.sessionFor(run.ID, chatID, t.clusterID)),
			Dir: s.chatDir(chatID), Tasks: s.chatTasks(chatID, c.runJournal), Files: runStamps{},
		},
		MaxToolCalls: MaxSubagentToolCalls, DefaultToolTimeout: defaultToolTimeout,
	}
	timeBlock := s.timeBlock(ctx)
	rec := taskRecord{
		write: func(ctx context.Context, st stmts) error {
			parent, err := requireRunSettings(ctx, st, t.runID)
			if err != nil {
				return err
			}
			if parent.Sandbox.Enabled && !state.sandbox.Enabled {
				return errFoldersMoved
			}
			run.RunSettings, state.sandbox = parent, parent.Sandbox
			if err := insertSubagentRun(ctx, st, run); err != nil {
				return err
			}
			return upsertToolCall(ctx, st, linked)
		},
		// The link goes with the run: spawned_run_id is ON DELETE SET NULL.
		takeBack: func(ctx context.Context, st stmts) error { return deleteRun(ctx, st, run.ID) },
		end:      c.end,
		agent:    c.runJournal,
	}
	start := func(tk *task, f *os.File) (tools.Task, error) {
		// The last moment before the subagent starts: a Cancel during the row
		// write starts nothing, rather than an agent under a call that answered
		// cancelled, whose id the model never saw. It reads the turn's context,
		// not the call's: the call's deadline passing once the rows have landed
		// is no reason to refuse an agent they already record. A cancel of the
		// subagent itself keeps the rows, and its loop never runs.
		a, actx := newAgentTask(c)
		launch, err := c.claimStart(t.ctx, tk, a)
		if err != nil {
			a.cancel()
			return nil, err
		}
		if !launch {
			a.endUnlaunched(f)
			return a, nil
		}
		if s.onLaunching != nil {
			s.onLaunching(run.ID)
		}
		// The card is as old as its question, so its Sandbox section says what the
		// insert read.
		card := s.withSandboxReplaced(card, state)
		brief := s.newBriefing(run.ID, chatID, t.clusterID, card, state.sandbox)
		spec.Messages = []llm.Message{{Role: string(RoleUser), Blocks: subagentMessage(card, timeBlock, d.Prompt)}}
		spec.Runtime.ToldSandbox, spec.Tell = brief.told, brief.update
		// Its writes ask as its own, under its run, bounded by its unansweredLimit.
		spec.Runtime.ActionAsker = actionAsker{j: c.runJournal, run: actx}
		go a.run(actx, spec, f)
		return a, nil
	}
	id, _, err := s.startTask(chatID, t.runID, linked.ID, rec, start)
	if errors.Is(err, errFoldersMoved) {
		// The parent came into the sandbox after it was read outside.
		if state, err = s.sandboxStateOf(ctx, SandboxSettings{Enabled: true}, chatID, t.clusterID); err != nil {
			return "", err
		}
		id, _, err = s.startTask(chatID, t.runID, linked.ID, rec, start)
	}
	if err != nil {
		return "", err
	}
	// Only now: the parent writes this row again when the call finishes, and a
	// link to a run a failed start took back would fail that write.
	*t.openTool = linked
	return id, nil
}

// SubagentBox is what a subagent is offered of the chat's box: no Agent, so
// depth is one, no Memory, since a memory outlives the chat and the chat's own
// turns are what write one, no LogsView, since a view is the user's window and
// the chat's own turn is what answers them, and no LogsWatch, since a watch's
// point is the turn it starts and the subagent is gone by then.
func SubagentBox(box tools.Box) tools.Box {
	return box.Without(tools.ActionDelegate, tools.ActionMemory, tools.ActionLogsView, tools.ActionLogsWatch)
}

// subagentMessage is the one message a subagent starts from: the chat's newest card,
// what the model currently holds of the cluster, the time block, then the
// prompt; no card in a chat with none.
func subagentMessage(card string, timeBlock llm.Block, prompt string) []llm.Block {
	if card == "" {
		return []llm.Block{timeBlock, llm.TextBlock(prompt)}
	}
	return []llm.Block{llm.ContextBlock(card), timeBlock, llm.TextBlock(prompt)}
}

// subagentTarget is what a subagent named onto model runs on: the parent's target,
// effort included, for no model or the parent's own; else that model of the
// parent's provider at its default effort, when it takes tools.
func (t *turn) subagentTarget(model string) (llm.Target, error) {
	if model == "" || model == t.target.Model.ID {
		return t.target, nil
	}
	for _, m := range t.target.Provider.Catalog {
		if m.ID == model && m.Tools {
			// Resolved afresh: the parent's provider carries the parent model's
			// overrides. Under the parent, so it signs under the parent's session.
			return t.s.llmSvc.ResolveUnder(t.target, m.ID, m.DefaultEffort)
		}
	}
	return llm.Target{}, tools.ErrUnknownModel
}

// agentTask is a subagent as a tools.Task. Its context is its own, so only a
// stop ends it: a parent's Cancel stops the parent's answer, never the agents it
// started. Wait blocks until the loop has ended and the report is in the task's
// file; the task's watcher holds the service's wg while it does.
type agentTask struct {
	sub    *subagent
	cancel context.CancelFunc
	done   chan struct{}
}

// newAgentTask is the subagent's task and the context its loop is to run under. A
// stop reaches it from here on, before run or endUnlaunched has ended it.
func newAgentTask(c *subagent) (*agentTask, context.Context) {
	ctx, cancel := context.WithCancel(context.Background())
	return &agentTask{sub: c, cancel: cancel, done: make(chan struct{})}, ctx
}

// endUnlaunched ends the task of a subagent cancelled before its loop launched,
// with an empty report.
func (a *agentTask) endUnlaunched(f *os.File) {
	a.cancel()
	a.sub.status = RunCancelled
	if err := f.Close(); err != nil { // coverage:ignore closing the empty file the start just made does not fail
		slog.Warn("could not close an agent's report file", "err", err)
	}
	close(a.done)
}

// Wait answers a zero Exit: an agent's end is read off its run, not a process.
func (a *agentTask) Wait() tools.Exit {
	<-a.done
	return tools.Exit{}
}

// Stop cancels the subagent at once, whatever now says: it has no grace to give.
func (a *agentTask) Stop(bool) { a.cancel() }

// run is the subagent's loop, then its report into f.
func (a *agentTask) run(ctx context.Context, spec loop.Turn, f *os.File) {
	defer close(a.done)
	defer a.cancel()
	c := a.sub
	c.loop(ctx, spec, c)
	report := c.report[:tools.RuneBoundary(c.report, min(len(c.report), tools.FileLimit))]
	_, err := f.WriteString(report)
	if err = errors.Join(err, f.Close()); err != nil { // coverage:ignore only a full or failing disk refuses a write to the file the start just made
		slog.Warn("could not write an agent's report to its file", "err", err)
	}
}

// subagent is the loop.Recorder and Approver of one subagent's run: a
// briefedRun whose end is its task's. Its gated calls ask the user through the
// journal, as a turn's do.
type subagent struct {
	briefedRun
}

// end is how the subagent's task ends, off the run's outcome: stopped for a run
// that settled cancelled, by whoever stopped it first; completed for one that
// answered; failed for any other, a timeout included, its own error or nothing
// to say. The task's row write ends the run and heals its rows too.
func (c *subagent) end(by string, at time.Time) taskEnd {
	end := taskEnd{Status: taskFailed, At: at}
	end.Run = func(ctx context.Context, st stmts) error { return c.writeRun(ctx, st, at) }
	end.Rows = func(ctx context.Context, st stmts) error { return c.writeRows(ctx, st, at) }
	end.RecordsRuleUse = c.settlesRuleUse()
	switch {
	case c.status == RunCancelled:
		end.Status, end.StoppedBy, end.Notified = taskStopped, by, by == stoppedByModel
	case c.status == RunSucceeded && c.report != "":
		end.Status = taskCompleted
	}
	return end
}

// briefedRun is the loop.Recorder of a run handed a brief and no message of its
// own — a subagent's or a monitor's: its calls are recorded under its own run,
// and its report is the text of its last reply. status, report, errText and
// streamErr are how the loop settled, kept for one write at the run's end:
// status is empty until Settled, and report is set only when the run succeeded.
type briefedRun struct {
	*runJournal
	status    RunStatus
	report    string
	errText   string
	streamErr error
}

// Progress publishes nothing: the run's text is its report, read once it ends.
func (c *briefedRun) Progress([]llm.Block) {}

// Settled keeps how the loop ended, cancelled when a cancel claimed first or
// ended the run's context. It writes nothing: the run's end writes the run whole,
// with its rows, in one transaction.
func (c *briefedRun) Settled(ctx context.Context, res loop.Result, err error) error {
	c.streamErr = c.claimEnd(ctx, err)
	c.status, c.errText = runOutcome(c.streamErr)
	if c.status == RunSucceeded {
		c.report = lastReplyText(res.Blocks)
	}
	return nil
}

// loop runs the agent's loop, approver deciding its gated calls. The stream is
// third-party code, so a panic in it fails the run rather than the process.
func (c *briefedRun) loop(ctx context.Context, spec loop.Turn, approver loop.Approver) {
	defer func() {
		if p := recover(); p != nil {
			_ = c.Settled(ctx, loop.Result{}, fmt.Errorf("panic: %v", p))
		}
	}()
	// loop.Run's error also carries the writes that are not fatal; Settled
	// reads the loop's own outcome.
	_, _ = loop.Run(ctx, spec, c, approver)
}

// writeRun writes the run's end as the loop settled it.
func (c *briefedRun) writeRun(ctx context.Context, st stmts, at time.Time) error {
	return settleRun(ctx, st, c.runID, c.status, c.report, c.errText, at)
}

// writeRows writes every row of the run whole again: it heals a write that did
// not land, and closes a call a panic left open.
func (c *briefedRun) writeRows(ctx context.Context, st stmts, at time.Time) error {
	c.closeOpen("", c.streamErr, at)
	return c.writeCalls(ctx, st)
}

// lastReplyText is the text of the last reply in a run's blocks: llm.Text over
// the blocks after the last result.
func lastReplyText(blocks []llm.Block) string {
	start := 0
	for i, b := range blocks {
		if b.Type == llm.BlockToolResult {
			start = i + 1
		}
	}
	return llm.Text(blocks[start:])
}
