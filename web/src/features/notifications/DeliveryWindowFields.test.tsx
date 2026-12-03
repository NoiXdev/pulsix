import { useState } from 'react';
import { describe, expect, it } from 'vitest';
import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { DeliveryWindowFields } from './DeliveryWindowFields.tsx';
import type { WindowDraft } from './alertRoute.ts';

/** Harness holds the draft the way RouteDialog and RunRequestNotifyCard do
 * (controlled) and shows what was committed, so a test asserts the draft
 * the parent receives, not only what the fields display. */
function Harness({ disabled }: { disabled?: boolean }) {
  const [draft, setDraft] = useState<WindowDraft>({ days: ['mon'], from: '08:00', until: '18:00', timezone: 'Europe/Berlin' });
  return (
    <div>
      <DeliveryWindowFields idPrefix="w" legend="Delivery window" draft={draft} onChange={setDraft} disabled={disabled} />
      <pre data-testid="draft">{JSON.stringify(draft)}</pre>
    </div>
  );
}

const committed = () => JSON.parse(screen.getByTestId('draft').textContent ?? '{}') as WindowDraft;

describe('DeliveryWindowFields', () => {
  it('edits the days, the from/until pair and the time zone into one draft', async () => {
    const user = userEvent.setup();
    render(<Harness />);
    expect(screen.getByRole('group', { name: 'Delivery window' })).toBeInTheDocument();
    await user.click(screen.getByRole('checkbox', { name: 'Tue' }));
    await user.click(screen.getByRole('checkbox', { name: 'Mon' }));
    const from = screen.getByLabelText('From');
    await user.clear(from);
    await user.type(from, '07:30');
    const until = screen.getByLabelText('Until');
    await user.clear(until);
    await user.type(until, '20:15');
    const tz = screen.getByLabelText('Timezone');
    await user.clear(tz);
    await user.type(tz, 'UTC');
    expect(committed()).toEqual({ days: ['tue'], from: '07:30', until: '20:15', timezone: 'UTC' });
  });

  it('locks every field while disabled', () => {
    render(<Harness disabled />);
    expect(screen.getByRole('group', { name: 'Delivery window' })).toBeDisabled();
    expect(screen.getByLabelText('From')).toBeDisabled();
    expect(screen.getByLabelText('Until')).toBeDisabled();
  });
});
