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
// A question asked on the last step rides into the app, which opens it in a new chat.
import { useCallback, useEffect, useMemo, useState } from 'react';

import { readInjectedDesktopSettings, subscribeDesktopSettings, updateDesktopSettings } from '@/lib/desktop-settings';
import { type FirstQuestion, FirstQuestionProvider } from '@/lib/first-question';

import { SaveFailedNotice } from './save-failed-notice';
import { type Finish, OnboardingScreen } from './screen';

export function OnboardingGate({ children }: { children: React.ReactNode }) {
  const [revealed, setRevealed] = useState(() => readInjectedDesktopSettings().onboardingCompleted === true);
  // The host holds the flag: this window's write landed, or another window's did.
  // It outranks any failed write, whenever that resolves.
  const [saved, setSaved] = useState(revealed);
  const [saveFailed, setSaveFailed] = useState(false);
  const [first, setFirst] = useState<FirstQuestion | null>(null);
  const taken = useCallback(() => setFirst(null), []);
  const firstQuestion = useMemo(() => ({ pending: first, taken }), [first, taken]);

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

  const save = useCallback(() => {
    setSaveFailed(false);
    void updateDesktopSettings({ onboardingCompleted: true }).then((landed) => {
      if (landed) setSaved(true);
      else setSaveFailed(true);
    });
  }, []);
  // Stable, so the screen's zoom keeps its timer across a re-render.
  const finish = useCallback(
    (end: Finish) => {
      save();
      setFirst(end);
      setRevealed(true);
    },
    [save],
  );

  if (revealed) {
    return (
      <FirstQuestionProvider value={firstQuestion}>
        {children}
        {saveFailed && !saved && <SaveFailedNotice onRetry={save} onDismiss={() => setSaveFailed(false)} />}
      </FirstQuestionProvider>
    );
  }

  return <OnboardingScreen onFinish={finish} />;
}
