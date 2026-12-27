package herdr

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

const (
	maxCodexSkillDepth      = 6
	maxCodexSkillDirs       = 2000
	agentPluginSchemaPrefix = "https://agent-plugins.org/schemas/"
)

var (
	legacyCodexPluginManifests = []string{
		filepath.Join(".codex-plugin", "plugin.json"),
		filepath.Join(".claude-plugin", "plugin.json"),
		filepath.Join(".cursor-plugin", "plugin.json"),
	}
	reCodexPluginVersion = lazyre.New(`^[A-Za-z0-9._+-]+$`)
	reCodexPluginSegment = lazyre.New(`^[A-Za-z0-9._-]+$`)
	reCodexSemver        = lazyre.New(`^(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?$`)
	reCodexWSLShare      = lazyre.New(`(?i)^([\\/]{2}(?:wsl\.localhost|wsl\$)[\\/][^\\/]+)`)
)

// isCodexSkillName reports whether name is a non-empty single-token Codex
// skill name (no whitespace or control characters).
func isCodexSkillName(name string) bool {
	if name == "" || !utf8.ValidString(name) {
		return false
	}
	for _, r := range name {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func isRegularFile(file string) bool {
	st, err := os.Stat(file)
	return err == nil && !st.IsDir()
}

func isRegularNonSymlinkFile(file string) bool {
	st, err := os.Lstat(file)
	return err == nil && st.Mode().IsRegular()
}

func isRealDirectory(dir string) bool {
	st, err := os.Lstat(dir)
	return err == nil && st.IsDir() && st.Mode()&os.ModeSymlink == 0
}

func canonicalCodexPath(p string) string {
	resolved, err := filepath.Abs(p)
	if err != nil {
		resolved = filepath.Clean(p)
	}
	if real, err := filepath.EvalSymlinks(resolved); err == nil {
		resolved = real
	}
	if runtime.GOOS == "windows" {
		return strings.ToLower(resolved)
	}
	return resolved
}

func codexWSLShareOf(p string) string {
	if p == "" {
		return ""
	}
	m := reCodexWSLShare.FindStringSubmatch(p)
	if m == nil {
		return ""
	}
	return m[1]
}

// codexSkillFiles recursively discovers SKILL.md files under root (up to
// maxCodexSkillDepth levels), or direct children only for Agent Plugins and
// bundled .system layouts.
func codexSkillFiles(root string, directChildren bool) ([]namedFile, bool) {
	st, err := os.Stat(root)
	if err != nil || !st.IsDir() {
		return nil, true
	}
	var out []namedFile
	visited := map[string]bool{}
	dirsVisited := 0
	ok := true

	var visit func(dir string, depth int)
	visit = func(dir string, depth int) {
		if dirsVisited >= maxCodexSkillDirs {
			return
		}
		real := canonicalCodexPath(dir)
		if visited[real] {
			return
		}
		visited[real] = true
		dirsVisited++

		if !directChildren {
			here := filepath.Join(dir, "SKILL.md")
			if isRegularFile(here) {
				base := filepath.Base(dir)
				if !utf8.ValidString(base) {
					ok = false
				} else {
					out = append(out, namedFile{base, here})
				}
			}
		}
		maxD := maxCodexSkillDepth
		if directChildren {
			maxD = 1
		}
		if depth >= maxD {
			return
		}

		for _, e := range listCommandDir(dir) {
			n := e.Name()
			if strings.HasPrefix(n, ".") || !entryIsDir(dir, e) {
				continue
			}
			if !utf8.ValidString(n) {
				ok = false
				continue
			}
			child := filepath.Join(dir, n)
			if directChildren {
				f := filepath.Join(child, "SKILL.md")
				if isRegularFile(f) {
					out = append(out, namedFile{n, f})
				}
			} else {
				visit(child, depth+1)
			}
		}
	}

	visit(root, 0)
	return out, ok
}

type codexSkillRule struct {
	isPath  bool
	value   string
	enabled bool
}

type codexSkillsConfig struct {
	bundledEnabled bool
	rules          []codexSkillRule
	enabledPlugins []string
}

func stripTomlComment(line string) string {
	var quote byte
	esc := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if esc {
			esc = false
			continue
		}
		if quote == '"' && ch == '\\' {
			esc = true
			continue
		}
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			continue
		}
		if ch == '#' {
			return strings.TrimSpace(line[:i])
		}
	}
	return strings.TrimSpace(line)
}

