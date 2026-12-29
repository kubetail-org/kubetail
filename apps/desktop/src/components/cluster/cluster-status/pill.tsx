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

// The cluster's overall tone in one word, on a tinted pill: in the popover's header the pill
// stands alone, so a green Healthy reads at a glance.
import { StatusPill } from '@/components/primitives/status-pill';
import type { Tone } from '@/lib/tone';

const LABEL: Record<Tone, string> = {
  ok: 'Healthy',
  attention: 'Degraded',
  error: 'Unhealthy',
  muted: 'Inactive',
};

export function ClusterStatusPill({ tone, syncing = false }: { tone: Tone; syncing?: boolean }) {
  return <StatusPill label={syncing ? 'Syncing' : LABEL[tone]} tone={tone} syncing={syncing} tinted />;
}
