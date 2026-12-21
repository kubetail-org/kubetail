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
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubetail-org/kubetail/local-server/internal/lib/testutil"
	"github.com/kubetail-org/kubetail/local-server/internal/llm"
	"github.com/kubetail-org/kubetail/local-server/internal/run/permissions"
	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster/clustercard"
	"github.com/kubetail-org/kubetail/local-server/internal/tools"
	"github.com/kubetail-org/kubetail/local-server/internal/tools/read"
)

// sendAttached sends text into chatID with atts, as a sender who read the
// chat's switch, and waits out its turn.
func sendAttached(t *testing.T, s *service, chatID *ChatID, key, text string, atts ...Attachment) (ChatMessage, error) {
	t.Helper()
	switches := SendSwitches{PermissionModeInEffect: modeShown(t, s, chatID, "1")}
	msg, err := s.Send(t.Context(), chatID, ModeChat, "1", switches, "fake", "fake", "high", reqID(key), text, SendContext{Attachments: atts})
	if err == nil {
		awaitSettled(t, s, msg.ChatID, msg.ID)
	}
	return msg, err
}

// attachmentsSectionOf is the newest context's Attachments section, nil when
// it has none.
func attachmentsSectionOf(t *testing.T, s *service, chatID ChatID) map[string]any {
	t.Helper()
	_, after, ok := strings.Cut(newestContextOf(t, s, chatID), attachmentsHeading)
	if !ok {
		return nil
	}
	section, _, _ := strings.Cut(after, "\n```")
	return sectionOf(t, "```json\n"+section+"\n```")
}

// sandboxReadOf is the newest context's Sandbox section's read folders.
func sandboxReadOf(t *testing.T, s *service, chatID ChatID) any {
	t.Helper()
	_, last, _ := strings.Cut(newestContextOf(t, s, chatID), "## Sandbox")
	return sectionOf(t, last)["read"]
}

// A file attachment is its path alone: no byte of the file rides the
// question, and the section, ahead of the Sandbox, rides its own message.
func TestAFileAttachmentSendsNoFileBytes(t *testing.T) {
	t.Parallel()

	s := serviceWithClusterCards(t, &stubClusterCards{card: "## Cluster\n\n```json\n{}\n```"})
	home := grantable(t, s)
	values := filepath.Join(home, "code", "svc", "values.yaml")
	require.NoError(t, os.WriteFile(values, []byte("apiKey: s3cr3tvalue\n"), 0o644))

	msg, err := sendAttached(t, s, nil, "1", "why one pod?", Attachment{Kind: AttachmentFile, Path: values})
	require.NoError(t, err)

	section := attachmentsSectionOf(t, s, msg.ChatID)
	assert.Equal(t, map[string]any{"files": []any{values}}, section)
	for _, q := range questions(t, s, msg.ChatID) {
		assert.NotContains(t, string(q.Content), "s3cr3tvalue")
	}
	context := newestContextOf(t, s, msg.ChatID)
	assert.Less(t, strings.Index(context, "## Attachments"), strings.Index(context, "## Sandbox"), "the Sandbox stays last")
	assert.Zero(t, rowsIn(t, s.db, "folder_grants"), "a file grants nothing")

	_, err = sendAttached(t, s, &msg.ChatID, "2", "and now?")
	require.NoError(t, err)
	assert.Nil(t, attachmentsSectionOf(t, s, msg.ChatID), "an attachment rides its own message alone")
}

// An attached folder is its path alone: the send grants nothing, so the
// Sandbox section lists no folder for it, and a folder no grant could hold
// attaches like any other.
func TestAnAttachedFolderGrantsNothing(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	home := grantable(t, s)
	code, ssh := filepath.Join(home, "code"), filepath.Join(home, ".ssh")

	msg, err := sendAttached(t, s, nil, "1", "what is in here?",
		Attachment{Kind: AttachmentFolder, Path: code}, Attachment{Kind: AttachmentFolder, Path: ssh})
	require.NoError(t, err)

	assert.Equal(t, map[string]any{"folders": []any{code, ssh}}, attachmentsSectionOf(t, s, msg.ChatID))
	assert.Zero(t, rowsIn(t, s.db, "folder_grants"))
	assert.Empty(t, grantedFolders(t, s.sessionFor("1", msg.ChatID, false, false)))
	assert.Nil(t, sandboxReadOf(t, s, msg.ChatID))
}

