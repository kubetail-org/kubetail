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

// The onboarding screen's provider grid: five providers and *All providers*. A
// tile is connected while the catalog serves one of its providers that can sign,
// so it follows a connection made anywhere, Settings or another window included.
// A provider's credential source covers its sign-in too: it stays `Restoring`
// until the connector's session is read. Each tile opens its provider's dialog;
// *All providers* opens the list of every provider.
import { cn } from '@kubetail/ui/lib/utils';
import { ChevronRight, CircleCheck } from 'lucide-react';
import { useRef, useState } from 'react';

import { ChatGPTPlanDialog } from '@/components/settings/chatgpt-plan-dialog';
import { useFirstConnectionConfirm } from '@/lib/chatgpt-plan-confirm';
import { CHATGPT_ID, GOOGLE_ID, OPENROUTER_ID, useConnectors } from '@/lib/connectors';
import { useLastSettled } from '@/lib/graphql/use-last-settled';
import { providersOf, useModels } from '@/lib/models';
import { CHECKING_KEYCHAIN, useOpenModelProviderKeys, useProviderCredentials } from '@/lib/provider-credentials';

import { AllProvidersDialog } from './all-providers-dialog';
import { ConnectDialog, GOOGLE_PROVIDER_IDS } from './connect-dialog';

type Tile = {
  name: string;
  detail: string;
  // The provider whose dialog the tile opens; none for *All providers*.
  opens?: string;
  // The provider ids whose models connect the tile: Google is the Vertex AI
  // connector or a Gemini key. None for *All providers*.
  served: string[];
  // Takes no key or sign-in, so the credentials cannot change what it says.
  keyless?: true;
};

const TILES: Tile[] = [
  { name: 'ChatGPT', detail: 'Sign in', opens: CHATGPT_ID, served: [CHATGPT_ID] },
  { name: 'Anthropic', detail: 'API key', opens: 'anthropic', served: ['anthropic'] },
  { name: 'Google', detail: 'Sign in or API key', opens: GOOGLE_ID, served: GOOGLE_PROVIDER_IDS },
  { name: 'OpenRouter', detail: 'Sign in or API key', opens: OPENROUTER_ID, served: [OPENROUTER_ID] },
  { name: 'Ollama', detail: 'Runs on your machine', opens: 'ollama', served: ['ollama'], keyless: true },
  { name: 'All providers', detail: 'OpenAI, Bedrock and 8 more', served: [] },
];

// Providers that take a sign-in alone: served, they are connected, whatever the
// credentials say.
const SIGN_IN_ONLY = new Set([CHATGPT_ID, GOOGLE_ID]);

type TileState = 'connected' | 'key-found' | 'checking' | 'not-connected';

