package gitrepo

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

var (
	ErrInvalidPath = errors.New("invalid repository relative path")
	ErrNotFound    = errors.New("file not found in repository")
)

// BinaryPointer represents metadata stored in Git when a large (>2MB) skill binary lives in MinIO.
type BinaryPointer struct {
	KBBinaryPointer int    `json:"kb_binary_pointer"`
	StorageKey      string `json:"storage_key"`
	SHA256          string `json:"sha256"`
	SizeBytes       int64  `json:"size_bytes"`
	ContentType     string `json:"content_type"`
	Executable      bool   `json:"executable"`
}

// ParseBinaryPointer checks if file content is a KB MinIO binary pointer JSON file.
func ParseBinaryPointer(data []byte) (BinaryPointer, bool) {
	trimmed := bytes.TrimSpace(data)
	if !bytes.HasPrefix(trimmed, []byte(`{"kb_binary_pointer"`)) {
		return BinaryPointer{}, false
	}
	var ptr BinaryPointer
	if err := json.Unmarshal(trimmed, &ptr); err != nil || ptr.KBBinaryPointer != 1 || ptr.StorageKey == "" {
		return BinaryPointer{}, false
	}
	return ptr, true
}

// MarshalBinaryPointer serializes a BinaryPointer for storage in Git.
func MarshalBinaryPointer(ptr BinaryPointer) []byte {
	ptr.KBBinaryPointer = 1
	b, _ := json.Marshal(ptr)
	return append(b, '\n')
}

// Repo manages the Git Single Source of Truth (SSOT) workspace.
type Repo struct {
	dir        string
	remoteURL  string
	rdb        *redis.Client
	localMu    sync.Mutex
	pushMu     sync.Mutex
	onPushDone func(ctx context.Context, sha, status, detail string)
}

// FileEntry describes a file on disk inside the Git repository.
type FileEntry struct {
	RelPath    string
	Content    []byte
	SizeBytes  int64
	SHA256     string
	Executable bool
	ModTime    time.Time
}

// CommitInfo describes a Git commit entry.
type CommitInfo struct {
	SHA      string
	ShortSHA string
	Author   string
	Date     string
	Message  string
	Tags     []string
}

// DiffResult contains unified diff and old/new file contents.
type DiffResult struct {
	Diff       string
	OldContent string
	NewContent string
	FromSHA    string
	ToSHA      string
}

