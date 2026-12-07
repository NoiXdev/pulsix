import { Link } from '@tanstack/react-router';
import { Pill } from '../../ui/badge.tsx';
import { useOrgRunNotifications } from '../../api/hooks/useNotifications.ts';
import { useT } from '../../i18n/useT.ts';
import { CATEGORY_TONE as TONE, type Category } from './notifyCategory.ts';

/** OrgRunRulesList shows the organization's run rules read-only (backlog
 * 2.157) where a template's own rules are edited: they apply to the
 * template's runs too. Administrators change them on Settings →
 * Notifications, which the list links to. Reading them needs
 * channels.read; the caller renders the list only then. */
export function OrgRunRulesList({ org }: { org: string }) {
  const t = useT();
  const m = t.templates.page.notifications;
  const label = t.notifications.ruleEditor.category;
  const rules = useOrgRunNotifications(org);
  const list = rules.data?.rules ?? [];
  return (
    <section aria-label={m.orgTitle} className="flex flex-col gap-1.5">
      <span className="text-[11px] font-medium text-muted-foreground">{m.orgTitle}</span>
      {rules.isError && (
        <p role="alert" className="text-xs text-destructive">
          {m.orgFailed}
        </p>
      )}
      {rules.data && list.length === 0 && <p className="text-xs text-muted-foreground">{m.orgNone}</p>}
      {list.map((r) => (
        <div key={r.on} className="flex items-center gap-2 text-xs">
          <Pill tone={TONE[r.on as Category]}>{label[r.on as Category]}</Pill>
          <span>→ {(r.channels ?? []).map((c) => c.name).join(', ')}</span>
        </div>
      ))}
      <Link to="/o/$org/settings/notifications" params={{ org }} className="self-start text-xs text-primary hover:underline">
        {m.orgLink}
      </Link>
    </section>
  );
}
