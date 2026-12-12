# Knowledge Base & Agent Skill Hub

基于 **tRPC-Go + PolarisMesh + MySQL 8.0 + Git SSOT + S3/GCS + React/Vite** 构建的轻量级知识库与 AI Agent Skill 管理平台。

## 核心架构

- **`kb-service`**：核心业务与 Git 唯一事实源（Git SSOT）服务（tRPC + `/app/data/repo` + MySQL `ngram` 全文索引 + MinIO/GCS/R2 大文件对象存储）。
- **`kb-gateway`**：HTTP REST 网关与 **MCP (Model Context Protocol)** Streamable HTTP 服务端，通过 PolarisMesh 服务发现调用 `kb-service`，并提供 RBAC / PAT 鉴权与 `kb-sync` CLI 分发。
- **`kb-web`**：基于 React 19 + Vite + Tailwind 的 Web 控制台，支持 Markdown/Skill 编辑、多文件草稿池、权限与 Token 管理。
- **`kb-sync`**：静态编译的本地 Skill 同步 CLI，自动将平台 Skill 同步至 Codex / DeepSeek Harness / Antigravity 本地目录。

## 本地快速启动（Docker Compose）

```bash
cp deploy/.env.example deploy/.env
# 按需修改 deploy/.env 中的 MySQL / Redis / MinIO / Polaris 地址
make docker-build
make docker-up
```

访问 `http://127.0.0.1:3800`（默认管理员账号由 `INIT_ADMIN_USER` / `INIT_ADMIN_PASSWORD` 初始化，生产环境请务必通过 Secret 覆盖）。

## 生产部署（K3s / Kubernetes）

`deploy/k8s/` 目录提供了标准化的 K3s 部署清单模板：
- `kb-service` 支持通过环境变量对接 **MinIO**、**Cloudflare R2** 或 **Google Cloud Storage (GCS S3 互操作 HMAC)**；
- 数据库与对象存储密钥均通过 K8s `Secret`（`kb-secrets` / `kb-gcs-secret`）注入，不随代码入库；
- 推送 `main` 分支后，`.github/workflows/ci.yml` 会自动运行 Go/Web 测试并构建推送 `kb-service`、`kb-gateway`、`kb-web` 镜像至 GHCR。
