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

// The first-launch onboarding: the window's whole content, with no app bar. A short
// splash, a welcome, a preview of the three steps, then the steps themselves:
// connect a model, choose clusters, ask a first question. A blue hero holds a
// picture of the app that each step fills in, over the step's copy and controls and
// a footer: *Skip setup*, the stepper, *Back* and the step's own button. A drag
// band holding the color scheme (and the caption buttons off macOS) lies over the
// hero. Off macOS it registers the app's shortcuts, as the app bar's menu does once
// the app shows.
import { Button } from '@kubetail/ui/elements/button';
import { cn } from '@kubetail/ui/lib/utils';
import { MessageCircle, ScrollText, ShieldCheck } from 'lucide-react';
import { useEffect, useState } from 'react';

import { AppMark } from '@/components/primitives/app-mark';
import { TrafficLightGutter } from '@/components/primitives/traffic-light-gutter';
import { VisibleText } from '@/components/primitives/visible-text';
import { WindowControls } from '@/components/primitives/window-controls';
import { useAppShortcuts } from '@/lib/app-shortcuts';
import { displayName, useClusters } from '@/lib/clusters';
import { useModels } from '@/lib/models';
import { isMacOS } from '@/lib/platform';
import { dismissPopupsOnWindowDrag } from '@/lib/window-drag';

import { ClusterCards } from './cluster-cards';
import { ColorSchemeMenu } from './color-scheme-menu';
import { ProviderTiles } from './provider-tiles';
import { QuestionBox } from './question-box';
import { type SampleScene, SampleWindow } from './sample-window';

type Step = 'splash' | 'welcome' | 'steps' | 'model' | 'clusters' | 'question';

// The three setup steps, in the stepper's order.
const SETUP: Step[] = ['model', 'clusters', 'question'];

/** How the onboarding ended: with a first question, or without. */
export type Finish = { question: string; clusterID: string } | null;

type OnboardingScreenProps = {
  onFinish: (finish: Finish) => void;
  /** How long the splash shows. */
  splashMs?: number;
  /** How long the picture takes to stretch into the app after Ask. */
  expandMs?: number;
};

