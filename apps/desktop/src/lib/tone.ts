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

// The app's status palette: four tones ranked by severity, green, amber, red and grey.
export type Tone = 'ok' | 'attention' | 'error' | 'muted';

// Per tone: its severity, its dot fill and its label's colour, from @kubetail/ui's status colours.
export const TONE: Record<Tone, { severity: number; dot: string; text: string }> = {
  error: { severity: 3, dot: 'bg-destructive', text: 'text-destructive' },
  attention: { severity: 2, dot: 'bg-warning', text: 'text-warning' },
  ok: { severity: 1, dot: 'bg-success', text: 'text-success' },
  muted: { severity: 0, dot: 'bg-muted-foreground/50', text: 'text-muted-foreground' },
};

// The tone a status is drawn in. A status catching up at `ok` is drawn muted, since green
// says caught up; a worse tone keeps its colour, which may be the only place it shows.
export function drawnTone(tone: Tone, syncing: boolean): Tone {
  return syncing && tone === 'ok' ? 'muted' : tone;
}
