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

// The question asked on onboarding's last step, carried into the app. The gate
// holds it until the app's layout takes it: the layout opens a new chat on the
// question's cluster and puts the question in its box. Nothing sends it but the
// user's press, as with any text joined onto a draft.
import { useNavigate } from '@tanstack/react-router';
import { createContext, useContext, useEffect } from 'react';

import { useAppendChatDraft } from '@/lib/chat-outbox';

export type FirstQuestion = { question: string; clusterID: string };

type FirstQuestionValue = { pending: FirstQuestion | null; taken: () => void };

const FirstQuestionContext = createContext<FirstQuestionValue | null>(null);

export const FirstQuestionProvider = FirstQuestionContext.Provider;

/** Opens the first question in a new chat once, when there is one. */
export function useHandOffFirstQuestion() {
  const first = useContext(FirstQuestionContext);
  const appendDraft = useAppendChatDraft();
  const navigate = useNavigate();
  const pending = first?.pending ?? null;
  const taken = first?.taken;
  useEffect(() => {
    if (!pending || !taken) return;
    taken();
    appendDraft('chat', pending.clusterID, pending.question);
    void navigate({ to: '/chat', search: (prev) => ({ ...prev, cluster: pending.clusterID }) });
  }, [pending, taken, appendDraft, navigate]);
}
