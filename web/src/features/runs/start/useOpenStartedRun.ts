import { useNavigate } from '@tanstack/react-router';
import { useToast } from '../../../ui/toastContext.ts';

/** useOpenStartedRun says a run started (`message`) and moves to the run
 * view of its first job, the landing every run start shares. */
export function useOpenStartedRun(org: string): (jobs: readonly { id: string }[] | null | undefined, message: string) => Promise<void> {
  const navigate = useNavigate();
  const toast = useToast();
  return async (jobs, message) => {
    toast.show(message);
    const first = jobs?.[0];
    if (first) await navigate({ to: '/o/$org/runs/$id', params: { org, id: first.id } });
  };
}
