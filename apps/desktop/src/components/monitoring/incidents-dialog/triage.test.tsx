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

import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { Incident, IncidentTriage, MonitoringTriageModel } from '@/lib/incidents';
import type { Model } from '@/lib/models';
import { incidentRecord, monitorTargetRecord } from '@/test-utils';

// What the mocked hooks answer; `sandbox` is undefined until Local-Server says.
type State = {
  models: Model[];
  sandbox: boolean | undefined;
  sending: Set<string>;
  errors: Map<string, string>;
  setting: MonitoringTriageModel | null | undefined;
  catalogLive: boolean;
  settingLive: boolean;
};

const { state, triage, openDialog } = vi.hoisted(() => {
  const initial: State = {
    models: [],
    sandbox: true,
    sending: new Set(),
    errors: new Map(),
    setting: null,
    catalogLive: true,
    settingLive: true,
  };
  return { state: initial, triage: vi.fn(async () => {}), openDialog: vi.fn() };
});

vi.mock('@/lib/models', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/models')>()),
  useModels: () => ({ models: state.models, snapshotComplete: true, live: state.catalogLive }),
}));
vi.mock('@/lib/sandbox', () => ({ useSandbox: () => ({ available: state.sandbox }) }));
vi.mock('@/lib/incidents', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/incidents')>()),
  useIncidentTriage: () => ({ sending: state.sending, errors: state.errors, triage }),
  useMonitoringTriageModel: () => ({ setting: state.setting, live: state.settingLive }),
}));
vi.mock('@/lib/dialog', () => ({ useDialog: () => ({ openDialog }) }));

const { IncidentTriageSection } = await import('./triage');

const model = (providerID: string, id: string): Model => ({
  provider: { id: providerID, label: providerID },
  id,
  label: id,
  efforts: ['low', 'high'],
  defaultEffort: 'low',
});

const target = monitorTargetRecord();
const none = incidentRecord().triage;
const withTriage = (t: Partial<IncidentTriage>): Incident => incidentRecord({ triage: { ...none, ...t } });

const action = () => screen.queryByRole('button', { name: /Triage/ });

// Picks the other provider's model in the model picker.
async function pickGPT() {
  await userEvent.click(screen.getByRole('button', { name: /^Model:/ }));
  await userEvent.click(await screen.findByRole('menuitem', { name: /^Provider:/ }));
  await userEvent.click(await screen.findByRole('menuitemradio', { name: 'openai' }));
  await userEvent.click(screen.getByRole('menuitemradio', { name: 'gpt' }));
}

beforeEach(() => {
  vi.clearAllMocks();
  state.models = [model('anthropic', 'claude'), model('openai', 'gpt')];
  state.sandbox = true;
  state.sending = new Set();
  state.errors = new Map();
  state.setting = null;
  state.catalogLive = true;
  state.settingLive = true;
});

