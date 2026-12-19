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

import { render } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import { ProviderIcon } from './provider-icon';

const IDS = [
  'anthropic',
  'chatgpt',
  'deepseek',
  'fireworks',
  'gemini',
  'groq',
  'mistral',
  'ollama',
  'openai',
  'opencode-go',
  'openrouter',
  'together',
  'xai',
];

describe('ProviderIcon', () => {
  it.each(IDS)('draws %s as its mark', (id) => {
    const { container } = render(<ProviderIcon id={id} label="Name" />);
    const mark = container.querySelector(`[data-provider="${id}"]`);
    expect(mark?.tagName).toBe('svg');
    expect(mark).toHaveAttribute('aria-hidden', 'true');
    expect(mark).toHaveClass('size-4');
  });

  // The production CSP refuses a style attribute, so no mark may carry one.
  it('draws no mark with a style attribute', () => {
    for (const id of IDS) {
      const { container, unmount } = render(<ProviderIcon id={id} label="Name" />);
      expect(container.querySelector('[style]')).toBeNull();
      unmount();
    }
  });

  it('draws a provider with no mark as its initial', () => {
    const { container } = render(<ProviderIcon id="my-vllm" label="qwen host" />);
    const mark = container.querySelector('[data-provider="my-vllm"]');
    expect(mark?.tagName).toBe('SPAN');
    expect(mark).toHaveTextContent(/^q$/);
    expect(mark).toHaveClass('bg-muted', 'text-muted-foreground');
  });

  it('finds no mark on the prototype', () => {
    const { container } = render(<ProviderIcon id="constructor" label="Odd" />);
    expect(container.querySelector('[data-provider="constructor"]')).toHaveTextContent(/^O$/);
  });
});
