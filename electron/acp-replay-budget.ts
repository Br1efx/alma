/**
 * Bounds the history Alma hands an ACP agent on each turn.
 *
 * acp-ai-provider sends an ACP agent only the latest user message while its
 * session is live, but when the session is fresh (Alma restarted, the agent
 * process was recreated after a cwd / env / tool change, or it crashed) it
 * flattens the WHOLE Alma thread — system prompt, every reply, every tool
 * result JSON-stringified — into a single user prompt. On a long thread that
 * one prompt is bigger than the model's window: the request fails with
 * "Prompt is too long", Claude Code starts its reactive compaction, finds a
 * single message group it cannot split, and gives up with `too_few_groups`.
 * The giant message stays in the agent's transcript, so every later turn and
 * every automatic compaction fails the same way (Discord: ferock,
 * "Compacting failed: too_few_groupsPrompt is too long").
 *
 * The replay is therefore kept within a token budget: the latest user message
 * is never touched (a live session sends only that one), oversized parts of
 * older messages are clipped, and if that is still too much the oldest turns
 * are left out, cut at a user-message boundary so tool calls keep their
 * results.
 *
 * agy also has a byte limit of its own: it keeps only the first ~192 KB of a
 * prompt and cuts the rest, whatever the model's window (Gemini's is 1M
 * tokens, so the token budget never bit). A replay of 481 KB lost its tail,
 * which is the newest question, and agy answered the previous one again
 * (Discord: watsonldac, tovelo). For agy the replay is also kept under
 * `maxBytes`, measured as agy sees the flattened text.
 */

import type { ModelMessage } from 'ai';
import { estimateTokensFromText } from './token-counter';

/**
 * Share of the model's context window the replayed history may take. A
 * quarter, so the first turn of a fresh session has room for its own tools:
 * the replay is one prompt, so that whole turn is one group to Claude Code,
 * and its compaction has nothing to cut (`too_few_groups`) once the turn's
 * tool output fills the window (Discord: xiaoyumuxi).
 */
export const ACP_REPLAY_WINDOW_SHARE = 0.25;
/** Window assumed when the model's is unknown (Claude Code's default). */
export const ACP_REPLAY_DEFAULT_WINDOW = 200_000;
/** Characters an older text / tool part keeps once the replay is over budget. */
export const ACP_REPLAY_PART_CHAR_CAP = 8_000;
/**
 * Bytes of one prompt agy keeps (it cut a 481,018-byte replay at 192,025),
 * with room for the flattening's role prefixes and estimation error.
 */
export const ACP_AGY_PROMPT_BYTES = 160_000;
/** Byte budget the history keeps even under a very large system prompt. */
const ACP_AGY_MIN_HISTORY_BYTES = 16_000;
/**
 * Hard limit of Windows CreateProcessW's lpCommandLine in UTF-16 code units
 * (32,767 including the terminating NUL). Adapters that forward the prompt in
 * argv (like agy-acp spawning `agy --prompt-interactive "<prompt>"` via
 * node-pty) fail with Win32 error 206 (ERROR_FILENAME_EXCED_RANGE) above this
 * (GitHub: alma#545).
 */
export const ACP_WIN32_CMD_MAX_CHARS = 32_767;
/**
 * UTF-16 headroom reserved on Windows for the adapter's child command template
 * and flags (`--prompt-interactive`, `--sandbox`, `--model`, `--add-dir`),
 * role prefixes, block separators, and terminating NUL.
 */
export const ACP_WIN32_CMD_OVERHEAD_CHARS = 2_048;

export interface AcpWin32BudgetOptions {
    /** Runtime platform override for tests (defaults to `process.platform`). */
    platform?: NodeJS.Platform;
    /** ACP command configured on the provider (e.g. `agy-acp`). */
    command?: string;
    /** Optional CLI arguments configured for the ACP command. */
    args?: readonly string[];
    /** Optional working directory passed to the agent (e.g. `--add-dir <cwd>`). */
    cwd?: string;
}

