import type { StatusComponent } from '../../api/types.ts';
import { useT } from '../../i18n/useT.ts';

/** useTargetLabel names what a component points at, for the admin GUI
 * (never the public page). */
export function useTargetLabel(): (t: StatusComponent['target']) => string {
  const m = useT().statusPages.target;
  return (t) => {
    switch (t.kind) {
      case 'host':
        return m.host(t.host_name ?? '');
      case 'group':
        return m.group(t.group_name ?? '');
      default:
        return m.check(t.check_key ?? '', t.item ?? '', t.host_name ?? '');
    }
  };
}
