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

import { render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import type { ChatToolCall } from '@/lib/chats';

import { LiveLine } from './live-line';

// A running call, as far as the line reads one.
const running = (over: Partial<ChatToolCall> = {}) =>
  ({
    status: 'Running',
    actionKind: 'Command',
    action: { description: "Read the worker's last 50 log lines" },
    ...over,
  }) as ChatToolCall;

const NOW = Date.parse('2026-11-15T10:00:08Z');
const line = () => screen.getByRole('status');

describe('LiveLine', () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  it('says the answer is thinking until text arrives, then writing, with the time worked', () => {
    vi.useFakeTimers({ now: NOW, toFake: ['Date'] });
    const { rerender } = render(<LiveLine call={undefined} writing={false} paused={false} since={NOW - 8000} />);
    expect(line().parentElement).toHaveTextContent(/^Thinking8s$/);
    expect(screen.getByTestId('live-mark')).toBeInTheDocument();

    rerender(<LiveLine call={undefined} writing paused={false} since={NOW - 8000} />);
    expect(line().parentElement).toHaveTextContent(/^Writing8s$/);
  });

  // The live region announces a change of activity, never each tick of the clock.
  it('keeps the ticking time outside its live region', () => {
    vi.useFakeTimers({ now: NOW, toFake: ['Date'] });
    render(<LiveLine call={running()} writing paused={false} since={NOW - 8000} />);
    expect(line()).toHaveTextContent(/^Running a command: Read the worker's last 50 log lines$/);
    expect(line()).not.toHaveTextContent('8s');
  });

  // The kind never wraps: a long description is what gives way, cut short.
  it('keeps the kind on one line beside a long description', () => {
    render(<LiveLine call={running()} writing paused={false} since={NOW} />);
    expect(screen.getByText('Running a command:')).toHaveClass('shrink-0', 'whitespace-nowrap');
    // Below this width the description takes a line of its own, where it has room to end in an ellipsis.
    expect(screen.getByText("Read the worker's last 50 log lines").closest('.flex-1')).toHaveClass('min-w-12');
  });

  // The paused sentence is long: it wraps in a narrow pane rather than run out of it.
  it('lets the paused sentence wrap', () => {
    render(<LiveLine call={undefined} writing paused since={NOW} />);
    const sentence = screen.getByText('Paused until you decide on the request below');
    expect(sentence).toHaveClass('min-w-0');
    expect(sentence).not.toHaveClass('shrink-0');
    expect(sentence).not.toHaveClass('whitespace-nowrap');
  });

  // A memory call for every cluster says so whether it runs or waits, ahead of
  // the description so the cut never takes it, on a line of its own if need be.
  it('says a memory call for every cluster is for every cluster, running or waiting', () => {
    const memory = (scope: string, status: ChatToolCall['status'] = 'Running') =>
      running({
        status,
        actionKind: 'Memory',
        action: { description: 'Note the prod rollout window', memory: { scope } } as ChatToolCall['action'],
      });
    const { rerender } = render(<LiveLine call={memory('everywhere')} writing paused={false} since={NOW} />);
    expect(line()).toHaveTextContent(/^Updating memory for every cluster: Note the prod rollout window$/);
    const scope = screen.getByText('for every cluster', { exact: false });
    expect(scope).toHaveClass('shrink-0', 'whitespace-nowrap');
    expect(line()).toHaveClass('flex-wrap');
    expect(screen.getByText('Note the prod rollout window').closest('.flex-1')).not.toBeNull();

    rerender(<LiveLine call={memory('everywhere', 'AwaitingApproval')} writing paused since={NOW} />);
    expect(line()).toHaveTextContent(/^Paused until you decide on the request below \(for every cluster\)$/);

    rerender(<LiveLine call={memory('cluster')} writing paused={false} since={NOW} />);
    expect(line()).toHaveTextContent(/^Updating memory: Note the prod rollout window$/);
  });

  // A live region added along with its text can go unannounced, so one status
  // element carries every state.
  it('keeps one status element from running to paused and back', () => {
    const { rerender } = render(<LiveLine call={running()} writing paused={false} since={NOW} />);
    const status = line();
    rerender(<LiveLine call={undefined} writing paused since={NOW} />);
    expect(line()).toBe(status);
    expect(status).toHaveTextContent(/^Paused until you decide on the request below$/);
    rerender(<LiveLine call={undefined} writing paused={false} since={NOW} />);
    expect(line()).toBe(status);
    expect(status).toHaveTextContent(/^Writing$/);
  });

  it("names a running call by its kind and the model's description of it", () => {
    render(<LiveLine call={running()} writing paused={false} since={NOW} />);
    expect(line()).toHaveTextContent("Running a command: Read the worker's last 50 log lines");
    // The model's claim is drawn as the model's: italic, spelled.
    expect(screen.getByText("Read the worker's last 50 log lines").closest('.italic')).not.toBeNull();
  });

  it('spells an invisible character in the description', () => {
    render(
      <LiveLine
        call={running({ action: { description: 'list\u200bpods' } as ChatToolCall['action'] })}
        writing={false}
        paused={false}
        since={NOW}
      />,
    );
    expect(line()).toHaveTextContent('list\\u{200B}pods');
  });

  it('names a call with no description, or of no known kind, by what it is', () => {
    const { rerender } = render(
      <LiveLine call={running({ actionKind: 'KubeQuery', action: null })} writing={false} paused={false} since={NOW} />,
    );
    expect(line()).toHaveTextContent(/^Querying the cluster$/);

    rerender(
      <LiveLine call={running({ actionKind: null, action: null })} writing={false} paused={false} since={NOW} />,
    );
    expect(line()).toHaveTextContent(/^Running a tool$/);
  });

  it('says the turn is paused, with no mark and no time, while it waits on a request', () => {
    render(<LiveLine call={running()} writing paused since={NOW} />);
    expect(line().parentElement).toHaveTextContent(/^Paused until you decide on the request below$/);
    expect(screen.queryByTestId('live-mark')).toBeNull();
  });
});
