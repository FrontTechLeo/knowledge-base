#!/usr/bin/env bash
set -euo pipefail

BASE_URL="${1:-http://127.0.0.1:3800}"
GITEA_TOKEN="${GITEA_TOKEN:?GITEA_TOKEN environment variable is required}"

echo "=== 1. Health Check ==="
curl -sf "${BASE_URL}/healthz" | python3 -c "
import sys, json
d = json.load(sys.stdin)
assert d['ok'] is True, d
print('Health OK:', d['service'], [c['name'] for c in d.get('components', []) if c.get('ok')])
"

echo "=== 2. MCP Streamable HTTP (initialize + tools/list + all 6 tools/call) ==="
mcp_call() {
  local payload="$1"
  curl -sf -X POST "${BASE_URL}/api/mcp" \
    -H "Content-Type: application/json" \
    -H "Accept: application/json, text/event-stream" \
    -H "User-Agent: codex-cli/0.149.1" \
    -d "${payload}"
}

mcp_call '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"verify-e2e","version":"1.0"}}}' >/dev/null

mcp_call '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' | python3 -c "
import sys, json
d = json.load(sys.stdin)
names = sorted(t['name'] for t in d['result']['tools'])
expected = ['kb_read', 'kb_search', 'kb_tree', 'kb_upsert', 'skill_read', 'skill_search']
assert names == expected, f'expected {expected}, got {names}'
print('MCP tools verified:', names)
"

mcp_call '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"kb_tree","arguments":{}}}' | python3 -c "
import sys, json
d = json.load(sys.stdin)
txt = d['result']['content'][0]['text']
assert 'welcome.md' in txt
print('MCP kb_tree verified')
"

mcp_call '{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"kb_upsert","arguments":{"path":"e2e/smoke-cn.md","content":"---\ntitle: 自动化端到端测试文档\ntags: [e2e, mysql]\nsummary: 测试 MySQL ngram 中文检索与 MCP 回写闭环。\n---\n\n# 自动化测试\n\n## 测试章节\n\n验证微服务架构下的中文全文检索与 Git 自动提交。\n","commit_message":"test: e2e mcp upsert"}}}' | python3 -c "
import sys, json
d = json.load(sys.stdin)
txt = d['result']['content'][0]['text']
assert 'commit_sha' in txt, txt
print('MCP kb_upsert verified')
"

mcp_call '{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"kb_search","arguments":{"query":"中文全文检索","top_k":5}}}' | python3 -c "
import sys, json
d = json.load(sys.stdin)
txt = d['result']['content'][0]['text']
assert 'smoke-cn.md' in txt, txt
print('MCP kb_search (Chinese) verified')
"

mcp_call '{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"kb_read","arguments":{"path":"knowledge/e2e/smoke-cn.md","section":"测试章节"}}}' | python3 -c "
import sys, json
d = json.load(sys.stdin)
txt = d['result']['content'][0]['text']
assert '验证微服务架构下的中文全文检索' in txt, txt
print('MCP kb_read (section) verified')
"

mcp_call '{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"skill_search","arguments":{"query":"quickstart"}}}' | python3 -c "
import sys, json
d = json.load(sys.stdin)
txt = d['result']['content'][0]['text']
assert 'kb-quickstart' in txt, txt
print('MCP skill_search verified')
"

mcp_call '{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"skill_read","arguments":{"slug":"kb-quickstart","file":"scripts/hello.sh"}}}' | python3 -c "
import sys, json
d = json.load(sys.stdin)
txt = d['result']['content'][0]['text']
assert 'Knowledge Base Skill Hub' in txt, txt
print('MCP skill_read verified')
"

echo "=== 3. MinIO Asset Upload & Download ==="
printf '\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15c4' > /tmp/kb_test_1x1.png
ASSET_URL=$(curl -sf -F "file=@/tmp/kb_test_1x1.png;type=image/png" "${BASE_URL}/api/v1/assets/upload" | python3 -c "import sys,json; print(json.load(sys.stdin)['url'])")
rm -f /tmp/kb_test_1x1.png
STATUS_CODE=$(curl -s -o /dev/null -w "%{http_code}" "${BASE_URL}${ASSET_URL}")
test "${STATUS_CODE}" = "200"
echo "MinIO upload & download verified: ${ASSET_URL}"

echo "=== 4. Git History, Diff, Tag & Rollback ==="
curl -sf -X PUT "${BASE_URL}/api/v1/documents/content" \
  -H "Content-Type: application/json" \
  -d '{"path":"knowledge/e2e/smoke-cn.md","content_md":"# 自动化测试 V2\n\n已更新内容\n","commit_message":"test: update v2"}' >/dev/null

