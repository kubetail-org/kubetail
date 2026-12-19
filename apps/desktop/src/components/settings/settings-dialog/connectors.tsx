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

// The Settings dialog's Connectors tab: the services Kubetail can sign in to, by
// name, then under Coming soon the planned ones, which have no action.
import { Button } from '@kubetail/ui/elements/button';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@kubetail/ui/elements/dropdown-menu';
import { Ellipsis, ExternalLink } from 'lucide-react';
import { type ReactNode, useId, useState } from 'react';

import { Dialog } from '@/components/primitives/dialog';
import { VisibleText } from '@/components/primitives/visible-text';
import { ChatGPTPlanDialog } from '@/components/settings/chatgpt-plan-dialog';
import { useFirstConnectionConfirm } from '@/lib/chatgpt-plan-confirm';
import {
  type AWSActions,
  type AWSConnection,
  type ChatGPTActions,
  type ChatGPTConnection,
  type Connector,
  failureText,
  GOOGLE_SCOPE_NOT_GRANTED,
  type GitHubActions,
  type GitHubConnection,
  type GoogleActions,
  type GoogleConnection,
  type OpenRouterActions,
  type OpenRouterConnection,
  OPENROUTER_ID,
  useConnectors,
} from '@/lib/connectors';
import { snapshotState } from '@/lib/graphql/use-folded-subscription';
import {
  CHECKING_KEYCHAIN,
  type ModelProviderCredentialState,
  useProviderCredentials,
} from '@/lib/provider-credentials';

import { Intro } from './group';
import { keyFailureText } from './providers';

export function ConnectorsSettings() {
  const { connectors, snapshotComplete, live: connectorsLive, phase } = useConnectors();
  const keys = useProviderCredentials();
  const confirm = useFirstConnectionConfirm(connectors.find((c) => c.chatgpt)?.chatgpt?.connection);
  const plannedHeadingID = useId();
  // OpenRouter's signed-out detail names the key that signs, so it waits for the credentials too.
  if (!snapshotComplete && snapshotState(phase) === 'failed') {
    return <p className="text-sm text-muted-foreground">The connectors could not be loaded.</p>;
  }
  if (!keys.snapshotComplete && snapshotState(keys.phase) === 'failed') {
    return <p className="text-sm text-muted-foreground">The provider keys could not be loaded.</p>;
  }
  if (!snapshotComplete || !keys.snapshotComplete) return null;
  const openRouterKey = keys.credentials.find((c) => c.id === OPENROUTER_ID);
  // An action acts on the account as it is now: a held row may show one another window
  // has since signed out or switched.
  const live = connectorsLive && keys.live;
  const sorted = connectors.toSorted((a, b) => a.name.localeCompare(b.name));
  const available = sorted.filter((c) => !c.planned);
  const planned = sorted.filter((c) => c.planned);
  const row = (c: Connector) => {
    if (c.chatgpt) {
      return <ChatGPTRow key={c.id} connector={c} {...c.chatgpt} live={live} onConnect={confirm.sent} />;
    }
    if (c.openrouter) {
      return <OpenRouterRow key={c.id} connector={c} credential={openRouterKey} {...c.openrouter} live={live} />;
    }
    if (c.github) return <GitHubRow key={c.id} connector={c} {...c.github} live={live} />;
    if (c.aws) return <AWSRow key={c.id} connector={c} {...c.aws} live={live} />;
    if (c.google) return <GoogleRow key={c.id} connector={c} {...c.google} live={live} />;
    return <TextRow key={c.id} connector={c} />;
  };
  return (
    <Intro lede="Accounts Kubetail signs in to. Model providers and tools use their credentials.">
      <ul className="divide-y rounded-lg border">{available.map(row)}</ul>
      {planned.length > 0 && (
        <>
          <h3 id={plannedHeadingID} className="pt-4 text-xs font-medium text-muted-foreground">
            Coming soon
          </h3>
          <ul aria-labelledby={plannedHeadingID} className="divide-y rounded-lg border">
            {planned.map(row)}
          </ul>
        </>
      )}
      <ChatGPTPlanDialog open={confirm.open} onDismiss={confirm.dismiss} />
    </Intro>
  );
}

