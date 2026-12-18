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

// The composer's model and effort: one button naming both, opening a menu of the
// browsed provider's models, with Provider and Effort rows that open submenus.
import { Menu } from '@base-ui/react/menu';
import { Button } from '@kubetail/ui/elements/button';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuTrigger,
} from '@kubetail/ui/elements/dropdown-menu';
import { Check, ChevronRight } from 'lucide-react';
import { type ReactNode, useState } from 'react';

import { VisibleText } from '@/components/primitives/visible-text';
import { catalogRuns, type Model, type ModelPick, providersOf, shortLabel } from '@/lib/models';
import { visibleTitle } from '@/lib/visible-text';

// The rows are Base UI's own items: the library's paint every descendant in its
// accent colour on focus, which would recolour the provider marks. A checked row
// is already muted, so keyboard focus takes a ring to show where Enter acts. A
// row keeps its height when a long catalog fills the popup: the list scrolls.
const ROW =
  'flex h-8 shrink-0 items-center gap-2 rounded-md px-2 text-sm leading-5 text-foreground outline-none select-none ' +
  'data-checked:bg-muted data-checked:font-medium data-highlighted:bg-muted data-popup-open:bg-muted ' +
  'focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset';

// The popup's surface, which its submenus share.
const SURFACE = 'rounded-xl border bg-background shadow-lg ring-0 dark:bg-card';

// A row's submenu, its first item level with the row.
function RowSubmenu({ children }: { children: ReactNode }) {
  return (
    <DropdownMenuSubContent side="right" sideOffset={-4} alignOffset={-4} className={`${SURFACE} min-w-32`}>
      {children}
    </DropdownMenuSubContent>
  );
}

// The library's separator bleeds into its popup's padding; this one stays inside.
const RowSeparator = () => <DropdownMenuSeparator className="mx-0 shrink-0" />;

// A row's check, on the right; an unchecked row keeps no room for it.
function RowCheck() {
  return (
    <Menu.RadioItemIndicator className="ml-auto flex shrink-0">
      <Check className="size-4 text-foreground" aria-hidden />
    </Menu.RadioItemIndicator>
  );
}

const RowChevron = () => <ChevronRight className="size-3.5 shrink-0 text-foreground" aria-hidden />;

// The provider's mark: its initial, on its brand colour where there is one.
const PROVIDER_MARKS: Record<string, string> = {
  anthropic: 'bg-[#d97757] text-neutral-900',
  gemini: 'bg-[#4c8bf5] text-white',
  openai: 'bg-foreground text-background',
};

function ProviderMark({ id, label }: { id: string; label: string }) {
  return (
    <span
      aria-hidden
      className={`flex size-4 shrink-0 items-center justify-center rounded-sm text-xs leading-none font-semibold ${PROVIDER_MARKS[id] ?? 'bg-muted text-muted-foreground'}`}
    >
      {label.charAt(0)}
    </span>
  );
}

// A model's value in the radio group: the id alone is not one, two providers being
// free to name a model the same.
const keyOf = (providerID: string, id: string) => `${providerID}/${id}`;

type ModelPickerProps = {
  /** The catalog. */
  models: Model[];
  /**
   * Whether a pick the catalog does not run is drawn unavailable, and the selected
   * model can be picked again to replace it with the model's default. Off, only a
   * pick whose model the catalog lacks is unavailable.
   */
  checksRuns?: boolean;
  /** Whether `models` is the current catalog. Under `checksRuns`, a held one marks nothing unavailable. */
  live?: boolean;
  pick: ModelPick;
  /** The catalog's entry for `pick`, or null while its provider lists nothing. */
  picked: Model | null;
  onPick: (next: ModelPick) => void;
};

