import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { EmailTriageBatcher, type FlushedEmailBatch } from './emailBatcher';

describe('EmailTriageBatcher', () => {
    beforeEach(() => {
        vi.useFakeTimers();
    });
    afterEach(() => {
        vi.useRealTimers();
    });

    it('flushes immediately on explicit batch boundary without waiting for the timer', () => {
        const flushed: FlushedEmailBatch[] = [];
        const batcher = new EmailTriageBatcher(b => flushed.push(b), 1500);

        batcher.add({ id: 'm1', accountId: 'acc1', accountName: 'Work' });
        batcher.add({ id: 'm2', accountId: 'acc1', accountName: 'Work' });
        batcher.add({ id: 'm2', accountId: 'acc1', accountName: 'Work' }); // deduped
        expect(flushed).toHaveLength(0);

        batcher.flush('acc1', 'Work');
        expect(flushed).toEqual([{ accountId: 'acc1', accountName: 'Work', itemIds: ['m1', 'm2'] }]);

        // Fallback timer was cancelled; advancing time does not flush again.
        vi.advanceTimersByTime(5000);
        expect(flushed).toHaveLength(1);
    });

    it('falls back to flushing after windowMs when inbox_mail_batch never arrives', () => {
        const flushed: FlushedEmailBatch[] = [];
        const batcher = new EmailTriageBatcher(b => flushed.push(b), 1500);

        batcher.add({ id: 'm1', accountId: 'acc1', accountName: 'Work' });
        vi.advanceTimersByTime(1000);
        batcher.add({ id: 'm2', accountId: 'acc1', accountName: 'Work' });
        vi.advanceTimersByTime(1000);
        expect(flushed).toHaveLength(0);

        vi.advanceTimersByTime(500);
        expect(flushed).toEqual([{ accountId: 'acc1', accountName: 'Work', itemIds: ['m1', 'm2'] }]);
    });

    it('keeps concurrent accounts isolated and caps oversized bursts at maxBatchSize', () => {
        const flushed: FlushedEmailBatch[] = [];
        const batcher = new EmailTriageBatcher(b => flushed.push(b), 1500, 3);

        batcher.add({ id: 'a1', accountId: 'acc1', accountName: 'Work' });
        batcher.add({ id: 'b1', accountId: 'acc2', accountName: 'Personal' });
        batcher.add({ id: 'a2', accountId: 'acc1', accountName: 'Work' });
        batcher.add({ id: 'a3', accountId: 'acc1', accountName: 'Work' });

        // acc1 hit maxBatchSize=3 and flushed immediately; acc2 is still buffered.
        expect(flushed).toEqual([{ accountId: 'acc1', accountName: 'Work', itemIds: ['a1', 'a2', 'a3'] }]);

        batcher.flush('acc2');
        expect(flushed).toEqual([
            { accountId: 'acc1', accountName: 'Work', itemIds: ['a1', 'a2', 'a3'] },
            { accountId: 'acc2', accountName: 'Personal', itemIds: ['b1'] },
        ]);
    });
});
