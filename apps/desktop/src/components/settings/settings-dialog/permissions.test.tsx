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

// Five seams: the sandbox query, the clusters watch, the cloud platforms
// offered, the settings watch, and urql, whose rule list answers from state,
// with its own reexecute, and whose mutations are one mock, told apart by the
// operation they send.
const {
  sandboxState,
  clustersState,
  settingsState,
  watchErrorState,
  mutateMock,
  queryArgs,
  reopenMock,
  watchConnectedState,
  ruleListState,
  ruleListErrorState,
  ruleListAnsweredFor,
  ruleListFetchingState,
  ruleListReexecuteMock,
  platformsState,
} = vi.hoisted(() => {
  const sandbox: { current: { available: boolean | undefined } } = { current: { available: true } };
  const watchError: { current: unknown } = { current: undefined };
  const ruleListError: { current: unknown } = { current: undefined };
  const clusters: { current: unknown[] | null; authoritative: boolean } = { current: null, authoritative: true };
  const settingsValue: { current: unknown } = { current: undefined };
  const args: unknown[] = [];
  return {
    sandboxState: sandbox,
    clustersState: clusters,
    settingsState: settingsValue,
    watchErrorState: watchError,
    mutateMock: vi.fn(),
    queryArgs: args,
    reopenMock: vi.fn(),
    watchConnectedState: { current: true },
    ruleListState: { current: undefined as unknown[] | undefined },
    ruleListErrorState: ruleListError,
    ruleListAnsweredFor: { current: undefined as string | undefined },
    ruleListFetchingState: { current: false },
    ruleListReexecuteMock: vi.fn(),
    platformsState: { current: [] as { target: string; enabled: boolean }[] | undefined },
  };
});
vi.mock('@/lib/sandbox', () => ({ useSandbox: () => ({ ...sandboxState.current, failed: false, retry: () => {} }) }));
vi.mock('@/lib/sandbox-cloud-access', () => ({
  useSandboxCloudAccess: () => ({ platforms: platformsState.current, readFailed: false }),
}));
vi.mock('@/lib/clusters', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/clusters')>()),
  useClusters: () => ({
    clusters: clustersState.current,
    phase: clustersState.current === null ? 'connecting' : 'live',
    authoritative: clustersState.current !== null && clustersState.authoritative,
  }),
}));
vi.mock('@/lib/graphql/use-folded-subscription', () => ({
  perFrame: () => () => undefined,
  useFoldedSubscription: () => {
    let phase = 'live';
    if (settingsState.current === undefined) phase = 'connecting';
    else if (!watchConnectedState.current) phase = 'reconnecting';
    return {
      data: settingsState.current,
      connected: watchConnectedState.current,
      error: watchErrorState.current,
      phase,
      reopen: reopenMock,
    };
  },
}));
vi.mock('urql', () => ({
  useQuery: (args: { variables?: { clusterID: string }; pause?: boolean }) => {
    queryArgs.push(args);
    if (args.pause) return [{}, ruleListReexecuteMock];
    const data = ruleListState.current && { permissionRuleList: ruleListState.current };
    // urql answers with the operation it last sent, which can name another cluster.
    const clusterID = ruleListAnsweredFor.current ?? args.variables!.clusterID;
    const operation = { variables: { clusterID } };
    return [
      { data, error: ruleListErrorState.current, operation, fetching: ruleListFetchingState.current },
      ruleListReexecuteMock,
    ];
  },
  useMutation: (doc: unknown) => {
    const name = /permission[A-Za-z]*/.exec(JSON.stringify(doc))![0];
    return [{}, (vars: unknown) => mutateMock(name, vars)];
  },
}));

// The dialog host, naming the cluster Settings was opened on (a chat's Context panel).
const host = vi.hoisted(() => ({ settingsClusterId: null as string | null }));
vi.mock('@/lib/dialog', () => ({ useDialogHost: () => host }));

const { PermissionSettings } = await import('./permissions');

const allow = {
  id: 'r1',
  line: 'Allow writes in dev-eks / team-a',
  effect: 'Allow',
  accessLevel: 'Write',
  principal: null,
  target: 'Kubernetes',
  scope: 'c1/team-a',
  service: '*',
  operation: '*',
  resource: '*',
};

// A Kubernetes account of cluster id, as Local-Server lists it.
const clusterMode = (
  id: string,
  mode: string,
  source: string,
): { account: string; name: string; clusterID: string | null; mode: string; source: string } => ({
  account: id,
  name: id,
  clusterID: id,
  mode,
  source,
});