func parseTomlStringValue(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if len(raw) < 2 {
		return "", false
	}
	if strings.HasPrefix(raw, `"""`) || strings.HasPrefix(raw, `'''`) {
		return "", false
	}
	if raw[0] == '\'' && raw[len(raw)-1] == '\'' {
		body := raw[1 : len(raw)-1]
		if strings.ContainsRune(body, '\'') {
			return "", false
		}
		return body, true
	}
	if raw[0] != '"' || raw[len(raw)-1] != '"' {
		return "", false
	}
	var sb strings.Builder
	for i := 1; i < len(raw)-1; i++ {
		ch := raw[i]
		if ch == '"' {
			return "", false
		}
		if ch != '\\' {
			sb.WriteByte(ch)
			continue
		}
		if i+1 >= len(raw)-1 {
			return "", false
		}
		i++
		switch raw[i] {
		case '"', '\\':
			sb.WriteByte(raw[i])
		case 'b':
			sb.WriteByte('\b')
		case 'f':
			sb.WriteByte('\f')
		case 'n':
			sb.WriteByte('\n')
		case 'r':
			sb.WriteByte('\r')
		case 't':
			sb.WriteByte('\t')
		case 'u':
			if i+4 >= len(raw)-1 {
				return "", false
			}
			v, err := strconv.ParseUint(raw[i+1:i+5], 16, 32)
			if err != nil {
				return "", false
			}
			sb.WriteRune(rune(v))
			i += 4
		case 'U':
			if i+8 >= len(raw)-1 {
				return "", false
			}
			v, err := strconv.ParseUint(raw[i+1:i+9], 16, 32)
			if err != nil {
				return "", false
			}
			sb.WriteRune(rune(v))
			i += 8
		default:
			return "", false
		}
	}
	return sb.String(), true
}

func splitTopLevel(s string, sep byte) []string {
	var parts []string
	var quote byte
	esc := false
	depth := 0
	start := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if esc {
			esc = false
			continue
		}
		if quote == '"' && ch == '\\' {
			esc = true
			continue
		}
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '"', '\'':
			quote = ch
		case '{', '[':
			depth++
		case '}', ']':
			if depth > 0 {
				depth--
			}
		default:
			if ch == sep && depth == 0 {
				parts = append(parts, strings.TrimSpace(s[start:i]))
				start = i + 1
			}
		}
	}
	parts = append(parts, strings.TrimSpace(s[start:]))
	return parts
}

func splitTomlKeyValue(expr string) (keyParts []string, val string, ok bool) {
	var quote byte
	esc := false
	eq := -1
	for i := 0; i < len(expr); i++ {
		ch := expr[i]
		if esc {
			esc = false
			continue
		}
		if quote == '"' && ch == '\\' {
			esc = true
			continue
		}
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			continue
		}
		if ch == '=' {
			eq = i
			break
		}
	}
	if eq <= 0 {
		return nil, "", false
	}
	return splitTomlTable(strings.TrimSpace(expr[:eq])), strings.TrimSpace(expr[eq+1:]), true
}

type rawCodexSkillRule struct {
	path       string
	name       string
	hasEnabled bool
	enabled    bool
}

