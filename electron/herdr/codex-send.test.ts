import os from 'node:os';
import path from 'node:path';
import fs from 'node:fs';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { HerdrRpcError } from './client';
import { CODEX_DROPPED_MESSAGE, CODEX_STILL_MS } from './codex-send';
import { HerdrCoreSource } from './core-source';
import { codexComposer } from './core-status';
import { composerDraft, composerHolds } from './submit';

const CODEX_RULE = '────────────────────────────────────────────────────────────';

describe('codexComposer on Codex 0.180+ bordered box', () => {
    const bordered = (body: string) => ['• Ready', CODEX_RULE, `› ${body}`, CODEX_RULE, '  GPT-5.4 · 100% left · C:\\repo'].join('\n');

    it('stops at the closing rule instead of swallowing footer rows', () => {
        expect(codexComposer(bordered(''))).toBe('');
        expect(composerDraft('codex', bordered(''))).toBeNull();
        expect(composerDraft('codex', bordered('Ask Codex to do anything'))).toBeNull();
    });

    it('keeps multi-line board prompts with blank lines inside the bordered composer', () => {
        const prompt = '大哥\n\n要叫我大哥\n\n---\n[Board context] You are the chat of card c_1';
        const screen = [
            CODEX_RULE,
            '› 大哥',
            '',
            '  要叫我大哥',
            '',
            '  ---',
            '  [Board context] You are the chat of card c_1',
            CODEX_RULE,
            '  GPT-5.4 · 100% left · C:\\repo',
        ].join('\n');
        const box = codexComposer(screen);
        expect(box).toContain('要叫我大哥');
        expect(box).not.toContain('GPT-5.4');
        expect(composerHolds(screen, prompt)).toBe(true);
    });
});

describe('HerdrCoreSource fresh Codex first-prompt guard (#1317)', () => {
    const dirs: string[] = [];
    afterEach(() => {
        vi.restoreAllMocks();
        for (const d of dirs.splice(0)) fs.rmSync(d, { recursive: true, force: true });
    });

    function setup(opts: { boxAfter?: number; moving?: number; drops?: number; started?: boolean | undefined; blocked?: boolean } = {}) {
        const home = fs.mkdtempSync(path.join(os.tmpdir(), 'alma-codex-send-'));
        dirs.push(home);
        let clock = 1_000_000;
        vi.spyOn(Date, 'now').mockImplementation(() => clock);
        vi.spyOn(globalThis, 'setTimeout').mockImplementation(((fn: () => void, ms?: number) => {
            clock += ms ?? 0;
            void Promise.resolve().then(fn);
            return 0;
        }) as never);

        let boxAfter = opts.boxAfter ?? 0;
        let moving = opts.moving ?? 0;
        let drops = opts.drops ?? 0;
        const talk: string[] = [];
        let working = false;
        const sent: string[] = [];
        const sentAt: number[] = [];

        const screen = () => {
            if (opts.blocked) {
                return ['Do you trust the contents of this directory?', '', '› 1. Yes, continue', '  2. No, quit', '', '  Press enter to continue'].join('\n');
            }
            if (boxAfter > 0) {
                boxAfter--;
                return 'PS C:\\repo> codex --no-daemon\n';
            }
            const rows = ['╭────────────────────────╮', '│ >_ OpenAI Codex 0.180  │', '╰────────────────────────╯', ...talk];
            if (moving > 0) {
                moving--;
                rows.push('  loading' + '.'.repeat(moving + 1));
            }
            if (working) rows.push('• Working (1s • esc to interrupt)');
            rows.push(CODEX_RULE, '› Ask Codex to do anything', CODEX_RULE, '  gpt-5.4 · 100% left · C:\\repo');
            return rows.join('\n');
        };

        const client = {
            call: async (method: string, params: Record<string, unknown>) => {
                if (method === 'terminal.get') {
                    return {
                        address: 't1',
                        pid: 199,
                        argv: ['pwsh.exe'],
                        cols: 120,
                        rows: 40,
                        foreground: { name: 'codex.exe', pid: 200, argv: ['codex.exe'], cwd: 'C:\\repo' },
                    };
                }
                if (method === 'terminal.read') return { text: screen() };
                if (method === 'terminal.send') {
                    const text = String(params.text ?? '');
                    sent.push(text);
                    sentAt.push(clock);
                    if (boxAfter === 0) {
                        if (drops > 0) {
                            drops--;
                        } else {
                            talk.push('› ' + text.split('\n')[0]);
                            working = true;
                        }
                    }
                    return opts.started === undefined ? { ok: true } : { ok: true, started: opts.started };
                }
                return {};
            },
            type: async () => {},
            observe: async () => ({ data: '', cols: 120, rows: 40 }),
        };

        const src = new HerdrCoreSource(client as never, {
            home,
            appSocket: path.join(home, 'app.sock'),
            claudeConfigDirs: () => [],
            codex: { find: () => [] } as never,
        });
        (src as unknown as { agentStartedAt: Map<string, number> }).agentStartedAt.set('t1', clock);
        return { src, sent, sentAt, now: () => clock };
    }

    it('waits for composer to appear and settle before sending the first prompt', async () => {
        const { src, sent, sentAt, now } = setup({ boxAfter: 5, moving: 3 });
        const from = now();
        await src.call('agent.prompt', { target: 'hc:t1', text: '大哥\n\n要叫我大哥' }, 7_000);
        expect(sent).toHaveLength(1);
        expect(sentAt[0] - from).toBeGreaterThanOrEqual(CODEX_STILL_MS);
    });

    it('retries once when first prompt is silently dropped and fails with not_submitted if dropped twice', async () => {
        const ok = setup({ drops: 1 });
        const res = (await ok.src.call('agent.prompt', { target: 'hc:t1', text: '大哥\n\n要叫我大哥' }, 7_000)) as { started?: boolean };
        expect(res?.started).toBe(true);
        expect(ok.sent).toHaveLength(2);

        const fail = setup({ drops: 9 });
        await expect(fail.src.call('agent.prompt', { target: 'hc:t1', text: '大哥\n\n要叫我大哥' }, 7_000)).rejects.toMatchObject({
            code: 'not_submitted',
            message: CODEX_DROPPED_MESSAGE,
        });
        expect(fail.sent).toHaveLength(2);
    });

    it('refuses with agent_blocked if cold start shows a trust dialog', async () => {
        const { src, sent } = setup({ blocked: true });
        await expect(src.call('agent.prompt', { target: 'hc:t1', text: '大哥\n\n要叫我大哥' }, 7_000)).rejects.toThrow(HerdrRpcError);
        expect(sent).toHaveLength(0);
    });
});
