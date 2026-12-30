import { afterEach, describe, expect, it } from 'vitest';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { DatabaseService } from './database-sqlite';
import { MemoryService } from './memory-service';
import type { MemoryMetadata } from './database-schema';

let db: DatabaseService | undefined;
afterEach(() => {
    db?.close();
    db = undefined;
});

async function openMemoryService() {
    db = new DatabaseService();
    (db as unknown as { dbPath: string }).dbPath = join(mkdtempSync(join(tmpdir(), 'alma-memory-recall-')), 'test.db');
    await db.initialize();
    const service = new MemoryService();
    await service.initialize(db.getSqlite()!);
    return { service, sqlite: db.getSqlite()! };
}

const vecAt = (cos: number) => Array.from({ length: 384 }, (_, i) => (i === 0 ? cos : i === 1 ? Math.sqrt(Math.max(0, 1 - cos * cos)) : 0));

function readAccessState(sqlite: ReturnType<DatabaseService['getSqlite']>, id: string): { accessCount: number; lastAccessedAt?: string } {
    const row = sqlite!.prepare('SELECT metadata FROM memories WHERE id = ?').get(id) as { metadata: string };
    const meta = JSON.parse(row.metadata) as MemoryMetadata;
    return { accessCount: meta.accessCount ?? 0, lastAccessedAt: meta.lastAccessedAt };
}

