import { useState, type ReactNode } from 'react';
import type { Template } from '../../api/types.ts';
import { RunTemplateConfirmDialog } from '../runs/start/RunTemplateConfirmDialog.tsx';

/**
 * useRunTemplate is how a person starts a job template from a list or a
 * page: `run(tpl)` never starts anything by itself, it opens the run start
 * question (`dialog`, backlog 2.150) that shows what will run, the hosts it
 * enrols the agent on and the follow-ups for this run, and offers Start
 * run, Start as dry run and Cancel. The templates list's Run, the template
 * page's Run and the playbook page's Used-by menu share it.
 */
export function useRunTemplate(org: string): { run: (tpl: Template) => void; isPending: boolean; dialog: ReactNode } {
  const [asking, setAsking] = useState<Template | null>(null);
  return {
    run: setAsking,
    isPending: false,
    dialog: asking && <RunTemplateConfirmDialog org={org} template={asking} onClose={() => setAsking(null)} />,
  };
}
