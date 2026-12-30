import { describe, expect, it, vi } from 'vitest';

vi.mock('../network', () => ({ networkFetch: vi.fn() }));
vi.mock('../database-sqlite', () => ({ databaseService: {} }));
vi.mock('../ai-model', () => ({ getAIModelByProviderId: vi.fn() }));
vi.mock('fs', () => ({
    existsSync: () => false,
    mkdirSync: () => undefined,
    promises: { writeFile: vi.fn() },
}));

import { TelegramBot, resolveTelegramGroupMode, type TelegramGroupMode } from './telegram-bot';

describe('resolveTelegramGroupMode', () => {
    it('applies precedence: default < channel < file defaults < membership < per-group', () => {
        expect(resolveTelegramGroupMode({})).toBe('active');
        expect(resolveTelegramGroupMode({ channelMentionOnly: true })).toBe('on_mention');
        expect(resolveTelegramGroupMode({ channelMentionOnly: true, defaultStrictMentionOnly: false })).toBe('active');
        expect(resolveTelegramGroupMode({ defaultStrictMentionOnly: true })).toBe('on_mention');
        expect(resolveTelegramGroupMode({ defaultStrictMentionOnly: true, membershipMode: 'active' })).toBe('active');
        expect(resolveTelegramGroupMode({ membershipMode: 'on_mention', perGroupStrictMentionOnly: false })).toBe('active');
        expect(resolveTelegramGroupMode({ membershipMode: 'active', perGroupMode: 'on_mention' })).toBe('on_mention');
        expect(resolveTelegramGroupMode({ membershipMode: 'active', perGroupMode: 'silent' })).toBe('silent');
    });
});

