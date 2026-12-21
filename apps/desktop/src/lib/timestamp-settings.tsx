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
import { createContext, type ReactNode, useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react';

import { graphql } from '@/gql';
import type { TimestampFormat, TimestampSettingsStateWatchSubscription } from '@/gql/graphql';
import { stateWatchReducer } from '@/lib/graphql/state-watch';
import { type SubscriptionPhase, useFoldedSubscription } from '@/lib/graphql/use-folded-subscription';
import { useMutationShowingOwnError } from '@/lib/graphql/use-mutation-showing-own-error';
import { type Send, useSend } from '@/lib/graphql/use-send';
import { storageKey } from '@/lib/storage-key';
import {
  DEFAULT_TIMESTAMP_STYLE,
  isKnownTimezone,
  systemTimezone,
  timezoneOffset,
  type TimestampStyle,
} from '@/lib/timestamp-format';

const TimestampSettingsStateWatchDocument = graphql(`
  subscription TimestampSettingsStateWatch {
    timestampSettingsStateWatch {
      timezone
      format
      precision
      systemTimezone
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

/** The three settings a time is written by, as the cache keeps them. */
export type TimestampStyleSettings = Omit<TimestampSettings, 'systemTimezone'>;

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

export const TIMESTAMP_FORMATS: { value: TimestampFormat; label: string }[] = [
  { value: 'ISO_8601', label: 'ISO 8601' },
  { value: 'RFC_3339', label: 'RFC 3339' },
  { value: 'UNIX', label: 'Unix seconds' },
  { value: 'UNIX_MILLIS', label: 'Unix milliseconds' },
  { value: 'LOCALE', label: 'System locale' },
];

export const TIMESTAMP_PRECISIONS = [
  { value: '0', label: 'Seconds (0)' },
  { value: '3', label: 'Milliseconds (3)' },
  { value: '6', label: 'Microseconds (6)' },
  { value: '9', label: 'Nanoseconds (9)' },
];

export type TimezoneOption = { value: string; label: string };

function timezoneOptions(now: Date, system: string): TimezoneOption[] {
  const named = (zone: string) => `${zone} (${timezoneOffset(zone, now)})`;
  return [
    { value: SYSTEM_TIMEZONE, label: `System: ${named(system)}` },
    { value: 'UTC', label: 'UTC' },
    ...Intl.supportedValuesOf('timeZone')
      .filter(isPlaceTimezone)
      .map((zone) => ({ value: zone, label: named(zone) })),
  ];
}

/**
 * The `timezone` settings to pick from: System, UTC, then every place this engine knows, each
 * with its offset now. A zone in `keep` the engine does not list is added by its name. Each
 * offset builds a formatter, so a list not drawn yet passes `enabled: false` and gets none.
 */
export function useTimezoneOptions(
  keep: (string | undefined)[],
  system: string,
  { enabled = true }: { enabled?: boolean } = {},
): TimezoneOption[] {
  // The offsets are now's, read again when the machine's zone moves and when the window takes
  // focus, so they follow daylight saving.
  const [now, setNow] = useState(() => new Date());
  const options = useMemo(() => (enabled ? timezoneOptions(now, system) : []), [enabled, now, system]);
  const readFor = useRef(system);
  useEffect(() => {
    const read = () => setNow(new Date());
    if (readFor.current !== system) read();
    readFor.current = system;
    window.addEventListener('focus', read);
    return () => window.removeEventListener('focus', read);
  }, [system]);
  if (!enabled) return options;
  const unlisted = [...new Set(keep)].filter(
    (zone): zone is string => zone !== undefined && !options.some((o) => o.value === zone),
  );
  return unlisted.length === 0 ? options : [...options, ...unlisted.map((zone) => ({ value: zone, label: zone }))];
}

/**
 * What to say of a `timezone` setting this engine cannot write times in, null for one it can.
 * Local-Server knows zones from Go's database, which can be newer than the engine's.
 */
export const undrawableTimezone = (timezone: string): string | null =>
  timezone === SYSTEM_TIMEZONE || isKnownTimezone(timezone)
    ? null
    : `This system cannot show times in ${timezone}, so they are shown in UTC.`;

type TimestampSettingsWatch = {
  /** The settings as Local-Server holds them; undefined until the first frame. */
  settings: TimestampSettings | undefined;
  phase: SubscriptionPhase;
  /** The machine's zone, as `system` draws it: see `resolveSystemTimezone`. */
  systemTimezone: string;
};

const reduceSettings = stateWatchReducer(
  (next: TimestampSettingsStateWatchSubscription) => next.timestampSettingsStateWatch,
);

// The last settings a watch delivered, so a window draws its first times in them, not in the
// defaults. A setting changed while no window was open draws in the old style until the first
// frame. See docs/adr/2026-12-20-draw-a-windows-first-times-in-the-last-timestamp-settings-seen.md
const CACHED_SETTINGS_KEY = storageKey('timestamp-settings');
const FORMATS: ReadonlySet<unknown> = new Set<TimestampFormat>([
  'ISO_8601',
  'LOCALE',
  'RFC_3339',
  'UNIX',
  'UNIX_MILLIS',
]);
const PRECISIONS: ReadonlySet<unknown> = new Set([0, 3, 6, 9]);

/** The cached settings, or undefined for none or for a value this build cannot use. */
export function readCachedSettings(): TimestampStyleSettings | undefined {
  let cached: unknown;
  try {
    cached = JSON.parse(localStorage.getItem(CACHED_SETTINGS_KEY) ?? 'null');
  } catch {
    return undefined;
  }
  if (typeof cached !== 'object' || cached === null) return undefined;
  const { timezone, format, precision } = cached as Record<string, unknown>;
  // The zones Local-Server takes (`timezoneEntry` in `services/settings/timestamps.go`).
  if (typeof timezone !== 'string') return undefined;
  if (timezone !== SYSTEM_TIMEZONE && timezone !== 'UTC' && !isPlaceTimezone(timezone)) return undefined;
  if (!FORMATS.has(format) || !PRECISIONS.has(precision)) return undefined;
  return { timezone, format: format as TimestampFormat, precision: precision as number };
}

function writeCachedSettings({ timezone, format, precision }: TimestampSettings) {
  try {
    localStorage.setItem(CACHED_SETTINGS_KEY, JSON.stringify({ timezone, format, precision }));
  } catch {
    // A full store: the next window starts from the defaults.
  }
}

/**
 * The machine's zone: Local-Server's name for it, which the agent writes times in too, when this
 * engine knows that name; else the engine's own, which may be the zone the engine started in.
 */
export function resolveSystemTimezone(reported: string | undefined, engine: string): string {
  return reported && isKnownTimezone(reported) ? reported : engine;
}

/**
 * The style a time is written in. Without settings it is the defaults; a zone this
 * engine does not know, which Go's zone database may hold, writes UTC.
 */
export function styleOf(settings: TimestampStyleSettings | undefined, system: string): TimestampStyle {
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
const TimestampSettingsContext = createContext<TimestampSettingsWatch>({
  settings: undefined,
  phase: 'connecting',
  systemTimezone: 'UTC',
});

// What the style is made from, for a view that writes over a part of it.
const TimestampSourceContext = createContext<{ saved: TimestampStyleSettings; system: string }>({
  saved: DEFAULT_TIMESTAMP_STYLE,
  system: 'UTC',
});

/** Writes every time under it in `style`. */
export function TimestampStyleProvider({ style, children }: { style: TimestampStyle; children: ReactNode }) {
  return <TimestampStyleContext.Provider value={style}>{children}</TimestampStyleContext.Provider>;
}

/** Holds the window's one watch of the timestamp settings. */
export function TimestampSettingsProvider({ children }: { children: ReactNode }) {
  const { data, phase } = useFoldedSubscription({ query: TimestampSettingsStateWatchDocument }, reduceSettings);
  // Only until the first frame: after it, the watch alone decides, a refused replay included.
  const [cached, setCached] = useState(readCachedSettings);
  if (data && cached) setCached(undefined);
  useEffect(() => {
    if (data) writeCachedSettings(data);
  }, [data]);
  // The engine's zone, read once: the fallback until the first frame, and while Local-Server names
  // no zone this engine knows.
  const [engineTimezone] = useState(systemTimezone);
  const system = resolveSystemTimezone(data?.systemTimezone, engineTimezone);
  const saved = data ?? cached ?? DEFAULT_TIMESTAMP_STYLE;
  const { timezone, format, precision } = styleOf(saved, system);
  // Every frame is a new object, and a new style redraws every row and measures the Timestamp
  // column again: the style is a new object only when a value moved.
  const style = useMemo(() => ({ timezone, format, precision }), [timezone, format, precision]);
  const watch = useMemo(() => ({ settings: data, phase, systemTimezone: system }), [data, phase, system]);
  const source = useMemo(() => ({ saved, system }), [saved, system]);
  return (
    <TimestampSettingsContext.Provider value={watch}>
      <TimestampSourceContext.Provider value={source}>
        <TimestampStyleProvider style={style}>{children}</TimestampStyleProvider>
      </TimestampSourceContext.Provider>
    </TimestampSettingsContext.Provider>
  );
}

/** The style every absolute time is written in. A new style is a new object. */
export function useTimestampStyle(): TimestampStyle {
  return useContext(TimestampStyleContext);
}

/** The timestamp settings a view writes over for itself; what it leaves out follows the saved ones. */
export type TimestampChoices = Partial<Pick<TimestampSettings, 'timezone' | 'format' | 'precision'>>;

// The choices that differ from the saved settings.
function differing({ timezone, format, precision }: TimestampChoices, saved: TimestampStyleSettings): TimestampChoices {
  return {
    ...(timezone !== undefined && timezone !== saved.timezone && { timezone }),
    ...(format !== undefined && format !== saved.format && { format }),
    ...(precision !== undefined && precision !== saved.precision && { precision }),
  };
}

/**
 * Drops each choice that matches its saved setting, so it follows that setting again. Called by
 * the component whose state holds the choices, with the setter: it settles them while no viewer
 * is mounted too. It waits for the first frame, since the settings before it are a guess.
 */
export function useSettleTimestampChoices(
  choices: TimestampChoices | undefined,
  setChoices: (choices: TimestampChoices) => void,
): void {
  const { settings } = useContext(TimestampSettingsContext);
  if (!settings || !choices) return;
  const left = differing(choices, settings);
  if (Object.keys(left).length < Object.keys(choices).length) setChoices(left);
}

function useChoicesStyle(choices: TimestampChoices): TimestampStyle {
  const { saved, system } = useContext(TimestampSourceContext);
  const { timezone, format, precision } = styleOf({ ...saved, ...choices }, system);
  return useMemo(() => ({ timezone, format, precision }), [timezone, format, precision]);
}

/** Writes every time under it as a view with `choices` does. */
export function TimestampChoicesProvider({ choices, children }: { choices: TimestampChoices; children: ReactNode }) {
  return <TimestampStyleProvider style={useChoicesStyle(choices)}>{children}</TimestampStyleProvider>;
}

export type TimestampChoicesControl = {
  /** The saved settings under the view's choices. */
  settings: Required<TimestampChoices>;
  /** The app's zone, which stays on offer under another choice. */
  savedTimezone: string;
  /** The machine's zone, as a `system` choice writes times in it. */
  systemTimezone: string;
  /** Whether a choice differs from its saved setting. */
  changed: boolean;
  choose: (choice: TimestampChoices) => void;
  reset: () => void;
};

/** A view's own timestamp settings, and the style they write its times in. Nothing is saved. */
export function useTimestampChoices(
  choices: TimestampChoices,
  onChange: (choices: TimestampChoices) => void,
): TimestampChoicesControl & { style: TimestampStyle } {
  const { saved, system } = useContext(TimestampSourceContext);
  return {
    settings: { ...saved, ...choices },
    savedTimezone: saved.timezone,
    systemTimezone: system,
    style: useChoicesStyle(choices),
    changed: Object.keys(differing(choices, saved)).length > 0,
    choose: (choice) => onChange({ ...choices, ...choice }),
    reset: () => onChange({}),
  };
}

export type TimestampSettingsControl = TimestampSettingsWatch & {
  timezone: Send<string>;
  format: Send<TimestampFormat>;
  precision: Send<number>;
};

/** The settings for Settings to draw, and a send per setting, each writing its own alone. */
export function useTimestampSettingsControl(): TimestampSettingsControl {
  const watch = useContext(TimestampSettingsContext);
  const [, sendTimezone] = useMutationShowingOwnError(TimezoneSetDocument);
  const [, sendFormat] = useMutationShowingOwnError(TimestampFormatSetDocument);
  const [, sendPrecision] = useMutationShowingOwnError(TimestampPrecisionSetDocument);
  const timezone = useSend(useCallback((tz: string) => sendTimezone({ timezone: tz }), [sendTimezone]));
  const format = useSend(useCallback((f: TimestampFormat) => sendFormat({ format: f }), [sendFormat]));
  const precision = useSend(useCallback((digits: number) => sendPrecision({ precision: digits }), [sendPrecision]));
  return { ...watch, timezone, format, precision };
}