function settings(
  over: Record<string, unknown> = {},
  clusterModes = [clusterMode('c1', 'Manual', 'Default'), clusterMode('c2', 'ReadOnly', 'Entry')],
) {
  return {
    targets: [
      { target: 'Kubernetes', defaultMode: 'Manual', accounts: clusterModes },
      {
        target: 'AWS',
        defaultMode: 'ReadOnly',
        accounts: [{ account: '123456789012', name: '123456789012', clusterID: null, mode: 'Auto', source: 'Entry' }],
      },
      { target: 'GitHub', defaultMode: 'Manual', accounts: [] },
    ],
    rules: [allow],
    alwaysAsks: ['Deleting a namespace'],
    accessControl: ['Any change to roles'],
    ...over,
  };
}

// A record of the clusters watch, named name or, with none, by its context,
// and with the server its kubeconfig entry names, if any.
const cluster = (id: string, context: string, name: string | null = null, server: string | null = null) => ({
  id,
  spec: { name, source: { kubeconfig: { context } } },
  status: { source: { kubeconfig: server ? { cluster: { entry: { server } } } : null } },
});

const row = (context: string) => screen.getByRole('listitem', { name: context });
const rules = () => screen.getByRole('group', { name: 'Rules' });
const actions = () => within(rules()).getByRole('button', { name: `Actions for ${allow.line}` });

beforeEach(() => {
  host.settingsClusterId = null;
  vi.clearAllMocks();
  queryArgs.length = 0;
  sandboxState.current = { available: true };
  platformsState.current = [
    { target: 'AWS', enabled: true },
    { target: 'GCP', enabled: false },
  ];
  settingsState.current = settings();
  watchErrorState.current = undefined;
  watchConnectedState.current = true;
  ruleListState.current = undefined;
  ruleListErrorState.current = undefined;
  ruleListAnsweredFor.current = undefined;
  ruleListFetchingState.current = false;
  clustersState.current = [cluster('c1', 'dev-eks'), cluster('c2', 'prod-eu', 'Production')];
  clustersState.authoritative = true;
  mutateMock.mockResolvedValue({ data: {} });
});

