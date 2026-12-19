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

// The first-launch welcome: the window's whole content, with no app bar. A top band
// to drag the window by, holding the color scheme (and the caption buttons off
// macOS), the hero, the provider tiles and the clusters pill in a centred column,
// and a footer with *Skip for now* and *Get started*, which waits for a provider.
// Both buttons finish onboarding. Off macOS it registers the app's shortcuts, as
// the app bar's menu does once the app shows.
import { Button } from '@kubetail/ui/elements/button';
import { Spinner } from '@kubetail/ui/elements/spinner';

import { AppMark } from '@/components/primitives/app-mark';
import { TrafficLightGutter } from '@/components/primitives/traffic-light-gutter';
import { WindowControls } from '@/components/primitives/window-controls';
import { useAppShortcuts } from '@/lib/app-shortcuts';
import { useModels } from '@/lib/models';
import { isMacOS } from '@/lib/platform';
import { dismissPopupsOnWindowDrag } from '@/lib/window-drag';

import { ClustersReview } from './clusters-review';
import { ColorSchemeMenu } from './color-scheme-menu';
import { ProviderTiles } from './provider-tiles';

// `finishing`: a finish waits on the cluster writes, and the screen says so.
export function OnboardingScreen({ onFinish, finishing = false }: { onFinish: () => void; finishing?: boolean }) {
  const mac = isMacOS();
  useAppShortcuts(!mac);
  // A provider is connected once the catalog serves its models.
  // A catalog held through a reconnect may list a provider since disconnected.
  const { models, live: catalogLive } = useModels();
  return (
    <div className="flex h-(--app-min-h) flex-col bg-background">
      {/* The app bar's 56px, so the macOS traffic lights sit in it. A drag closes
          the color scheme's list, as one from the app bar closes its popups. */}
      <div
        data-testid="onboarding-band"
        data-tauri-drag-region="deep"
        onPointerDown={dismissPopupsOnWindowDrag}
        className="flex h-14 shrink-0 items-stretch"
      >
        {mac && <TrafficLightGutter />}
        <div className="ml-auto flex items-stretch">
          <div className="pt-3 pr-4">
            <ColorSchemeMenu />
          </div>
          {!mac && <WindowControls />}
        </div>
      </div>
      {/* `my-auto`, not `justify-center`: a column taller than the window then
          starts at the scroll origin rather than above it, out of reach. */}
      <div className="flex min-h-0 flex-1 flex-col items-center overflow-auto px-6">
        <div data-testid="onboarding-column" className="my-auto flex w-150 max-w-full flex-col items-center gap-9">
          <div className="flex flex-col items-center gap-3.5">
            <AppMark size={52} />
            <h1 className="text-3xl font-semibold text-popover-foreground">Welcome to Kubetail</h1>
          </div>
          <section aria-labelledby="onboarding-providers" className="flex w-full flex-col gap-3">
            <div className="flex items-baseline justify-between gap-4">
              <h2 id="onboarding-providers" className="text-[13px] font-medium text-popover-foreground">
                Configure model providers
              </h2>
              <p className="text-xs text-muted-foreground">Dashboard works without AI</p>
            </div>
            <ProviderTiles />
          </section>
          <ClustersReview />
        </div>
      </div>
      <div className="flex h-16 shrink-0 items-center justify-between px-6 py-4">
        {finishing ? (
          <p className="flex items-center gap-1.5 text-xs text-muted-foreground">
            <Spinner size="xs" className="mr-0" />
            Saving your clusters…
          </p>
        ) : (
          <p className="text-xs text-muted-foreground">Change in Settings later</p>
        )}
        <div className="flex items-center gap-2">
          <Button variant="ghost" size="sm" disabled={finishing} onClick={onFinish}>
            Skip for now
          </Button>
          <Button size="sm" disabled={finishing || !catalogLive || models.length === 0} onClick={onFinish}>
            Get started
          </Button>
        </div>
      </div>
    </div>
  );
}
