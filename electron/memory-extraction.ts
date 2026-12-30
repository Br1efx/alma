import { generateText, type LanguageModel } from 'ai';
import { parse as bestEffortJsonParse } from 'best-effort-json-parser';
import type { MemoryDurability, MemoryMetadata } from './database-schema';
import type { EmbeddingProvider, MemoryService, ParsedMemory } from './memory-service';

export interface MemoryOperationTarget {
    id: string;
    content: string;
}

export interface ApplyMemoryOperationsOptions {
    operations: ParsedMemory[];
    memoryService: Pick<MemoryService, 'generateEmbedding' | 'searchMemories' | 'deleteMemory' | 'addMemoryWithLLMDedup' | 'replaceMemoryWithLLMDedup'>;
    aiModel: LanguageModel;
    embeddingProvider: EmbeddingProvider;
    threadId?: string;
    messageId?: string;
    userId?: string;
    userIds?: string[];
    ownOnly?: boolean;
    originAnchors?: MemoryMetadata['originAnchors'];
    toolModelLabel?: string;
    isAutoDetected?: boolean;
    generateTextFn?: typeof generateText;
    routePerson?: (name: string, fact: string) => Promise<void>;
}

export interface ApplyMemoryOperationsResult {
    created: MemoryOperationTarget[];
    deleted: MemoryOperationTarget[];
    preservedIds: Set<string>;
    errors: Array<{ operation: ParsedMemory['operation']; content: string; error: unknown }>;
}

function replacementTarget(m: Record<string, unknown>, allowAliases: boolean): string {
    const keys = allowAliases ? ['replaces', 'oldContent', 'target'] : ['replaces'];
    for (const k of keys) {
        const v = m[k];
        if (typeof v === 'string') {
            const trimmed = v.trim();
            if (trimmed.length > 0) return trimmed;
        }
    }
    return '';
}

// Best effort JSON array parsing - supports add, delete, and replace operations.
// Mirrors parseMemoryResponse in server-go/internal/memories/extract.go.
export function parseMemoryResponse(text: string): ParsedMemory[] {
    const arrayMatch = text.match(/\[[\s\S]*\]/);
    if (!arrayMatch) return [];

    try {
        const parsed = bestEffortJsonParse(arrayMatch[0]);
        if (!Array.isArray(parsed)) return [];

        const out: ParsedMemory[] = [];
        for (const m of parsed) {
            if (typeof m === 'string') {
                if (m !== 'NO_MEMORY') {
                    out.push({ content: m, durability: 'permanent', operation: 'add' });
                }
                continue;
            }
            if (typeof m !== 'object' || m === null) continue;
            const obj = m as Record<string, unknown>;
            if (typeof obj.content !== 'string' || obj.content === 'NO_MEMORY') continue;

            const content = obj.content;
            const durability: MemoryDurability = obj.durability === 'temporary' ? 'temporary' : 'permanent';

            if (obj.operation === 'delete') {
                out.push({ content, durability: 'permanent', operation: 'delete' });
                continue;
            }

            if (obj.operation === 'replace') {
                if (content.trim().length === 0) continue;
                const replaces = replacementTarget(obj, true);
                if (replaces) {
                    out.push({ content, durability, operation: 'replace', replaces });
                } else {
                    out.push({ content, durability, operation: 'add' });
                }
                continue;
            }

            if (obj.operation === undefined || obj.operation === null || obj.operation === '' || obj.operation === 'add') {
                const replaces = replacementTarget(obj, false);
                if (replaces) {
                    if (content.trim().length === 0) continue;
                    out.push({ content, durability, operation: 'replace', replaces });
                    continue;
                }
            }

            out.push({ content, durability, operation: 'add' });
        }
        return out;
    } catch {
        return [];
    }
}

export function resolveMemoryOperations(responseText: string): ParsedMemory[] {
    const parsed = parseMemoryResponse(responseText);
    console.log(`[Memory] Parsed operations: ${parsed.length}, operations: ${JSON.stringify(parsed)}`);
    if (parsed.length > 0) {
        return parsed;
    }
    if (!responseText.includes('NO_MEMORY') && !responseText.includes('[')) {
        // Fallback: use as single memory only if it doesn't look like a failed JSON array
        return [{ content: responseText, durability: 'permanent', operation: 'add' }];
    }
    return [];
}

