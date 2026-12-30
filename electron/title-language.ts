/**
 * The language of a conversation's user messages, as far as its script
 * tells: Traditional Chinese, Simplified Chinese, Chinese (when no
 * script-specific characters appear and UI locale does not decide),
 * Japanese or Korean, or '' when it says nothing (Latin text, fewer than
 * two CJK characters). The title prompt names it, since a small tool model
 * handed a Chinese chat and the instruction "the same language as the
 * user's message" still answered in Japanese (Discord: Lifesign), and
 * handed a Traditional Chinese chat still answered in Simplified Chinese
 * (GitHub: NeKoOuO). Mirrors server-go/internal/threadshttp titleLanguage.
 */

// Simplified / Traditional pairs of common characters that differ cleanly
// (neither character is standard in the other script).
const ZH_PAIRS =
    '这這个個们們说說时時为為会會来來对對发發过過还還问問题題应應该該实實现現点點开開关關经經样樣么麼进進种種动動让讓没沒从從两兩话話认認东東长長车車门門马馬书書见見专專业業务務网網络絡页頁设設计計机機电電脑腦请請输輸选選择擇项項错錯误誤显顯执執码碼线線将將层層数數据據库庫测測试試档檔处處运運环環变變载載写寫读讀删刪复複盘盤储儲连連断斷缓緩图圖标標签簽帮幫难難简簡体體万萬与與产產级級节節结結构構组組闪閃烁爍广廣爱愛无無听聽观觀华華国國学學气氣汉漢语語记記备備统統调調报報战戰钟鐘旧舊买買卖賣钱錢银銀闭閉间間闻聞际際视視览覽历歷压壓达達远遠适適递遞边邊链鏈键鍵锁鎖频頻颜顏风風飞飛验驗区區单單头頭导導尽盡属屬币幣师師带帶废廢张張归歸当當录錄态態总總扩擴扫掃护護换換损損权權杂雜条條极極检檢欢歡毕畢汇匯浏瀏灵靈热熱状狀独獨画畫监監础礎确確离離积積称稱稳穩类類紧緊红紅纪紀约約纯純纸紙练練细細终終绑綁给給绝絕继繼续續维維编編缩縮职職联聯胜勝艺藝获獲营營虑慮虽雖补補装裝规規觉覺订訂训訓议議讲講许許论論访訪证證评評识識词詞译譯详詳课課谁誰谈談谢謝负負质質购購费費资資转轉轮輪软軟轻輕较較辑輯违違释釋钮鈕销銷阅閱队隊阶階险險随隨隐隱静靜顶頂顺順须須预預领領馈饋驱驅' +
    '吗嗎传傳阵陣号號启啟异異栏欄侧側优優响響弹彈触觸击擊径徑账帳坏壞举舉寻尋杀殺湾灣乱亂满滿净淨脏髒';
// Unpaired script-only characters (e.g. 制/后/里/准 are also standard in
// Traditional Chinese, while 製/後/裡/復/準 are Traditional-only).
const ZH_HANS_ONLY = '帐';
const ZH_HANT_ONLY = '製後裡復準';

const ZH_HANS = new Set<string>(ZH_HANS_ONLY);
const ZH_HANT = new Set<string>(ZH_HANT_ONLY);
for (let i = 0; i + 1 < ZH_PAIRS.length; i += 2) {
    ZH_HANS.add(ZH_PAIRS[i]);
    ZH_HANT.add(ZH_PAIRS[i + 1]);
}

function localeChineseVariant(locale?: string): string {
    const l = locale?.trim().toLowerCase().replace(/_/g, '-');
    if (!l || (l !== 'zh' && !l.startsWith('zh-'))) return '';
    return /^zh-(?:hant|tw|hk|mo)(?:-|$)/.test(l) ? 'Traditional Chinese' : 'Simplified Chinese';
}

export function titleLanguage(texts: string[], uiLocale?: string): string {
    let han = 0;
    let kana = 0;
    let hangul = 0;
    let hans = 0;
    let hant = 0;
    for (const text of texts) {
        for (const ch of text) {
            const c = ch.codePointAt(0)!;
            if ((c >= 0x4e00 && c <= 0x9fff) || (c >= 0x3400 && c <= 0x4dbf) || (c >= 0xf900 && c <= 0xfaff) || (c >= 0x20000 && c <= 0x2ffff)) {
                han++;
                if (ZH_HANS.has(ch)) hans++;
                else if (ZH_HANT.has(ch)) hant++;
            } else if ((c >= 0x3040 && c <= 0x30ff && c !== 0x30fb) || (c >= 0x31f0 && c <= 0x31ff) || (c >= 0xff66 && c <= 0xff9f)) kana++;
            else if ((c >= 0xac00 && c <= 0xd7af) || (c >= 0x1100 && c <= 0x11ff) || (c >= 0x3130 && c <= 0x318f)) hangul++;
        }
    }
    if (han + kana + hangul < 2) return '';
    if (hangul > han + kana) return 'Korean';
    // Japanese prose is rarely under a tenth kana; Chinese has none.
    if (kana > 0 && kana * 10 >= han + kana) return 'Japanese';
    if (han > 0) {
        if (hant > hans) return 'Traditional Chinese';
        if (hans > hant) return 'Simplified Chinese';
        return localeChineseVariant(uiLocale) || 'Chinese';
    }
    return '';
}

/** The line the title prompt ends with for titleLanguage's answer ('' for none). */
export function titleLanguageHint(texts: string[], uiLocale?: string): string {
    const lang = titleLanguage(texts, uiLocale);
    if (!lang) return '';
    if (lang === 'Traditional Chinese') return '\n\nThe user writes in Traditional Chinese: write the title in Traditional Chinese (zh-TW).';
    if (lang === 'Simplified Chinese') return '\n\nThe user writes in Simplified Chinese: write the title in Simplified Chinese (zh-CN).';
    return `\n\nThe user writes in ${lang}: write the title in ${lang}.`;
}
