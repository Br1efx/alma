import { describe, expect, it, vi } from 'vitest';

vi.mock('../headless/electron-shim', () => ({ app: { getPath: () => '/tmp/alma-test', getLocale: () => 'en-US' } }));
vi.mock('nodemailer', () => ({ default: {} }));
vi.mock('imapflow', () => ({ ImapFlow: class {} }));
vi.mock('../database-sqlite', () => ({ databaseService: {} }));

import { resolveFirstSyncLastUid, type FirstSyncClient } from './email-manager';

function asyncItems<T>(items: T[]): AsyncIterable<T> {
    return {
        async *[Symbol.asyncIterator]() {
            for (const item of items) yield item;
        },
    };
}

function asyncError(err: unknown): AsyncIterable<never> {
    return {
        [Symbol.asyncIterator]() {
            return {
                next: () => Promise.reject(err),
            };
        },
    };
}

function imapProtoErr(status: 'NO' | 'BAD', message = 'Command failed'): Error & { responseStatus: string } {
    return Object.assign(new Error(message), { responseStatus: status });
}

describe('resolveFirstSyncLastUid', () => {
    it('advances past existing UIDs when QQ Mail reports a too-small UIDNEXT', async () => {
        const status = vi.fn(async () => ({ uidNext: 150 }));
        const fetch = vi.fn((range: string, _query: { uid: true }, options?: { uid?: boolean }) => {
            if (range === '*' && !options?.uid) return asyncItems([{ uid: 5000 }]);
            if (range === '5001:*' && options?.uid) return asyncItems([{ uid: 5000 }]);
            throw new Error(`unexpected fetch ${range}`);
        });
        const client: FirstSyncClient = {
            mailbox: { exists: 3, uidNext: 150 },
            status,
            fetch,
        };

        await expect(resolveFirstSyncLastUid(client)).resolves.toBe(5000);
        expect(status).not.toHaveBeenCalled();
        expect(fetch).toHaveBeenCalledTimes(2);
    });

    it('falls back to STATUS when SELECT omits UIDNEXT and still takes max existing UID', async () => {
        const status = vi.fn(async () => ({ uidNext: 1 }));
        const fetch = vi.fn((range: string, _query: { uid: true }, options?: { uid?: boolean }) => {
            if (range === '*' && !options?.uid) return asyncItems([{ uid: 9200 }]);
            if (range === '9201:*' && options?.uid) return asyncItems([]);
            throw new Error(`unexpected fetch ${range}`);
        });
        const client: FirstSyncClient = {
            mailbox: { exists: 2, uidNext: 0 },
            status,
            fetch,
        };

        await expect(resolveFirstSyncLastUid(client)).resolves.toBe(9200);
        expect(status).toHaveBeenCalledWith('INBOX', { uidNext: true });
    });

    it('catches higher UIDs via the UID probe when UIDs are out of sequence order', async () => {
        const fetch = vi.fn((range: string, _query: { uid: true }, options?: { uid?: boolean }) => {
            if (range === '*' && !options?.uid) return asyncItems([{ uid: 200 }]);
            if (range === '201:*' && options?.uid) return asyncItems([{ uid: 9999 }]);
            throw new Error(`unexpected fetch ${range}`);
        });
        const client: FirstSyncClient = {
            mailbox: { exists: 3, uidNext: 150 },
            status: vi.fn(async () => ({ uidNext: 150 })),
            fetch,
        };

        await expect(resolveFirstSyncLastUid(client)).resolves.toBe(9999);
    });

    it('falls back to the UID probe when sequence FETCH * returns NO', async () => {
        const fetch = vi.fn((range: string, _query: { uid: true }, options?: { uid?: boolean }) => {
            if (range === '*' && !options?.uid) return asyncError(imapProtoErr('NO'));
            if (range === '150:*' && options?.uid) return asyncItems([{ uid: 7777 }]);
            throw new Error(`unexpected fetch ${range}`);
        });
        const client: FirstSyncClient = {
            mailbox: { exists: 2, uidNext: 150 },
            status: vi.fn(async () => ({ uidNext: 150 })),
            fetch,
        };

        await expect(resolveFirstSyncLastUid(client)).resolves.toBe(7777);
    });

    it('ignores NO on the UID probe when sequence FETCH * already succeeded', async () => {
        const fetch = vi.fn((range: string, _query: { uid: true }, options?: { uid?: boolean }) => {
            if (range === '*' && !options?.uid) return asyncItems([{ uid: 6543 }]);
            if (range === '6544:*' && options?.uid) return asyncError(imapProtoErr('NO'));
            throw new Error(`unexpected fetch ${range}`);
        });
        const client: FirstSyncClient = {
            mailbox: { exists: 2, uidNext: 150 },
            status: vi.fn(async () => ({ uidNext: 150 })),
            fetch,
        };

        await expect(resolveFirstSyncLastUid(client)).resolves.toBe(6543);
    });

    it('keeps UIDNEXT - 1 when newer tail messages were deleted', async () => {
        const fetch = vi.fn((range: string, _query: { uid: true }, options?: { uid?: boolean }) => {
            if (range === '*' && !options?.uid) return asyncItems([{ uid: 2 }]);
            if (range === '12:*' && options?.uid) return asyncItems([{ uid: 2 }]);
            throw new Error(`unexpected fetch ${range}`);
        });
        const client: FirstSyncClient = {
            mailbox: { exists: 2, uidNext: 12 },
            status: vi.fn(async () => ({ uidNext: 12 })),
            fetch,
        };

        await expect(resolveFirstSyncLastUid(client)).resolves.toBe(11);
    });

    it('skips FETCH on an empty mailbox and falls back to STATUS UIDNEXT', async () => {
        const status = vi.fn(async () => ({ uidNext: 50 }));
        const fetch = vi.fn();
        const client: FirstSyncClient = {
            mailbox: { exists: 0, uidNext: 0 },
            status,
            fetch,
        };

        await expect(resolveFirstSyncLastUid(client)).resolves.toBe(49);
        expect(fetch).not.toHaveBeenCalled();
    });

    it('propagates transport errors instead of persisting a stale small UIDNEXT', async () => {
        const client: FirstSyncClient = {
            mailbox: { exists: 2, uidNext: 150 },
            status: vi.fn(async () => ({ uidNext: 150 })),
            fetch: vi.fn(() => asyncError(new Error('ECONNRESET'))),
        };

        await expect(resolveFirstSyncLastUid(client)).rejects.toThrow('ECONNRESET');
    });
});
