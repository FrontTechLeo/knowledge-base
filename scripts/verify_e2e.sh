#!/usr/bin/env bash
set -euo pipefail

BASE_URL="${1:-http://127.0.0.1:3800}"
ADMIN_USER="${INIT_ADMIN_USER:-admin}"
ADMIN_PASS="${INIT_ADMIN_PASSWORD:-admin123}"
GITEA_TOKEN="${GITEA_TOKEN:-}"

echo "=== 1. Health Check ==="
curl -sf "${BASE_URL}/healthz" | python3 -c "
import sys, json
d = json.load(sys.stdin)
assert d['ok'] is True, d
print('Health OK:', d['service'], [c['name'] for c in d.get('components', []) if c.get('ok')])
"

echo "=== 2. Self-Hosted kb-sync Installer Verification ==="
curl -fsSL "${BASE_URL}/api/cli/install.sh" | sh
test -x "${HOME}/.local/bin/kb-sync"
"${HOME}/.local/bin/kb-sync" --url "${BASE_URL}" --dry-run

echo "=== 3. Anonymous (Public-Only) MCP & REST Isolation ==="
mcp_call() {
  local token="$1"
  local payload="$2"
  if [ -n "$token" ]; then
    curl -sf -X POST "${BASE_URL}/api/mcp" \
      -H "Content-Type: application/json" \
      -H "Accept: application/json, text/event-stream" \
      -H "Authorization: Bearer ${token}" \
      -H "User-Agent: codex-cli/0.149.1" \
      -d "${payload}"
  else
    curl -sf -X POST "${BASE_URL}/api/mcp" \
      -H "Content-Type: application/json" \
      -H "Accept: application/json, text/event-stream" \
      -H "User-Agent: codex-cli/0.149.1" \
      -d "${payload}"
  fi
}

mcp_call "" '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"verify-e2e","version":"1.0"}}}' >/dev/null

mcp_call "" '{"jsonrpc":"2.0","id":101,"method":"tools/list"}' | python3 -c "
import sys, json
d = json.load(sys.stdin)
names = {t['name'] for t in d['result']['tools']}
assert len(names) == 14, f'expected 14 tools, got {len(names)}: {sorted(names)}'
for req in ['skill_upsert', 'skill_upsert_file', 'skill_list_files', 'skill_delete_file', 'skill_delete', 'skill_tag', 'kb_delete', 'kb_set_visibility']:
    assert req in names, f'missing {req}'
print('MCP tools/list 14 tools verified (OK)')
"

# Anonymous skill_search must NOT leak private deep-research-notes
mcp_call "" '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"skill_search","arguments":{"query":""}}}' | python3 -c "
import sys, json
d = json.load(sys.stdin)
txt = d['result']['content'][0]['text']
assert 'kb-quickstart' in txt, txt
assert 'deep-research-notes' not in txt, 'private skill leaked to anonymous!'
print('Anonymous skill_search sees public only (OK)')
"

# Anonymous skill_read on private skill must be denied
mcp_call "" '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"skill_read","arguments":{"slug":"deep-research-notes"}}}' | python3 -c "
import sys, json
d = json.load(sys.stdin)
assert d['result'].get('isError') is True, d
print('Anonymous skill_read private denied (OK)')
"

# Anonymous kb_upsert must be denied
mcp_call "" '{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"kb_upsert","arguments":{"path":"e2e/anon.md","content":"# nope"}}}' | python3 -c "
import sys, json
d = json.load(sys.stdin)
assert d['result'].get('isError') is True, d
print('Anonymous kb_upsert denied (OK)')
"

# Anonymous kb-sync syncs only public skills
KB_AUTH_TOKEN="" "${HOME}/.local/bin/kb-sync" --url "${BASE_URL}"
test -f "${HOME}/.agents/skills/kb-quickstart/SKILL.md"
test -L "${HOME}/.gemini/config/skills/kb-quickstart"
test ! -e "${HOME}/.agents/skills/deep-research-notes"
echo "Anonymous kb-sync verified (public synced, private/mcp-only skipped)"

echo "=== 4. Admin Login, Create Viewer/Editor Accounts & Issue PATs ==="
COOKIE_JAR=$(mktemp)
trap 'rm -f "${COOKIE_JAR}"' EXIT

