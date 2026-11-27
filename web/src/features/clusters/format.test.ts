import { describe, expect, it } from 'vitest';
import { labelOf } from './format.ts';

describe('labelOf', () => {
  it('names a known key and shows any other key as text, prototype names included', () => {
    const map = { qemu: 'VM' } as Record<string, string>;
    expect(labelOf(map, 'qemu')).toBe('VM');
    expect(labelOf(map, 'constructor')).toBe('constructor');
    expect(labelOf(map, '__proto__')).toBe('__proto__');
    expect(labelOf(map, 'toString')).toBe('toString');
  });
});
