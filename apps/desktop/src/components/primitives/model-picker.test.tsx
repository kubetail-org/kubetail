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

import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { describe, expect, it, vi } from 'vitest';

import type { Model, ModelPick } from '@/lib/models';
import { modelOf } from '@/lib/models';
import { spell } from '@/lib/visible-text';

import { ModelPicker } from './model-picker';

const fake: Model = {
  provider: { id: 'fake', label: 'Fake' },
  id: 'fake',
  label: 'Fake model',
  efforts: ['low', 'high'],
  defaultEffort: 'high',
};
const plain: Model = {
  provider: { id: 'fake', label: 'Fake' },
  id: 'plain',
  label: 'Plain model',
  efforts: [],
  defaultEffort: '',
};
const opus: Model = {
  provider: { id: 'anthropic', label: 'Anthropic' },
  id: 'claude-opus-5',
  label: 'Claude Opus 5',
  efforts: ['low', 'medium', 'high'],
  defaultEffort: 'medium',
};

const gpt: Model = {
  provider: { id: 'openai', label: 'OpenAI' },
  id: 'gpt-6',
  label: 'GPT-6',
  efforts: [],
  defaultEffort: '',
};
const llama: Model = {
  provider: { id: 'ollama', label: 'Ollama' },
  id: 'llama',
  label: 'llama',
  efforts: [],
  defaultEffort: '',
};

// The picker holds no pick of its own, so the harness keeps it as the outbox would.
type HarnessProps = { models: Model[]; checksRuns?: boolean; live?: boolean; initial?: ModelPick };

function Harness({ models, checksRuns, live, initial }: HarnessProps) {
  const [pick, setPick] = useState<ModelPick>(initial ?? { model: { providerID: 'fake', id: 'fake' }, effort: 'high' });
  return (
    <ModelPicker
      models={models}
      checksRuns={checksRuns}
      live={live}
      pick={pick}
      picked={modelOf(models, pick.model)}
      onPick={setPick}
    />
  );
}

type User = ReturnType<typeof userEvent.setup>;

const trigger = () => screen.getByRole('button', { name: /^Model:/ });

// The popup portals in asynchronously, so wait for it rather than reading it.
async function open(user: User) {
  await user.click(trigger());
  return screen.findByRole('menu');
}

// The popup unmounts once its exit settles.
async function waitClosed() {
  await waitFor(() => expect(screen.queryByRole('menu')).toBeNull());
}

// A one-provider catalog's Provider row: a label, not a menu item.
const providerLabel = () => screen.getByText('Provider:').parentElement;

const group = (name: string) => screen.getByRole('group', { name });

const option = (name: string, label: string) => within(group(name)).getByRole('menuitemradio', { name: label });

const modelNames = () =>
  within(group('Model'))
    .getAllByRole('menuitemradio')
    .map((r) => r.textContent);

// jsdom lays nothing out, so a pointer leaving a row for its submenu closes the submenu:
// click a submenu's item without moving the pointer there.
const clickInSubmenu = (item: HTMLElement) => userEvent.setup({ skipHover: true }).click(item);

// Opens a row's submenu, waiting for its group to portal in.
async function openSub(user: User, name: 'Provider' | 'Effort') {
  await user.click(screen.getByRole('menuitem', { name: new RegExp(`^${name}:`) }));
  await screen.findByRole('group', { name });
}

// Shows another provider's models in the open menu.
async function browse(user: User, provider: string) {
  await openSub(user, 'Provider');
  await clickInSubmenu(option('Provider', provider));
}