// A string detail may be an account's, so it is spelled out; an element is the pane's own.
function RowText({ name, detail }: { name: string; detail: ReactNode }) {
  return (
    <div className="flex min-w-0 flex-1 flex-col gap-0.5">
      <span className="truncate text-sm text-popover-foreground">
        <VisibleText text={name} />
      </span>
      <span className="truncate text-xs text-muted-foreground">
        {typeof detail === 'string' ? <VisibleText text={detail} /> : detail}
      </span>
    </div>
  );
}

// A planned connector's row: no action.
function TextRow({ connector }: { connector: Connector }) {
  return (
    <li className="flex items-center gap-3 px-4 py-2.5">
      <RowText name={connector.name} detail={connector.detail} />
    </li>
  );
}

function ChatGPTRow({
  connector,
  connection,
  actions,
  live,
  onConnect,
}: {
  connector: Connector;
  connection: ChatGPTConnection;
  actions: ChatGPTActions;
  live: boolean;
  onConnect: () => void;
}) {
  const connect = (fresh: boolean) => {
    onConnect();
    actions.connect(fresh);
  };
  let detail = connector.detail;
  if (connection.phase === 'Restoring') detail = CHECKING_KEYCHAIN;
  if (connection.phase === 'SigningIn') detail = 'Waiting for your browser…';
  if (connection.phase === 'Failed' && connection.failure) detail = failureText[connection.failure](connector.name);
  return (
    <li className="flex flex-col gap-2 px-4 py-2.5">
      <div className="flex items-center gap-3">
        <RowText name={connector.name} detail={detail} />
        {connection.phase === 'SigningIn' && (
          <Button variant="outline" size="sm" disabled={!live} onClick={actions.cancel}>
            Cancel
          </Button>
        )}
        {(connection.phase === 'SignedOut' || connection.phase === 'Failed') && (
          <Button variant="outline" size="sm" disabled={!live} onClick={() => connect(false)}>
            Continue with ChatGPT
          </Button>
        )}
        {(connection.phase === 'Connected' ||
          (connection.registered && connection.phase !== 'SigningIn' && connection.phase !== 'Restoring')) && (
          <ChatGPTMenu
            connected={connection.phase === 'Connected'}
            actions={actions}
            live={live}
            onFresh={() => connect(true)}
          />
        )}
      </div>
      {connection.revocationUnconfirmed && (
        <div className="flex items-center gap-3 text-xs text-muted-foreground">
          <p className="flex-1">
            Signed out on this computer. ChatGPT did not confirm it. To be sure, disconnect Kubetail in ChatGPT&apos;s
            settings.
          </p>
          <Button variant="outline" size="xs" onClick={actions.openUsage}>
            Open ChatGPT settings
          </Button>
        </div>
      )}
    </li>
  );
}

