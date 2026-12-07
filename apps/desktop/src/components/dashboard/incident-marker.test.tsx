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
import { beforeEach, describe, expect, it, vi } from 'vitest';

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
    expect(marker()).not.toHaveAttribute('data-baseline');
    expect(icon()).toHaveClass('text-red-600');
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

  it('names the incident in a tooltip on hover', async () => {
    const user = userEvent.setup();
    render(<IncidentMarker incidents={[incidentRecord()]} />);
    await user.hover(marker());
    expect(await screen.findByText('Open incident: Crash loop', { selector: ':not(button)' })).toBeInTheDocument();
  });

  it('draws a baseline incident in grey and says it was found when monitoring started', () => {
    render(<IncidentMarker incidents={[incidentRecord({ baseline: true })]} />);
    expect(marker()).toHaveAccessibleName('Open incident: Crash loop, found when monitoring started');
    expect(marker()).toHaveAttribute('data-baseline', 'true');
    expect(icon()).toHaveClass('text-muted-foreground');
  });

  it('names every open incident, and opens the first that alerted over a baseline one', async () => {
    const user = userEvent.setup();
    render(
      <IncidentMarker
        incidents={[
          incidentRecord({ id: 'b', baseline: true }),
          incidentRecord({ id: 'a', signalLabel: 'Replicas unavailable', severity: 'Warning' }),
        ]}
      />,
    );
    expect(marker()).toHaveAccessibleName('Open incidents: Crash loop, Replicas unavailable');
    expect(icon()).toHaveClass('text-amber-600');
    await user.click(marker());
    expect(openDialog).toHaveBeenCalledWith('incidents', 'a');
  });
});
