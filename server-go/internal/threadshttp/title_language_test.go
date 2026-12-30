package threadshttp

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/routetest"
	"github.com/yetone/alma/server-go/internal/toolgen"
	"github.com/yetone/alma/server-go/internal/toolmodel"
)

// The title prompt names the user's language and Chinese writing system when
// the script (or UI locale tiebreaker) tells it, as
// electron/title-language.test.ts. (Discord: Lifesign; GitHub: NeKoOuO)
func TestTitleLanguage(t *testing.T) {
	for _, c := range []struct {
		texts  []string
		locale string
		want   string
	}{
		{[]string{"帮我看看这个函数为什么返回空数组"}, "", "Simplified Chinese"},
		{[]string{"请帮我讲解学习开机流程"}, "", "Simplified Chinese"},
		{[]string{"這個函數為什麼回傳空陣列"}, "", "Traditional Chinese"},
		{[]string{"我的agy desktop 好像就這樣…"}, "", "Traditional Chinese"},
		{[]string{"幫我講解學習開機流程"}, "", "Traditional Chinese"},
		{[]string{"請教這個控制體制怎麼設定"}, "", "Traditional Chinese"},
		{[]string{"你好，今天工作如何"}, "", "Chinese"},
		{[]string{"この関数が空の配列を返す理由を教えて"}, "", "Japanese"},
		{[]string{"カレーのレシピ"}, "", "Japanese"},
		{[]string{"起動後の設定を確認してください"}, "", "Japanese"},
		{[]string{"이 함수가 빈 배열을 반환하는 이유"}, "", "Korean"},
		{[]string{"用 React 写一个 useDebounce hook，参数是 delay", "再加上 TypeScript 类型"}, "", "Simplified Chinese"},
		{[]string{"这个日文词「の」是什么意思，在句子里怎么用，举几个例子说明一下"}, "", "Simplified Chinese"},
		{[]string{"用 React 寫一個 useDebounce hook，參數是 delay", "再加上 TypeScript 型別"}, "", "Traditional Chinese"},
		{[]string{"fix the sidebar flicker"}, "", ""},
		{[]string{"what does 猫 mean"}, "", ""},
		{nil, "", ""},
		// UI locale tiebreaker for shared Chinese characters.
		{[]string{"你好，今天工作如何"}, "zh-TW", "Traditional Chinese"},
		{[]string{"你好，今天工作如何"}, "zh_Hant_HK", "Traditional Chinese"},
		{[]string{"你好，今天工作如何"}, "zh", "Simplified Chinese"},
		{[]string{"你好，今天工作如何"}, "zh-CN", "Simplified Chinese"},
		{[]string{"你好，今天工作如何"}, "en", "Chinese"},
		// Explicit script in text wins over UI locale.
		{[]string{"幫我講解學習開機流程"}, "zh-CN", "Traditional Chinese"},
		{[]string{"请帮我讲解学习开机流程"}, "zh-TW", "Simplified Chinese"},
		// Non-Chinese messages are unaffected by Chinese UI locale.
		{[]string{"起動後の設定を確認してください"}, "zh-TW", "Japanese"},
		{[]string{"fix the sidebar flicker"}, "zh-TW", ""},
		{[]string{"what does 猫 mean"}, "zh-TW", ""},
	} {
		var got string
		if c.locale != "" {
			got = titleLanguage(c.texts, c.locale)
		} else {
			got = titleLanguage(c.texts)
		}
		if got != c.want {
			t.Errorf("titleLanguage(%q, %q) = %q, want %q", c.texts, c.locale, got, c.want)
		}
	}

	for _, c := range []struct {
		texts  []string
		locale string
		want   string
	}{
		{[]string{"幫我講解學習開機流程"}, "", "\n\nThe user writes in Traditional Chinese: write the title in Traditional Chinese (zh-TW)."},
		{[]string{"你好，今天天气怎么样"}, "", "\n\nThe user writes in Simplified Chinese: write the title in Simplified Chinese (zh-CN)."},
		{[]string{"你好，今天工作如何"}, "", "\n\nThe user writes in Chinese: write the title in Chinese."},
		{[]string{"你好，今天工作如何"}, "zh-TW", "\n\nThe user writes in Traditional Chinese: write the title in Traditional Chinese (zh-TW)."},
		{[]string{"カレーのレシピ"}, "", "\n\nThe user writes in Japanese: write the title in Japanese."},
		{[]string{"hello"}, "", ""},
	} {
		var got string
		if c.locale != "" {
			got = titleLanguageHint(c.texts, c.locale)
		} else {
			got = titleLanguageHint(c.texts)
		}
		if got != c.want {
			t.Errorf("titleLanguageHint(%q, %q) = %q, want %q", c.texts, c.locale, got, c.want)
		}
	}

	if !strings.Contains(titleInstructions, "Traditional Chinese (zh-TW)") || !strings.Contains(titleInstructions, "Simplified Chinese (zh-CN)") {
		t.Errorf("titleInstructions missing Chinese writing system guidance: %q", titleInstructions)
	}
}

