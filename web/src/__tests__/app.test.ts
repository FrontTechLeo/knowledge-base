import { describe, expect, it } from 'vitest';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { buildSkillFileTree } from '../components/SkillFileTree';

describe('Knowledge Base Web IDE config & tree builder', () => {
  it('declares light dark color-scheme meta and FOUC prevention script in index.html', () => {
    const html = readFileSync(resolve(process.cwd(), 'index.html'), 'utf-8');
    expect(html).toContain('<meta name="color-scheme" content="light dark"');
    expect(html).toContain("localStorage.getItem('color-scheme')");
  });

  it('configures nginx proxy_buffering off and 60m upload limit without disabling chunked transfer encoding', () => {
    const nginx = readFileSync(resolve(process.cwd(), 'nginx.conf.template'), 'utf-8');
    expect(nginx).toContain('proxy_buffering off;');
    expect(nginx).toContain('client_max_body_size 60m;');
    expect(nginx).not.toContain('chunked_transfer_encoding off');
  });

  it('builds nested directory tree from flat skill files with SKILL.md first', () => {
    const tree = buildSkillFileTree([
      { skill_slug: 'demo', scope: 'personal', rel_path: 'scripts/hello.sh', file_type: 'shell', size_bytes: 20, sha256: 'a', executable: true, updated_at: '' },
      { skill_slug: 'demo', scope: 'personal', rel_path: 'bin/tool', file_type: 'binary', size_bytes: 1024, sha256: 'b', executable: true, is_binary: true, updated_at: '' },
      { skill_slug: 'demo', scope: 'personal', rel_path: 'SKILL.md', file_type: 'markdown', size_bytes: 100, sha256: 'c', executable: false, updated_at: '' },
    ]);
    expect(tree[0].name).toBe('SKILL.md');
    expect(tree[1].name).toBe('bin');
    expect(tree[1].isDir).toBe(true);
    expect(tree[1].children[0].name).toBe('tool');
    expect(tree[2].name).toBe('scripts');
    expect(tree[2].children[0].name).toBe('hello.sh');
  });
});