export interface AcpReplayBudget {
    /** Token budget for the whole replay (messages only). */
    maxTokens: number;
    /** Byte budget for the flattened history, for an agent that cuts long prompts (agy). */
    maxBytes?: number;
    /**
     * Total UTF-16 character budget (counting Windows CreateProcessW argv
     * escaping) for the combined system prompt + flattened messages.
     */
    maxChars?: number;
    /**
     * System prompt passed via `instructions` (prepended inline as `"System: …"`
     * by ACP agents without an out-of-band system-prompt channel). Bounded along
     * with `messages` when `maxChars` is set.
     */
    systemPrompt?: string;
    /** Character cap for one part of an older message once clipping starts. */
    partCharCap?: number;
}

export interface AcpReplayResult {
    messages: ModelMessage[];
    /** Clipped system prompt when `budget.systemPrompt` had to be shortened; undefined when untouched. */
    systemPrompt?: string;
    /** Messages left out from the front of the history. */
    omittedMessages: number;
    /** Older parts that were shortened or replaced by a placeholder (includes systemPrompt when clipped). */
    clippedParts: number;
}

/** The replay budget for a model with this context window (undefined = unknown). */
export function acpReplayBudgetTokens(contextWindow: number | undefined): number {
    const window = contextWindow && contextWindow > 0 ? contextWindow : ACP_REPLAY_DEFAULT_WINDOW;
    return Math.floor(window * ACP_REPLAY_WINDOW_SHARE);
}

/**
 * The byte budget of an ACP agent's replayed history, or undefined when the
 * agent takes a prompt as long as its window (everything but agy).
 */
export function acpReplayBudgetBytes(isAgy: boolean, systemPrompt: string | undefined): number | undefined {
    if (!isAgy) return undefined;
    return Math.max(ACP_AGY_MIN_HISTORY_BYTES, ACP_AGY_PROMPT_BYTES - utf8Bytes(systemPrompt ?? ''));
}

/**
 * UTF-16 code units `text` occupies inside a Windows CreateProcessW quoted
 * argument (CommandLineToArgvW / node-pty escaping rules: each `"` adds a `\`,
 * and runs of `\` before `"` or the closing quote are doubled).
 */
export function win32ArgChars(text: string): number {
    let extra = 0;
    let backslashes = 0;
    for (let i = 0; i < text.length; i++) {
        const ch = text.charCodeAt(i);
        if (ch === 0x5c /* \ */) {
            backslashes++;
        } else if (ch === 0x22 /* " */) {
            extra += backslashes + 1;
            backslashes = 0;
        } else {
            backslashes = 0;
        }
    }
    extra += backslashes;
    return text.length + extra;
}

/**
 * Total UTF-16 character budget for an agy ACP prompt on Windows
 * (`CreateProcessW` 32,767-char ceiling minus command length and flag
 * overhead), or undefined on non-Windows platforms / non-agy agents.
 */
export function acpWin32PromptCharBudget(isAgy: boolean, options: AcpWin32BudgetOptions = {}): number | undefined {
    if (!isAgy) return undefined;
    if ((options.platform ?? process.platform) !== 'win32') return undefined;
    const cmdText = [options.command, ...(options.args ?? [])].filter(Boolean).join(' ');
    const cmdChars = win32ArgChars(cmdText) + (options.cwd ? win32ArgChars(options.cwd) : 0);
    const remaining = ACP_WIN32_CMD_MAX_CHARS - cmdChars - ACP_WIN32_CMD_OVERHEAD_CHARS;
    if (remaining > 0) return remaining;
    return Math.max(1, ACP_WIN32_CMD_MAX_CHARS - cmdChars);
}

type AnyPart = { type?: string; [key: string]: unknown };

function messageTokens(message: ModelMessage): number {
    const content = message.content as unknown;
    if (typeof content === 'string') return estimateTokensFromText(content) + 4;
    return estimateTokensFromText(JSON.stringify(content) ?? '') + 4;
}

