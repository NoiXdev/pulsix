import { describe, expect, it } from 'vitest';
import { parseDeveloperTab, validateDeveloperSearch } from './developerTabs.ts';

describe('developerTabs', () => {
  it('reads the MCP tab and falls back to API', () => {
    expect(parseDeveloperTab('mcp')).toBe('mcp');
    expect(parseDeveloperTab('api')).toBe('api');
    expect(parseDeveloperTab('nope')).toBe('api');
    expect(parseDeveloperTab(undefined)).toBe('api');
  });

  it('keeps the default tab out of the URL', () => {
    expect(validateDeveloperSearch({ tab: 'mcp' })).toEqual({ tab: 'mcp' });
    expect(validateDeveloperSearch({ tab: 'api' })).toEqual({ tab: undefined });
    expect(validateDeveloperSearch({})).toEqual({ tab: undefined });
  });
});
