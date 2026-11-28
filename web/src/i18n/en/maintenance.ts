/**
 * The Maintenance page and its window dialog. Window names, notes, host
 * and group names, cron expressions, durations and time zones are data and
 * never keys.
 */
export const enMaintenance = {
  title: 'Maintenance',
  active: (n: number) =>
    `${n} active now · maintenance lets schedules skip or leave out hosts; silence only mutes alerts`,
  newWindow: 'New window',
  label: 'Maintenance windows',
  count: (n: number) => (n === 1 ? '1 window' : `${n} windows`),
  search: 'Search windows',
  filterPlaceholder: 'Filter windows…',
  noMatch: 'No windows match the filters.',
  filters: {
    status: 'Filter by status',
    anyStatus: 'Any status',
    active: 'Active now',
    upcoming: 'Upcoming',
    past: 'Past',
  },
  columns: {
    window: 'Window',
    why: 'Why',
    appliesTo: 'Applies to',
    when: 'When',
    status: 'Status',
  },
  reason: {
    maintenance: 'maintenance',
    silence: 'silence',
  },
  activeNow: 'active now',
  edit: 'Edit',
  deleteConfirm: {
    maintenance: (name: string) => `Delete maintenance window ${name}?`,
    silence: (name: string) => `Delete silence window ${name}?`,
  },
  deleteFailed: 'Deleting failed',
  empty: 'No maintenance or silence windows.',
  when: {
    recurring: (what: string, duration: string, timezone: string) => `${what} · for ${duration} · ${timezone}`,
  },
  target: {
    org: 'Whole organization',
    host: 'Host',
    group: 'Group',
    monitoringGroup: 'Monitoring group',
    cluster: 'Cluster',
  },
  dialog: {
    editTitle: (name: string) => `Edit ${name}`,
    newTitle: 'New window',
    name: 'Name',
    why: 'Why',
    reasons: {
      maintenance: 'Maintenance — work is happening; scheduled runs can skip these hosts',
      silence: 'Silence — do not raise alerts; scheduled runs are unaffected',
    },
    appliesTo: 'Applies to',
    targetKinds: {
      org: 'The whole organization',
      host: 'One host',
      inventory_group: 'An inventory group (and its subgroups)',
      monitoring_group: 'A monitoring group (its hosts)',
      cluster: 'A cluster (its alerts and its nodes’ alerts)',
    },
    cluster: 'Cluster',
    chooseCluster: 'Choose a cluster…',
    clusterHint: 'Mutes the cluster’s alerts and its nodes’ alerts. Scheduled runs are not paused.',
    monitoringGroup: 'Monitoring group',
    chooseMonitoringGroup: 'Choose a monitoring group…',
    monitoringGroupHint:
      'Mutes the alerts of the group’s hosts at the time — the hosts its selector matches, plus the hosts added to it, minus the hosts excluded from it: a host that joins the group later is muted too, one that leaves it no longer is. Scheduled runs are not paused.',
    findHost: 'Find host',
    findHostPlaceholder: 'Filter hosts by name',
    host: 'Host',
    chooseHost: 'Choose a host…',
    group: 'Group',
    chooseGroup: 'Choose a group…',
    when: 'When',
    recurring: 'Recurring',
    once: 'Once',
    cron: 'Starts (cron)',
    lasts: 'Lasts',
    timezone: 'Timezone',
    from: 'From',
    until: 'Until',
    note: 'Note',
    saveFailed: 'Saving failed',
  },
};
