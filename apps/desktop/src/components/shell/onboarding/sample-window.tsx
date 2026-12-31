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

// The onboarding hero's picture of the app: a skeleton of the shell at a fixed
// 760x330, cut off by the hero's bottom edge. Each step swaps one part for what the
// user just chose, outlines it and points at it. It is a picture: hidden from
// assistive tech, and nothing in it takes a click.
import { Skeleton } from '@kubetail/ui/elements/skeleton';
import { cn } from '@kubetail/ui/lib/utils';

import { VisibleText } from '@/components/primitives/visible-text';

export type SampleScene = 'welcome' | 'steps' | 'model' | 'clusters' | 'question';

export type SampleModel = { label: string; effort: string; provider: string };

export type SampleCluster = { id: string; name: string; enabled: boolean };

const NO_CLUSTERS: SampleCluster[] = [];

// How each scene outlines the model slot: where it lands, then what was chosen.
const MODEL_OUTLINE: Partial<Record<SampleScene, 'solid' | 'dashed'>> = { steps: 'dashed', model: 'solid' };

type SampleWindowProps = {
  scene: SampleScene;
  /** The model connected on the first step, drawn in the slot under the chat box. */
  model?: SampleModel;
  /** The clusters the omnibox's picker lists, on or off. */
  clusters?: SampleCluster[];
  /** The cluster the omnibox shows. */
  cluster?: string;
  /** The omnibox switched to `cluster` because the question names it. */
  switched?: boolean;
  /** The question typed on the last step, drawn in the chat box. */
  question?: string;
  /** Stretch to the edges of what holds it, becoming the app, over `durationMs`. */
  expanded?: boolean;
  durationMs?: number;
};

export function SampleWindow({
  scene,
  model,
  clusters = NO_CLUSTERS,
  cluster,
  switched = false,
  question = '',
  expanded = false,
  durationMs = 0,
}: SampleWindowProps) {
  const realOmnibox = (scene === 'clusters' || scene === 'question') && cluster !== undefined;
  const realModel = scene !== 'welcome' && scene !== 'steps' && model !== undefined;
  return (
    <div
      aria-hidden
      data-testid="sample-window"
      data-scene={scene}
      // Its parts hold their size and keep to their edges, so stretching it reads as
      // the window growing, not zooming.
      className={cn(
        'absolute overflow-clip border border-border bg-background transition-[top,left,width,height,border-radius,border-color,box-shadow] ease-in-out motion-reduce:transition-none',
        expanded
          ? 'top-0 left-0 size-full rounded-none border-transparent shadow-none'
          : 'top-32 left-[calc(50%-380px)] h-82.5 w-190 rounded-[10px] shadow-[0_16px_40px_rgb(13_26_77/0.28)]',
      )}
      style={{ transitionDuration: `${durationMs}ms` }}
    >
      <TitleBar>{realOmnibox ? <Omnibox cluster={cluster} /> : <SkeletonOmnibox />}</TitleBar>
      <Sidebar />
      <ContextPanel />
      <div className="absolute top-[33px] right-[130px] bottom-0 left-[149px]">
        {scene === 'question' ? (
          <p className="absolute top-13 left-1/2 w-37.5 -translate-x-1/2 text-center text-[13px] leading-[15px] whitespace-nowrap text-foreground">
            Ask your cluster anything.
          </p>
        ) : (
          <Skeleton className="absolute top-14 left-1/2 h-[9px] w-37.5 -translate-x-1/2 animate-none rounded-sm" />
        )}
        <div className="absolute top-21 left-1/2 h-19 w-100 -translate-x-1/2 rounded-lg border border-border bg-background">
          {scene === 'question' && question ? (
            <p className="absolute top-2 left-[9px] w-95 truncate text-[10.5px]/3  text-foreground">
              <VisibleText text={question} />
            </p>
          ) : (
            <Skeleton className="absolute top-[11px] left-[9px] h-1.5 w-22.5 animate-none rounded-[3px]" />
          )}
          <Skeleton className="absolute top-[61px] left-[9px] size-[7px] animate-none rounded-[2px]" />
        </div>
        <div className="absolute top-[166px] left-1/2 h-3.5 w-100 -translate-x-1/2">
          <Skeleton className="absolute top-1 left-1 h-1.5 w-11.5 animate-none rounded-[3px]" />
          <ModelSlot model={realModel ? model : undefined} outline={MODEL_OUTLINE[scene]}>
            {scene === 'steps' && <Marker className="top-[-9px] left-[-9px]">1</Marker>}
            {scene === 'model' && (
              <Callout side="bottom" className="top-full left-0 mt-[10.5px]" arrowLeft={45}>
                {model ? `${model.label} via ${model.provider}` : 'Your model shows here, under the chat box'}
              </Callout>
            )}
          </ModelSlot>
        </div>
      </div>
      {scene === 'steps' && <StepMarkers />}
      {/* The outlines point at the picture as drawn; growing into the app, it drops them. */}
      {scene === 'clusters' && (
        <>
          <Highlight className="top-0.5 left-[306px] h-7 w-[146px]" />
          <ClusterPicker clusters={clusters} cluster={cluster} />
          <Callout side="right" className="top-[50px] left-[463px]">
            Your clusters live in the omnibox
          </Callout>
        </>
      )}
      {scene === 'question' && !expanded && (
        <>
          <Highlight className="top-0.5 left-[306px] h-7 w-[146px]" />
          <Highlight className="top-[114px] left-[186px] h-[82px] w-[406px]" />
          {switched && cluster !== undefined && (
            <Callout side="bottom" className="top-[39px] left-[329px]" arrowLeft={46}>
              Switched to <VisibleText text={cluster} />
            </Callout>
          )}
        </>
      )}
    </div>
  );
}