SHAS=$(curl -sf "${BASE_URL}/api/v1/git/history?path=knowledge/e2e/smoke-cn.md&limit=5" | python3 -c "
import sys, json
c = json.load(sys.stdin)['commits']
assert len(c) >= 2
print(c[0]['sha'], c[1]['sha'])
")
SHA_NEW=$(echo "${SHAS}" | awk '{print $1}')
SHA_OLD=$(echo "${SHAS}" | awk '{print $2}')

curl -sf "${BASE_URL}/api/v1/git/diff?path=knowledge/e2e/smoke-cn.md&from_sha=${SHA_OLD}&to_sha=${SHA_NEW}" | python3 -c "
import sys, json
d = json.load(sys.stdin)
assert '+已更新内容' in d['diff'], d
print('Git diff verified')
"

curl -sf -X POST "${BASE_URL}/api/v1/git/rollback" \
  -H "Content-Type: application/json" \
  -d "{\"path\":\"knowledge/e2e/smoke-cn.md\",\"target_sha\":\"${SHA_OLD}\"}" | python3 -c "
import sys, json
d = json.load(sys.stdin)
assert '验证微服务架构下的中文全文检索' in d['document']['content_md'], d
print('Git rollback verified')
"

curl -sf -X DELETE "${BASE_URL}/api/v1/documents/content?path=knowledge/e2e/smoke-cn.md" >/dev/null

echo "=== 5. Skill Bundle & kb-sync Verification ==="
/home/yang/.local/bin/kb-sync --url "${BASE_URL}"
test -f "${HOME}/.agents/skills/kb-quickstart/SKILL.md"
test -x "${HOME}/.agents/skills/kb-quickstart/scripts/hello.sh"
test -L "${HOME}/.gemini/config/skills/kb-quickstart"
test ! -e "${HOME}/.agents/skills/deep-research-notes"
echo "kb-sync verified (local synced, symlinked, mcp-only skipped)"

echo "=== 6. External Skill Import, Check Update & Fork Verification (via Gitea test repo) ==="
curl -s -o /dev/null -X POST "http://127.0.0.1:3000/api/v1/user/repos" \
  -H "Authorization: token ${GITEA_TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{"name":"e2e-ext-skill","private":false,"auto_init":false}' || true

TMP_EXT=$(mktemp -d)
git -C "${TMP_EXT}" init -b main >/dev/null
git -C "${TMP_EXT}" config user.name "E2E"
git -C "${TMP_EXT}" config user.email "e2e@local"
mkdir -p "${TMP_EXT}/skills/ext-sample"
cat <<'EOF' > "${TMP_EXT}/skills/ext-sample/SKILL.md"
---
name: ext-sample
description: E2E external skill sample for verification of SHA pinning and upstream diff.
---

# External Sample v1
EOF
git -C "${TMP_EXT}" add -A >/dev/null
git -C "${TMP_EXT}" commit -m "v1" >/dev/null
git -C "${TMP_EXT}" remote add origin "http://gitea_admin:${GITEA_TOKEN}@127.0.0.1:3000/gitea_admin/e2e-ext-skill.git"
git -C "${TMP_EXT}" push -f -u origin main >/dev/null 2>&1

curl -sf -X POST "${BASE_URL}/api/v1/external/import" \
  -H "Content-Type: application/json" \
  -d '{"repo_url":"http://local-gitea:3000/gitea_admin/e2e-ext-skill.git","branch":"main","subdir":"skills/ext-sample","slug":"ext-sample"}' | python3 -c "
import sys, json
d = json.load(sys.stdin)
assert d['source']['slug'] == 'ext-sample'
print('External skill import verified:', d['source']['pinned_sha'][:8])
"

cat <<'EOF' > "${TMP_EXT}/skills/ext-sample/SKILL.md"
---
name: ext-sample
description: E2E external skill sample v2 updated upstream.
---

# External Sample v2
EOF
git -C "${TMP_EXT}" add -A >/dev/null
git -C "${TMP_EXT}" commit -m "v2" >/dev/null
git -C "${TMP_EXT}" push origin main >/dev/null 2>&1
rm -rf "${TMP_EXT}"

curl -sf -X POST "${BASE_URL}/api/v1/external/ext-sample/check" | python3 -c "
import sys, json
d = json.load(sys.stdin)
assert d['has_update'] is True
assert 'External Sample v2' in d['upstream_diff']
print('External skill upstream check & diff verified')
"

curl -sf -X POST "${BASE_URL}/api/v1/external/ext-sample/sync" >/dev/null
curl -sf -X POST "${BASE_URL}/api/v1/external/ext-sample/fork" \
  -H "Content-Type: application/json" \
  -d '{"target_slug":"ext-sample-forked"}' | python3 -c "
import sys, json
d = json.load(sys.stdin)
assert d['document']['path'] == 'skills/personal/ext-sample-forked/SKILL.md'
print('External skill fork verified')
"

# Clean up temporary forked skill so starter workspace stays clean
curl -sf -X DELETE "${BASE_URL}/api/v1/documents/content?path=skills/personal/ext-sample-forked/SKILL.md" >/dev/null

echo "=== 7. Verify Gitea kb-content Mirror ==="
curl -sf "http://127.0.0.1:3000/api/v1/repos/gitea_admin/kb-content/commits?limit=5" | python3 -c "
import sys, json
c = json.load(sys.stdin)
assert len(c) > 0, 'kb-content has no commits yet'
print('Gitea kb-content mirror verified, latest commit:', c[0]['sha'][:8])
"

echo "ALL E2E CHECKS PASSED!"