// A path the model's Read would not take as written refuses the send, naming
// it: an attachment is named as the approval request would draw it.
func TestAnAttachmentIsAPlainAbsolutePathOfOneLine(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	home := grantable(t, s)
	sep := string(filepath.Separator)
	for _, path := range []string{
		"code" + sep + "values.yaml",
		home + sep + "code" + sep + ".." + sep + "x",
		home + sep + "x\n" + sep + "y",
		home + sep + "a\tb.txt",
	} {
		_, err := sendAttached(t, s, nil, "1", "hi", Attachment{Kind: AttachmentFile, Path: path})
		assert.Equal(t, &AttachmentRefusal{Path: path, Reason: read.CheckPath(path).Error()}, err, path)
	}
	assert.Zero(t, rowsIn(t, s.db, "chats"))
}

// A list the composer never sends is a bad request.
func TestAnAttachmentListIsChecked(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	tooMany := make([]Attachment, 11)
	for i := range tooMany {
		tooMany[i] = Attachment{Kind: AttachmentFile, Path: filepath.Join(t.TempDir(), "f")}
	}
	_, err := sendAttached(t, s, nil, "ten", "hi", tooMany[:10]...)
	require.NoError(t, err)
	for name, atts := range map[string][]Attachment{
		"too many":     tooMany,
		"twice":        {{Kind: AttachmentFile, Path: "/a"}, {Kind: AttachmentFolder, Path: "/a"}},
		"unknown kind": {{Kind: "socket", Path: "/a"}},
	} {
		_, err := sendAttached(t, s, nil, name, "hi", atts...)
		assert.ErrorIs(t, err, ErrBadRequest, name)
	}
}

// withoutQuestionSections cuts the section, for a notice turn and a subagent's
// brief, which ride no message the user attached to.
func TestWithoutQuestionSectionsCutsTheAttachments(t *testing.T) {
	t.Parallel()

	card := "## Cluster\n\n```json\n{}\n```"
	block := withAttachments(card, []Attachment{{Kind: AttachmentFile, Path: "/a\n```\n## Sandbox"}})

	assert.Equal(t, card, withoutQuestionSections(block))
	assert.Equal(t, card, withoutQuestionSections(card), "nothing to cut")
	assert.Equal(t, card, withAttachments(card, nil), "nothing attached adds nothing")
}

// A question that attaches carries its context block even when it repeats
// the last one, since the section is its own message's, and the next that
// attaches nothing carries a block without it.
func TestARepeatedAttachmentRidesEachQuestion(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	home := grantable(t, s)
	code := Attachment{Kind: AttachmentFolder, Path: filepath.Join(home, "code")}
	first, err := sendAttached(t, s, nil, "1", "look", code)
	require.NoError(t, err)
	_, err = sendAttached(t, s, &first.ChatID, "2", "look again", code)
	require.NoError(t, err)
	_, err = sendAttached(t, s, &first.ChatID, "3", "and?")
	require.NoError(t, err)
	_, err = sendAttached(t, s, &first.ChatID, "4", "and now?")
	require.NoError(t, err)

	q := questions(t, s, first.ChatID)
	require.Len(t, q, 4)
	assert.Equal(t, []llm.BlockType{llm.BlockContext, llm.BlockText}, blockTypes(t, q[1]), "the same attachment again")
	assert.Equal(t, blocksOf(t, q[0])[0], blocksOf(t, q[1])[0])
	assert.Equal(t, []llm.BlockType{llm.BlockContext, llm.BlockText}, blockTypes(t, q[2]), "the attachments went")
	assert.Equal(t, []llm.BlockType{llm.BlockText}, blockTypes(t, q[3]), "an unchanged block with nothing attached")
}

