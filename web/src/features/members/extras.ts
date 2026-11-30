import type { Member } from '../../api/types.ts';
import type { Messages } from '../../i18n/types.ts';

/** A permission a member can hold on top of their role (backlog 3.137a):
 * the server's allow-list, as the generated schema types it. */
export type ExtraPermission = Member['extra_permissions'][number];

/** The permissions a member can hold on top of their role, in the order the
 * member page lists them. The server's allow-list
 * (internal/tenancy/extras.go) decides; a later permission is added there,
 * here and to `members.extras.permissions` in both catalogues. */
export const GRANTABLE_EXTRAS: readonly ExtraPermission[] = ['devices.approve'];

/** The member's extras that this build can name, in GRANTABLE_EXTRAS order;
 * a list missing from an older response counts as none. */
export function heldExtras(member: Pick<Member, 'extra_permissions'>): ExtraPermission[] {
  const held = member.extra_permissions ?? [];
  return GRANTABLE_EXTRAS.filter((p) => held.includes(p));
}

/** The label of an extra permission in the active language. */
export function extraLabel(t: Messages, p: ExtraPermission): string {
  return t.members.extras.permissions[p].label;
}