curl -sf -c "${COOKIE_JAR}" -X POST "${BASE_URL}/api/v1/auth/login" \
  -H "Content-Type: application/json" \
  -d "{\"username\":\"${ADMIN_USER}\",\"password\":\"${ADMIN_PASS}\"}" | python3 -c "
import sys, json
d = json.load(sys.stdin)
assert d['ok'] is True and d['user']['role'] == 'admin', d
print('Admin login OK')
"

# Create viewer & editor accounts (ignore 400 if already exists from prior run)
curl -s -b "${COOKIE_JAR}" -X POST "${BASE_URL}/api/v1/admin/users" \
  -H "Content-Type: application/json" \
  -d '{"username":"e2e_viewer","display_name":"E2E Viewer","password":"viewer123","role":"viewer"}' >/dev/null || true
curl -s -b "${COOKIE_JAR}" -X POST "${BASE_URL}/api/v1/admin/users" \
  -H "Content-Type: application/json" \
  -d '{"username":"e2e_editor","display_name":"E2E Editor","password":"editor123","role":"editor"}' >/dev/null || true

V_JAR=$(mktemp)
E_JAR=$(mktemp)
trap 'rm -f "${COOKIE_JAR}" "${V_JAR}" "${E_JAR}"' EXIT

curl -sf -c "${V_JAR}" -X POST "${BASE_URL}/api/v1/auth/login" -H "Content-Type: application/json" \
  -d '{"username":"e2e_viewer","password":"viewer123"}' >/dev/null
curl -sf -c "${E_JAR}" -X POST "${BASE_URL}/api/v1/auth/login" -H "Content-Type: application/json" \
  -d '{"username":"e2e_editor","password":"editor123"}' >/dev/null

VIEWER_TOK=$(curl -sf -b "${V_JAR}" -X POST "${BASE_URL}/api/v1/tokens" -H "Content-Type: application/json" \
  -d '{"name":"e2e-viewer-pat","scopes":"read","expires_days":1}' | python3 -c "import sys,json; print(json.load(sys.stdin)['plaintext_token'])")
EDITOR_TOK=$(curl -sf -b "${E_JAR}" -X POST "${BASE_URL}/api/v1/tokens" -H "Content-Type: application/json" \
  -d '{"name":"e2e-editor-pat","scopes":"read_write","expires_days":1}' | python3 -c "import sys,json; print(json.load(sys.stdin)['plaintext_token'])")

echo "=== 5. Viewer RBAC Checks (Read Private Allowed, Write Blocked) ==="
mcp_call "${VIEWER_TOK}" '{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"skill_read","arguments":{"slug":"deep-research-notes"}}}' | python3 -c "
import sys, json
d = json.load(sys.stdin)
assert not d['result'].get('isError'), d
assert 'Deep Research Notes' in d['result']['content'][0]['text']
print('Viewer PAT read private skill OK')
"

V_WRITE_CODE=$(curl -s -o /dev/null -w "%{http_code}" -X PUT "${BASE_URL}/api/v1/documents/content" \
  -H "Authorization: Bearer ${VIEWER_TOK}" \
  -H "Content-Type: application/json" \
  -d '{"path":"knowledge/e2e/nope.md","content_md":"# nope"}')
test "${V_WRITE_CODE}" = "403"
echo "Viewer PAT REST write blocked (403 OK)"

mcp_call "${VIEWER_TOK}" '{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"kb_upsert","arguments":{"path":"e2e/nope.md","content":"# nope"}}}' | python3 -c "
import sys, json
d = json.load(sys.stdin)
assert d['result'].get('isError') is True
print('Viewer PAT MCP kb_upsert denied (OK)')
"

echo "=== 6. Editor PAT MCP Upsert, Chinese ngram Search & Visibility Toggle ==="
mcp_call "${EDITOR_TOK}" '{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"kb_upsert","arguments":{"path":"e2e/v2-private.md","content":"---\ntitle: 私有中文测试文档\ntags: [e2e, rbac]\nvisibility: private\n---\n\n# 私有文档\n\n## 核心段落\n\n验证团队私有中文全文检索与权限隔离。\n","commit_message":"test: v2 private doc"}}}' | python3 -c "
import sys, json
d = json.load(sys.stdin)
assert not d['result'].get('isError'), d
print('Editor PAT MCP kb_upsert OK')
"

