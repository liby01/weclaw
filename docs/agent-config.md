# WeClaw Agent 配置指南 — CLI vs ACP

## 模式对比

| | CLI | ACP |
|---|---|---|
| **原理** | 每条消息启动一个新进程，通过 `--resume` 保持会话 | 长驻子进程，通过 JSON-RPC stdio 通信 |
| **图片支持** | 保存临时文件，agent 通过 Read 工具读取 | 协议原生传输 base64，直接识别 |
| **响应速度** | 较慢（每次冷启动进程） | 快（进程常驻，复用连接） |
| **依赖** | `claude` CLI | `claude-agent-acp`（需额外安装） |
| **适用场景** | 快速部署、不想装额外包 | 生产部署、需要图片支持 |

## CLI 配置

### 最简配置

```json
{
  "default_agent": "claude",
  "agents": {
    "claude": {
      "type": "cli",
      "command": "claude"
    }
  }
}
```

### 完整配置

```json
{
  "default_agent": "claude",
  "agents": {
    "claude": {
      "type": "cli",
      "command": "claude",
      "model": "sonnet",
      "args": ["--dangerously-skip-permissions"],
      "system_prompt": "自定义系统提示词",
      "cwd": "/home/user/workspace",
      "allowed_roots": ["/home/user"],
      "aliases": ["cc"],
      "env": {
        "ANTHROPIC_MODEL": "sonnet"
      }
    }
  }
}
```

### Windows 示例

```json
{
  "default_agent": "claude",
  "agents": {
    "claude": {
      "type": "cli",
      "command": "C:\\Users\\tr-liby10\\AppData\\Roaming\\npm\\claude.cmd",
      "model": "sonnet",
      "args": ["--dangerously-skip-permissions"],
      "allowed_roots": ["C:\\", "D:\\"],
      "system_prompt": "当用户要求发送文件时，把绝对路径单独写在一行，不要用反引号包裹（不要放在代码块里），系统会自动发送给用户。不要教用户用SCP等方式下载。"
    },
    "codex": {
      "type": "acp",
      "command": "C:\\Users\\tr-liby10\\AppData\\Roaming\\npm\\codex.cmd",
      "args": ["app-server", "--listen", "stdio://"]
    }
  }
}
```

### CLI 工作方式

```
用户消息 → handler → claude -p "消息" --output-format stream-json --resume <session> → 解析响应
```

每条消息执行一次 `claude -p`，session ID 自动保存用于多轮对话。



## ACP 配置

### 安装 claude-agent-acp

```bash
# Linux / macOS
npm install -g @agentclientprotocol/claude-agent-acp

# Windows
npm install -g @agentclientprotocol/claude-agent-acp
```

确认安装：

```bash
# Linux / macOS
which claude-agent-acp

# Windows
where.exe claude-agent-acp
```

### 最简配置

```json
{
  "default_agent": "claude",
  "agents": {
    "claude": {
      "type": "acp",
      "command": "claude-agent-acp",
      "args": ["--dangerously-skip-permissions"]
    }
  }
}
```

### 完整配置

```json
{
  "default_agent": "claude",
  "agents": {
    "claude": {
      "type": "acp",
      "command": "claude-agent-acp",
      "model": "sonnet",
      "args": ["--dangerously-skip-permissions", "--model", "sonnet"],
      "system_prompt": "自定义系统提示词",
      "cwd": "/home/user/workspace",
      "allowed_roots": ["/home/user"],
      "aliases": ["cc"],
      "env": {
        "ANTHROPIC_MODEL": "sonnet",
        "ANTHROPIC_BASE_URL": "https://api.anthropic.com"
      }
    }
  }
}
```

### Windows 示例

```json
{
  "default_agent": "claude",
  "agents": {
    "claude": {
      "type": "acp",
      "command": "C:\\Users\\tr-liby10\\AppData\\Roaming\\npm\\claude-agent-acp.cmd",
      "model": "sonnet",
      "args": ["--dangerously-skip-permissions", "--model", "sonnet"],
      "allowed_roots": ["C:\\", "D:\\"],
      "system_prompt": "当用户要求发送文件时，把绝对路径单独写在一行，不要用反引号包裹（不要放在代码块里），系统会自动发送给用户。不要教用户用SCP等方式下载。",
      "env": {
        "ANTHROPIC_MODEL": "sonnet"
      }
    },
    "codex": {
      "type": "acp",
      "command": "C:\\Users\\tr-liby10\\AppData\\Roaming\\npm\\codex.cmd",
      "args": ["app-server", "--listen", "stdio://"]
    }
  }
}
```

### Linux 示例（使用代理 API）

```json
{
  "default_agent": "claude",
  "agents": {
    "claude": {
      "type": "acp",
      "command": "/home/claude/.npm-global/bin/claude-agent-acp",
      "model": "mimo-v2.5[1M]",
      "args": ["--dangerously-skip-permissions"],
      "system_prompt": "当用户要求发送文件时，把绝对路径单独写在一行，不要用反引号包裹（不要放在代码块里），系统会自动发送给用户。不要教用户用SCP等方式下载
。",
      "env": {
        "ANTHROPIC_AUTH_TOKEN": "tp-cpvdi5da5r5cbmgn0nup4eylehjc8jrprun640wzwnndbbdh",
        "ANTHROPIC_BASE_URL": "https://token-plan-cn.xiaomimimo.com/anthropic",
        "ANTHROPIC_DEFAULT_HAIKU_MODEL": "mimo-v2.5[1M]",
        "ANTHROPIC_DEFAULT_OPUS_MODEL": "mimo-v2.5[1M]",
        "ANTHROPIC_DEFAULT_SONNET_MODEL": "mimo-v2.5[1M]",
        "ANTHROPIC_MODEL": "mimo-v2.5[1M]",
        "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
        "DISABLE_AUTOUPDATER": "1",
        "CLAUDE_CODE_EFFORT_LEVEL": "max"
      }
    }
  }
}

```

