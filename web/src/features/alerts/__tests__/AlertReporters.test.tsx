import { describe, expect, it } from 'vitest';
import { render, screen, within } from '@testing-library/react';
import { AlertReporters } from '../AlertReporters.tsx';

describe('AlertReporters', () => {
  it('lists which node reports what about a cluster alert (backlog 3.133a)', () => {
    render(
      <AlertReporters
        reporters={[
          { node: 'pve1', host_id: 'h1', state: 'crit', since: '2026-11-27T10:00:00Z', value: 0 },
          { node: 'pve2', host_id: 'h2', state: 'ok', since: '2026-11-27T10:00:00Z', label: 'HEALTH_OK' },
        ]}
      />,
    );
    const list = screen.getByTestId('alert-reporters');
    expect(within(list).getByText('Reported by')).toBeInTheDocument();
    expect(within(list).getByText('pve1')).toBeInTheDocument();
    expect(within(list).getByText('0')).toBeInTheDocument();
    expect(within(list).getByText('HEALTH_OK')).toBeInTheDocument();
  });

  it('says when no node reports it', () => {
    render(<AlertReporters reporters={[]} />);
    expect(screen.getByText('No node reports this right now.')).toBeInTheDocument();
  });
});
