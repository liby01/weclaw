# WeClaw 富媒体支持改造 - 变更记录

## 改动概述

在 handler 层去掉了对非文字消息的 `skipping` 逻辑，改为下载媒体资源并转发给 ACP Agent 处理。

---

## 涉及文件

### 1. `agent/agent.go`

**新增内容：**

- `ContentBlock` 结构体 — 表示一个多模态内容块，支持 `text` 和 `image` 两种类型：

```go
type ContentBlock struct {
    Type      string // "text" or "image"
    Text      string // for type "text"
    Data      string // base64-encoded data for type "image"
    MediaType string // MIME type, e.g. "image/jpeg"
}
```

- `MultiModalAgent` 接口 — 扩展 `Agent`，增加多模态聊天能力：

```go
type MultiModalAgent interface {
    Agent
    ChatWithContent(ctx context.Context, conversationID string, content []ContentBlock) (string, error)
}
```

---

### 2. `agent/acp_agent.go`

**修改 `promptEntry` 结构体：**

```go
// 改动前
type promptEntry struct {
    Type string `json:"type"`
    Text string `json:"text,omitempty"`
}

// 改动后 — 按 ACP 协议 ContentBlock schema 增加图片字段
type promptEntry struct {
    Type     string `json:"type"`
    Text     string `json:"text,omitempty"`
    Data     string `json:"data,omitempty"`
    MimeType string `json:"mimeType,omitempty"`
}
```

> ACP 协议图片格式为扁平结构 `{type, data, mimeType}`，不是 Claude Messages API 的嵌套 `source` 结构。

**重构 `Chat` 方法：**

```go
// 改动前 — Chat 内联所有逻辑
func (a *ACPAgent) Chat(ctx, conversationID, message string) (string, error) { ... }

// 改动后 — Chat 委托给内部 chatWithPrompt
func (a *ACPAgent) Chat(ctx, conversationID, message string) (string, error) {
    return a.chatWithPrompt(ctx, conversationID, []promptEntry{{Type: "text", Text: message}})
}
```

**新增方法：**

- `ChatWithContent` — 将 `ContentBlock` 转为 ACP `promptEntry` 并发送：

```go
func (a *ACPAgent) ChatWithContent(ctx, conversationID string, content []ContentBlock) (string, error)
```

- `chatWithPrompt` — 原 `Chat` 的核心逻辑提取为内部方法，接受 `[]promptEntry` 参数。Codex 协议自动降级为纯文本。

---

### 3. `messaging/handler.go`

**修改 `HandleMessage` 消息分发逻辑：**

```go
// 改动前 — 非文字消息直接跳过或仅保存图片到磁盘
if text == "" {
    if img := extractImage(msg); img != nil && h.saveDir != "" {
        h.handleImageSave(ctx, client, msg, img)
        return
    }
    log.Printf("[handler] received non-text message from %s, skipping", msg.FromUserID)
    return
}

// 改动后 — 提取媒体内容，与文字一起转发给 Agent
mediaContent := h.extractMediaContent(ctx, msg)
if text == "" && len(mediaContent) == 0 {
    log.Printf("[handler] received non-text message from %s, skipping", msg.FromUserID)
    return
}
```

**修改 `sendToDefaultAgent` / `sendToNamedAgent` / `broadcastToAgents` 签名：**

增加 `media []agent.ContentBlock` 参数，内部调用 `chatWithAgentMultiModal` 代替 `chatWithAgent`。

**新增函数：**

| 函数 | 作用 |
|------|------|
| `chatWithAgentMultiModal` | 如果 Agent 实现 `MultiModalAgent` 则发送多模态内容，否则降级为文字描述 |
| `extractMediaContent` | 遍历消息 ItemList，下载图片/文件/视频，返回 `[]ContentBlock` |
| `downloadMediaItem` | 统一下载入口，支持 URL 直接下载和 CDN 加密下载两种来源 |
| `handleFileItem` | 下载文件，文本文件直接传内容，二进制文件传文件名+大小 |
| `isTextFile` | 按扩展名和内容特征判断是否为文本文件 |
| `describeMediaContent` | 为不支持多模态的 Agent 生成媒体的文字描述 |

