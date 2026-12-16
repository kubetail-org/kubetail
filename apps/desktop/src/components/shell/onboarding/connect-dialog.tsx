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

// The dialog a provider tile or an *All providers* row opens. A connector's
// provider signs in through the Local Server, which opens the browser, and the
// dialog follows the connector's watch: it closes itself once the sign-in
// connects, unless Google found no project to run in. Google and OpenRouter
// also take an API key. A provider turned off offers Enable first, on the tab
// that would use it. Every key is typed into `ProviderSetupForm` and saved
// through `useProviderCredentials().saveKey`, so nothing here holds one.
// Disconnecting stays in Settings.
import { Button } from '@kubetail/ui/elements/button';
import { Spinner } from '@kubetail/ui/elements/spinner';
import { Tabs, TabsList, TabsTrigger } from '@kubetail/ui/elements/tabs';
import { ExternalLink } from 'lucide-react';
import { type ReactNode, useEffect, useRef, useState } from 'react';

import { Dialog } from '@/components/primitives/dialog';
import { VisibleText } from '@/components/primitives/visible-text';
import { ProviderSetupForm } from '@/components/settings/provider-setup-form';
import {
  type ChatGPTConnection,
  CHATGPT_ID,
  type Connector,
  type ConnectorFailure,
  failureText,
  GOOGLE_ID,
  GOOGLE_SCOPE_NOT_GRANTED,
  OPENROUTER_ID,
} from '@/lib/connectors';
import {
  CHECKING_KEYCHAIN,
  type ModelProviderCredentialState,
  type ProviderCredentials,
  type SaveKeyResult,
} from '@/lib/provider-credentials';

/** The Gemini API's provider id: Google's dialog takes its key. */
export const GEMINI_ID = 'gemini';

/** The providers Google's dialog connects: Vertex AI by sign-in, the Gemini API by key. */
export const GOOGLE_PROVIDER_IDS = [GOOGLE_ID, GEMINI_ID];

// A provider signed in to through a connector: its name, what the dialog says,
// the provider whose key its *API key* tab saves, if it takes one, and the
// failures it words its own way.
type SignInProvider = {
  name: string;
  description: string;
  keyProviderID?: string;
  failures?: Partial<Record<ConnectorFailure, string>>;
};

const SIGN_IN: Record<string, SignInProvider> = {
  [CHATGPT_ID]: {
    name: 'ChatGPT',
    description: 'Sign in with your ChatGPT account in your browser. Kubetail uses the models your plan includes.',
  },
  [GOOGLE_ID]: {
    name: 'Google',
    description: 'Use Gemini models through your Google account or an API key.',
    keyProviderID: GEMINI_ID,
    failures: { ScopeNotGranted: GOOGLE_SCOPE_NOT_GRANTED },
  },
  [OPENROUTER_ID]: {
    name: 'OpenRouter',
    description: 'Use many providers through your OpenRouter account or an API key.',
    keyProviderID: OPENROUTER_ID,
  },
};

/** The name of the account a provider signs in to, for one that signs in. */
export function signInName(providerID: string): string | undefined {
  return SIGN_IN[providerID]?.name;
}

// What a provider's key box shows beyond the key itself: a placeholder, and the
// name of the link to its key page, which Local-Server opens at its own address.
const KEY_EXTRAS: Record<string, { keyPlaceholder: string; keysLink: string }> = {
  anthropic: { keyPlaceholder: 'sk-ant-…', keysLink: 'Get a key from the Anthropic Console' },
};

