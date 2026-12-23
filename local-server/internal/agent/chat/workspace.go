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
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/kubetail-org/kubetail/local-server/internal/run/foldercheck"
	"github.com/kubetail-org/kubetail/local-server/internal/run/permissions"
	"github.com/kubetail-org/kubetail/local-server/internal/run/session"
	"github.com/kubetail-org/kubetail/local-server/internal/services/cluster/clustercard"
	"github.com/kubetail-org/kubetail/local-server/internal/tools"
)

// workspaceShare is the Workspace section's share of the context block: a
// path and its heading, an estimate, so a longer path still goes.
const workspaceShare = 512

// withWorkspace is card with the chat's workspace appended as its own section:
// the file tools take absolute paths alone, so the model learns the path here.
// The path is fixed for the chat, so the section changes the context block on
// the chat's first send alone.
func (s *service) withWorkspace(card string, id ChatID) string {
	return withSection(card, "Workspace", map[string]any{"path": tools.WorkspacePath(s.chatDir(id))})
}

// sandboxState is what the Sandbox section tells the model: its run's sandbox
// and, in it, the folders its commands read and write, and the cloud targets
// whose switch lets a run that has them on reach them.
type sandboxState struct {
	sandbox        SandboxSettings
	folders        []session.Folder
	cloudTargetsOn []permissions.Target
}

// cloudTargetsOn is the cloud targets the build has whose switch is on; none
// when the switches cannot be read, as a run then reaches none. A machine with no
// sandbox draws no Sandbox section, so it reads nothing.
func (s *service) cloudTargetsOn(ctx context.Context) []permissions.Target {
	if len(s.cloudTargets) == 0 || !s.sandboxState.Available {
		return nil
	}
	sw, err := s.settings.GetCloudPlatformSwitches(ctx)
	if err != nil {
		return nil
	}
	var on []permissions.Target
	for _, target := range s.cloudTargets {
		if sw.On(target) {
			on = append(on, target)
		}
	}
	return on
}

// maxListedFolders is how many folders the Sandbox section names; past it, a
// count says how many it left out.
const maxListedFolders = 20

// withSandbox is card with where a run's commands run appended as its own
// section, on a machine with a sandbox: in it, with whether they have full
// network access, the folders they read and write and the cloud platforms they
// reach, or outside it, where none applies. The block goes again when what it
// says changes.
func (s *service) withSandbox(card string, state sandboxState) string {
	if !s.sandboxState.Available {
		return card
	}
	if !state.sandbox.Enabled {
		return withSection(card, "Sandbox", map[string]any{"commands": "outside"})
	}
	fields := map[string]any{"commands": "sandboxed", "fullNetwork": s.fullNetworkValue(state)}
	if cloud := state.cloudReached(); len(cloud) > 0 {
		fields["cloud"] = cloud
	}
	if folders := state.folders; len(folders) > 0 {
		read, readWrite := []string{}, []string{}
		for _, f := range folders[:min(len(folders), maxListedFolders)] {
			if f.Access == foldercheck.Write {
				readWrite = append(readWrite, f.Path)
			} else {
				read = append(read, f.Path)
			}
		}
		fields["read"], fields["readWrite"] = read, readWrite
		if more := len(folders) - maxListedFolders; more > 0 {
			fields["more"] = more
		}
	}
	return withSection(card, "Sandbox", fields)
}

// cloudReached is the section's cloud key: the cloud targets on both in the run
// and in Settings.
func (state sandboxState) cloudReached() []permissions.Target {
	return slices.DeleteFunc(state.sandbox.Capabilities.platformsOn(), func(t permissions.Target) bool {
		return !slices.Contains(state.cloudTargetsOn, t)
	})
}

// fullNetworkValue is the section's fullNetwork key: whether the run's sandboxed
// commands have full network access.
func (s *service) fullNetworkValue(state sandboxState) string {
	switch {
	case !s.sandboxState.NetworkAvailable:
		return "unavailable on this machine"
	case state.sandbox.Capabilities.FullNetwork:
		return "on"
	}
	return "off"
}

// sandboxHeading opens the Sandbox section. JSON escapes every newline in a
// value, so no value can spell it.
const sandboxHeading = "## Sandbox\n\n```json\n"

// sandboxSectionOf is the Sandbox section of a context block, always its last,
// or "" for one with none.
func sandboxSectionOf(text string) string {
	i := strings.LastIndex(text, sandboxHeading)
	if i < 0 || i > 0 && !strings.HasSuffix(text[:i], "\n\n") {
		return ""
	}
	return text[i:]
}

// withSandboxReplaced is newest with its Sandbox section saying state. newest
// comes back unchanged when it already says so or has no such section.
func (s *service) withSandboxReplaced(newest string, state sandboxState) string {
	if !s.sandboxState.Available || sandboxSectionOf(newest) == "" {
		return newest
	}
	return s.withSandbox(withoutSection(newest, sandboxHeading), state)
}

// withSection is card with fields appended as the section heading.
func withSection(card, heading string, fields map[string]any) string {
	raw, err := json.Marshal(fields)
	if err == nil {
		card, err = clustercard.WithSection(card, heading, raw)
	}
	if err != nil { // coverage:ignore strings, lists of strings and counts always marshal, and WithSection takes any one value
		panic(err)
	}
	return card
}