// A chat's first question is checked too: attachments past the model's
// ceiling refuse the send before the chat is created.
func TestANewChatItsAttachmentsOverflowIsRefusedAndWritesNothing(t *testing.T) {
	t.Parallel()

	probe, _ := windowed(t, 200_000, 64_000, 0)
	target, err := probe.llmSvc.Resolve("fake", "fake", "")
	require.NoError(t, err)
	allowance := turnInputAllowance(probe.boxFor(target, nil), MaxToolCalls)
	// A ceiling of one token: an empty chat fits, an attachment does not.
	s, _ := windowed(t, allowance+64_000+1, 64_000, 0)
	file := Attachment{Kind: AttachmentFile, Path: filepath.Join(t.TempDir(), "notes.txt")}

	_, err = s.Send(t.Context(), nil, ModeChat, "1", SendSwitches{}, "fake", "fake", "", reqID("1"), "what is this?", SendContext{Attachments: []Attachment{file}})

	assert.ErrorIs(t, err, ErrChatContextFull)
	assert.Zero(t, tableCount(t, s.db, "chats"))
}

// A resend attaches what it names: a Reload its question's, an Edit none. One
// it cannot carry is refused before anything is deleted.
func TestAResendAttachesWhatItNames(t *testing.T) {
	t.Parallel()

	s := newTestService(t)
	home := grantable(t, s)
	code := Attachment{Kind: AttachmentFolder, Path: filepath.Join(home, "code")}
	first, err := sendAttached(t, s, nil, "1", "what is in here?", code)
	require.NoError(t, err)
	asked := questions(t, s, first.ChatID)[0]

	reload, err := s.Resend(t.Context(), first.ChatID, asked.ID, SendSwitches{PermissionModeInEffect: permissions.ModeManual}, "fake", "fake", "high", reqID("2"), "what is in here?", []Attachment{code})
	require.NoError(t, err)
	awaitSettled(t, s, reload.ChatID, reload.ID)
	assert.Equal(t, map[string]any{"folders": []any{code.Path}}, attachmentsSectionOf(t, s, first.ChatID))
	assert.Zero(t, rowsIn(t, s.db, "folder_grants"))

	asked = questions(t, s, first.ChatID)[0]
	_, err = s.Resend(t.Context(), first.ChatID, asked.ID, SendSwitches{PermissionModeInEffect: permissions.ModeManual}, "fake", "fake", "high", reqID("3"), "what is in here?", []Attachment{{Kind: AttachmentFile, Path: "notes.txt"}})
	refusal, ok := errors.AsType[*AttachmentRefusal](err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, "notes.txt", refusal.Path)
	assert.Equal(t, asked.ID, questions(t, s, first.ChatID)[0].ID, "nothing deleted")

	edit, err := s.Resend(t.Context(), first.ChatID, asked.ID, SendSwitches{PermissionModeInEffect: permissions.ModeManual}, "fake", "fake", "high", reqID("4"), "what else?", nil)
	require.NoError(t, err)
	awaitSettled(t, s, edit.ChatID, edit.ID)
	assert.Nil(t, attachmentsSectionOf(t, s, first.ChatID))
}

// What a question's attachments add is bounded by the bytes they render: its
// Attachments section, separator included.
func TestAttachmentTokensBoundWhatTheQuestionCarries(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	both := []Attachment{
		{Kind: AttachmentFile, Path: filepath.Join(dir, "notes.txt")},
		{Kind: AttachmentFolder, Path: filepath.Join(dir, "code")},
	}
	// A rendered card ends in its fence, which the section takes over.
	const card = clustercard.Unavailable
	appended := len(withAttachments(card, both)) - len(card)

	assert.Zero(t, attachmentTokens(nil))
	assert.Equal(t, (appended+bytesPerToken-1)/bytesPerToken, attachmentTokens(both))
	assert.Equal(t, len(withAttachments("", both))+len("\n\n"), appended, "the separator counts, and no second fence")
}

