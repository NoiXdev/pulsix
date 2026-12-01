import { describe, expect, it } from 'vitest';
import { groupByArea } from './catalogue.ts';

describe('groupByArea', () => {
  it('groups tools by area in the order the areas first appear, keeping tool order', () => {
    const tools = [
      { name: 'a', area: 'inventory.read' },
      { name: 'b', area: 'inventory.write' },
      { name: 'c', area: 'inventory.read' },
      { name: 'd', area: 'jobs.read' },
    ];
    expect(groupByArea(tools)).toEqual([
      { area: 'inventory.read', tools: [tools[0], tools[2]] },
      { area: 'inventory.write', tools: [tools[1]] },
      { area: 'jobs.read', tools: [tools[3]] },
    ]);
  });
});