describe('TelegramBot group on_mention vs active mode', () => {
    const makeBot = (opts: {
        groupMode?: (chatId: number) => TelegramGroupMode | null | undefined;
        ignoreNonMentionMessages?: boolean;
        replyToMentions?: boolean;
        groupSettings?: Record<string, unknown>;
    }) => {
        const onMessage = vi.fn();
        const onCommand = vi.fn();
        const bot = new TelegramBot('fixture-token', {
            onMessage,
            onCommand,
            groupMode: opts.groupMode,
            ignoreNonMentionMessages: opts.ignoreNonMentionMessages,
            replyToMentions: opts.replyToMentions,
        }) as any;
        bot.botId = 99;
        bot.botUsername = 'fixture_bot';
        bot.goLedger = false;
        bot.goDetect = false;
        bot.goSentiment = false;
        bot.goGroup = false;
        bot.saveState = vi.fn();
        bot.updateGroupMeta = vi.fn();
        bot.ensureUserProfile = vi.fn().mockResolvedValue(undefined);
        bot.cacheUserAvatar = vi.fn().mockResolvedValue(undefined);
        bot.enrichUserProfile = vi.fn().mockResolvedValue(undefined);
        bot.extractAndInjectLinkContent = vi.fn().mockResolvedValue(undefined);
        bot.debouncedEmotionAnalysis = vi.fn();
        bot.maybePassiveReaction = vi.fn().mockResolvedValue(undefined);
        bot.queueForDetection = vi.fn();
        if (opts.groupSettings) {
            bot.loadGroupSettings = vi.fn().mockReturnValue(opts.groupSettings);
        }
        return { bot, onMessage, onCommand };
    };

    const groupUpdate = (id: number, text: string, extra?: Record<string, unknown>) => ({
        update_id: id,
        message: {
            message_id: id,
            date: Math.floor(Date.now() / 1000),
            chat: { id: -100, type: 'supergroup', title: 'Club' },
            from: { id: 8, first_name: 'Amy', username: 'amy' },
            text,
            ...extra,
        },
    });

    it('in on_mention mode, bare "alma" is recorded in history only and skips reply, detection, emotion, and passive reactions', async () => {
        const { bot, onMessage } = makeBot({ groupMode: () => 'on_mention' });

        await bot.handleUpdate(groupUpdate(1, 'how do I configure alma in telegram?'));

        expect(onMessage).not.toHaveBeenCalled();
        expect(bot.queueForDetection).not.toHaveBeenCalled();
        expect(bot.debouncedEmotionAnalysis).not.toHaveBeenCalled();
        expect(bot.maybePassiveReaction).not.toHaveBeenCalled();
        expect(bot.groupHistory.get(-100)?.some((m: { text: string }) => m.text.includes('configure alma'))).toBe(true);
        expect(bot.skippedMessages.get(-100)?.length).toBe(1);
    });

    it('in on_mention mode, explicit @bot mention, reply to bot, and /cmd@bot still trigger normally', async () => {
        const { bot, onMessage, onCommand } = makeBot({ groupMode: () => 'on_mention' });

        await bot.handleUpdate(groupUpdate(1, '@fixture_bot help me'));
        await bot.handleUpdate(
            groupUpdate(2, 'following up', {
                reply_to_message: { message_id: 10, from: { id: 99, is_bot: true }, text: 'hi' },
            })
        );
        await bot.handleUpdate(groupUpdate(3, '/help@fixture_bot'));

        expect(onMessage).toHaveBeenCalledTimes(2);
        expect(onCommand).toHaveBeenCalledTimes(1);
        expect(onCommand).toHaveBeenCalledWith(-100, 8, 'help', '');
    });

    it('in active mode, bare "alma" triggers directly and ordinary messages queue for detection', async () => {
        const { bot, onMessage } = makeBot({ groupMode: () => 'active' });

        await bot.handleUpdate(groupUpdate(1, 'anyone up for lunch?'));
        expect(onMessage).not.toHaveBeenCalled();
        expect(bot.queueForDetection).toHaveBeenCalledTimes(1);
        expect(bot.debouncedEmotionAnalysis).toHaveBeenCalledTimes(1);
        expect(bot.maybePassiveReaction).toHaveBeenCalledTimes(1);

        await bot.handleUpdate(groupUpdate(2, 'Alma, what do you think?'));
        expect(onMessage).toHaveBeenCalledTimes(1);
    });

    it('in silent mode, even @bot mention is suppressed while keeping history', async () => {
        const { bot, onMessage } = makeBot({ groupMode: () => 'silent' });

        await bot.handleUpdate(groupUpdate(1, '@fixture_bot speak up'));

        expect(onMessage).not.toHaveBeenCalled();
        expect(bot.queueForDetection).not.toHaveBeenCalled();
        expect(bot.groupHistory.get(-100)?.length).toBe(1);
    });

    it('channel-level ignoreNonMentionMessages and per-group strictMentionOnly also enforce mention-only', async () => {
        const { bot: chanBot, onMessage: chanMsg } = makeBot({ ignoreNonMentionMessages: true });
        await chanBot.handleUpdate(groupUpdate(1, 'alma is cool'));
        expect(chanMsg).not.toHaveBeenCalled();
        expect(chanBot.queueForDetection).not.toHaveBeenCalled();

        const { bot: gsBot, onMessage: gsMsg } = makeBot({ groupSettings: { strictMentionOnly: true } });
        await gsBot.handleUpdate(groupUpdate(2, 'alma is cool'));
        expect(gsMsg).not.toHaveBeenCalled();
        expect(gsBot.queueForDetection).not.toHaveBeenCalled();
    });

    it('processDetectionQueue in on_mention blocks bare "alma", continueSeconds window, and isDirectedAtBot', async () => {
        const bot = new TelegramBot('fixture-token', {
            onMessage: vi.fn(),
            onCommand: vi.fn(),
            groupMode: () => 'on_mention',
        }) as any;
        bot.goDetect = false;
        bot.botId = 99;
        bot.botUsername = 'fixture_bot';
        bot.ledgerView = vi.fn().mockResolvedValue({ lastReply: new Map([[-100, Date.now() - 10_000]]) });
        bot.loadGroupSettings = vi.fn().mockReturnValue({});
        bot.detectionImages = vi.fn().mockResolvedValue([]);
        const classify = (bot.isDirectedAtBot = vi.fn().mockResolvedValue(true));
        const emit = (bot.emitDetected = vi.fn().mockResolvedValue(undefined));

        // Bare "alma" within 120s of last reply
        bot.pendingDetection.set(-100, [{ senderName: 'Amy', text: 'alma docs look great', msg: { message_id: 5, chat: { id: -100 } } }]);
        await bot.processDetectionQueue(-100);
        expect(classify).not.toHaveBeenCalled();
        expect(emit).not.toHaveBeenCalled();
        expect(bot.skippedMessages.get(-100)?.length).toBe(1);

        // Plain follow-up within 120s of last reply
        bot.pendingDetection.set(-100, [{ senderName: 'Amy', text: 'and one more thing', msg: { message_id: 6, chat: { id: -100 } } }]);
        await bot.processDetectionQueue(-100);
        expect(classify).not.toHaveBeenCalled();
        expect(emit).not.toHaveBeenCalled();

        // Explicit @fixture_bot in queue still fires
        bot.pendingDetection.set(-100, [{ senderName: 'Amy', text: '@fixture_bot help', msg: { message_id: 7, chat: { id: -100 } } }]);
        await bot.processDetectionQueue(-100);
        expect(classify).not.toHaveBeenCalled();
        expect(emit).toHaveBeenCalledTimes(1);
    });
});