func parseInlineTable(raw string) (map[string]string, bool) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, "{") || !strings.HasSuffix(raw, "}") {
		return nil, false
	}
	inner := strings.TrimSpace(raw[1 : len(raw)-1])
	out := map[string]string{}
	if inner == "" {
		return out, true
	}
	for _, entry := range splitTopLevel(inner, ',') {
		if entry == "" {
			continue
		}
		kp, v, ok := splitTomlKeyValue(entry)
		if !ok || len(kp) != 1 {
			return nil, false
		}
		out[kp[0]] = v
	}
	return out, true
}

func parseCodexSkillsConfig(codexHome, wslShare string) (codexSkillsConfig, bool) {
	cfg := codexSkillsConfig{bundledEnabled: true}
	rawBytes, err := os.ReadFile(filepath.Join(codexHome, "config.toml"))
	if err != nil {
		return cfg, true
	}

	type sectionKind int
	const (
		secRoot sectionKind = iota
		secOther
		secSkills
		secSkillsBundled
		secSkillsConfig
		secPlugins
		secPluginEntry
	)

	var rawRules []rawCodexSkillRule
	plugins := map[string]bool{}
	sec := secRoot
	curPlugin := ""

	addRawRule := func(tbl map[string]string) bool {
		var r rawCodexSkillRule
		if pv, ok := tbl["path"]; ok {
			s, ok := parseTomlStringValue(pv)
			if !ok {
				return false
			}
			r.path = s
		}
		if nv, ok := tbl["name"]; ok {
			s, ok := parseTomlStringValue(nv)
			if !ok {
				return false
			}
			r.name = s
		}
		if ev, ok := tbl["enabled"]; ok {
			if ev == "true" || ev == "false" {
				r.hasEnabled = true
				r.enabled = ev == "true"
			} else {
				return false
			}
		}
		rawRules = append(rawRules, r)
		return true
	}

	for _, rawLine := range reLineSplit.Split(string(rawBytes), -1) {
		line := stripTomlComment(rawLine)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[[") {
			if !strings.HasSuffix(line, "]]") {
				return cfg, false
			}
			parts := splitTomlTable(strings.TrimSpace(line[2 : len(line)-2]))
			if len(parts) == 2 && parts[0] == "skills" && parts[1] == "config" {
				sec = secSkillsConfig
				rawRules = append(rawRules, rawCodexSkillRule{})
			} else {
				sec = secOther
			}
			curPlugin = ""
			continue
		}
		if strings.HasPrefix(line, "[") {
			if !strings.HasSuffix(line, "]") {
				return cfg, false
			}
			parts := splitTomlTable(strings.TrimSpace(line[1 : len(line)-1]))
			curPlugin = ""
			switch {
			case len(parts) == 1 && parts[0] == "skills":
				sec = secSkills
			case len(parts) == 2 && parts[0] == "skills" && parts[1] == "bundled":
				sec = secSkillsBundled
			case len(parts) == 1 && parts[0] == "plugins":
				sec = secPlugins
			case len(parts) >= 2 && parts[0] == "plugins":
				if _, exists := plugins[parts[1]]; !exists {
					plugins[parts[1]] = true
				}
				if len(parts) == 2 {
					sec = secPluginEntry
					curPlugin = parts[1]
				} else {
					sec = secOther
				}
			default:
				sec = secOther
			}
			continue
		}
		if sec == secOther {
			continue
		}
		if strings.Contains(line, `"""`) || strings.Contains(line, `'''`) {
			return cfg, false
		}
		kp, val, ok := splitTomlKeyValue(line)
		if !ok {
			return cfg, false
		}
		switch sec {
		case secRoot:
			if len(kp) >= 2 && kp[0] == "skills" {
				if len(kp) == 3 && kp[1] == "bundled" && kp[2] == "enabled" && (val == "true" || val == "false") {
					cfg.bundledEnabled = val == "true"
				} else if len(kp) == 2 && kp[1] == "bundled" && strings.HasPrefix(val, "{") {
					tbl, ok := parseInlineTable(val)
					if !ok {
						return cfg, false
					}
					if ev, has := tbl["enabled"]; has && (ev == "true" || ev == "false") {
						cfg.bundledEnabled = ev == "true"
					}
				} else if len(kp) == 2 && kp[1] == "config" {
					if !strings.HasPrefix(val, "[") || !strings.HasSuffix(val, "]") {
						return cfg, false
					}
					inner := strings.TrimSpace(val[1 : len(val)-1])
					if inner != "" {
						for _, item := range splitTopLevel(inner, ',') {
							if item == "" {
								continue
							}
							tbl, ok := parseInlineTable(item)
							if !ok || !addRawRule(tbl) {
								return cfg, false
							}
						}
					}
				}
			} else if len(kp) >= 2 && kp[0] == "plugins" {
				if len(kp) == 3 && kp[2] == "enabled" && (val == "true" || val == "false") {
					plugins[kp[1]] = val == "true"
				} else if len(kp) == 2 && strings.HasPrefix(val, "{") {
					tbl, ok := parseInlineTable(val)
					if !ok {
						return cfg, false
					}
					enabled := true
					if ev, has := tbl["enabled"]; has {
						if ev != "true" && ev != "false" {
							return cfg, false
						}
						enabled = ev == "true"
					}
					plugins[kp[1]] = enabled
				} else if _, exists := plugins[kp[1]]; !exists {
					plugins[kp[1]] = true
				}
			}
		case secSkillsBundled:
			if len(kp) == 1 && kp[0] == "enabled" && (val == "true" || val == "false") {
				cfg.bundledEnabled = val == "true"
			}
		case secSkills:
			if len(kp) == 2 && kp[0] == "bundled" && kp[1] == "enabled" && (val == "true" || val == "false") {
				cfg.bundledEnabled = val == "true"
			} else if len(kp) == 1 && kp[0] == "bundled" && strings.HasPrefix(val, "{") {
				tbl, ok := parseInlineTable(val)
				if !ok {
					return cfg, false
				}
				if ev, has := tbl["enabled"]; has && (ev == "true" || ev == "false") {
					cfg.bundledEnabled = ev == "true"
				}
			} else if len(kp) == 1 && kp[0] == "config" {
				if !strings.HasPrefix(val, "[") || !strings.HasSuffix(val, "]") {
					return cfg, false
				}
				inner := strings.TrimSpace(val[1 : len(val)-1])
				if inner != "" {
					for _, item := range splitTopLevel(inner, ',') {
						if item == "" {
							continue
						}
						tbl, ok := parseInlineTable(item)
						if !ok || !addRawRule(tbl) {
							return cfg, false
						}
					}
				}
			}
		case secSkillsConfig:
			if len(rawRules) == 0 || len(kp) != 1 {
				continue
			}
			cur := &rawRules[len(rawRules)-1]
			switch kp[0] {
			case "path":
				s, ok := parseTomlStringValue(val)
				if !ok {
					return cfg, false
				}
				cur.path = s
			case "name":
				s, ok := parseTomlStringValue(val)
				if !ok {
					return cfg, false
				}
				cur.name = s
			case "enabled":
				if val == "true" || val == "false" {
					cur.hasEnabled = true
					cur.enabled = val == "true"
				} else {
					return cfg, false
				}
			}
		case secPlugins:
			if len(kp) == 2 && kp[1] == "enabled" && (val == "true" || val == "false") {
				plugins[kp[0]] = val == "true"
			} else if len(kp) == 1 && strings.HasPrefix(val, "{") {
				tbl, ok := parseInlineTable(val)
				if !ok {
					return cfg, false
				}
				enabled := true
				if ev, has := tbl["enabled"]; has {
					if ev != "true" && ev != "false" {
						return cfg, false
					}
					enabled = ev == "true"
				}
				plugins[kp[0]] = enabled
			}
		case secPluginEntry:
			if len(kp) == 1 && kp[0] == "enabled" && (val == "true" || val == "false") {
				plugins[curPlugin] = val == "true"
			}
		}
	}

	for _, r := range rawRules {
		if !r.hasEnabled {
			continue
		}
		rp := strings.TrimSpace(r.path)
		rn := strings.TrimSpace(r.name)
		if (rp != "" && rn != "") || (rp == "" && rn == "") {
			continue
		}
		if rp != "" {
			mapped := rp
			if wslShare != "" && strings.HasPrefix(rp, "/") {
				mapped = wslShare + strings.ReplaceAll(rp, "/", `\`)
			}
			cfg.rules = append(cfg.rules, codexSkillRule{isPath: true, value: canonicalCodexPath(mapped), enabled: r.enabled})
		} else {
			cfg.rules = append(cfg.rules, codexSkillRule{isPath: false, value: rn, enabled: r.enabled})
		}
	}

	for k, enabled := range plugins {
		if enabled {
			cfg.enabledPlugins = append(cfg.enabledPlugins, k)
		}
	}
	slices.Sort(cfg.enabledPlugins)
	return cfg, true
}

func compareSemverPrerelease(a, b string) int {
	if a == b {
		return 0
	}
	if a == "" {
		return 1
	}
	if b == "" {
		return -1
	}
	as := strings.Split(a, ".")
	bs := strings.Split(b, ".")
	n := len(as)
	if len(bs) > n {
		n = len(bs)
	}
	for i := 0; i < n; i++ {
		if i >= len(as) {
			return -1
		}
		if i >= len(bs) {
			return 1
		}
		an, aerr := strconv.Atoi(as[i])
		bn, berr := strconv.Atoi(bs[i])
		switch {
		case aerr == nil && berr == nil:
			if an != bn {
				if an < bn {
					return -1
				}
				return 1
			}
		case aerr == nil:
			return -1
		case berr == nil:
			return 1
		case as[i] != bs[i]:
			return strings.Compare(as[i], bs[i])
		}
	}
	return 0
}

func compareCodexPluginVersions(left, right string) int {
	lm := reCodexSemver.FindStringSubmatch(left)
	rm := reCodexSemver.FindStringSubmatch(right)
	if lm != nil && rm != nil {
		for i := 1; i <= 3; i++ {
			lv, _ := strconv.Atoi(lm[i])
			rv, _ := strconv.Atoi(rm[i])
			if lv != rv {
				if lv < rv {
					return -1
				}
				return 1
			}
		}
		return compareSemverPrerelease(lm[4], rm[4])
	}
	return strings.Compare(left, right)
}

func activeCodexPluginVersion(pluginBaseRoot string) string {
	var versions []string
	for _, e := range listCommandDir(pluginBaseRoot) {
		n := e.Name()
		if !e.IsDir() || n == "." || n == ".." || !reCodexPluginVersion.MatchString(n) {
			continue
		}
		if n == "local" {
			return "local"
		}
		versions = append(versions, n)
	}
	if len(versions) == 0 {
		return ""
	}
	slices.SortFunc(versions, compareCodexPluginVersions)
	return versions[len(versions)-1]
}

type codexPluginRoot struct {
	namespace      string
	skillRoots     []string
	directChildren bool
}

func resolveCodexPluginManifest(pluginRoot, fallbackName string) *codexPluginRoot {
	rootManifestPath := filepath.Join(pluginRoot, "plugin.json")
	if _, err := os.Lstat(rootManifestPath); err == nil {
		if !isRegularNonSymlinkFile(rootManifestPath) {
			return nil
		}
		if b, err := os.ReadFile(rootManifestPath); err == nil {
			var raw struct {
				Schema any `json:"$schema"`
				Name   any `json:"name"`
			}
			if json.Unmarshal(b, &raw) == nil {
				if schema, ok := raw.Schema.(string); ok && strings.HasPrefix(schema, agentPluginSchemaPrefix) {
					name := fallbackName
					if n, ok := raw.Name.(string); ok && strings.TrimSpace(n) != "" {
						name = strings.TrimSpace(n)
					}
					if !isCodexSkillName(name) {
						return nil
					}
					return &codexPluginRoot{
						namespace:      name,
						skillRoots:     []string{filepath.Join(pluginRoot, "skills")},
						directChildren: true,
					}
				}
			}
		}
	}

	manifestPath := ""
	for _, rel := range legacyCodexPluginManifests {
		full := filepath.Join(pluginRoot, rel)
		parent := filepath.Dir(full)
		if _, err := os.Lstat(parent); err == nil {
			if !isRealDirectory(parent) {
				return nil
			}
		} else {
			continue
		}
		if _, err := os.Lstat(full); err == nil {
			if !isRegularNonSymlinkFile(full) {
				return nil
			}
			manifestPath = full
			break
		}
	}
	if manifestPath == "" {
		return nil
	}
	b, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil
	}
	var raw struct {
		Name   any             `json:"name"`
		Skills json.RawMessage `json:"skills"`
	}
	if json.Unmarshal(b, &raw) != nil {
		return nil
	}
	name := fallbackName
	if n, ok := raw.Name.(string); ok && strings.TrimSpace(n) != "" {
		name = strings.TrimSpace(n)
	}
	if !isCodexSkillName(name) {
		return nil
	}

	var declared []string
	if trimmed := strings.TrimSpace(string(raw.Skills)); trimmed != "" && trimmed != "null" {
		var one string
		var many []any
		switch {
		case json.Unmarshal(raw.Skills, &one) == nil:
			if s := strings.TrimSpace(one); s != "" {
				declared = []string{s}
			}
		case json.Unmarshal(raw.Skills, &many) == nil:
			for _, item := range many {
				if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
					declared = append(declared, strings.TrimSpace(s))
				}
			}
		}
	}

	realRoot := canonicalCodexPath(pluginRoot)
	var skillRoots []string
	seenRoots := map[string]bool{}
	addRoot := func(candidate string) {
		key := canonicalCodexPath(candidate)
		if seenRoots[key] {
			return
		}
		seenRoots[key] = true
		skillRoots = append(skillRoots, candidate)
	}

	if len(declared) > 0 {
		for _, rel := range declared {
			if filepath.IsAbs(rel) || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, `\`) {
				continue
			}
			target := filepath.Join(pluginRoot, filepath.FromSlash(rel))
			if !pathWithin(target, pluginRoot) {
				continue
			}
			realTarget := canonicalCodexPath(target)
			if !pathWithin(realTarget, realRoot) {
				continue
			}
			addRoot(target)
		}
	} else {
		def := filepath.Join(pluginRoot, "skills")
		if _, err := os.Stat(def); err == nil {
			addRoot(def)
		}
	}

	migrated := filepath.Join(pluginRoot, ".codex-plugin", "migrated-command-skills")
	if st, err := os.Stat(migrated); err == nil && st.IsDir() {
		addRoot(migrated)
	}

	return &codexPluginRoot{
		namespace:      name,
		skillRoots:     skillRoots,
		directChildren: false,
	}
}

func codexPlugins(codexHome string, enabledKeys []string) []codexPluginRoot {
	cacheRoot := filepath.Join(codexHome, "plugins", "cache")
	var out []codexPluginRoot
	for _, key := range enabledKeys {
		at := strings.IndexByte(key, '@')
		if at <= 0 || at != strings.LastIndexByte(key, '@') || at == len(key)-1 {
			continue
		}
		pluginName := key[:at]
		marketplace := key[at+1:]
		if pluginName == "." || pluginName == ".." || marketplace == "." || marketplace == ".." ||
			!reCodexPluginSegment.MatchString(pluginName) || !reCodexPluginSegment.MatchString(marketplace) {
			continue
		}
		baseRoot := filepath.Join(cacheRoot, marketplace, pluginName)
		version := activeCodexPluginVersion(baseRoot)
		if version == "" {
			continue
		}
		if resolved := resolveCodexPluginManifest(filepath.Join(baseRoot, version), pluginName); resolved != nil {
			out = append(out, *resolved)
		}
	}
	return out
}

// codexSkills is listCodexSkills: the "$" list of codex's TUI. The project's
// .codex and .agents skills from the folder up to the repository's top,
// then CODEX_HOME's, the user's .agents, enabled plugins in
// CODEX_HOME/plugins/cache, codex's bundled .system ones and the machine's —
// honoring nested skill folders and [[skills.config]] rules in config.toml.
// ok=false when Go would not give Node's answer.
func codexSkills(roots commandRoots) ([]agentCommand, bool) {
	type candidate struct {
		name          string
		description   string
		canonicalFile string
		canonicalDir  string
	}
	var candidates []candidate
	seenFiles := map[string]bool{}
	ok := true

	add := func(dir string, directChildren bool, namespace string) {
		items, good := codexSkillFiles(dir, directChildren)
		if !good {
			ok = false
		}
		for _, it := range items {
			cFile := canonicalCodexPath(it.file)
			if seenFiles[cFile] {
				continue
			}
			seenFiles[cFile] = true
			name, desc, _, fine := describeCommand(commandHead(it.file))
			if !fine {
				ok = false
			}
			baseName := it.name
			if name != "" && isCodexSkillName(name) {
				baseName = name
			}
			if !isCodexSkillName(baseName) {
				continue
			}
			fullName := baseName
			if namespace != "" {
				fullName = namespace + ":" + baseName
			}
			if !isCodexSkillName(fullName) {
				continue
			}
			candidates = append(candidates, candidate{
				name:          fullName,
				description:   desc,
				canonicalFile: cFile,
				canonicalDir:  canonicalCodexPath(filepath.Dir(it.file)),
			})
		}
	}

	h := roots.codexHome
	if h == "" {
		h = filepath.Join(roots.home, ".codex")
	}
	wslShare := codexWSLShareOf(roots.home)
	if wslShare == "" {
		wslShare = codexWSLShareOf(roots.cwd)
	}
	cfg, cfgOK := parseCodexSkillsConfig(h, wslShare)
	if !cfgOK {
		return nil, false
	}

	if roots.cwd != "" {
		for _, dir := range ancestorsToRepoTop(roots.cwd) {
			add(filepath.Join(dir, ".codex", "skills"), false, "")
			add(filepath.Join(dir, ".agents", "skills"), false, "")
		}
	}
	add(filepath.Join(h, "skills"), false, "")
	add(filepath.Join(roots.home, ".agents", "skills"), false, "")
	for _, pl := range codexPlugins(h, cfg.enabledPlugins) {
		for _, r := range pl.skillRoots {
			add(r, pl.directChildren, pl.namespace)
		}
	}
	if cfg.bundledEnabled {
		add(filepath.Join(h, "skills", ".system"), true, "")
	}
	if runtime.GOOS != "windows" {
		add(etcCodexSkills, false, "")
	}

	disabledFiles := map[string]bool{}
	for _, rule := range cfg.rules {
		if rule.isPath {
			for _, c := range candidates {
				if c.canonicalFile == rule.value || c.canonicalDir == rule.value {
					if rule.enabled {
						delete(disabledFiles, c.canonicalFile)
					} else {
						disabledFiles[c.canonicalFile] = true
					}
				}
			}
		} else {
			for _, c := range candidates {
				if c.name == rule.value {
					if rule.enabled {
						delete(disabledFiles, c.canonicalFile)
					} else {
						disabledFiles[c.canonicalFile] = true
					}
				}
			}
		}
	}

	var found []agentCommand
	seenNames := map[string]bool{}
	for _, c := range candidates {
		if len(found) >= maxCommandEntries {
			break
		}
		if disabledFiles[c.canonicalFile] || seenNames[c.name] {
			continue
		}
		seenNames[c.name] = true
		found = append(found, agentCommand{name: c.name, description: c.description, source: "skill"})
	}
	return found, ok
}
