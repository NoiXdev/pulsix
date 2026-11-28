/** Git repositories: the list, the create/edit dialog and the field
 * validation preview. */
export const enRepos = {
  list: {
    title: 'Repositories',
    summary: (n: number) => `${n === 1 ? '1 git repository' : `${n} git repositories`} · playbooks reference a path inside one of these checkouts`,
    add: 'Add repository',
    label: 'Repositories',
    count: (n: number) => (n === 1 ? '1 repository' : `${n} repositories`),
    search: 'Search repositories',
    filterPlaceholder: 'Filter repositories…',
    noMatch: 'No repositories match the filters.',
    filters: {
      sync: 'Filter by last sync',
      anySync: 'Any last sync',
      syncState: { ok: 'Synced', failed: 'Failed', never: 'Never synced' },
      credential: 'Filter by credential',
      allCredentials: 'All credentials',
    },
    columns: {
      name: 'Name',
      url: 'URL',
      branch: 'Branch',
      subpath: 'Subpath',
      credential: 'Credential',
      lastSync: 'Last sync',
    },
    managed: 'Installation-managed',
    triggers: 'Triggers',
    deployKey: (name: string) => `${name} (deploy key)`,
    syncFailed: 'failed',
    synced: (date: string) => `synced ${date}`,
    neverSynced: 'never synced',
    syncStarted: (name: string) => `Sync of ${name} started`,
    /** A sync of the repository was already queued; that one opens. */
    syncAlreadyRunning: (name: string) => `A sync of ${name} was already queued`,
    syncError: 'Sync failed',
    sync: 'Sync',
    empty: 'No repositories yet.',
  },
  /** "Make shared": an instance admin turns this organization's own
   * repository into one every organization gets (backlog 2.149). */
  share: {
    action: 'Make shared…',
    title: (name: string) => `Make ${name} shared`,
    intro: 'Every organization gets this repository. Its name, URL, branch and subpath then belong to the installation: they are read-only here and changed under Shared repositories.',
    keeps: 'This organization keeps the repository as it is, with its templates, schedules, triggers, run history and credential.',
    others: (n: number) =>
      n === 0
        ? 'There are no other organizations yet; each new one gets it too.'
        : n === 1
          ? '1 other organization gets it, without a credential: it adds its own.'
          : `${n} other organizations get it, without a credential: each adds its own.`,
    noDelete: 'It can no longer be renamed or deleted inside an organization.',
    nameTaken: (name: string) => `These organizations already have their own repository named ${name}. Rename one of them first:`,
    sameUrl: 'These organizations have their own repository at the same address. They keep it and get the shared one as well:',
    confirm: 'Make shared',
    done: (name: string) => `${name} is now shared with every organization`,
    failed: 'Making the repository shared failed',
  },
  dialog: {
    newTitle: 'New repository',
    managedNote: "Name, URL, branch and subpath belong to the installation's definition.",
    labels: {
      name: 'Name',
      url: 'URL',
      branch: 'Branch',
      subpath: 'Subdirectory',
    },
    placeholders: {
      name: 'infra',
      url: 'https://git.example/acme/infra.git',
      branch: 'main',
      subpath: 'ansible/ (optional)',
    },
    credential: 'Credential',
    credentialNone: '— none —',
    newCredential: 'New credential…',
    credentialHint: 'Deploy key or token the checkout authenticates with.',
    vaultHelp: 'Labelled vault passwords a run receives.',
    hostKey: 'Git server key',
    pinned: 'pinned on first sync — a changed key blocks every fetch',
    notPinned: 'not pinned yet — the first successful sync pins it',
    pinCleared: 'Key pin cleared — the next sync re-pins the server',
    unpinFailed: 'Unpinning failed',
    unpin: 'Unpin key',
    saved: (name: string) => `Repository ${name} saved`,
    created: (name: string) => `Repository ${name} created`,
    saveFailed: 'Saving failed',
    confirmDelete: (name: string) => `Delete repository ${name}?`,
    deleted: (name: string) => `Repository ${name} deleted`,
    deleteFailed: 'Deleting failed',
    save: 'Save repository',
    create: 'Create repository',
  },
  validate: {
    name: 'invalid name: must be lowercase letters, digits, dots, underscores or hyphens (1–63 characters), starting with a letter or digit',
    urlForm: 'invalid url: must be an https:// URL, an ssh:// URL or an SCP-like git URL',
    urlWhitespace: 'invalid url: must not contain whitespace',
    urlLength: (max: number) => `invalid url: exceeds ${max} characters`,
    branch: 'invalid branch: may contain letters, digits, dots, slashes and hyphens (1–100 characters), no ".."',
    subpath: 'invalid subpath: may be empty or contain letters, digits, dots, underscores, slashes and hyphens (up to 200 characters), no ".."',
  },
};