describe('IncidentTriageSection', () => {
  it('asks for a triage of the incident on the model picked', async () => {
    render(<IncidentTriageSection incident={incidentRecord()} target={target} />);
    await userEvent.click(screen.getByRole('button', { name: 'Triage with AI' }));
    expect(triage).toHaveBeenCalledWith(
      'i1',
      { model: { providerID: 'anthropic', id: 'claude' }, effort: 'low' },
      false,
    );
  });

  it('turns automatic triage on only with the press: ticking alone sends nothing', async () => {
    render(<IncidentTriageSection incident={incidentRecord()} target={target} />);
    const box = screen.getByRole('checkbox', { name: 'Always triage new incidents with this model' });
    await userEvent.click(box);
    await userEvent.click(box);
    expect(box).not.toBeChecked();
    await userEvent.click(box);
    expect(triage).not.toHaveBeenCalled();

    await userEvent.click(screen.getByRole('button', { name: 'Triage with AI' }));
    expect(triage).toHaveBeenCalledWith(
      'i1',
      { model: { providerID: 'anthropic', id: 'claude' }, effort: 'low' },
      true,
    );
  });

  // A catalog held through a reconnect may offer a model another window's change took away.
  it('waits for a live catalog', () => {
    state.catalogLive = false;
    render(<IncidentTriageSection incident={incidentRecord()} target={target} />);
    expect(screen.getByRole('button', { name: 'Triage with AI' })).toBeDisabled();
  });

  it('refuses a pick whose effort the model no longer offers', async () => {
    const view = render(<IncidentTriageSection incident={incidentRecord()} target={target} />);
    await pickGPT();
    expect(screen.getByRole('button', { name: 'Triage with AI' })).toBeEnabled();

    state.models = [
      model('anthropic', 'claude'),
      { ...model('openai', 'gpt'), efforts: ['high'], defaultEffort: 'high' },
    ];
    view.rerender(<IncidentTriageSection incident={incidentRecord()} target={target} />);
    expect(screen.getByRole('button', { name: 'Triage with AI' })).toBeDisabled();
    expect(screen.getByText('The model no longer offers this effort.')).toBeInTheDocument();
  });

  it('runs a picked model that has dropped its effort levels with none', async () => {
    const view = render(<IncidentTriageSection incident={incidentRecord()} target={target} />);
    await pickGPT();

    state.models = [model('anthropic', 'claude'), { ...model('openai', 'gpt'), efforts: [], defaultEffort: '' }];
    view.rerender(<IncidentTriageSection incident={incidentRecord()} target={target} />);
    expect(screen.queryByText('The model no longer offers this effort.')).toBeNull();
    await userEvent.click(screen.getByRole('button', { name: 'Triage with AI' }));
    expect(triage).toHaveBeenCalledWith('i1', { model: { providerID: 'openai', id: 'gpt' }, effort: '' }, false);
  });

  // The box writes the setting, which a held read may show as it was before another
  // window changed it.
  it('holds a press that turns automatic triage on until the setting is live', async () => {
    state.settingLive = false;
    const view = render(<IncidentTriageSection incident={incidentRecord()} target={target} />);
    expect(screen.getByRole('button', { name: 'Triage with AI' })).toBeEnabled();
    await userEvent.click(screen.getByRole('checkbox', { name: 'Always triage new incidents with this model' }));
    expect(screen.getByRole('button', { name: 'Triage with AI' })).toBeDisabled();

    state.settingLive = true;
    view.rerender(<IncidentTriageSection incident={incidentRecord()} target={target} />);
    await userEvent.click(screen.getByRole('button', { name: 'Triage with AI' }));
    expect(triage).toHaveBeenLastCalledWith('i1', expect.anything(), true);
  });

  it('unticks the box once pressed, so a later press asks for it again', async () => {
    const view = render(<IncidentTriageSection incident={incidentRecord()} target={target} />);
    await userEvent.click(screen.getByRole('checkbox', { name: 'Always triage new incidents with this model' }));
    await userEvent.click(screen.getByRole('button', { name: 'Triage with AI' }));
    expect(triage).toHaveBeenLastCalledWith('i1', expect.anything(), true);

    // The setting saved, then turned off in another window.
    state.setting = { providerID: 'anthropic', modelID: 'claude', effort: 'low' };
    view.rerender(<IncidentTriageSection incident={incidentRecord()} target={target} />);
    state.setting = null;
    view.rerender(<IncidentTriageSection incident={incidentRecord()} target={target} />);
    expect(screen.getByRole('checkbox')).not.toBeChecked();
    await userEvent.click(screen.getByRole('button', { name: 'Triage with AI' }));
    expect(triage).toHaveBeenLastCalledWith('i1', expect.anything(), false);
  });

  it('unticks the box for another pick', async () => {
    render(<IncidentTriageSection incident={incidentRecord()} target={target} />);
    await userEvent.click(screen.getByRole('checkbox', { name: 'Always triage new incidents with this model' }));
    await pickGPT();

    expect(screen.getByRole('checkbox')).not.toBeChecked();
    await userEvent.click(screen.getByRole('button', { name: 'Triage with AI' }));
    expect(triage).toHaveBeenLastCalledWith('i1', expect.anything(), false);
  });

  it('says new incidents are triaged with the model picked when the setting names it, linking to the tab', async () => {
    state.setting = { providerID: 'anthropic', modelID: 'claude', effort: 'low' };
    render(<IncidentTriageSection incident={incidentRecord()} target={target} />);
    expect(screen.queryByRole('checkbox')).not.toBeInTheDocument();
    expect(screen.getByText(/New incidents are triaged with this model/)).toBeInTheDocument();

    await userEvent.click(screen.getByRole('button', { name: 'Monitoring settings' }));
    expect(openDialog).toHaveBeenCalledWith('settings', 'Monitoring');
    await userEvent.click(screen.getByRole('button', { name: 'Triage with AI' }));
    expect(triage).toHaveBeenCalledWith('i1', expect.anything(), false);
  });

  it('offers the box for another model than the setting’s, and none until the setting is read', () => {
    state.setting = { providerID: 'anthropic', modelID: 'claude', effort: 'high' };
    const view = render(<IncidentTriageSection incident={incidentRecord()} target={target} />);
    expect(screen.getByRole('checkbox')).toBeInTheDocument();

    state.setting = { providerID: 'anthropic', modelID: 'claude', effort: null };
    view.rerender(<IncidentTriageSection incident={incidentRecord()} target={target} />);
    expect(screen.getByRole('checkbox')).toBeInTheDocument();

    state.setting = undefined;
    view.rerender(<IncidentTriageSection incident={incidentRecord()} target={target} />);
    expect(screen.queryByRole('checkbox')).not.toBeInTheDocument();
  });

  it('keeps a triage that ended once its target moves, offering it no more', () => {
    const failed = withTriage({ state: 'Failed', error: 'ServerChanged' });
    render(<IncidentTriageSection incident={failed} target={{ ...target, currentUID: 'uid-2' }} />);
    expect(action()).not.toBeInTheDocument();
    expect(screen.getByText(/another server than the one this incident opened on/)).toBeInTheDocument();
  });

  it('is offered only for a target that can triage and still reaches the incident’s server', () => {
    const view = render(<IncidentTriageSection incident={incidentRecord()} target={target} />);
    expect(action()).toBeInTheDocument();

    view.rerender(<IncidentTriageSection incident={incidentRecord()} target={{ ...target, currentUID: 'uid-2' }} />);
    expect(action()).not.toBeInTheDocument();

    view.rerender(<IncidentTriageSection incident={incidentRecord()} target={{ ...target, canTriage: false }} />);
    expect(action()).not.toBeInTheDocument();
  });

  it('is disabled, saying why, with no sandbox, monitoring off or no provider signed in', () => {
    state.sandbox = false;
    const view = render(<IncidentTriageSection incident={incidentRecord()} target={target} />);
    expect(action()).toBeDisabled();
    expect(screen.getByText(/needs a sandbox/)).toBeInTheDocument();

    state.sandbox = true;
    view.rerender(<IncidentTriageSection incident={incidentRecord()} target={{ ...target, enabled: false }} />);
    expect(action()).toBeDisabled();
    expect(screen.getByText(/Monitoring of this target is off/)).toBeInTheDocument();

    state.models = [];
    view.rerender(<IncidentTriageSection incident={incidentRecord()} target={target} />);
    expect(action()).toBeDisabled();
    expect(screen.getByText('No model provider is signed in.')).toBeInTheDocument();
  });

  it('is disabled while the sandbox is unanswered', () => {
    state.sandbox = undefined;
    render(<IncidentTriageSection incident={incidentRecord()} target={target} />);
    expect(action()).toBeDisabled();
  });

  it('is disabled once the picked model’s provider signs out', async () => {
    const view = render(<IncidentTriageSection incident={incidentRecord()} target={target} />);
    await pickGPT();

    state.models = [model('anthropic', 'claude')];
    view.rerender(<IncidentTriageSection incident={incidentRecord()} target={target} />);

    expect(action()).toBeDisabled();
    expect(screen.getByText("The model's provider is signed out.")).toBeInTheDocument();
  });

  it('draws a queued triage under way, and one being sent', () => {
    const view = render(<IncidentTriageSection incident={withTriage({ state: 'Queued' })} target={target} />);
    expect(screen.getByRole('button', { name: 'Triage under way…' })).toBeDisabled();

    state.sending = new Set(['i1']);
    view.rerender(<IncidentTriageSection incident={incidentRecord()} target={target} />);
    expect(screen.getByRole('button', { name: 'Triage under way…' })).toBeDisabled();
  });

  it('draws a done triage’s verdict, model and report as plain text', () => {
    const report = 'ATTENTION\n<b>bold</b> [a link](https://example.com) **strong**\u001b[31m red';
    render(
      <IncidentTriageSection
        incident={withTriage({
          state: 'Done',
          verdict: 'Attention',
          report,
          providerID: 'anthropic',
          modelID: 'claude',
          effort: 'high',
        })}
        target={target}
      />,
    );
    expect(screen.getByText('Verdict: needs attention')).toBeInTheDocument();
    expect(
      screen.getByText((_, el) => el?.textContent === 'Ran on claude, effort high' && el.tagName === 'SPAN'),
    ).toBeInTheDocument();
    const drawn = screen.getByLabelText('Report');
    expect(drawn).toHaveTextContent('<b>bold</b> [a link](https://example.com) **strong**');
    expect(drawn.querySelector('b, a, strong')).toBeNull();
    expect(within(drawn).getByTitle('An invisible character')).toBeInTheDocument();
    expect(drawn.textContent).not.toContain('\u001b');
    expect(screen.getByRole('button', { name: 'Triage with AI' })).toBeEnabled();
  });

  it('draws a dismissed verdict', () => {
    render(
      <IncidentTriageSection
        incident={withTriage({ state: 'Done', verdict: 'Dismiss', report: 'DISMISS' })}
        target={target}
      />,
    );
    expect(screen.getByText('Verdict: nothing to do')).toBeInTheDocument();
  });

  it('says why a triage failed, and offers it again', () => {
    render(<IncidentTriageSection incident={withTriage({ state: 'Failed', error: 'RunFailed' })} target={target} />);
    expect(screen.getByText('The model run failed.')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Triage with AI' })).toBeEnabled();
  });

  it('shows a refused request as visible text', () => {
    state.errors = new Map([['i1', 'Validation \u202eerror']]);
    render(<IncidentTriageSection incident={incidentRecord()} target={target} />);
    const drawn = screen.getByText((_, el) => el?.tagName === 'P' && el.textContent.startsWith('Validation'));
    expect(within(drawn).getByTitle('An invisible character')).toBeInTheDocument();
    expect(drawn.textContent).not.toContain('\u202e');
  });
});
