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

// The cluster chat mode's pane draws its chat in: the list holds it, in the window's
// cluster. The pane decides and reports here, so the right sidebar's Context panel shows
// what the pane shows and opens no second list. A report lands after the pane's commit,
// so a reader checks its cluster against the window's in the same render. The provider
// sits above the routes and the sidebar alike.
import { createContext, useContext, useEffect, useMemo, useState } from 'react';
import type { ReactNode } from 'react';

// `clusterID` is null while the pane draws no chat.
type Reported = { chatID: string; clusterID: string | null };

type RoutedChatContextValue = {
  reported: Reported | null;
  setReported: (next: Reported | null) => void;
};

const RoutedChatContext = createContext<RoutedChatContextValue | null>(null);

export function RoutedChatProvider({ children }: { children: ReactNode }) {
  const [reported, setReported] = useState<Reported | null>(null);
  const value = useMemo(() => ({ reported, setReported }), [reported]);
  return <RoutedChatContext.Provider value={value}>{children}</RoutedChatContext.Provider>;
}

/** Reports the cluster the pane draws its chat in while `enabled`. Outside the provider it does nothing. */
export function useReportRoutedChat(chatID: string, clusterID: string | null, enabled: boolean) {
  const setReported = useContext(RoutedChatContext)?.setReported;
  useEffect(() => {
    if (!enabled || !setReported) return;
    setReported({ chatID, clusterID });
    return () => setReported(null);
  }, [chatID, clusterID, enabled, setReported]);
}

/** The cluster the pane draws `chatID` in; null until it reports one. */
export function useRoutedChatCluster(chatID: string | undefined): string | null {
  const reported = useContext(RoutedChatContext)?.reported;
  return reported?.chatID === chatID ? (reported?.clusterID ?? null) : null;
}
