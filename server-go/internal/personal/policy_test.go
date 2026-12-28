package personal

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func parse(t *testing.T, s string) any {
	t.Helper()
	v, err := jsonx.Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestNormalizeSettings(t *testing.T) {
	if got := jsonx.MarshalString(NormalizeSettings(nil).JS()); got != `{"threadId":null,"reportResults":true,"proactive":true,"permissions":{"web":"allow","browser":"allow","files":"allow","send":"ask","spend":"ask"},"dailyBudgetUsd":5,"routing":{"email":true,"telegram":true,"notifications":false,"mutedApps":[],"ignoreFrom":[],"onlyFrom":[],"mutedChats":[],"autoHandle":true},"ackReaction":"👀"}` {
		t.Fatalf("defaults: %s", got)
	}
	s := NormalizeSettings(parse(t, `{"threadId":"t1","proactive":false,"permissions":{"send":"never","web":"bogus"},"dailyBudgetUsd":null,
		"routing":{"mutedApps":[" a ","a","",3,"b"],"ignoreFrom":[" 群A ","群a","",7],"onlyFrom":"Bob","mutedChats":[" com.tencent.xinWeChat:闲聊群 ","com.tencent.xinwechat:闲聊群","nocolon",":x","a:",5],"email":"yes"},"ackReaction":"  "}`))
	got := jsonx.MarshalString(s.JS())
	want := `{"threadId":"t1","reportResults":true,"proactive":false,"permissions":{"web":"allow","browser":"allow","files":"allow","send":"never","spend":"ask"},"dailyBudgetUsd":null,"routing":{"email":true,"telegram":true,"notifications":false,"mutedApps":["a","b"],"ignoreFrom":["群A"],"onlyFrom":[],"mutedChats":["com.tencent.xinwechat:闲聊群"],"autoHandle":true},"ackReaction":null}`
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	for in, want := range map[string]string{`"🎉"`: `"🎉"`, `"x"`: `"👀"`, `" 🎉"`: `"🎉"`, `null`: `null`, `3`: `"👀"`} {
		s := NormalizeSettings(parse(t, `{"ackReaction":`+in+`,"dailyBudgetUsd":-1}`))
		if g := jsonx.MarshalString(s.JS().Val("ackReaction")); g != want {
			t.Errorf("ack %s: %s", in, g)
		}
		if *s.DailyBudgetUsd != 5 {
			t.Errorf("negative budget kept")
		}
	}
}

func TestClassify(t *testing.T) {
	cases := []struct {
		name, tool, input, want string
	}{
		// Existing core cases
		{"alma telegram send", "Bash", `{"command":"alma telegram send hi"}`, "send"},
		{"alma browser click spend", "Bash", `{"command":"alma browser click 'Place order'"}`, "spend,browser"},
		{"alma browser open", "Bash", `{"command":"alma browser open x"}`, "browser"},
		{"ls", "Bash", `{"command":"ls"}`, ""},
		{"BrowserClick spend", "BrowserClick", `{"selector":"#checkout"}`, "spend,browser"},
		{"BrowserNavigate", "BrowserNavigate", `{"url":"checkout"}`, "browser"},
		{"Edit files", "Edit", `{}`, "files"},
		{"WebFetch web", "WebFetch", `{}`, "web"},

		// Quoted string literals (false positives)
		{"echo double quoted gh pr create", "Bash", `{"command":"echo \"mention gh pr create and alma email send\""}`, ""},
		{"echo single quoted mail -s", "Bash", `{"command":"echo 'run mail -s subject user@example.com'"}`, ""},
		{"printf quoted sendmail", "Bash", `{"command":"printf '%s\\n' \"sendmail bob@example.com\""}`, ""},
		{"git commit message", "Bash", `{"command":"git commit -m \"fix gh pr create false positive\""}`, ""},
		{"alma herdr new prompt", "Bash", `{"command":"alma herdr new --title \"t\" \"fix gh pr create approval\""}`, ""},
		{"alma email list query", "Bash", `{"command":"alma email list --query \"alma email send\""}`, ""},
		{"gh pr list search", "Bash", `{"command":"gh pr list --search \"gh pr create\""}`, ""},
		{"comment mention", "Bash", `{"command":"# example: gh pr create --title x\nls"}`, ""},
		{"which sendmail", "Bash", `{"command":"which sendmail"}`, ""},
		{"command -v sendmail", "Bash", `{"command":"command -v sendmail"}`, ""},
		{"single quoted cmd subst", "Bash", `{"command":"echo '$(gh pr create --title x)'"}`, ""},
		{"separate curl and echo webhook", "Bash", `{"command":"curl -s https://example.com; echo \"hooks.slack.com\""}`, ""},
		{"separate browser click and echo spend", "Bash", `{"command":"alma browser click '#ok'; echo \"Place order\""}`, "browser"},
		{"echo browser mention", "Bash", `{"command":"echo \"use alma browser open\""}`, ""},
		{"echo piped to cat", "Bash", `{"command":"echo \"gh pr create\" | cat"}`, ""},

		// Bash heredocs (false positives)
		{"heredoc single quoted to file", "Bash", `{"command":"cat <<'EOF' > /tmp/pr.md\ngh pr create --title test\nalma email send foo\nmail -s hi a@b\nEOF"}`, ""},
		{"heredoc double quoted delimiter", "Bash", `{"command":"cat <<\"EOF\" > /tmp/pr.md\n$(gh pr create)\nEOF"}`, ""},
		{"heredoc backslash delimiter", "Bash", `{"command":"cat <<\\EOF > /tmp/pr.md\n$(alma telegram send hi)\nEOF"}`, ""},
		{"heredoc indented dash", "Bash", `{"command":"cat <<-EOF > /tmp/pr.md\n\tgh pr create --title test\n\tEOF"}`, ""},
		{"heredoc unquoted plain text", "Bash", `{"command":"cat <<EOF > /tmp/pr.md\nmention gh pr create and hooks.slack.com\nEOF"}`, ""},
		{"heredoc browser and spend text", "Bash", `{"command":"cat <<'EOF' > /tmp/note.md\nalma browser click 'Place order'\nEOF"}`, ""},
		{"heredoc piped to tee", "Bash", `{"command":"cat <<'EOF' | tee /tmp/a.txt\ngh pr create --title x\nEOF"}`, ""},
		{"heredoc multiple on one line", "Bash", `{"command":"cat <<'A' > /tmp/a; cat <<'B' > /tmp/b\ngh pr create\nA\nalma telegram send\nB"}`, ""},
		{"heredoc CRLF", "Bash", `{"command":"cat <<'EOF' > /tmp/pr.md\r\ngh pr create --title x\r\nEOF\r\n"}`, ""},

		// PowerShell here-strings (false positives)
		{"ps single here-string Set-Content", "Bash", `{"command":"Set-Content -Path tmp.txt -Value @'\nmention gh pr create\nalma telegram send hi\nmail -s test a@b\n'@"}`, ""},
		{"ps double here-string markdown backticks", "Bash", `{"command":"@\"\nFixed false positive on ` + "`gh pr create`" + ` and ` + "`alma email send`" + `.\n\"@ | Set-Content -Path tmp.txt"}`, ""},
		{"ps single here-string dollar paren literal", "Bash", `{"command":"Set-Content -Path tmp.txt -Value @'\n$(gh pr create)\n'@"}`, ""},
		{"ps here-string variable without iex", "Bash", `{"command":"$s = @'\ngh pr create --title x\n'@\nSet-Content -Path tmp.txt -Value $s"}`, ""},
		{"ps here-string no space after equals", "Bash", `{"command":"$s=@'\ngh pr create --title x\n'@\nSet-Content -Path tmp.txt -Value $s"}`, ""},
		{"ps here-string no space after equals with iex", "Bash", `{"command":"$s=@'\ngh pr create --title x\n'@; iex $s"}`, "send"},
		{"ps double here-string CRLF", "Bash", `{"command":"@\"\r\ngh pr create\r\n\"@ | Out-File tmp.txt"}`, ""},
		{"ps Set-Content double quoted", "Bash", `{"command":"Set-Content -Path a.txt -Value \"mention gh pr create\""}`, ""},
		{"ps Write-Output piped to iex", "Bash", `{"command":"Write-Output \"gh pr create --title x\" | iex"}`, "send"},
		{"heredoc piped to grep", "Bash", `{"command":"cat <<'EOF' | grep foo\ngh pr create --title x\nEOF"}`, ""},
		{"quoted windows bash path", "Bash", `{"command":"\"C:\\Program Files\\Git\\bin\\bash.exe\" -c \"gh pr create --title x\""}`, "send"},
		{"timeout wrapper", "Bash", `{"command":"timeout 30 bash -c \"alma email send hi\""}`, "send"},
		{"nice wrapper", "Bash", `{"command":"nice -n 10 sendmail bob@example.com"}`, "send"},

		// Real send commands (must stay blocked)
		{"alma mail reply", "Bash", `{"command":"alma mail reply abc --body \"ok\""}`, "send"},
		{"alma email send", "Bash", `{"command":"alma email send --to a@b --subject \"hi\""}`, "send"},
		{"alma dm", "Bash", `{"command":"alma dm hi"}`, "send"},
		{"alma quoted subcommands", "Bash", `{"command":"alma \"telegram\" \"send\" \"hi\""}`, "send"},
		{"gh pr create", "Bash", `{"command":"gh pr create --title x"}`, "send"},
		{"gh issue comment", "Bash", `{"command":"gh issue comment 1 --body hi"}`, "send"},
		{"gh pr review", "Bash", `{"command":"gh pr review 1 --approve"}`, "send"},
		{"gh quoted subcommands", "Bash", `{"command":"gh \"pr\" \"create\" --title x"}`, "send"},
		{"sendmail", "Bash", `{"command":"/usr/sbin/sendmail -t < msg"}`, "send"},
		{"mutt", "Bash", `{"command":"mutt -s hi bob@example.com"}`, "send"},
		{"msmtp", "Bash", `{"command":"msmtp bob@example.com"}`, "send"},
		{"mail -s", "Bash", `{"command":"mail -s \"subject\" bob@example.com"}`, "send"},
		{"mail quoted -s", "Bash", `{"command":"mail \"-s\" \"subject\" bob@example.com"}`, "send"},
		{"osascript -e Messages send", "Bash", `{"command":"osascript -e 'tell application \"Messages\" to send \"hi\" to buddy \"x\"'"}`, "send"},
		{"osascript heredoc Messages send", "Bash", `{"command":"osascript <<'EOF'\ntell application \"Messages\" to send \"hi\"\nEOF"}`, "send"},
		{"osascript benign notification", "Bash", `{"command":"osascript -e 'display notification \"done\"'"}`, ""},
		{"curl slack webhook", "Bash", `{"command":"curl -X POST \"https://hooks.slack.com/services/T/B/X\" -d '{\"text\":\"hi\"}'"}`, "send"},
		{"curl telegram sendMessage", "Bash", `{"command":"curl -s 'https://api.telegram.org/bot123:abc/sendMessage' -d chat_id=1"}`, "send"},
		{"curl benign", "Bash", `{"command":"curl -s https://example.com"}`, ""},
		{"heredoc then real gh pr create", "Bash", `{"command":"cat <<'EOF' > /tmp/body.md\nhello\nEOF\ngh pr create --body-file /tmp/body.md"}`, "send"},
		{"heredoc quoted inside echo then real gh pr create", "Bash", `{"command":"echo \"cat <<'EOF'\"; gh pr create --title x"}`, "send"},
		{"heredoc unquoted command subst", "Bash", `{"command":"cat <<EOF > /tmp/out.txt\n$(gh pr create --title x)\nEOF"}`, "send"},
		{"heredoc unquoted backtick subst", "Bash", `{"command":"cat <<EOF > /tmp/out.txt\n` + "`alma telegram send hi`" + `\nEOF"}`, "send"},
		{"double quoted command subst", "Bash", `{"command":"echo \"$(gh pr create --title x)\""}`, "send"},
		{"double quoted backtick subst", "Bash", `{"command":"echo \"` + "`alma telegram send hi`" + `\""}`, "send"},
		{"heredoc fed to bash", "Bash", `{"command":"bash <<'EOF'\ngh pr create --title x\nEOF"}`, "send"},
		{"heredoc piped to sh", "Bash", `{"command":"cat <<'EOF' | sh -s\nalma telegram send hi\nEOF"}`, "send"},
		{"heredoc piped to bash echo only", "Bash", `{"command":"cat <<'EOF' | bash -s\necho \"gh pr create\"\nEOF"}`, ""},
		{"echo piped to bash", "Bash", `{"command":"echo \"gh pr create --title x\" | bash"}`, "send"},
		{"eval command subst heredoc", "Bash", `{"command":"eval \"$(cat <<'EOF'\ngh pr create --title x\nEOF\n)\""}`, "send"},
		{"eval quoted", "Bash", `{"command":"eval \"alma telegram send hi\""}`, "send"},
		{"eval safe echo", "Bash", `{"command":"eval \"echo \\\"gh pr create\\\"\""}`, ""},
		{"sh -c gh pr create", "Bash", `{"command":"sh -c \"gh pr create --title x\""}`, "send"},
		{"bash -lc alma email send", "Bash", `{"command":"bash -lc 'alma email send a@b'"}`, "send"},
		{"bash -c escaped quotes", "Bash", `{"command":"bash -c \"gh pr create --title \\\"hi\\\"\""}`, "send"},
		{"bash -c safe echo", "Bash", `{"command":"bash -c 'echo \"mention gh pr create\"'"}`, ""},
		{"sudo env bash -c", "Bash", `{"command":"sudo env FOO=1 bash -c \"gh pr create\""}`, "send"},
		{"powershell -Command gh pr create", "Bash", `{"command":"powershell -NoProfile -Command \"gh pr create --title x\""}`, "send"},
		{"pwsh -c alma telegram send", "Bash", `{"command":"pwsh -c 'alma telegram send hi'"}`, "send"},
		{"powershell -Command here-string", "Bash", `{"command":"powershell -Command @'\ngh pr create --title x\n'@"}`, "send"},
		{"powershell -Command Set-Content safe", "Bash", `{"command":"powershell -Command \"Set-Content -Path a.txt -Value 'gh pr create'\""}`, ""},
		{"ps double here-string cmd subst", "Bash", `{"command":"@\"\nresult: $(gh pr create --title x)\n\"@ | Set-Content tmp.txt"}`, "send"},
		{"ps here-string piped to Invoke-Expression", "Bash", `{"command":"@'\ngh pr create --title x\n'@ | Invoke-Expression"}`, "send"},
		{"ps here-string variable passed to iex", "Bash", `{"command":"$s = @'\ngh pr create --title x\n'@\niex $s"}`, "send"},
		{"cmd /c gh pr create", "Bash", `{"command":"cmd /c \"gh pr create --title x\""}`, "send"},
		{"cmd.exe /c safe echo", "Bash", `{"command":"cmd.exe /c \"echo gh pr create\""}`, ""},
		{"ssh remote gh pr create", "Bash", `{"command":"ssh user@host \"gh pr create --title x\""}`, "send"},
		{"ssh remote safe echo", "Bash", `{"command":"ssh user@host 'echo \"mention gh pr create\"'"}`, ""},
		{"powershell.exe nested block", "Bash", `{"command":"C:\\Windows\\System32\\WindowsPowerShell\\v1.0\\powershell.exe -Command \"& { alma telegram send hi }\""}`, "send"},
		{"bash -c browser click spend", "Bash", `{"command":"bash -c \"alma browser click 'Place order'\""}`, "spend,browser"},
		{"heredoc with parens inside eval subst", "Bash", `{"command":"eval \"$(cat <<'EOF'\n(note)\ngh pr create --title x\nEOF\n)\""}`, "send"},
	}
	for _, c := range cases {
		if got := strings.Join(ClassifyToolCall(c.tool, parse(t, c.input)), ","); got != c.want {
			t.Errorf("%s (%s %s): %q want %q", c.name, c.tool, c.input, got, c.want)
		}
	}
	mode, cat := Decide([]string{"browser", "send"}, DefaultSettings().Permissions)
	if mode != "ask" || cat != "send" {
		t.Fatal(mode, cat)
	}
}

func TestCodingCommandKind(t *testing.T) {
	cases := map[string]string{
		"git commit -m x":          "git",
		"git -C repo push":         "git",
		"git log":                  "",
		"git tag v1":               "git",
		"git tag -l":               "",
		"cd x && pnpm run build":   "build",
		"npm version patch":        "release",
		"xcodebuild -list":         "",
		"sudo xcodebuild test":     "build",
		"FOO=1 ./gradlew assemble": "build",
		"gh pr create":             "release",
		`alma herdr new "then git commit and push"`: "",
		"cat <<EOF\ngit push\nEOF\nls":              "",
		"cat <<'X'\nbody\n X\ngo build ./...":       "build",
		"git checkout -b feat":                      "git",
		"echo $(git push)":                          "git",
	}
	for in, want := range cases {
		if got := CodingCommandKind(in); got != want {
			t.Errorf("%q: %q want %q", in, got, want)
		}
	}
	txt := CodingWorkBlockText("\n  git push origin main\nmore", "git")
	if !strings.HasPrefix(txt, "[Blocked: coding work goes to herdr] `git push origin main` is a git write.") || !strings.HasSuffix(txt, "`ALMA_USER_SAID_DIRECT=1`.") {
		t.Fatal(txt)
	}
}

func TestTextHelpers(t *testing.T) {
	if got := Clip("abcdef", 4); got != "abc…" {
		t.Fatal(got)
	}
	if got := Clip("ab  cdef", 4); got != "ab…" {
		t.Fatal(got)
	}
	if got := Clip("😀😀😀", 5); got != "😀😀…" { // UTF-16 units, as JS counts
		t.Fatal(got)
	}
	if got := EscapeMarkdown("# a*b_[c]"); got != `\# a\*b\_\[c\]` {
		t.Fatal(got)
	}
	if got := EscapeMarkdown("1. x"); got != `1\. x` {
		t.Fatal(got)
	}
	if got := SummarizeToolCall("Bash", parse(t, `{"command":"\n  ls   -la\nmore"}`)); got != "ls -la" {
		t.Fatal(got)
	}
	if got := DescribeToolCall("Bash", parse(t, `{"command":"ls","description":"List"}`)); got != "List: ls" {
		t.Fatal(got)
	}
	if got := DescribeToolCall("Edit", parse(t, `{"a":1}`)); got != `Edit {"a":1}` {
		t.Fatal(got)
	}
	if got := ConclusionOf("# Title\n\nThe  answer\nis 42.\n\nMore", 360); got != "The answer is 42." {
		t.Fatal(got)
	}
	if got := NormalizeSubject("Re: FWD[2]: 回复： Hello   World"); got != "hello world" {
		t.Fatal(got)
	}
	if got := InboundKey(InboundMessage{Source: "email", From: "A@B", Subject: "Re: Hi"}); got != "email:a@b:hi" {
		t.Fatal(got)
	}
	for in, want := range map[string]bool{"": true, "  (no output) ": true, "Done (无输出)。": true, "HEARTBEAT_OK": true, "all good HEARTBEAT_OK ": true, "Found 3 things": false, "(no output京)": true, "(no output dying)": true, "（无输出 ok）": true, "The linter is clean (no output from eslint)": false} {
		if IsQuietRunReply(in) != want {
			t.Errorf("quiet %q", in)
		}
	}
	if Round(0.123456) != 0.1235 || Round(1.00005) != 1.0001 {
		t.Fatal(Round(0.123456), Round(1.00005))
	}
}

func TestTriage(t *testing.T) {
	cands := []TriageCandidate{{ID: "t1", Title: "x"}}
	d, ok := ParseTriage("sure: {\"action\":\"existing_thread\",\"threadId\":\"nope\",\"interrupt\":true,\"title\":\" T \",\"summary\":\"s\"}", cands, true)
	if !ok || d.Action != "new_thread" || d.ThreadID != "" || !d.Interrupt || d.Title != "T" {
		t.Fatalf("%+v", d)
	}
	d, _ = ParseTriage(`{"action":"existing_thread","threadId":"t1"}`, cands, false)
	if d.Action != "notify" {
		t.Fatalf("%+v", d)
	}
	if _, ok := ParseTriage("no json", cands, true); ok {
		t.Fatal("parsed")
	}
	if d := FallbackTriage(InboundMessage{Source: "email", From: "noreply@x", Text: "hi"}); d.Action != "ignore" || d.Reason != "looks automated" {
		t.Fatalf("%+v", d)
	}
	if d := FallbackTriage(InboundMessage{Source: "email", From: "bob@x", Text: ""}); d.Action != "notify" || d.Summary != "New message" {
		t.Fatalf("%+v", d)
	}
}

// reportOf (electron/personal/personalAgent.test.ts).
func TestReportOf(t *testing.T) {
	text := "# 结论\n\n判断：可以做。\n\n目前卡住：缺少项目目录，还没派发。\n\n需要你提供项目目录。"
	if got := ReportOf(text, 1500); got != "判断：可以做。\n\n目前卡住：缺少项目目录，还没派发。\n\n需要你提供项目目录。" {
		t.Fatalf("%q", got)
	}
	if ReportOf("", 1500) != "" || ReportOf(" \r\n ", 1500) != "" {
		t.Fatal("empty")
	}
	u16 := func(s string) int { return len(utf16.Encode([]rune(s))) }
	var paras []string
	for n := 1; n <= 8; n++ {
		paras = append(paras, fmt.Sprintf("Paragraph %d ", n)+strings.TrimSpace(strings.Repeat("word ", 60))+".")
	}
	r := ReportOf(strings.Join(paras, "\n\n"), 1500)
	if u16(r) > 1500 || !strings.HasSuffix(r, "\n\n…") || !strings.HasPrefix(r, "Paragraph 1 ") || strings.Contains(r, "Paragraph 8") {
		t.Fatalf("%q", r)
	}
	s := ReportOf(strings.TrimSpace(strings.Repeat("This is a sentence. ", 100)), 500)
	if u16(s) > 500 || !strings.HasSuffix(s, "sentence. …") {
		t.Fatalf("%q", s)
	}
	if got := ReportOf(strings.Repeat("x", 2000), 100); u16(got) != 100 {
		t.Fatal(u16(got))
	}
	// CJK stops end a sentence with no space after them.
	if got := ReportOf(strings.Repeat("一句话。", 50), 100); got != strings.Repeat("一句话。", 24)+" …" {
		t.Fatalf("%q", got)
	}
	// Headings only: kept as they are.
	if got := ReportOf("# A\n\n---", 1500); got != "# A\n\n---" {
		t.Fatalf("%q", got)
	}
}