**删除函数：**

| 函数 | 原因 |
|------|------|
| `extractImage` | 图片提取已合并到 `extractMediaContent` 中 |
| `handleImageSave` | 图片不再保存到磁盘，改为转发给 Agent |

**删除 import：**

- `github.com/google/uuid` — 仅被 `handleImageSave` 使用

**新增 import：**

- `encoding/base64` — 用于图片数据编码

---

## 各消息类型处理方式

| 消息类型 | 改动前 | 改动后 |
|----------|--------|--------|
| 文字 | 转发给 Agent | 不变 |
| 语音 | 提取微信转文字后作为文字处理 | 不变（已确认可用） |
| 图片 | `saveDir` 设置时保存到磁盘，否则跳过 | 下载图片，base64 编码后作为 `image` ContentBlock 发送给 Agent |
| 文件 | 跳过 | 下载文件；文本文件传内容，二进制文件传文件名+大小描述 |
| 视频 | 跳过 | 返回提示文本 `[收到一条视频消息，暂不支持视频内容解析]` |

## 兼容性

- **ACP Agent** — 完整支持图片 base64 传输（实现 `MultiModalAgent` 接口）
- **CLI Agent / HTTP Agent** — 不实现 `MultiModalAgent`，自动降级为文字描述（如 `[用户发送了一张图片]`）
- **Codex 协议** — `chatWithPrompt` 中自动提取文字部分，忽略图片

---

## 2026-06-10: 支持直接发送本地文件给用户

用户在微信中直接发送文件的绝对路径（如 `/home/user/photo.png`），bot 直接将文件发送给用户，无需经过 AI agent。

支持一次发送多个文件（每行一个路径）。仅当消息中所有非空行都是有效文件路径时才触发，混合了其他文字的消息不会拦截，正常转发给 agent 处理。

支持的文件类型：`.pdf`, `.doc`, `.docx`, `.xls`, `.xlsx`, `.ppt`, `.pptx`, `.zip`, `.txt`, `.csv`, `.png`, `.jpg`, `.jpeg`, `.gif`, `.webp`, `.mp4`, `.mov`

### 涉及文件

#### 1. `messaging/attachment.go`

**新增函数：**

- `extractSendableFilePaths(text string) []string` — 检查文本是否全部由文件路径组成（每行一个）。仅当所有非空行都是绝对路径、扩展名受支持、且文件存在时返回路径列表，否则返回 nil

#### 2. `messaging/handler.go`

**修改 `HandleMessage`：**

在 built-in 命令（`/info`, `/help`, `/new`, `/cwd`）之后、agent 路由之前，新增文件路径拦截：

```go
if paths := extractSendableFilePaths(trimmed); len(paths) > 0 {
    for _, p := range paths {
        SendMediaFromPath(ctx, client, msg.FromUserID, p, msg.ContextToken)
    }
    return
}
```

匹配到文件路径时直接调用 `SendMediaFromPath` 发送，不转发给 agent。

#### 3. `messaging/attachment_test.go`

**新增测试：**

- `TestExtractSendableFilePaths` — 覆盖：单路径、多路径、混合文本（不拦截）、不支持的扩展名、不存在的文件、目录、相对路径、空文本、带空行

---

## 2026-06-10: 修复 Agent 回复中的文件无法发送到微信

**问题：** 当用户要求 Agent 发送本地文件（如 `huiyuan.png`）时，Agent 的回复通常是文字描述（如 `` 这就是 `huiyuan.png` 的内容 ``），而不是 WeClaw 能识别的格式，导致微信端只收到文本，收不到图片。

**原因：** WeClaw 原有的路径提取（`extractLocalAttachmentPaths`）只能识别绝对路径独占一行的情况。Agent 回复中反引号包裹的相对文件名、内联在句子中的路径都无法被检测到。

