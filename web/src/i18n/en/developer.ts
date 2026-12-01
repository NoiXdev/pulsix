/**
 * The Developer area (backlog 2.153): the API tab, which points to the API
 * explorer, and the MCP tab, the catalogue of the assistant's tools. Tool
 * names, titles, descriptions and field descriptions come from the server
 * in English (they are what the assistant reads) and are never keys.
 */
export const enDeveloper = {
  title: 'Developer',
  summary: 'Build on Pulsix: the API for scripts and integrations, and the tools an AI assistant can use.',
  tabsLabel: 'Developer sections',
  tabs: { api: 'API', mcp: 'MCP' },
  api: {
    explorerTitle: 'API explorer',
    explorerText:
      'Every endpoint with its fields, and a console that sends requests with your current session. It opens in a new tab.',
    openExplorer: 'Open the API explorer',
    description: 'API description (JSON)',
    tokensTitle: 'Signing in from a script',
    tokensText: 'Scripts and integrations sign in with an API token instead of a session:',
    personalTokens: 'your own token under My account → API tokens',
    orgTokens: 'an organization token under Settings → API tokens',
    orgTokensAdmin: 'an organization token, which an admin creates under Settings → API tokens',
  },
  mcp: {
    on: 'Assistant access on',
    off: 'Assistant access off',
    switchOn: 'Assistants with a token of this organization can connect.',
    switchOff: 'No assistant can connect until an admin turns assistant access on:',
    switchOffNoLink: 'No assistant can connect until an admin turns assistant access on.',
    switchLink: 'Settings → General',
    connectTitle: 'Connect an assistant',
    orgEndpoint: 'Address for an organization assistant token',
    personalEndpoint: 'Address for your personal assistant token in this organization',
    copyAddress: (what: string) => `Copy address: ${what}`,
    tokensText: 'Create an assistant token first:',
    personalToken: 'your own under My account → API tokens, acting as you',
    orgToken: 'an organization token under Settings → API tokens',
    orgTokenAdmin: 'an organization token, which an admin creates under Settings → API tokens',
    guideHint: "Each assistant token's menu has a step-by-step guide to connect it.",
    toolsTitle: (n: number) => (n === 1 ? '1 tool' : `${n} tools`),
    englishNote:
      'Tool names, titles, descriptions and fields are shown in English: that is the text the assistant reads.',
    offerNote:
      "An assistant is offered a tool only when its token holds the tool's area and the token's role covers it. Tools your role cannot use say what they need.",
    readOnly: 'Reads',
    write: 'Changes',
    destructive: 'Cannot be undone',
    personalOnly: 'Personal token only',
    needs: (role: string) => `Needs ${role}`,
    needsOrExtra: (role: string, extra: string) => `Needs ${role} or the extra permission ${extra}`,
    permissions: 'Permissions',
    minimumRole: 'Minimum role',
    fields: (n: number) => (n === 1 ? '1 field' : `${n} fields`),
    noFields: 'No fields',
    field: 'Field',
    type: 'Type',
    required: 'required',
    optional: 'optional',
    unavailable: 'Your role cannot use this tool.',
  },
};
