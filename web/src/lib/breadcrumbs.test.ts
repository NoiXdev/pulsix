import { describe, expect, it } from 'vitest';
import { crumbLabels as crumbLabelsFor, groupIdInPath, hostIdInPath, playbookIdInPath } from './breadcrumbs.ts';
import { en } from '../i18n/en/index.ts';
import { de } from '../i18n/de/index.ts';

const crumbLabels = (pathname: string, orgSlug: string) => crumbLabelsFor(pathname, orgSlug, en);

describe('crumbLabels', () => {
  it('labels a single top-level segment', () => {
    expect(crumbLabels('/o/acme/hosts', 'acme')).toEqual(['Hosts']);
  });

  it('labels a nested Settings route as Settings > Members', () => {
    expect(crumbLabels('/o/acme/settings/members', 'acme')).toEqual(['Settings', 'Members']);
  });

  it('labels every settings leaf', () => {
    expect(crumbLabels('/o/acme/settings/activity', 'acme')).toEqual(['Settings', 'Activity']);
    expect(crumbLabels('/o/acme/settings/tokens', 'acme')).toEqual(['Settings', 'Tokens']);
    expect(crumbLabels('/o/acme/settings/secrets', 'acme')).toEqual(['Settings', 'Secrets']);
    expect(crumbLabels('/o/acme/settings/mail', 'acme')).toEqual(['Settings', 'Outgoing mail']);
    expect(crumbLabels('/o/acme/settings/language', 'acme')).toEqual(['Settings', 'Language']);
    expect(crumbLabels('/o/acme/settings/notification-defaults', 'acme')).toEqual(['Settings', 'Notification defaults']);
    expect(crumbLabels('/o/acme/settings/instance-notification-defaults', 'acme')).toEqual(['Settings', 'Installation notification defaults']);
  });

  it('labels the inventory groups and credentials/jump-hosts segments', () => {
    expect(crumbLabels('/o/acme/groups', 'acme')).toEqual(['Groups']);
    expect(crumbLabels('/o/acme/credentials', 'acme')).toEqual(['Credentials']);
    expect(crumbLabels('/o/acme/jump-hosts', 'acme')).toEqual(['Jump hosts']);
  });

  it('labels the checks section and its nested monitoring groups page', () => {
    expect(crumbLabels('/o/acme/checks', 'acme')).toEqual(['Checks']);
    expect(crumbLabels('/o/acme/checks/monitoring-groups', 'acme')).toEqual(['Checks', 'Monitoring groups']);
  });

  it('labels the run requests and shortens a request id', () => {
    expect(crumbLabels('/o/acme/runs/requests', 'acme')).toEqual(['Runs', 'Requests']);
    expect(crumbLabels('/o/acme/runs/requests/0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b', 'acme')).toEqual(['Runs', 'Requests', '0190a1b2']);
    expect(crumbLabelsFor('/o/acme/runs/requests', 'acme', de)).toEqual(['Läufe', 'Anfragen']);
  });

  it('shortens a UUID-shaped host id segment it has no label for', () => {
    expect(crumbLabels('/o/acme/hosts/550e8400-e29b-41d4-a716-446655440000', 'acme')).toEqual([
      'Hosts',
      '550e8400',
    ]);
  });

  it('names a member or account id by what it is, not by the raw id', () => {
    const id = '550e8400-e29b-41d4-a716-446655440000';
    expect(crumbLabels(`/o/acme/settings/members/${id}`, 'acme')).toEqual(['Settings', 'Members', 'Member']);
    expect(crumbLabels(`/o/acme/settings/users/${id}`, 'acme')).toEqual(['Settings', 'Users', 'Account']);
    expect(crumbLabelsFor(`/o/acme/settings/users/${id}`, 'acme', de)).toEqual(['Einstellungen', 'Benutzer', 'Konto']);
  });

  it('names a host by its name once the caller knows it', () => {
    const id = '550e8400-e29b-41d4-a716-446655440000';
    const names = { [`hosts/${id}`]: 'web-04.fra' };
    expect(crumbLabelsFor(`/o/acme/hosts/${id}`, 'acme', en, names)).toEqual(['Hosts', 'web-04.fra']);
    // Only under the segment it was given for: a run with the same id is not the host.
    expect(crumbLabelsFor(`/o/acme/runs/${id}`, 'acme', en, names)).toEqual(['Runs', '550e8400']);
  });

  it('names a group by its ancestors and its name, one crumb each', () => {
    const id = '550e8400-e29b-41d4-a716-446655440000';
    const names = { [`groups/${id}`]: ['prod', 'web', 'web_eu'] };
    expect(crumbLabelsFor(`/o/acme/groups/${id}`, 'acme', en, names)).toEqual(['Groups', 'prod', 'web', 'web_eu']);
    expect(crumbLabelsFor(`/o/acme/groups/${id}`, 'acme', en, { [`groups/${id}`]: [] })).toEqual(['Groups', '550e8400']);
  });

  it('finds the group id in a group page path', () => {
    const id = '550e8400-e29b-41d4-a716-446655440000';
    expect(groupIdInPath(`/o/acme/groups/${id}`, 'acme')).toBe(id);
    expect(groupIdInPath('/o/acme/groups', 'acme')).toBeUndefined();
    expect(groupIdInPath(`/o/acme/hosts/${id}`, 'acme')).toBeUndefined();
  });

  it('finds the playbook id in a playbook page path, and not the new page', () => {
    expect(playbookIdInPath('/o/acme/playbooks/p1', 'acme')).toBe('p1');
    expect(playbookIdInPath('/o/acme/playbooks/new', 'acme')).toBeUndefined();
    expect(playbookIdInPath('/o/acme/playbooks', 'acme')).toBeUndefined();
  });

  it('finds the host id in a host page path', () => {
    const id = '550e8400-e29b-41d4-a716-446655440000';
    expect(hostIdInPath(`/o/acme/hosts/${id}`, 'acme')).toBe(id);
    expect(hostIdInPath(`/o/acme/hosts/${id}/`, 'acme')).toBe(id);
    expect(hostIdInPath('/o/acme/hosts', 'acme')).toBeUndefined();
    expect(hostIdInPath(`/o/acme/runs/${id}`, 'acme')).toBeUndefined();
    expect(hostIdInPath(`/o/other/hosts/${id}`, 'acme')).toBeUndefined();
  });

  it('shows a non-UUID unknown segment verbatim', () => {
    expect(crumbLabels('/o/acme/hosts/web-04', 'acme')).toEqual(['Hosts', 'web-04']);
  });

  it('returns no crumbs for a path outside this org', () => {
    expect(crumbLabels('/account/security', 'acme')).toEqual([]);
    expect(crumbLabels('/o/other-org/hosts', 'acme')).toEqual([]);
  });

  it('does not confuse an org slug that is a prefix of another org slug', () => {
    // finding "Important 11"'s own regression class (pathname.includes
    // matching more than intended) — crumbLabels must key off the exact
    // "/o/{org}/" prefix, not a loose substring.
    expect(crumbLabels('/o/acme-staging/hosts', 'acme')).toEqual([]);
  });

  it('labels in German with the German catalogue', () => {
    expect(crumbLabelsFor('/o/acme/settings/language', 'acme', de)).toEqual(['Einstellungen', 'Sprache']);
  });

  it('does not take an inherited property name for a label', () => {
    expect(crumbLabels('/o/acme/hosts/constructor', 'acme')).toEqual(['Hosts', 'constructor']);
  });
});