// A placeholder bar: the library's Skeleton, still, since the picture stands for a
// shell that has loaded.
function Bar({ className, style }: { className: string; style?: React.CSSProperties }) {
  return <Skeleton className={cn('absolute animate-none', className)} style={style} />;
}

function TitleBar({ children }: { children: React.ReactNode }) {
  return (
    <div className="absolute -top-px -inset-x-px  h-8.5 bg-app-bar">
      <span className="absolute top-3 left-3 size-[9px] rounded-full bg-[#ff5f57]" />
      <span className="absolute top-3 left-[26px] size-[9px] rounded-full bg-[#febc2e]" />
      <span className="absolute top-3 left-10 size-[9px] rounded-full bg-[#28c840]" />
      <Bar className="top-[11px] left-[62px] size-3 rounded-[3px]" />
      <Bar className="top-[11px] left-[82px] h-3 w-7.5 rounded-md" />
      <Bar className="top-2.5 right-6 h-3.5 w-8 rounded-[7px]" />
      <Bar className="top-[11px] right-2 size-3 rounded-[3px]" />
      {children}
    </div>
  );
}

function SkeletonOmnibox() {
  return (
    <div className="absolute top-1.5 left-1/2 h-5.5 w-35 -translate-x-1/2 rounded-[11px] border border-border bg-background">
      <Bar className="top-[7px] left-[9px] h-1.5 w-15 rounded-[3px]" />
      <Bar className="top-[3px] left-[103px] h-3.5 w-7.5 rounded-[7px]" />
    </div>
  );
}

function Omnibox({ cluster }: { cluster: string }) {
  return (
    <div className="absolute top-1.5 left-1/2 h-5.5 w-35 -translate-x-1/2 rounded-[11px] border border-border bg-background">
      <span className="absolute top-[5px] left-[9px] size-2.5 rounded-[2px] bg-input" />
      <span className="absolute top-3 left-4 size-[5px] rounded-full bg-success" />
      <span className="absolute top-1 left-[25px] w-19 truncate text-[10px]/3  font-semibold text-foreground">
        <VisibleText text={cluster} />
      </span>
      <span className="absolute top-[3px] left-[103px] h-3.5 w-7.5 rounded-[7px] bg-app-bar" />
    </div>
  );
}

function Sidebar() {
  return (
    <div className="absolute top-[33px] bottom-0 -left-px w-37.5 bg-sidebar">
      <div className="absolute top-2.5 left-2.5 h-5 w-32.5 rounded-[5px] border border-border bg-background">
        <Bar className="top-1.5 left-[39px] h-1.5 w-12.5 rounded-[3px]" />
      </div>
      <div className="absolute top-9 left-2.5 h-5 w-32.5 rounded-[5px] border border-border bg-background">
        <Bar className="top-1.5 left-[9px] h-1.5 w-10 rounded-[3px]" />
      </div>
      <Bar className="top-17 left-2.5 h-[5px] w-10 rounded-[3px]" />
      <Bar className="top-21 left-2.5 h-2 w-25 rounded-[3px]" />
      <Bar className="top-26 left-2.5 h-2 w-20 rounded-[3px]" />
    </div>
  );
}

