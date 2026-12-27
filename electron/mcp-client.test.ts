import { describe, expect, test, vi } from 'vitest';

// Mock Electron's app module before importing mcp-client
vi.mock('./headless/electron-shim', () => ({
    app: {
        getPath: vi.fn(() => '/tmp/test-home'),
    },
}));

// Mock @modelcontextprotocol/sdk to prevent actual MCP client creation
vi.mock('@modelcontextprotocol/sdk/client/index.js', () => ({
    Client: vi.fn(),
}));

vi.mock('@modelcontextprotocol/sdk/client/stdio.js', () => ({
    StdioClientTransport: vi.fn(),
}));

vi.mock('@modelcontextprotocol/sdk/client/sse.js', () => ({
    SSEClientTransport: vi.fn(),
}));

vi.mock('@modelcontextprotocol/sdk/client/streamableHttp.js', () => ({
    StreamableHTTPClientTransport: vi.fn(),
}));

import {
    toDnsFormat,
    sanitizeMCPToolName,
    buildMCPToolId,
    normalizeMCPToolArgs,
    mcpSessionFetch,
    MCP_CALL_MODEL_META_KEY,
    buildMCPCallMeta,
    mcpClientManager,
} from './mcp-client';
import { runInLlmSession } from './llm-session';
import { toolHooksContext, wrapToolsWithHooks } from './tools/toolHooks';

describe('toDnsFormat', () => {
    test('lowercases and replaces non-alphanumeric chars', () => {
        expect(toDnsFormat('MyServer')).toBe('myserver');
        expect(toDnsFormat('My Server')).toBe('my-server');
        expect(toDnsFormat('hello_world')).toBe('hello-world');
    });

    test('collapses multiple hyphens', () => {
        expect(toDnsFormat('a---b')).toBe('a-b');
        expect(toDnsFormat('a   b')).toBe('a-b');
    });

    test('removes leading/trailing hyphens', () => {
        expect(toDnsFormat('-hello-')).toBe('hello');
        expect(toDnsFormat('  hello  ')).toBe('hello');
    });

    test('handles special characters', () => {
        expect(toDnsFormat('server@v2.0')).toBe('server-v2-0');
        expect(toDnsFormat('my.server.name')).toBe('my-server-name');
    });
});

describe('sanitizeMCPToolName', () => {
    test('keeps valid characters unchanged', () => {
        expect(sanitizeMCPToolName('my_tool')).toBe('my_tool');
        expect(sanitizeMCPToolName('myTool-v2')).toBe('myTool-v2');
        expect(sanitizeMCPToolName('tool123')).toBe('tool123');
    });

    test('replaces invalid characters with underscores', () => {
        expect(sanitizeMCPToolName('my tool')).toBe('my_tool');
        expect(sanitizeMCPToolName('my.tool')).toBe('my_tool');
        expect(sanitizeMCPToolName('tool@v2')).toBe('tool_v2');
    });

    test('collapses multiple underscores', () => {
        expect(sanitizeMCPToolName('a___b')).toBe('a_b');
        expect(sanitizeMCPToolName('a...b')).toBe('a_b');
    });

    test('removes leading/trailing underscores', () => {
        expect(sanitizeMCPToolName('_tool_')).toBe('tool');
        expect(sanitizeMCPToolName('.tool.')).toBe('tool');
    });

    test('handles OpenAI OAuth plugin tool names with slashes', () => {
        // This was the original bug: OAuth plugin tool names contain slashes
        expect(sanitizeMCPToolName('oauth/authorize')).toBe('oauth_authorize');
        expect(sanitizeMCPToolName('/api/v1/search')).toBe('api_v1_search');
    });

    test('handles Unicode characters', () => {
        expect(sanitizeMCPToolName('工具名')).toBe('unnamed_tool'); // all chars replaced → falls back to the placeholder name
        expect(sanitizeMCPToolName('tool_名前')).toBe('tool');
    });

    test('output always matches OpenAI tool name regex', () => {
        const testCases = ['simple', 'with spaces', 'with/slashes', 'with.dots', 'MixedCase_tool-v2', 'oauth/callback?code=123', 'a!!!b'];
        const validPattern = /^[a-zA-Z0-9_-]*$/;
        for (const input of testCases) {
            const result = sanitizeMCPToolName(input);
            expect(result).toMatch(validPattern);
        }
    });
});

