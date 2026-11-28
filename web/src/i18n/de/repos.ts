import type { Messages } from '../types.ts';

export const deRepos: Messages['repos'] = {
  list: {
    title: 'Repositories',
    summary: (n: number) =>
      n === 1
        ? '1 Git-Repository · Playbooks verweisen auf einen Pfad in einem dieser Checkouts'
        : `${n} Git-Repositories · Playbooks verweisen auf einen Pfad in einem dieser Checkouts`,
    add: 'Repository hinzufügen',
    label: 'Repositories',
    count: (n: number) => (n === 1 ? '1 Repository' : `${n} Repositories`),
    search: 'Repositories durchsuchen',
    filterPlaceholder: 'Repositories filtern…',
    noMatch: 'Keine Repositories passen zu den Filtern.',
    filters: {
      sync: 'Nach letzter Synchronisierung filtern',
      anySync: 'Jede Synchronisierung',
      syncState: { ok: 'Synchronisiert', failed: 'Fehlgeschlagen', never: 'Nie synchronisiert' },
      credential: 'Nach Zugangsdaten filtern',
      allCredentials: 'Alle Zugangsdaten',
    },
    columns: {
      name: 'Name',
      url: 'URL',
      branch: 'Branch',
      subpath: 'Unterverzeichnis',
      credential: 'Zugangsdaten',
      lastSync: 'Letzte Synchronisierung',
    },
    managed: 'Von der Installation verwaltet',
    triggers: 'Trigger',
    deployKey: (name: string) => `${name} (Deploy-Key)`,
    syncFailed: 'fehlgeschlagen',
    synced: (date: string) => `synchronisiert ${date}`,
    neverSynced: 'nie synchronisiert',
    syncStarted: (name: string) => `Synchronisierung von ${name} gestartet`,
    syncAlreadyRunning: (name: string) => `Eine Synchronisierung von ${name} war bereits eingeplant`,
    syncError: 'Synchronisierung fehlgeschlagen',
    sync: 'Synchronisieren',
    empty: 'Noch keine Repositories.',
  },
  share: {
    action: 'Für alle freigeben…',
    title: (name: string) => `${name} für alle freigeben`,
    intro: 'Jede Organisation erhält dieses Repository. Name, URL, Branch und Unterpfad gehören dann der Installation: Sie sind hier schreibgeschützt und werden unter Gemeinsame Repositories geändert.',
    keeps: 'Diese Organisation behält das Repository wie es ist, mit seinen Vorlagen, Zeitplänen, Triggern, dem Lauf-Verlauf und seinen Zugangsdaten.',
    others: (n: number) =>
      n === 0
        ? 'Es gibt noch keine weiteren Organisationen; jede neue erhält es ebenfalls.'
        : n === 1
          ? '1 weitere Organisation erhält es, ohne Zugangsdaten: Sie hinterlegt ihre eigenen.'
          : `${n} weitere Organisationen erhalten es, ohne Zugangsdaten: Jede hinterlegt ihre eigenen.`,
    noDelete: 'Innerhalb einer Organisation kann es dann nicht mehr umbenannt oder gelöscht werden.',
    nameTaken: (name: string) => `Diese Organisationen haben bereits ein eigenes Repository namens ${name}. Benennen Sie zuerst eines davon um:`,
    sameUrl: 'Diese Organisationen haben ein eigenes Repository mit derselben Adresse. Sie behalten es und erhalten zusätzlich das gemeinsame:',
    confirm: 'Für alle freigeben',
    done: (name: string) => `${name} ist jetzt für jede Organisation freigegeben`,
    failed: 'Freigeben des Repositorys fehlgeschlagen',
  },
  dialog: {
    newTitle: 'Neues Repository',
    managedNote: 'Name, URL, Branch und Unterverzeichnis gehören zur Definition der Installation.',
    labels: {
      name: 'Name',
      url: 'URL',
      branch: 'Branch',
      subpath: 'Unterverzeichnis',
    },
    placeholders: {
      name: 'infra',
      url: 'https://git.example/acme/infra.git',
      branch: 'main',
      subpath: 'ansible/ (optional)',
    },
    credential: 'Zugangsdaten',
    credentialNone: '– keine –',
    newCredential: 'Neue Zugangsdaten…',
    credentialHint: 'Deploy-Key oder Token, mit dem sich der Checkout authentifiziert.',
    vaultHelp: 'Vault-Passwörter mit Bezeichnung, die ein Lauf erhält.',
    hostKey: 'Git-Server-Schlüssel',
    pinned: 'bei der ersten Synchronisierung angeheftet – ein geänderter Schlüssel blockiert jeden Abruf',
    notPinned: 'noch nicht angeheftet – die erste erfolgreiche Synchronisierung heftet ihn an',
    pinCleared: 'Anheftung des Schlüssels gelöst – die nächste Synchronisierung heftet den Server erneut an',
    unpinFailed: 'Die Anheftung konnte nicht gelöst werden',
    unpin: 'Schlüssel lösen',
    saved: (name: string) => `Repository ${name} gespeichert`,
    created: (name: string) => `Repository ${name} angelegt`,
    saveFailed: 'Speichern fehlgeschlagen',
    confirmDelete: (name: string) => `Repository ${name} löschen?`,
    deleted: (name: string) => `Repository ${name} gelöscht`,
    deleteFailed: 'Löschen fehlgeschlagen',
    save: 'Repository speichern',
    create: 'Repository anlegen',
  },
  validate: {
    name: 'ungültiger Name: muss aus Kleinbuchstaben, Ziffern, Punkten, Unterstrichen oder Bindestrichen bestehen (1–63 Zeichen) und mit einem Buchstaben oder einer Ziffer beginnen',
    urlForm: 'ungültige URL: muss eine https://-URL, eine ssh://-URL oder eine SCP-artige Git-URL sein',
    urlWhitespace: 'ungültige URL: darf keine Leerzeichen enthalten',
    urlLength: (max: number) => `ungültige URL: länger als ${max} Zeichen`,
    branch: 'ungültiger Branch: darf Buchstaben, Ziffern, Punkte, Schrägstriche und Bindestriche enthalten (1–100 Zeichen), kein „..“',
    subpath: 'ungültiges Unterverzeichnis: darf leer sein oder Buchstaben, Ziffern, Punkte, Unterstriche, Schrägstriche und Bindestriche enthalten (bis zu 200 Zeichen), kein „..“',
  },
};
