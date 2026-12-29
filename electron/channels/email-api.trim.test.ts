import type { AddressInfo } from 'node:net';
import { afterAll, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';

const mocks = vi.hoisted(() => ({
    createEmailAccount: vi.fn((input: Record<string, unknown>) => ({ id: 'em_1', ...input })),
    updateEmailAccount: vi.fn((id: string, updates: Record<string, unknown>) => ({ id, password: 'saved', ...updates })),
    getEmailAccountById: vi.fn(),
    testAccount: vi.fn(async () => ({ imap: true, smtp: true })),
    syncRunners: vi.fn(),
}));

vi.mock('../database-sqlite', () => ({
    databaseService: {
        createEmailAccount: mocks.createEmailAccount,
        updateEmailAccount: mocks.updateEmailAccount,
        getEmailAccountById: mocks.getEmailAccountById,
    },
}));
vi.mock('./email-manager', () => ({
    emailChannelManager: {
        syncRunners: mocks.syncRunners,
        testAccount: mocks.testAccount,
    },
    parseInboxAttachments: vi.fn(),
    parseInboxDraft: vi.fn(),
    parseMailForGo: vi.fn(),
    notifyNewMail: vi.fn(),
}));

import express from 'express';
import { registerEmailRoutes } from './email-api';

describe('email account routes trim whitespace', () => {
    let base = '';
    let server: import('node:http').Server;

    beforeAll(async () => {
        const app = express();
        app.use(express.json());
        registerEmailRoutes(app, vi.fn());
        server = await new Promise(resolve => {
            const s = app.listen(0, '127.0.0.1', () => resolve(s));
        });
        base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
    });
    afterAll(() => server.close());
    beforeEach(() => vi.clearAllMocks());

    const req = (method: string, path: string, body: unknown) =>
        fetch(`${base}${path}`, {
            method,
            headers: { 'content-type': 'application/json' },
            body: JSON.stringify(body),
        });

    it('trims hosts, email, name and username on create while preserving password', async () => {
        const res = await req('POST', '/api/email/accounts', {
            name: '  Work  ',
            email: '  user@gmail.com  ',
            imapHost: '  imap.gmail.com  ',
            smtpHost: '  smtp.gmail.com  ',
            username: '  user@gmail.com  ',
            password: '  secret  ',
        });
        expect(res.status).toBe(200);
        expect(mocks.createEmailAccount).toHaveBeenCalledWith(
            expect.objectContaining({
                name: 'Work',
                email: 'user@gmail.com',
                imapHost: 'imap.gmail.com',
                smtpHost: 'smtp.gmail.com',
                username: 'user@gmail.com',
                password: '  secret  ',
            })
        );
    });

    it('trims hosts, email, name and username on update while preserving password', async () => {
        const res = await req('PUT', '/api/email/accounts/em_1', {
            name: '  Personal  ',
            email: '  me@gmail.com  ',
            imapHost: '  imap.gmail.com  ',
            smtpHost: '  smtp.gmail.com  ',
            username: '  me@gmail.com  ',
            password: '  padded pass  ',
        });
        expect(res.status).toBe(200);
        expect(mocks.updateEmailAccount).toHaveBeenCalledWith('em_1', {
            name: 'Personal',
            email: 'me@gmail.com',
            imapHost: 'imap.gmail.com',
            smtpHost: 'smtp.gmail.com',
            username: 'me@gmail.com',
            password: '  padded pass  ',
        });
    });

    it('trims testAccount inputs while preserving password', async () => {
        const res = await req('POST', '/api/email/accounts/test', {
            imapHost: '  imap.gmail.com  ',
            smtpHost: '  smtp.gmail.com  ',
            username: '  user@gmail.com  ',
            password: '  secret  ',
        });
        expect(res.status).toBe(200);
        expect(mocks.testAccount).toHaveBeenCalledWith(
            expect.objectContaining({
                imapHost: 'imap.gmail.com',
                smtpHost: 'smtp.gmail.com',
                username: 'user@gmail.com',
                password: '  secret  ',
            })
        );
    });

    it('falls back to saved username when testing with whitespace-only username', async () => {
        mocks.getEmailAccountById.mockReturnValueOnce({ username: 'saved@gmail.com', password: '  saved pass  ' });
        const res = await req('POST', '/api/email/accounts/test', {
            accountId: 'em_1',
            imapHost: ' imap.gmail.com ',
            smtpHost: ' smtp.gmail.com ',
            username: '   ',
        });
        expect(res.status).toBe(200);
        expect(mocks.testAccount).toHaveBeenCalledWith(
            expect.objectContaining({
                imapHost: 'imap.gmail.com',
                smtpHost: 'smtp.gmail.com',
                username: 'saved@gmail.com',
                password: '  saved pass  ',
            })
        );
    });
});