async function selectDeleteTargets(
    query: string,
    opts: Pick<ApplyMemoryOperationsOptions, 'memoryService' | 'aiModel' | 'embeddingProvider' | 'userIds' | 'ownOnly' | 'generateTextFn'>
): Promise<MemoryOperationTarget[]> {
    const runGenerateText = opts.generateTextFn ?? generateText;
    // Stage 1: Vector search to get candidate memories
    const queryEmbedding = await opts.memoryService.generateEmbedding(query.trim(), opts.embeddingProvider);
    const candidates = await opts.memoryService.searchMemories(queryEmbedding, {
        limit: 10,
        threshold: 0, // Get top candidates regardless of score
        userIds: opts.userIds,
        ownOnly: opts.ownOnly,
    });

    if (candidates.length === 0) {
        console.log('[Memory] No candidate memories found');
        return [];
    }

    console.log(`[Memory] Found ${candidates.length} candidate memories`);
    candidates.forEach((m, i) => {
        console.log(`[Memory]   ${i + 1}. score=${m.score.toFixed(3)}: "${m.content.substring(0, 60)}..."`);
    });

    // Stage 2: Use LLM to determine which memories should be deleted
    const candidateList = candidates
        .map((m, i) => {
            const meta = m.metadata as MemoryMetadata;
            const durability = meta.durability === 'temporary' ? '[temporary]' : '[permanent]';
            return `${i + 1}. ${durability} ${m.content}`;
        })
        .join('\n');
    const deleteJudgmentPrompt = `The user wants to delete memories about: "${query}"

Here are the candidate memories from the database:
${candidateList}

Which memories should be deleted? Respond with ONLY a JSON array of the numbers (1-indexed) of memories that should be deleted.
If none should be deleted, respond with [].
Example response: [1, 3, 5] or []

Be precise - only select memories that truly match what the user wants to delete.`;

    const judgmentResult = await runGenerateText({
        model: opts.aiModel,
        messages: [{ role: 'user', content: deleteJudgmentPrompt }],
    });

    console.log(`[Memory] LLM judgment response: ${judgmentResult.text}`);

    const indexMatch = judgmentResult.text.match(/\[[\d,\s]*\]/);
    if (!indexMatch) {
        console.log('[Memory] Could not parse LLM judgment response');
        return [];
    }

    let indicesToDelete: number[] = [];
    try {
        indicesToDelete = JSON.parse(indexMatch[0]);
    } catch {
        console.log('[Memory] Failed to parse indices from LLM response');
        return [];
    }

    console.log(`[Memory] LLM selected indices to delete: ${indicesToDelete.join(', ')}`);

    const seen = new Set<string>();
    const targets: MemoryOperationTarget[] = [];
    for (const idx of indicesToDelete) {
        const candidate = candidates[idx - 1];
        if (!candidate || seen.has(candidate.id)) continue;
        seen.add(candidate.id);
        targets.push({ id: candidate.id, content: candidate.content });
    }
    return targets;
}

async function defaultRoutePerson(safeName: string, safeFact: string): Promise<void> {
    const { execFile } = await import('child_process');
    const { promisify } = await import('util');
    await promisify(execFile)('alma', ['people', 'append', safeName, safeFact.replace(/\n/g, ' ')], {
        timeout: 5000,
        env: { ...process.env, PATH: `${process.env.HOME}/.local/bin:/usr/local/bin:/opt/homebrew/bin:${process.env.PATH}` },
        windowsHide: true,
    });
}