// Onboarding draws no connection banner, so a page that fails to open says so here.
// The link waits for its open to settle before it takes another; the hook behind
// onOpen joins an open a closed dialog left in flight.
function KeysLink({ label, onOpen }: { label: string; onOpen: () => Promise<boolean> }) {
  const [opening, setOpening] = useState(false);
  const [failed, setFailed] = useState(false);
  return (
    <div className="flex flex-col items-start">
      <Button
        type="button"
        variant="link"
        size="xs"
        className="h-auto gap-1 px-0 text-xs font-normal text-muted-foreground"
        disabled={opening}
        onClick={async () => {
          setOpening(true);
          setFailed(false);
          const opened = await onOpen();
          setOpening(false);
          setFailed(!opened);
        }}
      >
        {label}
        <ExternalLink className="size-3" aria-hidden />
      </Button>
      {failed && (
        <p role="alert" className="text-xs text-destructive">
          Kubetail could not open the page.
        </p>
      )}
    </div>
  );
}

type Phase = ChatGPTConnection['phase'];

// One connector's watch and actions, the same shape for each.
type SignIn = {
  phase: Phase;
  failure: ConnectorFailure | null;
  email: string | null;
  // Google's: the project its models run in, null when none was found.
  project?: string | null;
  connect: () => void;
  // Signs in to another account than the one this computer connected; none for
  // a connector that keeps no account.
  connectFresh?: () => void;
  cancel: () => void;
};

function signInOf(c: Connector | undefined, onChatGPTSent: () => void): SignIn | undefined {
  if (c?.chatgpt) {
    const { connection, actions } = c.chatgpt;
    const connect = (fresh: boolean) => {
      onChatGPTSent();
      actions.connect(fresh);
    };
    return { ...connection, connect: () => connect(false), connectFresh: () => connect(true), cancel: actions.cancel };
  }
  if (c?.google) {
    const { connection, actions } = c.google;
    return {
      ...connection,
      connect: () => actions.connect(false),
      connectFresh: () => actions.connect(true),
      cancel: actions.cancel,
    };
  }
  if (c?.openrouter) {
    const { connection, actions } = c.openrouter;
    return { ...connection, email: null, connect: actions.connect, cancel: actions.cancel };
  }
  return undefined;
}

export type ConnectDialogProps = {
  providerID: string;
  open: boolean;
  onClose: () => void;
  connectors: Connector[];
  keys: ProviderCredentials;
  // The connectors' watches hold a current snapshot: `connectors` may be one a
  // reconnect left behind, so a sign-in waits on this, as a save or an Enable
  // waits on `keys.snapshotComplete`.
  connectorsSnapshotComplete: boolean;
  // The provider ids the catalog serves.
  served: Set<string>;
  // ChatGPT's sign-in was sent from here: its plan is confirmed once it connects.
  onChatGPTSent: () => void;
  // Opens the page where the user makes a provider's key, and says whether it opened.
  onOpenKeys: (providerID: string) => Promise<boolean>;
};

