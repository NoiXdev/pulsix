import { enAccount } from './account.ts';
import { enActivity } from './activity.ts';
import { enAppearance } from './appearance.ts';
import { enProfile } from './profile.ts';
import { enAgents } from './agents.ts';
import { enAlerts } from './alerts.ts';
import { enAuth } from './auth.ts';
import { enBackups } from './backups.ts';
import { enCalendar } from './calendar.ts';
import { enChecks } from './checks.ts';
import { enClusters } from './clusters.ts';
import { enCommon } from './common.ts';
import { enCredentials } from './credentials.ts';
import { enDeveloper } from './developer.ts';
import { enFleet } from './fleet.ts';
import { enHosts } from './hosts.ts';
import { enInbox } from './inbox.ts';
import { enNotifyDefaults } from './notifyDefaults.ts';
import { enPush } from './push.ts';
import { enInstance } from './instance.ts';
import { enInventory } from './inventory.ts';
import { enLanguage } from './language.ts';
import { enLists } from './lists.ts';
import { enLock } from './lock.ts';
import { enMaintenance } from './maintenance.ts';
import { enMembers } from './members.ts';
import { enNotifications } from './notifications.ts';
import { enPlaybooks } from './playbooks.ts';
import { enRepos } from './repos.ts';
import { enRollout } from './rollout.ts';
import { enRoutes } from './routes.ts';
import { enRuns } from './runs.ts';
import { enSchedules } from './schedules.ts';
import { enSecrets } from './secrets.ts';
import { enSettings } from './settings.ts';
import { enSession } from './session.ts';
import { enSetup } from './setup.ts';
import { enShell } from './shell.ts';
import { enStatusPages } from './statusPages.ts';
import { enIncidents } from './incidents.ts';
import { enTemplates } from './templates.ts';
import { enTokens } from './tokens.ts';
import { enPersonalTokens } from './personalTokens.ts';
import { enTriggers } from './triggers.ts';
import { enUsers } from './users.ts';
import { enUi } from './ui.ts';
import { enValidation } from './validation.ts';
import { enVersion } from './version.ts';
import { enVariables } from './variables.ts';
import { enWorkers } from './workers.ts';

/**
 * The English catalogue — the source of truth for every key. It is
 * assembled from one module per feature (en/<feature>.ts exporting
 * `en<Feature>`), registered here under the feature's key and, with the
 * same key, in de/index.ts. Its type is `Messages` (types.ts).
 *
 * A leaf is either a string or a message function for anything with
 * interpolation or a plural:
 *
 *   hostsCount: (n: number) => (n === 1 ? '1 host' : `${n} hosts`),
 */
export const en = {
  account: enAccount,
  activity: enActivity,
  appearance: enAppearance,
  profile: enProfile,
  agents: enAgents,
  alerts: enAlerts,
  auth: enAuth,
  backups: enBackups,
  calendar: enCalendar,
  checks: enChecks,
  clusters: enClusters,
  common: enCommon,
  credentials: enCredentials,
  developer: enDeveloper,
  fleet: enFleet,
  hosts: enHosts,
  inbox: enInbox,
  notifyDefaults: enNotifyDefaults,
  push: enPush,
  instance: enInstance,
  inventory: enInventory,
  language: enLanguage,
  lists: enLists,
  lock: enLock,
  session: enSession,
  maintenance: enMaintenance,
  members: enMembers,
  notifications: enNotifications,
  playbooks: enPlaybooks,
  repos: enRepos,
  rollout: enRollout,
  routes: enRoutes,
  runs: enRuns,
  schedules: enSchedules,
  secrets: enSecrets,
  settings: enSettings,
  setup: enSetup,
  shell: enShell,
  statusPages: enStatusPages,
  incidents: enIncidents,
  templates: enTemplates,
  personalTokens: enPersonalTokens,
  tokens: enTokens,
  triggers: enTriggers,
  users: enUsers,
  ui: enUi,
  validation: enValidation,
  variables: enVariables,
  version: enVersion,
  workers: enWorkers,
};
