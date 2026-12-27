// The slash commands a pane's agent has besides its built-in ones: Claude
// Code's custom commands and skills, Codex's saved prompts, pi's prompts and
// skills, from the user's folder and the pane's project. The composer lists
// them when "/" is typed (Discord: JPlay). Read-only, names and one-line
// descriptions only; a file's body never leaves the computer.

import fs from 'fs';
import path from 'path';
import toml from '@iarna/toml';
import { wslGuestFolder } from './files';

export interface AgentCommand {
    /** Typed after the slash: `review`, `frontend:lint`, `skill:brave-search`. */
    name: string;
    description: string;
    /** What goes after the name (`<file>`), when the command says. */
    hint?: string;
    source: 'command' | 'skill' | 'prompt' | 'agent';
}

const MAX_ENTRIES = 400;
const MAX_HEAD = 8 * 1024;
const MAX_CODEX_SKILL_DEPTH = 6;
const MAX_CODEX_SKILL_DIRS = 2000;
const AGENT_PLUGIN_SCHEMA_PREFIX = 'https://agent-plugins.org/schemas/';
const LEGACY_CODEX_PLUGIN_MANIFESTS = [
    path.join('.codex-plugin', 'plugin.json'),
    path.join('.claude-plugin', 'plugin.json'),
    path.join('.cursor-plugin', 'plugin.json'),
];
const PLUGIN_VERSION_RE = /^[A-Za-z0-9._+-]+$/;
const PLUGIN_SEGMENT_RE = /^[A-Za-z0-9._-]+$/;
const SEMVER_RE = /^(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?$/;

/** The first part of a file, enough for its frontmatter and first line. */
function head(file: string): string {
    let fd: number | null = null;
    try {
        fd = fs.openSync(file, 'r');
        const buf = Buffer.alloc(MAX_HEAD);
        const n = fs.readSync(fd, buf, 0, MAX_HEAD, 0);
        return buf.subarray(0, n).toString('utf8');
    } catch {
        return '';
    } finally {
        if (fd !== null) fs.closeSync(fd);
    }
}

const unquote = (s: string) => s.trim().replace(/^(['"])(.*)\1$/, '$2');

/** `description`, `argument-hint` and `name` from YAML frontmatter, and the first line of the body. */
export function describeCommand(text: string): { name?: string; description: string; hint?: string } {
    let body = text;
    const fields: Record<string, string> = {};
    const fm = /^---\r?\n([\s\S]*?)\r?\n---\r?\n?/.exec(text);
    if (fm) {
        body = text.slice(fm[0].length);
        for (const line of fm[1].split(/\r?\n/)) {
            const m = /^([A-Za-z][\w-]*):\s*(.*)$/.exec(line);
            if (m && m[2] && !/^[|>]/.test(m[2])) fields[m[1].toLowerCase()] = unquote(m[2]);
        }
    }
    const first = body
        .split(/\r?\n/)
        .map(l => l.trim())
        .find(l => l && !l.startsWith('#') && !l.startsWith('<!--'));
    const description = (fields.description ?? first ?? '').slice(0, 200);
    return { name: fields.name, description, hint: fields['argument-hint'] || undefined };
}

function listDir(dir: string): fs.Dirent[] {
    try {
        return fs.readdirSync(dir, { withFileTypes: true });
    } catch {
        return [];
    }
}

const isDir = (dir: string, e: fs.Dirent) => {
    if (e.isDirectory()) return true;
    if (!e.isSymbolicLink()) return false;
    try {
        return fs.statSync(path.join(dir, e.name)).isDirectory();
    } catch {
        return false;
    }
};

/** `*.md` files in `dir`, and in its folders as `folder:name` when `nested`. */
function markdownCommands(dir: string, nested: boolean, prefix = '', depth = 0): { name: string; file: string }[] {
    const out: { name: string; file: string }[] = [];
    for (const e of listDir(dir)) {
        if (e.name.startsWith('.')) continue;
        if (isDir(dir, e)) {
            if (nested && depth < 3) out.push(...markdownCommands(path.join(dir, e.name), nested, `${prefix}${e.name}:`, depth + 1));
        } else if (e.name.toLowerCase().endsWith('.md')) {
            out.push({ name: prefix + e.name.slice(0, -3), file: path.join(dir, e.name) });
        }
    }
    return out;
}

/** Skills: a folder each, with a SKILL.md. */
function skills(dir: string): { name: string; file: string }[] {
    return listDir(dir)
        .filter(e => !e.name.startsWith('.') && isDir(dir, e))
        .map(e => ({ name: e.name, file: path.join(dir, e.name, 'SKILL.md') }))
        .filter(s => fs.existsSync(s.file));
}

/** A folder and its parents, up to the git repository's top (the disk's top outside one). */
function ancestorsToRepoTop(start: string): string[] {
    const chain: string[] = [];
    for (let dir = path.resolve(start); ; ) {
        chain.push(dir);
        if (chain.length >= 64) return chain;
        const parent = path.dirname(dir);
        if (parent === dir) break;
        dir = parent;
    }
    const top = chain.findIndex(d => fs.existsSync(path.join(d, '.git')));
    return top >= 0 ? chain.slice(0, top + 1) : chain;
}

/**
 * Windows: the folders to read for an agent running inside WSL. Its pane
 * reports the Linux folder (/home/u/app), and its own commands and skills
 * are in the distro's home, not the Windows one, so the "/" list showed
 * none of them (Discord: -。-). `toHost` names a Linux folder the Windows
 * way (files.ts wslFolderHere); `guestHome` asks a distro for its user's
 * home when the folder isn't under it. null for a pane not in WSL.
 */
export function wslCommandRoots(
    cwd: string | null,
    toHost: (posix: string) => string | null,
    guestHome: (distro: string) => string | null = () => null
): { home: string; cwd: string } | null {
    if (!cwd) return null;
    const host = /^\/(?![\\/])/.test(cwd) ? toHost(cwd) : cwd;
    const guest = host ? wslGuestFolder(host) : null;
    if (!host || !guest) return null;
    const share = /^([\\/]{2}(?:wsl\.localhost|wsl\$)[\\/][^\\/]+)/i.exec(host)?.[1];
    if (!share) return null;
    const home = /^\/(root|home\/[^/]+)(?:\/|$)/.exec(guest.posix)?.[0]?.replace(/\/$/, '') ?? guestHome(guest.distro);
    if (!home || !home.startsWith('/')) return null;
    return { home: share + home.replace(/\//g, '\\'), cwd: host };
}

/** Whether `dir` is `top` or inside it. */
const within = (dir: string, top: string) => {
    const rel = path.relative(path.resolve(top), path.resolve(dir));
    return rel === '' || (!rel.startsWith('..') && !path.isAbsolute(rel));
};

const readJson = (file: string): unknown => {
    try {
        return JSON.parse(fs.readFileSync(file, 'utf8'));
    } catch {
        return null;
    }
};

/**
 * Claude Code's plugins installed in a config folder and not switched off:
 * each one's folder and the name its commands and skills are typed under
 * (`/mattpocock-skills:grill-me`). A plugin installed for a project counts
 * only in that project (Discord: edc).
 */
export function claudePlugins(config: string, project: string | null): { dir: string; name: string }[] {
    const installed = readJson(path.join(config, 'plugins', 'installed_plugins.json')) as { plugins?: Record<string, unknown> } | null;
    const plugins = installed?.plugins;
    if (!plugins || typeof plugins !== 'object') return [];
    const settings = readJson(path.join(config, 'settings.json')) as { enabledPlugins?: Record<string, unknown> } | null;
    const enabled = settings?.enabledPlugins ?? {};
    const out: { dir: string; name: string }[] = [];
    for (const [key, value] of Object.entries(plugins)) {
        if (enabled[key] === false) continue;
        const installs = (Array.isArray(value) ? value : [value]) as { installPath?: unknown; projectPath?: unknown }[];
        const install = installs.find(
            i =>
                i &&
                typeof i.installPath === 'string' &&
                (typeof i.projectPath !== 'string' || !i.projectPath || (!!project && within(project, i.projectPath)))
        );
        if (!install) continue;
        const dir = install.installPath as string;
        const manifest = readJson(path.join(dir, '.claude-plugin', 'plugin.json')) as { name?: unknown } | null;
        const name = typeof manifest?.name === 'string' && /^[\w.-]+$/.test(manifest.name) ? manifest.name : key.split('@')[0];
        if (/^[\w.-]+$/.test(name)) out.push({ dir, name });
    }
    return out;
}

export interface CommandRoots {
    home: string;
    /** The pane's folder, when herdr knows it. */
    cwd: string | null;
    /** CLAUDE_CONFIG_DIR, when set. */
    claudeConfigDir?: string;
    /** CODEX_HOME, when set. */
    codexHome?: string;
}

/** Non-empty single-token skill name Codex can mention after "$". */
function isCodexSkillName(name: string): boolean {
    if (!name) return false;
    for (let i = 0; i < name.length; i++) {
        const code = name.charCodeAt(i);
        if (code < 0x20 || code === 0x7f) return false;
    }
    return !/\s/.test(name);
}

function compareNames(a: string, b: string): number {
    return a < b ? -1 : a > b ? 1 : 0;
}

function listDirSorted(dir: string): fs.Dirent[] {
    return listDir(dir).sort((a, b) => compareNames(a.name, b.name));
}

function isRegularFile(file: string): boolean {
    try {
        return fs.statSync(file).isFile();
    } catch {
        return false;
    }
}

function isRegularNonSymlinkFile(file: string): boolean {
    try {
        const st = fs.lstatSync(file);
        return st.isFile() && !st.isSymbolicLink();
    } catch {
        return false;
    }
}

function isRealDirectory(dir: string): boolean {
    try {
        const st = fs.lstatSync(dir);
        return st.isDirectory() && !st.isSymbolicLink();
    } catch {
        return false;
    }
}

function canonicalPath(p: string): string {
    let resolved = path.resolve(p);
    try {
        resolved = fs.realpathSync(resolved);
    } catch {
        // Keep resolved path when target does not exist.
    }
    return process.platform === 'win32' ? resolved.toLowerCase() : resolved;
}

function wslShareOf(p: string | null | undefined): string | null {
    if (!p) return null;
    return /^([\\/]{2}(?:wsl\.localhost|wsl\$)[\\/][^\\/]+)/i.exec(p)?.[1] ?? null;
}

/**
 * Recursively discover Codex `SKILL.md` files under a skill root (up to
 * MAX_CODEX_SKILL_DEPTH levels, matching Codex's loader), or direct children
 * only for Agent Plugins / bundled `.system` layouts.
 */
function codexSkillFiles(root: string, directChildren = false): { name: string; file: string }[] {
    const out: { name: string; file: string }[] = [];
    const visited = new Set<string>();
    let dirsVisited = 0;

    const visit = (dir: string, depth: number) => {
        if (dirsVisited >= MAX_CODEX_SKILL_DIRS) return;
        const real = canonicalPath(dir);
        if (visited.has(real)) return;
        visited.add(real);
        dirsVisited++;

        if (!directChildren) {
            const here = path.join(dir, 'SKILL.md');
            if (isRegularFile(here)) {
                out.push({ name: path.basename(dir), file: here });
            }
        }
        if (depth >= (directChildren ? 1 : MAX_CODEX_SKILL_DEPTH)) return;

        for (const e of listDirSorted(dir)) {
            if (e.name.startsWith('.') || !isDir(dir, e)) continue;
            const child = path.join(dir, e.name);
            if (directChildren) {
                const f = path.join(child, 'SKILL.md');
                if (isRegularFile(f)) out.push({ name: e.name, file: f });
            } else {
                visit(child, depth + 1);
            }
        }
    };

    try {
        if (!fs.statSync(root).isDirectory()) return out;
    } catch {
        return out;
    }
    visit(root, 0);
    return out;
}

type CodexSkillRule = { kind: 'path'; path: string; enabled: boolean } | { kind: 'name'; name: string; enabled: boolean };

interface CodexSkillsConfig {
    bundledEnabled: boolean;
    rules: CodexSkillRule[];
    enabledPlugins: string[];
}

function parseCodexSkillsConfig(codexHome: string, wslShare: string | null): CodexSkillsConfig {
    const out: CodexSkillsConfig = { bundledEnabled: true, rules: [], enabledPlugins: [] };
    let text: string;
    try {
        text = fs.readFileSync(path.join(codexHome, 'config.toml'), 'utf8');
    } catch {
        return out;
    }
    let parsed: Record<string, unknown>;
    try {
        parsed = toml.parse(text) as Record<string, unknown>;
    } catch {
        return out;
    }

    const skillsSection = parsed.skills;
    if (skillsSection && typeof skillsSection === 'object' && !Array.isArray(skillsSection)) {
        const s = skillsSection as Record<string, unknown>;
        if (s.bundled && typeof s.bundled === 'object' && !Array.isArray(s.bundled)) {
            const enabled = (s.bundled as Record<string, unknown>).enabled;
            if (typeof enabled === 'boolean') out.bundledEnabled = enabled;
        }
        if (Array.isArray(s.config)) {
            for (const raw of s.config) {
                if (!raw || typeof raw !== 'object' || Array.isArray(raw)) continue;
                const entry = raw as Record<string, unknown>;
                if (typeof entry.enabled !== 'boolean') continue;
                const rawPath = typeof entry.path === 'string' ? entry.path.trim() : '';
                const rawName = typeof entry.name === 'string' ? entry.name.trim() : '';
                if ((rawPath && rawName) || (!rawPath && !rawName)) continue;
                if (rawPath) {
                    const mapped = wslShare && rawPath.startsWith('/') ? wslShare + rawPath.replace(/\//g, '\\') : rawPath;
                    out.rules.push({ kind: 'path', path: canonicalPath(mapped), enabled: entry.enabled });
                } else {
                    out.rules.push({ kind: 'name', name: rawName, enabled: entry.enabled });
                }
            }
        }
    }

    const pluginsSection = parsed.plugins;
    if (pluginsSection && typeof pluginsSection === 'object' && !Array.isArray(pluginsSection)) {
        const keys: string[] = [];
        for (const [key, value] of Object.entries(pluginsSection as Record<string, unknown>)) {
            if (!value || typeof value !== 'object' || Array.isArray(value)) continue;
            const enabled = (value as Record<string, unknown>).enabled;
            if (enabled === false) continue;
            keys.push(key);
        }
        keys.sort(compareNames);
        out.enabledPlugins = keys;
    }
    return out;
}

function compareSemverPart(a: string | undefined, b: string | undefined): number {
    if (a === b) return 0;
    if (a === undefined) return 1;
    if (b === undefined) return -1;
    const as = a.split('.');
    const bs = b.split('.');
    for (let i = 0; i < Math.max(as.length, bs.length); i++) {
        if (i >= as.length) return -1;
        if (i >= bs.length) return 1;
        const an = /^\d+$/.test(as[i]) ? Number(as[i]) : null;
        const bn = /^\d+$/.test(bs[i]) ? Number(bs[i]) : null;
        if (an !== null && bn !== null) {
            if (an !== bn) return an - bn;
        } else if (an !== null) {
            return -1;
        } else if (bn !== null) {
            return 1;
        } else if (as[i] !== bs[i]) {
            return compareNames(as[i], bs[i]);
        }
    }
    return 0;
}

function compareCodexPluginVersions(left: string, right: string): number {
    const lm = SEMVER_RE.exec(left);
    const rm = SEMVER_RE.exec(right);
    if (lm && rm) {
        for (let i = 1; i <= 3; i++) {
            const diff = Number(lm[i]) - Number(rm[i]);
            if (diff !== 0) return diff;
        }
        return compareSemverPart(lm[4], rm[4]);
    }
    return compareNames(left, right);
}

function activeCodexPluginVersion(pluginBaseRoot: string): string | null {
    const versions = listDir(pluginBaseRoot)
        .filter(e => e.isDirectory() && e.name !== '.' && e.name !== '..' && PLUGIN_VERSION_RE.test(e.name))
        .map(e => e.name);
    if (!versions.length) return null;
    if (versions.includes('local')) return 'local';
    versions.sort(compareCodexPluginVersions);
    return versions[versions.length - 1];
}

interface CodexPluginRoot {
    namespace: string;
    skillRoots: string[];
    directChildren: boolean;
}

function existsLstat(p: string): boolean {
    try {
        fs.lstatSync(p);
        return true;
    } catch {
        return false;
    }
}

function resolveCodexPluginManifest(pluginRoot: string, fallbackName: string): CodexPluginRoot | null {
    const rootManifestPath = path.join(pluginRoot, 'plugin.json');
    if (existsLstat(rootManifestPath)) {
        if (!isRegularNonSymlinkFile(rootManifestPath)) return null;
        const raw = readJson(rootManifestPath) as { $schema?: unknown; name?: unknown } | null;
        if (raw && typeof raw === 'object' && typeof raw.$schema === 'string' && raw.$schema.startsWith(AGENT_PLUGIN_SCHEMA_PREFIX)) {
            const name = typeof raw.name === 'string' && raw.name.trim() ? raw.name.trim() : fallbackName;
            if (!isCodexSkillName(name)) return null;
            return { namespace: name, skillRoots: [path.join(pluginRoot, 'skills')], directChildren: true };
        }
    }

    let manifestPath: string | null = null;
    for (const rel of LEGACY_CODEX_PLUGIN_MANIFESTS) {
        const full = path.join(pluginRoot, rel);
        const parent = path.dirname(full);
        if (existsLstat(parent)) {
            if (!isRealDirectory(parent)) return null;
        } else {
            continue;
        }
        if (existsLstat(full)) {
            if (!isRegularNonSymlinkFile(full)) return null;
            manifestPath = full;
            break;
        }
    }
    if (!manifestPath) return null;

    const raw = readJson(manifestPath) as { name?: unknown; skills?: unknown } | null;
    if (!raw || typeof raw !== 'object') return null;
    const name = typeof raw.name === 'string' && raw.name.trim() ? raw.name.trim() : fallbackName;
    if (!isCodexSkillName(name)) return null;

    const declared: string[] = [];
    if (typeof raw.skills === 'string' && raw.skills.trim()) {
        declared.push(raw.skills.trim());
    } else if (Array.isArray(raw.skills)) {
        for (const item of raw.skills) {
            if (typeof item === 'string' && item.trim()) declared.push(item.trim());
        }
    }

    const realRoot = canonicalPath(pluginRoot);
    const skillRoots: string[] = [];
    const seenRoots = new Set<string>();
    const addRoot = (candidate: string) => {
        const key = canonicalPath(candidate);
        if (seenRoots.has(key)) return;
        seenRoots.add(key);
        skillRoots.push(candidate);
    };

    if (declared.length > 0) {
        for (const rel of declared) {
            if (path.isAbsolute(rel) || rel.startsWith('/') || rel.startsWith('\\')) continue;
            const target = path.resolve(pluginRoot, rel);
            if (!within(target, pluginRoot)) continue;
            const realTarget = canonicalPath(target);
            if (!within(realTarget, realRoot)) continue;
            addRoot(target);
        }
    } else {
        const def = path.join(pluginRoot, 'skills');
        if (fs.existsSync(def)) addRoot(def);
    }

    const migrated = path.join(pluginRoot, '.codex-plugin', 'migrated-command-skills');
    try {
        if (fs.statSync(migrated).isDirectory()) addRoot(migrated);
    } catch {
        // Optional migrated command skills directory.
    }

    return { namespace: name, skillRoots, directChildren: false };
}

function codexPlugins(codexHome: string, enabledKeys: string[]): CodexPluginRoot[] {
    const cacheRoot = path.join(codexHome, 'plugins', 'cache');
    const out: CodexPluginRoot[] = [];
    for (const key of enabledKeys) {
        const at = key.indexOf('@');
        if (at <= 0 || at !== key.lastIndexOf('@') || at === key.length - 1) continue;
        const pluginName = key.slice(0, at);
        const marketplace = key.slice(at + 1);
        if (
            pluginName === '.' ||
            pluginName === '..' ||
            marketplace === '.' ||
            marketplace === '..' ||
            !PLUGIN_SEGMENT_RE.test(pluginName) ||
            !PLUGIN_SEGMENT_RE.test(marketplace)
        ) {
            continue;
        }
        const baseRoot = path.join(cacheRoot, marketplace, pluginName);
        const version = activeCodexPluginVersion(baseRoot);
        if (!version) continue;
        const resolved = resolveCodexPluginManifest(path.join(baseRoot, version), pluginName);
        if (resolved) out.push(resolved);
    }
    return out;
}

/**
 * Codex's skills, for the composer's "$" list: codex takes `$name` anywhere
 * in a message as the skill to use, and its own TUI lists them when "$" is
 * typed (Discord: xsw). Where codex looks, the project's first: .codex and
 * .agents skills from the pane's folder up to the repository's top, then
 * CODEX_HOME's, the user's .agents, enabled plugins in CODEX_HOME/plugins/cache,
 * codex's bundled .system ones and the machine's — honoring nested skill
 * folders and [[skills.config]] enable/disable rules in config.toml.
 */
export function listCodexSkills(roots: CommandRoots): AgentCommand[] {
    interface Candidate {
        name: string;
        description: string;
        canonicalFile: string;
        canonicalDir: string;
    }
    const candidates: Candidate[] = [];
    const seenFiles = new Set<string>();
    const add = (dir: string, directChildren = false, namespace?: string) => {
        for (const item of codexSkillFiles(dir, directChildren)) {
            const cFile = canonicalPath(item.file);
            if (seenFiles.has(cFile)) continue;
            seenFiles.add(cFile);
            const d = describeCommand(head(item.file));
            const baseName = d.name && isCodexSkillName(d.name) ? d.name : item.name;
            if (!isCodexSkillName(baseName)) continue;
            const name = namespace ? `${namespace}:${baseName}` : baseName;
            if (!isCodexSkillName(name)) continue;
            candidates.push({
                name,
                description: d.description,
                canonicalFile: cFile,
                canonicalDir: canonicalPath(path.dirname(item.file)),
            });
        }
    };

    const codexHome = roots.codexHome || path.join(roots.home, '.codex');
    const cfg = parseCodexSkillsConfig(codexHome, wslShareOf(roots.home) ?? wslShareOf(roots.cwd));

    if (roots.cwd) {
        for (const dir of ancestorsToRepoTop(roots.cwd)) {
            add(path.join(dir, '.codex', 'skills'));
            add(path.join(dir, '.agents', 'skills'));
        }
    }
    add(path.join(codexHome, 'skills'));
    add(path.join(roots.home, '.agents', 'skills'));
    for (const plugin of codexPlugins(codexHome, cfg.enabledPlugins)) {
        for (const root of plugin.skillRoots) {
            add(root, plugin.directChildren, plugin.namespace);
        }
    }
    if (cfg.bundledEnabled) {
        add(path.join(codexHome, 'skills', '.system'), true);
    }
    if (process.platform !== 'win32') add('/etc/codex/skills');

    const disabledFiles = new Set<string>();
    for (const rule of cfg.rules) {
        if (rule.kind === 'path') {
            for (const c of candidates) {
                if (c.canonicalFile === rule.path || c.canonicalDir === rule.path) {
                    if (rule.enabled) disabledFiles.delete(c.canonicalFile);
                    else disabledFiles.add(c.canonicalFile);
                }
            }
        } else {
            for (const c of candidates) {
                if (c.name === rule.name) {
                    if (rule.enabled) disabledFiles.delete(c.canonicalFile);
                    else disabledFiles.add(c.canonicalFile);
                }
            }
        }
    }

    const found: AgentCommand[] = [];
    const seenNames = new Set<string>();
    for (const c of candidates) {
        if (found.length >= MAX_ENTRIES) break;
        if (disabledFiles.has(c.canonicalFile)) continue;
        if (seenNames.has(c.name)) continue;
        seenNames.add(c.name);
        found.push({ name: c.name, description: c.description, source: 'skill' });
    }
    return found;
}

/** Claude Code's own subagents, which its "@" lists after the user's. */
export const CLAUDE_BUILTIN_AGENTS: AgentCommand[] = [
    { name: 'general-purpose', description: 'Researches complex questions, searches code and runs multi-step tasks', source: 'agent' },
    { name: 'Explore', description: 'Explores a codebase fast: finds files, searches code, answers questions about it', source: 'agent' },
    { name: 'Plan', description: 'Designs an implementation plan before any code is written', source: 'agent' },
];

/** A name Claude Code takes after `@agent-` (its own mention pattern is `[\w:.@-]+`). */
const AGENT_NAME = /^[\w:.@-]+$/;

/** Whether a file's YAML frontmatter has `key`, as Claude Code requires `name` and `description` of an agent. */
function frontmatterHas(text: string, key: string): boolean {
    const fm = /^---\r?\n([\s\S]*?)\r?\n---/.exec(text);
    return !!fm && fm[1].split(/\r?\n/).some(line => line.toLowerCase().startsWith(`${key}:`));
}

/**
 * Claude Code's subagents, for the composer's "@" list: Claude Code runs
 * the one a message names as `@agent-<name>`, and its own TUI lists them
 * when "@" is typed (X: @Michael25651150). Where Claude Code looks, the
 * first of a name winning: the project's .claude/agents from the pane's
 * folder up to the repository's top (not the home folder, the user's),
 * the user's (CLAUDE_CONFIG_DIR's and ~/.claude's), the plugins' as
 * `plugin:name`, then its built-in ones. An agent is a Markdown file with
 * `name` and `description` in its frontmatter, in the folder or one in it.
 */
export function listClaudeAgents(roots: CommandRoots): AgentCommand[] {
    const found: AgentCommand[] = [];
    const seen = new Set<string>();
    const add = (dir: string, under: (n: string) => string = n => n) => {
        for (const item of markdownCommands(dir, true)) {
            if (found.length >= MAX_ENTRIES) return;
            const text = head(item.file);
            if (!frontmatterHas(text, 'description')) continue;
            const d = describeCommand(text);
            if (!d.name || !AGENT_NAME.test(d.name)) continue;
            const name = under(d.name);
            if (seen.has(name)) continue;
            seen.add(name);
            // A description often runs on into examples after a "\n".
            found.push({ name, description: d.description.split('\\n')[0].trim(), source: 'agent' });
        }
    };
    const home = path.resolve(roots.home);
    if (roots.cwd) {
        for (const dir of ancestorsToRepoTop(roots.cwd)) {
            if (dir === home) break;
            add(path.join(dir, '.claude', 'agents'));
        }
    }
    const configs = [...new Set([roots.claudeConfigDir, path.join(roots.home, '.claude')].filter((d): d is string => !!d))];
    for (const dir of configs) add(path.join(dir, 'agents'));
    for (const dir of configs) {
        for (const plugin of claudePlugins(dir, roots.cwd)) add(path.join(plugin.dir, 'agents'), n => `${plugin.name}:${n}`);
    }
    for (const a of CLAUDE_BUILTIN_AGENTS) {
        if (!seen.has(a.name)) found.push(a);
    }
    return found;
}

/**
 * The agent's own commands and skills found on this computer. The project's
 * come first and win over the user's of the same name, as in the agents.
 */
export function listAgentCommands(agent: string, roots: CommandRoots): AgentCommand[] {
    const found: AgentCommand[] = [];
    const add = (items: { name: string; file: string }[], source: AgentCommand['source'], name: (n: string) => string = n => n) => {
        for (const item of items) {
            if (found.length >= MAX_ENTRIES) return;
            const d = describeCommand(head(item.file));
            const own = source === 'skill' && d.name && /^[\w:.-]+$/.test(d.name) ? d.name : item.name;
            found.push({ name: name(own), description: d.description, hint: d.hint, source });
        }
    };
    const project = roots.cwd;
    if (agent === 'claude') {
        const configs = [...new Set([roots.claudeConfigDir, path.join(roots.home, '.claude')].filter((d): d is string => !!d))];
        if (project) {
            add(markdownCommands(path.join(project, '.claude', 'commands'), true), 'command');
            add(skills(path.join(project, '.claude', 'skills')), 'skill');
        }
        for (const dir of configs) {
            add(markdownCommands(path.join(dir, 'commands'), true), 'command');
            add(skills(path.join(dir, 'skills')), 'skill');
        }
        for (const dir of configs) {
            for (const plugin of claudePlugins(dir, project)) {
                const under = (n: string) => `${plugin.name}:${n}`;
                add(markdownCommands(path.join(plugin.dir, 'commands'), true), 'command', under);
                add(skills(path.join(plugin.dir, 'skills')), 'skill', under);
            }
        }
    } else if (agent === 'codex') {
        add(markdownCommands(path.join(roots.codexHome || path.join(roots.home, '.codex'), 'prompts'), false), 'prompt', n => `prompts:${n}`);
    } else if (agent === 'pi') {
        // pi's own folders, then the shared .agents ones: the project's and
        // its parents' up to the repository's top, and the user's
        // (Discord: -。-).
        const skill = (n: string) => `skill:${n}`;
        if (project) {
            add(markdownCommands(path.join(project, '.pi', 'prompts'), false), 'prompt');
            add(skills(path.join(project, '.pi', 'skills')), 'skill', skill);
        }
        add(markdownCommands(path.join(roots.home, '.pi', 'agent', 'prompts'), false), 'prompt');
        add(skills(path.join(roots.home, '.pi', 'agent', 'skills')), 'skill', skill);
        const userAgents = path.join(roots.home, '.agents', 'skills');
        if (project) {
            for (const dir of ancestorsToRepoTop(project)) {
                const shared = path.join(dir, '.agents', 'skills');
                if (shared !== userAgents) add(skills(shared), 'skill', skill);
            }
        }
        add(skills(userAgents), 'skill', skill);
    } else if (agent === 'omp') {
        // oh-my-pi reads its own .omp folders first, then the shared .agents
        // (and .agent) ones, then Claude Code's: commands and prompts are
        // typed by name, skills as skill:<name>, as pi's.
        const skill = (n: string) => `skill:${n}`;
        const own = (base: string) => {
            add(markdownCommands(path.join(base, 'commands'), false), 'command');
            add(markdownCommands(path.join(base, 'prompts'), false), 'prompt');
            add(skills(path.join(base, 'skills')), 'skill', skill);
        };
        if (project) own(path.join(project, '.omp'));
        own(path.join(roots.home, '.omp', 'agent'));
        for (const dir of ['.agents', '.agent']) {
            if (project) own(path.join(project, dir));
            own(path.join(roots.home, dir));
        }
        if (project) {
            add(markdownCommands(path.join(project, '.claude', 'commands'), true), 'command');
            add(skills(path.join(project, '.claude', 'skills')), 'skill', skill);
        }
        add(markdownCommands(path.join(roots.home, '.claude', 'commands'), true), 'command');
        add(skills(path.join(roots.home, '.claude', 'skills')), 'skill', skill);
    }
    const seen = new Set<string>();
    return found.filter(c => {
        if (seen.has(c.name)) return false;
        seen.add(c.name);
        return true;
    });
}
