import { useEffect, useState } from 'react';
import { useConfirmPushBrowser, usePushStatus } from '../../api/hooks/usePush.ts';
import * as browser from './pushBrowser.ts';

/**
 * PushBinding tells the server, once per page load, which push
 * subscription this browser holds (backlog 4.44c R6): the person's own
 * follows the current session, so signing out removes it; another
 * person's subscription of this browser is dropped. The browser's keys go
 * with it as proof (fix round 1, F5). It asks nothing when the browser
 * holds no subscription, and sends nothing while push is off on the
 * installation (F11). It renders nothing.
 */
export function PushBinding() {
  const [local, setLocal] = useState<browser.BrowserSubscription | null>(null);
  const status = usePushStatus({ enabled: !!local });
  const { mutate } = useConfirmPushBrowser();
  useEffect(() => {
    if (browser.unsupported()) return;
    let gone = false;
    browser
      .current()
      .then((sub) => !gone && setLocal(sub))
      .catch(() => {});
    return () => {
      gone = true;
    };
  }, []);
  const enabled = status.data?.enabled === true;
  useEffect(() => {
    if (local && enabled) mutate(local);
  }, [local, enabled, mutate]);
  return null;
}
