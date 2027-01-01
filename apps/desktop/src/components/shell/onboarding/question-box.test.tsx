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

import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';

import { expectProseText } from '@/test-utils';

import { QuestionBox } from './question-box';

const field = () => screen.getByRole('textbox', { name: 'Your first question' });

describe('QuestionBox', () => {
  it('is a prose box', () => {
    render(<QuestionBox question="" onChange={vi.fn()} onAsk={vi.fn()} />);
    expectProseText(field());
  });

  it('asks on Enter once there is a question, with no button of its own', () => {
    const onAsk = vi.fn();
    const { rerender } = render(<QuestionBox question="  " onChange={vi.fn()} onAsk={onAsk} />);
    expect(screen.queryByRole('button', { name: 'Ask' })).not.toBeInTheDocument();
    fireEvent.submit(field().closest('form')!);
    expect(onAsk).not.toHaveBeenCalled();

    rerender(<QuestionBox question="Why?" onChange={vi.fn()} onAsk={onAsk} />);
    fireEvent.submit(field().closest('form')!);
    expect(onAsk).toHaveBeenCalledOnce();
  });

  it('passes what is typed', () => {
    const onChange = vi.fn();
    render(<QuestionBox question="" onChange={onChange} onAsk={vi.fn()} />);
    fireEvent.change(field(), { target: { value: 'Hi' } });
    expect(onChange).toHaveBeenCalledExactlyOnceWith('Hi');
  });

  it('fills the box from a suggestion without asking, naming the cluster when there is one', () => {
    const onChange = vi.fn();
    const onAsk = vi.fn();
    const { rerender } = render(<QuestionBox question="" onChange={onChange} onAsk={onAsk} />);
    fireEvent.click(screen.getByRole('button', { name: 'What changed in my cluster today?' }));
    expect(onChange).toHaveBeenLastCalledWith('What changed in my cluster today?');
    expect(onAsk).not.toHaveBeenCalled();

    rerender(<QuestionBox question="" onChange={onChange} onAsk={onAsk} cluster="minikube" />);
    fireEvent.click(screen.getByRole('button', { name: 'Which pods restarted in the last hour?' }));
    expect(onChange).toHaveBeenLastCalledWith('Which pods restarted in the last hour?');
    expect(screen.getByRole('button', { name: 'What changed on minikube today?' })).toBeInTheDocument();
  });

  it('holds the box and its suggestions when there is no cluster to ask', () => {
    const onAsk = vi.fn();
    render(<QuestionBox question="Why?" onChange={vi.fn()} onAsk={onAsk} disabled />);
    expect(field()).toBeDisabled();
    for (const name of ['Which pods restarted in the last hour?', 'What changed in my cluster today?']) {
      expect(screen.getByRole('button', { name })).toBeDisabled();
    }
    fireEvent.submit(field().closest('form')!);
    expect(onAsk).not.toHaveBeenCalled();
  });
});
