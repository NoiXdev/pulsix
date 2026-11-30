import { useEffect } from 'react';
import { useConfirmPushBrowser } from '../../api/hooks/usePush.ts';
import * as browser from './pushBrowser.ts';

/**
 * PushBinding tells the server, once per page load, which push
 * subscription this browser holds (backlog 4.44c R6): the person's own
 * follows the current session, so signing out removes it; another
 * person's subscription of this browser is dropped. It sends nothing when
 * the browser has none, and renders nothing.
 */
export function PushBinding() {
  const { mutate } = useConfirmPushBrowser();
  useEffect(() => {
    if (browser.unsupported()) return;
    let gone = false;
    browser
      .current()
      .then((sub) => {
        if (!gone && sub) mutate(sub.endpoint);
      })
      .catch(() => {});
    return () => {
      gone = true;
    };
  }, [mutate]);
  return null;
}
