package herdr

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/router"
)

// G314: kind=mentions, codex's "$" skills (listCodexSkills), in codex's
// order with the first of a name kept; a temp home, CODEX_HOME and project.
func TestG314CodexMentions(t *testing.T) {
	home, codexHome, top := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", codexHome)
	etc := t.TempDir()
	old := etcCodexSkills
	etcCodexSkills = etc
	t.Cleanup(func() { etcCodexSkills = old })

	if err := os.MkdirAll(filepath.Join(top, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	proj := filepath.Join(top, "pkg", "app")
	write(t, filepath.Join(proj, ".codex/skills/deploy/SKILL.md"), "---\nname: deploy\ndescription: Ship it\n---\n")
	write(t, filepath.Join(proj, ".agents/skills/lint/SKILL.md"), "---\ndescription: Lint the code\n---\n")
	write(t, filepath.Join(proj, ".codex/skills/.hidden/SKILL.md"), "Hidden")
	write(t, filepath.Join(proj, ".codex/skills/nofile/README.md"), "No SKILL.md")
	write(t, filepath.Join(top, ".codex/skills/top/SKILL.md"), "---\nname: top-skill\ndescription: From the top\n---\n")
	write(t, filepath.Join(top, ".agents/skills/odd/SKILL.md"), "---\nname: odd name\ndescription: Odd\n---\n")
	write(t, filepath.Join(filepath.Dir(top), ".codex/skills/above/SKILL.md"), "Above the repository")
	write(t, filepath.Join(codexHome, "skills/deploy/SKILL.md"), "---\nname: deploy\ndescription: User deploy\n---\n")
	write(t, filepath.Join(codexHome, "skills/mine/SKILL.md"), "Mine")
	write(t, filepath.Join(home, ".codex/skills/ignored/SKILL.md"), "CODEX_HOME wins")
	write(t, filepath.Join(home, ".agents/skills/shared/SKILL.md"), "Shared")
	write(t, filepath.Join(codexHome, "skills/.system/plan/SKILL.md"), "---\nname: plan\ndescription: Bundled\n---\n")
	write(t, filepath.Join(etc, "machine/SKILL.md"), "Machine")
	write(t, filepath.Join(home, ".codex/prompts/p.md"), "a prompt is no mention")

	s := &Service{PaneCwd: func(_ context.Context, pane string) (string, bool, error) {
		if pane == "p1" {
			return proj, true, nil
		}
		return "", true, nil
	}}
	reg := router.New("")
	s.Register(reg)
	get := func(target string) string {
		t.Helper()
		w := want(t, reg, "GET", target, "", "", 200)
		return strings.TrimSpace(w.Body.String())
	}
	machine := `,{"name":"machine","description":"Machine","source":"skill"}`
	if filepath.Separator == '\\' {
		machine = ""
	}
	if got := get("/api/herdr/commands?agent=codex&pane=p1&kind=mentions"); got != `{"commands":[`+
		`{"name":"deploy","description":"Ship it","source":"skill"},`+
		`{"name":"lint","description":"Lint the code","source":"skill"},`+
		`{"name":"top-skill","description":"From the top","source":"skill"},`+
		`{"name":"odd","description":"Odd","source":"skill"},`+
		`{"name":"mine","description":"Mine","source":"skill"},`+
		`{"name":"shared","description":"Shared","source":"skill"},`+
		`{"name":"plan","description":"Bundled","source":"skill"}`+machine+`]}` {
		t.Fatal(got)
	}
	// No pane: no project, the user's and the machine's only.
	if got := get("/api/herdr/commands?agent=codex&kind=mentions"); got != `{"commands":[`+
		`{"name":"deploy","description":"User deploy","source":"skill"},`+
		`{"name":"mine","description":"Mine","source":"skill"},`+
		`{"name":"shared","description":"Shared","source":"skill"},`+
		`{"name":"plan","description":"Bundled","source":"skill"}`+machine+`]}` {
		t.Fatal(got)
	}
	// Another agent's mentions: none (Claude Code's are its subagents,
	// G_ATAGENT); an unknown agent's: none.
	for _, target := range []string{"/api/herdr/commands?agent=pi&pane=p1&kind=mentions", "/api/herdr/commands?agent=x&kind=mentions"} {
		if got := get(target); got != `{"commands":[]}` {
			t.Fatalf("%s: %s", target, got)
		}
	}
	// Any other kind is the "/" list: CODEX_HOME's prompts, none.
	if got := get("/api/herdr/commands?agent=codex&kind=other"); got != `{"commands":[]}` {
		t.Fatal(got)
	}
	t.Setenv("CODEX_HOME", "")
	if got := get("/api/herdr/commands?agent=codex&kind=other"); got != `{"commands":[{"name":"prompts:p","description":"a prompt is no mention","source":"prompt"}]}` {
		t.Fatal(got)
	}
	// Without CODEX_HOME, ~/.codex is codex's home.
	if got := get("/api/herdr/commands?agent=codex&kind=mentions"); !strings.HasPrefix(got, `{"commands":[{"name":"ignored","description":"CODEX_HOME wins","source":"skill"},`) {
		t.Fatal(got)
	}
	// An array kind is Node's to word: left to it.
	if _, err := do(t, reg, "GET", "/api/herdr/commands?agent=codex&kind[a]=1", "", ""); err == nil {
		t.Fatal("kind[a] answered")
	}
}

// TestG314CodexNestedSpecialPluginsAndDisabled verifies issue #590 parity:
// recursive nested skills, special-character skill names, enabled plugin
// skills, and [[skills.config]] / [skills.bundled] filtering.
func TestG314CodexNestedSpecialPluginsAndDisabled(t *testing.T) {
	home, codexHome, repo := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", codexHome)
	oldEtc := etcCodexSkills
	etcCodexSkills = t.TempDir()
	t.Cleanup(func() { etcCodexSkills = oldEtc })

	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(repo, ".agents/skills/control/SKILL.md"), "---\nname: \"control\"\ndescription: Sample skill\n---\nSay hello.\n")
	write(t, filepath.Join(repo, ".agents/skills/demo[one]/SKILL.md"), "---\nname: \"demo[one]\"\ndescription: Sample skill\n---\nSay hello.\n")
	write(t, filepath.Join(repo, ".agents/skills/group/sub/inner/SKILL.md"), "---\nname: \"inner\"\ndescription: Nested skill\n---\nSay hello.\n")
	write(t, filepath.Join(repo, ".agents/skills/bracket-dir/SKILL.md"), "---\nname: \"alt[two]\"\ndescription: Alt bracket\n---\n")
	write(t, filepath.Join(repo, ".agents/skills/a/b/c/d/e/f/too-deep/SKILL.md"), "---\nname: too-deep\ndescription: Too deep\n---\n")
	write(t, filepath.Join(repo, ".agents/skills/.hidden/secret/SKILL.md"), "---\nname: secret\ndescription: Hidden\n---\n")

	disabledRepoFile := filepath.Join(repo, ".agents/skills/off-by-path/SKILL.md")
	write(t, disabledRepoFile, "---\nname: shadowed\ndescription: Repo disabled\n---\n")
	write(t, filepath.Join(codexHome, "skills/off-by-path/SKILL.md"), "---\nname: shadowed\ndescription: User fallback\n---\n")
	write(t, filepath.Join(repo, ".agents/skills/off-by-name/SKILL.md"), "---\nname: off-by-name\ndescription: Disabled by name\n---\n")
	reenabledFile := filepath.Join(repo, ".agents/skills/reenabled/SKILL.md")
	write(t, reenabledFile, "---\nname: reenabled\ndescription: Reenabled later\n---\n")

	legacyBase := filepath.Join(codexHome, "plugins/cache/mkt/pack")
	write(t, filepath.Join(legacyBase, "1.2.0/.codex-plugin/plugin.json"), `{"name":"pack"}`)
	write(t, filepath.Join(legacyBase, "1.2.0/skills/old/SKILL.md"), "---\nname: old\ndescription: Old version\n---\n")
	write(t, filepath.Join(legacyBase, "1.10.0/.codex-plugin/plugin.json"), `{"name":"pack-ns","skills":"./custom-skills"}`)
	write(t, filepath.Join(legacyBase, "1.10.0/custom-skills/nested/search/SKILL.md"), "---\nname: search\ndescription: Plugin search\n---\n")
	write(t, filepath.Join(legacyBase, "1.10.0/custom-skills/muted/SKILL.md"), "---\nname: muted\ndescription: Muted plugin skill\n---\n")
	write(t, filepath.Join(legacyBase, "1.10.0/.codex-plugin/migrated-command-skills/cmd/SKILL.md"), "---\nname: cmd\ndescription: Migrated\n---\n")

	agentBase := filepath.Join(codexHome, "plugins/cache/mkt/portable")
	write(t, filepath.Join(agentBase, "local/plugin.json"), `{"$schema":"https://agent-plugins.org/schemas/1.0.0/plugin.schema.json","name":"portable"}`)
	write(t, filepath.Join(agentBase, "local/skills/direct/SKILL.md"), "---\nname: direct\ndescription: Direct skill\n---\n")
	write(t, filepath.Join(agentBase, "local/skills/nested/deep/SKILL.md"), "---\nname: deep\ndescription: Skipped\n---\n")

	offPlugin := filepath.Join(codexHome, "plugins/cache/mkt/off-plugin/1.0.0")
	write(t, filepath.Join(offPlugin, ".codex-plugin/plugin.json"), `{"name":"off-plugin"}`)
	write(t, filepath.Join(offPlugin, "skills/nope/SKILL.md"), "---\nname: nope\ndescription: Disabled plugin\n---\n")
	unconfigured := filepath.Join(codexHome, "plugins/cache/mkt/unconfigured/1.0.0")
	write(t, filepath.Join(unconfigured, ".codex-plugin/plugin.json"), `{"name":"unconfigured"}`)
	write(t, filepath.Join(unconfigured, "skills/orphan/SKILL.md"), "---\nname: orphan\ndescription: Not in config\n---\n")

	write(t, filepath.Join(codexHome, "skills/.system/bundled-one/SKILL.md"), "---\nname: bundled-one\ndescription: Bundled\n---\n")

	quote := func(s string) string { return `"` + strings.ReplaceAll(s, `\`, `\\`) + `"` }
	cfgToml := strings.Join([]string{
		`[plugins."pack@mkt"]`,
		`enabled = true`,
		``,
		`[plugins."portable@mkt"]`,
		`enabled = true`,
		``,
		`[plugins."off-plugin@mkt"]`,
		`enabled = false`,
		``,
		`[[skills.config]]`,
		`path = ` + quote(disabledRepoFile),
		`enabled = false`,
		``,
		`[[skills.config]]`,
		`name = "off-by-name"`,
		`enabled = false`,
		``,
		`[[skills.config]]`,
		`name = "pack-ns:muted"`,
		`enabled = false`,
		``,
		`[[skills.config]]`,
		`name = "reenabled"`,
		`enabled = false`,
		``,
		`[[skills.config]]`,
		`path = ` + quote(reenabledFile),
		`enabled = true`,
	}, "\n")
	write(t, filepath.Join(codexHome, "config.toml"), cfgToml)

	s := &Service{PaneCwd: func(_ context.Context, pane string) (string, bool, error) {
		if pane == "p1" {
			return repo, true, nil
		}
		return "", true, nil
	}}
	reg := router.New("")
	s.Register(reg)
	get := func(target string) string {
		t.Helper()
		w := want(t, reg, "GET", target, "", "", 200)
		return strings.TrimSpace(w.Body.String())
	}

	got := get("/api/herdr/commands?agent=codex&pane=p1&kind=mentions")
	wantJSON := `{"commands":[` +
		`{"name":"alt[two]","description":"Alt bracket","source":"skill"},` +
		`{"name":"control","description":"Sample skill","source":"skill"},` +
		`{"name":"demo[one]","description":"Sample skill","source":"skill"},` +
		`{"name":"inner","description":"Nested skill","source":"skill"},` +
		`{"name":"reenabled","description":"Reenabled later","source":"skill"},` +
		`{"name":"shadowed","description":"User fallback","source":"skill"},` +
		`{"name":"pack-ns:search","description":"Plugin search","source":"skill"},` +
		`{"name":"pack-ns:cmd","description":"Migrated","source":"skill"},` +
		`{"name":"portable:direct","description":"Direct skill","source":"skill"},` +
		`{"name":"bundled-one","description":"Bundled","source":"skill"}]}`
	if got != wantJSON {
		t.Fatalf("got:\n%s\nwant:\n%s", got, wantJSON)
	}

	write(t, filepath.Join(codexHome, "config.toml"), cfgToml+"\n\n[skills.bundled]\nenabled = false\n")
	gotNoBundled := get("/api/herdr/commands?agent=codex&pane=p1&kind=mentions")
	if strings.Contains(gotNoBundled, "bundled-one") {
		t.Fatalf("bundled-one should be omitted when skills.bundled.enabled=false: %s", gotNoBundled)
	}
}