export function ModelPicker({ models, checksRuns = false, live = true, pick, picked, onPick }: ModelPickerProps) {
  // The provider browsed, apart from the pick: browsing another provider changes
  // nothing until a model is picked there.
  const providers = providersOf(models);
  const pickedProviderID = picked?.provider.id ?? providers[0]?.id;
  const [browsedID, setBrowsedID] = useState(pickedProviderID);
  // The catalog can drop the browsed provider while the menu is open (ChatGPT
  // disconnecting): browse pickedProviderID, the pick's or else the first, until
  // reopened.
  const browsed = providers.find((p) => p.id === browsedID) ?? providers.find((p) => p.id === pickedProviderID);
  const hasEffort = picked !== null && picked.efforts.length > 0;
  // Under `checksRuns`, a pick the live catalog no longer runs is unavailable: the
  // model gone, or its effort, or the model now listing no levels under a pick that
  // names one.
  const unavailable = checksRuns ? live && !catalogRuns(models, pick) : picked === null;
  const label = picked ? shortLabel(picked) : '';
  // Under `checksRuns`, a pick shows the effort it names, though the model lists none.
  const showEffort = checksRuns ? picked !== null && pick.effort !== '' : hasEffort;
  // An aria-label replaces the drawn text, so it spells what VisibleText spells.
  let name = `Model: ${visibleTitle(picked ? label : pick.model.id)}`;
  if (showEffort) name += `, effort: ${pick.effort}`;
  if (unavailable) name += ', unavailable';

  // Another model may not have the level this one is at, so the pick moves to the
  // new model's default rather than to a name it happens to share. The group calls
  // this for the picked model too. Under `checksRuns` that is a pick like any other,
  // keeping the effort while the model runs it: an explicit choice of what was only
  // shown, and how a pick the catalog no longer runs is taken back.
  const pickedKey = keyOf(pick.model.providerID, pick.model.id);
  const selectModel = (key: string) => {
    const again = key === pickedKey;
    if (again && !checksRuns) return;
    const next = models.find((m) => keyOf(m.provider.id, m.id) === key);
    /* v8 ignore next -- the group offers only the catalog's keys */
    if (!next) return;
    onPick(
      again && catalogRuns(models, pick)
        ? pick
        : { model: { providerID: next.provider.id, id: next.id }, effort: next.defaultEffort },
    );
  };

  const providerRow = browsed && (
    <>
      <ProviderMark id={browsed.id} label={browsed.label} />
      <span className="min-w-0 flex-1 truncate">
        <VisibleText text={browsed.label} />
      </span>
    </>
  );

  return (
    <DropdownMenu onOpenChange={(open) => open && setBrowsedID(pickedProviderID)}>
      <DropdownMenuTrigger
        render={
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="min-w-0 shrink gap-1.5 px-1.5 text-sm font-normal text-muted-foreground"
          />
        }
        aria-label={name}
      >
        {picked ? (
          <>
            <ProviderMark id={picked.provider.id} label={picked.provider.label} />
            <span className="truncate">
              <VisibleText text={label} />
            </span>
            {showEffort && <span className="shrink-0 capitalize">{pick.effort}</span>}
          </>
        ) : (
          <span className="truncate">
            <VisibleText text={pick.model.id} />
          </span>
        )}
        {unavailable && <span className="shrink-0">unavailable</span>}
      </DropdownMenuTrigger>
      <DropdownMenuContent
        align="end"
        sideOffset={6}
        className={`${SURFACE} flex w-50 max-w-[calc(100vw-2rem)] flex-col overflow-hidden p-0`}
      >
        {/* A catalog can outgrow the window: the model list alone shrinks and scrolls,
            so the Provider and Effort rows and the footer stay in reach. */}
        <div className="flex min-h-0 flex-col p-1">
          {/* One provider has nothing to switch to, so its row is a label, not an item. */}
          {browsed && providers.length > 1 ? (
            <DropdownMenuSub>
              <Menu.SubmenuTrigger
                className={ROW}
                aria-label={`Provider: ${visibleTitle(browsed.label)}`}
                label={visibleTitle(browsed.label)}
              >
                {providerRow}
                <RowChevron />
              </Menu.SubmenuTrigger>
              <RowSubmenu>
                <DropdownMenuRadioGroup aria-label="Provider" value={browsed.id} onValueChange={setBrowsedID}>
                  {providers.map((p) => (
                    // Typeahead would read the mark's initial ahead of the name.
                    <Menu.RadioItem
                      key={p.id}
                      value={p.id}
                      label={visibleTitle(p.label)}
                      closeOnClick={false}
                      className={ROW}
                    >
                      <ProviderMark id={p.id} label={p.label} />
                      <span className="min-w-0 truncate">
                        <VisibleText text={p.label} />
                      </span>
                      <RowCheck />
                    </Menu.RadioItem>
                  ))}
                </DropdownMenuRadioGroup>
              </RowSubmenu>
            </DropdownMenuSub>
          ) : (
            <div className={ROW}>
              <span className="sr-only">Provider:</span>
              {providerRow}
            </div>
          )}
          <RowSeparator />
          <DropdownMenuRadioGroup
            aria-label="Model"
            className="min-h-0 overflow-y-auto"
            value={pickedKey}
            onValueChange={(key: string) => selectModel(key)}
          >
            {models
              .filter((m) => m.provider.id === browsed?.id)
              .map((m) => (
                // The label keeps typeahead on a renamed model's new name: Base UI reads
                // an item's text once, and a rename keeps the row mounted.
                <Menu.RadioItem
                  key={m.id}
                  value={keyOf(m.provider.id, m.id)}
                  label={visibleTitle(shortLabel(m))}
                  closeOnClick
                  className={ROW}
                >
                  <span className="min-w-0 truncate">
                    <VisibleText text={shortLabel(m)} />
                  </span>
                  <RowCheck />
                </Menu.RadioItem>
              ))}
          </DropdownMenuRadioGroup>
          {/* A model with no such knob has nothing to show here. */}
          {hasEffort && (
            <>
              <RowSeparator />
              <DropdownMenuSub>
                <Menu.SubmenuTrigger className={ROW} aria-label={`Effort: ${pick.effort}`}>
                  <span className="flex-1">Effort</span>
                  <span className="text-[13px] text-muted-foreground capitalize">{pick.effort}</span>
                  <RowChevron />
                </Menu.SubmenuTrigger>
                <RowSubmenu>
                  <DropdownMenuRadioGroup
                    aria-label="Effort"
                    value={pick.effort}
                    onValueChange={(effort: string) => onPick({ model: pick.model, effort })}
                  >
                    {picked.efforts.map((e) => (
                      <Menu.RadioItem key={e} value={e} closeOnClick className={ROW}>
                        <span className="capitalize">{e}</span>
                        <RowCheck />
                      </Menu.RadioItem>
                    ))}
                  </DropdownMenuRadioGroup>
                </RowSubmenu>
              </DropdownMenuSub>
            </>
          )}
        </div>
        {/* Nothing manages providers yet, so the link leads nowhere. */}
        <footer className="flex items-center border-t bg-muted px-3 py-2">
          <Button type="button" variant="link" size="xs" className="h-auto px-0 text-xs font-medium text-foreground">
            Manage providers
          </Button>
        </footer>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
