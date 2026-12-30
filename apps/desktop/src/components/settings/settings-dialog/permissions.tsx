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

// The Settings dialog's Permissions pane: the modes and the rules a sandboxed
// command's requests are decided by, a section per target. Drawn only on a
// machine with a sandbox, since without one every command asks and nothing
// here applies. A cluster's mode is joined onto the clusters watch by its id;
// a cloud platform's section shows only while the machine offers it. Every
// cluster name, account, context and rule line is user, cluster or cloud
// text, drawn through VisibleText.
import { Button } from '@kubetail/ui/elements/button';
import { Tabs, TabsList, TabsTrigger } from '@kubetail/ui/elements/tabs';
import { useId, useState } from 'react';
import type { SubmitEvent } from 'react';

import { Input } from '@/components/primitives/text-entry';
import { VisibleText } from '@/components/primitives/visible-text';
import type { PermissionMode, PermissionModeSource, PermissionTarget } from '@/gql/graphql';
import { CLOUD_PLATFORM_NAMES } from '@/lib/chats';
import { displayName, useClusters } from '@/lib/clusters';
import type { Cluster } from '@/lib/clusters';
import { useDialogHost } from '@/lib/dialog';
import { MODES } from '@/lib/permission-modes';
import { usePermissionSettings } from '@/lib/permission-settings';
import type { AccountMode, PermissionSettings as Permissions, TargetModes } from '@/lib/permission-settings';
import { useSandbox } from '@/lib/sandbox';
import { useSandboxCloudAccess } from '@/lib/sandbox-cloud-access';

import { Field, Select } from './field';
import { Group } from './group';
import { ChatGrants, RanWithoutAsking } from './permission-activity';
import { PermissionModeInfo } from './permission-mode-info';
import type { AccountOption } from './permission-rule-form';
import { PermissionRules } from './permission-rules';

// A mode the default-mode control shows as coming soon. It has no
// PermissionMode, and its trigger is disabled, so its value is never sent.
const CUSTOM = { value: 'Custom', label: 'Custom' };

// What a cluster's mode decides: it reaches no existing chat.
const NEW_CHATS_LINE = 'The mode new chats on this cluster start with.';

// Where a cluster's mode comes from.
const SOURCES: Record<PermissionModeSource, string> = {
  Entry: 'Set for this cluster',
  Default: 'Default mode',
};

export function PermissionSettings() {
  const { available } = useSandbox();
  if (available === false) {
    return (
      <p className="text-sm text-muted-foreground">
        This machine has no sandbox, so every command asks before it runs. Modes and rules apply only to sandboxed
        commands.
      </p>
    );
  }
  if (available !== true) return null;
  return <PermissionPane />;
}

