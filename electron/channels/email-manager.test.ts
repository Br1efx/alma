import fs from 'fs';
import os from 'os';
import path from 'path';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const mocks = vi.hoisted(() => ({
    userData: '',
    fetchMessages: [] as Array<{ uid: number; source: Buffer }>,
    createdItems: [] as Array<Record<string, unknown>>,
    account: {
        id: 'em_dup',
        name: 'Dup Account',
        email: 'dup@example.invalid',
        imapHost: '127.0.0.1',
        imapPort: 143,
        imapSecure: false,
        smtpHost: '127.0.0.1',
        smtpPort: 25,
        smtpSecure: false,
        username: 'u',
        password: 'p',
        enabled: false,
        notify: false,
        lastUid: 100,
        uidValidity: '1',
    },
}));

vi.mock('../headless/electron-shim', () => ({
    app: {
        getPath: () => mocks.userData,
        getLocale: () => 'en-US',
    },
}));
vi.mock('nodemailer', () => ({ default: {} }));
vi.mock('imapflow', () => ({
    ImapFlow: class {
        mailbox = { uidValidity: 1 };
        async connect() {}
        async mailboxOpen() {}
        async *fetch() {
            for (const msg of mocks.fetchMessages) yield msg;
        }
        async logout() {}
        close() {}
    },
}));
vi.mock('../database-sqlite', () => ({
    databaseService: {
        getEmailAccountById: () => mocks.account,
        hasInboxItemByMessageId: () => false,
        updateEmailAccount: vi.fn(),
        createInboxItem: vi.fn((item: Record<string, unknown>) => {
            const full = { id: 'mail_1', ...item };
            mocks.createdItems.push(full);
            return full;
        }),
    },
}));

import { emailChannelManager, uniqueAttachmentName } from './email-manager';

describe('uniqueAttachmentName', () => {
    it('disambiguates duplicate, case-colliding, and edge-case filenames', () => {
        const cases: Array<[string[], string[]]> = [
            [
                ['report.txt', 'report.txt', 'report.txt'],
                ['report.txt', 'report-2.txt', 'report-3.txt'],
            ],
            [
                ['report.txt', 'report-2.txt', 'report.txt'],
                ['report.txt', 'report-2.txt', 'report-3.txt'],
            ],
            [
                ['report.txt', 'report.txt', 'report-2.txt'],
                ['report.txt', 'report-2.txt', 'report-2-2.txt'],
            ],
            [
                ['Report.txt', 'report.txt', 'REPORT.TXT'],
                ['Report.txt', 'report-2.txt', 'REPORT-3.TXT'],
            ],
            [
                ['README', 'README'],
                ['README', 'README-2'],
            ],
            [
                ['.env', '.env'],
                ['.env', '.env-2'],
            ],
            [
                ['archive.tar.gz', 'archive.tar.gz'],
                ['archive.tar.gz', 'archive.tar-2.gz'],
            ],
            [
                ['foo.', 'foo.'],
                ['foo.', 'foo.-2'],
            ],
            [
                ['报告.txt', '报告.txt'],
                ['报告.txt', '报告-2.txt'],
            ],
        ];
        for (const [input, expected] of cases) {
            const used = new Set<string>();
            expect(input.map(name => uniqueAttachmentName(name, used))).toEqual(expected);
        }
    });
});

describe('EmailAccountRunner.storeMessage duplicate attachments', () => {
    beforeEach(() => {
        mocks.userData = fs.mkdtempSync(path.join(os.tmpdir(), 'alma-email-dup-'));
        mocks.fetchMessages = [];
        mocks.createdItems = [];
    });

    afterEach(() => {
        if (mocks.userData) {
            fs.rmSync(mocks.userData, { recursive: true, force: true });
        }
    });

    it('writes distinct files for attachments with colliding filenames in one email', async () => {
        const raw = [
            'From: alice@example.invalid',
            'To: bob@example.invalid',
            'Subject: Duplicate reports',
            'Message-ID: <dup-node-store@example.invalid>',
            'MIME-Version: 1.0',
            'Content-Type: multipart/mixed; boundary="b"',
            '',
            '--b',
            'Content-Type: text/plain; charset=utf-8',
            '',
            'See attached',
            '--b',
            'Content-Type: text/csv',
            'Content-Disposition: attachment; filename="report.txt"',
            '',
            'first',
            '--b',
            'Content-Type: text/csv',
            'Content-Disposition: attachment; filename="report.txt"',
            '',
            'second',
            '--b',
            'Content-Type: text/csv',
            'Content-Disposition: attachment; filename="Report.txt"',
            '',
            'third',
            '--b--',
            '',
        ].join('\r\n');
        mocks.fetchMessages = [{ uid: 101, source: Buffer.from(raw) }];

        await expect(emailChannelManager.checkNow('em_dup')).resolves.toBe(1);
        expect(mocks.createdItems).toHaveLength(1);

        const attachments = JSON.parse(String(mocks.createdItems[0].attachments)) as Array<{
            filename: string;
            path: string;
            size: number;
            mime: string;
        }>;
        const dir = path.join(mocks.userData, 'email-attachments', 'em_dup', '101');
        expect(attachments).toEqual([
            { filename: 'report.txt', path: path.join(dir, 'report.txt'), size: 5, mime: 'text/csv' },
            { filename: 'report-2.txt', path: path.join(dir, 'report-2.txt'), size: 6, mime: 'text/csv' },
            { filename: 'Report-3.txt', path: path.join(dir, 'Report-3.txt'), size: 5, mime: 'text/csv' },
        ]);
        expect(fs.readFileSync(attachments[0].path, 'utf8')).toBe('first');
        expect(fs.readFileSync(attachments[1].path, 'utf8')).toBe('second');
        expect(fs.readFileSync(attachments[2].path, 'utf8')).toBe('third');
    });
});