describe('PermissionSettings', () => {
  it('says why nothing applies on a machine with no sandbox', () => {
    sandboxState.current = { available: false };
    render(<PermissionSettings />);
    expect(
      screen.getByText(
        'This machine has no sandbox, so every command asks before it runs. Modes and rules apply only to sandboxed commands.',
      ),
    ).toBeInTheDocument();
    expect(screen.queryByRole('group')).toBeNull();
  });

  it('draws nothing until the sandbox query answers', () => {
    sandboxState.current = { available: undefined };
    const { container } = render(<PermissionSettings />);
    expect(container).toBeEmptyDOMElement();
  });

  it('sets the default mode, and says what a mode governs', async () => {
    const user = userEvent.setup();
    render(<PermissionSettings />);

    expect(
      screen.getByText(
        'Modes and rules decide what sandboxed commands may change. A chat switched outside the sandbox asks for every command.',
      ),
    ).toBeInTheDocument();
    expect(screen.getByRole('tab', { name: 'Manual', selected: true })).toBeInTheDocument();
    const card = screen.getByRole('group', { name: 'Default mode' });
    expect(card).toHaveTextContent('Normal reads are allowed without asking. Secrets and changes require permission.');
    expect(card).not.toHaveTextContent(
      'Normal reads are allowed without asking. Secrets require permission. Changes are always refused.',
    );
    expect(
      within(screen.getByRole('tablist', { name: 'Default mode' }))
        .getAllByRole('tab')
        .map((t) => t.textContent),
    ).toEqual(['Read-only', 'Manual', 'Auto', 'Custom']);
    await user.click(screen.getByRole('tab', { name: 'Read-only' }));
    expect(mutateMock).toHaveBeenCalledWith('permissionDefaultModeSet', { target: 'Kubernetes', mode: 'ReadOnly' });
  });

  it('offers Auto and Custom as coming soon, and sends nothing for them', async () => {
    const user = userEvent.setup();
    render(<PermissionSettings />);
    const tabs = [screen.getByRole('tab', { name: 'Auto' }), screen.getByRole('tab', { name: 'Custom' })];
    for (const tab of tabs) {
      expect(tab).toHaveAttribute('aria-disabled', 'true');
      expect(tab).toHaveAccessibleDescription('Coming soon');
    }
    await user.click(tabs[0]);
    await user.click(tabs[1]);
    expect(mutateMock).not.toHaveBeenCalled();
    expect(screen.getByRole('tab', { name: 'Manual', selected: true })).toBeInTheDocument();
  });

  it('draws a stored default Auto as chosen, and leaves it for Manual', async () => {
    const user = userEvent.setup();
    const answer = settings();
    settingsState.current = {
      ...answer,
      targets: answer.targets.map((t) => (t.target === 'Kubernetes' ? { ...t, defaultMode: 'Auto' } : t)),
    };
    render(<PermissionSettings />);
    const auto = screen.getByRole('tab', { name: 'Auto', selected: true });
    expect(auto).not.toHaveAttribute('aria-disabled', 'true');
    expect(auto).not.toHaveAccessibleDescription();
    expect(screen.getByRole('tab', { name: 'Custom' })).toHaveAccessibleDescription('Coming soon');
    // Auto has no description yet.
    expect(screen.getByRole('group', { name: 'Default mode' })).not.toHaveTextContent('without asking');
    expect(mutateMock).not.toHaveBeenCalled();
    await user.click(screen.getByRole('tab', { name: 'Manual' }));
    expect(mutateMock).toHaveBeenCalledWith('permissionDefaultModeSet', { target: 'Kubernetes', mode: 'Manual' });
  });

  it("draws each cluster's mode by its name off the clusters watch, and where it comes from", () => {
    render(<PermissionSettings />);
    expect(screen.getByRole('group', { name: 'Clusters' })).toHaveTextContent(
      'A cluster follows the default mode unless you set one for it.',
    );
    expect(row('dev-eks')).toHaveTextContent('Default mode');
    expect(row('Production (prod-eu)')).toHaveTextContent('Set for this cluster');
    expect(within(row('Production (prod-eu)')).getByRole('combobox')).toHaveValue('ReadOnly');
  });

  // The default mode and the rules need no cluster's name, so they draw while
  // the clusters watch reconnects.
  it('draws a mode only once the clusters watch delivers its cluster', () => {
    clustersState.current = null;
    const { unmount } = render(<PermissionSettings />);
    expect(screen.getByRole('tab', { name: 'Manual', selected: true })).toBeInTheDocument();
    expect(rules()).toHaveTextContent(allow.line);
    expect(within(screen.getByRole('group', { name: 'Clusters' })).queryAllByRole('listitem')).toHaveLength(0);
    unmount();

    clustersState.current = [cluster('c2', 'prod-eu', 'Production')];
    render(<PermissionSettings />);
    expect(within(screen.getByRole('group', { name: 'Clusters' })).getAllByRole('listitem')).toHaveLength(1);
  });

  // Display names are the user's and need not be unique.
  it('names each cluster by its context too, so two of one name are told apart', async () => {
    const user = userEvent.setup();
    clustersState.current = [cluster('c1', 'prod-a', 'Prod'), cluster('c2', 'prod-b', 'Prod')];
    render(<PermissionSettings />);
    expect(row('Prod (prod-a)')).toHaveTextContent('prod-a · Default mode');
    await user.selectOptions(screen.getByRole('combobox', { name: 'Mode of Prod (prod-b)' }), 'ReadOnly');
    expect(mutateMock).toHaveBeenCalledWith('permissionModeSet', {
      target: 'Kubernetes',
      account: 'c2',
      mode: 'ReadOnly',
    });
  });

  // Two kubeconfig files can each supply a context of one name.
  it('adds the server to the labels of two clusters of one context, and to nothing else', async () => {
    const user = userEvent.setup();
    clustersState.current = [
      cluster('c1', 'dev-eks', null, 'https://a.example:6443'),
      cluster('c2', 'prod-eu', 'Production', 'https://c.example:6443'),
      cluster('c3', 'dev-eks', null, 'https://b.example:6443'),
    ];
    settingsState.current = settings({}, [
      clusterMode('c1', 'Manual', 'Default'),
      clusterMode('c2', 'ReadOnly', 'Entry'),
      clusterMode('c3', 'Manual', 'Default'),
    ]);
    render(<PermissionSettings />);
    const labels = ['dev-eks (https://a.example:6443)', 'Production (prod-eu)', 'dev-eks (https://b.example:6443)'];

    expect(
      within(screen.getByRole('combobox', { name: 'Showing' }))
        .getAllByRole('option')
        .map((o) => o.textContent),
    ).toEqual(['All clusters', ...labels]);
    expect(row(labels[2])).toHaveTextContent('https://b.example:6443 · Default mode');
    await user.selectOptions(screen.getByRole('combobox', { name: `Mode of ${labels[2]}` }), 'ReadOnly');
    expect(mutateMock).toHaveBeenCalledWith('permissionModeSet', {
      target: 'Kubernetes',
      account: 'c3',
      mode: 'ReadOnly',
    });

    await user.click(screen.getByRole('button', { name: 'Add rule' }));
    expect(
      within(screen.getByLabelText('Cluster'))
        .getAllByRole('option')
        .map((o) => o.textContent),
    ).toEqual(labels);
  });

  it('adds no server to the label of a cluster whose kubeconfig entry is not read', () => {
    clustersState.current = [cluster('c1', 'dev-eks', null, 'https://a.example:6443'), cluster('c2', 'dev-eks')];
    render(<PermissionSettings />);
    expect(
      within(screen.getByRole('combobox', { name: 'Showing' }))
        .getAllByRole('option')
        .map((o) => o.textContent),
    ).toEqual(['All clusters', 'dev-eks (https://a.example:6443)', 'dev-eks']);
  });

  it('says why the permissions could not be read, and asks again', async () => {
    const user = userEvent.setup();
    settingsState.current = undefined;
    watchErrorState.current = { graphQLErrors: [{ message: 'no such table: permission_rules' }] };
    render(<PermissionSettings />);
    expect(screen.getByRole('alert')).toHaveTextContent(
      'Kubetail could not read the permissions: no such table: permission_rules',
    );
    await user.click(screen.getByRole('button', { name: 'Try again' }));
    expect(reopenMock).toHaveBeenCalledOnce();
  });

  // The form stays, so a draft survives, and the alert says it can be old.
  it('says the settings shown may be out of date while they cannot be read', async () => {
    const user = userEvent.setup();
    watchConnectedState.current = false;
    watchErrorState.current = { graphQLErrors: [], message: 'connection closed' };
    render(<PermissionSettings />);
    expect(screen.getByRole('alert')).toHaveTextContent(
      'Kubetail could not read the permissions, so what is shown may be out of date: connection closed',
    );
    expect(rules()).toHaveTextContent(allow.line);
    await user.click(screen.getByRole('button', { name: 'Try again' }));
    expect(reopenMock).toHaveBeenCalledOnce();
  });

  // A reconnect, or Try again, ends the error before the next frame lands.
  it('says the settings shown may be out of date until the next frame lands', () => {
    watchConnectedState.current = false;
    render(<PermissionSettings />);
    expect(screen.getByRole('status')).toHaveTextContent(
      'Reading the permissions again, so what is shown may be out of date.',
    );
    expect(rules()).toHaveTextContent(allow.line);
  });

  it('draws nothing while the permissions are read', () => {
    settingsState.current = undefined;
    const { container } = render(<PermissionSettings />);
    expect(container).toBeEmptyDOMElement();
  });

  // An edit that took, whose answer could not be read, is taken: the form
  // closes, and the pane says what happened.
  it('closes the form when an edit took though its answer could not be read', async () => {
    const user = userEvent.setup();
    mutateMock.mockResolvedValue({
      error: {
        graphQLErrors: [
          {
            message: 'The change was saved, but Kubetail could not read the settings back.',
            extensions: { code: 'KUBETAIL_SAVED_UNREAD' },
          },
        ],
      },
    });
    render(<PermissionSettings />);

    await user.click(actions());
    await user.click(await screen.findByRole('menuitem', { name: 'Edit' }));
    await user.type(screen.getByLabelText('Verb'), 'patch');
    await user.click(screen.getByRole('button', { name: 'Save' }));
    expect(mutateMock).toHaveBeenCalledWith('permissionRuleUpdate', expect.objectContaining({ id: 'r1' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('The change was saved');
    expect(screen.queryByRole('form', { name: 'Edit rule' })).toBeNull();
  });

  it("sets and clears a cluster's mode by its id", async () => {
    const user = userEvent.setup();
    render(<PermissionSettings />);

    await user.selectOptions(within(row('dev-eks')).getByRole('combobox'), 'ReadOnly');
    expect(mutateMock).toHaveBeenCalledWith('permissionModeSet', {
      target: 'Kubernetes',
      account: 'c1',
      mode: 'ReadOnly',
    });
    await user.click(within(row('Production (prod-eu)')).getByRole('button', { name: 'Clear' }));
    expect(mutateMock).toHaveBeenCalledWith('permissionModeClear', { target: 'Kubernetes', account: 'c2' });
  });

  it('labels every select Read-only, Manual and Auto, and offers Auto disabled unless it is stored', () => {
    render(<PermissionSettings />);
    const selects: [HTMLElement, boolean][] = [
      [within(row('dev-eks')).getByRole('combobox'), true],
      [screen.getByRole('combobox', { name: 'Default mode of AWS' }), true],
      [screen.getByRole('combobox', { name: 'Mode of 123456789012' }), false],
      [within(screen.getByRole('form', { name: 'Add an account to AWS' })).getByLabelText('Mode'), true],
    ];
    for (const [select, autoDisabled] of selects) {
      const options = within(select).getAllByRole<HTMLOptionElement>('option');
      expect(options.map((o) => [o.textContent, o.disabled])).toEqual([
        ['Read-only', false],
        ['Manual', false],
        ['Auto', autoDisabled],
      ]);
    }
  });

  // A mode set here reaches no existing chat.
  it('says its modes are defaults for new chats', () => {
    const line = 'The mode new chats on this cluster start with.';
    render(<PermissionSettings />);
    expect(screen.getByRole('group', { name: 'Default mode' })).toHaveTextContent(line);
    for (const name of ['dev-eks', 'Production (prod-eu)']) {
      expect(within(row(name)).getByRole('combobox')).toHaveAccessibleDescription(line);
    }
  });

  it('offers Clear for a mode of its own alone', () => {
    render(<PermissionSettings />);
    expect(within(row('dev-eks')).queryByRole('button', { name: 'Clear' })).toBeNull();
  });

  it("spells the cluster's name out", () => {
    clustersState.current = [cluster('c1', 'prod\u202Eue')];
    settingsState.current = settings({}, [clusterMode('c1', 'Manual', 'Default')]);
    render(<PermissionSettings />);

    const marks = row('prod\u202Eue').querySelectorAll('mark');
    expect(marks).toHaveLength(1);
    expect(marks[0]).toHaveTextContent('\\u{202E}');
  });

  // While a cluster is picked the pane draws the list Local-Server answers for
  // it, which can hold a rule the settings were read before.
  it('shows the rules that can apply to the cluster picked, and every rule on All clusters', async () => {
    const user = userEvent.setup();
    const deny = { ...allow, id: 'r2', line: 'Deny writes in prod-eu', effect: 'Deny', scope: 'c2' };
    ruleListState.current = [deny];
    render(<PermissionSettings />);
    const showing = screen.getByRole('combobox', { name: 'Showing' });
    expect(showing).toHaveValue('');
    expect(
      within(showing)
        .getAllByRole('option')
        .map((o) => o.textContent),
    ).toEqual(['All clusters', 'dev-eks', 'Production (prod-eu)']);
    expect(rules()).toHaveTextContent(allow.line);
    expect(rules()).not.toHaveTextContent(deny.line);

    await user.selectOptions(showing, 'c2');
    expect(queryArgs.at(-1)).toMatchObject({ variables: { clusterID: 'c2' }, pause: false });
    expect(rules()).not.toHaveTextContent(allow.line);
    expect(rules()).toHaveTextContent(deny.line);

    await user.selectOptions(showing, '');
    expect(rules()).toHaveTextContent(allow.line);
  });

  it('opens on the cluster the dialog was opened on', () => {
    host.settingsClusterId = 'c2';
    render(<PermissionSettings />);
    expect(screen.getByRole('combobox', { name: 'Showing' })).toHaveValue('c2');
    expect(queryArgs.at(-1)).toMatchObject({ variables: { clusterID: 'c2' }, pause: false });
  });

  it("asks for no cluster's rules while it shows every rule", () => {
    render(<PermissionSettings />);
    expect(queryArgs.at(-1)).toMatchObject({ pause: true });
  });

  // Nothing is said of a cluster's rules before its list is read.
  it("says nothing of the cluster's rules until they are read", async () => {
    const user = userEvent.setup();
    render(<PermissionSettings />);
    await user.selectOptions(screen.getByRole('combobox', { name: 'Showing' }), 'c2');
    expect(rules()).not.toHaveTextContent(allow.line);
    expect(rules()).not.toHaveTextContent('No rules');
  });

  it("says why the cluster's rules could not be read, and nothing of them", async () => {
    const user = userEvent.setup();
    ruleListState.current = [];
    ruleListErrorState.current = { graphQLErrors: [{ message: 'no such table: permission_rules' }] };
    render(<PermissionSettings />);
    await user.selectOptions(screen.getByRole('combobox', { name: 'Showing' }), 'c2');
    expect(screen.getByRole('alert')).toHaveTextContent(
      'Kubetail could not read the rules of this cluster: no such table: permission_rules',
    );
    expect(rules()).not.toHaveTextContent('No rules');

    await user.click(within(screen.getByRole('alert')).getByRole('button', { name: 'Try again' }));
    expect(ruleListReexecuteMock).toHaveBeenCalledWith({ requestPolicy: 'network-only' });
  });

  // Until the picked cluster's answer arrives, the last cluster's answer and
  // its error stand for nothing.
  it("draws no rule and no error from another cluster's answer", async () => {
    const user = userEvent.setup();
    ruleListState.current = [allow];
    ruleListErrorState.current = { graphQLErrors: [{ message: 'no such table: permission_rules' }] };
    ruleListAnsweredFor.current = 'c1';
    render(<PermissionSettings />);
    await user.selectOptions(screen.getByRole('combobox', { name: 'Showing' }), 'c2');
    expect(rules()).not.toHaveTextContent(allow.line);
    expect(screen.queryByRole('alert')).toBeNull();
  });

  // The pane re-renders on its own state alone: a refusal, each new, stands in
  // for the clusters watch's frame.
  let nudges = 0;
  const nudge = async (user: ReturnType<typeof userEvent.setup>) => {
    const message = `refused ${++nudges}`;
    mutateMock.mockResolvedValueOnce({ error: { graphQLErrors: [{ message }] } });
    await user.click(screen.getByRole('tab', { name: 'Read-only' }));
    await screen.findByText(message);
  };

  // A change of the settings reads the list again, and the one held can be
  // older than it.
  it('says the cluster has no rules only once its list is read', async () => {
    const user = userEvent.setup();
    ruleListState.current = [];
    ruleListFetchingState.current = true;
    const view = render(<PermissionSettings />);
    await user.selectOptions(screen.getByRole('combobox', { name: 'Showing' }), 'c2');
    expect(rules()).not.toHaveTextContent('No rules');
    expect(screen.getByRole('status')).toHaveTextContent(
      "Reading this cluster's rules again, so what is shown may be out of date.",
    );

    ruleListFetchingState.current = false;
    view.rerender(<PermissionSettings />);
    await nudge(user);
    expect(rules()).toHaveTextContent('No rules can apply to this cluster.');
    expect(screen.queryByRole('status')).toBeNull();
  });

  // A cluster the filter no longer offers has no rules to show.
  it('shows every rule once the cluster picked leaves the clusters watch', async () => {
    const user = userEvent.setup();
    ruleListState.current = [];
    render(<PermissionSettings />);
    await user.selectOptions(screen.getByRole('combobox', { name: 'Showing' }), 'c2');
    expect(rules()).not.toHaveTextContent(allow.line);
    expect(rules()).toHaveTextContent('No rules can apply to this cluster.');

    clustersState.current = [cluster('c1', 'dev-eks')];
    await nudge(user);
    expect(screen.getByRole('combobox', { name: 'Showing' })).toHaveValue('');
    expect(rules()).toHaveTextContent(allow.line);
  });

  // A list that is not authoritative lacks what it has yet to read, which says nothing
  // of the cluster picked.
  it('keeps the cluster picked while the clusters list cannot say it is gone', async () => {
    const user = userEvent.setup();
    ruleListState.current = [];
    const whole = clustersState.current;
    render(<PermissionSettings />);
    await user.selectOptions(screen.getByRole('combobox', { name: 'Showing' }), 'c2');

    clustersState.current = [cluster('c1', 'dev-eks')];
    clustersState.authoritative = false;
    await nudge(user);
    expect(queryArgs.at(-1)).toMatchObject({ variables: { clusterID: 'c2' }, pause: false });

    clustersState.current = whole;
    clustersState.authoritative = true;
    await nudge(user);
    expect(screen.getByRole('combobox', { name: 'Showing' })).toHaveValue('c2');
  });

  // The settings list a cluster only once read again; the filter need not wait.
  it('offers a cluster the watch learns before the settings list it', () => {
    clustersState.current = [...clustersState.current!, cluster('c3', 'staging')];
    render(<PermissionSettings />);
    expect(
      within(screen.getByRole('combobox', { name: 'Showing' }))
        .getAllByRole('option')
        .map((o) => o.textContent),
    ).toEqual(['All clusters', 'dev-eks', 'Production (prod-eu)', 'staging']);
  });

  // Rules read again can differ from those held, so their absence waits.
  it('says there are no rules only once they are read', () => {
    settingsState.current = settings({ rules: [] });
    watchConnectedState.current = false;
    const { unmount } = render(<PermissionSettings />);
    expect(rules()).not.toHaveTextContent('No rules');
    unmount();

    watchConnectedState.current = true;
    render(<PermissionSettings />);
    expect(rules()).toHaveTextContent('No rules yet.');
  });

  it('lists what always asks, and what asks unless a namespace rule allows it, behind the Default mode info', async () => {
    const user = userEvent.setup();
    render(<PermissionSettings />);
    await user.click(screen.getByRole('button', { name: 'What modes and rules cannot change' }));
    const popup = await screen.findByRole('dialog');
    expect(within(popup).getByRole('region', { name: 'Always asks, in every mode' })).toHaveTextContent(
      'Deleting a namespace',
    );
    expect(
      within(popup).getByRole('region', { name: 'Asks unless a rule inside a namespace allows it' }),
    ).toHaveTextContent('Any change to roles');
  });

  // A cloud platform's section shows its default mode, each account with its
  // own, and a form adding one by id; one switched off says so.
  it("draws an offered cloud platform's modes, and adds an account by id", async () => {
    const user = userEvent.setup();
    render(<PermissionSettings />);
    expect(screen.getByRole('group', { name: 'GitHub' })).toHaveTextContent(
      'Off: sandboxed commands do not reach GitHub.',
    );
    const aws = screen.getByRole('group', { name: 'AWS' });
    expect(within(aws).getByRole('combobox', { name: 'Default mode of AWS' })).toHaveValue('ReadOnly');
    expect(within(aws).getByRole('combobox', { name: 'Mode of 123456789012' })).toHaveValue('Auto');

    await user.selectOptions(within(aws).getByRole('combobox', { name: 'Default mode of AWS' }), 'Manual');
    expect(mutateMock).toHaveBeenCalledWith('permissionDefaultModeSet', { target: 'AWS', mode: 'Manual' });
    await user.click(within(aws).getByRole('button', { name: 'Clear' }));
    expect(mutateMock).toHaveBeenCalledWith('permissionModeClear', { target: 'AWS', account: '123456789012' });

    const form = within(aws).getByRole('form', { name: 'Add an account to AWS' });
    expect(within(form).getByRole('button', { name: 'Add account' })).toBeDisabled();
    expect(within(form).getByLabelText('Mode')).toHaveValue('Manual');
    await user.type(within(form).getByLabelText('Account'), ' 210987654321 ');
    await user.selectOptions(within(form).getByLabelText('Mode'), 'ReadOnly');
    await user.click(within(form).getByRole('button', { name: 'Add account' }));
    expect(mutateMock).toHaveBeenCalledWith('permissionModeSet', {
      target: 'AWS',
      account: '210987654321',
      mode: 'ReadOnly',
    });
    expect(within(form).getByLabelText('Account')).toHaveValue('');
  });

  it("sets an account's own mode, and keeps an account the server refused", async () => {
    const user = userEvent.setup();
    render(<PermissionSettings />);
    const aws = screen.getByRole('group', { name: 'AWS' });
    const select = within(aws).getByRole('combobox', { name: 'Mode of 123456789012' });
    // A stored Auto is the select's value, and is left like any mode.
    expect(select).toHaveDisplayValue('Auto');
    await user.selectOptions(select, 'ReadOnly');
    expect(mutateMock).toHaveBeenCalledWith('permissionModeSet', {
      target: 'AWS',
      account: '123456789012',
      mode: 'ReadOnly',
    });

    mutateMock.mockResolvedValue({ error: { graphQLErrors: [{ message: 'an account is one name' }] } });
    const form = within(aws).getByRole('form', { name: 'Add an account to AWS' });
    await user.type(within(form).getByLabelText('Account'), 'a/b');
    await user.click(within(form).getByRole('button', { name: 'Add account' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('an account is one name');
    expect(within(form).getByLabelText('Account')).toHaveValue('a/b');
  });

  // Local-Server always lists Kubernetes, and each of its accounts names a
  // cluster; an answer that does not still draws, with no cluster row.
  it('draws no cluster for an answer naming no Kubernetes account', () => {
    settingsState.current = settings({}, [
      { account: 'x', name: 'x', clusterID: null, mode: 'Manual', source: 'Default' },
    ]);
    const { unmount } = render(<PermissionSettings />);
    expect(screen.queryByRole('listitem', { name: 'x' })).toBeNull();
    unmount();
    const answer = settings();
    settingsState.current = { ...answer, targets: answer.targets.filter((t) => t.target !== 'Kubernetes') };
    render(<PermissionSettings />);
    expect(screen.getByRole('group', { name: 'AWS' })).toBeInTheDocument();
  });

  // A platform switched off can be set up before a run reaches it, and a rule
  // for it opens with its target.
  it('shows a cloud platform switched off, and says so', async () => {
    const user = userEvent.setup();
    platformsState.current = [{ target: 'AWS', enabled: false }];
    settingsState.current = settings({
      rules: [{ ...allow, line: 'Allow writes in AWS 123456789012', target: 'AWS', scope: '123456789012/**' }],
    });
    render(<PermissionSettings />);
    expect(screen.getByRole('group', { name: 'AWS' })).toHaveTextContent('Off: sandboxed commands do not reach AWS.');
    await user.click(within(rules()).getByRole('button', { name: 'Actions for Allow writes in AWS 123456789012' }));
    await user.click(await screen.findByRole('menuitem', { name: 'Edit' }));
    expect(screen.getByLabelText('Reaches')).toHaveValue('AWS');
  });

  it("says nothing of a platform's switch it could not read", () => {
    platformsState.current = undefined;
    render(<PermissionSettings />);
    expect(screen.getByRole('group', { name: 'AWS' })).not.toHaveTextContent('Off:');
  });

  it("names an offered cloud platform's accounts in the rule form", async () => {
    const user = userEvent.setup();
    render(<PermissionSettings />);
    await user.click(screen.getByRole('button', { name: 'Add rule' }));
    await user.selectOptions(screen.getByLabelText('Reaches'), 'AWS');
    await user.click(screen.getByRole('button', { name: 'Add' }));
    expect(mutateMock).toHaveBeenCalledWith('permissionRuleAdd', {
      input: expect.objectContaining({ target: 'AWS', scope: '123456789012/**' }),
    });
  });

  it('draws the chat grants and what ran without asking as coming soon', () => {
    render(<PermissionSettings />);
    expect(screen.getByRole('group', { name: 'Chat grants' })).toHaveTextContent('Coming soon');
    expect(screen.getByRole('group', { name: 'Ran without asking' })).toHaveTextContent('Coming soon');
  });

  it('draws the rules, and removes one from its menu', async () => {
    const user = userEvent.setup();
    render(<PermissionSettings />);

    expect(rules()).toHaveTextContent('Allow writes in dev-eks / team-a');
    await user.click(actions());
    await user.click(await screen.findByRole('menuitem', { name: 'Remove' }));
    expect(mutateMock).toHaveBeenCalledWith('permissionRuleRemove', { id: 'r1' });
  });

  it('adds a rule on a cluster it names as the Clusters card does', async () => {
    const user = userEvent.setup();
    render(<PermissionSettings />);

    await user.click(screen.getByRole('button', { name: 'Add rule' }));
    await user.selectOptions(screen.getByLabelText('Cluster'), 'Production (prod-eu)');
    await user.type(screen.getByLabelText('Resource'), 'deployments');
    await user.click(screen.getByRole('button', { name: 'Add' }));
    expect(mutateMock).toHaveBeenCalledWith('permissionRuleAdd', {
      input: expect.objectContaining({
        effect: 'Allow',
        accessLevel: 'Write',
        target: 'Kubernetes',
        scope: 'c2/**',
        resource: 'deployments',
      }),
    });
  });

  // urql's cache gives each rule a __typename, which the rule input refuses.
  it('edits a rule by its id, in one mutation', async () => {
    const user = userEvent.setup();
    settingsState.current = settings({ rules: [{ __typename: 'PermissionRule', ...allow }] });
    render(<PermissionSettings />);

    await user.click(actions());
    await user.click(await screen.findByRole('menuitem', { name: 'Edit' }));
    await user.type(screen.getByLabelText('Verb'), 'patch');
    await user.click(screen.getByRole('button', { name: 'Save' }));
    expect(mutateMock.mock.calls).toEqual([
      [
        'permissionRuleUpdate',
        {
          id: 'r1',
          input: {
            effect: 'Allow',
            accessLevel: 'Write',
            principal: null,
            target: 'Kubernetes',
            scope: 'c1/team-a',
            service: '*',
            operation: 'patch',
            resource: '*',
          },
        },
      ],
    ]);
  });

  it('keeps the rule when an edit is refused, and says why', async () => {
    const user = userEvent.setup();
    mutateMock.mockResolvedValue({ error: { graphQLErrors: [{ message: 'rules: a destructive rule cannot allow' }] } });
    render(<PermissionSettings />);

    await user.click(actions());
    await user.click(await screen.findByRole('menuitem', { name: 'Edit' }));
    await user.type(screen.getByLabelText('Verb'), 'patch');
    await user.click(screen.getByRole('button', { name: 'Save' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('rules: a destructive rule cannot allow');
    expect(screen.getByRole('form', { name: 'Edit rule' })).toBeInTheDocument();
  });

  it('says why a mutation was refused', async () => {
    const user = userEvent.setup();
    mutateMock.mockResolvedValue({
      error: { graphQLErrors: [{ message: 'rules: names a class its provider does not have' }] },
    });
    render(<PermissionSettings />);

    await user.click(screen.getByRole('button', { name: 'Add rule' }));
    await user.click(screen.getByRole('button', { name: 'Add' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('rules: names a class its provider does not have');
  });
});
