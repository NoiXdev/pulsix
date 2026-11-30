/** Browser notifications on the person's Notifications page (backlog 4.44c). */
export const enPush = {
  title: 'Browser notifications',
  description:
    'System notifications from Pulsix in the browsers you turn them on in, even when no Pulsix tab is open. What reaches your browsers is set in the Browser column above.',
  turnOn: 'Turn on for this browser',
  onHere: 'On for this browser',
  denied: 'Notifications are blocked for Pulsix in this browser. Allow them in the browser’s site settings, then turn them on here.',
  dismissed: 'The browser did not allow notifications.',
  failed: 'Notifications could not be turned on for this browser.',
  unsupported: {
    insecure: 'Browser notifications work only when Pulsix is opened over HTTPS.',
    homeScreen:
      'On iPhone and iPad, browser notifications work only when Pulsix is added to the home screen: tap Share, then Add to Home Screen, and open Pulsix from there.',
    browser: 'This browser cannot show notifications from Pulsix.',
  },
  limits: 'Browser notifications need HTTPS. On iPhone and iPad they work only when Pulsix is added to the home screen.',
  unreachable:
    'This server cannot reach the browsers’ push services, so browser notifications are not delivered. Ask an administrator to let the server connect to them.',
  browsers: 'Your browsers',
  none: 'Browser notifications are not turned on in any browser yet.',
  unknownBrowser: 'Unknown browser',
  name: (browser: string, system: string) => (system ? `${browser} on ${system}` : browser),
  thisBrowser: 'This browser',
  added: (when: string) => `Added ${when}`,
  lastDelivered: (when: string) => `last delivered ${when}`,
  nothingYet: 'nothing delivered yet',
  remove: 'Remove',
  removeLabel: (name: string) => `Remove ${name}`,
  removeFailed: 'The browser could not be removed',
  test: 'Send a test notification',
  testSent: (n: number) => (n === 1 ? 'Test notification sent to 1 browser' : `Test notification sent to ${n} browsers`),
  testRemoved: (n: number) =>
    n === 1 ? '1 browser no longer takes notifications and was removed' : `${n} browsers no longer take notifications and were removed`,
  tooOften: 'Too many attempts. Try again in a minute.',
  testFailed: 'The test notification could not be delivered',
  log: {
    title: 'Recent browser notifications',
    description: 'The notifications sent to your browsers, newest first.',
    empty: 'No browser notifications yet.',
    loadFailed: 'Your recent browser notifications could not be loaded.',
    status: {
      pending: 'Sending',
      sent: 'Sent',
      failed: 'Failed',
      skipped: 'Not sent',
      cancelled: 'Cancelled',
    } as Record<string, string>,
    hints: {
      skipped: 'Not sent because you can no longer see what it was about.',
      cancelled: 'Not sent because you turned this notification off before it went.',
    } as Record<string, string>,
    hidden: 'A notification you can no longer see',
  },
};
