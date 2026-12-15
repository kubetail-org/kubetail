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
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest';

import { incidentRecord } from '@/test-utils';

const { openDialog } = vi.hoisted(() => ({ openDialog: vi.fn() }));
vi.mock('@/lib/dialog', () => ({ useDialog: () => ({ openDialog }) }));

const { IncidentMarker } = await import('./incident-marker');

const marker = () => screen.getByRole('button', { name: /^Open incident/ });
const icon = () => marker().querySelector('svg')!;

beforeEach(() => openDialog.mockClear());

describe('IncidentMarker', () => {
  it('draws nothing for an object with no open incident', () => {
    const { container } = render(<IncidentMarker incidents={[]} />);
    expect(container).toBeEmptyDOMElement();
  });

  it('names an open incident in its severity’s tone, and opens it on a press', async () => {
    const user = userEvent.setup();
    render(<IncidentMarker incidents={[incidentRecord({ id: 'i7' })]} />);
    expect(marker()).toHaveAccessibleName('Open incident: Crash loop');
    expect(icon()).toHaveClass('text-destructive');
    await user.click(marker());
    expect(openDialog).toHaveBeenCalledWith('incidents', 'i7');
  });

  it('is reached and pressed from the keyboard', async () => {
    const user = userEvent.setup();
    render(<IncidentMarker incidents={[incidentRecord()]} />);
    await user.tab();
    expect(marker()).toHaveFocus();
    await user.keyboard('{Enter}');
    expect(openDialog).toHaveBeenCalledWith('incidents', 'i1');
  });

  it('lists each incident with its state in a tooltip on hover', async () => {
    const user = userEvent.setup();
    onTestFinished(() => {
      vi.useRealTimers();
    });
    vi.useFakeTimers({ toFake: ['Date'] });
    vi.setSystemTime(Date.parse('2026-11-01T00:10:00Z'));
    render(
      <IncidentMarker
        incidents={[
          incidentRecord({ id: 'a', lastStartedAt: '2026-11-01T00:00:00Z' }),
          incidentRecord({ id: 'b', signalLabel: 'Pending', lastStartedAt: '2026-11-01T00:05:00Z' }),
        ]}
      />,
    );
    await user.hover(marker());
    const items = await screen.findAllByRole('listitem');
    expect(items.map((li) => li.textContent)).toEqual(['Crash loop · Started 10m ago', 'Pending · Started 5m ago']);
  });

  it('names every open incident, and draws and opens the first', async () => {
    const user = userEvent.setup();
    render(
      <IncidentMarker
        incidents={[
          incidentRecord({ id: 'a', signalLabel: 'Replicas unavailable', severity: 'Warning' }),
          incidentRecord({ id: 'b' }),
        ]}
      />,
    );
    expect(marker()).toHaveAccessibleName('Open incidents: Replicas unavailable, Crash loop');
    expect(icon()).toHaveClass('text-warning');
    await user.click(marker());
    expect(openDialog).toHaveBeenCalledWith('incidents', 'a');
  });
});
