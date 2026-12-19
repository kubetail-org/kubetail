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

// The Settings dialog's Monitoring tab: what monitoring watches, automatic triage,
// and a switch per target. A switch draws the watch's `enabled`, so a press moves it
// only once the target's `Modified` arrives, and a change in another window moves it
// too. Rows that share a label each add their cluster's kube context.
import { Button } from '@kubetail/ui/elements/button';
import { Switch } from '@kubetail/ui/elements/switch';

import { MonitorTargetStatus } from '@/components/monitoring/target-status';
import { VisibleText } from '@/components/primitives/visible-text';
import { useClusters } from '@/lib/clusters';
import { snapshotState } from '@/lib/graphql/use-folded-subscription';
import type { SubscriptionPhase } from '@/lib/graphql/use-folded-subscription';
import {
  MAX_AUTOMATIC_TRIAGES_PER_HOUR,
  type MonitoringTriageModel,
  type MonitorTarget,
  useIncidents,
  useMonitoringTriageModel,
  useMonitoringTriageModelOff,
  useMonitorSignals,
  useMonitorTargetEnabledSet,
  useMonitorTargets,
} from '@/lib/incidents';
import { modelOf, useModels } from '@/lib/models';
import { visibleTitle } from '@/lib/visible-text';

import { Intro } from './group';

const list = new Intl.ListFormat('en', { type: 'conjunction' });

export function MonitoringSettings() {
  const targets = useMonitorTargets();
  const { whole, phase, listPhase } = useIncidents();
  const signals = useMonitorSignals();
  const { changing, errors, set } = useMonitorTargetEnabledSet();
  const { clusters } = useClusters();
  const { setting: triageModel, live: triageModelLive } = useMonitoringTriageModel();
  // Nothing before the Bookmarks: a half-listed set must not read as the whole.
  if (targets === null) {
    if (snapshotState(listPhase) === 'failed') {
      return <p className="text-sm text-muted-foreground">The targets could not be loaded.</p>;
    }
    return null;
  }

  const labels = [...signals.values()].map((s) => s.label);
  const watched = labels.length > 0 ? `: ${list.format(labels)}` : ' failures';
  const labelCounts = new Map<string, number>();
  for (const t of targets) labelCounts.set(t.label, (labelCounts.get(t.label) ?? 0) + 1);
  const contextOf = (target: MonitorTarget) =>
    clusters?.find((c) => c.id === target.clusterID)?.spec.source.kubeconfig?.context;
  return (
    <Intro
      lede={`While Kubetail is running, the tray included, it watches each enabled target for${watched}. A quit app watches nothing.`}
    >
      {triageModel !== undefined && <AutomaticTriage setting={triageModel} live={triageModelLive} />}
      {targets.length > 0 ? (
        <ul className="divide-y rounded-lg border">
          {targets.map((target) => (
            <TargetRow
              key={target.id}
              target={target}
              context={labelCounts.get(target.label)! > 1 ? contextOf(target) : undefined}
              busy={changing.has(target.id)}
              error={errors.get(target.id)}
              onSwitch={(enabled) => void set(target.id, enabled)}
            />
          ))}
        </ul>
      ) : (
        <p className="text-sm text-muted-foreground">{emptyText(whole, phase)}</p>
      )}
    </Intro>
  );
}

// What an empty list says: no targets only once the list is whole, since the clusters'
// targets are missing while no clusters snapshot is held.
function emptyText(whole: boolean, phase: SubscriptionPhase): string {
  if (whole) return 'No targets to watch.';
  return snapshotState(phase) === 'failed' ? 'The clusters could not be loaded.' : 'Loading…';
}

// The automatic triage setting as the watch holds it, and the way to turn it off. It
// is turned on beside an incident's Triage with AI, where a model is picked. A setting
// held through a reconnect may name a model another window has since replaced, so
// Turn off waits for a live one.
function AutomaticTriage({ setting, live }: { setting: MonitoringTriageModel | null; live: boolean }) {
  const { sending, error, turnOff } = useMonitoringTriageModelOff();
  return (
    <section aria-label="Automatic triage" className="flex flex-col gap-2 rounded-lg border px-4 py-3">
      <div className="flex items-center gap-4">
        <div className="flex min-w-0 flex-1 flex-col gap-0.5">
          <span className="text-sm text-popover-foreground">Automatic triage</span>
          <span className="text-xs text-muted-foreground">
            {setting ? (
              <>
                Each new incident is triaged with <TriageModelName model={setting} />.
              </>
            ) : (
              'Off. Turn it on beside an incident’s Triage with AI.'
            )}
          </span>
        </div>
        {setting && (
          <Button type="button" variant="outline" size="sm" disabled={sending || !live} onClick={() => void turnOff()}>
            Turn off
          </Button>
        )}
      </div>
      <p className="text-xs text-muted-foreground">
        It spends model calls while nobody is watching. At most {MAX_AUTOMATIC_TRIAGES_PER_HOUR} triages start per
        target per hour; an incident past that alerts untriaged.
      </p>
      {error && (
        <p role="alert" className="text-xs text-destructive">
          <VisibleText text={error} />
        </p>
      )}
    </section>
  );
}

// A model by its catalog label, else its id as Local-Server holds it.
function TriageModelName({ model }: { model: MonitoringTriageModel }) {
  const { models } = useModels();
  const listed = modelOf(models, { providerID: model.providerID, id: model.modelID });
  return (
    <>
      <VisibleText text={listed?.label ?? model.modelID} />
      {model.effort && (
        <>
          , effort <VisibleText text={model.effort} />
        </>
      )}
    </>
  );
}

function TargetRow({
  target,
  context,
  busy,
  error,
  onSwitch,
}: {
  target: MonitorTarget;
  context: string | undefined;
  busy: boolean;
  error: string | undefined;
  onSwitch: (enabled: boolean) => void;
}) {
  return (
    <li className="flex items-center gap-4 px-4 py-3">
      <div className="flex min-w-0 flex-1 flex-col gap-0.5">
        <span className="truncate text-sm text-popover-foreground">
          <VisibleText text={target.label} />
        </span>
        {context && (
          <span className="truncate text-xs text-muted-foreground">
            <VisibleText text={context} />
          </span>
        )}
        {/* Off is the switch's to say; the status line's own off line would link back here. */}
        {target.enabled && <MonitorTargetStatus target={target} />}
        {error && (
          <p role="alert" className="text-xs text-destructive">
            <VisibleText text={error} />
          </p>
        )}
      </div>
      <Switch
        aria-label={visibleTitle(context ? `${target.label} (${context})` : target.label)}
        checked={target.enabled}
        disabled={busy}
        onCheckedChange={onSwitch}
      />
    </li>
  );
}
