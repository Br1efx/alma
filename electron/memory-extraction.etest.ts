import { afterEach, describe, expect, it, vi } from 'vitest';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import type { LanguageModel } from 'ai';

const mockGenerateText = vi.hoisted(() => vi.fn());
vi.mock('ai', async original => ({
    ...(await original<typeof import('ai')>()),
    generateText: mockGenerateText,
}));

import { DatabaseService } from './database-sqlite';
import { MemoryService, type EmbeddingProvider } from './memory-service';
import { applyMemoryOperations, parseMemoryResponse } from './memory-extraction';

const dummyModel = {} as LanguageModel;
const dummyProvider: EmbeddingProvider = { type: 'openai', apiKey: 'k', model: 'text-embedding-3-small' };

const folderVec = [1, 0, 0, 0];
const hometownVec = [0, 1, 0, 0];

let db: DatabaseService | undefined;
afterEach(() => {
    mockGenerateText.mockReset();
    db?.close();
    db = undefined;
});

async function open() {
    db = new DatabaseService();
    (db as unknown as { dbPath: string }).dbPath = join(mkdtempSync(join(tmpdir(), 'alma-memory-replace-')), 'test.db');
    await db.initialize();
    const service = new MemoryService();
    await service.initialize(db.getSqlite()!);
    vi.spyOn(service, 'generateEmbedding').mockImplementation(async (text: string) => {
        const lower = text.toLowerCase();
        if (lower.includes('hometown') || lower.includes('nanjing')) return hometownVec;
        return folderVec;
    });
    return { service, sqlite: db.getSqlite()! };
}

