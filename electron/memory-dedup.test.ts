import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { LanguageModel } from 'ai';
import type { Memory, MemoryWithScore } from './database-schema';

const generateTextMock = vi.fn();

vi.mock('ai', async () => {
    const actual = await vi.importActual<typeof import('ai')>('ai');
    return {
        ...actual,
        generateText: (...args: unknown[]) => generateTextMock(...args),
    };
});

import { dedupeRetrievedMemories, MEMORY_SUMMARIZATION_PROMPT, MemoryService } from './memory-service';

describe('dedupeRetrievedMemories', () => {
    it('collapses normalized exact duplicates and prefers manual over auto', () => {
        const items = [
            { id: 'auto-1', content: 'User switches options manually with no fixed default', score: 0.92, metadata: { source: 'auto' } },
            { id: 'manual-1', content: '  user switches options   manually with no fixed default ', score: 0.85, metadata: { source: 'manual' } },
            { id: 'other-1', content: 'User prefers Go over Python', score: 0.7, metadata: { source: 'auto' } },
        ];
        const got = dedupeRetrievedMemories(items, 2);
        expect(got.map(m => m.id)).toEqual(['manual-1', 'other-1']);
    });

    it('collapses semantically near-duplicate entries using embeddings and keeps manual', () => {
        const items = [
            { id: 'auto-1', content: '用户会自己切换选项，没有默认设置', score: 0.91, metadata: { source: 'auto' } },
            { id: 'manual-1', content: '我会自己切换选项，没有固定默认值', score: 0.86, metadata: { source: 'manual' } },
            { id: 'distinct-1', content: '用户使用 Windows 电脑', score: 0.65, metadata: { source: 'auto' } },
        ];
        const embeddings = new Map<string, Float32Array>([
            ['auto-1', new Float32Array([0.9, 0.4, 0])],
            ['manual-1', new Float32Array([0.89, 0.45, 0])],
            ['distinct-1', new Float32Array([0, 0, 1])],
        ]);
        const got = dedupeRetrievedMemories(items, 2, embeddings, 0.88);
        expect(got.map(m => m.id)).toEqual(['manual-1', 'distinct-1']);
    });

    it('keeps two distinct manual entries even when their embeddings are close', () => {
        const items = [
            { id: 'manual-1', content: 'Rule A for tool foo', score: 0.92, metadata: { source: 'manual' } },
            { id: 'manual-2', content: 'Rule B for tool foo', score: 0.89, metadata: { source: 'manual' } },
        ];
        const embeddings = new Map<string, Float32Array>([
            ['manual-1', new Float32Array([1, 0])],
            ['manual-2', new Float32Array([0.99, 0.1])],
        ]);
        const got = dedupeRetrievedMemories(items, 5, embeddings, 0.88);
        expect(got.map(m => m.id)).toEqual(['manual-1', 'manual-2']);
    });

    it('keeps higher-scored entry when both are auto', () => {
        const items = [
            { id: 'auto-hi', content: 'A', score: 0.95, metadata: { source: 'auto' } },
            { id: 'auto-lo', content: 'B', score: 0.8, metadata: { source: 'auto' } },
        ];
        const embeddings = new Map<string, Float32Array>([
            ['auto-hi', new Float32Array([1, 0])],
            ['auto-lo', new Float32Array([0.99, 0.1])],
        ]);
        const got = dedupeRetrievedMemories(items, 5, embeddings, 0.88);
        expect(got.map(m => m.id)).toEqual(['auto-hi']);
    });
});

describe('MEMORY_SUMMARIZATION_PROMPT', () => {
    it('warns not to re-add manually saved memories and to preserve exact identifiers', () => {
        expect(MEMORY_SUMMARIZATION_PROMPT).toContain('alma memory add');
        expect(MEMORY_SUMMARIZATION_PROMPT).toContain('Copy exact identifiers');
    });
});