function ContextPanel() {
  return (
    <div className="absolute top-[33px] right-0 bottom-0 w-32.5 border-l border-border bg-background">
      <Bar className="top-3.5 left-[11px] h-1.5 w-11 rounded-[3px]" />
      {[36, 56, 76].map((top) => (
        <div key={top}>
          <Bar className="left-[11px] h-2 w-2.5 rounded-[2px]" style={{ top }} />
          <Bar className="left-[27px] h-1.5 w-14 rounded-[3px]" style={{ top: top + 1 }} />
        </div>
      ))}
    </div>
  );
}

// The model under the chat box: placeholder bars until one is connected. Its
// outline hugs what it holds, with the same padding either way.
function ModelSlot({
  model,
  outline,
  children,
}: {
  model?: SampleModel;
  outline?: 'solid' | 'dashed';
  children?: React.ReactNode;
}) {
  return (
    <div
      className={cn(
        'absolute top-[-3px] right-0 flex h-5 items-center gap-1.5 rounded-md border-[1.5px] border-transparent px-1.5',
        outline && 'border-primary',
        outline === 'solid' && 'bg-primary/8',
        outline === 'dashed' && 'border-dashed bg-primary/6',
      )}
    >
      {model ? (
        <span className="flex items-center gap-1 text-[10px]/3 whitespace-nowrap text-muted-foreground">
          <span className="h-2 w-[9px] rounded-[1px] bg-muted-foreground" />
          <span>
            <VisibleText text={model.label} /> {model.effort}
          </span>
        </span>
      ) : (
        <>
          <Skeleton className="h-1.5 w-14 animate-none rounded-[3px]" />
          <Skeleton className="h-1.5 w-7 animate-none rounded-[3px]" />
        </>
      )}
      {children}
    </div>
  );
}

function ClusterPicker({ clusters, cluster }: { clusters: SampleCluster[]; cluster?: string }) {
  return (
    <div className="absolute top-[33px] left-1/2 flex w-35 -translate-x-1/2 flex-col gap-0.5 rounded-lg border border-border bg-popover p-1.5">
      {clusters.map((c) => (
        <div
          key={c.id}
          className={cn('flex h-5 items-center gap-1.5 rounded-sm px-1.5', c.name === cluster && 'bg-primary/10')}
        >
          <span className={cn('size-1.5 shrink-0 rounded-full', c.enabled ? 'bg-success' : 'bg-input')} />
          <span className={cn('truncate text-[10px]/3 ', c.enabled ? 'text-foreground' : 'text-input')}>
            <VisibleText text={c.name} />
          </span>
        </div>
      ))}
    </div>
  );
}

// What a step just changed, outlined.
function Highlight({ className, dashed = false }: { className: string; dashed?: boolean }) {
  return (
    <div
      className={cn(
        'absolute rounded-md border-[1.5px] border-primary',
        dashed ? 'border-dashed bg-primary/6' : 'bg-primary/8',
        className,
      )}
    />
  );
}

// The library's tooltip, drawn still: a bubble and its arrow, pointing at a highlight.
function Callout({
  side,
  className,
  arrowLeft,
  children,
}: {
  side: 'bottom' | 'right';
  className: string;
  arrowLeft?: number;
  children: React.ReactNode;
}) {
  return (
    <div className={cn('absolute', className)}>
      <div className="relative rounded-md bg-foreground px-3 py-1.5 text-xs/4  whitespace-nowrap text-background">
        {children}
        <span
          className={cn(
            'absolute size-2.5 rotate-45 rounded-[2px] bg-foreground',
            side === 'bottom' ? '-top-1' : 'top-1/2 -left-1 -translate-y-1/2',
          )}
          style={side === 'bottom' ? { left: arrowLeft } : undefined}
        />
      </div>
    </div>
  );
}

// Where the clusters and the question land: dashed outlines, numbered in the order
// asked. The model's is the slot's own.
function StepMarkers() {
  return (
    <>
      <Highlight dashed className="top-0.5 left-[306px] h-7 w-[146px]" />
      <Marker className="top-1.5 left-[291px]">2</Marker>
      <Highlight dashed className="top-[114px] left-[186px] h-[82px] w-[406px]" />
      <Marker className="top-[105px] left-[177px]">3</Marker>
    </>
  );
}

function Marker({ className, children }: { className: string; children: React.ReactNode }) {
  return (
    <span
      className={cn(
        'absolute z-10 flex size-4.5 items-center justify-center rounded-full border-[1.5px] border-background bg-primary text-[10px] font-semibold text-primary-foreground',
        className,
      )}
    >
      {children}
    </span>
  );
}
