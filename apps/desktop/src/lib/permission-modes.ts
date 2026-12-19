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

// The permission modes as the UI names them, shared by Settings › Permissions
// and the composer's menu.
import type { PermissionMode } from '@/gql/graphql';

type ModeOption = { value: PermissionMode; label: string; line: string; disabled?: boolean };

// Each mode with what it asks, from the strictest. Auto is not yet offered: one
// already stored is drawn and can be left, never picked.
// Offering it waits on the composer's menu: docs/TODO.md, *Security*.
export const MODES: ModeOption[] = [
  {
    value: 'ReadOnly',
    label: 'Read-only',
    line: 'Every change to the cluster is refused. Showing Secret data asks you first, unless a rule allows it.',
  },
  {
    value: 'Manual',
    label: 'Manual',
    line: 'Reads run. Changes and showing Secret data ask you first, unless a rule allows them.',
  },
  {
    value: 'Auto',
    label: 'Auto',
    line: 'Changes run and Secret data is shown without asking, except what always asks.',
    disabled: true,
  },
];

const LOOSENESS: Record<PermissionMode, number> = { ReadOnly: 0, Manual: 1, Auto: 2 };

/** Whether `mode` lets through more than `than`. */
export const looser = (mode: PermissionMode, than: PermissionMode) => LOOSENESS[mode] > LOOSENESS[than];

/** The stricter of two modes, as the Local Server decides a chat's actions. */
export const stricter = (a: PermissionMode, b: PermissionMode) => (looser(a, b) ? b : a);
