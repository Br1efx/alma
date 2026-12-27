import { describe, expect, it } from 'vitest';
import { dedupeRetrievedMemories, MEMORY_SUMMARIZATION_PROMPT } from './memory-service';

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