function utf8Bytes(text: string): number {
    return Buffer.byteLength(text, 'utf8');
}

function systemPromptWin32Chars(systemPrompt: string | undefined): number {
    if (!systemPrompt) return 0;
    return win32ArgChars(systemPrompt) + 16;
}

function partWin32Chars(part: AnyPart): number {
    switch (part.type) {
        case 'text':
        case 'reasoning':
            return win32ArgChars(typeof part.text === 'string' ? part.text : '') + 4;
        case 'tool-call':
            return win32ArgChars(String(part.toolName ?? '')) + win32ArgChars(JSON.stringify(part.input ?? null) ?? 'null') + 20;
        case 'tool-result':
            return win32ArgChars(JSON.stringify(part.output ?? null) ?? 'null') + 4;
        case 'file':
        case 'image':
            return 0;
        default:
            return win32ArgChars(JSON.stringify(part) ?? '') + 4;
    }
}

/**
 * UTF-16 code units `message` contributes to a flattened Windows ACP command
 * line, counting role prefix, block separators, and argv quote escaping.
 */
export function messageWin32Chars(message: ModelMessage): number {
    const content = message.content as unknown;
    if (typeof content === 'string') return win32ArgChars(content) + 16;
    if (!Array.isArray(content)) return 16;
    let chars = 16;
    for (const part of content as AnyPart[]) {
        if (!part || typeof part !== 'object') continue;
        chars += partWin32Chars(part);
    }
    return chars;
}

/**
 * The message's bytes as the ACP flattening writes them: text as is, a tool
 * call as its name and JSON input, a tool result as its JSON output, plus a
 * role prefix. Images and files go as blocks of their own, not prompt text.
 */
function messageBytes(message: ModelMessage): number {
    const content = message.content as unknown;
    if (typeof content === 'string') return utf8Bytes(content) + 16;
    if (!Array.isArray(content)) return 16;
    let bytes = 16;
    for (const part of content as AnyPart[]) {
        if (!part || typeof part !== 'object') continue;
        switch (part.type) {
            case 'text':
            case 'reasoning':
                bytes += utf8Bytes(typeof part.text === 'string' ? part.text : '');
                break;
            case 'tool-call':
                bytes += utf8Bytes(String(part.toolName ?? '')) + utf8Bytes(JSON.stringify(part.input ?? null) ?? 'null') + 16;
                break;
            case 'tool-result':
                bytes += utf8Bytes(JSON.stringify(part.output ?? null) ?? 'null');
                break;
            case 'file':
            case 'image':
                break;
            default:
                bytes += utf8Bytes(JSON.stringify(part) ?? '');
        }
    }
    return bytes;
}

function clipText(text: string, cap: number): string {
    if (text.length <= cap) return text;
    const head = Math.floor(cap * 0.7);
    const tail = cap - head;
    return `${text.slice(0, head)}\n…[${text.length - cap} characters left out]…\n${text.slice(text.length - tail)}`;
}

function takeWin32Prefix(text: string, budget: number): string {
    if (budget <= 0 || text.length === 0) return '';
    let end = 0;
    let extra = 0;
    let backslashes = 0;
    let i = 0;
    while (i < text.length) {
        const ch = text.charCodeAt(i);
        const step = ch >= 0xd800 && ch <= 0xdbff && i + 1 < text.length ? 2 : 1;
        let nextExtra = extra;
        let nextBs = backslashes;
        if (ch === 0x5c /* \ */) {
            nextBs++;
        } else if (ch === 0x22 /* " */) {
            nextExtra += nextBs + 1;
            nextBs = 0;
        } else {
            nextBs = 0;
        }
        const cost = i + step + nextExtra + nextBs;
        if (cost > budget) break;
        i += step;
        end = i;
        extra = nextExtra;
        backslashes = nextBs;
    }
    return text.slice(0, end);
}