# Anonymous cannot read private doc
ANON_READ_CODE=$(curl -s -o /dev/null -w "%{http_code}" "${BASE_URL}/api/v1/documents/content?path=knowledge/e2e/v2-private.md")
test "${ANON_READ_CODE}" = "403"

# Editor PAT searches Chinese query via MCP
mcp_call "${EDITOR_TOK}" '{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"kb_search","arguments":{"query":"团队私有中文全文检索"}}}' | python3 -c "
import sys, json
d = json.load(sys.stdin)
txt = d['result']['content'][0]['text']
assert 'v2-private.md' in txt, txt
print('Editor PAT MCP Chinese kb_search OK')
"

# Toggle visibility to public via MCP, confirm anonymous can read, then delete via MCP kb_delete
mcp_call "${EDITOR_TOK}" '{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"kb_set_visibility","arguments":{"path":"knowledge/e2e/v2-private.md","visibility":"public"}}}' | python3 -c "
import sys, json
d = json.load(sys.stdin)
assert not d['result'].get('isError'), d
assert 'public' in d['result']['content'][0]['text']
"
PUB_READ_CODE=$(curl -s -o /dev/null -w "%{http_code}" "${BASE_URL}/api/v1/documents/content?path=knowledge/e2e/v2-private.md")
test "${PUB_READ_CODE}" = "200"
echo "MCP kb_set_visibility private -> public verified (OK)"

mcp_call "${EDITOR_TOK}" '{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"kb_delete","arguments":{"path":"knowledge/e2e/v2-private.md"}}}' | python3 -c "
import sys, json
d = json.load(sys.stdin)
assert not d['result'].get('isError'), d
assert '\"deleted\": true' in d['result']['content'][0]['text']
print('MCP kb_delete verified (OK)')
"

echo "=== 6b. MCP Skill Full Read/Write/Binary/Tag/Delete Verification ==="
mcp_call "${VIEWER_TOK}" '{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"skill_upsert","arguments":{"slug":"e2e-mcp-skill","content":"# Denied"}}}' | python3 -c "
import sys, json
d = json.load(sys.stdin)
assert d['result'].get('isError') is True
print('Viewer PAT MCP skill_upsert denied (OK)')
"

mcp_call "${EDITOR_TOK}" '{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"skill_upsert","arguments":{"slug":"e2e-mcp-skill","visibility":"private","content":"---\nname: e2e-mcp-skill\ndescription: Skill created and managed completely by MCP\ndelivery: local\nvisibility: private\n---\n\n# E2E MCP Skill\n","files":[{"rel_path":"scripts/run.sh","content":"#!/bin/sh\necho mcp-skill-ok\n","executable":true}]}}}' | python3 -c "
import sys, json
d = json.load(sys.stdin)
assert not d['result'].get('isError'), d
assert 'scripts/run.sh' in d['result']['content'][0]['text']
print('MCP skill_upsert (with batch files) OK')
"

mcp_call "${EDITOR_TOK}" '{"jsonrpc":"2.0","id":13,"method":"tools/call","params":{"name":"skill_upsert_file","arguments":{"slug":"e2e-mcp-skill","rel_path":"bin/hello.bin","content_base64":"f0VMRgECAw==","executable":true}}}' | python3 -c "
import sys, json
d = json.load(sys.stdin)
assert not d['result'].get('isError'), d
assert '\"is_binary\": true' in d['result']['content'][0]['text']
print('MCP skill_upsert_file (base64 binary) OK')
"

mcp_call "${EDITOR_TOK}" '{"jsonrpc":"2.0","id":14,"method":"tools/call","params":{"name":"skill_list_files","arguments":{"slug":"e2e-mcp-skill"}}}' | python3 -c "
import sys, json
d = json.load(sys.stdin)
txt = d['result']['content'][0]['text']
assert 'SKILL.md' in txt and 'scripts/run.sh' in txt and 'bin/hello.bin' in txt, txt
print('MCP skill_list_files OK')
"

mcp_call "${EDITOR_TOK}" '{"jsonrpc":"2.0","id":15,"method":"tools/call","params":{"name":"skill_read","arguments":{"slug":"e2e-mcp-skill","file":"bin/hello.bin","include_base64":true}}}' | python3 -c "
import sys, json
d = json.load(sys.stdin)
assert 'f0VMRgECAw==' in d['result']['content'][0]['text']
print('MCP skill_read (include_base64) OK')
"

