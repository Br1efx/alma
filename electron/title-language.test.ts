import { describe, expect, it } from 'vitest';
import { titleLanguage, titleLanguageHint } from './title-language';

describe('titleLanguage', () => {
    it('reads the language and Chinese writing system from the user messages', () => {
        expect(titleLanguage(['帮我看看这个函数为什么返回空数组'])).toBe('Simplified Chinese');
        expect(titleLanguage(['请帮我讲解学习开机流程'])).toBe('Simplified Chinese');
        expect(titleLanguage(['這個函數為什麼回傳空陣列'])).toBe('Traditional Chinese');
        expect(titleLanguage(['我的agy desktop 好像就這樣…'])).toBe('Traditional Chinese');
        expect(titleLanguage(['幫我講解學習開機流程'])).toBe('Traditional Chinese');
        expect(titleLanguage(['請教這個控制體制怎麼設定'])).toBe('Traditional Chinese');
        expect(titleLanguage(['你好，今天工作如何'])).toBe('Chinese');
        expect(titleLanguage(['この関数が空の配列を返す理由を教えて'])).toBe('Japanese');
        expect(titleLanguage(['カレーのレシピ'])).toBe('Japanese');
        expect(titleLanguage(['起動後の設定を確認してください'])).toBe('Japanese');
        expect(titleLanguage(['이 함수가 빈 배열을 반환하는 이유'])).toBe('Korean');
    });
    it('counts Chinese with code, English words and a stray kana as Chinese', () => {
        expect(titleLanguage(['用 React 写一个 useDebounce hook，参数是 delay', '再加上 TypeScript 类型'])).toBe('Simplified Chinese');
        expect(titleLanguage(['这个日文词「の」是什么意思，在句子里怎么用，举几个例子说明一下'])).toBe('Simplified Chinese');
        expect(titleLanguage(['用 React 寫一個 useDebounce hook，參數是 delay', '再加上 TypeScript 型別'])).toBe('Traditional Chinese');
    });
    it('uses UI locale only to break ties on shared Chinese characters', () => {
        expect(titleLanguage(['你好，今天工作如何'], 'zh-TW')).toBe('Traditional Chinese');
        expect(titleLanguage(['你好，今天工作如何'], 'zh_Hant_HK')).toBe('Traditional Chinese');
        expect(titleLanguage(['你好，今天工作如何'], 'zh')).toBe('Simplified Chinese');
        expect(titleLanguage(['你好，今天工作如何'], 'zh-CN')).toBe('Simplified Chinese');
        expect(titleLanguage(['你好，今天工作如何'], 'en')).toBe('Chinese');
        // Explicit script in user messages wins over UI locale.
        expect(titleLanguage(['幫我講解學習開機流程'], 'zh-CN')).toBe('Traditional Chinese');
        expect(titleLanguage(['请帮我讲解学习开机流程'], 'zh-TW')).toBe('Simplified Chinese');
        // Non-Chinese messages are unaffected by a Chinese UI locale.
        expect(titleLanguage(['起動後の設定を確認してください'], 'zh-TW')).toBe('Japanese');
        expect(titleLanguage(['fix the sidebar flicker'], 'zh-TW')).toBe('');
        expect(titleLanguage(['what does 猫 mean'], 'zh-TW')).toBe('');
    });
    it('says nothing for Latin text or too few CJK characters', () => {
        expect(titleLanguage(['fix the sidebar flicker'])).toBe('');
        expect(titleLanguage(['what does 猫 mean'])).toBe('');
        expect(titleLanguage([])).toBe('');
    });
    it('hints with Traditional / Simplified Chinese tags when known', () => {
        expect(titleLanguageHint(['幫我講解學習開機流程'])).toBe('\n\nThe user writes in Traditional Chinese: write the title in Traditional Chinese (zh-TW).');
        expect(titleLanguageHint(['你好，今天天气怎么样'])).toBe('\n\nThe user writes in Simplified Chinese: write the title in Simplified Chinese (zh-CN).');
        expect(titleLanguageHint(['你好，今天工作如何'])).toBe('\n\nThe user writes in Chinese: write the title in Chinese.');
        expect(titleLanguageHint(['你好，今天工作如何'], 'zh-TW')).toBe(
            '\n\nThe user writes in Traditional Chinese: write the title in Traditional Chinese (zh-TW).'
        );
        expect(titleLanguageHint(['カレーのレシピ'])).toBe('\n\nThe user writes in Japanese: write the title in Japanese.');
        expect(titleLanguageHint(['hello'])).toBe('');
    });
});