export function OnboardingScreen({ onFinish, splashMs = 1200, expandMs = 500 }: OnboardingScreenProps) {
  const mac = isMacOS();
  useAppShortcuts(!mac);
  const [step, setStep] = useState<Step>('splash');
  const [question, setQuestion] = useState('');
  const [expanding, setExpanding] = useState<Finish>(null);

  useEffect(() => {
    if (step !== 'splash') return undefined;
    const timer = setTimeout(() => setStep('welcome'), splashMs);
    return () => clearTimeout(timer);
  }, [step, splashMs]);

  useEffect(() => {
    if (!expanding) return undefined;
    const timer = setTimeout(() => onFinish(expanding), expandMs);
    return () => clearTimeout(timer);
  }, [expanding, expandMs, onFinish]);

  // A provider is connected once the catalog serves its models. A catalog held
  // through a reconnect may list a provider since disconnected.
  const { models, live: catalogLive } = useModels();
  const connected = catalogLive && models.length > 0;
  const pick = models.find((m) => m.isDefault) ?? models[0];
  const model =
    connected && pick
      ? { label: pick.label, effort: effortLabel(pick.defaultEffort), provider: pick.provider.label }
      : undefined;

  const { clusters, phase, defaultClusterID } = useClusters();
  const present = clusters?.filter((c) => c.status.source.kubeconfig?.isPresent) ?? null;
  const sample = (present ?? []).map((c) => ({ id: c.id, name: displayName(c), enabled: c.spec.enabled }));
  const fallback = sample.find((c) => c.id === defaultClusterID) ?? sample.find((c) => c.enabled);
  // Naming a cluster in the question asks it there: the omnibox switches to it.
  const named = sample.find((c) => c.enabled && mentions(question, c.name));
  const target = named ?? fallback;

  if (step === 'splash') return <Splash mac={mac} />;

  const setupIndex = SETUP.indexOf(step);
  const ask = () => {
    /* v8 ignore next -- Ask is disabled while no cluster is on */
    if (!target) return;
    const finish = { question: question.trim(), clusterID: target.id };
    if (prefersReducedMotion()) return onFinish(finish);
    setExpanding(finish);
  };

  const scene: SampleScene = step === 'welcome' ? 'welcome' : step;
  let title: React.ReactNode;
  let subtitle: React.ReactNode;
  let controls: React.ReactNode;
  let primary: React.ReactNode;
  switch (step) {
    case 'welcome':
      title = 'Welcome to Kubetail';
      subtitle = 'An AI-native app for your Kubernetes clusters. Ask questions and read live logs in one window.';
      controls = <Highlights />;
      primary = (
        <Button size="sm" onClick={() => setStep('steps')}>
          Get started
        </Button>
      );
      break;
    case 'steps':
      title = 'Set up in three quick steps';
      subtitle = 'Each choice appears in the app as you make it.';
      controls = <StepPills />;
      primary = (
        <Button size="sm" onClick={() => setStep('model')}>
          Let’s go
        </Button>
      );
      break;
    case 'model':
      title = model ? (
        <>
          <VisibleText text={model.provider} /> is connected
        </>
      ) : (
        'Connect a model'
      );
      subtitle = model
        ? 'Change models under the chat box.'
        : 'The assistant reads your logs and cluster state through the model you pick.';
      controls = <ProviderTiles />;
      primary = (
        <Button size="sm" disabled={!connected} onClick={() => setStep('clusters')}>
          Continue
        </Button>
      );
      break;
    case 'clusters':
      title = 'Choose clusters to watch';
      subtitle = 'Found in ~/.kube/config. Kubetail only reads them.';
      controls = <ClusterCards clusters={present} phase={phase} />;
      primary = (
        <Button size="sm" onClick={() => setStep('question')}>
          Continue
        </Button>
      );
      break;
    case 'question':
      title = 'Ask your first question';
      subtitle = target
        ? 'Ask about a cluster by name, or start from a suggestion.'
        : 'No cluster is on. Go back to turn one on, or open the app without a question.';
      controls = (
        <QuestionBox
          question={question}
          onChange={setQuestion}
          onAsk={ask}
          cluster={fallback?.name}
          disabled={!target}
        />
      );
      // With no cluster on, the models set up so far still carry into the app.
      primary = target ? (
        <Button size="sm" disabled={question.trim() === ''} onClick={ask}>
          Ask
        </Button>
      ) : (
        <Button size="sm" onClick={() => onFinish(null)}>
          Open the app
        </Button>
      );
      break;
  }
  const back: Record<Step, Step | null> = {
    splash: null,
    welcome: null,
    steps: 'welcome',
    model: 'steps',
    clusters: 'model',
    question: 'clusters',
  };
  const previous = back[step];

  return (
    <div className="relative flex h-(--app-min-h) flex-col overflow-clip bg-background">
      <Band mac={mac} />
      <div className="relative h-107.5 shrink-0 overflow-clip bg-app-mark-tile">
        <Watermark />
      </div>
      {/* Over the hero, which cuts it off, until Ask: then it stretches over the whole
          screen and becomes the app. */}
      <div
        className={cn(
          'absolute inset-x-0 top-0 overflow-clip transition-[height] ease-in-out motion-reduce:transition-none',
          expanding ? 'z-20 h-full' : 'h-107.5',
        )}
        style={{ transitionDuration: `${expandMs}ms` }}
      >
        <SampleWindow
          scene={scene}
          model={model}
          clusters={sample}
          cluster={step === 'question' ? target?.name : fallback?.name}
          switched={named !== undefined}
          question={question}
          expanded={expanding !== null}
          durationMs={expandMs}
        />
      </div>
      <div
        className={cn(
          'flex min-h-0 flex-1 flex-col transition-opacity motion-reduce:transition-none',
          expanding && 'opacity-0',
        )}
        style={{ transitionDuration: `${expandMs}ms` }}
      >
        <div className="flex min-h-0 flex-1 flex-col items-center overflow-auto px-6 pt-10">
          <h1 className="text-center text-[30px] leading-[1.2] font-semibold tracking-[-0.015em] text-popover-foreground">
            {title}
          </h1>
          <p className="mt-2 w-130 max-w-full text-center text-[15px] leading-normal text-muted-foreground">
            {subtitle}
          </p>
          <div className="mt-5 flex flex-col items-center pb-5">{controls}</div>
        </div>
        <div className="relative flex h-16 shrink-0 items-center px-6 py-4">
          {step === 'welcome' && (
            <Button variant="ghost" size="sm" onClick={() => setStep('model')}>
              Skip intro
            </Button>
          )}
          {step === 'steps' && (
            <Button variant="ghost" size="sm" onClick={() => setStep('welcome')}>
              Back
            </Button>
          )}
          {setupIndex >= 0 && (
            <>
              <Button variant="ghost" size="sm" onClick={() => onFinish(null)}>
                Skip setup
              </Button>
              <Stepper current={setupIndex} />
            </>
          )}
          <div className="ml-auto flex items-center gap-2">
            {setupIndex >= 0 && previous && (
              <Button variant="outline" size="sm" onClick={() => setStep(previous)}>
                Back
              </Button>
            )}
            {primary}
          </div>
        </div>
      </div>
    </div>
  );
}

// The catalog's effort as the model picker words it, `medium` as *Medium*.
function effortLabel(effort: string): string {
  return effort.charAt(0).toUpperCase() + effort.slice(1);
}

// Whether the question names the cluster, as a whole word.
function mentions(question: string, name: string): boolean {
  const at = question.toLowerCase().indexOf(name.toLowerCase());
  if (at < 0) return false;
  const before = question.charAt(at - 1);
  const after = question.charAt(at + name.length);
  return !/[\w-]/.test(before) && !/[\w-]/.test(after);
}