### 改动

#### 1. `cmd/start.go` — 自动注入文件发送指令

新增 `fileSendingInstruction` 常量，在 `createAgentByName` 中自动追加到每个 Agent 的 system prompt，指示 Agent 输出绝对路径独占一行：

```go
const fileSendingInstruction = "[File sending] When the user asks to send or share a local file, output the file's absolute path on its own line. The system will detect it and send the file as a WeChat message. Do not wrap the path in backticks or markdown formatting."
```

对 ACP、CLI、HTTP 三种 Agent 类型均生效。

#### 2. `messaging/attachment.go` — 增强路径提取

新增 `extractReplyAttachmentPaths(text string, cwds []string) []string`，在原有绝对路径检测基础上增加：

| 检测方式 | 示例 | 说明 |
|----------|------|------|
| 绝对路径独占一行 | `/home/user/photo.png` | 原有行为 |
| 反引号包裹的路径 | `` `huiyuan.png` `` | 支持内联在句子中，解析相对路径 |
| 相对文件名独占一行 | `huiyuan.png` | 无空格的单行文件名 |

相对路径根据 Agent 工作目录和默认 workspace（`~/.weclaw/workspace`）解析。仍要求扩展名在支持列表内且文件实际存在。

新增 `reBacktickPath` 正则用于提取反引号内容。

#### 3. `messaging/handler.go` — 使用新提取函数

`sendReplyWithMedia` 中将 `extractLocalAttachmentPaths(reply)` 替换为 `extractReplyAttachmentPaths(reply, allowedRoots)`，传入 Agent 工作目录作为相对路径解析根。

#### 4. `messaging/attachment_test.go` — 新增测试

| 测试 | 覆盖场景 |
|------|----------|
| `TestExtractReplyAttachmentPaths_BacktickInline` | 反引号包裹的相对路径内联在句子中 |
| `TestExtractReplyAttachmentPaths_BacktickAbsolute` | 反引号包裹的绝对路径 |
| `TestExtractReplyAttachmentPaths_BareRelative` | 相对文件名独占一行 |
| `TestExtractReplyAttachmentPaths_AbsoluteOnLine` | 绝对路径独占一行（原有行为） |
| `TestExtractReplyAttachmentPaths_NoDuplicates` | 同一文件多种引用方式不重复 |
| `TestExtractReplyAttachmentPaths_UnsupportedExt` | 不支持的扩展名不提取 |
| `TestExtractReplyAttachmentPaths_NonExistent` | 不存在的文件不提取 |

---

## 2026-06-10: 扩展支持的附件文件类型

**问题：** Agent 生成的 `.md` 等文件无法发送到微信，因为 `supportedAttachmentExts` 列表过于有限，仅包含办公文档、图片和视频格式。

### 改动

#### `messaging/attachment.go` — 扩展 `supportedAttachmentExts`

新增以下类型：

| 类别 | 新增扩展名 |
|------|-----------|
| 压缩包 | `.tar`, `.gz`, `.7z`, `.rar` |
| 文本/文档 | `.md`, `.json`, `.html`, `.xml`, `.yaml`, `.yml` |
| 配置文件 | `.toml`, `.ini`, `.conf`, `.cfg`, `.env`, `.log` |
| 代码文件 | `.go`, `.py`, `.js`, `.ts`, `.jsx`, `.tsx`, `.java`, `.c`, `.cpp`, `.h`, `.rs`, `.rb`, `.php`, `.swift`, `.kt`, `.cs`, `.sh`, `.bat`, `.ps1`, `.sql`, `.r`, `.lua`, `.pl`, `.scala`, `.dart`, `.vue` |
| 样式 | `.css`, `.scss`, `.less`, `.svg` |
| 图片 | `.bmp`, `.ico` |
| 视频 | `.webm`, `.mkv` |
| 音频 | `.mp3`, `.wav`, `.flac`, `.aac`, `.ogg` |

