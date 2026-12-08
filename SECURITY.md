# 安全政策（Security Policy）

## 隐私与安全承诺

TokenPulse 的核心定位是**纯只读、零侵入、隐私脱敏**的 AI 用量统计平台：

- 探针绝不上报 Prompt 正文、AI 回复、源码或 API Key；
- 协议层（`shared/protocol/privacy.go`）对所有上报字段实施严格长度与格式校验；
- 配置文件（`~/.config/tokenpulse/config.yaml`）默认以 `0600` 权限落盘。

---

## 漏洞报告渠道

如果你发现了安全漏洞、越权访问风险或隐私泄露隐患，**请勿直接公开提交 Issue**，请通过以下方式私下联系：

1. 在 GitHub 仓库的 **Security -> Advisories -> Report a vulnerability** 提交私密安全报告；
2. 说明复现步骤、受影响版本/模块（`hub` / `agent` / `web`）以及潜在影响。

我们会在收到报告后尽快确认并发布修复版本。
