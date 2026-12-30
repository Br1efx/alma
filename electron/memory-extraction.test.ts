import { describe, expect, it, vi } from 'vitest';
import type { LanguageModel } from 'ai';
import { applyMemoryOperations, parseMemoryResponse, resolveMemoryOperations } from './memory-extraction';
import type { EmbeddingProvider } from './memory-service';

const dummyModel = {} as LanguageModel;
const dummyProvider: EmbeddingProvider = { type: 'openai', apiKey: 'k', model: 'text-embedding-3-small' };

describe('parseMemoryResponse', () => {
    it('parses add, delete, and explicit replace forms (mirrors Go extract_test.go)', () => {
        expect(parseMemoryResponse('nothing here')).toEqual([]);
        expect(parseMemoryResponse('["NO_MEMORY"]')).toEqual([]);
        expect(parseMemoryResponse('```json\n["likes tea", {"content": "meeting at 3", "durability": "temporary"}]\n```')).toEqual([
            { content: 'likes tea', durability: 'permanent', operation: 'add' },
            { content: 'meeting at 3', durability: 'temporary', operation: 'add' },
        ]);
        expect(
            parseMemoryResponse(
                JSON.stringify([
                    { operation: 'replace', replaces: 'violet folders', content: 'I prefer green folders.', durability: 'permanent' },
                    { operation: 'add', replaces: 'old desk', content: 'new desk', durability: 'temporary' },
                    { replaces: 'old lamp', content: 'new lamp' },
                    { operation: '', replaces: 'old mug', content: 'new mug' },
                    { operation: 'skip', replaces: 'violet folders', content: 'green folders' },
                    { operation: 'replace', oldContent: 'old city', content: 'new city' },
                    { operation: 'replace', content: 'just add' },
                    { operation: 'replace', replaces: 'keep me', content: '   ' },
                    { operation: 'replace', replaces: 'keep me', content: 'NO_MEMORY' },
                    { operation: 'delete', content: 'old job' },
                ])
            )
        ).toEqual([
            { content: 'I prefer green folders.', durability: 'permanent', operation: 'replace', replaces: 'violet folders' },
            { content: 'new desk', durability: 'temporary', operation: 'replace', replaces: 'old desk' },
            { content: 'new lamp', durability: 'permanent', operation: 'replace', replaces: 'old lamp' },
            { content: 'new mug', durability: 'permanent', operation: 'replace', replaces: 'old mug' },
            { content: 'green folders', durability: 'permanent', operation: 'add' },
            { content: 'new city', durability: 'permanent', operation: 'replace', replaces: 'old city' },
            { content: 'just add', durability: 'permanent', operation: 'add' },
            { content: 'old job', durability: 'permanent', operation: 'delete' },
        ]);
    });

    it('falls back to a single add only when response is plain text', () => {
        expect(resolveMemoryOperations('User likes coffee.')).toEqual([{ content: 'User likes coffee.', durability: 'permanent', operation: 'add' }]);
        expect(resolveMemoryOperations('["NO_MEMORY"]')).toEqual([]);
    });
});

