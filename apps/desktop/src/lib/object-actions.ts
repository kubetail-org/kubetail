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

// The actions on an object. YAML, Copy name and Ask are every kind's; Logs is a kind's
// whose objects a log view can follow.
import type { LogsViewSourceKind } from '@/gql/graphql';
import { gvrKey } from '@/lib/gvr';
import type { GVR } from '@/lib/gvr';

// The object an action is on: its kind, and the uid that tells it from a namesake.
export type ObjectRef = {
  apiVersion: string;
  resource: string;
  kind: string;
  uid: string;
  namespace: string;
  name: string;
};

export type ObjectAction = 'yaml' | 'logs' | 'ask';

// A menu item: an action the caller handles, or the name copied by the menu.
export type ObjectMenuItem = ObjectAction | 'copy-name';

// What an open object's header menu offers: its page shows Events and has a Logs button.
export const HEADER_MENU_ITEMS: readonly ObjectMenuItem[] = ['yaml', 'copy-name', 'ask'];

// The kinds a log view reads, by gvrKey: matched on API group and plural, so a CRD reusing
// a built-in's kind name is not one.
const LOGS_KINDS = new Map<string, LogsViewSourceKind>([
  ['v1/pods', 'Pod'],
  ['apps/v1/deployments', 'Deployment'],
  ['apps/v1/statefulsets', 'StatefulSet'],
  ['apps/v1/daemonsets', 'DaemonSet'],
  ['apps/v1/replicasets', 'ReplicaSet'],
  ['batch/v1/jobs', 'Job'],
  ['batch/v1/cronjobs', 'CronJob'],
]);

export function logsSourceKind(gvr: GVR): LogsViewSourceKind | undefined {
  return LOGS_KINDS.get(gvrKey(gvr));
}

// The actions that cannot run yet: a log window opens once the log windows are ready, and
// Ask once the new chat's draft can take it.
export function disabledActions({ logs, ask }: { logs: boolean; ask: boolean }): ObjectAction[] {
  const disabled: ObjectAction[] = [];
  if (!logs) disabled.push('logs');
  if (!ask) disabled.push('ask');
  return disabled;
}

// What a row's menu offers.
export function rowMenuItems(gvr: GVR): ObjectMenuItem[] {
  return logsSourceKind(gvr) ? ['yaml', 'logs', 'copy-name', 'ask'] : ['yaml', 'copy-name', 'ask'];
}