function takeWin32Suffix(text: string, budget: number): string {
    if (budget <= 0 || text.length === 0) return '';
    let start = text.length;
    let extra = 0;
    let beforeQuote = true;
    let i = text.length;
    while (i > 0) {
        const prev = text.charCodeAt(i - 1);
        const step = prev >= 0xdc00 && prev <= 0xdfff && i - 2 >= 0 ? 2 : 1;
        const ch = text.charCodeAt(i - step);
        let nextExtra = extra;
        let nextBeforeQuote = beforeQuote;
        if (ch === 0x22 /* " */) {
            nextExtra += 1;
            nextBeforeQuote = true;
        } else if (ch === 0x5c /* \ */) {
            if (beforeQuote) nextExtra += 1;
        } else {
            nextBeforeQuote = false;
        }
        const cost = text.length - (i - step) + nextExtra;
        if (cost > budget) break;
        i -= step;
        start = i;
        extra = nextExtra;
        beforeQuote = nextBeforeQuote;
    }
    return text.slice(start);
}

/**
 * Shorten `text` so `win32ArgChars(result) <= maxChars`, keeping a head+tail
 * split (`headRatio` from the front, the rest from the end) without splitting
 * UTF-16 surrogate pairs.
 */
function clipToWin32Chars(text: string, maxChars: number, headRatio = 0.7): string {
    if (win32ArgChars(text) <= maxChars) return text;
    if (maxChars <= 0) return '';
    const markerMax = win32ArgChars(`\n…[${text.length} characters left out]…\n`);
    const contentBudget = maxChars - markerMax;
    if (maxChars <= 64 || contentBudget <= 0) {
        return headRatio < 0.5 ? takeWin32Suffix(text, maxChars) : takeWin32Prefix(text, maxChars);
    }
    const headBudget = Math.floor(contentBudget * headRatio);
    const tailBudget = contentBudget - headBudget;
    const prefix = takeWin32Prefix(text, headBudget);
    const suffix = takeWin32Suffix(text, tailBudget);
    if (prefix.length + suffix.length >= text.length) {
        return headRatio < 0.5 ? takeWin32Suffix(text, maxChars) : takeWin32Prefix(text, maxChars);
    }
    const omitted = text.length - prefix.length - suffix.length;
    const out = `${prefix}\n…[${omitted} characters left out]…\n${suffix}`;
    if (win32ArgChars(out) <= maxChars) return out;
    return headRatio < 0.5 ? takeWin32Suffix(text, maxChars) : takeWin32Prefix(text, maxChars);
}

/** The part shortened to `cap`, or the same part when it already fits. */
function clipPart(part: AnyPart, cap: number, role: ModelMessage['role']): AnyPart {
    switch (part.type) {
        case 'text':
        case 'reasoning': {
            const text = typeof part.text === 'string' ? part.text : '';
            return text.length > cap ? { ...part, text: clipText(text, cap) } : part;
        }
        case 'tool-call': {
            const input = JSON.stringify(part.input ?? null) ?? 'null';
            return input.length > cap ? { ...part, input: { truncated: clipText(input, cap) } } : part;
        }
        case 'tool-result': {
            const output = JSON.stringify(part.output ?? null) ?? 'null';
            return output.length > cap ? { ...part, output: { type: 'text', value: clipText(output, cap) } } : part;
        }
        case 'file':
        case 'image': {
            // Tool messages only carry tool results; a file elsewhere becomes a note.
            if (role === 'tool') return part;
            const mediaType = typeof part.mediaType === 'string' ? part.mediaType : typeof part.mimeType === 'string' ? part.mimeType : 'file';
            return { type: 'text', text: `[${mediaType} attachment left out of this replay]` };
        }
        default:
            return part;
    }
}