export function ProviderTiles() {
  const catalog = useModels();
  const liveKeys = useProviderCredentials();
  const openKeys = useOpenModelProviderKeys();
  const liveConnectors = useConnectors();
  // A reconnect masks a watch until its next snapshot. The grid and an open dialog
  // draw what each watch last held, so neither empties nor drops a draft; a save
  // still waits on the live snapshot (`keys.snapshotComplete`).
  const models = useLastSettled(catalog.models, catalog.snapshotComplete);
  const modelsSettled = useLastSettled(catalog.snapshotComplete, catalog.snapshotComplete);
  const credentials = useLastSettled(liveKeys.credentials, liveKeys.snapshotComplete);
  const keysSettled = useLastSettled(liveKeys.snapshotComplete, liveKeys.snapshotComplete);
  const connectors = useLastSettled(liveConnectors.connectors, liveConnectors.snapshotComplete);
  const keys = { ...liveKeys, credentials };
  // Held here, not in the dialog, which closes itself as the sign-in connects.
  const confirm = useFirstConnectionConfirm(connectors.find((c) => c.chatgpt)?.chatgpt?.connection);
  // The provider whose dialog was last opened. It outlives `open`, so the dialog
  // keeps its content while it animates closed.
  const [providerID, setProviderID] = useState<string>();
  const [open, setOpen] = useState<'provider' | 'all' | null>(null);
  // Counts the dialogs' openings. A save or an Enable can answer after its dialog
  // was dismissed and another opened: its close must not end the newer one, nor
  // its draft.
  const [opening, setOpening] = useState(0);
  const openings = useRef(0);
  const show = (which: 'provider' | 'all') => {
    openings.current += 1;
    setOpening(openings.current);
    setOpen(which);
  };
  const openProvider = (id: string) => {
    setProviderID(id);
    show('provider');
  };
  const close = () => setOpen(null);
  const closeOpening = (n: number) => () => {
    if (openings.current === n) close();
  };
  const served = new Set(providersOf(models).map((p) => p.id));
  const sourceOf = new Map(credentials.map((c) => [c.id, c.source]));
  // Connected wins: a provider served needs nothing from the keychain.
  const checking = (ids: string[]) =>
    !ids.some((id) => served.has(id)) && ids.some((id) => sourceOf.get(id) === 'Restoring');
  // Undefined until every watch that can change what the tile says has its first
  // frame, or it would read as not connected.
  const stateOf = (tile: Tile): TileState | undefined => {
    if (tile.served.length === 0) return 'not-connected';
    if (!modelsSettled) return undefined;
    const servedIDs = tile.served.filter((id) => served.has(id));
    if (tile.keyless || servedIDs.some((id) => SIGN_IN_ONLY.has(id))) {
      return servedIDs.length > 0 ? 'connected' : 'not-connected';
    }
    if (!keysSettled) return undefined;
    // A provider still restoring may be served before it can sign a request:
    // OpenRouter's models are listed while its key or sign-in is still being read.
    const signing = servedIDs.filter((id) => sourceOf.get(id) !== 'Restoring');
    if (signing.length > 0) {
      // Connected by keys the user never entered here: say where they came from.
      return signing.every((id) => sourceOf.get(id) === 'EnvironmentKey') ? 'key-found' : 'connected';
    }
    if (tile.served.some((id) => sourceOf.get(id) === 'Restoring')) return 'checking';
    return 'not-connected';
  };
  return (
    <>
      <div data-testid="provider-tiles" className="grid h-40.5 w-full grid-cols-3 grid-rows-2 gap-2.5">
        {TILES.map((tile) => {
          const state = stateOf(tile);
          // A tile not drawn yet keeps its cell, so the grid and the column do not move.
          return state ? (
            <ProviderTile
              key={tile.name}
              tile={tile}
              state={state}
              onOpen={() => (tile.opens ? openProvider(tile.opens) : show('all'))}
            />
          ) : (
            <div key={tile.name} data-testid="provider-tile-pending" />
          );
        })}
      </div>
      {providerID && (
        <ConnectDialog
          providerID={providerID}
          open={open === 'provider'}
          onClose={closeOpening(opening)}
          connectors={connectors}
          keys={keys}
          connectorsSnapshotComplete={liveConnectors.snapshotComplete}
          served={served}
          onChatGPTSent={confirm.sent}
          onOpenKeys={openKeys}
        />
      )}
      <AllProvidersDialog
        open={open === 'all'}
        onClose={close}
        models={models}
        credentials={credentials}
        checking={checking}
        onOpenProvider={openProvider}
      />
      <ChatGPTPlanDialog open={confirm.open} onDismiss={confirm.dismiss} />
    </>
  );
}

function ProviderTile({ tile, state, onOpen }: { tile: Tile; state: TileState; onOpen: () => void }) {
  const connected = state === 'connected' || state === 'key-found';
  return (
    <button
      type="button"
      disabled={state === 'checking'}
      onClick={onOpen}
      className={cn(
        'flex flex-col gap-1 rounded-xl border border-input bg-popover py-3.5 pr-3.5 pl-4 text-left shadow-[0_1px_2px_rgb(0_0_0/0.04)] outline-none hover:bg-accent focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50 disabled:hover:bg-popover',
        connected && 'border-[1.5px] border-primary',
      )}
    >
      <span className="flex items-center justify-between gap-2 text-sm font-medium text-popover-foreground">
        {tile.name}
        {!tile.opens && <ChevronRight aria-hidden className="size-4 text-foreground" />}
      </span>
      <span className="flex items-center gap-1.5 text-xs text-muted-foreground">
        <Detail tile={tile} state={state} />
      </span>
    </button>
  );
}

function Detail({ tile, state }: { tile: Tile; state: TileState }) {
  switch (state) {
    case 'connected':
      return (
        <>
          <CircleCheck aria-hidden className="size-3.5 text-success" />
          Connected
        </>
      );
    case 'key-found':
      return (
        <>
          <CircleCheck aria-hidden className="size-3.5 text-success" />
          API key found
        </>
      );
    case 'checking':
      return CHECKING_KEYCHAIN;
    case 'not-connected':
      return tile.detail;
  }
}