function ChatGPTMenu({
  connected,
  actions,
  live,
  onFresh,
}: {
  connected: boolean;
  actions: ChatGPTActions;
  live: boolean;
  onFresh: () => void;
}) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        render={<Button variant="ghost" size="icon" className="size-7 rounded-md" />}
        aria-label="Actions for ChatGPT"
      >
        <Ellipsis className="size-4" />
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        {connected ? (
          <>
            <DropdownMenuItem onClick={actions.openUsage}>
              Manage usage
              <ExternalLink className="ml-auto" />
            </DropdownMenuItem>
            <DropdownMenuSeparator />
            <DropdownMenuItem variant="destructive" disabled={!live} onClick={actions.disconnect}>
              Disconnect
            </DropdownMenuItem>
          </>
        ) : (
          <DropdownMenuItem disabled={!live} onClick={onFresh}>
            Use a different account
          </DropdownMenuItem>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

// Signed out, the detail names the key that signs the row in the connector's
// place, or what is wrong with it. A disabled provider's key is kept but signs
// nothing, so the detail says it is off instead.
function openRouterDetail(
  { phase, failure }: OpenRouterConnection,
  { name, detail: offer }: Connector,
  credential: ModelProviderCredentialState | undefined,
): ReactNode {
  switch (phase) {
    case 'Restoring':
      return CHECKING_KEYCHAIN;
    case 'SignedOut': {
      if (credential?.source === 'Restoring') return CHECKING_KEYCHAIN;
      const failed = credential && keyFailureText(credential);
      if (credential && !credential.enabled) {
        return failed ? <>Disabled on the Providers tab. {failed}</> : 'Disabled on the Providers tab';
      }
      if (failed) return failed;
      if (credential?.source === 'SavedKey') return 'Using a saved key';
      if (credential?.source === 'EnvironmentKey' && credential.keyVariable !== null) {
        return (
          <>
            Using{' '}
            <code>
              <VisibleText text={credential.keyVariable} />
            </code>
          </>
        );
      }
      return offer;
    }
    case 'SigningIn':
      return 'Waiting for the browser…';
    case 'Connected':
      return 'Key "Kubetail"';
    case 'Failed':
      return failure ? failureText[failure](name) : offer;
  }
}

function OpenRouterRow({
  connector,
  credential,
  connection,
  actions,
  live,
}: {
  connector: Connector;
  credential: ModelProviderCredentialState | undefined;
  connection: OpenRouterConnection;
  actions: OpenRouterActions;
  live: boolean;
}) {
  return (
    <GrantRow
      connector={connector}
      account={null}
      connection={connection}
      detail={openRouterDetail(connection, connector, credential)}
      actions={actions}
      live={live}
      grant="key"
      onOpenSettings={actions.openKeys}
      retryHelp='Retry, or delete the key labelled "Kubetail" on OpenRouter.'
      disconnectHelp='It stays active on OpenRouter until you delete the key labelled "Kubetail" in your OpenRouter settings.'
    />
  );
}

function gitHubDetail({ phase, userCode, failure }: GitHubConnection, { name, detail }: Connector): ReactNode {
  switch (phase) {
    case 'Restoring':
      return CHECKING_KEYCHAIN;
    case 'SignedOut':
    case 'Connected':
      return detail;
    case 'SigningIn':
      // The code is GitHub's: drawn spelled out, as the user types what they see.
      return userCode ? (
        <>
          Enter{' '}
          <code>
            <VisibleText text={userCode} />
          </code>{' '}
          on GitHub&rsquo;s page
        </>
      ) : (
        'Asking GitHub for a code…'
      );
    case 'Failed':
      return failure ? failureText[failure](name) : detail;
  }
}

function GitHubRow({
  connector,
  connection,
  actions,
  live,
}: {
  connector: Connector;
  connection: GitHubConnection;
  actions: GitHubActions;
  live: boolean;
}) {
  return (
    <GrantRow
      connector={connector}
      account={connector.detail}
      connection={connection}
      detail={gitHubDetail(connection, connector)}
      actions={actions}
      live={live}
      grant="token"
      onOpenSettings={actions.openSettings}
      retryHelp="Retry, or revoke Kubetail in your GitHub settings."
      disconnectHelp="It stays authorized on GitHub until you revoke Kubetail in your GitHub settings."
    />
  );
}

// A Disconnect confirm, open only for the account it was opened for: another window can
// switch accounts under it while the row is held, and Disconnect acts on the account as it
// is now. A connection that names no account (null) closes its confirm when the read stops
// being live, since a replay can bring another connection in its place.
function useConfirmFor(account: string | null, live: boolean): [boolean, (open: boolean) => void] {
  const [confirmingFor, setConfirmingFor] = useState<{ account: string | null } | null>(null);
  if (confirmingFor && (account === null ? !live : confirmingFor.account !== account)) setConfirmingFor(null);
  return [confirmingFor !== null, (open) => setConfirmingFor(open ? { account } : null)];
}

// GrantRow is a connector whose sign-in grants a key or token Kubetail keeps but
// cannot revoke: Disconnect forgets it here, and the provider's settings end it.
function GrantRow({
  connector: { name },
  account,
  connection: { phase, failure },
  detail,
  actions,
  live,
  grant,
  onOpenSettings,
  retryHelp,
  disconnectHelp,
}: {
  connector: Connector;
  // The account a Disconnect acts on, or null where the connection names none.
  account: string | null;
  connection: Pick<OpenRouterConnection, 'phase' | 'failure'>;
  detail: ReactNode;
  actions: { connect: () => void; cancel: () => void; disconnect: () => void };
  live: boolean;
  grant: 'key' | 'token';
  onOpenSettings: () => void;
  retryHelp: string;
  disconnectHelp: string;
}) {
  const [confirming, setConfirming] = useConfirmFor(account, live);
  // It is still in the keyring: only another Disconnect moves on, so no Connect.
  const notDeleted = phase === 'Failed' && failure === 'NotDeleted';
  const openSettings = `Open ${name} settings`;
  return (
    <li className="flex flex-col gap-2 px-4 py-2.5">
      <div className="flex items-center gap-3">
        <RowText name={name} detail={detail} />
        {phase === 'SigningIn' && (
          <Button variant="outline" size="sm" disabled={!live} onClick={actions.cancel}>
            Cancel
          </Button>
        )}
        {(phase === 'SignedOut' || (phase === 'Failed' && !notDeleted)) && (
          <Button variant="outline" size="sm" disabled={!live} onClick={actions.connect}>
            Connect
          </Button>
        )}
        {phase === 'Connected' && (
          <DropdownMenu>
            <DropdownMenuTrigger
              render={<Button variant="ghost" size="icon" className="size-7 rounded-md" />}
              aria-label={`Actions for ${name}`}
            >
              <Ellipsis className="size-4" />
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end">
              <DropdownMenuItem onClick={onOpenSettings}>
                {openSettings}
                <ExternalLink className="ml-auto" />
              </DropdownMenuItem>
              <DropdownMenuSeparator />
              <DropdownMenuItem variant="destructive" disabled={!live} onClick={() => setConfirming(true)}>
                Disconnect
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        )}
      </div>
      {notDeleted && (
        <div className="flex items-center gap-3 text-xs text-muted-foreground">
          <p className="flex-1">It will be used again after a restart. {retryHelp}</p>
          <Button variant="outline" size="xs" onClick={onOpenSettings}>
            {openSettings}
          </Button>
          <Button variant="outline" size="xs" disabled={!live} onClick={actions.disconnect}>
            Retry
          </Button>
        </div>
      )}
      <Dialog
        open={confirming}
        onOpenChange={setConfirming}
        title={`Disconnect ${name}?`}
        description={`Kubetail will forget this ${grant}. ${disconnectHelp}`}
      >
        <div className="flex justify-end gap-2">
          <Button type="button" variant="outline" className="mr-auto" onClick={onOpenSettings}>
            {openSettings}
          </Button>
          <Button type="button" variant="outline" onClick={() => setConfirming(false)}>
            Cancel
          </Button>
          <Button
            type="button"
            variant="destructive"
            disabled={!live}
            onClick={() => {
              setConfirming(false);
              actions.disconnect();
            }}
          >
            Disconnect
          </Button>
        </div>
      </Dialog>
    </li>
  );
}

function awsDetail({ phase, failure }: AWSConnection, { name, detail }: Connector): string {
  switch (phase) {
    case 'SigningIn':
      return 'Waiting for the browser…';
    case 'Failed':
      return failure ? failureText[failure](name) : detail;
    case 'Restoring':
      return CHECKING_KEYCHAIN;
    case 'SignedOut':
    case 'Connected':
      return detail;
  }
}

// The connector's detail is the principal's ARN once connected, an account's
// string that RowText spells out.
function AWSRow({
  connector,
  connection,
  actions,
  live,
}: {
  connector: Connector;
  connection: AWSConnection;
  actions: AWSActions;
  live: boolean;
}) {
  const [confirming, setConfirming] = useConfirmFor(connector.detail, live);
  const { phase } = connection;
  // The session is still in the keyring: only another Disconnect moves on, so no Connect.
  const notDeleted = phase === 'Failed' && connection.failure === 'NotDeleted';
  return (
    <li className="flex flex-col gap-2 px-4 py-2.5">
      <div className="flex items-center gap-3">
        <RowText name={connector.name} detail={awsDetail(connection, connector)} />
        {phase === 'SigningIn' && (
          <Button variant="outline" size="sm" disabled={!live} onClick={actions.cancel}>
            Cancel
          </Button>
        )}
        {(phase === 'SignedOut' || (phase === 'Failed' && !notDeleted)) && (
          <Button variant="outline" size="sm" disabled={!live} onClick={actions.connect}>
            Connect
          </Button>
        )}
        {phase === 'Connected' && (
          <DropdownMenu>
            <DropdownMenuTrigger
              render={<Button variant="ghost" size="icon" className="size-7 rounded-md" />}
              aria-label="Actions for AWS"
            >
              <Ellipsis className="size-4" />
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end">
              <DropdownMenuItem variant="destructive" disabled={!live} onClick={() => setConfirming(true)}>
                Disconnect
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        )}
      </div>
      {notDeleted && (
        <div className="flex items-center gap-3 text-xs text-muted-foreground">
          <p className="flex-1">It will be used again after a restart.</p>
          <Button variant="outline" size="xs" disabled={!live} onClick={actions.disconnect}>
            Retry
          </Button>
        </div>
      )}
      <Dialog
        open={confirming}
        onOpenChange={setConfirming}
        title="Disconnect AWS?"
        description="Kubetail will forget this sign-in. AWS keeps the session valid until it expires."
      >
        <div className="flex justify-end gap-2">
          <Button type="button" variant="outline" onClick={() => setConfirming(false)}>
            Cancel
          </Button>
          <Button
            type="button"
            variant="destructive"
            disabled={!live}
            onClick={() => {
              setConfirming(false);
              actions.disconnect();
            }}
          >
            Disconnect
          </Button>
        </div>
      </Dialog>
    </li>
  );
}

function googleDetail({ phase, project, failure }: GoogleConnection, { name, detail }: Connector): string {
  switch (phase) {
    case 'SigningIn':
      return 'Waiting for the browser…';
    case 'Connected':
      return project ? `${detail} · ${project}` : detail;
    case 'Failed':
      if (failure === 'ScopeNotGranted') return GOOGLE_SCOPE_NOT_GRANTED;
      return failure ? failureText[failure](name) : detail;
    case 'Restoring':
      return CHECKING_KEYCHAIN;
    case 'SignedOut':
      return detail;
  }
}

// The connector's detail is the account's email once connected, and the project
// its models run in, both strings RowText spells out.
function GoogleRow({
  connector,
  connection,
  actions,
  live,
}: {
  connector: Connector;
  connection: GoogleConnection;
  actions: GoogleActions;
  live: boolean;
}) {
  const { phase, failure } = connection;
  return (
    <li className="flex flex-col gap-2 px-4 py-2.5">
      <div className="flex items-center gap-3">
        <RowText name={connector.name} detail={googleDetail(connection, connector)} />
        {phase === 'SigningIn' && (
          <Button variant="outline" size="sm" disabled={!live} onClick={actions.cancel}>
            Cancel
          </Button>
        )}
        {phase === 'Failed' && failure === 'AccountMismatch' && (
          <Button variant="outline" size="sm" disabled={!live} onClick={() => actions.connect(true)}>
            Use a different account
          </Button>
        )}
        {(phase === 'SignedOut' || phase === 'Failed') && (
          <Button variant="outline" size="sm" disabled={!live} onClick={() => actions.connect(false)}>
            Connect
          </Button>
        )}
        {phase === 'Connected' && (
          <DropdownMenu>
            <DropdownMenuTrigger
              render={<Button variant="ghost" size="icon" className="size-7 rounded-md" />}
              aria-label="Actions for Google"
            >
              <Ellipsis className="size-4" />
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end">
              <DropdownMenuItem variant="destructive" disabled={!live} onClick={actions.disconnect}>
                Disconnect
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        )}
      </div>
      {phase === 'Connected' && !connection.project && (
        <p className="text-xs text-muted-foreground">
          No Google Cloud project. Set <code>GOOGLE_CLOUD_PROJECT</code> or gcloud&rsquo;s default project, then restart
          Kubetail.
        </p>
      )}
      {connection.revocationUnconfirmed && (
        <p className="text-xs text-muted-foreground">
          Signed out on this computer. Google did not confirm it. To be sure, remove Kubetail in your Google
          Account&rsquo;s third-party connections.
        </p>
      )}
    </li>
  );
}
