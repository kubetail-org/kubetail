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

// The timestamp settings, which Local-Server keeps, held once for the window so every time
// drawn reads one value. See docs/read-contracts/README.md, *State watch*.
import { createContext, type ReactNode, useCallback, useContext, useEffect, useMemo, useState } from 'react';

import { graphql } from '@/gql';
import type { TimestampFormat, TimestampSettingsStateWatchSubscription } from '@/gql/graphql';
import { stateWatchReducer } from '@/lib/graphql/state-watch';
import { type SubscriptionPhase, useFoldedSubscription } from '@/lib/graphql/use-folded-subscription';
import { useMutationShowingOwnError } from '@/lib/graphql/use-mutation-showing-own-error';
import { type Send, useSend } from '@/lib/graphql/use-send';
import { DEFAULT_TIMESTAMP_STYLE, isKnownTimezone, systemTimezone, type TimestampStyle } from '@/lib/timestamp-format';

const TimestampSettingsStateWatchDocument = graphql(`
  subscription TimestampSettingsStateWatch {
    timestampSettingsStateWatch {
      timezone
      format
      precision
    }
  }
`);

// Each answered through `timestampSettingsStateWatch`, which is what every window draws.
const TimezoneSetDocument = graphql(`
  mutation TimezoneSet($timezone: String!) {
    timezoneSet(timezone: $timezone) {
      timezone
    }
  }
`);

const TimestampFormatSetDocument = graphql(`
  mutation TimestampFormatSet($format: TimestampFormat!) {
    timestampFormatSet(format: $format) {
      format
    }
  }
`);

const TimestampPrecisionSetDocument = graphql(`
  mutation TimestampPrecisionSet($precision: Int!) {
    timestampPrecisionSet(precision: $precision) {
      precision
    }
  }
`);

export type TimestampSettings = TimestampSettingsStateWatchSubscription['timestampSettingsStateWatch'];

/** The `timezone` setting that follows the machine's zone. */
export const SYSTEM_TIMEZONE = 'system';

/**
 * Whether Local-Server takes `timezone` as a place's IANA name (`timezoneName` in
 * `local-server/internal/services/settings/timestamps.go`): not a fixed offset such as
 * `Etc/GMT-3`, which some engines list.
 */
export const isPlaceTimezone = (timezone: string) =>
  /^(Africa|America|Antarctica|Arctic|Asia|Atlantic|Australia|Europe|Indian|Pacific)(\/[A-Za-z0-9_+-]+)+$/.test(
    timezone,
  );

type TimestampSettingsWatch = {
  /** The settings as Local-Server holds them; undefined until the first frame. */
  settings: TimestampSettings | undefined;
  phase: SubscriptionPhase;
};

const reduceSettings = stateWatchReducer(
  (next: TimestampSettingsStateWatchSubscription) => next.timestampSettingsStateWatch,
);

/**
 * The style a time is written in. Until the first frame it is the defaults; a zone this
 * engine does not know, which Go's zone database may hold, writes UTC.
 */
export function styleOf(settings: TimestampSettings | undefined, system: string): TimestampStyle {
  if (!settings) return DEFAULT_TIMESTAMP_STYLE;
  const timezone = settings.timezone === SYSTEM_TIMEZONE ? system : settings.timezone;
  return {
    timezone: isKnownTimezone(timezone) ? timezone : 'UTC',
    format: settings.format,
    precision: settings.precision,
  };
}

// Two contexts, so a time drawn re-renders for a new style alone, not for the watch's phase.
// Outside the provider, as in a component's own test, times are written in the defaults.
const TimestampStyleContext = createContext<TimestampStyle>(DEFAULT_TIMESTAMP_STYLE);
const TimestampSettingsContext = createContext<TimestampSettingsWatch>({ settings: undefined, phase: 'connecting' });

// The machine's zone, read again when the window takes focus, after which a change of zone
// shows.
function useSystemTimezone(): string {
  const [zone, setZone] = useState(systemTimezone);
  useEffect(() => {
    const onFocus = () => setZone(systemTimezone());
    window.addEventListener('focus', onFocus);
    return () => window.removeEventListener('focus', onFocus);
  }, []);
  return zone;
}

/** Holds the window's one watch of the timestamp settings. */
export function TimestampSettingsProvider({ children }: { children: ReactNode }) {
  const { data, phase } = useFoldedSubscription({ query: TimestampSettingsStateWatchDocument }, reduceSettings);
  const { timezone, format, precision } = styleOf(data, useSystemTimezone());
  // Every frame is a new object, and a new style redraws every row and measures the Timestamp
  // column again: the style is a new object only when a value moved.
  const style = useMemo(() => ({ timezone, format, precision }), [timezone, format, precision]);
  const watch = useMemo(() => ({ settings: data, phase }), [data, phase]);
  return (
    <TimestampSettingsContext.Provider value={watch}>
      <TimestampStyleContext.Provider value={style}>{children}</TimestampStyleContext.Provider>
    </TimestampSettingsContext.Provider>
  );
}

/** The style every absolute time is written in. A new style is a new object. */
export function useTimestampStyle(): TimestampStyle {
  return useContext(TimestampStyleContext);
}

export type TimestampSettingsControl = TimestampSettingsWatch & {
  timezone: Send<string>;
  format: Send<TimestampFormat>;
  precision: Send<number>;
};

/** The settings for Settings to draw, and a send per setting, each writing its own alone. */
export function useTimestampSettingsControl(): TimestampSettingsControl {
  const { settings, phase } = useContext(TimestampSettingsContext);
  const [, sendTimezone] = useMutationShowingOwnError(TimezoneSetDocument);
  const [, sendFormat] = useMutationShowingOwnError(TimestampFormatSetDocument);
  const [, sendPrecision] = useMutationShowingOwnError(TimestampPrecisionSetDocument);
  const timezone = useSend(useCallback((tz: string) => sendTimezone({ timezone: tz }), [sendTimezone]));
  const format = useSend(useCallback((f: TimestampFormat) => sendFormat({ format: f }), [sendFormat]));
  const precision = useSend(useCallback((digits: number) => sendPrecision({ precision: digits }), [sendPrecision]));
  return { settings, phase, timezone, format, precision };
}