// StarterAgentIntegrationGuide returns the canonical public guide markdown for three-agent integration.
func StarterAgentIntegrationGuide() string {
	const raw = `---
title: 三端 Agent 接入与联调指南
tags: [codex, antigravity, deepseek-harness, mcp, kb-sync]
visibility: public
summary: 详解 Remote MCP 与 kb-sync CLI 的分工、一键安装方式、公开/私有 Token 鉴权策略，以及 Codex、Antigravity、DeepSeek Harness 的接入步骤。
---

# 三端 Agent 接入与联调指南

本平台通过 **两条互补通道** 为本地与远程 Coding Agent 赋能：

| 通道 | 协议 / 工具 | 适用内容 | 鉴权策略 |
| --- | --- | --- | --- |
| **在线读写维护（知识库 & Skill）** | **Remote MCP**（Streamable HTTP ''/api/mcp''，14 个工具） | 知识库文档（''kb_tree''、''kb_search''、''kb_read''、''kb_upsert''、''kb_delete''、''kb_set_visibility''）及 Skill 全生命周期维护（''skill_search''、''skill_list_files''、''skill_read''、''skill_upsert''、''skill_upsert_file''、''skill_delete_file''、''skill_delete''、''skill_tag''） | **不带 Token**：仅读取 ''visibility: public'' 公开内容，禁止写操作<br>**带 Bearer Token**：解锁团队私有内容与知识库/Skill 全量 MCP 读写维护（需 ''editor''/''admin'' + ''read_write''） |
| **本地 Skill 与脚本同步** | **''kb-sync'' CLI**（轻量 Go 单文件命令行工具） | ''delivery: local'' 的高频 Skill（含 ''scripts/''、''references/'' 及二进制可执行工具） | **不带 Token**：仅拉取公开 Skill<br>**带 ''--token''**：拉取公开 + 团队私有 Skill |

---

## 一、''kb-sync'' 是什么？怎么在本机安装？

**''kb-sync''** 是本平台自带的 **本地 Skill 同步命令行工具**（纯静态编译 Go 二进制，零运行时依赖）。
现代 Coding Agent 往往需要在本地直接执行 Skill 目录下的 ''scripts/*.sh''、''*.py'' 或二进制工具，因此需要通过 ''kb-sync'' 把平台上的 ''delivery: local'' Skill 同步到本地目录：

* **共享目录**：''~/.agents/skills/<slug>/''（**Codex** 与 **DeepSeek Harness** 原生扫描）
* **Antigravity 软链目录**：''~/.gemini/config/skills/<slug>/''（**Antigravity ''agy''** 全局扫描）
* 同时自动跳过 ''delivery: mcp-only'' 的长尾 Skill，避免撑爆 Agent 初始提示词上下文预算；且通过 ''.kb-managed.json'' 精准跟踪托管条目，**不会删除你手工安装的其他 Skill**。

### 1.1 一键安装 ''kb-sync''（Windows / Linux / macOS）

**Windows（PowerShell 一键安装）**：会自动识别 ''amd64'' / ''arm64'' 架构、下载 ''kb-sync.exe'' 至 ''$HOME\.local\bin\kb-sync.exe'' 并自动写入用户 ''PATH''：

~~~powershell
irm http://192.168.137.240:3800/api/cli/install.ps1 | iex
~~~

> 如果在 Windows 上使用 **Git Bash / MSYS2**，也可以直接执行下方 ''install.sh''，脚本同样会自动识别并安装 ''kb-sync.exe''。

**Linux / macOS（Shell 一键安装）**：会自动识别系统架构并安装至 ''~/.local/bin/kb-sync''：

~~~bash
curl -fsSL http://192.168.137.240:3800/api/cli/install.sh | sh
~~~

> 如果 ''~/.local/bin'' 尚未加入 ''PATH''，请在 ''~/.bashrc'' 或 ''~/.zshrc'' 中追加：''export PATH="$HOME/.local/bin:$PATH"''。

### 1.2 使用 ''kb-sync'' 同步 Skill

~~~bash
# 1. 仅预览可同步清单（不写入磁盘）
kb-sync --url http://192.168.137.240:3800 --dry-run

# 2. 公开模式（免凭证，仅拉取 visibility: public 的本地 Skill）
kb-sync --url http://192.168.137.240:3800

# 3. 私有模式（Linux/macOS/Git Bash）
export KB_AUTH_TOKEN="kb_pat_你的个人Token"
kb-sync --url http://192.168.137.240:3800
# Windows PowerShell 写法：
# $env:KB_AUTH_TOKEN = "kb_pat_你的个人Token"; kb-sync --url http://192.168.137.240:3800
# 或显式传参（全平台通用）：
kb-sync --url http://192.168.137.240:3800 --token "kb_pat_你的个人Token"
~~~

---

## 二、获取个人访问 Token（仅访问公开内容可跳过）

1. 在 Web 控制台右上角点击 **“登录”**（默认管理员 ''admin'' / ''admin123''，或使用管理员为你分配的账户）。
2. 登录后点击右上角 **“个人 Token”**，创建一个新 Token（''read'' 仅检索拉取；''read_write'' 支持知识库与 Skill 全量 MCP 读写维护、可见性切换及版本打标）。
3. 复制生成的 ''kb_pat_...'' Token（仅在创建时显示一次）并写入本地环境变量：

~~~bash
# Linux / macOS（建议写入 ~/.bashrc 或 ~/.zshrc）
export KB_AUTH_TOKEN="kb_pat_你的个人Token"

# Windows PowerShell（当前会话生效，或通过 [Environment]::SetEnvironmentVariable 持久化）
$env:KB_AUTH_TOKEN = "kb_pat_你的个人Token"
~~~

---

## 三、三端 Agent MCP 接入配置

### 1. Codex CLI

~~~bash
# 公开免密接入（仅可查询 public 内容）：
codex mcp add local-kb --url http://192.168.137.240:3800/api/mcp

# 私有 + 读写接入（推荐：先导出 KB_AUTH_TOKEN 环境变量）：
codex mcp add local-kb --url http://192.168.137.240:3800/api/mcp --bearer-token-env-var KB_AUTH_TOKEN

# 查看状态：
codex mcp list
~~~

### 2. Antigravity (''agy'')

编辑 ''~/.gemini/config/mcp_config.json''（若仅访问公开内容可省略 ''headers''）：

~~~json
{
  "mcpServers": {
    "local-kb": {
      "url": "http://192.168.137.240:3800/api/mcp",
      "headers": {
        "Authorization": "Bearer kb_pat_你的个人Token"
      }
    }
  }
}
~~~

> 配置 ''headers.Authorization'' 后即可直接通过 MCP 读写团队私有知识库与 Skill；同时可用 ''kb-sync'' 将 ''delivery: local'' Skill 同步至 ''~/.gemini/config/skills/''。

### 3. DeepSeek Harness (''dsh'')

编辑 ''~/.dsh/profiles/web/cordis.patch.yml''（注意使用 ''- insert:'' 补丁语法，并先导出 ''KB_AUTH_TOKEN''）：

~~~yaml
- insert:
    - id: mcp-kb
      name: '@deepseek-ai/dsh-mcp-client'
      config:
        serverName: kb
        transport: streamable-http
        url: http://192.168.137.240:3800/api/mcp
        # 如需访问团队私有资源并开启知识库 + Skill 全量读写，配置如下请求头并导出 KB_AUTH_TOKEN：
        headers:
          Authorization: !!js "''Bearer '' + (process.env.KB_AUTH_TOKEN || '''')"
~~~

---

## 四、常用内置 MCP 工具速查（共 14 个读写工具）

### 知识库工具（6 个）
* ''kb_tree(path?, depth?)''：浏览知识库与 Skill 分层目录树与一句话摘要
* ''kb_search(query, top_k?, domain?)''：基于 MySQL 8.0 ''ngram'' 的中英文混合检索
* ''kb_read(path, section?)''：读取完整知识库文档或指定章节
* ''kb_upsert(path, content, visibility?, commit_message?)''：创建或更新知识文档并生成 Git Commit（需 ''editor''/''admin'' + ''read_write''）
* ''kb_delete(path, commit_message?)''：删除指定 ''.md'' 知识文档（需 ''editor''/''admin'' + ''read_write''）
* ''kb_set_visibility(path?, slug?, scope?, visibility)''：切换知识文档或 Skill 的 ''public'' / ''private'' 可见性

### Skill 读写与版本管理（8 个，支持 Agent 直接维护 Skill）
* ''skill_search(query?, tag?, scope?)''：发现可用 Skill 摘要
* ''skill_list_files(slug, scope?)''：列出 Skill 目录树下全部文件元数据（含大小、二进制标识、可执行位）
* ''skill_read(slug, file?, scope?, include_base64?)''：读取 ''SKILL.md''、''scripts/''、''references/'' 或按需读取 <=2MB 二进制 Base64
* ''skill_upsert(slug, content, scope?, visibility?, files?, commit_message?)''：创建或更新 Skill（可同时批量提交附属脚本/参考/二进制文件，''editor''/''admin'' + ''read_write''）
* ''skill_upsert_file(slug, rel_path, content?, content_base64?, scope?, executable?, is_binary?, content_type?, commit_message?)''：新增或更新 Skill 内单个文本/脚本/二进制文件
* ''skill_delete_file(slug, rel_path, scope?, commit_message?)''：删除 Skill 内单个附属文件（''SKILL.md'' 除外）
* ''skill_delete(slug, scope?, commit_message?)''：删除整个 Skill 目录与索引
* ''skill_tag(slug, version, scope?, message?)''：为 Skill 打 Git 版本 Tag（如 ''v1.0.0''）

### Agent 典型维护闭环
1. **知识库沉淀**：''kb_tree'' / ''kb_search'' 检索现状 -> ''kb_read'' 精读 -> ''kb_upsert'' 创建/更新文档 -> 按需 ''kb_set_visibility'' 设公开或 ''kb_delete'' 清理过期文档。
2. **Skill 在线维护与本地同步**：''skill_upsert'' 一次写入 ''SKILL.md'' 及 ''scripts/''、''references/'' -> ''skill_upsert_file'' 补充或更新脚本/二进制 -> ''skill_tag'' 发布 ''v1.0.0'' -> 本地执行 ''kb-sync'' 同步到 ''~/.agents/skills/'' 与 ''~/.gemini/config/skills/''。

---

## 五、常见问题排查（FAQ）

* **提示 ''Permission denied: this resource is private''**：当前请求未携带有效 Token 且目标文档/Skill 为 ''private''，请配置 ''KB_AUTH_TOKEN'' 或在 Web 端将其切换为 **公开**（或调用 ''kb_set_visibility'' 切换）。
* **提示 MCP 写工具权限不足（''kb_upsert'' / ''kb_delete'' / ''kb_set_visibility'' / ''skill_upsert'' / ''skill_upsert_file'' / ''skill_delete_file'' / ''skill_delete'' / ''skill_tag''）**：确认当前签发 Token 的账户角色为 ''editor'' 或 ''admin''，且 Token 作用域包含 ''read_write''。
* **如何通过 MCP 上传/读取 Skill 中的二进制文件**：<=2MB 的二进制资产可直接通过 ''skill_upsert_file'' 传入 ''content_base64''（或 ''skill_upsert'' 的 ''files[]''），读取时传 ''include_base64: true''；>2MB 大文件请通过 Web 端或 ''POST /api/v1/skills/{slug}/upload'' 上传并由 ''kb-sync'' 下载到本地。
* **执行 ''kb-sync'' 后部分 Skill 未出现在本地**：检查该 Skill 的 Frontmatter 是否设置了 ''delivery: mcp-only''（该模式仅通过 MCP 按需加载），或该 Skill 为私有且执行时未传入 ''KB_AUTH_TOKEN'' / ''--token''。
`
	return strings.ReplaceAll(raw, "''", "`")
}

