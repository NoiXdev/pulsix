/**
 * The shared components in src/ui that say something themselves: the
 * combobox, the full-page error and loading states, the query guard's
 * toasts, the "Load more" button, the slug field, the metric chart, the
 * date and time pickers and the list component (DataList).
 */
export const enUi = {
  loadMore: 'Load more',
  select: {
    open: 'Open',
    noOptions: 'No options',
    noMatch: 'No match',
    unavailable: (value: string) => `${value} (unavailable)`,
  },
  multiSelect: {
    remove: (label: string) => `Remove ${label}`,
  },
  picker: {
    calendar: 'Choose a date',
    today: 'Today',
    clear: 'Clear',
    time: 'Time',
    timeOf: (name: string) => `${name}, time`,
    timePlaceholder: 'hh:mm',
    invalidTime: 'Enter a time from 00:00 to 23:59, such as 09:30.',
    incomplete: 'Enter both a date and a time, or leave both empty.',
    required: 'Choose a date.',
    // Read out with a required date field: a button cannot be aria-required.
    requiredHint: 'Required',
    // The calendar's own names, handed to the calendar library so that
    // nothing a screen reader hears in it is the library's English.
    monthNav: 'Change the month',
    previousMonth: 'Previous month',
    nextMonth: 'Next month',
    dayToday: (day: string) => `Today, ${day}`,
    daySelected: (day: string) => `${day}, selected`,
  },
  query: {
    signingOutTitle: 'Signing you out',
    signingOutDetail: 'Your session has expired. Redirecting to sign in…',
    forbiddenTitle: 'You do not have access',
    forbiddenDetail: 'Ask an organization owner or admin to grant you access to this page.',
    notFoundTitle: 'Not found',
    notFoundDetail: 'This page does not exist, or you do not have access to it.',
    failedTitle: 'Something went wrong',
    failedDetail: 'An unexpected error occurred. Please try again.',
  },
  guard: {
    loadMoreFailed: 'Could not load more — showing what is already loaded.',
    refreshFailed: 'Could not refresh this page — showing the last loaded data.',
  },
  confirm: {
    title: 'Are you sure?',
    cancel: 'Cancel',
    confirm: 'Confirm',
  },
  /** The buttons every run start ends with (backlog 2.150). */
  runStart: {
    start: 'Start run',
    dryRun: 'Start as dry run',
    cancel: 'Cancel',
  },
  settings: {
    unsaved: 'Unsaved changes',
    discard: 'Discard',
    save: 'Save',
  },
  formPage: {
    actions: 'Form actions',
    unsaved: 'Leave this page? Your unsaved changes will be lost.',
  },
  slug: {
    generateLabel: 'Generate slug from the name',
    generateTitle: 'Generate from the name',
  },
  dataList: {
    columns: 'Columns',
    columnsHint: 'Saved for you in every browser. Drag a column or use the arrows to change the order.',
    alwaysShown: 'always',
    moveUp: (column: string) => `Move ${column} up`,
    moveDown: (column: string) => `Move ${column} down`,
    restoreDefaults: 'Restore defaults',
    actions: 'Actions',
    actionsFor: (row: string) => `Actions for ${row}`,
    openInNewTab: 'Open in new tab',
    copyLink: 'Copy link',
    linkCopied: 'Link copied',
    range: (from: number, to: number, count: string) => `${from}–${to} of ${count}`,
    perPage: 'Rows per page',
    pages: 'Pages',
    page: (n: number) => `Page ${n}`,
    previousPage: 'Previous page',
    nextPage: 'Next page',
  },
  listToolbar: {
    clearSearch: 'Clear the search',
    addFilter: '+ Filter',
    moreFilters: 'More filters',
    removeFilter: (label: string) => `Remove filter ${label}`,
    reset: 'Reset',
    resetLabel: 'Reset every filter',
    countOf: (shown: number, all: string) => `${shown} of ${all}`,
  },
  chart: {
    ranges: {
      '1h': 'over the last hour',
      '24h': 'over the last 24 hours',
      '7d': 'over the last 7 days',
      '30d': 'over the last 30 days',
      '90d': 'over the last 90 days',
    },
    label: (what: string, range: string, samples: number) => `${what} ${range}, ${samples === 1 ? '1 sample' : `${samples} samples`}`,
    empty: 'No samples in this range.',
    multiLabel: (what: string, range: string, lines: number) => `${what} ${range}, ${lines === 1 ? '1 line' : `${lines} lines`}`,
    legend: 'Lines',
    toggle: (name: string, shown: boolean) => (shown ? `Hide ${name}` : `Show ${name}`),
  },
  codeEditor: {
    keyboardHint: 'Tab indents. To leave the editor with the keyboard, press Escape, then Tab.',
  },
  diff: {
    label: 'Differences',
    none: 'No differences.',
    noNewline: '\\ No newline at end of file',
    showAll: (n: number) => `Show all ${n} lines`,
    cut: (shown: number, total: number) => `Cut off: showing the first ${shown} of ${total} lines.`,
    tooLarge: (n: number) => `Too large to compare: a side has more than ${n} lines.`,
  },
  jsonViewer: {
    expandAll: 'Expand all',
    collapseAll: 'Collapse all',
    copy: 'Copy',
    copied: 'JSON copied',
    root: 'document',
    toggle: (path: string) => `Expand or collapse ${path}`,
    keys: (n: number) => (n === 1 ? '1 key' : `${n} keys`),
    items: (n: number) => (n === 1 ? '1 item' : `${n} items`),
    masked: 'masked secret',
  },
};
