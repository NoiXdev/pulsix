import type { Messages } from '../types.ts';

export const dePush: Messages['push'] = {
  title: 'Browser-Benachrichtigungen',
  description:
    'Systembenachrichtigungen von Pulsix in den Browsern, in denen du sie einschaltest – auch wenn kein Pulsix-Tab offen ist. Was deine Browser erreicht, stellst du oben in der Spalte „Browser“ ein.',
  turnOn: 'Für diesen Browser einschalten',
  onHere: 'Für diesen Browser eingeschaltet',
  denied:
    'Benachrichtigungen von Pulsix sind in diesem Browser blockiert. Erlaube sie in den Website-Einstellungen des Browsers und schalte sie dann hier ein.',
  dismissed: 'Der Browser hat Benachrichtigungen nicht erlaubt.',
  failed: 'Benachrichtigungen konnten für diesen Browser nicht eingeschaltet werden.',
  unsupported: {
    insecure: 'Browser-Benachrichtigungen funktionieren nur, wenn Pulsix über HTTPS geöffnet wird.',
    homeScreen:
      'Auf iPhone und iPad funktionieren Browser-Benachrichtigungen nur, wenn Pulsix zum Home-Bildschirm hinzugefügt ist: Tippe auf „Teilen“, dann „Zum Home-Bildschirm“, und öffne Pulsix von dort.',
    browser: 'Dieser Browser kann keine Benachrichtigungen von Pulsix anzeigen.',
  },
  limits: 'Browser-Benachrichtigungen brauchen HTTPS. Auf iPhone und iPad funktionieren sie nur, wenn Pulsix zum Home-Bildschirm hinzugefügt ist.',
  unreachable:
    'Dieser Server erreicht die Push-Dienste der Browser nicht, daher werden keine Browser-Benachrichtigungen zugestellt. Bitte eine Administratorin oder einen Administrator, dem Server die Verbindung zu ihnen zu erlauben.',
  browsers: 'Deine Browser',
  none: 'Browser-Benachrichtigungen sind noch in keinem Browser eingeschaltet.',
  unknownBrowser: 'Unbekannter Browser',
  name: (browser: string, system: string) => (system ? `${browser} unter ${system}` : browser),
  thisBrowser: 'Dieser Browser',
  added: (when: string) => `Hinzugefügt ${when}`,
  lastDelivered: (when: string) => `zuletzt zugestellt ${when}`,
  nothingYet: 'noch nichts zugestellt',
  remove: 'Entfernen',
  removeLabel: (name: string) => `${name} entfernen`,
  removeFailed: 'Der Browser konnte nicht entfernt werden',
  test: 'Testbenachrichtigung senden',
  testSent: (n: number) => (n === 1 ? 'Testbenachrichtigung an 1 Browser gesendet' : `Testbenachrichtigung an ${n} Browser gesendet`),
  testRemoved: (n: number) =>
    n === 1
      ? '1 Browser nimmt keine Benachrichtigungen mehr an und wurde entfernt'
      : `${n} Browser nehmen keine Benachrichtigungen mehr an und wurden entfernt`,
  tooOften: 'Zu viele Versuche. Versuche es in einer Minute noch einmal.',
  testFailed: 'Die Testbenachrichtigung konnte nicht zugestellt werden',
  log: {
    title: 'Letzte Browser-Benachrichtigungen',
    description: 'Die Benachrichtigungen an deine Browser, die neuesten zuerst.',
    empty: 'Noch keine Browser-Benachrichtigungen.',
    loadFailed: 'Deine letzten Browser-Benachrichtigungen konnten nicht geladen werden.',
    status: {
      pending: 'Wird gesendet',
      sent: 'Gesendet',
      failed: 'Fehlgeschlagen',
      skipped: 'Nicht gesendet',
      cancelled: 'Abgebrochen',
    },
    hints: {
      skipped: 'Nicht gesendet, weil du nicht mehr sehen kannst, worum es ging.',
      cancelled: 'Nicht gesendet, weil du diese Benachrichtigung ausgeschaltet hast, bevor sie rausging.',
    },
    hidden: 'Eine Benachrichtigung, die du nicht mehr sehen kannst',
  },
};