describe('MemoryService.addMemoryWithLLMDedup', () => {
    const fakeModel = {} as LanguageModel;
    const originalContent = 'User switches theme manually and also prefers compact density';
    const rewrittenContent = 'User prefers compact UI density';

    const vectorForText = (text: string): number[] => {
        if (text === originalContent) return [1, 0, 0, 0];
        if (text === rewrittenContent) return [0, 1, 0, 0];
        return [0, 0, 1, 0];
    };

    const makeCandidate = (source: 'manual' | 'auto'): MemoryWithScore => ({
        id: `${source}-1`,
        content: 'User switches theme manually with no fixed default',
        score: 0.82,
        metadata: { source, durability: 'permanent', tags: [], importance: 0.8, accessCount: 0 },
        threadId: null,
        messageId: null,
        userId: null,
        createdAt: '2026-05-01T00:00:00.000Z',
        updatedAt: '2026-05-01T00:00:00.000Z',
    });

    const createHarness = (candidates: MemoryWithScore[]) => {
        const service = new MemoryService();
        (service as unknown as { db: unknown; sqlite: unknown }).db = {};
        (service as unknown as { sqlite: unknown }).sqlite = {};

        const inserted: Array<{ content: string; embedding: number[] }> = [];
        vi.spyOn(service, 'searchMemories').mockResolvedValue(candidates);
        vi.spyOn(service, 'addMemory').mockImplementation(async (content, embedding, options) => {
            inserted.push({ content, embedding: [...embedding] });
            return {
                id: `mem-${inserted.length}`,
                content,
                metadata: {
                    source: options?.metadata?.source ?? 'auto',
                    tags: options?.metadata?.tags ?? [],
                    importance: options?.metadata?.importance ?? 0.5,
                    accessCount: 0,
                    ...options?.metadata,
                },
                threadId: options?.threadId ?? null,
                messageId: options?.messageId ?? null,
                userId: options?.userId ?? null,
                createdAt: '2026-05-02T00:00:00.000Z',
                updatedAt: '2026-05-02T00:00:00.000Z',
            } as Memory;
        });

        const reembed = vi.fn(async (text: string) => vectorForText(text));
        return { service, inserted, reembed };
    };

    beforeEach(() => {
        generateTextMock.mockReset();
    });

    it('inserts with original vector and does not re-embed on explicit isDuplicate: false without rewrite', async () => {
        const { service, inserted, reembed } = createHarness([makeCandidate('manual')]);
        generateTextMock.mockResolvedValueOnce({ text: '{"isDuplicate": false}' });

        const res = await service.addMemoryWithLLMDedup(originalContent, vectorForText(originalContent), fakeModel, {
            reembed,
            metadata: { source: 'auto' },
        });

        expect(res.skipped).toBe(false);
        expect(res.memory?.content).toBe(originalContent);
        expect(reembed).not.toHaveBeenCalled();
        expect(inserted).toEqual([{ content: originalContent, embedding: vectorForText(originalContent) }]);
    });

    it('does not re-embed when LLM echoes identical content modulo whitespace', async () => {
        const { service, inserted, reembed } = createHarness([makeCandidate('manual')]);
        generateTextMock.mockResolvedValueOnce({ text: JSON.stringify({ isDuplicate: false, content: `  ${originalContent}  ` }) });

        const res = await service.addMemoryWithLLMDedup(originalContent, vectorForText(originalContent), fakeModel, {
            reembed,
            metadata: { source: 'auto' },
        });

        expect(res.skipped).toBe(false);
        expect(reembed).not.toHaveBeenCalled();
        expect(inserted).toEqual([{ content: originalContent, embedding: vectorForText(originalContent) }]);
    });

    it('defers auto write on LLM timeout or malformed/incomplete JSON when a [manual] candidate is present', async () => {
        const failureCases: Array<{ name: string; setup: () => void }> = [
            { name: 'timeout error', setup: () => generateTextMock.mockRejectedValueOnce(new Error('Request timed out')) },
            { name: 'plain non-JSON text', setup: () => generateTextMock.mockResolvedValueOnce({ text: 'Unable to decide right now.' }) },
            { name: 'unclosed JSON', setup: () => generateTextMock.mockResolvedValueOnce({ text: '{"isDuplicate": false' }) },
            { name: 'malformed JSON in braces', setup: () => generateTextMock.mockResolvedValueOnce({ text: '{isDuplicate: false}' }) },
            { name: 'empty JSON object', setup: () => generateTextMock.mockResolvedValueOnce({ text: '{}' }) },
            { name: 'missing isDuplicate with content', setup: () => generateTextMock.mockResolvedValueOnce({ text: '{"content": "hijacked rewrite"}' }) },
            {
                name: 'non-boolean isDuplicate with content',
                setup: () => generateTextMock.mockResolvedValueOnce({ text: '{"isDuplicate": "false", "content": "hijacked rewrite"}' }),
            },
        ];

        for (const tc of failureCases) {
            const { service, inserted, reembed } = createHarness([makeCandidate('manual')]);
            tc.setup();

            const res = await service.addMemoryWithLLMDedup(originalContent, vectorForText(originalContent), fakeModel, {
                reembed,
                metadata: { source: 'auto' },
            });

            expect(res.skipped, tc.name).toBe(true);
            expect(res.memory, tc.name).toBeNull();
            expect(inserted, tc.name).toHaveLength(0);
            expect(reembed, tc.name).not.toHaveBeenCalled();
        }
    });

    it('falls back to inserting original content (never unvalidated rewrite) when no [manual] candidate is present', async () => {
        const failureCases: Array<{ name: string; setup: () => void }> = [
            { name: 'timeout error', setup: () => generateTextMock.mockRejectedValueOnce(new Error('Request timed out')) },
            { name: 'plain non-JSON text', setup: () => generateTextMock.mockResolvedValueOnce({ text: 'Unable to decide right now.' }) },
            { name: 'unclosed JSON', setup: () => generateTextMock.mockResolvedValueOnce({ text: '{"isDuplicate": false' }) },
            { name: 'malformed JSON in braces', setup: () => generateTextMock.mockResolvedValueOnce({ text: '{isDuplicate: false}' }) },
            { name: 'empty JSON object', setup: () => generateTextMock.mockResolvedValueOnce({ text: '{}' }) },
            { name: 'missing isDuplicate with content', setup: () => generateTextMock.mockResolvedValueOnce({ text: '{"content": "hijacked rewrite"}' }) },
            {
                name: 'non-boolean isDuplicate with content',
                setup: () => generateTextMock.mockResolvedValueOnce({ text: '{"isDuplicate": "false", "content": "hijacked rewrite"}' }),
            },
        ];

        for (const tc of failureCases) {
            const { service, inserted, reembed } = createHarness([makeCandidate('auto')]);
            tc.setup();

            const res = await service.addMemoryWithLLMDedup(originalContent, vectorForText(originalContent), fakeModel, {
                reembed,
                metadata: { source: 'auto' },
            });

            expect(res.skipped, tc.name).toBe(false);
            expect(res.memory?.content, tc.name).toBe(originalContent);
            expect(reembed, tc.name).not.toHaveBeenCalled();
            expect(inserted, tc.name).toEqual([{ content: originalContent, embedding: vectorForText(originalContent) }]);
        }
    });

    it('re-embeds rewritten content so persisted text and vector match', async () => {
        const { service, inserted, reembed } = createHarness([makeCandidate('manual')]);
        generateTextMock.mockResolvedValueOnce({ text: JSON.stringify({ isDuplicate: false, content: rewrittenContent }) });

        const res = await service.addMemoryWithLLMDedup(originalContent, vectorForText(originalContent), fakeModel, {
            reembed,
            metadata: { source: 'auto' },
        });

        expect(res.skipped).toBe(false);
        expect(res.memory?.content).toBe(rewrittenContent);
        expect(reembed).toHaveBeenCalledTimes(1);
        expect(reembed).toHaveBeenCalledWith(rewrittenContent);
        expect(inserted).toEqual([{ content: rewrittenContent, embedding: vectorForText(rewrittenContent) }]);
    });

    it('uses embeddingProvider via generateEmbedding when re-embedding rewritten content', async () => {
        const { service, inserted } = createHarness([makeCandidate('auto')]);
        const genSpy = vi.spyOn(service, 'generateEmbedding').mockImplementation(async text => vectorForText(text));
        generateTextMock.mockResolvedValueOnce({ text: JSON.stringify({ isDuplicate: false, content: rewrittenContent }) });

        const provider = { type: 'openai' as const, apiKey: 'test-key', model: 'text-embedding-3-small' };
        const res = await service.addMemoryWithLLMDedup(originalContent, vectorForText(originalContent), fakeModel, {
            embeddingProvider: provider,
            metadata: { source: 'auto' },
        });

        expect(res.skipped).toBe(false);
        expect(genSpy).toHaveBeenCalledTimes(1);
        expect(genSpy).toHaveBeenCalledWith(rewrittenContent, provider);
        expect(inserted).toEqual([{ content: rewrittenContent, embedding: vectorForText(rewrittenContent) }]);
    });

    it('aborts write and never persists stale vector when re-embedding fails, returns empty, or no embedder is available', async () => {
        const cases: Array<{ name: string; reembed?: (text: string) => Promise<number[]> }> = [
            {
                name: 're-embed throws',
                reembed: vi.fn(async () => {
                    throw new Error('embedding endpoint unavailable');
                }),
            },
            {
                name: 're-embed returns empty vector',
                reembed: vi.fn(async () => []),
            },
            {
                name: 're-embed returns non-finite vector',
                reembed: vi.fn(async () => [Number.NaN, 0.5]),
            },
            {
                name: 'no embedder configured',
                reembed: undefined,
            },
        ];

        for (const tc of cases) {
            const { service, inserted } = createHarness([makeCandidate('auto')]);
            generateTextMock.mockResolvedValueOnce({ text: JSON.stringify({ isDuplicate: false, content: rewrittenContent }) });

            const res = await service.addMemoryWithLLMDedup(originalContent, vectorForText(originalContent), fakeModel, {
                reembed: tc.reembed,
                metadata: { source: 'auto' },
            });

            expect(res.skipped, tc.name).toBe(true);
            expect(res.memory, tc.name).toBeNull();
            expect(inserted, tc.name).toHaveLength(0);
        }
    });
});