function clipPartToWin32Chars(part: AnyPart, budget: number, headRatio: number): AnyPart {
    if (partWin32Chars(part) <= budget) return part;
    switch (part.type) {
        case 'text':
        case 'reasoning': {
            const text = typeof part.text === 'string' ? part.text : '';
            return { ...part, text: clipToWin32Chars(text, Math.max(0, budget - 4), headRatio) };
        }
        case 'tool-call': {
            const raw = JSON.stringify(part.input ?? null) ?? 'null';
            let cap = Math.max(0, budget - win32ArgChars(String(part.toolName ?? '')) - 44);
            let out: AnyPart = { ...part, input: { truncated: clipToWin32Chars(raw, cap, headRatio) } };
            while (cap > 0 && partWin32Chars(out) > budget) {
                cap = Math.floor(cap / 2);
                out = { ...part, input: { truncated: clipToWin32Chars(raw, cap, headRatio) } };
            }
            return out;
        }
        case 'tool-result': {
            const raw = JSON.stringify(part.output ?? null) ?? 'null';
            let cap = Math.max(0, budget - 40);
            let out: AnyPart = { ...part, output: { type: 'text', value: clipToWin32Chars(raw, cap, headRatio) } };
            while (cap > 0 && partWin32Chars(out) > budget) {
                cap = Math.floor(cap / 2);
                out = { ...part, output: { type: 'text', value: clipToWin32Chars(raw, cap, headRatio) } };
            }
            return out;
        }
        default:
            return part;
    }
}

function clipMessage(message: ModelMessage, cap: number): { message: ModelMessage; clipped: number } {
    const content = message.content as unknown;
    if (typeof content === 'string') {
        if (content.length <= cap) return { message, clipped: 0 };
        return { message: { ...message, content: clipText(content, cap) } as ModelMessage, clipped: 1 };
    }
    if (!Array.isArray(content)) return { message, clipped: 0 };
    let clipped = 0;
    const next = (content as AnyPart[]).map(part => {
        if (!part || typeof part !== 'object') return part;
        const out = clipPart(part, cap, message.role);
        if (out !== part) clipped++;
        return out;
    });
    return clipped > 0 ? { message: { ...message, content: next } as ModelMessage, clipped } : { message, clipped: 0 };
}

/**
 * Shorten `message` so `messageWin32Chars(result) <= targetChars`. For
 * multi-part user messages, earlier parts (prepended memory / context blocks)
 * are shortened first so the user's question at the end stays intact.
 */
function clipMessageToWin32Chars(message: ModelMessage, targetChars: number, headRatio: number): { message: ModelMessage; clipped: number } {
    if (messageWin32Chars(message) <= targetChars) return { message, clipped: 0 };
    const content = message.content as unknown;
    if (typeof content === 'string') {
        const next = clipToWin32Chars(content, Math.max(0, targetChars - 16), headRatio);
        return { message: { ...message, content: next } as ModelMessage, clipped: next !== content ? 1 : 0 };
    }
    if (!Array.isArray(content)) return { message, clipped: 0 };
    let excess = messageWin32Chars(message) - targetChars;
    let clipped = 0;
    const parts = content as AnyPart[];
    const next: AnyPart[] = [];
    for (let i = 0; i < parts.length; i++) {
        const part = parts[i];
        if (!part || typeof part !== 'object' || excess <= 0) {
            next.push(part);
            continue;
        }
        const cost = partWin32Chars(part);
        if (cost === 0) {
            next.push(part);
            continue;
        }
        const isLastText = i === parts.length - 1;
        // Drop leading context/memory text parts completely if needed before cutting the final part.
        if (!isLastText && (part.type === 'text' || part.type === 'reasoning') && cost <= excess) {
            excess -= cost;
            clipped++;
            continue;
        }
        const desired = Math.max(4, cost - excess);
        const out = clipPartToWin32Chars(part, desired, headRatio);
        const saved = cost - partWin32Chars(out);
        if (out !== part) clipped++;
        excess -= Math.max(0, saved);
        next.push(out);
    }
    return clipped > 0 ? { message: { ...message, content: next } as ModelMessage, clipped } : { message, clipped: 0 };
}