mcp_call "${EDITOR_TOK}" '{"jsonrpc":"2.0","id":16,"method":"tools/call","params":{"name":"skill_tag","arguments":{"slug":"e2e-mcp-skill","version":"v1.0.0"}}}' | python3 -c "
import sys, json
d = json.load(sys.stdin)
assert 'skill/e2e-mcp-skill/v1.0.0' in d['result']['content'][0]['text']
print('MCP skill_tag OK')
"

mcp_call "${EDITOR_TOK}" '{"jsonrpc":"2.0","id":17,"method":"tools/call","params":{"name":"skill_delete_file","arguments":{"slug":"e2e-mcp-skill","rel_path":"bin/hello.bin"}}}' | python3 -c "
import sys, json
d = json.load(sys.stdin)
assert '\"deleted\": true' in d['result']['content'][0]['text']
print('MCP skill_delete_file OK')
"

mcp_call "${EDITOR_TOK}" '{"jsonrpc":"2.0","id":18,"method":"tools/call","params":{"name":"skill_delete","arguments":{"slug":"e2e-mcp-skill"}}}' | python3 -c "
import sys, json
d = json.load(sys.stdin)
assert '\"deleted\": true' in d['result']['content'][0]['text']
print('MCP skill_delete OK')
"

echo "=== 7. Binary Executable Upload & kb-sync Token Pull Verification ==="
# Create a small real ELF/executable binary (copy /bin/echo or build tiny static sh/elf)
BIN_TMP=$(mktemp)
cp /bin/echo "${BIN_TMP}"
curl -sf -X POST "${BASE_URL}/api/v1/skills/kb-quickstart/upload" \
  -H "Authorization: Bearer ${EDITOR_TOK}" \
  -F "scope=personal" \
  -F "rel_path=bin/e2e-echo" \
  -F "executable=true" \
  -F "file=@${BIN_TMP};filename=e2e-echo" | python3 -c "
import sys, json
d = json.load(sys.stdin)
assert d['file']['is_binary'] is True and d['file']['executable'] is True, d
print('Binary upload verified:', d['file']['rel_path'], d['file']['size_bytes'], 'bytes')
"
rm -f "${BIN_TMP}"

"${HOME}/.local/bin/kb-sync" --url "${BASE_URL}" --token "${EDITOR_TOK}"
test -x "${HOME}/.agents/skills/kb-quickstart/bin/e2e-echo"
OUT=$("${HOME}/.agents/skills/kb-quickstart/bin/e2e-echo" "binary-sync-ok")
test "${OUT}" = "binary-sync-ok"
echo "Synced binary executed cleanly: ${OUT}"

# Cleanup uploaded test binary and re-sync clean starter skill
curl -sf -X DELETE "${BASE_URL}/api/v1/skills/kb-quickstart/file?scope=personal&rel_path=bin/e2e-echo" \
  -H "Authorization: Bearer ${EDITOR_TOK}" >/dev/null
KB_AUTH_TOKEN="" "${HOME}/.local/bin/kb-sync" --url "${BASE_URL}" >/dev/null

echo "=== 8. MinIO PNG Upload & Download ==="
printf '\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15c4' > /tmp/kb_test_1x1.png
ASSET_URL=$(curl -sf -H "Authorization: Bearer ${EDITOR_TOK}" -F "file=@/tmp/kb_test_1x1.png;type=image/png" "${BASE_URL}/api/v1/assets/upload" | python3 -c "import sys,json; print(json.load(sys.stdin)['url'])")
rm -f /tmp/kb_test_1x1.png
test "$(curl -s -o /dev/null -w "%{http_code}" "${BASE_URL}${ASSET_URL}")" = "200"
echo "MinIO asset upload & download verified: ${ASSET_URL}"

if [ -n "${GITEA_TOKEN}" ]; then
  echo "=== 9. Verify Gitea kb-content Mirror ==="
  curl -sf "http://127.0.0.1:3000/api/v1/repos/gitea_admin/kb-content/commits?limit=5" | python3 -c "
import sys, json
c = json.load(sys.stdin)
assert len(c) > 0, 'kb-content has no commits'
print('Gitea kb-content mirror verified, latest commit:', c[0]['sha'][:8])
"
fi

echo "ALL V2 E2E CHECKS PASSED!"
