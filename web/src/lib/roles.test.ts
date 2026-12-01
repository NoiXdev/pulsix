import { describe, expect, it } from 'vitest';
import { may, mayWith } from './roles.ts';

describe('may', () => {
  it('mirrors the server matrix', () => {
    expect(may('viewer', 'inventory.write')).toBe(false);
    expect(may('viewer', 'hosts.write')).toBe(false);
    expect(may('operator', 'inventory.write')).toBe(true);
    expect(may('operator', 'repos.write')).toBe(true);
    expect(may('operator', 'jobs.run')).toBe(true);
    expect(may('operator', 'credentials.write')).toBe(false);
    expect(may('admin', 'credentials.write')).toBe(true);
    expect(may('owner', 'credentials.write')).toBe(true);
  });

  it('gives checks the same bar as agents', () => {
    expect(may('viewer', 'checks.read')).toBe(true);
    expect(may('viewer', 'checks.write')).toBe(false);
    expect(may('operator', 'checks.write')).toBe(true);
    expect(may('admin', 'checks.write')).toBe(true);
  });

  it('gives approving devices the bar of hosts.write', () => {
    expect(may('viewer', 'devices.approve')).toBe(false);
    expect(may('operator', 'devices.approve')).toBe(true);
  });

  it('lets every member read status pages and operators edit them', () => {
    expect(may('viewer', 'statuspages.read')).toBe(true);
    expect(may('viewer', 'statuspages.write')).toBe(false);
    expect(may('operator', 'statuspages.write')).toBe(true);
    expect(may('admin', 'statuspages.write')).toBe(true);
  });

  it('lets operators handle alerts but not viewers', () => {
    expect(may('operator', 'alerts.handle')).toBe(true);
    expect(may('viewer', 'alerts.handle')).toBe(false);
  });

  it('lets admins and owners manage the organization', () => {
    expect(may('operator', 'org.manage')).toBe(false);
    expect(may('admin', 'org.manage')).toBe(true);
    expect(may('owner', 'org.manage')).toBe(true);
  });

  it('lets admins and owners manage members', () => {
    expect(may('operator', 'members.manage')).toBe(false);
    expect(may('admin', 'members.manage')).toBe(true);
    expect(may('owner', 'members.manage')).toBe(true);
  });

  it('lets every member read the organization settings and admins change them', () => {
    expect(may('viewer', 'org.settings.read')).toBe(true);
    expect(may('operator', 'org.settings.write')).toBe(false);
    expect(may('admin', 'org.settings.write')).toBe(true);
    expect(may('owner', 'org.settings.write')).toBe(true);
  });

  it('fails closed for an unknown role or permission', () => {
    expect(may('superuser', 'repos.write')).toBe(false);
    expect(may(undefined, 'repos.write')).toBe(false);
  });
});

describe('mayWith', () => {
  it('honours an extra permission beyond the role, and only that one', () => {
    expect(mayWith('viewer', ['devices.approve'], 'devices.approve')).toBe(true);
    expect(mayWith('viewer', ['devices.approve'], 'hosts.write')).toBe(false);
    expect(mayWith('viewer', undefined, 'devices.approve')).toBe(false);
    expect(mayWith('operator', null, 'devices.approve')).toBe(true);
  });
});