// StarterWelcomeDoc returns the canonical getting-started welcome markdown.
func StarterWelcomeDoc() string {
	return `---
title: Knowledge Base & Skill Hub 总览
tags: [architecture, getting-started, mcp]
visibility: public
summary: 本地知识库与多端 Agent Skill 统一管理平台快速入门指南，支持 Codex、Antigravity 与 DeepSeek Harness。
---

# Knowledge Base & Skill Hub 总览

欢迎使用基于 **trpc-go + Polaris + MySQL 8.0 + Git SSOT + MinIO** 构建的 AI 原生知识库与 Skill 管理平台。

## 核心架构

` + "```mermaid" + `
flowchart LR
  Agents["Codex / Antigravity / DSH"] -->|"Streamable HTTP (/api/mcp, 14 Tools)"| GW["kb-gateway (:18180)"]
  Agents -->|"kb-sync CLI"| Bundle["/api/skills/bundle.tar.gz"]
  Web["Web IDE (:3800)"] --> GW
  GW -->|"tRPC + Polaris"| Svc["kb-service (:19103)"]
  Svc --> Git["Git SSOT + Gitea"]
  Svc --> MySQL["MySQL 8.0 ngram"]
  Svc --> MinIO["MinIO S3"]
` + "```" + `

## 核心特性

1. **Git 作为单一事实来源（SSOT）**：每次保存自动生成 Git Commit，支持 Diff 对比、SemVer Tag 与一键回滚。
2. **多用户 RBAC 与公私分级**：支持管理员分配账户（` + "`admin` / `editor` / `viewer`" + `）；标记为 ` + "`visibility: public`" + ` 的资源可免凭证公开查看与拉取，私有资源通过个人 Token 安全授权。
3. **多端 Skill 目录与二进制分发**：支持 Skill 嵌套目录树与任意二进制可执行文件上传，并通过 ` + "`kb-sync`" + ` 一键同步至 ` + "`~/.agents/skills`" + ` 与 ` + "`~/.gemini/config/skills`" + `。
4. **知识库 & Skill 全量 Agent 读写闭环**：内置 **14 个 MCP 工具**，Agent 既可通过 ` + "`kb_tree`" + `、` + "`kb_search`" + `、` + "`kb_read`" + `、` + "`kb_upsert`" + `、` + "`kb_delete`" + `、` + "`kb_set_visibility`" + ` 维护知识库，也可直接调用 ` + "`skill_search`" + `、` + "`skill_list_files`" + `、` + "`skill_read`" + `、` + "`skill_upsert`" + `、` + "`skill_upsert_file`" + `、` + "`skill_delete_file`" + `、` + "`skill_delete`" + `、` + "`skill_tag`" + ` 在线维护 Skill 与发布版本。详见 [三端 Agent 接入与联调指南](knowledge/guides/agent-integration.md)。
`
}

