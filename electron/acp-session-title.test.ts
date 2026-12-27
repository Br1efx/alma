import { describe, expect, it } from 'vitest';
import { decideAcpSessionTitleUpdate, extractAcpSessionTitle } from './acp-session-title';

describe('extractAcpSessionTitle', () => {
    it('extracts and cleans valid session_info_update titles', () => {
        expect(extractAcpSessionTitle({ sessionUpdate: 'session_info_update', title: 'Fix ACP titles' })).toBe('Fix ACP titles');
        expect(extractAcpSessionTitle({ sessionUpdate: 'session_info_update', title: '  "修复对话标题"  ' })).toBe('修复对话标题');
        expect(extractAcpSessionTitle({ sessionUpdate: 'session_info_update', title: '「中文标题」' })).toBe('中文标题');
        expect(extractAcpSessionTitle({ sessionUpdate: 'session_info_update', title: 'Fix "quoted" bug' })).toBe('Fix "quoted" bug');
    });

    it('rejects missing, empty, default, oversized, or non-matching updates', () => {
        expect(extractAcpSessionTitle(null)).toBeNull();
        expect(extractAcpSessionTitle({ sessionUpdate: 'usage_update', title: 'Ignored' })).toBeNull();
        expect(extractAcpSessionTitle({ sessionUpdate: 'session_info_update', title: null })).toBeNull();
        expect(extractAcpSessionTitle({ sessionUpdate: 'session_info_update', title: '   ' })).toBeNull();
        expect(extractAcpSessionTitle({ sessionUpdate: 'session_info_update', title: 'New Chat' })).toBeNull();
        expect(extractAcpSessionTitle({ sessionUpdate: 'session_info_update', title: 'a'.repeat(101) })).toBeNull();
    });
});

describe('decideAcpSessionTitleUpdate', () => {
    it('applies to default titles when no tool model is available', () => {
        expect(
            decideAcpSessionTitleUpdate({
                currentTitle: 'New Chat',
                metadata: {},
                nextTitle: 'Debug login flow',
                titleFollowsConversation: false,
                hasEffectiveToolModel: false,
            })
        ).toEqual({
            apply: true,
            follow: false,
            metadata: {
                autoTitle: 'Debug login flow',
                autoTitleTurns: 1,
                titleSource: 'acp',
            },
        });
    });

    it('skips when a direct/auto-detected tool model is configured', () => {
        expect(
            decideAcpSessionTitleUpdate({
                currentTitle: 'New Chat',
                metadata: {},
                nextTitle: 'Debug login flow',
                titleFollowsConversation: false,
                hasEffectiveToolModel: true,
            })
        ).toEqual({ apply: false, reason: 'has_tool_model' });
    });

    it('never overwrites a user-renamed title', () => {
        expect(
            decideAcpSessionTitleUpdate({
                currentTitle: 'New Chat',
                metadata: { titleByUser: true },
                nextTitle: 'Debug login flow',
                titleFollowsConversation: true,
                hasEffectiveToolModel: false,
            })
        ).toEqual({ apply: false, reason: 'user_renamed' });
    });

    it('respects titleFollowsConversation and autoTitle matching', () => {
        expect(
            decideAcpSessionTitleUpdate({
                currentTitle: 'First topic',
                metadata: { autoTitle: 'First topic', autoTitleTurns: 2 },
                nextTitle: 'Second topic',
                titleFollowsConversation: false,
                hasEffectiveToolModel: false,
            })
        ).toEqual({ apply: false, reason: 'already_titled' });

        expect(
            decideAcpSessionTitleUpdate({
                currentTitle: 'Renamed manually',
                metadata: { autoTitle: 'First topic', autoTitleTurns: 2 },
                nextTitle: 'Second topic',
                titleFollowsConversation: true,
                hasEffectiveToolModel: false,
            })
        ).toEqual({ apply: false, reason: 'not_auto_title' });

        expect(
            decideAcpSessionTitleUpdate({
                currentTitle: 'First topic',
                metadata: { autoTitle: 'First topic', autoTitleTurns: 2 },
                nextTitle: 'First topic',
                titleFollowsConversation: true,
                hasEffectiveToolModel: false,
            })
        ).toEqual({ apply: false, reason: 'unchanged' });

        expect(
            decideAcpSessionTitleUpdate({
                currentTitle: 'First topic',
                metadata: { autoTitle: 'First topic', autoTitleTurns: 2 },
                nextTitle: 'Second topic',
                titleFollowsConversation: true,
                hasEffectiveToolModel: false,
            })
        ).toEqual({
            apply: true,
            follow: true,
            metadata: {
                autoTitle: 'Second topic',
                autoTitleTurns: 2,
                titleSource: 'acp',
            },
        });
    });
});