export function ConnectDialog({
  providerID,
  open,
  onClose,
  connectors,
  keys,
  connectorsSnapshotComplete,
  served,
  onChatGPTSent,
  onOpenKeys,
}: ConnectDialogProps) {
  const credentialOf = (id: string) => keys.credentials.find((c) => c.id === id);
  const signIn = SIGN_IN[providerID];
  const credential = credentialOf(providerID);
  let title: ReactNode;
  let description: ReactNode;
  let body: ReactNode;
  if (signIn) {
    const keyCredential = signIn.keyProviderID ? credentialOf(signIn.keyProviderID) : undefined;
    title = `Connect ${signIn.name}`;
    description = signIn.description;
    body = (
      <SignInBody
        key={providerID}
        provider={signIn}
        keys={keys}
        credential={credential}
        live={keys.snapshotComplete && connectorsSnapshotComplete}
        signIn={signInOf(
          connectors.find((c) => c.id === providerID),
          onChatGPTSent,
        )}
        signInServed={served.has(providerID)}
        keyServed={signIn.keyProviderID !== undefined && served.has(signIn.keyProviderID)}
        keyCredential={keyCredential}
        onSaveKey={signIn.keyProviderID ? saveKeyOf(keys, signIn.keyProviderID) : undefined}
        onClose={onClose}
      />
    );
  } else if (credential && credential.host !== null) {
    title = (
      <>
        Connect <VisibleText text={credential.label} />
      </>
    );
    description = (
      <>
        Kubetail sends your chats to <VisibleText text={credential.host} />.
      </>
    );
    body = credential.enabled ? (
      <div className="flex justify-end pt-1">
        <Button size="sm" onClick={onClose}>
          Close
        </Button>
      </div>
    ) : (
      // It starts off: turning it on is all it takes.
      <EnableFields key={providerID} credential={credential} keys={keys} onEnabled={onClose} onCancel={onClose} />
    );
  } else {
    const label = <VisibleText text={credential?.label ?? providerID} />;
    const keyExtras = KEY_EXTRAS[providerID];
    title = <>Connect {label}</>;
    description = <>Paste an API key from your {label} account.</>;
    if (served.has(providerID)) body = <ConnectedBody onDone={onClose} />;
    else if (credential && !credential.enabled)
      body = <EnableFields key={providerID} credential={credential} keys={keys} onCancel={onClose} />;
    else
      body = (
        <KeyFields
          key={providerID}
          keys={keys}
          credential={credential}
          // As in Settings: a provider that takes no key gets a box that saves nothing.
          onSaveKey={credential?.keyVariable ? saveKeyOf(keys, providerID) : undefined}
          onClose={onClose}
          keyPlaceholder={keyExtras?.keyPlaceholder}
          keyHelp={keyExtras && <KeysLink label={keyExtras.keysLink} onOpen={() => onOpenKeys(providerID)} />}
        />
      );
  }
  return (
    <Dialog
      open={open}
      onOpenChange={(next) => !next && onClose()}
      title={title}
      description={description}
      className="sm:max-w-115"
    >
      {body}
    </Dialog>
  );
}

function saveKeyOf(keys: ProviderCredentials, providerID: string) {
  return (key: string) => keys.saveKey(providerID, key);
}

