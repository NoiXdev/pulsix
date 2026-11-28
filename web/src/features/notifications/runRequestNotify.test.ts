import { describe, expect, it } from 'vitest';
import { fromSetting, NO_ROTATION, toInput } from './runRequestNotify.ts';

describe('run request notification draft', () => {
  it('sends neither a rotation nor a window that is not chosen', () => {
    const d = fromSetting({ channels: [{ id: 'b' }, { id: 'a' }] });
    expect(d.channels).toEqual(['a', 'b']);
    expect(d.rotation).toBe(NO_ROTATION);
    expect(toInput(d)).toEqual({ channels: ['a', 'b'] });
  });

  it('round-trips a rotation and a window', () => {
    const window = { cron: '0 7 * * 1,2,3,4,5', duration_seconds: 39600, timezone: 'Europe/Berlin' };
    const d = fromSetting({ channels: null, rotation: { id: 'r1' }, window });
    expect(d.windowOn).toBe(true);
    expect(d.window).toMatchObject({ from: '07:00', until: '18:00', timezone: 'Europe/Berlin' });
    expect(toInput(d)).toEqual({ channels: [], rotation_id: 'r1', window });
  });
});