#### `messaging/attachment_test.go` — 修正测试

将 `TestExtractSendableFilePaths` 和 `TestExtractReplyAttachmentPaths_UnsupportedExt` 中的"不支持扩展名"测试用例从 `.go` 改为 `.bin`，因为 `.go` 现已支持。

---

## 2026-06-12: 支持多磁盘/多目录文件发送 (`allowed_roots`)

**问题：** Agent 回复中的文件路径必须在 agent 的 `cwd` 或 `~/.weclaw/workspace` 目录下才能发送。Windows 用户需要发送桌面、其他磁盘等目录的文件时，会被安全策略拦截（日志提示 `rejected attachment outside allowed roots`）。

### 改动

#### 1. `config/config.go` — 新增配置字段

`AgentConfig` 新增 `AllowedRoots` 字段，允许配置额外的文件发送根目录：

```go
AllowedRoots []string `json:"allowed_roots,omitempty"`
```

配置示例（Windows 多磁盘）：

```json
{
  "type": "acp",
  "command": "claude-agent-acp",
  "allowed_roots": ["C:\\", "D:\\"]
}
```

#### 2. `messaging/handler.go` — 合并额外根目录

- 新增 `agentAllowedRoots` 字段存储每个 agent 的额外允许目录
- 新增 `SetAgentAllowedRoots` 方法设置配置
- `allowedAttachmentRoots` 方法在原有 `defaultAttachmentWorkspace()` 和 `cwd` 基础上，追加 `allowed_roots` 中的目录

#### 3. `cmd/start.go` — 传递配置到 handler

从 `AgentConfig.AllowedRoots` 构建 `allowedRoots` map，调用 `handler.SetAgentAllowedRoots(allowedRoots)` 传入。

### 兼容性

- 不配置 `allowed_roots` 时行为与之前完全一致（仅允许 `cwd` 和 `~/.weclaw/workspace`）
- Linux 部署不受影响

---

## 2026-06-12: CLI Agent 支持多模态图片输入

**问题：** CLI Agent（`type: "cli"`）不实现 `MultiModalAgent` 接口，用户发送图片时只能看到 `[用户发送了一张图片]` 占位文字，无法识别图片内容。只有 ACP 模式支持图片。

**方案：** 为 `CLIAgent` 实现 `ChatWithContent` 方法（实现 `MultiModalAgent` 接口）。将图片 base64 数据解码后保存到临时文件，在 prompt 中引用文件路径，Claude CLI 通过 Read 工具读取图片。

### 改动

#### `agent/cli_agent.go`

**新增方法：**

- `ChatWithContent(ctx, conversationID, content []ContentBlock) (string, error)` — 遍历 ContentBlock，将 `image` 类型保存为临时文件（`weclaw-img-*.jpg`），在 prompt 中追加 `[用户发送了一张图片: /tmp/weclaw-img-xxx.jpg]`，调用现有 `Chat` 方法。CLI 进程结束后自动清理临时文件。

- `imageExtFromMediaType(mediaType string) string` — 根据 MIME 类型返回文件扩展名（`.jpg`/`.png`/`.gif`/`.webp`）。

**新增 import：** `encoding/base64`

### 工作原理

1. handler 检测到 `CLIAgent` 实现了 `MultiModalAgent`，调用 `ChatWithContent` 而非降级为文字
2. 图片 base64 解码后写入系统临时目录
3. prompt 中包含图片文件路径，Claude CLI（以 `-p` 模式运行）通过 Read 工具读取图片
4. CLI 进程退出后临时文件自动删除

### 兼容性

- ACP Agent 行为不变（仍通过协议直接传 base64）
- CLI Agent 从"图片降级为文字"升级为"图片保存为临时文件供 agent 读取"
- HTTP Agent 不受影响（仍降级为文字描述）
- 需要 CLI agent 配置 `--dangerously-skip-permissions` 以免读取图片时弹权限确认

---

## 2026-06-23: 支持 Antigravity CLI (agy) 作为 AI Agent