export async function applyMemoryOperations(opts: ApplyMemoryOperationsOptions): Promise<ApplyMemoryOperationsResult> {
    const created: MemoryOperationTarget[] = [];
    const deleted: MemoryOperationTarget[] = [];
    const preservedIds = new Set<string>();
    const errors: ApplyMemoryOperationsResult['errors'] = [];
    const routePerson = opts.routePerson ?? defaultRoutePerson;

    // 1. Process independent DELETE operations first (explicit standalone forget)
    for (const op of opts.operations.filter(m => m.operation === 'delete')) {
        if (op.content.trim().length === 0) continue;

        try {
            console.log(`[Memory] Processing DELETE: "${op.content}"`);
            const targets = await selectDeleteTargets(op.content, opts);
            for (const target of targets) {
                const success = opts.memoryService.deleteMemory(target.id);
                if (success) {
                    deleted.push(target);
                    console.log(`[Memory] Deleted memory: "${target.content.substring(0, 50)}..."`);
                }
            }
        } catch (error) {
            console.error('[Memory] Error processing delete operation:', error);
            errors.push({ operation: op.operation, content: op.content, error });
        }
    }

    // 2. Route PERSON: entries to people profiles instead of memory store
    const isPersonAdd = (m: ParsedMemory) => m.operation === 'add' && m.content.trim().startsWith('PERSON:');
    const personOps = opts.operations.filter(isPersonAdd);
    for (const op of personOps) {
        try {
            const match = op.content.trim().match(/^PERSON:([^:]+):\s*(.+)$/s);
            if (!match) continue;
            const [, personName, fact] = match;
            const safeName = personName.trim();
            const safeFact = fact.trim();
            if (!safeName || !safeFact) continue;

            await routePerson(safeName, safeFact);
            console.log(`[Memory] Routed to people profile: ${safeName} → "${safeFact.substring(0, 60)}..."`);
        } catch (err) {
            console.error('[Memory] Failed to route PERSON entry:', err);
        }
    }

    // 3. Process explicitly linked REPLACE operations atomically: resolve old
    //    targets without deleting yet, prepare the new value, and commit
    //    INSERT + DELETE in one SQLite transaction.
    for (const op of opts.operations.filter(m => m.operation === 'replace')) {
        const trimmedContent = op.content.trim();
        const trimmedReplaces = (op.replaces ?? '').trim();
        if (trimmedContent.length === 0 || trimmedContent.startsWith('PERSON:')) continue;

        let targets: MemoryOperationTarget[] = [];
        try {
            console.log(`[Memory] Processing REPLACE: "${trimmedReplaces}" → "${trimmedContent.substring(0, 50)}..."`);
            if (trimmedReplaces.length > 0) {
                targets = await selectDeleteTargets(trimmedReplaces, opts);
            }
            const targetById = new Map(targets.map(t => [t.id, t]));
            const embedding = await opts.memoryService.generateEmbedding(trimmedContent, opts.embeddingProvider);
            if (opts.toolModelLabel) {
                console.log(`[ToolModel] Starting deduplication check with model: ${opts.toolModelLabel} (auto-detected: ${opts.isAutoDetected})`);
            }
            const result = await opts.memoryService.replaceMemoryWithLLMDedup(
                targets.map(t => t.id),
                trimmedContent,
                embedding,
                opts.aiModel,
                {
                    threadId: opts.threadId,
                    messageId: opts.messageId,
                    userId: opts.userId,
                    userIds: opts.userIds,
                    metadata: {
                        source: 'auto',
                        tags: ['conversation-summary'],
                        durability: op.durability,
                        originAnchors: opts.originAnchors,
                    },
                }
            );

            if (!result.skipped && result.memory) {
                created.push({ id: result.memory.id, content: result.memory.content });
                const durabilityLabel = op.durability === 'temporary' ? '[temporary]' : '[permanent]';
                console.log(`[Memory] Stored new memory ${durabilityLabel}: ${trimmedContent.substring(0, 50)}...`);
            }
            for (const deletedId of result.deletedIds) {
                const target = targetById.get(deletedId);
                if (target) {
                    deleted.push(target);
                    console.log(`[Memory] Deleted replaced memory: "${target.content.substring(0, 50)}..."`);
                }
            }
            if (result.skipped && result.deletedIds.length === 0) {
                for (const target of targets) {
                    preservedIds.add(target.id);
                }
            }
        } catch (error) {
            for (const target of targets) {
                preservedIds.add(target.id);
            }
            console.error('[Memory] Error replacing memory:', error);
            errors.push({ operation: op.operation, content: op.content, error });
        }
    }

    // 4. Process independent ADD operations with LLM-based deduplication
    for (const op of opts.operations.filter(m => m.operation === 'add' && !isPersonAdd(m))) {
        if (op.content.trim().length === 0) continue;

        try {
            console.log(`[Memory] Processing ADD: "${op.content.substring(0, 50)}..."`);
            const embedding = await opts.memoryService.generateEmbedding(op.content.trim(), opts.embeddingProvider);

            if (opts.toolModelLabel) {
                console.log(`[ToolModel] Starting deduplication check with model: ${opts.toolModelLabel} (auto-detected: ${opts.isAutoDetected})`);
            }
            const { memory, skipped } = await opts.memoryService.addMemoryWithLLMDedup(op.content.trim(), embedding, opts.aiModel, {
                threadId: opts.threadId,
                messageId: opts.messageId,
                userId: opts.userId,
                userIds: opts.userIds,
                metadata: {
                    source: 'auto',
                    tags: ['conversation-summary'],
                    durability: op.durability,
                    originAnchors: opts.originAnchors,
                },
            });

            if (skipped || !memory) {
                continue;
            }

            created.push({ id: memory.id, content: memory.content });
            const durabilityLabel = op.durability === 'temporary' ? '[temporary]' : '[permanent]';
            console.log(`[Memory] Stored new memory ${durabilityLabel}: ${op.content.substring(0, 50)}...`);
        } catch (error) {
            console.error('[Memory] Error storing memory:', error);
            errors.push({ operation: op.operation, content: op.content, error });
        }
    }

    return { created, deleted, preservedIds, errors };
}
