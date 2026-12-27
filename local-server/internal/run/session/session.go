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

// Package session is one agent run's identity and policy. A leaf: a proxy
// imports it to read the session a run's token maps to, so it imports no proxy.
package session

import (
	"context"
	"slices"

	"github.com/kubetail-org/kubetail/local-server/internal/run/foldercheck"
	"github.com/kubetail-org/kubetail/local-server/internal/run/permissions"
)

// Kind is what kind of agent a session runs: the principal its runs' actions
// carry, so there is one list.
type Kind = permissions.Principal

const (
	Chat     = permissions.Chat
	Subagent = permissions.Subagent
	Monitor  = permissions.Monitor
	Console  = permissions.Console
)

// CapabilitySource is why a sandboxed command has a capability. It is stored on
// the call's record as it is spelled here.
type CapabilitySource string

const (
	NoCapability           CapabilitySource = ""
	CapabilityFromSetting  CapabilitySource = "setting"  // the capability of the run's sandbox
	CapabilityFromApproval CapabilitySource = "approved" // the user approved the call's own request
	CapabilityFromConsole  CapabilitySource = "console"  // the Sandbox console's Full network access checkbox
)

// Sandbox is a session's sandbox as one read found it.
type Sandbox struct {
	// Enabled is whether its commands run in the sandbox; outside it each asks.
	Enabled bool
	// Capabilities applies only in the sandbox.
	Capabilities SandboxCapabilities
}

// SandboxCapabilities is what a session's sandboxed commands reach beyond the
// sandbox.
type SandboxCapabilities struct {
	// FullNetwork is whether they reach the internet and the local network.
	FullNetwork bool
	// Platforms is the cloud platforms they may reach, each while its switch is on.
	Platforms []permissions.Target
}

// Session is one agent run's policy: what its tools and the proxies its runs
// serve read to decide what it may do. The chat and cluster it runs in are the
// runtime's. chat builds one for each run it starts; a subagent's is Narrow of
// the one for its own run.
type Session struct {
	Kind Kind
	// Policy is the mode and rules an action on target in account is decided
	// by. It is read live on every decision, so a mode or rule changed meanwhile
	// applies to the next one.
	// What a principal may never do is the boundary's, which no policy lifts.
	Policy func(ctx context.Context, target permissions.Target, account string) permissions.Policy
	// Sandbox is the run's sandbox, read live at each command's gate. A read
	// that fails is an error, never a side. Nil is a session always in the
	// sandbox that reaches nothing beyond it; every reader goes through ReadSandbox.
	Sandbox func(context.Context) (Sandbox, error)
	// Folders is the session's folder grants, the chat's joined with the always
	// ones, each checked when read, whichever side the run is on. A read that
	// fails is an error, never an empty list. Nil reads none: only the chat's
	// builder sets it, and every reader goes through GrantedFolders or, for a
	// command already approved in the sandbox, SandboxedFolders.
	Folders func(context.Context) ([]Folder, error)
}

// Folder is one folder a session's commands may read, or read and write.
type Folder = foldercheck.Folder

// PolicyFor is the policy an action on target in account is decided by: the
// session's, read now, joined by the rules its command's answers added. A
// session with no Policy is read-only with no rules.
func (s Session) PolicyFor(ctx context.Context, target permissions.Target, account string, commandRules []permissions.Rule) permissions.Policy {
	if s.Policy == nil {
		return permissions.Policy{Mode: permissions.ModeReadOnly}
	}
	p := s.Policy(ctx, target, account)
	p.Rules = append(slices.Clip(p.Rules), commandRules...)
	return p
}

// ReadSandbox is the session's sandbox now: enabled, reaching nothing, when it
// has no Sandbox.
func (s Session) ReadSandbox(ctx context.Context) (Sandbox, error) {
	if s.Sandbox == nil {
		return Sandbox{Enabled: true}, nil
	}
	return s.Sandbox(ctx)
}

// NeverHasFullNetwork is whether no command of the session may have full network
// access, the user's approval included.
func (s Session) NeverHasFullNetwork() bool { return s.Sandbox == nil }

// GrantedFolders is the session's folders now: none outside the sandbox, or when
// it has no Folders.
func (s Session) GrantedFolders(ctx context.Context) ([]Folder, error) {
	sandbox, err := s.ReadSandbox(ctx)
	if err != nil || !sandbox.Enabled {
		return nil, err
	}
	return s.SandboxedFolders(ctx)
}

// SandboxedFolders is the folders of a command approved in the sandbox: the
// approval picked its side, so the switch is not read again.
func (s Session) SandboxedFolders(ctx context.Context) ([]Folder, error) {
	if s.Folders == nil {
		return nil, nil
	}
	return s.Folders(ctx)
}

// Narrow is s as a subagent's: Kind Subagent when s is a chat's, the one kind
// that spawns one; any other keeps its kind, so a narrowed monitor stays a
// monitor. Its readers are s's, which are the subagent's own run's.
func Narrow(s Session) Session {
	if s.Kind == Chat {
		s.Kind = Subagent
	}
	return s
}
