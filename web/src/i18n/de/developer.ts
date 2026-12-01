import type { Messages } from '../types.ts';

/** Siehe en/developer.ts. Werkzeugnamen, -titel, -beschreibungen und
 * Feldbeschreibungen bleiben Englisch: Das ist der Text, den der Assistent
 * liest. */
export const deDeveloper: Messages['developer'] = {
  title: 'Entwickler',
  summary: 'Auf Pulsix aufbauen: die API für Skripte und Integrationen und die Werkzeuge, die ein KI-Assistent nutzen kann.',
  tabsLabel: 'Entwicklerbereiche',
  tabs: { api: 'API', mcp: 'MCP' },
  api: {
    explorerTitle: 'API-Explorer',
    explorerText:
      'Jeder Endpunkt mit seinen Feldern und eine Konsole, die Anfragen mit deiner aktuellen Sitzung sendet. Er öffnet sich in einem neuen Tab.',
    openExplorer: 'API-Explorer öffnen',
    description: 'API-Beschreibung (JSON)',
    tokensTitle: 'Anmelden aus einem Skript',
    tokensText: 'Skripte und Integrationen melden sich statt mit einer Sitzung mit einem API-Token an:',
    personalTokens: 'dein eigenes Token unter Mein Konto → API-Tokens',
    orgTokens: 'ein Organisations-Token unter Einstellungen → API-Tokens',
    orgTokensAdmin: 'ein Organisations-Token, das ein Admin unter Einstellungen → API-Tokens anlegt',
  },
  mcp: {
    on: 'Assistenten-Zugang an',
    off: 'Assistenten-Zugang aus',
    switchOn: 'Assistenten mit einem Token dieser Organisation können sich verbinden.',
    switchOff: 'Kein Assistent kann sich verbinden, bis ein Admin den Assistenten-Zugang einschaltet:',
    switchOffNoLink: 'Kein Assistent kann sich verbinden, bis ein Admin den Assistenten-Zugang einschaltet.',
    switchLink: 'Einstellungen → Allgemein',
    connectTitle: 'Einen Assistenten verbinden',
    orgEndpoint: 'Adresse für ein Organisations-Assistenten-Token',
    personalEndpoint: 'Adresse für dein persönliches Assistenten-Token in dieser Organisation',
    copyAddress: (what: string) => `Adresse kopieren: ${what}`,
    tokensText: 'Lege zuerst ein Assistenten-Token an:',
    personalToken: 'dein eigenes unter Mein Konto → API-Tokens, das in deinem Namen handelt',
    orgToken: 'ein Organisations-Token unter Einstellungen → API-Tokens',
    orgTokenAdmin: 'ein Organisations-Token, das ein Admin unter Einstellungen → API-Tokens anlegt',
    guideHint: 'Im Menü jedes Assistenten-Tokens führt eine Anleitung Schritt für Schritt durch das Verbinden.',
    toolsTitle: (n: number) => (n === 1 ? '1 Werkzeug' : `${n} Werkzeuge`),
    englishNote:
      'Namen, Titel, Beschreibungen und Felder der Werkzeuge stehen auf Englisch: Das ist der Text, den der Assistent liest.',
    offerNote:
      'Ein Assistent bekommt ein Werkzeug nur angeboten, wenn sein Token den Bereich des Werkzeugs hat und die Rolle des Tokens ihn abdeckt. Werkzeuge, die deine Rolle nicht nutzen kann, sagen, was sie brauchen.',
    readOnly: 'Liest',
    write: 'Ändert',
    destructive: 'Nicht rückgängig zu machen',
    personalOnly: 'Nur persönliches Token',
    needs: (role: string) => `Braucht ${role}`,
    needsOrExtra: (role: string, extra: string) => `Braucht ${role} oder die zusätzliche Berechtigung ${extra}`,
    permissions: 'Berechtigungen',
    minimumRole: 'Mindestrolle',
    fields: (n: number) => (n === 1 ? '1 Feld' : `${n} Felder`),
    noFields: 'Keine Felder',
    field: 'Feld',
    type: 'Typ',
    required: 'Pflicht',
    optional: 'optional',
    unavailable: 'Deine Rolle kann dieses Werkzeug nicht nutzen.',
  },
};