// StarterQuickstartUsage returns the canonical kb-quickstart references/usage.md content.
func StarterQuickstartUsage() string {
	return `# KB Quickstart Reference

- Local skills are synced into ` + "`~/.agents/skills/<slug>`" + ` and symlinked into ` + "`~/.gemini/config/skills/<slug>`" + `.
- Public skills (` + "`visibility: public`" + `) sync without credentials; private skills require ` + "`KB_AUTH_TOKEN`" + ` or ` + "`--token`" + `.
- Skills marked with ` + "`delivery: mcp-only`" + ` remain remote and are fetched on demand via ` + "`skill_read`" + `.
- Local agents with a ` + "`read_write`" + ` Bearer token can create, update, tag, and delete skills directly via MCP (` + "`skill_upsert`" + `, ` + "`skill_upsert_file`" + `, ` + "`skill_tag`" + `, ` + "`skill_delete_file`" + `, ` + "`skill_delete`" + `) and pull updates locally with ` + "`kb-sync`" + `.
`
}

// StarterDeepResearchSkill returns the canonical deep-research-notes SKILL.md content.
func StarterDeepResearchSkill() string {
	return `---
name: deep-research-notes
description: Use this MCP-only skill when synthesizing long-tail research notes directly via skill_read without bloating local agent skill catalogs.
delivery: mcp-only
visibility: private
tags:
  - research
  - mcp-only
---

# Deep Research Notes (MCP-Only)

This skill is intentionally configured with ` + "`delivery: mcp-only`" + ` and ` + "`visibility: private`" + ` so ` + "`kb-sync`" + ` skips writing it to local agent directories, while authorized agents can discover it via ` + "`skill_search`" + `, inspect its bundle via ` + "`skill_list_files`" + ` / ` + "`skill_read`" + `, and maintain or extend it directly via ` + "`skill_upsert`" + ` / ` + "`skill_upsert_file`" + `.
`
}

// New creates a Repo manager and ensures the Git directory is initialized with starter content if empty.
func New(dir string, remoteURL string, rdb *redis.Client) (*Repo, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	r := &Repo{
		dir:       absDir,
		remoteURL: strings.TrimSpace(remoteURL),
		rdb:       rdb,
	}
	if err := r.initIfNeeded(context.Background()); err != nil {
		return nil, err
	}
	return r, nil
}