func TestPrepareTitleLanguageHint(t *testing.T) {
	t.Setenv("ALMA_USER_DATA_DIR", t.TempDir())
	t.Setenv("ALMA_PLUGINS_DIR", t.TempDir())
	toolmodel.SetPluginsEmpty(func() bool { return true })
	t.Cleanup(func() { toolmodel.SetPluginsEmpty(nil) })

	db := routetest.DB(t, schema+`
CREATE TABLE providers (id TEXT PRIMARY KEY, name TEXT NOT NULL, type TEXT NOT NULL, models TEXT NOT NULL DEFAULT '[]',
 available_models TEXT NOT NULL DEFAULT '[]', api_key TEXT NOT NULL, base_url TEXT, api_version TEXT, is_response_api INTEGER,
 use_max_completion_tokens INTEGER, custom_headers TEXT, enabled INTEGER NOT NULL DEFAULT 1, acp_args TEXT,
 acp_mcp_server_ids TEXT, acp_model_mapping TEXT, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);`)
	exec(t, db, `INSERT INTO providers (id, name, type, api_key, base_url, created_at, updated_at) VALUES ('p1', 'P1', 'custom', 'k1', 'http://127.0.0.1:1/v1', 'c', 'u')`)
	exec(t, db, `INSERT OR REPLACE INTO app_settings (id, settings_data) VALUES ('default', ?)`,
		`{"toolModel":{"model":"p1:fast"},"general":{"language":"zh-TW"}}`)

	dbf := func() *sql.DB { return db }
	titles := &Titles{Gen: &toolgen.Service{DB: dbf, Net: &providers.Streamer{DB: dbf}}}
	userMsg := func(text string) any {
		v, err := jsonx.Parse([]byte(`{"id":"m1","role":"user","parts":[{"type":"text","text":"` + text + `"}]}`))
		if err != nil {
			t.Fatal(err)
		}
		return v
	}

	// Shared-character Chinese falls back to general.language ("zh-TW").
	job, err := titles.prepareTitle(t.Context(), db, "t-zh-shared", []any{userMsg("你好，今天工作如何")}, 0)
	if err != nil {
		t.Fatalf("prepareTitle shared Chinese: %v", err)
	}
	wantTrad := "\n\nThe user writes in Traditional Chinese: write the title in Traditional Chinese (zh-TW)."
	if !strings.HasSuffix(job.conversation, wantTrad) {
		t.Fatalf("shared Chinese with zh-TW UI locale: conversation = %q", job.conversation)
	}

	// Explicit Simplified Chinese overrides zh-TW UI locale.
	job, err = titles.prepareTitle(t.Context(), db, "t-zh-simp", []any{userMsg("请帮我讲解学习开机流程")}, 0)
	if err != nil {
		t.Fatalf("prepareTitle Simplified Chinese: %v", err)
	}
	wantSimp := "\n\nThe user writes in Simplified Chinese: write the title in Simplified Chinese (zh-CN)."
	if !strings.HasSuffix(job.conversation, wantSimp) {
		t.Fatalf("explicit Simplified with zh-TW UI locale: conversation = %q", job.conversation)
	}
}
