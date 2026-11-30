import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect } from 'vitest';

/** The run start question for `name` ("Start <name>?", backlog 2.150). */
export function findRunStart(name: string): Promise<HTMLElement> {
  return screen.findByRole('dialog', { name: `Start ${name}?` });
}

/** Presses the dialog's Start run (or Start as dry run with `dry`) once it
 * can be pressed: Start run waits for the enrollment preview. */
export async function pressStart(dialog: HTMLElement, dry = false): Promise<void> {
  const button = within(dialog).getByRole('button', { name: dry ? 'Start as dry run' : 'Start run' });
  await waitFor(() => expect(button).toBeEnabled());
  await userEvent.setup().click(button);
}
