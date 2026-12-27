import { unquoteTitle } from './title-quotes';

export const ACP_SESSION_TITLE_MAX_LENGTH = 100;

/**
 * Extract a cleaned session title from an ACP `session_info_update` notification update.
 * Returns null if the update is not a `session_info_update` or carries no valid title.
 */
export function extractAcpSessionTitle(update: unknown): string | null {
    const u = update as { sessionUpdate?: unknown; title?: unknown } | null | undefined;
    if (!u || typeof u !== 'object' || u.sessionUpdate !== 'session_info_update') return null;
    if (typeof u.title !== 'string') return null;
    const title = unquoteTitle(u.title).trim();
    if (!title || title === 'New Chat' || title.length > ACP_SESSION_TITLE_MAX_LENGTH) return null;
    return title;
}

export interface AcpTitleDecisionInput {
    currentTitle: string;
    metadata: Record<string, unknown> | null | undefined;
    nextTitle: string;
    titleFollowsConversation: boolean;
    hasEffectiveToolModel: boolean;
}

export type AcpTitleDecision =
    | { apply: false; reason: 'has_tool_model' | 'user_renamed' | 'already_titled' | 'not_auto_title' | 'unchanged' }
    | { apply: true; follow: boolean; metadata: Record<string, unknown> };

/**
 * Decide whether an ACP `session_info_update` title should update a thread's title.
 *
 * Rules:
 * - Only fall back to ACP titles when no direct/auto-detected Tool Model is available.
 * - Never overwrite a title manually renamed by the user (`metadata.titleByUser === true`).
 * - When the thread still has its default title (`"New Chat"` / `""`), apply it once.
 * - Otherwise, only update when `chat.titleFollowsConversation` is enabled AND the current
 *   title still matches `metadata.autoTitle` (so a rename by the user or CLI is preserved).
 */
export function decideAcpSessionTitleUpdate(input: AcpTitleDecisionInput): AcpTitleDecision {
    if (input.hasEffectiveToolModel) return { apply: false, reason: 'has_tool_model' };
    const meta = input.metadata && typeof input.metadata === 'object' ? input.metadata : {};
    if (meta.titleByUser === true) return { apply: false, reason: 'user_renamed' };

    const isDefault = input.currentTitle === '' || input.currentTitle === 'New Chat';
    if (!isDefault) {
        if (!input.titleFollowsConversation) return { apply: false, reason: 'already_titled' };
        if (meta.autoTitle !== input.currentTitle) return { apply: false, reason: 'not_auto_title' };
        if (input.nextTitle === input.currentTitle) return { apply: false, reason: 'unchanged' };
    }

    const turns = typeof meta.autoTitleTurns === 'number' && meta.autoTitleTurns >= 1 ? meta.autoTitleTurns : 1;
    return {
        apply: true,
        follow: !isDefault,
        metadata: {
            autoTitle: input.nextTitle,
            autoTitleTurns: turns,
            titleSource: 'acp',
        },
    };
}
