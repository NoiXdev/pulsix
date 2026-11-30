/**
 * The Triggers dialog of a job template or repository: incoming webhooks,
 * their delivery log and the sender setup. Trigger names, URLs, header
 * names, CIDRs, mapping paths and the reason text the server sends are
 * data and never keys. Sender presets and delivery outcomes the API sends
 * are mapped to a label. The copy-ready sender snippets stay as they are,
 * since they name fields of the sender's own interface; only their
 * placeholder is a key.
 */
export const enTriggers = {
  dialogTitle: (name: string) => `Triggers · ${name}`,
  hintRun: 'Manual runs use the Run button; schedules live on the Schedules page.',
  hintRepo: 'Sync the repository on every push.',
  none: 'No incoming webhooks yet.',
  newTrigger: 'New trigger',
  createTrigger: 'Create trigger',
  createFailed: 'Creating the trigger failed',
  secretOnce: 'Shown once — store it in the sender now',
  copySecret: 'Copy secret',
  stored: 'I stored the secret',
  secretPlaceholder: '<the trigger secret>',
  enabled: 'enabled',
  disabled: 'disabled',
  /** An assistant's change disabled it until a person reviews it (spec 2026-11-25 C2). */
  pausedForReview: 'Paused: changed by an assistant, needs review',
  pausedForReviewHint: 'Approving the review request enables it again; enabling it here does too and closes the review.',
  openReview: 'Open the review',
  copyUrl: 'Copy URL',
  auth: (preset: string, header: string) => `Auth: ${preset} · ${header}`,
  /** A custom preset trigger's card line (backlog 2.151): how it
   * authenticates, the header and the prefix, when it has one. */
  authCustom: (preset: string, mode: string, header: string, prefix: string) =>
    `Auth: ${preset} · ${mode} · ${header}${prefix ? ` · prefix "${prefix}"` : ''}`,
  authMode: {
    hmac: 'HMAC signature',
    token: 'Token',
  },
  replay: (header: string) => `Replay window (±5 min) via ${header}`,
  allowedSources: 'Allowed sources:',
  anySource: 'any source',
  rate: (count: number, per: string, action: string) => `${count} per ${per} · ${action} if a run is active`,
  notifications: {
    title: "Notifications for this trigger's runs",
    none: "No notifications — this trigger's runs appear in the activity feed only.",
    hint: 'Channels told when a run this trigger started, or one of its follow-ups, finishes, including the follow-ups of a retry of such a run (the retry itself follows its template). Dry runs notify nobody.',
  },
  rateAction: {
    skip: 'skip',
    queue: 'queue',
    /** A settling trigger's collected run waits for an active run. */
    wait: 'wait, then start once',
  },
  edit: 'Edit',
  rotate: 'Rotate secret',
  rotateConfirm: (name: string) => `Rotate the secret of ${name}? Senders using the old one stop working.`,
  rotateFailed: 'Rotating failed',
  testCall: 'Test call',
  testTitle: {
    repo_sync: 'Starts a real repository sync now; the allowed-sources check is skipped.',
    template_run: 'Starts a real job template run now; the allowed-sources check is skipped.',
  },
  testConfirm: {
    repo_sync: (name: string) => `Test call ${name}? This will sync the repository for real, right now; the allowed-sources check is skipped.`,
    template_run: (name: string) => `Test call ${name}? This will run the job template for real, right now; the allowed-sources check is skipped.`,
  },
  /** A test call on a trigger with a settle delay (backlog 2.137). */
  testConfirmSettling: (name: string) =>
    `Test call ${name}? It joins the waiting collected run and replaces its values with this test call's; that run starts for real once the calls settle. The allowed-sources check is skipped.`,
  testResult: (outcome: string) => `Test call: ${outcome}`,
  testCollected: (at: string) => `Test call: collected — runs at ${at} unless more arrive`,
  testFailed: 'Test call failed',
  deleteConfirm: (name: string) => `Delete trigger ${name}?`,
  deleteFailed: 'Deleting the trigger failed',
  savingFailed: 'Saving failed',
  senderSetup: 'Sender setup',
  deliveriesNone: 'No deliveries yet.',
  outcome: {
    triggered: 'triggered',
    skipped_active: 'skipped_active',
    rate_limited: 'rate_limited',
    invalid_payload: 'invalid_payload',
    disabled: 'disabled',
    failed: 'failed',
    collected: 'collected',
  },
  /** A collected delivery's fate in the delivery log (backlog 2.137). */
  delivery: {
    waiting: (at: string) => `Collected — runs at ${at} unless more arrive`,
    collapsed: 'Collapsed into run',
    superseded: 'Superseded by run',
  },
  /** The settle delay on a trigger's card and its collected run while it
   * waits (backlog 2.137). */
  settle: {
    label: 'Wait for a quiet moment',
    onActive: 'waits for it, then starts once',
    off: 'off — every call starts a run',
    summary: (wait: string, latest: string) => `${wait} after the last call, at the latest ${latest} after the first`,
    pendingTitle: 'A collected run is waiting',
    deliveries: (n: number) => (n === 1 ? '1 delivery collected' : `${n} deliveries collected`),
    due: (at: string) => `Runs at ${at} unless more arrive`,
    deadline: (at: string) => `At the latest at ${at}`,
    runNow: 'Run now',
    discard: 'Discard',
    discardConfirm: (name: string) => `Discard the collected run of ${name}? The collected deliveries start nothing.`,
    started: {
      triggered: 'The collected run started.',
      failed: 'The collected run could not start; the delivery log says why.',
      disabled: 'The trigger is disabled; the collected run was dropped.',
    },
    discarded: 'The collected run was discarded.',
    discardFailed: 'Discarding the collected run failed',
  },
  preset: {
    pulsix: 'Pulsix signature',
    github: 'GitHub',
    gitea: 'Gitea',
    gitlab: 'GitLab token',
    bearer: 'Bearer token',
    custom: 'Custom',
  },
  form: {
    name: 'Name',
    sender: 'Sender',
    replayHeader: 'Replay protection header',
    replayPlaceholder: 'X-Pulsix-Timestamp (optional)',
    auth: 'Authentication',
    signatureHeader: 'Signature header',
    signaturePrefix: 'Signature prefix',
    signaturePrefixPlaceholder: 'sha256= (optional)',
    customHint:
      'For a sender with its own header names. HMAC: the header carries the lowercase hex SHA-256 HMAC of the body, or of "<timestamp>.<body>" with a replay protection header, after the prefix. Token: it carries the secret itself after the prefix. The prefix is compared without regard to case.',
    allowedSources: 'Allowed sources',
    sourcesPlaceholder: 'any source; or CIDRs, comma separated',
    ifActive: 'If a run is active',
    onActive: {
      queue: 'queue another run',
      skip: 'skip',
    },
    calls: 'Calls',
    per: 'Per',
    mapping: 'Payload mapping',
    variable: (n: number) => `Variable ${n}`,
    path: (n: number) => `Path ${n}`,
    mapVariable: '+ Map a variable',
    limitPath: 'Limit path',
    settle: 'Wait for a quiet moment (seconds)',
    settleHint: "0 = off: every call starts a run. Otherwise calls are collected, and one run starts once none arrived for this long, with the last call's values. A test call joins the waiting run too and replaces its values.",
    onActiveSettling: 'Does not apply while waiting for a quiet moment: the collected run waits for an active run, then starts once.',
    maxWait: 'Run at the latest after (seconds)',
    maxWaitPlaceholder: (n: number) => `${n} (10 × the wait)`,
    settleRange: 'Wait 0 (off) or 5 to 3600 seconds.',
    maxWaitRange: (min: number) => `Run at the latest after ${min} to 86400 seconds, or leave it empty for 10 × the wait.`,
  },
  /** A trigger request on the run request page (spec 2026-11-25 C): an
   * assistant asks to create, change or rotate the secret of a webhook
   * trigger; the approval does exactly that and shows a new secret once,
   * to the approving person only. */
  request: {
    title: { create: 'Create a webhook trigger', update: 'Change a webhook trigger', rotate: "Rotate a webhook trigger's secret" },
    section: 'Webhook trigger',
    intro: {
      create:
        'Approving creates this webhook trigger. Every call to its URL then starts what it starts, without asking again. Its secret is shown to you once, right after the approval.',
      update: 'Approving changes the trigger as shown. Unless the request sets it, the trigger stays enabled or disabled as it is.',
      rotate:
        'Approving gives the trigger a new secret, shown to you once right after the approval; senders using the old one fail until you update them. The trigger stays enabled or disabled as it is.',
    },
    url: 'URL',
    field: 'Setting',
    current: 'Now',
    next: 'After the approval',
    changedMark: 'changes',
    target: 'Starts',
    runs: (template: string) => `runs ${template}`,
    syncs: (repo: string, url: string, branch: string) => `syncs ${repo} (${url}, ${branch})`,
    name: 'Name',
    state: 'State',
    sender: 'Sender',
    prefix: (prefix: string) => `prefix "${prefix}"`,
    replay: 'Replay protection header',
    sources: 'Allowed sources',
    mapping: 'Payload mapping',
    ifActive: 'If a run is active',
    rate: 'Rate limit',
    ratePer: (count: number, per: string) => `${count} per ${per}`,
    settle: 'Wait for a quiet moment',
    none: '—',
    mappingNote: 'Values the mapping takes from a call reach the run as untrusted text: never as a template, never as a name Ansible acts on.',
    templateRevision: (n: number) => `Template revision ${n}`,
    templateChanged: (n: number) => `The template changed since the request (it was at revision ${n}).`,
    gone: 'The trigger, or what it starts, no longer exists. This request cannot be approved; reject it.',
    approved: 'Request approved; the webhook trigger is saved',
    secretTitle: "The trigger's secret",
    secretHint: 'Put the URL and this secret into the sender. Nobody can show the secret again; a new one needs a rotation.',
    decided: {
      approved: 'Approved. The webhook trigger was saved.',
      rejected: 'Rejected. The webhook trigger was not changed.',
      expired: 'Expired before anyone decided. The webhook trigger was not changed.',
    },
    rejectConfirm: 'Reject this webhook trigger request? The trigger is not changed.',
    noPermission: 'Operators, admins and owners can approve or reject webhook trigger requests.',
  },
};