### ACP 工作方式

```
weclaw 启动 → 启动 claude-agent-acp 子进程 → JSON-RPC initialize 握手
用户消息 → handler → session/prompt (JSON-RPC) → 流式接收 session/update → 拼接回复
```

进程常驻，所有消息复用同一进程，通过 session ID 隔离不同用户的会话。

## 字段说明

| 字段 | 类型 | 说明 |
|------|------|------|
| `type` | string | `"cli"` 或 `"acp"`（必填） |
| `command` | string | 可执行文件路径。不填则自动检测 |
| `args` | string[] | 传给命令的额外参数 |
| `model` | string | 模型名称（仅用于日志显示） |
| `system_prompt` | string | 自定义系统提示词，追加在内置指令之后 |
| `cwd` | string | agent 工作目录，默认 `~/.weclaw/workspace` |
| `allowed_roots` | string[] | 允许发送文件的额外根目录（如 `["C:\\", "D:\\"]`） |
| `aliases` | string[] | 自定义触发别名（如 `["cc"]`，微信发 `@cc` 触发） |
| `env` | object | 额外环境变量，传给子进程 |

## 注意事项

### 模型选择

`model` 字段仅用于 weclaw 日志显示，**不控制实际使用的模型**。实际模型由以下优先级决定：

1. ACP 的 `args` 中的 `--model` 参数
2. `env` 中的 `ANTHROPIC_MODEL`
3. `~/.claude/settings.json` 中的 `ANTHROPIC_MODEL`

如果 `~/.claude/settings.json` 设了 Opus 但你想用 Sonnet，需要在 `args` 或 `env` 中显式覆盖。

### --dangerously-skip-permissions

CLI 和 ACP 都建议加此参数，否则 agent 执行工具操作时会弹权限确认，微信端无法交互导致超时。

### 文件发送

weclaw 会自动在所有 agent 的 system prompt 后追加文件发送指令。agent 输出绝对路径独占一行时，系统自动检测并发送文件给微信用户。

文件必须在以下目录之一：
- `~/.weclaw/workspace`（默认）
- agent 的 `cwd` 目录
- `allowed_roots` 中配置的目录

### 多 Agent 配置

```json
{
  "default_agent": "claude",
  "agents": {
    "claude": {
      "type": "acp",
      "command": "claude-agent-acp",
      "args": ["--dangerously-skip-permissions"]
    },
    "codex": {
      "type": "acp",
      "command": "codex",
      "args": ["app-server", "--listen", "stdio://"]
    }
  }
}
```

微信中用 `@claude 你好` 或 `@codex 你好` 指定 agent，`@claude @codex 你好` 同时发给两个 agent。

## Antigravity (agy) 配置

Antigravity CLI 是 Google 发布的终端 AI 编程助手（替代已停服的 Gemini CLI），使用 `agy` 命令。

> **注意：** Antigravity CLI 目前不支持 ACP 协议（[上游 issue #31](https://github.com/google-antigravity/antigravity-cli/issues/31)），WeClaw 通过 CLI 模式（`agy -p`）集成。

### 安装 Antigravity CLI

```bash
# macOS / Linux
curl -fsSL https://antigravity.google/cli/install.sh | bash

# Windows PowerShell
irm https://antigravity.google/cli/install.ps1 | iex
```

确认安装：

```bash
agy --help
```

### 自动检测

WeClaw 启动时会自动检测 `agy` 二进制并注册为 `antigravity` agent（CLI 模式）。`--dangerously-skip-permissions` 参数会自动添加以确保非交互运行。

### 手动配置

```json
{
  "default_agent": "antigravity",
  "agents": {
    "antigravity": {
      "type": "cli",
      "command": "agy",
      "model": "",
      "cwd": "/home/user/workspace",
      "aliases": ["ag", "agy"]
    }
  }
}
```

### 工作方式

```
用户消息 → handler → agy -p "消息" --dangerously-skip-permissions → 捕获响应
后续消息 → handler → agy -p "消息" --dangerously-skip-permissions --continue → 恢复最近会话
```

首次消息启动新对话，后续消息通过 `--continue` 恢复最近的会话上下文。

### 已知限制

- `agy -p` 不会输出 conversation ID（[上游 issue #7](https://github.com/google-antigravity/antigravity-cli/issues/7)），多轮对话通过 `--continue`（恢复最近会话）实现
- `--continue` 是全局的（恢复机器上最近一次会话），多个用户同时发消息可能串话
- 对于个人微信桥接场景（通常单用户），这不是问题
- 如果 Google 后续发布 ACP 支持，WeClaw 可升级为 ACP 模式以获得精确的会话隔离

### 微信命令

| 命令 | 说明 |
|------|------|
| `/antigravity 你好` | 发送消息给 Antigravity |
| `/agy 你好` | 别名（与 CLI 命令名一致） |
| `/ag 你好` | 短别名 |
| `/antigravity` | 切换默认 Agent 为 Antigravity |
