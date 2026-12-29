import type { ModelMessage } from 'ai';
import { describe, expect, it } from 'vitest';
import {
    ACP_AGY_PROMPT_BYTES,
    ACP_WIN32_CMD_MAX_CHARS,
    ACP_WIN32_CMD_OVERHEAD_CHARS,
    acpReplayBudgetBytes,
    acpReplayBudgetTokens,
    acpWin32PromptCharBudget,
    boundAcpReplayMessages,
    messageWin32Chars,
    win32ArgChars,
} from './acp-replay-budget';
import { estimateTokensFromText } from './token-counter';

const user = (text: string): ModelMessage => ({ role: 'user', content: [{ type: 'text', text }] });
const assistantCall = (id: string, input: unknown): ModelMessage => ({
    role: 'assistant',
    content: [{ type: 'tool-call', toolCallId: id, toolName: 'Read', input }],
});
const toolResult = (id: string, value: string): ModelMessage => ({
    role: 'tool',
    content: [{ type: 'tool-result', toolCallId: id, toolName: 'Read', output: { type: 'text', value } }],
});

const tokens = (messages: ModelMessage[]) => messages.reduce((sum, m) => sum + estimateTokensFromText(JSON.stringify(m.content)) + 4, 0);

/** A long agent thread: many turns, each with a big tool result (ferock's case). */
function longThread(turns: number, resultChars: number): ModelMessage[] {
    const messages: ModelMessage[] = [{ role: 'system', content: 'You are Alma.' }];
    for (let t = 0; t < turns; t++) {
        messages.push(user(`step ${t}`), assistantCall(`c${t}`, { file_path: `/f${t}` }), toolResult(`c${t}`, 'x'.repeat(resultChars)));
        messages.push({ role: 'assistant', content: [{ type: 'text', text: `done ${t}` }] });
    }
    messages.push(user('and now the next thing'));
    return messages;
}

