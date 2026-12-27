# 贡献指南（Contributing）

感谢你参与 **TokenPulse** 的开发！在提交 Issue 或 Pull Request 前，请先阅读以下仓库协作与安全红线规范。

---

## 一、核心红线（必读）

任何改动都必须严格遵守以下设计原则：

1. **100% 纯只读、零侵入**：探针不得做本地流量代理或劫持，不得修改任何 AI 工具配置文件。
2. **严格隐私脱敏**：绝不读取、存储或上报 Prompt 正文、AI 回复内容、源码或 API Key；仅允许上报脱敏后的元数据与单向 SHA-256 哈希。

---

## 二、分支与提交规范

### 1. 分支命名

- `main`：主干稳定分支，受 CI 校验保护。
- `feat/<简短描述>`：新功能或新工具适配器（如 `feat/cursor-adapter`）。
- `fix/<简短描述>`：缺陷修复（如 `fix/ingest-dedup`）。
- `docs/<简短描述>`：文档更新。
- `refactor/<简短描述>`：重构（不改变外部行为）。
- `chore/<简短描述>` / `ci/<简短描述>`：构建、依赖或工作流调整。

### 2. 提交信息与 PR 标题规范（Conventional Commits）

Commit 与 PR 标题均需符合格式（中英文简述均可）：

```text
<type>(<scope>): <简述 / summary>
```

- **常用 `type`**：
  - `feat`：新增功能或适配器
  - `fix`：修复 Bug
  - `docs`：文档或注释修改
  - `refactor`：代码重构
  - `perf`：性能优化
  - `test`：补充或修正测试
  - `build` / `ci` / `chore`：构建脚本、Docker、GitHub Actions 或杂项维护
- **常用 `scope`**（可选）：`hub`、`agent`、`web`、`shared`、`docker`、`ci`、`docs`

示例：
- `feat(agent): 新增某工具本地日志只读适配器`
- `fix(hub): 修复多维筛选时跨时区统计偏差`
- `docs(readme): align English documentation with Chinese README`
- `ci: 添加安全扫描与 PR 标题校验工作流`

---

## 三、提交 PR 前本地自检

请在提交 PR 前执行以下检查，确保与 CI 工作流一致：

```bash
# 1. Go 代码格式、静态检查与竞态单元测试
gofmt -w ./shared ./hub ./agent
go vet ./...
go test -race -count=1 ./shared/... ./hub/... ./agent/...

# 2. 前端类型检查、单元测试与构建
cd web && npm ci && npm run typecheck && npm test && npm run build && npm run build:demo && cd ..

# 3. 安装脚本语法检查
bash -n scripts/install.sh
```

---

## 四、本地开发与 Docker 调试（无需发 Release）

日常开发或验证 Docker 打包时，**不需要**打 Git Tag 或触发 Release 流程，可按场景选择以下方式：

### 1. 原生热调试（推荐日常开发）

```bash
# 终端 1：启动 Hub（8090 端口）
go run ./hub serve --http=127.0.0.1:8090

# 终端 2：启动前端 Vite 热更新（自动代理 /api 到 8090）
cd web && npm run dev

# 终端 3：本地运行探针检测与上报
go run ./agent detect
go run ./agent run --url http://127.0.0.1:8090 --token <DEVICE_TOKEN>
```

### 2. 本机 Docker 镜像调试（不改 `docker-compose.yml`、不推 GHCR）

```bash
# 构建本地 :dev 镜像
docker build -f docker/Dockerfile.hub -t tokenpulse-hub:dev .
docker build -f docker/Dockerfile.agent -t tokenpulse-agent:dev .

# 单次验证容器内宿主机日志发现能力（不产生持久状态）
docker run --rm \
  -e AGENT_HOST_HOME=/host-home \
  -v "$HOME:/host-home:ro" \
  --entrypoint /tokenpulse-agent \
  tokenpulse-agent:dev detect
```

如需用 Compose 编排本地构建版，可在仓库根目录新建 `docker-compose.override.yml`（已加入 `.gitignore`，不会入库）覆盖 `image` 与 `build:`：

```yaml
services:
  tokenpulse-hub:
    image: tokenpulse-hub:dev
    build:
      context: .
      dockerfile: docker/Dockerfile.hub
```

随后直接执行 `docker compose up -d --build` 即可。

### 3. 远程测试机 / VPS 调试（无需发 Release）

- **本机有 Docker**：本地构建后通过 SSH 管道直接导入远程 Docker：
  ```bash
  docker build -f docker/Dockerfile.agent -t tokenpulse-agent:dev .
  docker save tokenpulse-agent:dev | gzip | ssh user@host 'gunzip | docker load'
  ```
- **本机无 Docker**：使用 `tar` / `rsync` 将源码同步至测试机后原地构建 `:dev` 镜像：
  ```bash
  tar --exclude='web/node_modules' --exclude='web/dist' -czf - shared hub agent web docker scripts go.mod go.sum \
    | ssh user@host 'tar -xzf - -C /opt/tokenpulse && cd /opt/tokenpulse && docker build -f docker/Dockerfile.hub -t tokenpulse-hub:dev .'
  ```
