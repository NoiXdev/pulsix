import type { RunRequestNotifyInput } from '../../api/hooks/useNotifications.ts';
import { compileWindow, decompileWindow, type WindowDraft } from './alertRoute.ts';

/** NO_ROTATION is the rotation picker's "none". */
export const NO_ROTATION = '';

/** The run request notification card's draft (backlog 2.117). */
export interface RunRequestNotifyDraft {
  channels: string[];
  rotation: string;
  windowOn: boolean;
  window: WindowDraft;
}

/** The window a card starts from when none is stored: working hours on
 * weekdays in the browser's zone. */
export function defaultNotifyWindow(): WindowDraft {
  return { days: ['mon', 'tue', 'wed', 'thu', 'fri'], from: '08:00', until: '18:00', timezone: Intl.DateTimeFormat().resolvedOptions().timeZone };
}

/** fromSetting reads the stored setting into a draft; channel ids sorted so
 * that ticking and unticking one is not a change. */
export function fromSetting(n: {
  channels?: { id: string }[] | null;
  rotation?: { id: string } | null;
  window?: { cron: string; duration_seconds: number; timezone: string } | null;
}): RunRequestNotifyDraft {
  return {
    channels: (n.channels ?? []).map((c) => c.id).sort(),
    rotation: n.rotation?.id ?? NO_ROTATION,
    windowOn: !!n.window,
    window: n.window ? decompileWindow(n.window) : defaultNotifyWindow(),
  };
}

/** toInput is what the card sends: no window when it is switched off, no
 * rotation when none is chosen. */
export function toInput(d: RunRequestNotifyDraft): RunRequestNotifyInput {
  return {
    channels: d.channels,
    ...(d.rotation !== NO_ROTATION ? { rotation_id: d.rotation } : {}),
    ...(d.windowOn ? { window: compileWindow(d.window) } : {}),
  };
}