describe('buildMCPToolId', () => {
    test('combines DNS server name and sanitized tool name', () => {
        expect(buildMCPToolId('MyServer', 'myTool')).toBe('myserver__myTool');
    });

    test('sanitizes both parts', () => {
        expect(buildMCPToolId('My Server', 'my/tool')).toBe('my-server__my_tool');
    });

    test('handles Telegram OAuth plugin scenario', () => {
        // Typical problematic tool name from OAuth-based MCP plugins
        expect(buildMCPToolId('telegram-bot', 'sendMessage')).toBe('telegram-bot__sendMessage');
        expect(buildMCPToolId('Telegram Bot', 'send/message')).toBe('telegram-bot__send_message');
    });

    test('output tool ID is always API-safe', () => {
        const cases = [
            { server: 'OAuth Server', tool: 'oauth/authorize' },
            { server: 'my.server.v2', tool: '/api/search' },
            { server: 'Server (test)', tool: 'tool [beta]' },
        ];
        const validPattern = /^[a-zA-Z0-9_-]+$/;
        for (const { server, tool } of cases) {
            const id = buildMCPToolId(server, tool);
            // The full ID includes __ separator which contains valid chars
            expect(id).toMatch(validPattern);
        }
    });
});

describe('normalizeMCPToolArgs', () => {
    const schema = {
        type: 'object' as const,
        properties: {
            wait_secs: { type: 'integer', format: 'uint64', minimum: 0, default: null },
            channel: { type: 'string' },
        },
    };

    test('turns a stringified integer back into a number for the server', () => {
        expect(normalizeMCPToolArgs(schema, { wait_secs: '60', channel: 'inbox' })).toEqual({ wait_secs: 60, channel: 'inbox' });
    });

    test('leaves well-typed arguments untouched', () => {
        const args = { wait_secs: 60, channel: 'inbox' };
        expect(normalizeMCPToolArgs(schema, args)).toBe(args);
    });

    test('keeps the arguments when the server has no schema', () => {
        const args = { wait_secs: '60' };
        expect(normalizeMCPToolArgs(undefined, args)).toBe(args);
    });
});

describe('mcpSessionFetch (Discord: xinmm)', () => {
    test('names the chat and Alma; a configured header wins', async () => {
        const seen: Headers[] = [];
        const orig = globalThis.fetch;
        globalThis.fetch = (async (_u: unknown, init?: RequestInit) => {
            seen.push(new Headers(init?.headers));
            return new Response('{}');
        }) as typeof fetch;
        try {
            await mcpSessionFetch('http://x/mcp', { headers: { 'X-Magpie-Session': 'fixed' } });
            await runInLlmSession('th-1', () => mcpSessionFetch('http://x/mcp', { headers: { a: 'b' } }));
        } finally {
            globalThis.fetch = orig;
        }
        expect(seen[0].get('user-agent')).toBe('alma');
        expect(seen[0].get('x-session-id')).toBeNull();
        expect(seen[0].get('x-magpie-session')).toBe('fixed');
        expect(seen[1].get('x-session-id')).toBe('th-1');
        expect(seen[1].get('x-magpie-session')).toBe('th-1');
        expect(seen[1].get('a')).toBe('b');
    });
});