// A connector's dialog: its sign-in, beside a key's form where the provider takes
// one, until either connects. It closes itself as the sign-in connects. As in
// Settings, a provider turned off stays off until enabled: each tab offers Enable
// for its own provider, since Google's key is the Gemini API's.
function SignInBody({
  provider,
  keys,
  credential,
  live,
  signIn,
  signInServed,
  keyServed,
  keyCredential,
  onSaveKey,
  onClose,
}: {
  provider: SignInProvider;
  keys: ProviderCredentials;
  credential: ModelProviderCredentialState | undefined;
  live: boolean;
  signIn: SignIn | undefined;
  signInServed: boolean;
  keyServed: boolean;
  keyCredential: ModelProviderCredentialState | undefined;
  onSaveKey?: (key: string) => Promise<SaveKeyResult>;
  onClose: () => void;
}) {
  const [tab, setTab] = useState<'sign-in' | 'api-key'>('sign-in');
  const phase = signIn?.phase;
  // Google connected with no project serves nothing: the dialog stays to say why.
  const noProject = phase === 'Connected' && signIn?.project === null;
  // A sign-in sent from here, or one seen under way, closes the dialog as it
  // connects. A watch may skip SigningIn, so the press is remembered until its
  // attempt fails. A dialog opened onto a connection, or one a restart
  // restores, stays. A provider turned off serves nothing however its sign-in
  // ends, so its dialog stays too. Held state may be stale, so nothing is
  // decided until every watch is live.
  const enabled = credential?.enabled !== false;
  const drawn = useRef(phase);
  const sent = useRef(false);
  useEffect(() => {
    if (!live) return;
    if (phase === 'Failed' && drawn.current !== 'Failed') sent.current = false;
    const awaited = drawn.current === 'SigningIn' || (sent.current && drawn.current !== 'Connected');
    if (phase === 'Connected' && awaited && !noProject && enabled) onClose();
    drawn.current = phase;
  }, [phase, noProject, enabled, live, onClose]);
  const send = (connect: () => void) => () => {
    sent.current = true;
    connect();
  };

  // Served by the key alone: the account signed in to may not be the key's.
  const byKeyAlone = keyServed && !signInServed;
  const connected = (
    <ConnectedBody email={phase === 'Connected' && !byKeyAlone ? signIn?.email : null} onDone={onClose}>
      {noProject && !byKeyAlone && (
        <p className="text-xs text-muted-foreground">
          No Google Cloud project. Set <code>GOOGLE_CLOUD_PROJECT</code> or gcloud&rsquo;s default project, then restart
          Kubetail.
        </p>
      )}
    </ConnectedBody>
  );
  // A sign-in with no project leaves the key to connect with, so the tabs stay.
  if (signInServed || keyServed || (enabled && phase === 'Connected' && !(noProject && onSaveKey))) return connected;
  let signInFields: ReactNode;
  if (credential && !enabled) {
    signInFields = <EnableFields credential={credential} keys={keys} onCancel={onClose} />;
  } else if (phase === 'Connected') {
    signInFields = connected;
  } else {
    signInFields = (
      <SignInFields
        provider={provider}
        live={live}
        signIn={
          signIn && {
            ...signIn,
            connect: send(signIn.connect),
            connectFresh: signIn.connectFresh && send(signIn.connectFresh),
          }
        }
        onClose={onClose}
      />
    );
  }
  if (!onSaveKey) return signInFields;
  const keyFields =
    keyCredential && !keyCredential.enabled ? (
      <EnableFields credential={keyCredential} keys={keys} onCancel={onClose} />
    ) : (
      <KeyFields keys={keys} credential={keyCredential} onSaveKey={onSaveKey} onClose={onClose} />
    );
  return (
    <div className="flex flex-col gap-4">
      <Tabs value={tab} onValueChange={(next) => setTab(next as typeof tab)}>
        <TabsList aria-label="How to connect" className="w-full">
          <TabsTrigger value="sign-in">Sign in</TabsTrigger>
          <TabsTrigger value="api-key">API key</TabsTrigger>
        </TabsList>
      </Tabs>
      {tab === 'sign-in' && signInFields}
      {tab === 'api-key' && keyFields}
    </div>
  );
}

// A key's form. Local-Server refuses a save until it has read the keychain, and a
// reconnect may follow its restart: until then the form stays, holding any draft,
// with Save held back.
function KeyFields({
  keys,
  credential,
  onSaveKey,
  onClose,
  keyPlaceholder,
  keyHelp,
}: {
  keys: ProviderCredentials;
  credential: ModelProviderCredentialState | undefined;
  onSaveKey?: (key: string) => Promise<SaveKeyResult>;
  onClose: () => void;
  keyPlaceholder?: string;
  keyHelp?: ReactNode;
}) {
  const checking = !keys.snapshotComplete || credential?.source === 'Restoring';
  return (
    <div className="flex flex-col gap-4">
      {checking && <p className="text-xs text-muted-foreground">{CHECKING_KEYCHAIN}</p>}
      <ProviderSetupForm
        sources={['api-key']}
        credential={credential}
        onSaveKey={checking ? undefined : onSaveKey}
        onClose={onClose}
        keyPlaceholder={keyPlaceholder}
        keyHelp={keyHelp}
      />
    </div>
  );
}

