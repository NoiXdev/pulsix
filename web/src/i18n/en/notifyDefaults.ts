/** The organization's and the installation's personal notification defaults (backlog 4.44d). */
export const enNotifyDefaults = {
  tab: 'Notification defaults',
  org: {
    title: 'Notification defaults',
    description:
      'What reaches each member of this organization personally unless they choose otherwise. These are defaults only: every member can change every setting on their own Notifications page.',
    matrixTitle: 'Defaults for members',
    emailHint: 'Turning e-mail on here sends mail to every member who has not chosen otherwise.',
    pushHint: 'A browser default reaches every member who turned browser notifications on in a browser and has not chosen otherwise.',
    readOnly: 'Only administrators of this organization can change the defaults.',
  },
  instance: {
    title: 'Notification defaults',
    description:
      'What reaches each person on this installation unless their organization or they themselves choose otherwise. These are defaults only: every person can change every setting on their own Notifications page.',
    matrixTitle: 'Defaults for everyone',
    emailHint: 'Turning e-mail on here sends mail to every person who has not chosen otherwise.',
    pushHint: 'A browser default reaches every person who turned browser notifications on in a browser and has not chosen otherwise.',
  },
  resolves: (on: boolean, source: string) => `${on ? 'On' : 'Off'} · ${source}`,
  sources: {
    org: 'set by this organization',
    installation: 'default of this installation',
  },
  offeredTo: {
    run_request_waiting: 'Offered to members who may approve runs.',
    device_waiting: 'Offered to members who may approve devices.',
    alert_resolved: 'Only for alerts the member was told about.',
  },
  saveFailed: 'The default could not be saved',
};
