import { describe, expect, it } from 'vitest';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { buildFileTree } from './fileWatcher';

function linkDir(link: string, target: string): void {
    fs.symlinkSync(target, link, process.platform === 'win32' ? 'junction' : 'dir');
}

describe('buildFileTree linked directories and cycle protection', () => {
    it('follows NTFS junctions / directory symlinks and preserves ignored dirs', async () => {
        const base = fs.mkdtempSync(path.join(os.tmpdir(), 'filetree-link-'));
        try {
            const container = path.join(base, 'container');
            const repoA = path.join(base, 'repos', 'repo-a');
            fs.mkdirSync(path.join(container, 'local'), { recursive: true });
            fs.mkdirSync(path.join(repoA, 'src'), { recursive: true });
            fs.mkdirSync(path.join(repoA, '.git'), { recursive: true });
            fs.mkdirSync(path.join(repoA, 'node_modules', 'pkg'), { recursive: true });

            fs.writeFileSync(path.join(container, 'mount.sh'), '#!/bin/sh\n');
            fs.writeFileSync(path.join(container, 'local', 'note.txt'), 'hi');
            fs.writeFileSync(path.join(repoA, 'README.md'), '# Repo A');
            fs.writeFileSync(path.join(repoA, 'src', 'main.ts'), 'export {};');
            fs.writeFileSync(path.join(repoA, '.git', 'HEAD'), 'ref: refs/heads/main');
            fs.writeFileSync(path.join(repoA, 'node_modules', 'pkg', 'index.js'), '');

            linkDir(path.join(container, 'repo-a'), repoA);

            const tree = await buildFileTree(container);
            expect(tree.map(n => `${n.type}:${n.name}`)).toEqual(['directory:local', 'directory:repo-a', 'file:mount.sh']);

            const repoNode = tree.find(n => n.name === 'repo-a');
            expect(repoNode?.children?.map(n => n.path)).toEqual(['repo-a/src', 'repo-a/README.md']);
            const srcNode = repoNode?.children?.find(n => n.name === 'src');
            expect(srcNode?.children?.map(n => n.path)).toEqual(['repo-a/src/main.ts']);
        } finally {
            fs.rmSync(base, { recursive: true, force: true });
        }
    });

    it('stops self, mutual, and parent-of-target directory cycles cleanly', async () => {
        const base = fs.mkdtempSync(path.join(os.tmpdir(), 'filetree-cycle-'));
        try {
            const root = path.join(base, 'ws');
            const parent = path.join(base, 'parent');
            const child = path.join(parent, 'child');
            fs.mkdirSync(root, { recursive: true });
            fs.mkdirSync(child, { recursive: true });
            fs.writeFileSync(path.join(root, 'top.txt'), 'ok');
            fs.writeFileSync(path.join(child, 'leaf.txt'), 'leaf');

            linkDir(path.join(root, 'self-loop'), root);
            linkDir(path.join(root, 'link'), child);
            linkDir(path.join(child, 'up'), parent);

            const tree = await buildFileTree(root);
            const selfLoop = tree.find(n => n.name === 'self-loop');
            expect(selfLoop?.type).toBe('directory');
            expect(selfLoop?.children).toEqual([]);

            const linkNode = tree.find(n => n.name === 'link');
            expect(linkNode?.children?.map(n => n.name)).toEqual(['up', 'leaf.txt']);
            const upNode = linkNode?.children?.find(n => n.name === 'up');
            const reenteredChild = upNode?.children?.find(n => n.name === 'child');
            expect(reenteredChild?.type).toBe('directory');
            expect(reenteredChild?.children).toEqual([]);
        } finally {
            fs.rmSync(base, { recursive: true, force: true });
        }
    });

    it('skips broken directory links without failing the tree', async () => {
        const base = fs.mkdtempSync(path.join(os.tmpdir(), 'filetree-broken-'));
        try {
            const root = path.join(base, 'ws');
            const gone = path.join(base, 'gone');
            fs.mkdirSync(root, { recursive: true });
            fs.mkdirSync(gone, { recursive: true });
            fs.writeFileSync(path.join(root, 'keep.txt'), 'ok');

            linkDir(path.join(root, 'broken'), gone);
            fs.rmdirSync(gone);

            const tree = await buildFileTree(root);
            expect(tree.map(n => n.name)).toEqual(['keep.txt']);
        } finally {
            fs.rmSync(base, { recursive: true, force: true });
        }
    });
});
