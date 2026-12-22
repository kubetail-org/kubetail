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

// A sandbox record, its switch and its capabilities, and a change to one.
import type { Chat } from '@/lib/chats';

export type SandboxSettings = Chat['sandbox'];

/** A change to a sandbox record: a field left out keeps its value. */
export type SandboxSettingsPatch = { enabled?: boolean; capabilities?: Partial<SandboxSettings['capabilities']> };

/** `sandbox`, a record or a patch, with the fields `patch` names changed, each capability on its own. */
export function patchSandbox<T extends SandboxSettingsPatch>(sandbox: T, patch: SandboxSettingsPatch): T {
  if (!sandbox.capabilities || !patch.capabilities) return { ...sandbox, ...patch };
  return { ...sandbox, ...patch, capabilities: { ...sandbox.capabilities, ...patch.capabilities } };
}