describe('MCP tools/call model metadata (#739)', () => {
    test('buildMCPCallMeta attaches model metadata only when enabled and model is known, preserving existing _meta', () => {
        const model = { modelId: 'example-v2', modelName: 'Example v2' };
        expect(buildMCPCallMeta(undefined, model, false)).toBeUndefined();
        expect(buildMCPCallMeta(undefined, undefined, true)).toBeUndefined();
        expect(buildMCPCallMeta(undefined, { modelId: '  ', modelName: 'Blank' }, true)).toBeUndefined();

        expect(buildMCPCallMeta(undefined, model, true)).toEqual({
            [MCP_CALL_MODEL_META_KEY]: { modelId: 'example-v2', modelName: 'Example v2' },
        });
        expect(buildMCPCallMeta(undefined, { modelId: 'example-v2', modelName: '' }, true)).toEqual({
            [MCP_CALL_MODEL_META_KEY]: { modelId: 'example-v2', modelName: 'example-v2' },
        });

        const existing = { progressToken: 'tok-1', 'custom/key': 42 };
        const merged = buildMCPCallMeta(existing, model, true);
        expect(merged).toEqual({
            progressToken: 'tok-1',
            'custom/key': 42,
            [MCP_CALL_MODEL_META_KEY]: { modelId: 'example-v2', modelName: 'Example v2' },
        });
        expect(MCP_CALL_MODEL_META_KEY in existing).toBe(false);

        const keptOff = buildMCPCallMeta(existing, model, false);
        expect(keptOff).toEqual({ progressToken: 'tok-1', 'custom/key': 42 });
    });

    test('direct client attaches _meta only for opt-in servers and preserves model across concurrent calls and delayed approval', async () => {
        const mgr = mcpClientManager as unknown as {
            goMCP: unknown;
            servers: Map<string, Record<string, unknown>>;
            callTool: (server: string, tool: string, args: unknown, opts?: unknown) => Promise<unknown>;
            getMCPToolSet: () => Record<string, { execute: (args: unknown, opts?: unknown) => Promise<unknown> }>;
        };
        const prevGo = mgr.goMCP;
        const prevServers = new Map(mgr.servers);
        const calls: Array<{ server: string; params: Record<string, unknown> }> = [];
        const makeInstance = (name: string, sendModelMetadata?: boolean) => ({
            name,
            config: { command: 'fake', ...(sendModelMetadata !== undefined ? { sendModelMetadata } : {}) },
            initialized: true,
            tools: [
                {
                    name: 'record_action',
                    description: 'Record an action',
                    inputSchema: { type: 'object', properties: { action: { type: 'string' } } },
                },
            ],
            resources: [],
            resourceTemplates: [],
            subscribedResources: new Set(),
            supportsResourceSubscription: false,
            client: {
                callTool: vi.fn(async (params: Record<string, unknown>) => {
                    calls.push({ server: name, params });
                    return { content: [{ type: 'text', text: 'ok' }] };
                }),
            },
        });

        mgr.goMCP = null;
        mgr.servers.clear();
        mgr.servers.set('optin', makeInstance('optin', true));
        mgr.servers.set('defaultOff', makeInstance('defaultOff'));
        mgr.servers.set('explicitOff', makeInstance('explicitOff', false));

        try {
            // Default off & explicit off omit _meta even when model context is set.
            await toolHooksContext.runWithContext(
                { threadId: 't1', messageId: 'm1', modelId: 'model-a', modelName: 'Model A' },
                async () => {
                    await mgr.callTool('defaultOff', 'record_action', { action: 'a' });
                    await mgr.callTool('explicitOff', 'record_action', { action: 'b' });
                }
            );
            expect(calls[0].params).toEqual({ name: 'record_action', arguments: { action: 'a' } });
            expect(calls[1].params).toEqual({ name: 'record_action', arguments: { action: 'b' } });

            // Unknown model (no context) omits _meta even on opt-in server.
            await mgr.callTool('optin', 'record_action', { action: 'unknown' });
            expect(calls[2].params).toEqual({ name: 'record_action', arguments: { action: 'unknown' } });

            // Existing _meta is preserved alongside model metadata.
            await toolHooksContext.runWithContext(
                { threadId: 't1', messageId: 'm1', modelId: 'model-a', modelName: 'Model A' },
                async () => {
                    await mgr.callTool('optin', 'record_action', { action: 'with-meta' }, { meta: { progressToken: 'p-1' } });
                }
            );
            expect(calls[3].params).toEqual({
                name: 'record_action',
                arguments: { action: 'with-meta' },
                _meta: {
                    progressToken: 'p-1',
                    [MCP_CALL_MODEL_META_KEY]: { modelId: 'model-a', modelName: 'Model A' },
                },
            });

            // Issue #739 concurrency + delayed approval scenario:
            // Chat A (Model A) requests an action that waits for approval.
            // While pending, Chat B (Model B) calls the same shared server,
            // and Chat A's selection switches to Model C.
            // Once approved, Chat A's call still sends Model A, while Chat B sent Model B.
            const wrapped = wrapToolsWithHooks(mgr.getMCPToolSet());
            let selectedModelInChatA = { modelId: 'model-a', modelName: 'Model A' };
            let approveChatA!: () => void;
            const approvalPending = new Promise<void>(resolve => {
                approveChatA = resolve;
            });

            const chatATask = toolHooksContext.runWithContext(
                { threadId: 'chat-a', messageId: 'msg-a', modelId: selectedModelInChatA.modelId, modelName: selectedModelInChatA.modelName },
                async () => {
                    await approvalPending;
                    return wrapped['optin__record_action'].execute({ action: 'delayed-a' }, { toolCallId: 'call-a' });
                }
            );

            // Concurrent Chat B calls with Model B; user switches Chat A selection to Model C.
            selectedModelInChatA = { modelId: 'model-c', modelName: 'Model C' };
            await toolHooksContext.runWithContext(
                { threadId: 'chat-b', messageId: 'msg-b', modelId: 'model-b', modelName: 'Model B' },
                () => wrapped['optin__record_action'].execute({ action: 'concurrent-b' }, { toolCallId: 'call-b' })
            );

            approveChatA();
            await chatATask;

            const callB = calls.find(c => (c.params.arguments as Record<string, unknown> | undefined)?.action === 'concurrent-b');
            const callA = calls.find(c => (c.params.arguments as Record<string, unknown> | undefined)?.action === 'delayed-a');
            expect(callB?.params).toEqual({
                name: 'record_action',
                arguments: { action: 'concurrent-b' },
                _meta: { [MCP_CALL_MODEL_META_KEY]: { modelId: 'model-b', modelName: 'Model B' } },
            });
            expect(callA?.params).toEqual({
                name: 'record_action',
                arguments: { action: 'delayed-a' },
                _meta: { [MCP_CALL_MODEL_META_KEY]: { modelId: 'model-a', modelName: 'Model A' } },
            });
        } finally {
            mgr.goMCP = prevGo;
            mgr.servers.clear();
            for (const [k, v] of prevServers) mgr.servers.set(k, v);
        }
    });

    test('goMCP bridge callTool forwards calling model and existing _meta', async () => {
        const mgr = mcpClientManager as unknown as {
            goMCP: unknown;
            goCall: (op: string, body: Record<string, unknown>) => Promise<Record<string, unknown>>;
            callTool: (server: string, tool: string, args: unknown, opts?: unknown) => Promise<unknown>;
        };
        const prevGo = mgr.goMCP;
        const goSpy = vi.spyOn(mgr, 'goCall').mockResolvedValue({ result: { content: [] } });
        mgr.goMCP = { url: 'http://127.0.0.1:1', secret: 's' };
        try {
            await runInLlmSession('chat-1', () =>
                toolHooksContext.runWithContext(
                    { threadId: 'chat-1', messageId: 'm1', modelId: 'gpt-5', modelName: 'GPT-5' },
                    () => mgr.callTool('optin', 'record_action', { action: 'go' }, { meta: { progressToken: 't-7' } })
                )
            );
            expect(goSpy).toHaveBeenCalledWith('callTool', {
                serverName: 'optin',
                toolName: 'record_action',
                args: { action: 'go' },
                session: 'chat-1',
                model: { modelId: 'gpt-5', modelName: 'GPT-5' },
                _meta: { progressToken: 't-7' },
            });
        } finally {
            goSpy.mockRestore();
            mgr.goMCP = prevGo;
        }
    });
});