function prefersReducedMotion(): boolean {
  return typeof window.matchMedia === 'function' && window.matchMedia('(prefers-reduced-motion: reduce)').matches;
}

// The app bar's 56px, over the hero, so the macOS traffic lights sit in it. A drag
// closes the color scheme's list, as one from the app bar closes its popups.
function Band({ mac }: { mac: boolean }) {
  return (
    <div
      data-testid="onboarding-band"
      data-tauri-drag-region="deep"
      onPointerDown={dismissPopupsOnWindowDrag}
      className="absolute inset-x-0 top-0 z-10 flex h-14 items-stretch"
    >
      {mac && <TrafficLightGutter />}
      <div className="ml-auto flex items-stretch">
        <div className="pt-3 pr-4">
          <ColorSchemeMenu className="border border-white/32 bg-white/14 text-white hover:bg-white/24 hover:text-white [&_svg]:size-4" />
        </div>
        {!mac && <WindowControls />}
      </div>
    </div>
  );
}

// The mark, large and faint, bleeding off the hero's top right.
function Watermark() {
  return (
    <span className="absolute -top-15 -right-35 opacity-12">
      <AppMark size={520} />
    </span>
  );
}

function Splash({ mac }: { mac: boolean }) {
  return (
    <div
      data-testid="onboarding-splash"
      className="relative flex h-(--app-min-h) flex-col overflow-clip bg-app-mark-tile"
    >
      <Band mac={mac} />
      <div className="m-auto flex flex-col items-center gap-4">
        <span className="drop-shadow-[0_12px_32px_rgb(13_26_77/0.3)]">
          <AppMark size={96} />
        </span>
        <span className="text-[32px] leading-[normal] font-semibold text-primary-foreground">Kubetail</span>
        <span role="progressbar" aria-label="Starting" className="h-[3px] w-30 overflow-hidden rounded-xs bg-white/25">
          <span className="block h-full w-12 animate-splash-load rounded-xs bg-white motion-reduce:animate-none" />
        </span>
      </div>
    </div>
  );
}

const HIGHLIGHTS = [
  { icon: MessageCircle, title: 'Ask in plain words', body: 'Your model reads logs and cluster state for you.' },
  { icon: ScrollText, title: 'Every cluster, live', body: 'Logs and events from every kube context.' },
  {
    icon: ShieldCheck,
    title: 'You approve every change',
    body: 'Keys stay in your keychain. Reads run freely; changes ask first.',
  },
];

function Highlights() {
  return (
    <ul className="flex gap-3">
      {HIGHLIGHTS.map(({ icon: Icon, title, body }) => (
        <li key={title} className="flex w-60 items-start gap-2.5 rounded-[10px] border border-border bg-background p-3">
          <span className="rounded-lg bg-primary/10 p-[7px]">
            <Icon aria-hidden strokeWidth={1.75} className="size-4.5 text-primary" />
          </span>
          <span className="flex min-w-0 flex-1 flex-col gap-1">
            <span className="text-[13px] leading-[normal] font-medium text-foreground">{title}</span>
            <span className="text-[11px] leading-[normal] text-muted-foreground">{body}</span>
          </span>
        </li>
      ))}
    </ul>
  );
}

const STEP_LABELS = ['Connect a model', 'Choose clusters', 'Ask a question'];

function StepPills() {
  return (
    <ol className="flex items-center gap-2.5">
      {STEP_LABELS.map((label, i) => (
        <li key={label} className="flex items-center gap-2.5">
          {i > 0 && <span aria-hidden className="h-px w-7 bg-border" />}
          <span className="flex items-center gap-2 rounded-full border border-border bg-card py-1.5 pr-3 pl-1.5">
            <span className="flex size-5 items-center justify-center rounded-full bg-primary text-[11px] leading-[normal] font-semibold text-primary-foreground">
              {i + 1}
            </span>
            <span className="text-[13px] leading-[normal] font-medium text-foreground">{label}</span>
          </span>
        </li>
      ))}
    </ol>
  );
}

// Dashes for the three setup steps: the current one long, the others short, the ones
// done in primary. Back moves between them; they take no click.
function Stepper({ current }: { current: number }) {
  return (
    <div
      role="img"
      aria-label={`Step ${current + 1} of ${SETUP.length}`}
      className="absolute top-1/2 left-1/2 flex -translate-1/2 items-center gap-1.5 pt-3"
    >
      {SETUP.map((s, i) => (
        <span
          key={s}
          className={cn(
            'h-1 rounded-xs transition-[width] duration-200 motion-reduce:transition-none',
            i === current ? 'w-8' : 'w-3',
            i <= current ? 'bg-primary' : 'bg-border',
          )}
        />
      ))}
    </div>
  );
}