/**
 * The history to hand an ACP agent, within `budget.maxTokens` (and optional
 * `maxBytes` / Windows `maxChars`). Returns the input array itself when it
 * already fits.
 */
export function boundAcpReplayMessages(messages: ModelMessage[], budget: AcpReplayBudget): AcpReplayResult {
    const unchanged: AcpReplayResult = { messages, omittedMessages: 0, clippedParts: 0 };
    const maxBytes = budget.maxBytes ?? Infinity;
    const maxChars = budget.maxChars ?? Infinity;
    const hasCharLimit = Number.isFinite(maxChars);
    const listChars = (list: ModelMessage[]) => list.reduce((sum, m) => sum + messageWin32Chars(m), 0);
    const fits = (list: ModelMessage[], sys: string | undefined) =>
        list.reduce((sum, m) => sum + messageTokens(m), 0) <= budget.maxTokens &&
        list.reduce((sum, m) => sum + messageBytes(m), 0) <= maxBytes &&
        (!hasCharLimit || systemPromptWin32Chars(sys) + listChars(list) <= maxChars);

    const lastUser = messages.findLastIndex(m => m.role === 'user');
    if (lastUser < 0) {
        if (hasCharLimit && budget.systemPrompt && systemPromptWin32Chars(budget.systemPrompt) + listChars(messages) > maxChars) {
            const avail = Math.max(0, maxChars - listChars(messages) - 16);
            const clippedSystem = clipToWin32Chars(budget.systemPrompt, avail, 0.7);
            if (clippedSystem !== budget.systemPrompt) {
                return { messages, systemPrompt: clippedSystem, omittedMessages: 0, clippedParts: 1 };
            }
        }
        return unchanged;
    }

    if (fits(messages, budget.systemPrompt)) return unchanged;

    let leadingSystem = 0;
    while (leadingSystem < lastUser && messages[leadingSystem].role === 'system') leadingSystem++;
    const hasOlderHistory = lastUser > leadingSystem;

    const cap = budget.partCharCap ?? ACP_REPLAY_PART_CHAR_CAP;
    let clippedParts = 0;
    const clipped = messages.map((message, index) => {
        // The latest user message is the one a live session sends on its own: keep it whole unless Windows CreateProcessW forces a hard cap.
        if (index === lastUser) return message;
        const out = clipMessage(message, cap);
        clippedParts += out.clipped;
        return out.message;
    });

    // When a Windows CreateProcessW char budget is active, bound the system
    // prompt too so a large skill/instruction block cannot blow past 32,767
    // UTF-16 code units by itself (GitHub: alma#545).
    let currentSystem = budget.systemPrompt;
    let systemClipped = false;
    if (hasCharLimit && currentSystem && systemPromptWin32Chars(currentSystem) + listChars(clipped) > maxChars) {
        const fixedTailChars = clipped.slice(lastUser).reduce((s, m) => s + messageWin32Chars(m), 0);
        const minSys = Math.min(systemPromptWin32Chars(currentSystem), Math.floor(maxChars * 0.15));
        const availWithTail = maxChars - fixedTailChars;
        const desiredSys = hasOlderHistory ? Math.max(Math.floor(maxChars * 0.5), maxChars - listChars(clipped)) : availWithTail;
        const sysAllowance = Math.max(minSys, Math.min(desiredSys, availWithTail));
        const nextSys = clipToWin32Chars(currentSystem, Math.max(0, sysAllowance - 16), 0.7);
        if (nextSys !== currentSystem) {
            currentSystem = nextSys;
            systemClipped = true;
            clippedParts++;
        }
    }

    const resultWith = (outMessages: ModelMessage[], omittedMessages: number): AcpReplayResult => ({
        messages: outMessages,
        ...(systemClipped ? { systemPrompt: currentSystem } : {}),
        omittedMessages,
        clippedParts,
    });

    if (fits(clipped, currentSystem)) {
        // Keep the original messages reference when only systemPrompt was clipped.
        const outMessages = clippedParts === (systemClipped ? 1 : 0) ? messages : clipped;
        return resultWith(outMessages, 0);
    }

    const sizes = clipped.map(messageTokens);
    const byteSizes = clipped.map(messageBytes);
    const charSizes = hasCharLimit ? clipped.map(messageWin32Chars) : [];

    // Still too big: leave out the oldest turns. Leading system messages and
    // everything from the latest user message on always stay.
    const fixedOf = (list: number[]) => list.slice(0, leadingSystem).reduce((s, n) => s + n, 0) + list.slice(lastUser).reduce((s, n) => s + n, 0);
    const note = (count: number): ModelMessage => ({
        role: 'user',
        content: `[The ${count} earliest messages of this conversation were left out to fit the context window.]`,
    });
    const maxNote = note(messages.length);
    const remaining = budget.maxTokens - fixedOf(sizes) - messageTokens(maxNote);
    const remainingBytes = maxBytes - fixedOf(byteSizes) - messageBytes(maxNote);
    const remainingChars = hasCharLimit ? maxChars - systemPromptWin32Chars(currentSystem) - fixedOf(charSizes) - messageWin32Chars(maxNote) : Infinity;

    // The earliest user message whose suffix (up to the latest user message) fits.
    let start = lastUser;
    let used = 0;
    let usedBytes = 0;
    let usedChars = 0;
    for (let i = lastUser - 1; i >= leadingSystem; i--) {
        used += sizes[i];
        usedBytes += byteSizes[i];
        if (hasCharLimit) usedChars += charSizes[i];
        if (used > remaining || usedBytes > remainingBytes || usedChars > remainingChars) break;
        if (clipped[i].role === 'user') start = i;
    }
    const omittedMessages = start - leadingSystem;
    let outMessages = omittedMessages === 0 ? clipped : [...clipped.slice(0, leadingSystem), note(omittedMessages), ...clipped.slice(start)];

    // Hard Windows CreateProcessW enforcement: if leading system messages or
    // the latest user turn itself still exceed maxChars after omitting all
    // older turns, shorten leading system messages first, then the system
    // prompt, then the trailing user message (preserving its tail).
    if (hasCharLimit && systemPromptWin32Chars(currentSystem) + listChars(outMessages) > maxChars) {
        outMessages = [...outMessages];
        const totalOver = () => systemPromptWin32Chars(currentSystem) + listChars(outMessages) - maxChars;

        // 1. Shorten leading role:'system' messages inside outMessages.
        for (let i = 0; i < leadingSystem && totalOver() > 0; i++) {
            const cur = messageWin32Chars(outMessages[i]);
            const target = Math.max(16, cur - totalOver());
            const out = clipMessageToWin32Chars(outMessages[i], target, 0.7);
            if (out.clipped > 0) {
                outMessages[i] = out.message;
                clippedParts += out.clipped;
            }
        }

        // 2. Shorten the trailing turn (latest user message + any trailing parts)
        // keeping its tail (user's actual question after prepended [Context: …]).
        const tailStart = omittedMessages > 0 ? leadingSystem + 1 : leadingSystem;
        for (let i = tailStart; i < outMessages.length && totalOver() > 0; i++) {
            const cur = messageWin32Chars(outMessages[i]);
            const target = Math.max(16, cur - totalOver());
            const out = clipMessageToWin32Chars(outMessages[i], target, 0.3);
            if (out.clipped > 0) {
                outMessages[i] = out.message;
                clippedParts += out.clipped;
            }
        }

        // 3. Final fallback if systemPrompt alone still pushes over maxChars.
        if (currentSystem && totalOver() > 0) {
            const avail = Math.max(0, maxChars - listChars(outMessages) - 16);
            const nextSys = clipToWin32Chars(currentSystem, avail, 0.7);
            if (nextSys !== currentSystem) {
                currentSystem = nextSys;
                if (!systemClipped) {
                    systemClipped = true;
                    clippedParts++;
                }
            }
        }
    }

    return resultWith(outMessages, omittedMessages);
}