// The sign-in button, which follows the connector's phase, and Cancel, which
// ends a sign-in under way.
function SignInFields({
  provider: { name, failures },
  live,
  signIn,
  onClose,
}: {
  provider: SignInProvider;
  live: boolean;
  signIn: SignIn | undefined;
  onClose: () => void;
}) {
  const phase = signIn?.phase;
  const signingIn = phase === 'SigningIn';
  // The key is still in the keychain: only a Disconnect, in Settings, moves on.
  const notDeleted = phase === 'Failed' && signIn?.failure === 'NotDeleted';
  let failed: string | undefined;
  if (phase === 'Failed' && signIn?.failure) {
    failed = failures?.[signIn.failure] ?? failureText[signIn.failure](name);
  }
  let label: ReactNode = `Sign in with ${name}`;
  if (signingIn) {
    // Hidden: the spinner's own "Loading..." would join the button's name.
    label = (
      <>
        <span aria-hidden>
          <Spinner size="xs" className="mr-0" />
        </span>
        Waiting for your browser…
      </>
    );
  } else if (phase === 'Failed') {
    label = 'Try again';
  }
  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-col gap-2">
        <Button
          size="sm"
          className="w-full"
          // Nothing to press until the watches answer, nor while the keychain is read.
          disabled={!signIn || !live || signingIn || notDeleted || phase === 'Restoring'}
          onClick={signIn?.connect}
        >
          {label}
        </Button>
        {phase === 'Failed' && signIn?.failure === 'AccountMismatch' && signIn.connectFresh && (
          <Button variant="outline" size="sm" className="w-full" disabled={!live} onClick={signIn.connectFresh}>
            Use a different account
          </Button>
        )}
        {failed && (
          <p role="alert" className="text-xs text-destructive">
            {failed}
            {notDeleted && ` Disconnect ${name} in Settings, then connect again.`}
          </p>
        )}
        <p className="text-xs text-muted-foreground">Opens your browser. Come back here when you are done.</p>
      </div>
      <div className="flex justify-end gap-2 pt-1">
        <Button
          variant="ghost"
          size="sm"
          onClick={() => {
            // A held phase may be stale: a cancel would end whatever sign-in is under way now.
            if (signingIn && live) signIn?.cancel();
            onClose();
          }}
        >
          Cancel
        </Button>
      </div>
    </div>
  );
}

// A provider that is connected already: the account, when the connector names
// one, and Done.
function ConnectedBody({
  email,
  onDone,
  children,
}: {
  email?: string | null;
  onDone: () => void;
  children?: ReactNode;
}) {
  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-col gap-2">
        <p className="text-sm text-popover-foreground">
          {email ? (
            <>
              Connected as <VisibleText text={email} />
            </>
          ) : (
            'Connected'
          )}
        </p>
        {children}
      </div>
      <div className="flex justify-end pt-1">
        <Button size="sm" onClick={onDone}>
          Done
        </Button>
      </div>
    </div>
  );
}

// A provider turned off: Enable turns it on, and the dialog waits for the answer.
// A refusal says so and keeps the dialog open. Once on, the credential watch
// redraws the dialog, or `onEnabled` closes it.
function EnableFields({
  credential,
  keys,
  onEnabled,
  onCancel,
}: {
  credential: ModelProviderCredentialState;
  keys: ProviderCredentials;
  onEnabled?: () => void;
  onCancel?: () => void;
}) {
  const [enabling, setEnabling] = useState(false);
  const [refused, setRefused] = useState(false);
  const label = <VisibleText text={credential.label} />;
  const enable = async () => {
    setEnabling(true);
    setRefused(false);
    const ok = await keys.setEnabled(credential.id, true);
    setEnabling(false);
    if (ok) onEnabled?.();
    else setRefused(true);
  };
  return (
    <div className="flex flex-col gap-4">
      {/* A host provider's description says it all; another is off by the user's choice. */}
      {!onEnabled && <p className="text-sm text-muted-foreground">{label} is disabled. Enable it to connect it.</p>}
      {refused && (
        <p role="alert" className="text-xs text-destructive">
          Kubetail could not enable {label}.
        </p>
      )}
      <div className="flex justify-end gap-2 pt-1">
        {onCancel && (
          <Button variant="ghost" size="sm" onClick={onCancel}>
            Cancel
          </Button>
        )}
        {/* A held credential may be stale: Enable turns on whatever the provider is now. */}
        <Button size="sm" disabled={enabling || !keys.snapshotComplete} onClick={() => void enable()}>
          Enable
        </Button>
      </div>
    </div>
  );
}
