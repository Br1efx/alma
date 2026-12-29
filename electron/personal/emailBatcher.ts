/**
 * Coalesces per-account `inbox_item_new` events into one batch per email sync
 * pass before handing them to the personal agent.
 *
 * Both the Node and Go IMAP runners emit one `inbox_item_new` per stored email
 * followed by one `inbox_mail_batch` at the end of the sync pass. Buffering by
 * account and flushing immediately on `inbox_mail_batch` adds zero latency for
 * single emails while turning multi-email bursts into one triage pass; a short
 * fallback timer ensures items still flush if a fetch aborts before the batch
 * frame arrives.
 */

export interface QueuedEmailItem {
    id: string;
    accountId: string;
    accountName?: string;
}

export interface FlushedEmailBatch {
    accountId: string;
    accountName?: string;
    itemIds: string[];
}

interface PendingAccountBatch {
    accountName?: string;
    ids: string[];
    seen: Set<string>;
    timer: ReturnType<typeof setTimeout> | null;
}

export class EmailTriageBatcher {
    private pending = new Map<string, PendingAccountBatch>();

    constructor(
        private readonly onFlush: (batch: FlushedEmailBatch) => void,
        private readonly windowMs = 1500,
        private readonly maxBatchSize = 50
    ) {}

    add(item: QueuedEmailItem): void {
        const key = item.accountId || '__default__';
        let entry = this.pending.get(key);
        if (!entry) {
            entry = { accountName: item.accountName, ids: [], seen: new Set(), timer: null };
            this.pending.set(key, entry);
        }
        if (item.accountName && !entry.accountName) entry.accountName = item.accountName;
        if (!entry.seen.has(item.id)) {
            entry.seen.add(item.id);
            entry.ids.push(item.id);
        }
        if (entry.ids.length >= this.maxBatchSize) {
            this.flush(key, entry.accountName);
            return;
        }
        if (entry.timer) clearTimeout(entry.timer);
        entry.timer = setTimeout(() => this.flush(key), this.windowMs);
        entry.timer.unref?.();
    }

    flush(accountId: string, accountName?: string): void {
        const key = accountId || '__default__';
        const entry = this.pending.get(key);
        if (!entry) return;
        this.pending.delete(key);
        if (entry.timer) clearTimeout(entry.timer);
        if (!entry.ids.length) return;
        this.onFlush({
            accountId: key,
            accountName: accountName || entry.accountName,
            itemIds: entry.ids,
        });
    }

    clear(): void {
        for (const entry of this.pending.values()) {
            if (entry.timer) clearTimeout(entry.timer);
        }
        this.pending.clear();
    }
}
