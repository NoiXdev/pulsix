import type { Rule } from '../../api/types.ts';

/**
 * newestFirst is the rules list's unsorted order (backlog 3.143): the rule
 * created last comes first, id descending as the tie-break, so a rule the
 * user just created sits on page one however many seed rules the org has.
 * A column sort the user picks replaces it. The evaluator's own load order
 * (internal/rules ListRules, oldest first) is a separate thing.
 */
export function newestFirst(rules: readonly Rule[]): Rule[] {
  return [...rules].sort((a, b) => {
    if (a.created_at !== b.created_at) return a.created_at < b.created_at ? 1 : -1;
    if (a.id !== b.id) return a.id < b.id ? 1 : -1;
    return 0;
  });
}