function PermissionPane() {
  const { clusters, authoritative } = useClusters();
  const offered = clusters ?? [];
  // The cluster the rules are kept to, '' for every rule: at first the one the dialog
  // was opened on (a chat's Context panel), if any.
  const host = useDialogHost();
  const [picked, setPicked] = useState(() => host?.settingsClusterId ?? '');
  const permissions = usePermissionSettings(picked || null);
  const { platforms } = useSandboxCloudAccess();
  const { settings, error, readError, retry } = permissions;
  // Drawn above a held snapshot too: it says the form may be out of date.
  const readFailure = readError && (
    <div role="alert" className="flex items-center gap-3 text-sm text-destructive">
      <span>
        Kubetail could not read the permissions{settings && ', so what is shown may be out of date'}:{' '}
        <VisibleText text={readError} />
      </span>
      <Button type="button" variant="outline" size="sm" onClick={retry}>
        Try again
      </Button>
    </div>
  );
  if (!settings) return readFailure || null;
  // A snapshot held while the watch reconnects, or after Try again, is the
  // last one: say so until the next frame lands.
  const refreshing = !readFailure && permissions.readingSettings && (
    <p role="status" className="text-sm text-muted-foreground">
      Reading the permissions again, so what is shown may be out of date.
    </p>
  );
  const kube = settings.targets.find((t) => t.target === 'Kubernetes');
  // Every cloud platform the build offers has a section, switched on or not, so
  // its modes and rules can be set before a run reaches it.
  const clouds = settings.targets.filter((t) => t.target !== 'Kubernetes');
  // A mode waits for the clusters watch to deliver its cluster; the default
  // mode and the rules do not.
  const byID = new Map(clusters?.map((c) => [c.id, c]));
  const rows = (kube?.accounts ?? []).flatMap((mode) => {
    const cluster = mode.clusterID ? byID.get(mode.clusterID) : undefined;
    return cluster ? [{ cluster, mode }] : [];
  });
  // A cluster gone from the list shows every rule. A held list lacks one added since,
  // so only an authoritative list says it is gone.
  if (picked && authoritative && !offered.some((c) => c.id === picked)) setPicked('');
  // Two clusters can name one context, from two kubeconfig files.
  const contexts = [...new Set(rows.flatMap(({ cluster }) => cluster.spec.source.kubeconfig?.context ?? []))];
  const serverOf = labelServers(offered);
  const accounts: Partial<Record<PermissionTarget, AccountOption[]>> = {
    Kubernetes: rows.map(({ cluster, mode }) => ({
      value: mode.account,
      label: clusterLabel(cluster, serverOf(cluster)),
    })),
  };
  for (const t of clouds) accounts[t.target] = t.accounts.map((a) => ({ value: a.account, label: a.name }));
  const targets = [...(kube ? ['Kubernetes' as const] : []), ...clouds.map((t) => t.target)];
  // Nothing is said of rules not yet read: a cluster's while its list is read,
  // every rule while they are read again.
  let empty: string | null | undefined;
  if (permissions.rules === undefined || (picked ? permissions.readingRules : permissions.readingSettings))
    empty = null;
  else if (picked) empty = 'No rules can apply to this cluster.';

  return (
    <>
      {readFailure}
      {refreshing}
      <div className="flex flex-col gap-1 text-sm">
        <p className="text-muted-foreground">
          Modes and rules decide what sandboxed commands may change. A chat switched outside the sandbox asks for every
          command.
        </p>
        {error && (
          <p role="alert" className="text-destructive">
            {error}
          </p>
        )}
      </div>

      {kube && <DefaultModePicker modes={kube} settings={settings} onSet={permissions.setDefaultMode} />}

      <ClusterModes
        rows={rows}
        serverOf={serverOf}
        onSet={(id, mode) => permissions.setMode('Kubernetes', id, mode)}
        onClear={(id) => permissions.clearMode('Kubernetes', id)}
      />

      {clouds.map((modes) => (
        <CloudModes
          key={modes.target}
          modes={modes}
          permissions={permissions}
          off={platforms !== undefined && !platforms.some((p) => p.target === modes.target && p.enabled)}
        />
      ))}

      <ShowingFilter
        clusters={offered}
        serverOf={serverOf}
        value={picked}
        onChange={setPicked}
        error={permissions.ruleListError}
        onRetry={permissions.retryRuleList}
      />
      {/* Rows held while the list is read again can be gone, or lack one added since. */}
      {picked && permissions.readingRules && permissions.rules !== undefined && (
        <p role="status" className="text-sm text-muted-foreground">
          Reading this cluster&apos;s rules again, so what is shown may be out of date.
        </p>
      )}

      <PermissionRules
        rules={permissions.rules ?? []}
        empty={empty}
        targets={targets}
        accounts={accounts}
        contexts={contexts}
        onAdd={permissions.addRule}
        onUpdate={permissions.updateRule}
        onRemove={permissions.removeRule}
      />

      <ChatGrants />
      <RanWithoutAsking />
    </>
  );
}

