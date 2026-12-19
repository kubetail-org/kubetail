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

// A model provider's mark, 16px, in the colour of the text around it. A provider with no mark,
// such as one the user added, is its initial on a muted square.
import type { ComponentType, SVGProps } from 'react';

import Anthropic from '@/assets/providers/anthropic.svg?react';
import DeepSeek from '@/assets/providers/deepseek.svg?react';
import Fireworks from '@/assets/providers/fireworks.svg?react';
import Gemini from '@/assets/providers/gemini.svg?react';
import Groq from '@/assets/providers/groq.svg?react';
import Mistral from '@/assets/providers/mistral.svg?react';
import Ollama from '@/assets/providers/ollama.svg?react';
import OpenAI from '@/assets/providers/openai.svg?react';
import OpenCode from '@/assets/providers/opencode.svg?react';
import OpenRouter from '@/assets/providers/openrouter.svg?react';
import Together from '@/assets/providers/together.svg?react';
import XAI from '@/assets/providers/xai.svg?react';

// By the provider's id, as Local-Server's catalog names it. The ChatGPT plan is OpenAI's.
const MARKS: Record<string, ComponentType<SVGProps<SVGSVGElement>>> = {
  anthropic: Anthropic,
  chatgpt: OpenAI,
  deepseek: DeepSeek,
  fireworks: Fireworks,
  gemini: Gemini,
  groq: Groq,
  mistral: Mistral,
  ollama: Ollama,
  openai: OpenAI,
  'opencode-go': OpenCode,
  openrouter: OpenRouter,
  together: Together,
  xai: XAI,
};

export function ProviderIcon({ id, label }: { id: string; label: string }) {
  // `hasOwn`: the id is the server's, and an id such as `constructor` must not find a prototype's.
  const Mark = Object.hasOwn(MARKS, id) ? MARKS[id] : undefined;
  if (Mark) return <Mark aria-hidden data-provider={id} className="size-4 shrink-0" />;
  return (
    <span
      aria-hidden
      data-provider={id}
      className="flex size-4 shrink-0 items-center justify-center rounded-sm bg-muted text-xs leading-none font-semibold text-muted-foreground"
    >
      {label.charAt(0)}
    </span>
  );
}
