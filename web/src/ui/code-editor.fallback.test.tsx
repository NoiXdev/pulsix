import { createRef } from 'react';
import { describe, expect, it, vi } from 'vitest';
import { act, render, screen } from '@testing-library/react';
import { CodeEditor, type CodeEditorHandle } from './code-editor.tsx';

// The editor's chunk fails to load (a deploy replaced it while the page was
// open): the plain textarea stays in its place for good, and the handle a
// caller holds still works on it.
vi.mock('./codemirror/CodeMirrorEditor.tsx', () => {
  throw new Error('Failed to fetch dynamically imported module');
});

const VALUE = '- hosts: all\n  tasks:\n    - name: one\n    - name: two';

describe('CodeEditor when the editor cannot load', () => {
  it('keeps the plain textarea, which focus() focuses', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {});
    const ref = createRef<CodeEditorHandle>();
    render(<CodeEditor ref={ref} label="Code" language="yaml" value={VALUE} onChange={() => {}} />);
    const area = await screen.findByRole('textbox', { name: 'Code' });
    // Give the failed import time to settle into the error boundary.
    await act(async () => {
      await new Promise((r) => setTimeout(r, 20));
    });
    expect(screen.getByRole('textbox', { name: 'Code' }).tagName).toBe('TEXTAREA');
    expect(area).not.toHaveFocus();
    act(() => ref.current?.focus());
    expect(screen.getByRole('textbox', { name: 'Code' })).toHaveFocus();
    vi.restoreAllMocks();
  });

  it('puts the caret at the start of a line on revealLine, clamped to the text', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {});
    const ref = createRef<CodeEditorHandle>();
    render(<CodeEditor ref={ref} label="Code" language="yaml" value={VALUE} onChange={() => {}} />);
    await act(async () => {
      await new Promise((r) => setTimeout(r, 20));
    });
    const area = screen.getByRole('textbox', { name: 'Code' }) as HTMLTextAreaElement;
    expect(area.tagName).toBe('TEXTAREA');
    act(() => ref.current?.revealLine(3));
    expect(area).toHaveFocus();
    expect(area.selectionStart).toBe(VALUE.indexOf('    - name: one'));
    expect(area.selectionEnd).toBe(area.selectionStart);
    act(() => ref.current?.revealLine(99));
    expect(area.selectionStart).toBe(VALUE.indexOf('    - name: two'));
    act(() => ref.current?.revealLine(0));
    expect(area.selectionStart).toBe(0);
    vi.restoreAllMocks();
  });
});