// The clusters' default mode and its picker.
function DefaultModePicker({
  modes,
  settings,
  onSet,
}: {
  modes: TargetModes;
  settings: NonNullable<Permissions['settings']>;
  onSet: Permissions['setDefaultMode'];
}) {
  const current = MODES.find((m) => m.value === modes.defaultMode);
  const captionID = useId();
  const comingSoon = [...MODES.filter((m) => m.disabled), CUSTOM];
  return (
    <Group
      title="Default mode"
      lede={NEW_CHATS_LINE}
      info={<PermissionModeInfo alwaysAsks={settings.alwaysAsks} accessControl={settings.accessControl} />}
    >
      <div className="flex items-center gap-3 rounded-lg border px-4 py-3 text-sm">
        <div className="flex min-w-0 flex-1 flex-col gap-0.5">
          {current && (
            <>
              <span>{current.label}</span>
              {current.line && <span className="text-xs text-muted-foreground">{current.line}</span>}
            </>
          )}
        </div>
        <Tabs value={modes.defaultMode} onValueChange={(mode) => onSet('Kubernetes', mode as PermissionMode)}>
          <TabsList aria-label="Default mode">
            {MODES.filter((m) => !m.disabled).map(({ value, label }) => (
              <TabsTrigger key={value} value={value}>
                {label}
              </TabsTrigger>
            ))}
            {/* The caption hangs in the card's padding, so the card keeps its height: 5px
                below the triggers is 2px below the track's 3px inset. A screen reader
                hears it as the disabled triggers' description. */}
            <div className="relative flex h-full">
              {comingSoon.map(({ value, label }) => {
                // A stored Auto is in effect, so it draws as an active choice.
                const stored = value === modes.defaultMode;
                return (
                  <TabsTrigger
                    key={value}
                    value={value}
                    disabled={!stored}
                    aria-describedby={stored ? undefined : captionID}
                  >
                    {label}
                  </TabsTrigger>
                );
              })}
              <span
                id={captionID}
                aria-hidden
                className="absolute inset-x-0 top-[calc(100%+5px)] text-center text-[10px] font-medium text-foreground/60"
              >
                Coming soon
              </span>
            </div>
          </TabsList>
        </Tabs>
      </div>
    </Group>
  );
}

// A cloud platform's section: its default mode, then each account with a
// mode of its own, and a form that gives one more account its own.
function CloudModes({ modes, permissions, off }: { modes: TargetModes; permissions: Permissions; off: boolean }) {
  const name = CLOUD_PLATFORM_NAMES[modes.target];
  const [account, setAccount] = useState('');
  const [mode, setMode] = useState<PermissionMode>('Manual');
  const add = async (e: SubmitEvent<HTMLFormElement>) => {
    e.preventDefault();
    if (await permissions.setMode(modes.target, account.trim(), mode)) setAccount('');
  };
  return (
    <Group
      title={name}
      lede={
        off
          ? `Off: sandboxed commands do not reach ${name}. Each account follows the default mode unless you set one for it.`
          : `Each ${name} account follows the default mode unless you set one for it.`
      }
    >
      <ul className="divide-y rounded-lg border text-sm">
        <li className="flex items-center gap-3 px-4 py-3">
          <span className="flex-1">Default mode</span>
          <Select
            className="w-36"
            aria-label={`Default mode of ${name}`}
            options={MODES}
            value={modes.defaultMode}
            onChange={(value) => permissions.setDefaultMode(modes.target, value)}
          />
        </li>
        {modes.accounts.map((a: AccountMode) => (
          <li key={a.account} aria-label={a.name} className="flex items-center gap-3 px-4 py-3">
            <span className="min-w-0 flex-1 font-mono break-all">
              <VisibleText text={a.name} />
            </span>
            <Button
              type="button"
              variant="ghost"
              size="sm"
              onClick={() => permissions.clearMode(modes.target, a.account)}
            >
              Clear
            </Button>
            <Select
              className="w-36"
              aria-label={`Mode of ${a.name}`}
              options={MODES}
              value={a.mode}
              onChange={(value) => permissions.setMode(modes.target, a.account, value)}
            />
          </li>
        ))}
        <li>
          <form
            aria-label={`Add an account to ${name}`}
            className="grid grid-cols-[1fr_auto_auto] items-end gap-3 px-4 py-3"
            onSubmit={add}
          >
            <Field label="Account">
              {(id) => <Input id={id} value={account} onChange={(e) => setAccount(e.target.value)} />}
            </Field>
            <Field label="Mode">
              {(id) => <Select id={id} className="w-36" options={MODES} value={mode} onChange={setMode} />}
            </Field>
            <Button type="submit" size="sm" disabled={account.trim() === ''}>
              Add account
            </Button>
          </form>
        </li>
      </ul>
    </Group>
  );
}

// distinctContext is a cluster's kube-context where it differs from its name,
// else ''.
function distinctContext(cluster: Cluster): string {
  const context = cluster.spec.source.kubeconfig?.context ?? '';
  return context === displayName(cluster) ? '' : context;
}

