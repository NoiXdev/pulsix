import { describe, expect, it, vi } from 'vitest';
import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { RunStartActions, RunStartFacts } from './run-start.tsx';

describe('RunStartActions', () => {
  it('offers Cancel, Start as dry run and Start run, and says which was pressed', async () => {
    const user = userEvent.setup();
    const onStart = vi.fn();
    const onCancel = vi.fn();
    render(<RunStartActions onCancel={onCancel} onStart={onStart} />);
    expect(screen.getAllByRole('button').map((b) => b.textContent?.trim())).toEqual(['Cancel', 'Start as dry run', 'Start run']);
    await user.click(screen.getByRole('button', { name: 'Start as dry run' }));
    await user.click(screen.getByRole('button', { name: 'Start run' }));
    await user.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(onStart.mock.calls).toEqual([['dry'], ['run']]);
    expect(onCancel).toHaveBeenCalledOnce();
  });

  it('focuses Cancel when asked, with the attribute a modal dialog honours', () => {
    render(<RunStartActions onCancel={() => undefined} onStart={() => undefined} focusCancel />);
    const cancel = screen.getByRole('button', { name: 'Cancel' });
    expect(cancel).toHaveFocus();
    expect(cancel).toHaveAttribute('autofocus');
  });

  it('is never a submit button: Enter in a field starts nothing', async () => {
    const user = userEvent.setup();
    const onStart = vi.fn();
    render(
      <form onSubmit={(e) => e.preventDefault()}>
        <input aria-label="Field" />
        <input aria-label="Other" />
        <RunStartActions onCancel={() => undefined} onStart={onStart} />
      </form>,
    );
    await user.type(screen.getByLabelText('Field'), 'x{Enter}');
    expect(onStart).not.toHaveBeenCalled();
    for (const b of screen.getAllByRole('button')) expect(b).toHaveAttribute('type', 'button');
  });

  it('hides the dry run with its reason, and disables starts while busy', () => {
    const { rerender } = render(<RunStartActions onCancel={() => undefined} onStart={() => undefined} noDryRun="No dry run here." />);
    expect(screen.queryByRole('button', { name: 'Start as dry run' })).toBeNull();
    expect(screen.getByRole('note')).toHaveTextContent('No dry run here.');
    rerender(<RunStartActions onCancel={() => undefined} onStart={() => undefined} busy />);
    expect(screen.getByRole('button', { name: 'Start run' })).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Start as dry run' })).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Cancel' })).toBeEnabled();
  });
});

describe('RunStartFacts', () => {
  it('lists each label with its value, and nothing when empty', () => {
    const { container, rerender } = render(<RunStartFacts label="What runs" items={[{ label: 'Template', value: 'deploy' }]} />);
    const list = screen.getByLabelText('What runs');
    expect(list.querySelector('dt')).toHaveTextContent('Template');
    expect(list.querySelector('dd')).toHaveTextContent('deploy');
    rerender(<RunStartFacts items={[]} />);
    expect(container).toBeEmptyDOMElement();
  });
});
