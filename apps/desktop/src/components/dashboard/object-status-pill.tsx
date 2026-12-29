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

// An object's status (the mockups' `K8s/StatusPill`), coloured by its verdict.
import { StatusPill } from '@/components/primitives/status-pill';
import { type StatusVerdict, VERDICT_TONE } from '@/lib/cluster-cached-data-objects';

export function ObjectStatusPill({ label, verdict }: { label: string; verdict: StatusVerdict }) {
  return <StatusPill label={label} tone={VERDICT_TONE[verdict]} />;
}