**背景：** Google 于 2026 年 5 月发布 Antigravity CLI（`agy`），替代已于 6 月 18 日停服的 Gemini CLI。Antigravity CLI 是 Go 编写的终端 AI 编程助手，支持多步推理、多文件编辑和工具调用。

**集成方式：** CLI 模式（`agy -p`）。Antigravity CLI 目前不支持 ACP 协议（[上游 issue #31](https://github.com/google-antigravity/antigravity-cli/issues/31)），因此通过非交互 print 模式集成。

### 涉及文件

#### 1. `config/detect.go` — 添加自动检测

在 `agentCandidates` 中新增 Antigravity 候选项（排在 gemini 之后）：

```go
{Name: "antigravity", Binary: "agy", Type: "cli", Model: ""}
```

在 `defaultOrder` 中添加 `"antigravity"`，优先级在 gemini 之后、opencode 之前。

WeClaw 启动时，如果检测到 `agy` 二进制，自动注册为 `antigravity` agent（CLI 模式）。

#### 2. `agent/cli_agent.go` — 新增 `chatAntigravity` 方法

**修改 `Chat` 方法路由：**

```go
// 改动前
switch a.name {
case "codex":
    return a.chatCodex(ctx, message)
default:
    return a.chatClaude(ctx, conversationID, message)
}

// 改动后
switch a.name {
case "codex":
    return a.chatCodex(ctx, message)
case "antigravity":
    return a.chatAntigravity(ctx, conversationID, message)
default:
    return a.chatClaude(ctx, conversationID, message)
}
```

**新增 `chatAntigravity` 方法：**

| 参数 | 说明 |
|------|------|
| `-p` | 非交互 print 模式 |
| `--dangerously-skip-permissions` | 自动授权所有工具调用（微信场景无法交互确认） |
| `--continue` | 恢复最近会话（仅后续消息使用） |
| `--model` | 可选，传递配置中的 model 字段 |

**多轮对话机制：**

1. 首次消息：`agy -p "消息" --dangerously-skip-permissions` → 新建对话
2. 后续消息：`agy -p "消息" --dangerously-skip-permissions --continue` → 恢复最近对话
3. session map 中标记 `"agy-active"` 作为占位符（agy 不暴露 conversation ID）

**已知限制：**

- `agy -p` 不输出 conversation ID（[上游 issue #7](https://github.com/google-antigravity/antigravity-cli/issues/7)）
- `--continue` 恢复全局最近会话，多用户并发可能串话
- 对个人微信桥接场景（单用户）不影响使用

#### 3. `messaging/handler.go` — 注册别名

在 `agentAliases` 中新增：

```go
"ag":  "antigravity",
"agy": "antigravity",
```

帮助文本同步更新，添加 `/ag(antigravity)` 别名说明。

#### 4. 文档更新

| 文件 | 改动 |
|------|------|
| `README.md` | 项目描述、Agent 模式表、别名表、权限配置表添加 Antigravity |
| `README_CN.md` | 同步英文 README 的所有改动 |
| `docs/agent-config.md` | 新增完整的「Antigravity (agy) 配置」章节 |
| `CLAUDE.md` | 更新 CLI agent 路由说明和自动检测优先级 |

### 微信命令

| 命令 | 说明 |
|------|------|
| `/antigravity 你好` | 发送消息给 Antigravity |
| `/agy 你好` | 别名（与 CLI 命令名一致） |
| `/ag 你好` | 短别名 |
| `/antigravity` | 切换默认 Agent 为 Antigravity |

### 后续升级路径

当 Google 在 Antigravity CLI 中实现 ACP 协议（`agy --acp`）后，可在 `detect.go` 中添加 ACP 候选项并将其排在 CLI 候选项之前，实现自动升级：

```go
{Name: "antigravity", Binary: "agy", Args: []string{"--acp"}, Type: "acp", Model: ""},
{Name: "antigravity", Binary: "agy", Type: "cli", Model: ""},
```