describe('ModelPicker', () => {
  it('names the model and the effort on one button', () => {
    render(<Harness models={[fake, plain]} />);
    expect(trigger()).toHaveAccessibleName('Model: Fake model, effort: high');
    expect(trigger()).toHaveTextContent('Fake modelhigh');
  });

  it("drops Anthropic's Claude prefix on the button and the rows", async () => {
    const user = userEvent.setup();
    render(
      <Harness models={[fake, opus]} initial={{ model: { providerID: 'anthropic', id: opus.id }, effort: 'low' }} />,
    );
    expect(trigger()).toHaveAccessibleName('Model: Opus 5, effort: low');

    await open(user);
    expect(modelNames()).toEqual(['Opus 5']);
  });

  it("lists the browsed provider's models alone", async () => {
    const user = userEvent.setup();
    render(<Harness models={[fake, plain, opus]} />);
    await open(user);
    expect(screen.getByRole('menuitem', { name: 'Provider: Fake' })).toBeInTheDocument();
    expect(modelNames()).toEqual(['Fake model', 'Plain model']);
    expect(option('Model', 'Fake model')).toHaveAttribute('aria-checked', 'true');
  });

  // Browsing another provider picks nothing, so the menu stays open on its models.
  it('swaps the models for the provider picked, keeping the pick and the menu', async () => {
    const user = userEvent.setup();
    render(<Harness models={[fake, plain, opus]} />);
    const menu = await open(user);
    await openSub(user, 'Provider');
    expect(option('Provider', 'Fake')).toHaveAttribute('aria-checked', 'true');

    await clickInSubmenu(option('Provider', 'Anthropic'));
    expect(screen.getByRole('menuitem', { name: 'Provider: Anthropic' })).toBeInTheDocument();
    expect(modelNames()).toEqual(['Opus 5']);
    expect(within(group('Model')).queryByRole('menuitemradio', { checked: true })).toBeNull();
    expect(trigger()).toHaveAccessibleName('Model: Fake model, effort: high');
    expect(menu).toBeInTheDocument();
  });

  it("browses the pick's provider again on reopen", async () => {
    const user = userEvent.setup();
    render(<Harness models={[fake, plain, opus]} />);
    await open(user);
    await browse(user, 'Anthropic');
    expect(modelNames()).toEqual(['Opus 5']);

    // The Provider submenu keeps focus after a pick: one Escape for it, one for the menu.
    await user.keyboard('{Escape}{Escape}');
    await waitClosed();
    await open(user);
    expect(screen.getByRole('menuitem', { name: 'Provider: Fake' })).toBeInTheDocument();
    expect(modelNames()).toEqual(['Fake model', 'Plain model']);
  });

  // ChatGPT disconnecting drops its models from the catalog while the menu is open.
  it("falls back to the pick's provider when the browsed one leaves the catalog", async () => {
    const user = userEvent.setup();
    const { rerender } = render(<Harness models={[fake, plain, opus]} />);
    await open(user);
    await browse(user, 'Anthropic');

    // OpenAI comes first, so only the pick's provider leads back to Fake.
    rerender(<Harness models={[gpt, fake, plain]} />);
    expect(screen.getByRole('menuitem', { name: 'Provider: Fake' })).toHaveTextContent('Fake');
    expect(modelNames()).toEqual(['Fake model', 'Plain model']);
    expect(trigger()).toHaveAccessibleName('Model: Fake model, effort: high');
  });

  it("falls back to the first provider when neither the browsed nor the pick's is left", async () => {
    const user = userEvent.setup();
    const { rerender } = render(<Harness models={[fake, plain, opus]} />);
    await open(user);
    await browse(user, 'Anthropic');

    rerender(<Harness models={[gpt]} />);
    expect(within(providerLabel()!).getByText('OpenAI')).toBeInTheDocument();
    expect(modelNames()).toEqual(['GPT-6']);
  });

  // Each row opens with its provider's mark, an initial that typeahead must skip.
  it('matches typeahead on the provider names alone', async () => {
    const user = userEvent.setup();
    render(<Harness models={[fake, llama, gpt]} />);
    await open(user);
    await user.keyboard('{ArrowDown}{ArrowRight}');
    await screen.findByRole('group', { name: 'Provider' });

    await user.keyboard('op');
    expect(option('Provider', 'OpenAI')).toHaveFocus();
  });

  // Typeahead searches from the row after the focused one, so from the last model
  // op reaches the Provider row first; read as OOpenAI, it would stay on Open 5.
  it("matches typeahead on the Provider row's name", async () => {
    const user = userEvent.setup();
    const open5: Model = { ...gpt, id: 'open-5', label: 'Open 5' };
    render(
      <Harness models={[gpt, open5, llama]} initial={{ model: { providerID: 'openai', id: gpt.id }, effort: '' }} />,
    );
    await open(user);
    await user.keyboard('{ArrowDown}{ArrowDown}{ArrowDown}');
    expect(option('Model', 'Open 5')).toHaveFocus();

    await user.keyboard('op');
    expect(screen.getByRole('menuitem', { name: 'Provider: OpenAI' })).toHaveFocus();
  });

  // A catalog update can rename a model under the same id, keeping its row mounted.
  it('matches typeahead on a renamed model', async () => {
    const user = userEvent.setup();
    const { rerender } = render(<Harness models={[fake, plain]} />);
    await open(user);

    await user.keyboard('{ArrowDown}');
    rerender(<Harness models={[fake, { ...plain, label: 'Zeta model' }]} />);
    await user.keyboard('z');
    expect(option('Model', 'Zeta model')).toHaveFocus();
  });

  // The levels are the provider's own words, so the old pick may not exist on the
  // new model.
  it("resets the effort to the new model's default and closes", async () => {
    const user = userEvent.setup();
    render(<Harness models={[fake, plain, opus]} />);
    await open(user);
    await browse(user, 'Anthropic');

    await user.click(option('Model', 'Opus 5'));
    expect(trigger()).toHaveAccessibleName('Model: Opus 5, effort: medium');
    await waitClosed();
  });

  it('keeps the effort when the picked model is picked again', async () => {
    const user = userEvent.setup();
    render(<Harness models={[fake, plain]} initial={{ model: { providerID: 'fake', id: 'fake' }, effort: 'low' }} />);
    await open(user);

    await user.click(option('Model', 'Fake model'));
    expect(trigger()).toHaveAccessibleName('Model: Fake model, effort: low');
    await waitClosed();
  });

  it('shows the effort on its row and sets it from its submenu', async () => {
    const user = userEvent.setup();
    render(<Harness models={[fake, plain]} />);
    await open(user);
    const row = screen.getByRole('menuitem', { name: 'Effort: high' });
    expect(row).toHaveTextContent('Efforthigh');

    await openSub(user, 'Effort');
    expect(option('Effort', 'high')).toHaveAttribute('aria-checked', 'true');
    await clickInSubmenu(option('Effort', 'low'));
    expect(trigger()).toHaveAccessibleName('Model: Fake model, effort: low');
    await waitClosed();
  });

  // One provider's row is a label, so the keyboard starts on the first model and
  // ends on Effort, whose submenu ArrowRight opens.
  it('moves through the rows and opens a submenu from the keyboard', async () => {
    const user = userEvent.setup();
    render(<Harness models={[fake, plain]} />);
    await open(user);

    await user.keyboard('{ArrowDown}');
    expect(option('Model', 'Fake model')).toHaveFocus();
    await user.keyboard('{ArrowDown}{ArrowDown}');
    expect(screen.getByRole('menuitem', { name: 'Effort: high' })).toHaveFocus();
    await user.keyboard('{ArrowRight}');
    expect(await screen.findByRole('group', { name: 'Effort' })).toBeInTheDocument();
  });

  it('draws no Effort row for a model with no such knob', async () => {
    const user = userEvent.setup();
    render(<Harness models={[fake, plain]} initial={{ model: { providerID: 'fake', id: 'plain' }, effort: '' }} />);
    expect(trigger()).toHaveAccessibleName('Model: Plain model');
    await open(user);
    expect(screen.queryByRole('menuitem', { name: /^Effort/ })).toBeNull();
  });

  // A pick whose provider lists nothing (ChatGPT, disconnected) stays as it is.
  it('checks nothing for an unavailable pick', async () => {
    const user = userEvent.setup();
    render(<Harness models={[fake, plain]} initial={{ model: { providerID: 'gone', id: 'gone' }, effort: 'high' }} />);
    expect(trigger()).toHaveAccessibleName('Model: gone, unavailable');
    await open(user);
    expect(within(providerLabel()!).getByText('Fake')).toBeInTheDocument();
    expect(within(group('Model')).queryByRole('menuitemradio', { checked: true })).toBeNull();
    expect(screen.queryByRole('menuitem', { name: /^Effort/ })).toBeNull();
  });

  // The chat's composer holds Send on a pick the catalog no longer runs, so it asks
  // the picker to mark one, and to take it back when the same model is picked again.
  describe('checking that the catalog runs the pick', () => {
    it.each([
      { what: 'an effort the model dropped', model: fake, effort: 'medium', after: 'Model: Fake model, effort: high' },
      { what: 'an effort a model with no levels names', model: plain, effort: 'low', after: 'Model: Plain model' },
    ])('marks $what unavailable, and takes it back by the model', async ({ model, effort, after }) => {
      const user = userEvent.setup();
      render(<Harness models={[model]} checksRuns initial={{ model: { providerID: 'fake', id: model.id }, effort }} />);
      expect(trigger()).toHaveAccessibleName(`Model: ${model.label}, effort: ${effort}, unavailable`);
      expect(trigger()).toHaveTextContent(`${model.label}${effort}unavailable`);

      await open(user);
      await user.click(option('Model', model.label));
      expect(trigger()).toHaveAccessibleName(after);
      await waitClosed();
    });

    it('picks the selected model again with its effort while the model runs it', async () => {
      const user = userEvent.setup();
      const onPick = vi.fn();
      const pick = { model: { providerID: 'fake', id: 'fake' }, effort: 'low' };
      render(<ModelPicker models={[fake]} checksRuns pick={pick} picked={fake} onPick={onPick} />);
      await open(user);
      await user.click(option('Model', 'Fake model'));
      expect(onPick).toHaveBeenCalledWith(pick);
    });

    // A catalog held through a reconnect may lack what has since come back.
    it.each([
      {
        what: 'model',
        initial: { model: { providerID: 'fake', id: 'gone' }, effort: 'high' },
        name: 'Model: gone',
        text: 'gone',
      },
      {
        what: 'effort',
        initial: { model: { providerID: 'fake', id: 'fake' }, effort: 'medium' },
        name: 'Model: Fake model, effort: medium',
        text: 'Fake modelmedium',
      },
    ])('marks no missing $what unavailable against a held catalog', ({ initial, name, text }) => {
      render(<Harness models={[fake]} checksRuns live={false} initial={initial} />);
      expect(trigger()).toHaveAccessibleName(name);
      expect(trigger()).toHaveTextContent(text);
      expect(trigger()).not.toHaveTextContent('unavailable');
    });

    it('takes back a dropped effort by another effort', async () => {
      const user = userEvent.setup();
      render(
        <Harness
          models={[fake]}
          checksRuns
          initial={{ model: { providerID: 'fake', id: 'fake' }, effort: 'medium' }}
        />,
      );
      await open(user);
      await openSub(user, 'Effort');
      expect(within(group('Effort')).queryByRole('menuitemradio', { checked: true })).toBeNull();

      await clickInSubmenu(option('Effort', 'low'));
      expect(trigger()).toHaveAccessibleName('Model: Fake model, effort: low');
    });
  });

  // Without the check, the incident triage's picker marks only a missing model, and a
  // click on the selected model changes nothing.
  it('marks a dropped effort nothing, and keeps it when the model is picked again, by default', async () => {
    const user = userEvent.setup();
    render(
      <Harness
        models={[fake]}
        live={false}
        initial={{ model: { providerID: 'fake', id: 'fake' }, effort: 'medium' }}
      />,
    );
    expect(trigger()).toHaveAccessibleName('Model: Fake model, effort: medium');
    expect(trigger()).not.toHaveTextContent('unavailable');

    await open(user);
    await user.click(option('Model', 'Fake model'));
    expect(trigger()).toHaveAccessibleName('Model: Fake model, effort: medium');
    await waitClosed();
  });

  it('marks a missing model unavailable from a held catalog by default', () => {
    render(
      <Harness models={[fake]} live={false} initial={{ model: { providerID: 'gone', id: 'gone' }, effort: 'high' }} />,
    );
    expect(trigger()).toHaveAccessibleName('Model: gone, unavailable');
    expect(trigger()).toHaveTextContent('goneunavailable');
  });

  // An aria-label replaces the drawn text, so it must spell what VisibleText spells.
  it('spells an invisible character in the names as on screen', async () => {
    const user = userEvent.setup();
    const hidden: Model = {
      provider: { id: 'ollama', label: 'Oll\u200bama' },
      id: 'llama',
      label: 'lla\u200bma',
      efforts: [],
      defaultEffort: '',
    };
    render(<Harness models={[hidden, fake]} initial={{ model: { providerID: 'ollama', id: 'llama' }, effort: '' }} />);
    expect(trigger()).toHaveAccessibleName(`Model: lla${spell('\u200b')}ma`);

    await open(user);
    expect(screen.getByRole('menuitem', { name: `Provider: Oll${spell('\u200b')}ama` })).toBeInTheDocument();
  });

  it('spells an invisible character in an unavailable pick', () => {
    render(<Harness models={[fake]} initial={{ model: { providerID: 'gone', id: 'go\u200bne' }, effort: '' }} />);
    expect(trigger()).toHaveAccessibleName(`Model: go${spell('\u200b')}ne, unavailable`);
    expect(trigger()).toHaveTextContent(`go${spell('\u200b')}ne`);
  });

  // jsdom matches no :focus-visible, so this pins the class: a checked row is
  // already muted, and keyboard focus needs a cue of its own.
  it('rings a row under keyboard focus', async () => {
    const user = userEvent.setup();
    render(<Harness models={[fake, plain]} />);
    await open(user);
    expect(option('Model', 'Fake model')).toHaveClass('focus-visible:ring-2', 'focus-visible:ring-inset');
  });

  it('opens no Provider submenu for a catalog of one provider', async () => {
    const user = userEvent.setup();
    render(<Harness models={[fake, plain]} />);
    await open(user);
    expect(within(providerLabel()!).getByText('Fake')).toBeInTheDocument();
    expect(screen.queryByRole('menuitem', { name: /^Provider/ })).toBeNull();

    await user.click(providerLabel()!);
    expect(screen.queryByRole('group', { name: 'Provider' })).toBeNull();
    expect(screen.getByRole('menu')).toBeInTheDocument();
  });

  it('holds Manage providers in its footer', async () => {
    const user = userEvent.setup();
    render(<Harness models={[fake, plain]} />);
    const menu = await open(user);
    expect(within(menu).getByRole('button', { name: 'Manage providers' })).toBeInTheDocument();
  });

  // jsdom has no layout, so this pins the shape: the popup is capped at the room on
  // its side, and the model list is what scrolls.
  it('caps its height and scrolls the model list', async () => {
    const user = userEvent.setup();
    render(<Harness models={[fake, plain]} />);
    const menu = await open(user);
    expect(menu).toHaveClass('max-h-(--available-height)', 'overflow-hidden');
    expect(group('Model')).toHaveClass('min-h-0', 'overflow-y-auto');
    // The rows and separators outside the list keep their height.
    expect(providerLabel()).toHaveClass('h-8', 'shrink-0');
    expect(screen.getByRole('menuitem', { name: /^Effort/ })).toHaveClass('h-8', 'shrink-0');
    for (const separator of within(menu).getAllByRole('separator')) expect(separator).toHaveClass('shrink-0');
  });
});
