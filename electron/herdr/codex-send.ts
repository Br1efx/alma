import { codexComposer } from './core-status';

// First prompt reliability for a freshly started Codex TUI (GitHub: yetone/alma#1317).
export const CODEX_FRESH_MS = 15_000;
export const CODEX_READY_MS = 8_000;
export const CODEX_STILL_MS = 800;
export const CODEX_POLL_MS = 150;
export const CODEX_DROP_MS = 1_500;
export const CODEX_DROP_POLL_MS = 300;
export const CODEX_DROPPED_MESSAGE = 'Codex did not receive the first message. Send it again.';

const RULE = /^\s*─{3,}/;
const CODEX_ROW = /^›\s?(.*)$/;
const CODEX_PLACEHOLDER =
    /^(?:ask codex to do anything|explain this codebase|find and fix a bug in @|summarize recent commits|implement \{feature\}|write tests for @|improve documentation in @|use \/skills to\b)/i;
const CODEX_TURN_ROW = /^(?:[•●⏺]\s|›\s+\S|Worked for\b)/;
const TURN_RUNS = /\besc to interrupt\b/i;

function codexLetters(s: string): string {
    return Array.from(s)
        .filter(ch => /[\p{L}\p{N}]/u.test(ch))
        .join('');
}

function codexMark(text: string): string {
    for (const line of text.split(/\r?\n/)) {
        const m = codexLetters(line);
        if (m.length > 0) return Array.from(m).slice(0, 24).join('');
    }
    return '';
}

function countOccurrences(hay: string, needle: string): number {
    if (!needle) return 0;
    let count = 0;
    let pos = 0;
    while (true) {
        const idx = hay.indexOf(needle, pos);
        if (idx < 0) return count;
        count++;
        pos = idx + needle.length;
    }
}

export function codexTalk(screen: string): { rows: string[]; emptyBox: boolean; ok: boolean } {
    const lines = screen.split(/\r?\n/).map(l => l.replace(/\s+$/, ''));
    for (let i = lines.length - 1; i >= 0; i--) {
        const first = lines[i].match(CODEX_ROW);
        if (!first) continue;
        let ruleEnd = -1;
        for (let j = lines.length - 1; j > i; j--) {
            if (RULE.test(lines[j])) {
                ruleEnd = j;
                break;
            }
        }
        let end = ruleEnd;
        let footerStart = ruleEnd + 1;
        if (end < 0) {
            end = i + 1;
            while (end < lines.length && lines[end] !== '') end++;
            footerStart = end;
        }
        if (lines.slice(footerStart).some(l => l !== '' && !/^\s/.test(l))) return { rows: [], emptyBox: false, ok: false };
        const box = [first[1], ...lines.slice(i + 1, end).map(l => l.trim())].join('\n').trim();
        const emptyBox = box === '' || CODEX_PLACEHOLDER.test(box);
        let top = i;
        if (top > 0 && RULE.test(lines[top - 1])) top--;
        const rows: string[] = [];
        for (let j = top - 1; j >= 0; j--) {
            const row = lines[j].trim();
            if (row) rows.push(row);
        }
        return { rows, emptyBox, ok: true };
    }
    return { rows: [], emptyBox: false, ok: false };
}

function rowsUnchanged(before: string[], after: string[]): boolean {
    const n = Math.min(before.length, after.length);
    if (n === 0) return before.length === after.length;
    return before.slice(0, n).join('\n') === after.slice(0, n).join('\n');
}

export function codexPromptDropped(before: string, after: string, text: string): boolean {
    if (TURN_RUNS.test(after)) return false;
    const mark = codexMark(text);
    if (mark && countOccurrences(codexLetters(after), mark) > countOccurrences(codexLetters(before), mark)) {
        return false;
    }
    const prev = codexTalk(before);
    const next = codexTalk(after);
    if (prev.ok) {
        return next.ok && next.emptyBox && rowsUnchanged(prev.rows, next.rows);
    }
    if (!next.ok) return true;
    return next.emptyBox && !next.rows.some(r => CODEX_TURN_ROW.test(r));
}

export function hasCodexComposer(screen: string): boolean {
    return codexComposer(screen) !== null;
}
