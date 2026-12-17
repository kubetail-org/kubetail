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

// Every provider Settings' Providers tab lists, searchable by name, each opening
// its own connect dialog. A provider the app cannot connect to yet is drawn
// disabled, as *Coming soon*.
import { ChevronRight } from 'lucide-react';
import { useState } from 'react';

import { Dialog } from '@/components/primitives/dialog';
import { SearchBox } from '@/components/primitives/text-entry';
import { VisibleText } from '@/components/primitives/visible-text';
import { GOOGLE_ID } from '@/lib/connectors';
import type { Model } from '@/lib/models';
import { CHECKING_KEYCHAIN, type ModelProviderCredentialState } from '@/lib/provider-credentials';
import { isConnector, type Provider, providersFrom } from '@/lib/provider-list';

import { GOOGLE_PROVIDER_IDS, signInName } from './connect-dialog';

// Placeholders whose sources the generic wording would misname.
const DETAILS: Record<string, string> = {
  bedrock: 'AWS sign-in or access key',
  foundry: 'Azure sign-in or API key',
};

type Row = { id: string; name: string; detail: string; comingSoon: boolean; checking: boolean };

// How a provider connects, by the sources its form offers.
function detailOf({ id, sources }: Provider): string {
  if (DETAILS[id]) return DETAILS[id];
  if (sources.includes('host')) return 'Runs on your machine';
  const signIn = sources.some(isConnector);
  const key = sources.includes('api-key');
  if (signIn && key) return 'Sign in or API key';
  return signIn ? 'Sign in' : 'API key';
}

// The rows, by name. A connector's provider is named for the account it signs in
// to, as its dialog is. Google's row stands for both Vertex AI and the Gemini API,
// whose key its dialog takes; Local-Server reports Vertex AI only where it has an
// endpoint. A provider the state watch does not report has no way to connect yet;
// one the catalog alone serves offers nothing to set up, so it is left out.
function rowsFrom(
  models: Model[],
  credentials: ModelProviderCredentialState[],
  checking: (providerIDs: string[]) => boolean,
): Row[] {
  const providers = providersFrom(models, credentials);
  const rows = providers
    .filter((p) => !GOOGLE_PROVIDER_IDS.includes(p.id) && (p.credential !== undefined || p.sources.length > 0))
    .map((p) => ({
      id: p.id,
      name: signInName(p.id) ?? p.label,
      detail: detailOf(p),
      comingSoon: p.credential === undefined,
      checking: checking([p.id]),
    }));
  if (providers.some((p) => GOOGLE_PROVIDER_IDS.includes(p.id) && p.credential !== undefined)) {
    rows.push({
      id: GOOGLE_ID,
      name: 'Google',
      detail: 'Sign in or API key',
      comingSoon: false,
      checking: checking(GOOGLE_PROVIDER_IDS),
    });
  }
  return rows.toSorted((a, b) => a.name.localeCompare(b.name));
}

export function AllProvidersDialog({
  open,
  onClose,
  models,
  credentials,
  checking,
  onOpenProvider,
}: {
  open: boolean;
  onClose: () => void;
  models: Model[];
  credentials: ModelProviderCredentialState[];
  // Whether the providers' row waits on the keychain, as the tiles do.
  checking: (providerIDs: string[]) => boolean;
  onOpenProvider: (providerID: string) => void;
}) {
  return (
    <Dialog open={open} onOpenChange={(next) => !next && onClose()} title="All providers" className="sm:max-w-115">
      <ProviderSearch rows={rowsFrom(models, credentials, checking)} onOpenProvider={onOpenProvider} />
    </Dialog>
  );
}

// The search lives inside the dialog's body, so each opening starts empty.
function ProviderSearch({ rows, onOpenProvider }: { rows: Row[]; onOpenProvider: (providerID: string) => void }) {
  const [query, setQuery] = useState('');
  const needle = query.trim().toLowerCase();
  const shown = rows.filter((r) => r.name.toLowerCase().includes(needle));
  return (
    <div className="flex flex-col gap-4">
      <SearchBox
        aria-label="Search providers"
        placeholder="Search providers"
        value={query}
        onChange={(e) => setQuery(e.target.value)}
        onClear={() => setQuery('')}
      />
      {shown.length === 0 ? (
        <p className="text-xs text-muted-foreground">No provider matches.</p>
      ) : (
        <ul className="divide-y divide-input rounded-lg border border-input">
          {shown.map((r) => (
            <li key={r.id}>
              <ProviderRow row={r} onOpen={() => onOpenProvider(r.id)} />
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

function ProviderRow({ row, onOpen }: { row: Row; onOpen: () => void }) {
  return (
    <button
      type="button"
      disabled={row.comingSoon || row.checking}
      onClick={onOpen}
      className="flex h-10.5 w-full items-center gap-2.5 pr-2.5 pl-3 text-left outline-none hover:bg-accent focus-visible:ring-3 focus-visible:ring-ring/50 disabled:hover:bg-transparent"
    >
      <span className="flex min-w-0 flex-1 items-baseline gap-2.5">
        <span className="truncate text-[13px] font-medium text-popover-foreground">
          <VisibleText text={row.name} />
        </span>
        <span className="truncate text-xs text-muted-foreground">{row.checking ? CHECKING_KEYCHAIN : row.detail}</span>
      </span>
      {row.comingSoon ? (
        <span className="shrink-0 text-xs text-muted-foreground">Coming soon</span>
      ) : (
        <ChevronRight aria-hidden className="size-4 shrink-0" />
      )}
    </button>
  );
}