describe('boundAcpReplayMessages', () => {
    it('returns the same array when the history already fits', () => {
        const messages = longThread(3, 100);
        const result = boundAcpReplayMessages(messages, { maxTokens: 100_000 });
        expect(result.messages).toBe(messages);
        expect(result.omittedMessages).toBe(0);
    });

    it('keeps a fresh-session replay of a thread far over the window within budget', () => {
        // ~60 turns × 200k chars of tool output ≈ 3M tokens: one flattened prompt of
        // this size is what made Claude Code fail with "too_few_groups" / "Prompt is too long".
        const messages = longThread(60, 200_000);
        const maxTokens = acpReplayBudgetTokens(200_000);
        expect(tokens(messages)).toBeGreaterThan(maxTokens * 10);

        const result = boundAcpReplayMessages(messages, { maxTokens });
        expect(tokens(result.messages)).toBeLessThanOrEqual(maxTokens);
        expect(result.clippedParts).toBeGreaterThan(0);
        // The system prompt and the latest user message survive untouched.
        expect(result.messages[0]).toBe(messages[0]);
        expect(result.messages.at(-1)).toBe(messages.at(-1));
    });

    it('leaves out the oldest turns at a user boundary when clipping is not enough', () => {
        const messages = longThread(400, 50_000);
        const result = boundAcpReplayMessages(messages, { maxTokens: 20_000 });
        expect(result.omittedMessages).toBeGreaterThan(0);
        expect(tokens(result.messages)).toBeLessThanOrEqual(20_000);
        expect(result.messages[0].role).toBe('system');
        expect(result.messages[1]).toMatchObject({ role: 'user', content: expect.stringContaining(`${result.omittedMessages} earliest messages`) });
        // The kept history starts with a user message, so every tool call keeps its result.
        expect(result.messages[2].role).toBe('user');
        const calls = new Set<string>();
        for (const m of result.messages) {
            if (!Array.isArray(m.content)) continue;
            for (const part of m.content as Array<{ type: string; toolCallId?: string }>) {
                if (part.type === 'tool-call') calls.add(part.toolCallId!);
                if (part.type === 'tool-result') expect(calls.has(part.toolCallId!)).toBe(true);
            }
        }
        expect(result.messages.at(-1)).toBe(messages.at(-1));
    });

    it('never clips the latest user message, which a live session sends on its own', () => {
        const huge = 'y'.repeat(100_000);
        const messages = [user('old'), toolResult('c0', 'z'.repeat(100_000)), user(huge)];
        const result = boundAcpReplayMessages(messages, { maxTokens: 1_000 });
        const last = result.messages.at(-1)!;
        expect(last).toBe(messages[2]);
        expect(result.messages.filter(m => m.role === 'user').at(-1)).toBe(messages[2]);
    });

    it('replaces older attachments with a note once over budget', () => {
        const messages: ModelMessage[] = [
            { role: 'user', content: [{ type: 'file', mediaType: 'image/png', data: 'A'.repeat(400_000) }] },
            { role: 'assistant', content: [{ type: 'text', text: 'nice picture' }] },
            user('what next'),
        ];
        const result = boundAcpReplayMessages(messages, { maxTokens: 10_000 });
        expect(result.messages[0].content).toEqual([{ type: 'text', text: '[image/png attachment left out of this replay]' }]);
    });

    // agy keeps only the first ~192 KB of a prompt, whatever the model's window: a
    // 481 KB replay lost its tail, the newest question, and agy answered the one
    // before it again (Discord: watsonldac, tovelo).
    it("keeps agy's replay under its byte limit with the newest question whole", () => {
        const flattenedBytes = (messages: ModelMessage[]) =>
            messages.reduce((sum, m) => {
                if (typeof m.content === 'string') return sum + Buffer.byteLength(m.content);
                return (
                    sum +
                    (m.content as Array<Record<string, unknown>>).reduce((n, part) => {
                        if (part.type === 'text') return n + Buffer.byteLength(String(part.text));
                        if (part.type === 'tool-call') return n + Buffer.byteLength(`[Tool Call: ${part.toolName}(${JSON.stringify(part.input)})]`);
                        if (part.type === 'tool-result') return n + Buffer.byteLength(JSON.stringify(part.output));
                        return n;
                    }, 0)
                );
            }, 0);
        const messages: ModelMessage[] = [];
        for (let t = 0; t < 40; t++) {
            messages.push(
                user(`第 ${t} 个问题：检查虚拟机状态`),
                assistantCall(`c${t}`, { command: `qm status ${t}` }),
                toolResult(`c${t}`, '日志输出'.repeat(1000))
            );
            messages.push({ role: 'assistant', content: [{ type: 'text', text: `第 ${t} 轮的结论` }] });
        }
        const question = '仓库里能把 agy cli 配置到 magpie 上的插件，你觉得哪个好用？';
        messages.push(user(question));
        expect(flattenedBytes(messages)).toBeGreaterThan(400_000);

        const systemPrompt = '你是 Alma。'.repeat(2000);
        // Gemini's 1M window: the token budget alone lets all of it through.
        const maxTokens = acpReplayBudgetTokens(1_000_000);
        expect(boundAcpReplayMessages(messages, { maxTokens }).messages).toBe(messages);

        const maxBytes = acpReplayBudgetBytes(true, systemPrompt)!;
        expect(maxBytes).toBe(ACP_AGY_PROMPT_BYTES - Buffer.byteLength(systemPrompt));
        const result = boundAcpReplayMessages(messages, { maxTokens, maxBytes });
        expect(flattenedBytes(result.messages)).toBeLessThanOrEqual(maxBytes);
        expect(Buffer.byteLength(systemPrompt) + flattenedBytes(result.messages)).toBeLessThan(192_000);
        expect(result.omittedMessages).toBeGreaterThan(0);
        expect(result.messages.at(-1)).toBe(messages.at(-1));
        // The newest turns before it are kept, the oldest go.
        expect(JSON.stringify(result.messages)).toContain('第 39 轮的结论');
        expect(JSON.stringify(result.messages)).not.toContain('第 0 个问题');
    });

    it('sets no byte limit for agents other than agy', () => {
        expect(acpReplayBudgetBytes(false, 'x')).toBeUndefined();
        expect(acpReplayBudgetBytes(true, 'x'.repeat(500_000))).toBe(16_000);
    });

    describe('Windows CreateProcessW 32,767 UTF-16 char limit (#545)', () => {
        it('computes win32 prompt char budget from 32,767 minus command, args, cwd, and overhead', () => {
            expect(acpWin32PromptCharBudget(false, { platform: 'win32', command: 'claude-code-acp' })).toBeUndefined();
            expect(acpWin32PromptCharBudget(true, { platform: 'darwin', command: 'agy-acp' })).toBeUndefined();
            expect(acpWin32PromptCharBudget(true, { platform: 'linux', command: 'agy-acp' })).toBeUndefined();

            const bare = acpWin32PromptCharBudget(true, { platform: 'win32', command: 'agy-acp' })!;
            expect(bare).toBe(ACP_WIN32_CMD_MAX_CHARS - 'agy-acp'.length - ACP_WIN32_CMD_OVERHEAD_CHARS);
            expect(bare).toBeLessThan(ACP_WIN32_CMD_MAX_CHARS);

            const cmd = 'C:\\Users\\dev\\AppData\\Roaming\\npm\\agy-acp.cmd';
            const cwd = 'C:\\Users\\dev\\projects\\alma';
            const withPaths = acpWin32PromptCharBudget(true, { platform: 'win32', command: cmd, args: ['--verbose'], cwd })!;
            const expectedCmdChars = win32ArgChars(`${cmd} --verbose`) + win32ArgChars(cwd);
            expect(withPaths).toBe(ACP_WIN32_CMD_MAX_CHARS - expectedCmdChars - ACP_WIN32_CMD_OVERHEAD_CHARS);
            expect(withPaths).toBeLessThan(bare);

            // Even an absurdly long command never yields 0 (which Go treats as unlimited).
            const extreme = acpWin32PromptCharBudget(true, { platform: 'win32', command: 'a'.repeat(32_000) })!;
            expect(extreme).toBeGreaterThan(0);
            expect(extreme).toBeLessThanOrEqual(ACP_WIN32_CMD_MAX_CHARS - 32_000);
        });

        it('counts UTF-16 code units and Windows argv quote escaping accurately', () => {
            expect(win32ArgChars('hello')).toBe(5);
            // CJK characters are 1 UTF-16 unit each (not 3 UTF-8 bytes).
            expect(win32ArgChars('你好世界')).toBe(4);
            // Surrogate pair emoji is 2 UTF-16 units.
            expect(win32ArgChars('😀')).toBe(2);
            // Double quotes and preceding/trailing backslashes expand when quoted for CreateProcessW.
            expect(win32ArgChars('a"b')).toBe(4);
            expect(win32ArgChars('a\\"b')).toBe(6);
            expect(win32ArgChars('C:\\foo\\')).toBe(8);
        });

        it('bounds a fresh thread whose system prompt + context exceed 32,767 chars without touching the user turn', () => {
            // Reproduces #545: 28,131-char system prompt + ~14,321-char fresh user turn (context + reminders + 7-char ask) = 42,452 chars.
            const systemPrompt = 'SYSTEM INFO - Windows.\n' + 'skill-entry '.repeat(2340) + '\nEND_CAPABILITIES';
            expect(systemPrompt.length).toBeGreaterThan(28_000);

            const userAsk = '你好，帮我查一下';
            const freshUser = user(`[Context: ${'ctx '.repeat(1765)}]\n\n${'<reminder>note</reminder>\n'.repeat(280)}\n${userAsk}`);
            const messages: ModelMessage[] = [freshUser];
            const maxChars = acpWin32PromptCharBudget(true, { platform: 'win32', command: 'agy-acp', cwd: 'C:\\work\\repo' })!;

            expect(win32ArgChars(systemPrompt) + messageWin32Chars(freshUser)).toBeGreaterThan(ACP_WIN32_CMD_MAX_CHARS);

            const result = boundAcpReplayMessages(messages, {
                maxTokens: acpReplayBudgetTokens(1_000_000),
                maxChars,
                systemPrompt,
            });
            expect(result.systemPrompt).toBeDefined();
            expect(result.clippedParts).toBeGreaterThanOrEqual(1);
            expect(result.omittedMessages).toBe(0);
            expect(result.messages).toBe(messages);
            expect(result.systemPrompt).toContain('SYSTEM INFO - Windows.');
            expect(result.systemPrompt).toContain('END_CAPABILITIES');

            const totalWin32 = win32ArgChars(result.systemPrompt!) + 16 + result.messages.reduce((s, m) => s + messageWin32Chars(m), 0);
            expect(totalWin32).toBeLessThanOrEqual(maxChars);
            expect(totalWin32).toBeLessThan(ACP_WIN32_CMD_MAX_CHARS);
        });

        it('bounds both systemPrompt and multi-turn history under the Windows 32,767 char ceiling', () => {
            const systemPrompt = '你是 Alma。'.repeat(4_000); // 28,000 UTF-16 chars
            const messages: ModelMessage[] = [];
            for (let t = 0; t < 20; t++) {
                messages.push(
                    user(`turn ${t} ask`),
                    assistantCall(`c${t}`, { path: `C:\\repo\\file_${t}.ts`, q: 'a"b' }),
                    toolResult(`c${t}`, '{"k":"v"}'.repeat(500))
                );
                messages.push({ role: 'assistant', content: [{ type: 'text', text: `turn ${t} answer` }] });
            }
            messages.push(user('latest question'));

            const maxChars = acpWin32PromptCharBudget(true, { platform: 'win32', command: 'agy-acp' })!;
            const result = boundAcpReplayMessages(messages, {
                maxTokens: acpReplayBudgetTokens(1_000_000),
                maxChars,
                systemPrompt,
            });
            expect(result.systemPrompt).toBeDefined();
            expect(result.omittedMessages).toBeGreaterThan(0);
            expect(result.messages.at(-1)).toBe(messages.at(-1));
            const totalWin32 = win32ArgChars(result.systemPrompt!) + 16 + result.messages.reduce((s, m) => s + messageWin32Chars(m), 0);
            expect(totalWin32).toBeLessThanOrEqual(maxChars);
            expect(totalWin32).toBeLessThan(ACP_WIN32_CMD_MAX_CHARS);
        });

        it('still enforces the Windows ceiling when the latest user turn alone exceeds 32,767 chars, keeping the tail question', () => {
            const systemPrompt = 'System rules.\n' + 's'.repeat(28_000);
            const question = 'FINAL_USER_QUESTION_MUST_SURVIVE';
            const messages: ModelMessage[] = [
                {
                    role: 'user',
                    content: [
                        { type: 'text', text: `<memories>${'m'.repeat(15_000)}</memories>` },
                        { type: 'text', text: `[Context: ${'c'.repeat(30_000)}]\n\n${question}` },
                    ],
                },
            ];
            const maxChars = acpWin32PromptCharBudget(true, { platform: 'win32', command: 'agy-acp' })!;
            const result = boundAcpReplayMessages(messages, {
                maxTokens: acpReplayBudgetTokens(1_000_000),
                maxChars,
                systemPrompt,
            });
            const totalWin32 = win32ArgChars(result.systemPrompt ?? systemPrompt) + 16 + result.messages.reduce((s, m) => s + messageWin32Chars(m), 0);
            expect(totalWin32).toBeLessThanOrEqual(maxChars);
            expect(JSON.stringify(result.messages)).toContain(question);
        });

        it('leaves short prompts untouched on Windows and does not split UTF-16 surrogate pairs when clipping', () => {
            const shortSys = 'You are Alma.';
            const shortMsgs = [user('hi')];
            const maxChars = acpWin32PromptCharBudget(true, { platform: 'win32', command: 'agy-acp' })!;
            const untouched = boundAcpReplayMessages(shortMsgs, { maxTokens: 50_000, maxChars, systemPrompt: shortSys });
            expect(untouched.messages).toBe(shortMsgs);
            expect(untouched.systemPrompt).toBeUndefined();
            expect(untouched.clippedParts).toBe(0);

            // Emoji-heavy system prompt clipped cleanly without lone surrogates.
            const emojiSys = '😀'.repeat(20_000); // 40,000 UTF-16 code units
            const res = boundAcpReplayMessages(shortMsgs, { maxTokens: 50_000, maxChars, systemPrompt: emojiSys });
            expect(res.systemPrompt).toBeDefined();
            expect(win32ArgChars(res.systemPrompt!) + 16 + messageWin32Chars(shortMsgs[0])).toBeLessThanOrEqual(maxChars);
            // Verify no unpaired UTF-16 surrogates.
            for (let i = 0; i < res.systemPrompt!.length; i++) {
                const c = res.systemPrompt!.charCodeAt(i);
                if (c >= 0xd800 && c <= 0xdbff) {
                    const next = res.systemPrompt!.charCodeAt(i + 1);
                    expect(next).toBeGreaterThanOrEqual(0xdc00);
                    expect(next).toBeLessThanOrEqual(0xdfff);
                    i++;
                } else {
                    expect(c < 0xdc00 || c > 0xdfff).toBe(true);
                }
            }
        });
    });
});
