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
	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster/clustercard"
	"github.com/kubetail-org/kubetail/local-server/internal/tools/read"
)

// AttachmentKind is what an attachment names: a file or a folder.
type AttachmentKind string

const (
	AttachmentFile   AttachmentKind = "file"
	AttachmentFolder AttachmentKind = "folder"
)

// Attachment is a file or a folder the user picked to send with a question.
// It rides the question as its path alone: nothing here opens it, and it
// grants nothing. The model reads a file with Read, which asks the user
// outside a granted folder.
type Attachment struct {
	Kind AttachmentKind
	Path string
}

// AttachmentRefusal is an attachment a send cannot carry: Path as the send
// named it, and why, in the user's words. The send is refused whole.
type AttachmentRefusal struct {
	Path   string
	Reason string
}

func (r *AttachmentRefusal) Error() string { return r.Reason }

// maxAttachments is how many files and folders one send names.
const maxAttachments = 10

// checkAttachments refuses, as ErrBadRequest, a list the webview never sends:
// too many, an unknown kind or a path named twice. A path Read would not take
// as written is an *AttachmentRefusal.
func checkAttachments(atts []Attachment) error {
	if len(atts) > maxAttachments {
		return ErrBadRequest
	}
	seen := map[string]bool{}
	for _, a := range atts {
		if a.Kind != AttachmentFile && a.Kind != AttachmentFolder || seen[a.Path] {
			return ErrBadRequest
		}
		seen[a.Path] = true
	}
	for _, a := range atts {
		if err := read.CheckPath(a.Path); err != nil {
			return &AttachmentRefusal{Path: a.Path, Reason: err.Error()}
		}
	}
	return nil
}

// withAttachments is card with the Attachments section appended, naming each
// attachment by its path, or card itself when atts is empty.
func withAttachments(card string, atts []Attachment) string {
	var files, folders []string
	for _, a := range atts {
		if a.Kind == AttachmentFile {
			files = append(files, a.Path)
		} else {
			folders = append(folders, a.Path)
		}
	}
	fields := map[string]any{}
	if len(files) > 0 {
		fields["files"] = files
	}
	if len(folders) > 0 {
		fields["folders"] = folders
	}
	if len(fields) == 0 {
		return card
	}
	return withSection(card, "Attachments", fields)
}

// attachmentTokens bounds what atts add to their question past contextTokens,
// as roomFor counts it: the Attachments section as withAttachments appends it
// to a rendered card, whose closing fence the section takes over.
func attachmentTokens(atts []Attachment) int {
	const card = clustercard.Unavailable
	n := len(withAttachments(card, atts)) - len(card)
	return (n + bytesPerToken - 1) / bytesPerToken
}

// attachmentsHeading opens the Attachments section. JSON escapes every
// newline in a value, so no value can spell it, nor the fence that closes it.
const attachmentsHeading = "## Attachments\n\n```json\n"

// withoutQuestionSections is block without the sections only its question's
// sender gives: the View and the Attachments. A notice turn and a subagent's
// brief, which no user sent, carry neither.
func withoutQuestionSections(block string) string {
	return withoutSection(withoutView(block), attachmentsHeading)
}
