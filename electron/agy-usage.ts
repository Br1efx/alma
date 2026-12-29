/**
 * Antigravity quota (`agy usage`): what is left of each model group's
 * five-hour and weekly limits, shown under an agy ACP provider in
 * Settings → Providers, as Claude Pro/Max shows its quota (Discord: GuanM).
 *
 * `agy usage` prints one tab-separated row per limit:
 *   Gemini Models\tWeekly Limit Remaining\t95%\t2026-12-08T08:24:50Z
 * A limit never touched resets at the epoch; that time is left out.
 */

import { execFile } from 'node:child_process';
import { existsSync } from 'node:fs';
import { homedir } from 'node:os';
import * as path from 'node:path';
import { augmentedAcpPath, resolveAgyCliPath } from './acp-launch';

export interface AgyUsageWindow {
    /** The model group, e.g. "Gemini Models". */
    group: string;
    /** "fiveHour" | "weekly", or the row's own label when agy adds another. */
    window: string;
    /** Percent left, 0–100. */
    remaining: number;
    /** ISO time the window resets, absent when agy has none. */
    resetsAt?: string;
}

export interface AgyUsageOptions {
    acpCommand?: string | null;
    acpArgs?: string[] | null;
    acpEnv?: Record<string, string> | null;
}

const ENV_NAME_RE = /^[A-Za-z_][A-Za-z0-9_]*$/;

function expandHome(p: string, home: string): string {
    if (!p || !home) return p;
    if (p === '~') return home;
    if (p.startsWith('~/') || p.startsWith('~\\')) return path.join(home, p.slice(2));
    return p;
}

function isExplicitAgyBin(command: string | null | undefined): boolean {
    const trimmed = command?.trim() ?? '';
    if (!trimmed || (!trimmed.includes('/') && !trimmed.includes('\\'))) return false;
    const base = path.basename(trimmed.replaceAll('\\', '/')).toLowerCase().replace(/\.(cmd|exe|ps1)$/, '');
    return base === 'agy' && existsSync(trimmed);
}

export function extractAgyArgFlags(args?: readonly string[] | null): { geminiDir?: string; appDataDir?: string } {
    if (!args?.length) return {};
    let geminiDir: string | undefined;
    let appDataDir: string | undefined;
    const match = (arg: string, names: string[]): { val?: string; next?: boolean; ok: boolean } => {
        for (const n of names) {
            if (arg === n) return { next: true, ok: true };
            if (arg.startsWith(`${n}=`)) return { val: arg.slice(n.length + 1), ok: true };
        }
        return { ok: false };
    };
    for (let i = 0; i < args.length; i++) {
        const a = args[i];
        if (a === '--') break;
        const g = match(a, ['--gemini-dir', '--gemini_dir', '-gemini-dir', '-gemini_dir']);
        if (g.ok) {
            const raw = g.next ? args[++i] : g.val;
            geminiDir = raw?.trim() || undefined;
            continue;
        }
        const d = match(a, ['--app-data-dir', '--app_data_dir', '-app-data-dir', '-app_data_dir']);
        if (d.ok) {
            const raw = d.next ? args[++i] : d.val;
            appDataDir = raw?.trim() || undefined;
        }
    }
    return { geminiDir, appDataDir };
}

export function parseAgyUsage(out: string): AgyUsageWindow[] {
    const rows: AgyUsageWindow[] = [];
    for (const line of out.split(/\r?\n/)) {
        const cols = line.split('\t').map(c => c.trim());
        if (cols.length < 3) continue;
        const pct = /^(\d+(?:\.\d+)?)\s*%$/.exec(cols[2]);
        if (!pct || !cols[0]) continue;
        const label = cols[1];
        const window = /five\s*hour|5\s*h/i.test(label) ? 'fiveHour' : /week/i.test(label) ? 'weekly' : label;
        const row: AgyUsageWindow = { group: cols[0], window, remaining: Math.max(0, Math.min(100, Number(pct[1]))) };
        const t = cols[3] ? Date.parse(cols[3]) : NaN;
        if (Number.isFinite(t) && t > 0) row.resetsAt = new Date(t).toISOString();
        rows.push(row);
    }
    return rows;
}

/**
 * Runs `agy usage`; rejects when agy is missing or prints no quota.
 *
 * AGY_CLI_DISABLE_AUTO_UPDATE: when its last update check is over 15
 * minutes old, agy spawns a background updater that opens a console
 * window of its own on Windows (windowsHide can't reach it), so opening an
 * Antigravity provider in Settings flashed a window (X: @Xezn_w). Chat
 * sessions (`agy acp`) still update.
 */
export function readAgyUsage(timeoutMs = 20_000, options?: AgyUsageOptions): Promise<AgyUsageWindow[]> {
    const { key, value } = augmentedAcpPath();
    const env: NodeJS.ProcessEnv = { ...process.env, [key]: value, AGY_CLI_DISABLE_AUTO_UPDATE: 'true' };
    let pathVal = value;
    if (options?.acpEnv) {
        for (const [k, v] of Object.entries(options.acpEnv)) {
            if (typeof v === 'string' && ENV_NAME_RE.test(k)) {
                env[k] = v;
                if (k === 'PATH' || (process.platform === 'win32' && k.toUpperCase() === 'PATH')) {
                    pathVal = v;
                }
            }
        }
    }
    const { geminiDir, appDataDir } = extractAgyArgFlags(options?.acpArgs);
    if (geminiDir || appDataDir) {
        const effHome = env.HOME?.trim() || env.USERPROFILE?.trim() || homedir();
        if (geminiDir) env.ANTIGRAVITY_GEMINI_DIR = expandHome(geminiDir, effHome);
        if (appDataDir) env.ANTIGRAVITY_APP_DATA_DIR = expandHome(appDataDir, effHome);
    }
    const bin = isExplicitAgyBin(options?.acpCommand) ? options!.acpCommand!.trim() : resolveAgyCliPath(pathVal, env);
    if (!bin) return Promise.reject(new Error('agy is not installed'));
    return new Promise((resolve, reject) => {
        execFile(bin, ['usage'], { timeout: timeoutMs, windowsHide: true, env }, (err, stdout, stderr) => {
            const rows = parseAgyUsage(String(stdout ?? ''));
            if (rows.length) return resolve(rows);
            const why = String(stderr ?? '').trim().split('\n').pop() || (err instanceof Error ? err.message : 'no quota in agy usage');
            reject(new Error(why));
        });
    });
}
