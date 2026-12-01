import { useQuery } from '@tanstack/react-query';
import { useNavigate } from '@tanstack/react-router';
import { fetchIncidentSuggestion, type IncidentSubject } from '../../../api/hooks/useIncidents.ts';
import { useT } from '../../../i18n/useT.ts';
import { Dialog } from '../../../ui/dialog.tsx';
import { Button } from '../../../ui/button.tsx';
import { useToast } from '../../../ui/toastContext.ts';
import { IncidentDialog } from './IncidentDialog.tsx';

/**
 * NewIncidentFrom is "Create incident" on a host, a monitoring group or
 * an alert (plan 5B R8, R18): it asks which pages and components show the
 * subject, then opens the incident dialog with them ticked (and the alert
 * linked). A saved incident opens on its own page.
 */
export function NewIncidentFrom({ org, subject, onClose }: { org: string; subject: IncidentSubject; onClose: () => void }) {
  const t = useT();
  const toast = useToast();
  const navigate = useNavigate();
  const suggestion = useQuery({
    queryKey: ['incidents', org, 'suggest', subject],
    queryFn: () => fetchIncidentSuggestion(org, subject),
    staleTime: 0,
  });

  if (suggestion.isError) {
    return (
      <Dialog open onClose={onClose} title={t.incidents.dialog.createTitle}>
        <div className="flex flex-col gap-3">
          <p role="alert" className="text-xs text-[var(--px-crit)]">
            {suggestion.error instanceof Error ? suggestion.error.message : t.incidents.dialog.suggestFailed}
          </p>
          <div className="flex justify-end">
            <Button type="button" onClick={onClose}>
              {t.common.close}
            </Button>
          </div>
        </div>
      </Dialog>
    );
  }
  if (!suggestion.data) return null;
  return (
    <IncidentDialog
      org={org}
      prefill={{
        pageIds: suggestion.data.page_ids ?? [],
        componentIds: suggestion.data.component_ids ?? [],
        alertId: 'alertId' in subject ? subject.alertId : undefined,
      }}
      onClose={onClose}
      onSaved={(inc) => {
        toast.show(t.incidents.page.saved);
        void navigate({ to: '/o/$org/status-pages/incidents/$id', params: { org, id: inc.id } });
      }}
    />
  );
}