describe('memory extraction replacement atomicity (real SQLite)', () => {
    it('replaces the old preference with the new preference when insert succeeds', async () => {
        const { service, sqlite } = await open();
        const old = await service.addMemory('I prefer violet folders.', folderVec, { metadata: { durability: 'permanent' } });
        mockGenerateText.mockResolvedValueOnce({ text: '[1]' });

        const ops = parseMemoryResponse(
            JSON.stringify([{ operation: 'replace', replaces: 'violet folders', content: 'I prefer green folders.', durability: 'permanent' }])
        );
        const res = await applyMemoryOperations({
            operations: ops,
            memoryService: service,
            aiModel: dummyModel,
            embeddingProvider: dummyProvider,
        });

        expect(res.errors).toEqual([]);
        expect(res.created.map(m => m.content)).toEqual(['I prefer green folders.']);
        expect(res.deleted).toEqual([{ id: old.id, content: 'I prefer violet folders.' }]);
        expect(service.getAllMemories().map(m => m.content)).toEqual(['I prefer green folders.']);
        expect((sqlite.prepare('SELECT COUNT(*) as c FROM memory_embeddings').get() as { c: number }).c).toBe(1);
        expect(service.countArchive()).toBe(0);
    });

    it('preserves the old preference and reports failure when replacement INSERT is rejected by a trigger', async () => {
        const { service, sqlite } = await open();
        const old = await service.addMemory('I prefer violet folders.', folderVec, { metadata: { durability: 'permanent' } });
        sqlite.exec(`
            CREATE TRIGGER block_green BEFORE INSERT ON memories
            WHEN NEW.content LIKE '%green folders%'
            BEGIN
                SELECT RAISE(ABORT, 'blocked green insert');
            END
        `);
        mockGenerateText.mockResolvedValueOnce({ text: '[1]' });

        const ops = parseMemoryResponse(
            JSON.stringify([{ operation: 'replace', replaces: 'violet folders', content: 'I prefer green folders.', durability: 'permanent' }])
        );
        const res = await applyMemoryOperations({
            operations: ops,
            memoryService: service,
            aiModel: dummyModel,
            embeddingProvider: dummyProvider,
        });

        expect(res.created).toEqual([]);
        expect(res.deleted).toEqual([]);
        expect([...res.preservedIds]).toEqual([old.id]);
        expect(res.errors).toHaveLength(1);
        expect(String(res.errors[0].error)).toContain('blocked green insert');
        expect(service.getAllMemories().map(m => m.content)).toEqual(['I prefer violet folders.']);
        expect((sqlite.prepare('SELECT COUNT(*) as c FROM memory_embeddings').get() as { c: number }).c).toBe(1);
        expect(service.countArchive()).toBe(0);
    });

    it('deletes immediately on a standalone forget request', async () => {
        const { service, sqlite } = await open();
        const old = await service.addMemory('I prefer violet folders.', folderVec, { metadata: { durability: 'permanent' } });
        mockGenerateText.mockResolvedValueOnce({ text: '[1]' });

        const ops = parseMemoryResponse(JSON.stringify([{ operation: 'delete', content: 'violet folders' }]));
        const res = await applyMemoryOperations({
            operations: ops,
            memoryService: service,
            aiModel: dummyModel,
            embeddingProvider: dummyProvider,
        });

        expect(res.errors).toEqual([]);
        expect(res.deleted).toEqual([{ id: old.id, content: 'I prefer violet folders.' }]);
        expect(service.getAllMemories()).toEqual([]);
        expect((sqlite.prepare('SELECT COUNT(*) as c FROM memory_embeddings').get() as { c: number }).c).toBe(0);
        expect(service.countArchive()).toBe(0);
    });

    it('does not undo an unrelated delete when an unrelated add fails in the same turn', async () => {
        const { service, sqlite } = await open();
        const home = await service.addMemory('User is from Nanjing.', hometownVec, { metadata: { durability: 'permanent' } });
        sqlite.exec(`
            CREATE TRIGGER block_green BEFORE INSERT ON memories
            WHEN NEW.content LIKE '%green folders%'
            BEGIN
                SELECT RAISE(ABORT, 'blocked green insert');
            END
        `);
        mockGenerateText.mockResolvedValueOnce({ text: '[1]' });

        const ops = parseMemoryResponse(
            JSON.stringify([
                { operation: 'delete', content: "User's hometown" },
                { operation: 'add', content: 'I prefer green folders.', durability: 'permanent' },
            ])
        );
        const res = await applyMemoryOperations({
            operations: ops,
            memoryService: service,
            aiModel: dummyModel,
            embeddingProvider: dummyProvider,
        });

        expect(res.deleted).toEqual([{ id: home.id, content: 'User is from Nanjing.' }]);
        expect(res.created).toEqual([]);
        expect(res.errors).toHaveLength(1);
        expect(String(res.errors[0].error)).toContain('blocked green insert');
        expect(service.getAllMemories()).toEqual([]);
        expect(service.countArchive()).toBe(0);
    });

    it('removes the old memory when a surviving duplicate already holds the new preference', async () => {
        const { service } = await open();
        const old = await service.addMemory('I prefer violet folders.', folderVec, { metadata: { durability: 'permanent' } });
        // Cosine similarity 0.8 with folderVec: strictly ranked #2 behind old
        // for delete search, and still above 0.3 for dedup.
        await service.addMemory('I prefer green folders.', [0.8, 0.6, 0, 0], { metadata: { durability: 'permanent' } });
        // Delete judgment picks #1 (old violet); dedup sees ONLY surviving green and marks duplicate.
        mockGenerateText
            .mockResolvedValueOnce({ text: '[1]' })
            .mockResolvedValueOnce({ text: '{"isDuplicate":true,"duplicateOf":1,"reason":"already stored"}' });

        const ops = parseMemoryResponse(
            JSON.stringify([{ operation: 'replace', replaces: 'violet folders', content: 'I prefer green folders.', durability: 'permanent' }])
        );
        const res = await applyMemoryOperations({
            operations: ops,
            memoryService: service,
            aiModel: dummyModel,
            embeddingProvider: dummyProvider,
        });

        expect(res.errors).toEqual([]);
        expect(res.created).toEqual([]);
        expect(res.deleted).toEqual([{ id: old.id, content: 'I prefer violet folders.' }]);
        expect(service.getAllMemories().map(m => m.content)).toEqual(['I prefer green folders.']);
    });

    it.each([
        ['missing duplicateOf', '{"isDuplicate":true}'],
        ['out-of-range duplicateOf', '{"isDuplicate":true,"duplicateOf":2}'],
        ['non-positive duplicateOf', '{"isDuplicate":true,"duplicateOf":0}'],
    ])('aborts replacement and preserves old memory on ambiguous duplicate verdict (%s)', async (_label, dedupReply) => {
        const { service, sqlite } = await open();
        const old = await service.addMemory('I prefer violet folders.', folderVec, { metadata: { durability: 'permanent' } });
        // Unrelated surviving candidate with cosine similarity 0.8: ranked #2
        // behind old for delete search and still above 0.3 for dedup.
        await service.addMemory('I prefer dot-grid notebooks.', [0.8, 0.6, 0, 0], { metadata: { durability: 'permanent' } });
        mockGenerateText.mockResolvedValueOnce({ text: '[1]' }).mockResolvedValueOnce({ text: dedupReply });

        const ops = parseMemoryResponse(
            JSON.stringify([{ operation: 'replace', replaces: 'violet folders', content: 'I prefer green folders.', durability: 'permanent' }])
        );
        const res = await applyMemoryOperations({
            operations: ops,
            memoryService: service,
            aiModel: dummyModel,
            embeddingProvider: dummyProvider,
        });

        expect(res.errors).toEqual([]);
        expect(res.created).toEqual([]);
        expect(res.deleted).toEqual([]);
        expect([...res.preservedIds]).toEqual([old.id]);
        expect(
            service
                .getAllMemories()
                .map(m => m.content)
                .sort()
        ).toEqual(['I prefer dot-grid notebooks.', 'I prefer violet folders.']);
        expect((sqlite.prepare('SELECT COUNT(*) as c FROM memory_embeddings').get() as { c: number }).c).toBe(2);
        expect((sqlite.prepare('SELECT COUNT(*) as c FROM memory_embeddings WHERE memory_id = ?').get(old.id) as { c: number }).c).toBe(1);
        expect(service.countArchive()).toBe(0);
    });

    it('aborts replacement and preserves old memory if the duplicateOf target disappears before commit', async () => {
        const { service, sqlite } = await open();
        const old = await service.addMemory('I prefer violet folders.', folderVec, { metadata: { durability: 'permanent' } });
        const existingGreen = await service.addMemory('I prefer green folders.', [0.8, 0.6, 0, 0], {
            metadata: { durability: 'permanent' },
        });
        mockGenerateText.mockResolvedValueOnce({ text: '[1]' }).mockImplementationOnce(async () => {
            service.deleteMemory(existingGreen.id);
            return { text: '{"isDuplicate":true,"duplicateOf":1,"reason":"already stored"}' };
        });

        const ops = parseMemoryResponse(
            JSON.stringify([{ operation: 'replace', replaces: 'violet folders', content: 'I prefer green folders.', durability: 'permanent' }])
        );
        const res = await applyMemoryOperations({
            operations: ops,
            memoryService: service,
            aiModel: dummyModel,
            embeddingProvider: dummyProvider,
        });

        expect(res.errors).toEqual([]);
        expect(res.created).toEqual([]);
        expect(res.deleted).toEqual([]);
        expect([...res.preservedIds]).toEqual([old.id]);
        expect(service.getAllMemories().map(m => m.content)).toEqual(['I prefer violet folders.']);
        expect((sqlite.prepare('SELECT COUNT(*) as c FROM memory_embeddings WHERE memory_id = ?').get(old.id) as { c: number }).c).toBe(1);
        expect(service.countArchive()).toBe(0);
    });
});