// clusterLabel is a cluster's name, then its context where that differs, since
// two clusters can share a name, and the server where one is given.
function clusterLabel(cluster: Cluster, server = ''): string {
  const details = [distinctContext(cluster), server].filter(Boolean);
  return details.length ? `${displayName(cluster)} (${details.join(', ')})` : displayName(cluster);
}

// labelServers gives the server each of clusters adds to its label: its
// kubeconfig entry's server where another of clusters draws the same label,
// since two kubeconfig files can each supply a context of one name, else ''.
function labelServers(clusters: Cluster[]): (cluster: Cluster) => string {
  const seen = new Set<string>();
  const shared = new Set<string>();
  for (const c of clusters) {
    const label = clusterLabel(c);
    if (seen.has(label)) shared.add(label);
    seen.add(label);
  }
  return (cluster) =>
    shared.has(clusterLabel(cluster)) ? (cluster.status.source.kubeconfig?.cluster.entry?.server ?? '') : '';
}

// One row per cluster with a kube-context: its name, its mode and where the
// mode comes from, and a picker that sets the cluster's own. Clear returns it
// to the default.
function ClusterModes({
  rows,
  serverOf,
  onSet,
  onClear,
}: {
  rows: { cluster: Cluster; mode: AccountMode }[];
  serverOf: (cluster: Cluster) => string;
  onSet: (clusterID: string, mode: PermissionMode) => void;
  onClear: (clusterID: string) => void;
}) {
  const lineID = useId();
  return (
    <Group
      title="Clusters"
      lede={
        <>
          A cluster follows the default mode unless you set one for it. <span id={lineID}>{NEW_CHATS_LINE}</span>
        </>
      }
    >
      <ul className="divide-y rounded-lg border text-sm">
        {rows.map(({ cluster, mode }) => {
          const server = serverOf(cluster);
          const details = [distinctContext(cluster), server].filter(Boolean);
          const label = clusterLabel(cluster, server);
          return (
            <li key={cluster.id} aria-label={label} className="flex items-center gap-3 px-4 py-3">
              <div className="flex min-w-0 flex-1 flex-col gap-0.5 break-all">
                <span className="font-mono">
                  <VisibleText text={displayName(cluster)} />
                </span>
                <span className="text-xs text-muted-foreground">
                  {details.map((detail) => (
                    <span key={detail}>
                      <span className="font-mono">
                        <VisibleText text={detail} />
                      </span>
                      {' · '}
                    </span>
                  ))}
                  {SOURCES[mode.source]}
                </span>
              </div>
              {mode.source === 'Entry' && (
                <Button type="button" variant="ghost" size="sm" onClick={() => onClear(cluster.id)}>
                  Clear
                </Button>
              )}
              <Select
                className="w-36"
                aria-label={`Mode of ${label}`}
                aria-describedby={lineID}
                options={MODES}
                value={mode.mode}
                onChange={(value) => onSet(cluster.id, value)}
              />
            </li>
          );
        })}
      </ul>
    </Group>
  );
}

// The cluster the rules are kept to: those Local-Server says can apply to it.
// Picked by id, since two clusters can share a context.
function ShowingFilter({
  clusters,
  serverOf,
  value,
  onChange,
  error,
  onRetry,
}: {
  clusters: Cluster[];
  serverOf: (cluster: Cluster) => string;
  value: string;
  onChange: (clusterID: string) => void;
  error: string | null;
  onRetry: () => void;
}) {
  const id = useId();
  return (
    <div className="flex flex-col gap-1 text-sm">
      <div className="flex items-center gap-2">
        <label htmlFor={id} className="text-muted-foreground">
          Showing
        </label>
        <Select
          id={id}
          className="w-52"
          options={[
            { value: '', label: 'All clusters' },
            ...clusters.map((c) => ({ value: c.id, label: clusterLabel(c, serverOf(c)) })),
          ]}
          value={value}
          onChange={onChange}
        />
      </div>
      {error && (
        <div role="alert" className="flex items-center gap-3 text-destructive">
          <span>
            Kubetail could not read the rules of this cluster: <VisibleText text={error} />
          </span>
          <Button type="button" variant="outline" size="sm" onClick={onRetry}>
            Try again
          </Button>
        </div>
      )}
    </div>
  );
}
