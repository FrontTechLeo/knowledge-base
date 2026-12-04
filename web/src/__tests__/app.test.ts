import { describe, expect, it } from 'vitest';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';

describe('Knowledge Base Web IDE config & assets', () => {
  it('declares light dark color-scheme meta and FOUC prevention script in index.html', () => {
    const html = readFileSync(resolve(process.cwd(), 'index.html'), 'utf-8');
    expect(html).toContain('<meta name="color-scheme" content="light dark"');
    expect(html).toContain("localStorage.getItem('color-scheme')");
  });

  it('configures nginx proxy_buffering off without disabling chunked transfer encoding', () => {
    const nginx = readFileSync(resolve(process.cwd(), 'nginx.conf.template'), 'utf-8');
    expect(nginx).toContain('proxy_buffering off;');
    expect(nginx).toContain('try_files $uri $uri/ /index.html;');
    expect(nginx).not.toContain('chunked_transfer_encoding off');
  });
});