describe('applyMemoryOperations', () => {
    it('commits replace atomically via replaceMemoryWithLLMDedup and never pre-deletes', async () => {
        const memoryService = {
            generateEmbedding: vi.fn(async () => [1, 0, 0, 0]),
            searchMemories: vi.fn(async () => [
                {
                    id: 'm-violet',
                    content: 'I prefer violet folders.',
                    metadata: { source: 'auto' as const, durability: 'permanent' as const },
                    threadId: null,
                    messageId: null,
                    userId: null,
                    createdAt: '2026-05-01T00:00:00.000Z',
                    updatedAt: '2026-05-01T00:00:00.000Z',
                    score: 0.95,
                },
            ]),
            deleteMemory: vi.fn(() => true),
            addMemoryWithLLMDedup: vi.fn(),
            replaceMemoryWithLLMDedup: vi.fn(async () => ({
                memory: {
                    id: 'm-green',
                    content: 'I prefer green folders.',
                    metadata: { source: 'auto' as const, durability: 'permanent' as const },
                    threadId: null,
                    messageId: null,
                    userId: null,
                    createdAt: '2026-05-02T00:00:00.000Z',
                    updatedAt: '2026-05-02T00:00:00.000Z',
                },
                skipped: false,
                deletedIds: ['m-violet'],
            })),
        };
        const generateTextFn = vi.fn(async () => ({ text: '[1]' })) as unknown as typeof import('ai').generateText;

        const res = await applyMemoryOperations({
            operations: [{ operation: 'replace', replaces: 'violet folders', content: 'I prefer green folders.', durability: 'permanent' }],
            memoryService,
            aiModel: dummyModel,
            embeddingProvider: dummyProvider,
            generateTextFn,
        });

        expect(memoryService.deleteMemory).not.toHaveBeenCalled();
        expect(memoryService.replaceMemoryWithLLMDedup).toHaveBeenCalledWith(
            ['m-violet'],
            'I prefer green folders.',
            [1, 0, 0, 0],
            dummyModel,
            expect.any(Object)
        );
        expect(res.created).toEqual([{ id: 'm-green', content: 'I prefer green folders.' }]);
        expect(res.deleted).toEqual([{ id: 'm-violet', content: 'I prefer violet folders.' }]);
        expect(res.preservedIds.size).toBe(0);
        expect(res.errors).toEqual([]);
    });

    it('preserves old memory, marks preservedIds, and reports error when replace insert fails', async () => {
        const memoryService = {
            generateEmbedding: vi.fn(async () => [1, 0, 0, 0]),
            searchMemories: vi.fn(async () => [
                {
                    id: 'm-violet',
                    content: 'I prefer violet folders.',
                    metadata: { source: 'auto' as const, durability: 'temporary' as const },
                    threadId: null,
                    messageId: null,
                    userId: null,
                    createdAt: '2026-05-01T00:00:00.000Z',
                    updatedAt: '2026-05-01T00:00:00.000Z',
                    score: 0.95,
                },
            ]),
            deleteMemory: vi.fn(() => true),
            addMemoryWithLLMDedup: vi.fn(),
            replaceMemoryWithLLMDedup: vi.fn(async () => {
                throw new Error('blocked green insert');
            }),
        };
        const generateTextFn = vi.fn(async () => ({ text: '[1]' })) as unknown as typeof import('ai').generateText;

        const res = await applyMemoryOperations({
            operations: [{ operation: 'replace', replaces: 'violet folders', content: 'I prefer green folders.', durability: 'temporary' }],
            memoryService,
            aiModel: dummyModel,
            embeddingProvider: dummyProvider,
            generateTextFn,
        });

        expect(memoryService.deleteMemory).not.toHaveBeenCalled();
        expect(res.created).toEqual([]);
        expect(res.deleted).toEqual([]);
        expect([...res.preservedIds]).toEqual(['m-violet']);
        expect(res.errors).toHaveLength(1);
        expect(String(res.errors[0].error)).toContain('blocked green insert');
    });

    it('executes standalone delete and unrelated delete even when an unrelated add fails', async () => {
        const memoryService = {
            generateEmbedding: vi.fn(async () => [0, 1, 0, 0]),
            searchMemories: vi.fn(async () => [
                {
                    id: 'm-home',
                    content: 'User is from Nanjing.',
                    metadata: { source: 'auto' as const, durability: 'permanent' as const },
                    threadId: null,
                    messageId: null,
                    userId: null,
                    createdAt: '2026-05-01T00:00:00.000Z',
                    updatedAt: '2026-05-01T00:00:00.000Z',
                    score: 0.95,
                },
            ]),
            deleteMemory: vi.fn(() => true),
            addMemoryWithLLMDedup: vi.fn(async () => {
                throw new Error('blocked green insert');
            }),
            replaceMemoryWithLLMDedup: vi.fn(),
        };
        const generateTextFn = vi.fn(async () => ({ text: '[1]' })) as unknown as typeof import('ai').generateText;

        const res = await applyMemoryOperations({
            operations: [
                { operation: 'delete', content: "User's hometown", durability: 'permanent' },
                { operation: 'add', content: 'I prefer green folders.', durability: 'permanent' },
            ],
            memoryService,
            aiModel: dummyModel,
            embeddingProvider: dummyProvider,
            generateTextFn,
        });

        expect(memoryService.deleteMemory).toHaveBeenCalledWith('m-home');
        expect(res.deleted).toEqual([{ id: 'm-home', content: 'User is from Nanjing.' }]);
        expect(res.created).toEqual([]);
        expect(res.errors).toHaveLength(1);
        expect(String(res.errors[0].error)).toContain('blocked green insert');
    });
});
