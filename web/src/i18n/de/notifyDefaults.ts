import type { Messages } from '../types.ts';

export const deNotifyDefaults: Messages['notifyDefaults'] = {
  tab: 'Standard-Benachrichtigungen',
  org: {
    title: 'Standard-Benachrichtigungen',
    description:
      'Was jedes Mitglied dieser Organisation persönlich erreicht, solange es nichts anderes wählt. Das sind nur Vorgaben: Jedes Mitglied kann jede Einstellung auf seiner eigenen Seite „Benachrichtigungen“ ändern.',
    matrixTitle: 'Vorgaben für Mitglieder',
    emailHint: 'Wird E-Mail hier eingeschaltet, geht Mail an jedes Mitglied, das nichts anderes gewählt hat.',
    pushHint:
      'Eine Browser-Vorgabe erreicht jedes Mitglied, das Browser-Benachrichtigungen in einem Browser eingeschaltet und nichts anderes gewählt hat.',
    readOnly: 'Nur Administratoren dieser Organisation können die Vorgaben ändern.',
  },
  instance: {
    title: 'Standard-Benachrichtigungen',
    description:
      'Was jede Person in dieser Installation erreicht, solange weder ihre Organisation noch sie selbst etwas anderes wählt. Das sind nur Vorgaben: Jede Person kann jede Einstellung auf ihrer eigenen Seite „Benachrichtigungen“ ändern.',
    matrixTitle: 'Vorgaben für alle',
    emailHint: 'Wird E-Mail hier eingeschaltet, geht Mail an jede Person, die nichts anderes gewählt hat.',
    pushHint:
      'Eine Browser-Vorgabe erreicht jede Person, die Browser-Benachrichtigungen in einem Browser eingeschaltet und nichts anderes gewählt hat.',
  },
  resolves: (on: boolean, source: string) => `${on ? 'An' : 'Aus'} · ${source}`,
  sources: {
    org: 'von dieser Organisation festgelegt',
    installation: 'Vorgabe dieser Installation',
  },
  offeredTo: {
    run_request_waiting: 'Für Mitglieder, die Läufe freigeben dürfen.',
    device_waiting: 'Für Mitglieder, die Geräte freigeben dürfen.',
    alert_resolved: 'Nur für Alarme, über die das Mitglied informiert wurde.',
  },
  saveFailed: 'Die Vorgabe konnte nicht gespeichert werden',
};