// SetPushCallback registers an optional callback invoked after async remote push completes.
func (r *Repo) SetPushCallback(fn func(ctx context.Context, sha, status, detail string)) {
	r.onPushDone = fn
}

// Dir returns the absolute path of the Git workspace.
func (r *Repo) Dir() string {
	return r.dir
}

// SanitizeRelPath validates and normalizes a repository-relative path.
func SanitizeRelPath(p string) (string, error) {
	p = strings.TrimSpace(strings.ReplaceAll(p, "\\", "/"))
	p = strings.TrimPrefix(p, "/")
	if p == "" {
		return "", ErrInvalidPath
	}
	clean := filepath.ToSlash(filepath.Clean(p))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.Contains(clean, "/../") {
		return "", ErrInvalidPath
	}
	parts := strings.Split(clean, "/")
	for _, seg := range parts {
		if seg == "" || seg == ".git" || seg == "." || seg == ".." {
			return "", ErrInvalidPath
		}
	}
	return clean, nil
}

// ClassifyPath derives kind (skill|kb), scope (personal|external|knowledge), and slug from a normalized path.
func ClassifyPath(relPath string) (kind string, scope string, slug string, ok bool) {
	parts := strings.Split(relPath, "/")
	if len(parts) >= 4 && parts[0] == "skills" && (parts[1] == "personal" || parts[1] == "external") {
		return "skill", parts[1], parts[2], true
	}
	if len(parts) >= 2 && parts[0] == "knowledge" && strings.HasSuffix(relPath, ".md") {
		s := strings.TrimPrefix(relPath, "knowledge/")
		s = strings.TrimSuffix(s, ".md")
		return "kb", "knowledge", s, true
	}
	return "", "", "", false
}

func (r *Repo) withWriteLock(ctx context.Context, fn func() error) error {
	r.localMu.Lock()
	defer r.localMu.Unlock()

	if r.rdb != nil {
		lockKey := "kb:git:write_lock"
		lockVal := uuid.NewString()
		deadline := time.Now().Add(15 * time.Second)
		acquired := false
		for time.Now().Before(deadline) {
			ok, err := r.rdb.SetNX(ctx, lockKey, lockVal, 30*time.Second).Result()
			if err != nil {
				break
			}
			if ok {
				acquired = true
				break
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(60 * time.Millisecond):
			}
		}
		if acquired {
			defer func() {
				_, _ = r.rdb.Eval(context.Background(), `if redis.call("get", KEYS[1]) == ARGV[1] then return redis.call("del", KEYS[1]) else return 0 end`, []string{lockKey}, lockVal).Result()
			}()
		}
	}
	return fn()
}

