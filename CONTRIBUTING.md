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

# 2. 前端类型检查与构建
cd web && npm ci && npm run typecheck && npm run build && cd ..

# 3. 安装脚本语法检查
bash -n scripts/install.sh
```