describe('MemoryService recall access tracking and exact-text dedup (SQLite)', () => {
    it('only increments accessCount/lastAccessedAt for top 5 returned memories out of 6 and keeps the 6th temporary memory expirable', async () => {
        const { service, sqlite } = await openMemoryService();
        const m1 = await service.addMemory('Memory 1', vecAt(0.99), { metadata: { source: 'auto', durability: 'permanent' } });
        const m2 = await service.addMemory('Memory 2', vecAt(0.95), { metadata: { source: 'auto', durability: 'permanent' } });
        const m3 = await service.addMemory('Memory 3', vecAt(0.9), { metadata: { source: 'auto', durability: 'permanent' } });
        const m4 = await service.addMemory('Memory 4', vecAt(0.85), { metadata: { source: 'auto', durability: 'permanent' } });
        const m5 = await service.addMemory('Memory 5', vecAt(0.8), { metadata: { source: 'auto', durability: 'permanent' } });
        const m6 = await service.addMemory('Old temporary 6', vecAt(0.75), { metadata: { source: 'auto', durability: 'temporary' } });

        const oldCreated = new Date(Date.now() - 35 * 24 * 60 * 60 * 1000).toISOString();
        sqlite.prepare('UPDATE memories SET created_at = ?, updated_at = ? WHERE id = ?').run(oldCreated, oldCreated, m6.id);

        const recalled = await service.recallMemories(vecAt(1), { limit: 5, threshold: 0 });
        expect(recalled.map(m => m.id)).toEqual([m1.id, m2.id, m3.id, m4.id, m5.id]);

        for (const m of [m1, m2, m3, m4, m5]) {
            const state = readAccessState(sqlite, m.id);
            expect(state.accessCount).toBe(1);
            expect(state.lastAccessedAt).toBeTruthy();
        }
        const sixth = readAccessState(sqlite, m6.id);
        expect(sixth.accessCount).toBe(0);
        expect(sixth.lastAccessedAt).toBeUndefined();

        const expired = service.findExpiredTemporary(30);
        expect(expired.map(m => m.id)).toEqual([m6.id]);
    });

    it('leaves dropped exact duplicates and truncated candidates at accessCount=0 while incrementing surviving manual entry', async () => {
        const { service, sqlite } = await openMemoryService();
        const autoDup = await service.addMemory('User prefers dark mode', vecAt(0.99), { metadata: { source: 'auto', durability: 'permanent' } });
        const manualDup = await service.addMemory('  user prefers   dark mode ', vecAt(0.97), {
            metadata: { source: 'manual', durability: 'permanent' },
        });
        const m2 = await service.addMemory('Fact 2', vecAt(0.94), { metadata: { source: 'auto', durability: 'permanent' } });
        const m3 = await service.addMemory('Fact 3', vecAt(0.9), { metadata: { source: 'auto', durability: 'permanent' } });
        const m4 = await service.addMemory('Fact 4', vecAt(0.85), { metadata: { source: 'auto', durability: 'permanent' } });
        const m5 = await service.addMemory('Fact 5', vecAt(0.8), { metadata: { source: 'auto', durability: 'permanent' } });
        const m6 = await service.addMemory('Fact 6 truncated', vecAt(0.75), { metadata: { source: 'auto', durability: 'temporary' } });

        const recalled = await service.recallMemories(vecAt(1), { limit: 5, threshold: 0 });
        expect(recalled.map(m => m.id)).toEqual([manualDup.id, m2.id, m3.id, m4.id, m5.id]);

        for (const m of [manualDup, m2, m3, m4, m5]) {
            expect(readAccessState(sqlite, m.id).accessCount).toBe(1);
        }
        expect(readAccessState(sqlite, autoDup.id).accessCount).toBe(0);
        expect(readAccessState(sqlite, m6.id).accessCount).toBe(0);
    });

    it('preserves direct searchMemories access counting and honors trackAccess: false', async () => {
        const { service, sqlite } = await openMemoryService();
        const m1 = await service.addMemory('Direct 1', vecAt(0.99), { metadata: { source: 'auto' } });
        const m2 = await service.addMemory('Direct 2', vecAt(0.9), { metadata: { source: 'auto' } });
        const m3 = await service.addMemory('Direct 3', vecAt(0.8), { metadata: { source: 'auto' } });

        const peek = await service.searchMemories(vecAt(1), { limit: 2, threshold: 0, trackAccess: false });
        expect(peek.map(m => m.id)).toEqual([m1.id, m2.id]);
        for (const m of [m1, m2, m3]) {
            expect(readAccessState(sqlite, m.id).accessCount).toBe(0);
        }

        const direct = await service.searchMemories(vecAt(1), { limit: 2, threshold: 0 });
        expect(direct.map(m => m.id)).toEqual([m1.id, m2.id]);
        expect(readAccessState(sqlite, m1.id).accessCount).toBe(1);
        expect(readAccessState(sqlite, m2.id).accessCount).toBe(1);
        expect(readAccessState(sqlite, m3.id).accessCount).toBe(0);
    });

    const distinctPairs = [
        { name: 'role swap (~0.9641)', textA: 'A 负责排版，B 负责校对', textB: 'B 负责排版，A 负责校对', cos: 0.9641 },
        { name: 'extra constraint (~0.9095)', textA: '不要糖', textB: '不要糖和奶', cos: 0.9095 },
    ];
    const orders: Array<{ name: string; firstSrc: 'manual' | 'auto'; secondSrc: 'manual' | 'auto' }> = [
        { name: 'manual first then auto', firstSrc: 'manual', secondSrc: 'auto' },
        { name: 'auto first then manual', firstSrc: 'auto', secondSrc: 'manual' },
    ];

    for (const pair of distinctPairs) {
        for (const ord of orders) {
            it(`keeps both high-similarity distinct facts: ${pair.name} (${ord.name})`, async () => {
                const { service, sqlite } = await openMemoryService();
                const first = await service.addMemory(pair.textA, vecAt(1), { metadata: { source: ord.firstSrc, durability: 'permanent' } });
                const second = await service.addMemory(pair.textB, vecAt(pair.cos), {
                    metadata: { source: ord.secondSrc, durability: 'permanent' },
                });

                const recalled = await service.recallMemories(vecAt(1), { limit: 5, threshold: 0 });
                expect(recalled.map(m => m.id)).toEqual([first.id, second.id]);
                expect(readAccessState(sqlite, first.id).accessCount).toBe(1);
                expect(readAccessState(sqlite, second.id).accessCount).toBe(1);
            });
        }
    }

    for (const ord of orders) {
        it(`deduplicates exact normalized text and keeps manual (${ord.name})`, async () => {
            const { service, sqlite } = await openMemoryService();
            const first = await service.addMemory('不要糖和奶', vecAt(1), { metadata: { source: ord.firstSrc, durability: 'permanent' } });
            const second = await service.addMemory('  不要糖和奶 \n', vecAt(1), {
                metadata: { source: ord.secondSrc, durability: 'permanent' },
            });
            const manual = ord.firstSrc === 'manual' ? first : second;
            const auto = ord.firstSrc === 'manual' ? second : first;

            const recalled = await service.recallMemories(vecAt(1), { limit: 5, threshold: 0 });
            expect(recalled.map(m => m.id)).toEqual([manual.id]);
            expect(readAccessState(sqlite, manual.id).accessCount).toBe(1);
            expect(readAccessState(sqlite, auto.id).accessCount).toBe(0);
        });
    }
});