func (r *Repo) initIfNeeded(ctx context.Context) error {
	if err := os.MkdirAll(r.dir, 0o755); err != nil {
		return err
	}
	gitDir := filepath.Join(r.dir, ".git")
	if _, err := os.Stat(gitDir); os.IsNotExist(err) {
		if _, err := r.runGit(ctx, "init", "-b", "main"); err != nil {
			if _, err2 := r.runGit(ctx, "init"); err2 != nil {
				return err2
			}
			_, _ = r.runGit(ctx, "checkout", "-B", "main")
		}
	}
	_, _ = r.runGit(ctx, "config", "user.name", "KB Bot")
	_, _ = r.runGit(ctx, "config", "user.email", "kb-bot@localhost")

	if r.remoteURL != "" {
		existing, err := r.runGit(ctx, "remote", "get-url", "origin")
		if err != nil {
			_, _ = r.runGit(ctx, "remote", "add", "origin", r.remoteURL)
		} else if strings.TrimSpace(existing) != r.remoteURL {
			_, _ = r.runGit(ctx, "remote", "set-url", "origin", r.remoteURL)
		}
	}

	if _, err := r.runGit(ctx, "rev-parse", "--verify", "HEAD"); err != nil {
		if err := r.seedStarterContent(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (r *Repo) seedStarterContent(ctx context.Context) error {
	starters := []struct {
		path       string
		content    string
		executable bool
	}{
		{
			path:    "knowledge/getting-started/welcome.md",
			content: StarterWelcomeDoc(),
		},
		{
			path:    "knowledge/guides/agent-integration.md",
			content: StarterAgentIntegrationGuide(),
		},
		{
			path: "skills/personal/kb-quickstart/SKILL.md",
			content: `---
name: kb-quickstart
description: Use this skill when onboarding a developer or verifying that local skill syncing works across Codex, Antigravity, and DeepSeek Harness.
delivery: local
visibility: public
tags:
  - quickstart
  - onboarding
---

# KB Quickstart

Use this skill to verify local bundle execution and reference lookup.

## Steps

1. Run the bundled greeting script: [hello.sh](./scripts/hello.sh)
2. Consult [usage.md](./references/usage.md) for local sync verification tips.
`,
		},
		{
			path:       "skills/personal/kb-quickstart/scripts/hello.sh",
			executable: true,
			content: `#!/usr/bin/env bash
set -euo pipefail
echo "Knowledge Base Skill Hub: local script execution OK ($(date -Iseconds))"
`,
		},
		{
			path:    "skills/personal/kb-quickstart/references/usage.md",
			content: StarterQuickstartUsage(),
		},
		{
			path:    "skills/personal/deep-research-notes/SKILL.md",
			content: StarterDeepResearchSkill(),
		},
		{
			path:    "skills-manifest.yaml",
			content: "version: 1\nexternal_sources: []\n",
		},
	}

	for _, item := range starters {
		full := filepath.Join(r.dir, filepath.FromSlash(item.path))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		mode := fs.FileMode(0o644)
		if item.executable {
			mode = 0o755
		}
		if err := os.WriteFile(full, []byte(item.content), mode); err != nil {
			return err
		}
		if item.executable {
			_ = os.Chmod(full, 0o755)
		}
	}
	if _, err := r.runGit(ctx, "add", "-A"); err != nil {
		return err
	}
	if _, err := r.runGit(ctx, "commit", "-m", "chore: initialize knowledge base starter content"); err != nil {
		return err
	}
	r.triggerAsyncPush()
	return nil
}

// WriteFile writes content to relPath, preserves executable bit if set, and creates a Git commit.
func (r *Repo) WriteFile(ctx context.Context, relPath string, content []byte, executable bool, commitMsg string) (string, error) {
	norm, err := SanitizeRelPath(relPath)
	if err != nil {
		return "", err
	}
	if commitMsg == "" {
		commitMsg = "docs: update " + norm
	}

	var sha string
	err = r.withWriteLock(ctx, func() error {
		full := filepath.Join(r.dir, filepath.FromSlash(norm))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		mode := fs.FileMode(0o644)
		if executable {
			mode = 0o755
		}
		if err := os.WriteFile(full, content, mode); err != nil {
			return err
		}
		if executable {
			_ = os.Chmod(full, 0o755)
		}
		if _, err := r.runGit(ctx, "add", "--", norm); err != nil {
			return err
		}
		if _, err := r.runGit(ctx, "diff", "--cached", "--quiet"); err == nil {
			head, errHead := r.HeadSHA(ctx)
			if errHead == nil {
				sha = head
				return nil
			}
		}
		if _, err := r.runGit(ctx, "commit", "-m", commitMsg); err != nil {
			return err
		}
		head, err := r.HeadSHA(ctx)
		if err != nil {
			return err
		}
		sha = head
		return nil
	})
	if err != nil {
		return "", err
	}
	r.triggerAsyncPush()
	return sha, nil
}

// WriteSkillBatch writes multiple files inside a skill folder in a single atomic commit.
func (r *Repo) WriteSkillBatch(ctx context.Context, prefix string, files []FileEntry, commitMsg string) (string, error) {
	normPrefix, err := SanitizeRelPath(prefix)
	if err != nil {
		return "", err
	}
	var sha string
	err = r.withWriteLock(ctx, func() error {
		targetDir := filepath.Join(r.dir, filepath.FromSlash(normPrefix))
		if err := os.RemoveAll(targetDir); err != nil {
			return err
		}
		for _, f := range files {
			rel, err := SanitizeRelPath(f.RelPath)
			if err != nil {
				return err
			}
			full := filepath.Join(targetDir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				return err
			}
			mode := fs.FileMode(0o644)
			if f.Executable {
				mode = 0o755
			}
			if err := os.WriteFile(full, f.Content, mode); err != nil {
				return err
			}
			if f.Executable {
				_ = os.Chmod(full, 0o755)
			}
		}
		if _, err := r.runGit(ctx, "add", "-A", "--", normPrefix); err != nil {
			return err
		}
		if _, err := r.runGit(ctx, "diff", "--cached", "--quiet"); err == nil {
			head, errHead := r.HeadSHA(ctx)
			if errHead == nil {
				sha = head
				return nil
			}
		}
		if _, err := r.runGit(ctx, "commit", "-m", commitMsg); err != nil {
			return err
		}
		head, err := r.HeadSHA(ctx)
		if err != nil {
			return err
		}
		sha = head
		return nil
	})
	if err != nil {
		return "", err
	}
	r.triggerAsyncPush()
	return sha, nil
}

// DeletePath removes a file or directory and commits the deletion.
func (r *Repo) DeletePath(ctx context.Context, relPath string, commitMsg string) (string, error) {
	norm, err := SanitizeRelPath(relPath)
	if err != nil {
		return "", err
	}
	if commitMsg == "" {
		commitMsg = "docs: remove " + norm
	}
	var sha string
	err = r.withWriteLock(ctx, func() error {
		full := filepath.Join(r.dir, filepath.FromSlash(norm))
		if _, err := os.Stat(full); os.IsNotExist(err) {
			return ErrNotFound
		}
		if err := os.RemoveAll(full); err != nil {
			return err
		}
		if _, err := r.runGit(ctx, "add", "-A", "--", norm); err != nil {
			return err
		}
		if _, err := r.runGit(ctx, "diff", "--cached", "--quiet"); err == nil {
			head, errHead := r.HeadSHA(ctx)
			if errHead == nil {
				sha = head
				return nil
			}
		}
		if _, err := r.runGit(ctx, "commit", "-m", commitMsg); err != nil {
			return err
		}
		head, err := r.HeadSHA(ctx)
		if err != nil {
			return err
		}
		sha = head
		return nil
	})
	if err != nil {
		return "", err
	}
	r.triggerAsyncPush()
	return sha, nil
}

// ReadFile reads a file from the working tree.
func (r *Repo) ReadFile(relPath string) (FileEntry, error) {
	norm, err := SanitizeRelPath(relPath)
	if err != nil {
		return FileEntry{}, err
	}
	full := filepath.Join(r.dir, filepath.FromSlash(norm))
	info, err := os.Stat(full)
	if err != nil {
		if os.IsNotExist(err) {
			return FileEntry{}, ErrNotFound
		}
		return FileEntry{}, err
	}
	if info.IsDir() {
		return FileEntry{}, ErrInvalidPath
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return FileEntry{}, err
	}
	sum := sha256.Sum256(data)
	return FileEntry{
		RelPath:    norm,
		Content:    data,
		SizeBytes:  info.Size(),
		SHA256:     hex.EncodeToString(sum[:]),
		Executable: info.Mode()&0o111 != 0,
		ModTime:    info.ModTime(),
	}, nil
}

// WalkPrefix lists all files under a repository prefix (or the entire repo if prefix is empty).
func (r *Repo) WalkPrefix(prefix string) ([]FileEntry, error) {
	root := r.dir
	if prefix != "" {
		norm, err := SanitizeRelPath(prefix)
		if err != nil {
			return nil, err
		}
		root = filepath.Join(r.dir, filepath.FromSlash(norm))
	}
	if _, err := os.Stat(root); os.IsNotExist(err) {
		return nil, nil
	}
	var entries []FileEntry
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(r.dir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		entries = append(entries, FileEntry{
			RelPath:    rel,
			Content:    data,
			SizeBytes:  info.Size(),
			SHA256:     hex.EncodeToString(sum[:]),
			Executable: info.Mode()&0o111 != 0,
			ModTime:    info.ModTime(),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].RelPath < entries[j].RelPath
	})
	return entries, nil
}

// HeadSHA returns the current HEAD commit hash.
func (r *Repo) HeadSHA(ctx context.Context) (string, error) {
	out, err := r.runGit(ctx, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// ListHistory returns git log commits optionally filtered by path.
func (r *Repo) ListHistory(ctx context.Context, relPath string, limit int) ([]CommitInfo, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	args := []string{"log", fmt.Sprintf("-n%d", limit), "--pretty=format:%H%x1f%h%x1f%an%x1f%aI%x1f%s%x1f%D"}
	if relPath != "" {
		norm, err := SanitizeRelPath(relPath)
		if err != nil {
			return nil, err
		}
		args = append(args, "--follow", "--", norm)
	}
	out, err := r.runGit(ctx, args...)
	if err != nil {
		return nil, err
	}
	var commits []CommitInfo
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.Split(line, "\x1f")
		if len(parts) < 5 {
			continue
		}
		var tags []string
		if len(parts) >= 6 && parts[5] != "" {
			for _, ref := range strings.Split(parts[5], ",") {
				ref = strings.TrimSpace(ref)
				if strings.HasPrefix(ref, "tag: ") {
					tags = append(tags, strings.TrimPrefix(ref, "tag: "))
				}
			}
		}
		commits = append(commits, CommitInfo{
			SHA:      parts[0],
			ShortSHA: parts[1],
			Author:   parts[2],
			Date:     parts[3],
			Message:  parts[4],
			Tags:     tags,
		})
	}
	return commits, nil
}

// GetDiff returns the unified diff and old/new content for a file between two SHAs (or commit vs its parent).
func (r *Repo) GetDiff(ctx context.Context, relPath string, fromSHA string, toSHA string) (DiffResult, error) {
	norm, err := SanitizeRelPath(relPath)
	if err != nil {
		return DiffResult{}, err
	}
	if toSHA == "" {
		toSHA = "HEAD"
	}
	if fromSHA == "" {
		fromSHA = toSHA + "~1"
	}

	newContent, _ := r.showFileAt(ctx, toSHA, norm)
	oldContent, errOld := r.showFileAt(ctx, fromSHA, norm)
	var diffOut string
	if errOld != nil {
		diffOut, _ = r.runGit(ctx, "show", "--format=", toSHA, "--", norm)
	} else {
		diffOut, _ = r.runGit(ctx, "diff", fromSHA, toSHA, "--", norm)
	}
	return DiffResult{
		Diff:       diffOut,
		OldContent: oldContent,
		NewContent: newContent,
		FromSHA:    fromSHA,
		ToSHA:      toSHA,
	}, nil
}

func (r *Repo) showFileAt(ctx context.Context, sha string, normPath string) (string, error) {
	if !isValidRef(sha) {
		return "", errors.New("invalid git ref")
	}
	out, err := r.runGit(ctx, "show", fmt.Sprintf("%s:%s", sha, normPath))
	if err != nil {
		return "", err
	}
	return out, nil
}

// Rollback restores relPath to targetSHA and creates a new commit.
func (r *Repo) Rollback(ctx context.Context, relPath string, targetSHA string) (string, []byte, error) {
	norm, err := SanitizeRelPath(relPath)
	if err != nil {
		return "", nil, err
	}
	if !isValidRef(targetSHA) {
		return "", nil, errors.New("invalid git sha")
	}
	var content []byte
	var newSHA string
	err = r.withWriteLock(ctx, func() error {
		oldStr, err := r.showFileAt(ctx, targetSHA, norm)
		if err != nil {
			return fmt.Errorf("file %s not found at %s: %w", norm, targetSHA, err)
		}
		content = []byte(oldStr)
		full := filepath.Join(r.dir, filepath.FromSlash(norm))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(full, content, 0o644); err != nil {
			return err
		}
		if _, err := r.runGit(ctx, "add", "--", norm); err != nil {
			return err
		}
		short := targetSHA
		if len(short) > 8 {
			short = short[:8]
		}
		msg := fmt.Sprintf("revert: rollback %s to %s", norm, short)
		if _, err := r.runGit(ctx, "diff", "--cached", "--quiet"); err == nil {
			head, errHead := r.HeadSHA(ctx)
			if errHead == nil {
				newSHA = head
				return nil
			}
		}
		if _, err := r.runGit(ctx, "commit", "-m", msg); err != nil {
			return err
		}
		head, err := r.HeadSHA(ctx)
		if err != nil {
			return err
		}
		newSHA = head
		return nil
	})
	if err != nil {
		return "", nil, err
	}
	r.triggerAsyncPush()
	return newSHA, content, nil
}

// CreateTag creates an annotated Git tag at current HEAD and pushes tags asynchronously.
func (r *Repo) CreateTag(ctx context.Context, tagName string, message string) (string, error) {
	if !isValidTagName(tagName) {
		return "", fmt.Errorf("invalid tag name %q", tagName)
	}
	if message == "" {
		message = "Release " + tagName
	}
	var head string
	err := r.withWriteLock(ctx, func() error {
		if _, err := r.runGit(ctx, "tag", "-a", tagName, "-m", message); err != nil {
			return err
		}
		var err error
		head, err = r.HeadSHA(ctx)
		return err
	})
	if err != nil {
		return "", err
	}
	r.triggerAsyncPush()
	return head, nil
}

// ListTagsForPrefix returns tags matching a prefix (e.g., "skill/kb-quickstart/").
func (r *Repo) ListTagsForPrefix(ctx context.Context, prefix string) ([]string, error) {
	out, err := r.runGit(ctx, "tag", "-l", prefix+"*", "--sort=-creatordate")
	if err != nil {
		return nil, err
	}
	var tags []string
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		l = strings.TrimSpace(l)
		if l != "" {
			tags = append(tags, l)
		}
	}
	return tags, nil
}

func (r *Repo) triggerAsyncPush() {
	if r.remoteURL == "" {
		return
	}
	go func() {
		r.pushMu.Lock()
		defer r.pushMu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		head, _ := r.HeadSHA(ctx)
		out, err := r.runGit(ctx, "push", "-u", "origin", "main", "--tags")
		if r.onPushDone != nil {
			if err != nil {
				r.onPushDone(ctx, head, "error", fmt.Sprintf("%v: %s", err, out))
			} else {
				r.onPushDone(ctx, head, "ok", "pushed main and tags to Gitea")
			}
		}
	}()
}

func (r *Repo) runGit(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = r.dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), fmt.Errorf("git %s failed: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

func isValidRef(ref string) bool {
	if ref == "" || strings.HasPrefix(ref, "-") || strings.ContainsAny(ref, " \t\n\r;") {
		return false
	}
	return true
}

func isValidTagName(tag string) bool {
	if tag == "" || strings.HasPrefix(tag, "-") || strings.ContainsAny(tag, " \t\n\r;~^:?*[\\") || strings.Contains(tag, "..") {
		return false
	}
	return true
}
