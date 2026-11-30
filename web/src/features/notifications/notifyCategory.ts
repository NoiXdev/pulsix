import type { Tone } from '../../ui/badge.tsx';
import type { NotifyRuleInput, RunNotifyRuleInput } from '../../api/hooks/useNotifications.ts';

export type Category = NotifyRuleInput['on'];

/** RunCategory is a category a trigger's or a template's rules take. */
export type RunCategory = RunNotifyRuleInput['on'];

/** CATEGORIES is the canonical order the server itself reports notify
 * categories in (notify.Categories()) — failure, change, success, skipped. */
export const CATEGORIES: Category[] = ['failure', 'change', 'success', 'skipped'];

/** RUN_CATEGORIES are the categories a webhook trigger's or a job
 * template's rules take (notify.RunCategories(), backlog 2.72): a run's
 * outcome; skipped belongs to a schedule's decisions. */
export const RUN_CATEGORIES: RunCategory[] = ['failure', 'change', 'success'];

export const CATEGORY_TONE: Record<Category, Tone> = { failure: 'crit', change: 'warn', success: 'ok', skipped: 'unknown' };
