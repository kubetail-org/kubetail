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
import { describe, expect, it } from 'vitest';

import { TONE } from '@/lib/cluster-health';

import { Tiles } from './tiles';

// A tile's three lines, by its label.
function tile(label: string): HTMLElement {
  return screen.getByText(label).parentElement!;
}

const pods = (failing: number, pending: number) => ({ running: 3, failing, pending, total: 3 + failing + pending });

describe('Tiles', () => {
  it('draws a spinner in place of every figure while loading', () => {
    render(<Tiles />);
    expect(screen.getAllByText('Loading…')).toHaveLength(4);
  });

  it('reads the nodes ready of all, and how many are not', () => {
    const { rerender } = render(<Tiles nodes={{ ready: 3, total: 3 }} />);
    expect(tile('Nodes ready')).toHaveTextContent('Nodes ready3 / 3All nodes Ready');
    expect(screen.getByText('All nodes Ready')).toHaveClass(TONE.ok.text);

    rerender(<Tiles nodes={{ ready: 2, total: 3 }} />);
    expect(screen.getByText('1 not ready')).toHaveClass(TONE.error.text);

    rerender(<Tiles nodes={{ ready: 0, total: 0 }} />);
    expect(screen.getByText('No nodes')).toHaveClass('text-muted-foreground');
  });

  it('keeps a held reading\u2019s figures, and what it found wrong, but claims no all-clear', () => {
    const { rerender } = render(<Tiles nodes={{ ready: 3, total: 3 }} pods={pods(0, 0)} live={false} />);
    expect(tile('Nodes ready')).toHaveTextContent(/^Nodes ready3 \/ 3$/);
    expect(tile('Pods running')).toHaveTextContent(/^Pods running3 \/ 3$/);
    expect(screen.queryByText('All pods running')).toBeNull();

    rerender(
      <Tiles nodes={{ ready: 0, total: 0 }} pods={{ running: 0, failing: 0, pending: 0, total: 0 }} live={false} />,
    );
    expect(screen.queryByText('No nodes')).toBeNull();
    expect(screen.queryByText('No pods')).toBeNull();

    rerender(<Tiles nodes={{ ready: 2, total: 3 }} pods={pods(1, 0)} live={false} />);
    expect(screen.getByText('1 not ready')).toBeInTheDocument();
    expect(screen.getByText('1 failing')).toBeInTheDocument();
  });

  it('reads the pods running of all, and the failing and pending', () => {
    const { rerender } = render(<Tiles pods={pods(1, 2)} />);
    expect(tile('Pods running')).toHaveTextContent('Pods running3 / 61 failing · 2 pending');
    expect(screen.getByText('1 failing')).toHaveClass(TONE.error.text);
    expect(screen.getByText('2 pending')).toHaveClass(TONE.attention.text);

    rerender(<Tiles pods={pods(1, 0)} />);
    expect(tile('Pods running')).toHaveTextContent(/1 failing$/);

    rerender(<Tiles pods={pods(0, 2)} />);
    expect(tile('Pods running')).toHaveTextContent(/3 \/ 52 pending$/);

    rerender(<Tiles pods={pods(0, 0)} />);
    expect(screen.getByText('All pods running')).toHaveClass(TONE.ok.text);

    // A scope with no pods, or Succeeded ones alone, has nothing running to vouch for.
    rerender(<Tiles pods={{ running: 0, failing: 0, pending: 0, total: 0 }} />);
    expect(tile('Pods running')).toHaveTextContent('Pods running0 / 0No pods');
    expect(screen.getByText('No pods')).toHaveClass('text-muted-foreground');
  });

  // The totals, never the rows the Namespaces card is given.
  it('counts the namespaces and their workloads', () => {
    const { rerender } = render(<Tiles namespaces={{ count: 5, workloads: 9 }} />);
    expect(tile('Namespaces')).toHaveTextContent('Namespaces59 workloads');

    rerender(<Tiles namespaces={{ count: 1, workloads: 1 }} />);
    expect(tile('Namespaces')).toHaveTextContent('Namespaces11 workload');
  });

  it('draws the warnings red only when there are some', () => {
    const { rerender } = render(<Tiles warnings={{ count: 2 }} />);
    expect(tile('Warnings')).toHaveTextContent('Warnings2in the last hour');
    expect(screen.getByText('2')).toHaveClass(TONE.error.text);

    rerender(<Tiles warnings={{ count: 0 }} />);
    expect(screen.getByText('0')).not.toHaveClass(TONE.error.text);
  });

  // The new chat's glance: smaller figures, two by two until both the window is 960px
  // wide and the container 512px.
  it('draws smaller figures in a compact row that follows the window and its container', () => {
    const { container, rerender } = render(<Tiles namespaces={{ count: 5, workloads: 9 }} />);
    expect(screen.getByText('5')).toHaveClass('text-[22px]');
    expect(container.firstChild).toHaveClass('@3xl:grid-cols-4');

    rerender(<Tiles namespaces={{ count: 5, workloads: 9 }} compact />);
    expect(screen.getByText('5')).toHaveClass('text-base');
    expect(container.firstChild).toHaveClass('grid-cols-2', 'min-[960px]:@lg:grid-cols-4');
    expect((container.firstChild as HTMLElement).firstChild).toHaveClass('py-2.25');
  });
});
