import { useEffect, useId } from 'react';
import { CardSaveBar, SettingsCard, SettingsRow } from '../../ui/settings.tsx';
import { useCardForm } from '../../ui/useCardForm.ts';
import { QueryLoading } from '../../ui/QueryState.tsx';
import { useToast } from '../../ui/toastContext.ts';
import { ReadOnlyNote } from '../settings/ReadOnlyNote.tsx';
import { useSetMemberExtras } from '../../api/hooks/useMembers.ts';
import type { Member } from '../../api/types.ts';
import { useT } from '../../i18n/useT.ts';
import { roleLabel } from '../../i18n/roleLabel.ts';
import { may } from '../../lib/roles.ts';
import { GRANTABLE_EXTRAS, extraLabel, heldExtras, type ExtraPermission } from './extras.ts';

/** inRole reports whether the member's role already holds p: such an
 * extra is never stored (ruling R13), so its box is ticked and disabled. */
function inRole(member: Member, p: ExtraPermission): boolean {
  return may(member.role, p);
}

/**
 * MemberExtras is the member page's card of extra permissions (backlog
 * 3.137a): permissions the member holds on top of their role, one checkbox
 * per permission the server lets a member hold this way, with the card's
 * own save bar. Without members.manage it lists them read-only. Whether the
 * draft is dirty goes up to the page, which guards leaving it.
 */
export function MemberExtras({
  org,
  member,
  canManage,
  loaded,
  onDirtyChange,
}: {
  org: string;
  member: Member;
  canManage: boolean;
  loaded: boolean;
  onDirtyChange: (dirty: boolean) => void;
}) {
  const t = useT();
  const toast = useToast();
  const setExtras = useSetMemberExtras(org);
  const form = useCardForm<ExtraPermission[]>(heldExtras(member), { guard: false });
  const dirty = form.dirty;
  useEffect(() => onDirtyChange(dirty), [dirty, onDirtyChange]);
  useEffect(() => () => onDirtyChange(false), [onDirtyChange]);
  const idBase = useId();
  const x = t.members.extras;

  if (!loaded) {
    return (
      <SettingsCard title={x.title} description={x.description}>
        <div className="px-5 pb-4">
          <QueryLoading />
        </div>
      </SettingsCard>
    );
  }
  if (!canManage) {
    const held = heldExtras(member);
    return (
      <SettingsCard title={x.title} description={x.description} footer={<ReadOnlyNote>{x.readOnly}</ReadOnlyNote>}>
        {held.length === 0 ? (
          <p className="border-t border-border px-5 py-3.5 text-[13px] text-muted-foreground">{x.none}</p>
        ) : (
          held.map((p) => <SettingsRow key={p} label={extraLabel(t, p)} help={x.permissions[p].help} />)
        )}
      </SettingsCard>
    );
  }

  function toggle(p: ExtraPermission, on: boolean) {
    form.setDraft((cur) => GRANTABLE_EXTRAS.filter((q) => (q === p ? on : cur.includes(q))));
  }

  async function save(e: React.FormEvent) {
    e.preventDefault();
    if (!form.dirty) return;
    // An extra the role holds is never sent: the server refuses it.
    const submitted = form.draft.filter((p) => !inRole(member, p));
    try {
      const out = await setExtras.mutateAsync({ userId: member.user_id, extras: submitted });
      form.markSaved(heldExtras(out), submitted);
      toast.show(x.saved);
    } catch (err) {
      toast.show(err instanceof Error ? err.message : x.failed, 'destructive');
    }
  }

  return (
    <form id="member-extras-form" onSubmit={(e) => void save(e)}>
      <SettingsCard
        title={x.title}
        description={x.description}
        footer={
          <CardSaveBar
            formId="member-extras-form"
            dirty={form.dirty}
            saving={setExtras.isPending}
            onDiscard={form.discard}
            saveLabel={x.save}
          />
        }
      >
        {GRANTABLE_EXTRAS.map((p) => {
          const id = `${idBase}-${p}`;
          const included = inRole(member, p);
          const help = included ? (
            <>
              {x.permissions[p].help} {x.inRole(roleLabel(t, member.role))}
            </>
          ) : (
            x.permissions[p].help
          );
          return (
            <SettingsRow key={p} label={extraLabel(t, p)} htmlFor={id} help={help}>
              {(helpId) => (
                <input
                  id={id}
                  type="checkbox"
                  aria-describedby={helpId}
                  checked={included || form.draft.includes(p)}
                  disabled={included}
                  onChange={(e) => toggle(p, e.target.checked)}
                />
              )}
            </SettingsRow>
          );
        })}
      </SettingsCard>
    </form>
  );
}
