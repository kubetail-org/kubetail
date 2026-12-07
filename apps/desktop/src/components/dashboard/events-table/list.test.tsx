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

import type { ClusterCachedDataEvent } from '@/lib/cluster-cached-data-events';
import { stubLayout } from '@/test-utils';

import { EventsList } from './list';

function evt(uid: string): ClusterCachedDataEvent {
  return {
    uid,
    name: `my-pod.${uid}`,
    type: 'Normal',
    reason: `Reason-${uid}`,
    message: '',
    count: 1,
    firstSeen: '2026-07-20T09:00:00Z',
    lastSeen: '2026-07-20T09:59:48Z',
    involvedUID: '',
    involvedAPIGroup: '',
    involvedKind: 'Pod',
    involvedNamespace: 'default',
    involvedName: 'my-pod',
    reportingController: '',
    reportingInstance: '',
  };
}

const many = Array.from({ length: 200 }, (_, i) => evt(`e${i}`));

function show(rows: ClusterCachedDataEvent[], openUid: string) {
  const onOpen = vi.fn();
  render(<EventsList rows={rows} inScope={rows.length + 1} openUid={openUid} onOpen={onOpen} />);
  return onOpen;
}

const row = (uid: string) => screen.getByText(`Reason-${uid}`).closest('button')!;

stubLayout(400);

describe('EventsList', () => {
  it('marks the open row, and opens the one pressed', () => {
    const onOpen = show(many.slice(0, 2), 'e0');
    expect(row('e0')).toHaveAttribute('aria-current', 'true');
    expect(row('e1')).not.toHaveAttribute('aria-current');
    fireEvent.click(row('e1'));
    expect(onOpen).toHaveBeenCalledWith('e1');
  });

  it('starts with an open row far down in view', () => {
    show(many, 'e150');
    expect(row('e150')).toHaveAttribute('aria-current', 'true');
    expect(screen.queryByText('Reason-e0')).toBeNull();
  });

  // The tab or the search hides it.
  it('starts at the top when the open row is not among the rows', () => {
    show(many, 'hidden');
    expect(row('e0')).toBeInTheDocument();
  });

  it('counts the rows it shows against those in scope', () => {
    show(many.slice(0, 2), 'e0');
    expect(screen.getByText(/^Showing/)).toHaveTextContent('Showing 2 of 3 events');
  });
});