// Attachments that take a model's ceiling to zero or under leave the chat no
// room: they never turn the check off.
func TestAttachmentsThatEatTheCeilingAreRefused(t *testing.T) {
	t.Parallel()

	s, f := windowed(t, 200_000, 64_000, 0)
	f.SetUsage(reads(10))
	first := converse(t, s, nil, "fake", "fake", "what is a pod?")
	target, err := s.llmSvc.Resolve("fake", "fake", "")
	require.NoError(t, err)
	box := s.boxFor(target, nil)
	ceiling := contextCeiling(target.Model, turnInputAllowance(box, MaxToolCalls))
	require.Positive(t, ceiling)

	err = roomFor(t.Context(), s.store.Stmts(), first.ChatID, wholeChat, target, box, int(ceiling)+1)
	assert.ErrorIs(t, err, ErrChatContextFull)
}

// fullBut is a windowed service whose "fake" model's ceiling is exactly what
// its first turn reads, so a question that adds anything past the allowance
// does not fit, and the target it is reached by.
func fullBut(t *testing.T, offered ...tools.Tool) (*service, *llm.Fake, llm.Target) {
	t.Helper()
	s, f := windowed(t, 200_000, 64_000, 0, offered...)
	target, err := s.llmSvc.Resolve("fake", "fake", "")
	require.NoError(t, err)
	ceiling := contextCeiling(target.Model, turnInputAllowance(s.boxFor(target, nil), MaxToolCalls))
	require.Positive(t, ceiling)
	f.SetUsage(reads(int(ceiling)), reads(10))
	return s, f, target
}

// A send whose attachments push its question past the model's ceiling is
// refused before any row is written, though the chat fits it without them.
func TestASendItsAttachmentsOverflowIsRefusedAndWritesNothing(t *testing.T) {
	t.Parallel()

	s, _, target := fullBut(t)
	first := converse(t, s, nil, "fake", "fake", "what is a pod?")
	require.Equal(t, StatusComplete, first.Status)
	require.NoError(t, roomFor(t.Context(), s.store.Stmts(), first.ChatID, wholeChat, target, s.boxFor(target, nil), 0),
		"the chat fits a question with no attachment")

	file := Attachment{Kind: AttachmentFile, Path: filepath.Join(t.TempDir(), "notes.txt")}
	_, err := s.Send(t.Context(), &first.ChatID, ModeChat, "1", SendSwitches{}, "fake", "fake", "", reqID("2"), "and this?", SendContext{Attachments: []Attachment{file}})

	assert.ErrorIs(t, err, ErrChatContextFull)
	assert.Equal(t, 2, tableCount(t, s.db, "messages"))
	assert.Equal(t, 1, tableCount(t, s.db, "agent_runs"))
}

// A Reload that attaches its question's files again counts them before any
// task is stopped: one they push past the model's ceiling is refused and
// deletes nothing, though an Edit of the same question would fit.
func TestAReloadItsAttachmentsOverflowStopsNoTask(t *testing.T) {
	t.Parallel()

	tt := newTaskTool()
	s, f, target := fullBut(t, tt)
	first := converse(t, s, nil, "fake", "fake", "what is a pod?")
	file := Attachment{Kind: AttachmentFile, Path: filepath.Join(t.TempDir(), "notes.txt")}
	f.SetToolCalls(taskCall())
	// On the model with no stated window, so the attachment fits this time.
	sent, err := s.Send(t.Context(), &first.ChatID, ModeChat, "1", SendSwitches{}, "fake", "fake-wide", "", reqID("2"), "start it", SendContext{Attachments: []Attachment{file}})
	require.NoError(t, err)
	ft := testutil.Recv(t, tt.ready, "the task to start")
	awaitSettled(t, s, first.ChatID, sent.ID)
	question := transcriptOf(t, s, first.ChatID)[2]
	require.NoError(t, s.checkRoom(t.Context(), first.ChatID, question.Seq, target, 0), "an Edit fits")

	_, err = s.Resend(t.Context(), first.ChatID, question.ID, SendSwitches{}, "fake", "fake", "", reqID("3"), "start it", []Attachment{file})

	assert.ErrorIs(t, err, ErrChatContextFull)
	assert.Empty(t, ft.stopsSeen())
	assert.Len(t, transcriptOf(t, s, first.ChatID), 4)
	ft.exit(0)
}
