import { execFile } from 'node:child_process';
import { createServer, type IncomingMessage, type ServerResponse } from 'node:http';
import path from 'node:path';
import { promisify } from 'node:util';
import { describe, expect, it } from 'vitest';

const execFileAsync = promisify(execFile);
const cliPath = path.resolve(process.cwd(), 'bin/alma');

type Call = { method: string; url: string; body: unknown };

async function mockBotsServer() {
    const calls: Call[] = [];
    const server = createServer((req: IncomingMessage, res: ServerResponse) => {
        let raw = '';
        req.on('data', c => (raw += c));
        req.on('end', () => {
            const body = raw ? JSON.parse(raw) : undefined;
            calls.push({ method: req.method!, url: req.url!, body });
            res.writeHead(200, { 'Content-Type': 'application/json' });
            res.end(
                JSON.stringify({
                    id: 'bot_1',
                    name: body?.name ?? 'Architect',
                    slug: body?.slug ?? 'architect',
                    dmThreadId: 'th_dm_1',
                    reasoningEffort: body?.reasoningEffort ?? undefined,
                })
            );
        });
    });
    await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
    const addr = server.address();
    if (!addr || typeof addr === 'string') throw new Error('no port');
    return {
        calls,
        url: `http://127.0.0.1:${addr.port}`,
        close: () => new Promise<void>(r => server.close(() => r())),
    };
}

describe('alma bot --reasoning-effort / --effort', () => {
    it('supports off/minimal/ultra/persistent on create, from-template, and update, and resets to null', async () => {
        const srv = await mockBotsServer();
        const env = { ...process.env, ALMA_API_URL: srv.url };
        try {
            await execFileAsync(process.execPath, [cliPath, 'bot', 'create', 'Notifier', '--slug', 'notifier', '--effort', 'OFF'], { env });
            expect(srv.calls.at(-1)).toMatchObject({
                method: 'POST',
                url: '/api/bots',
                body: { name: 'Notifier', slug: 'notifier', reasoningEffort: 'off' },
            });

            await execFileAsync(process.execPath, [cliPath, 'bot', 'from-template', 'developer', '--slug', 'dev-min', '--reasoning-effort', 'minimal'], { env });
            expect(srv.calls.at(-1)).toMatchObject({
                method: 'POST',
                url: '/api/bots/from-template',
                body: { templateId: 'developer', overrides: { slug: 'dev-min', reasoningEffort: 'minimal' } },
            });

            for (const level of ['ultra', 'persistent']) {
                await execFileAsync(process.execPath, [cliPath, 'bot', 'update', 'notifier', '--effort', level], { env });
                expect(srv.calls.at(-1)).toEqual({
                    method: 'PUT',
                    url: '/api/bots/notifier',
                    body: { reasoningEffort: level },
                });
            }

            await execFileAsync(process.execPath, [cliPath, 'bot', 'update', 'notifier', '--reasoning-effort', 'default'], { env });
            expect(srv.calls.at(-1)).toEqual({
                method: 'PUT',
                url: '/api/bots/notifier',
                body: { reasoningEffort: null },
            });
        } finally {
            await srv.close();
        }
    });

    it('rejects invalid reasoning effort values before calling the API', async () => {
        const srv = await mockBotsServer();
        const env = { ...process.env, ALMA_API_URL: srv.url };
        try {
            await expect(
                execFileAsync(process.execPath, [cliPath, 'bot', 'update', 'notifier', '--effort', 'bogus'], { env })
            ).rejects.toThrow();
            expect(srv.calls).toHaveLength(0);
        } finally {
            await srv.close();
        }
    });
});
