/**
 * The members page (list, invite dialog, open invitations), the member
 * page (role, extra permissions and removal) and the page an invitation
 * link opens. The page title is
 * `settings.tabs.members`. `roles` are the labels of the role pickers; the
 * role names themselves (viewer, operator, admin, owner) are what the API
 * speaks.
 */
export const enMembers = {
  count: (n: number) => (n === 1 ? '1 member' : `${n} members`),
  invite: 'Invite member',
  label: 'Members',
  search: 'Search members',
  filterPlaceholder: 'Filter members…',
  noMatch: 'No members match the filters.',
  filters: {
    role: 'Filter by role',
    allRoles: 'All roles',
    status: 'Filter by status',
    anyStatus: 'Any status',
  },
  columns: {
    member: 'Member',
    email: 'E-mail',
    role: 'Role',
    joined: 'Joined',
    status: 'Status',
  },
  roles: {
    viewer: 'Viewer',
    operator: 'Operator',
    admin: 'Admin',
    owner: 'Owner',
  },
  disabled: 'disabled',
  active: 'active',
  remove: 'remove',
  confirmRemove: (name: string) => `Remove ${name} from the organization?`,
  removed: (name: string) => `${name} removed`,
  removeFailed: 'failed to remove member',
  inviteDialog: {
    emailLabel: 'E-mail address',
    emailPlaceholder: 'new.colleague@acme.io',
    roleLabel: 'Role',
    ownerNote:
      'Owner role cannot be granted by invitation; promote after joining. The invitee sets a password and must enrol a second factor before entering the organization.',
    send: 'Send invitation',
    sent: (email: string) => `Invitation sent to ${email}`,
    failed: 'failed to send invitation',
  },
  shareLink: {
    title: 'Share the invitation link',
    before: 'Outgoing mail is not configured on this instance, so no e-mail was sent. Give this link to',
    after: 'yourself — it works once and expires in 7 days.',
    linkLabel: 'Invitation link',
    copy: 'Copy link',
    copied: 'Invitation link copied',
    copyFailed: 'Could not copy — select the link and copy it by hand',
    done: 'Done',
  },
  open: 'Open',
  removeItem: 'Remove…',
  page: {
    email: 'E-mail',
    joined: 'Joined',
    status: 'Status',
    accountTitle: 'Account',
    accountDescription: 'Who this member is and when they joined.',
    roleTitle: 'Role',
    roleDescription: 'What this member may do in this organization.',
    roleLabel: 'Role in this organization',
    changeRole: 'Change role',
    updated: (role: string) => `Role updated to ${role}`,
    failed: 'failed to change role',
    removeHint: 'Removing the member ends their access to this organization. The account itself stays.',
    removeButton: 'Remove from organization',
    readOnly: 'Only owners and admins can change roles or remove members.',
  },
  /** Extra permissions a member holds on top of their role. `permissions`
   * has one entry per permission the server lets a member hold this way. */
  extras: {
    title: 'Extra permissions',
    description:
      'Permissions this member has on top of their role. They apply when the member is signed in and to their personal tokens, unless a token is limited to a lower role. They never apply to organization or assistant tokens.',
    save: 'Save permissions',
    saved: 'Extra permissions saved',
    failed: 'failed to save extra permissions',
    none: 'None',
    readOnly: 'Only owners and admins can change extra permissions.',
    marker: (names: string) => `Extra permissions: ${names}`,
    inRole: (role: string) => `Included in the ${role} role, so it cannot be added on top.`,
    permissions: {
      'devices.approve': {
        label: 'Approve devices',
        help: 'Approve or reject devices that wait after connecting through a rollout link. Operators, admins and owners can already do this through their role.',
      },
    },
  },
  pending: {
    title: 'Invitations',
    invitedBy: 'Invited by',
    expires: 'Expires',
    label: 'Invitations',
    count: (n: number) => (n === 1 ? '1 invitation' : `${n} invitations`),
    expiredFilter: 'Expired',
    noMatch: 'No open invitation has expired.',
    revokeItem: 'Revoke…',
    confirmRevoke: (email: string) => `Revoke the invitation to ${email}? Its link stops working.`,
    revoked: (email: string) => `Invitation to ${email} revoked`,
    revokeFailed: 'failed to revoke invitation',
    expired: 'Expired',
    resend: 'Resend',
    resendLabel: (email: string) => `Resend the invitation to ${email}`,
    resendItem: 'Resend invitation',
    resent: (email: string) => `Invitation to ${email} sent again`,
    resendMailFailed: 'The invitation e-mail could not be sent. The invitation is unchanged.',
    resendFailed: 'failed to resend invitation',
  },
  accept: {
    joinTitle: 'Join the organization',
    acceptFailed: 'failed to accept invitation',
    invalidTitle: 'This invitation link is not valid',
    invalidBody: 'The link is incomplete. Open the link from the invitation mail again, or ask for a new invitation.',
    alreadyTitle: 'You already have an account',
    alreadyBody:
      'This address already belongs to an account. Sign in to it with its own password and second factor, then open this invitation link again to join the organization.',
    goToSignIn: 'Go to sign in',
    signedInAs: 'You are signed in as',
    signedInHint: 'The invitation must be for this address.',
    wrongAddress: 'If the invitation is for a different address, sign out and open this invitation link again.',
    join: 'Join organization',
    joinedButSignInFailed: 'You joined the organization, but signing you in failed. Try signing in.',
    joinedButSignInFailedWith: (detail: string) =>
      `You joined the organization, but signing you in failed: ${detail}. Try signing in.`,
    yourName: 'Your name',
    choosePassword: 'Choose a password',
    accept: 'Accept invitation',
  },
};
