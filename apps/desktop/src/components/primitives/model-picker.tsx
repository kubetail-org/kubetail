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
import { useDialogHost } from '@/lib/dialog';
import { type Model, type ModelPick, catalogRuns, providersOf, shortLabel } from '@/lib/models';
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
  pick: ModelPick;
  /** The catalog's entry for `pick`, or null while its provider lists nothing. */
  picked: Model | null;
  onPick: (next: ModelPick) => void;
};

export function ModelPicker({ models, pick, picked, onPick }: ModelPickerProps) {
  // The provider browsed, apart from the pick: browsing another provider changes
  // nothing until a model is picked there.
  const dialogHost = useDialogHost();
  const providers = providersOf(models);
  const pickedProviderID = picked?.provider.id ?? providers[0]?.id;
  const [browsedID, setBrowsedID] = useState(pickedProviderID);
  // The catalog can drop the browsed provider while the menu is open (ChatGPT
  // disconnecting): browse pickedProviderID, the pick's or else the first, until
  // reopened.
  const browsed = providers.find((p) => p.id === browsedID) ?? providers.find((p) => p.id === pickedProviderID);
  const hasEffort = picked !== null && picked.efforts.length > 0;
  // The model dropped the pick's level, or every level: nothing else clears it,
  // and nothing resets it unasked.
  const staleEffort = picked !== null && !catalogRuns(models, pick);
  const label = picked ? shortLabel(picked) : '';
  // An aria-label replaces the drawn text, so it spells what VisibleText spells.
  let name = `Model: ${visibleTitle(pick.model.id)}, unavailable`;
  if (picked) {
    name = hasEffort ? `Model: ${visibleTitle(label)}, effort: ${pick.effort}` : `Model: ${visibleTitle(label)}`;
  }

  // Another model may not have the level this one is at, so the pick moves to the
  // new model's default rather than to a name it happens to share. The group calls
  // this for the picked model too, which keeps its effort.
  const pickedKey = keyOf(pick.model.providerID, pick.model.id);
  const selectModel = (key: string) => {
    if (key === pickedKey) return;
    const next = models.find((m) => keyOf(m.provider.id, m.id) === key);
    /* v8 ignore next -- the group offers only the catalog's keys */
    if (!next) return;
    onPick({ model: { providerID: next.provider.id, id: next.id }, effort: next.defaultEffort });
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
            {hasEffort && <span className="shrink-0 capitalize">{pick.effort}</span>}
          </>
        ) : (
          <>
            <span className="truncate">
              <VisibleText text={pick.model.id} />
            </span>
            <span className="shrink-0">unavailable</span>
          </>
        )}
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
          {staleEffort && (
            <>
              <RowSeparator />
              <Menu.Item
                closeOnClick
                className={ROW}
                onClick={() => onPick({ model: pick.model, effort: picked.defaultEffort })}
              >
                Reset effort
              </Menu.Item>
            </>
          )}
        </div>
        <footer className="flex items-center border-t bg-muted px-3 py-2">
          <Menu.Item
            closeOnClick
            onClick={() => dialogHost?.openDialog('settings', 'Providers')}
            render={
              <Button
                type="button"
                variant="link"
                size="xs"
                className="h-auto px-0 text-xs font-medium text-foreground focus-visible:ring-2 focus-visible:ring-ring"
              />
            }
          >
            Manage providers
          </Menu.Item>
        </footer>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
