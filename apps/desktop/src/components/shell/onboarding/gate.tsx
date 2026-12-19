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

// Shows the onboarding screen in place of its children until the desktop settings
// say it is done. The flag is the host's, read synchronously at boot, so the first
// frame already knows which to draw. Another window finishing it reveals this one
// too, through the settings broadcast. A write that fails still reveals the app,
// with a notice to retry it: until it lands, the next launch shows onboarding again.
// Finishing waits until the cluster list shows the window's cluster writes, so the app
// opens on the default they set. A list that is not current waits no longer:
// useFixWindowCluster holds the window's cluster until it is.
import { useEffect, useState } from 'react';

import { useClusterWrites } from '@/lib/cluster-writes';
import { useClusters } from '@/lib/clusters';
import { readInjectedDesktopSettings, subscribeDesktopSettings, updateDesktopSettings } from '@/lib/desktop-settings';

import { SaveFailedNotice } from './save-failed-notice';
import { OnboardingScreen } from './screen';

export function OnboardingGate({ children }: { children: React.ReactNode }) {
  const [revealed, setRevealed] = useState(() => readInjectedDesktopSettings().onboardingCompleted === true);
  // The host holds the flag: this window's write landed, or another window's did.
  // It outranks any failed write, whenever that resolves.
  const [saved, setSaved] = useState(revealed);
  const [saveFailed, setSaveFailed] = useState(false);

  // Listens until the flag is saved. `revealed` only ever turns true: once shown,
  // the app stays mounted for the window's life.
  useEffect(() => {
    if (saved) return undefined;
    return subscribeDesktopSettings((file) => {
      if (file.onboardingCompleted === true) {
        setSaved(true);
        setRevealed(true);
      }
    });
  }, [saved]);

  const save = () => {
    setSaveFailed(false);
    void updateDesktopSettings({ onboardingCompleted: true }).then((landed) => {
      if (landed) setSaved(true);
      else setSaveFailed(true);
    });
  };

  // Set from a finish until the default writes settle, then never again: a later
  // write must not take the app away.
  const [finishing, setFinishing] = useState(false);
  const writesSettled = useClusterWrites().settled;
  const listSettled = useClusters().settled;
  if (finishing && (writesSettled || !listSettled)) setFinishing(false);

  if (revealed && !finishing) {
    return (
      <>
        {children}
        {saveFailed && !saved && <SaveFailedNotice onRetry={save} onDismiss={() => setSaveFailed(false)} />}
      </>
    );
  }

  const finish = () => {
    if (finishing) return;
    setFinishing(true);
    save();
    setRevealed(true);
  };
  return <OnboardingScreen onFinish={finish} finishing={finishing} />;
}
