import { createRef } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, render, screen } from '@testing-library/react';
import { CodeEditor, type CodeEditorHandle } from './code-editor.tsx';

// The editor's chunk fails to load (a deploy replaced it while the page was
// open): the plain textarea stays in its place for good, and the handle a
// caller holds still works on it.
vi.mock('./codemirror/CodeMirrorEditor.tsx', () => {
  throw new Error('Failed to fetch dynamically imported module');
});

const VALUE = '- hosts: all\n  tasks:\n    - name: one\n    - name: two';

/** Renders the editor and waits until its failed import has settled into
 * the error boundary, then returns the stand-in textarea. */
async function renderFailed(ref: React.Ref<CodeEditorHandle>): Promise<HTMLTextAreaElement> {
  render(<CodeEditor ref={ref} label="Code" language="yaml" value={VALUE} onChange={() => {}} />);
  await act(async () => {
    await vi.dynamicImportSettled();
  });
  return (await screen.findByRole('textbox', { name: 'Code' })) as HTMLTextAreaElement;
}

describe('CodeEditor when the editor cannot load', () => {
  beforeEach(() => {
    // The error boundary reports the failed import; that is expected here.
    vi.spyOn(console, 'error').mockImplementation(() => {});
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('keeps the plain textarea, which focus() focuses', async () => {
    const ref = createRef<CodeEditorHandle>();
    const area = await renderFailed(ref);
    expect(area.tagName).toBe('TEXTAREA');
    expect(area).not.toHaveFocus();
    act(() => ref.current?.focus());
    expect(screen.getByRole('textbox', { name: 'Code' })).toHaveFocus();
  });

  it('puts the caret at the start of a line on revealLine, clamped to the text', async () => {
    const ref = createRef<CodeEditorHandle>();
    const area = await renderFailed(ref);
    expect(area.tagName).toBe('TEXTAREA');
    act(() => ref.current?.revealLine(3));
    expect(area).toHaveFocus();
    expect(area.selectionStart).toBe(VALUE.indexOf('    - name: one'));
    expect(area.selectionEnd).toBe(area.selectionStart);
    act(() => ref.current?.revealLine(99));
    expect(area.selectionStart).toBe(VALUE.indexOf('    - name: two'));
    act(() => ref.current?.revealLine(0));
    expect(area.selectionStart).toBe(0);
  });
});
