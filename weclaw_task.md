# WeClaw 富媒体支持改造任务

## 任务背景

项目：`https://github.com/fastclaw-ai/weclaw`（Go 语言）

WeClaw 是一个微信 AI Agent 桥接器，将微信消息转发给 AI Agent 处理后回复。

---

## 服务器环境

- OS: Ubuntu Server
- User: `claude`
- Home: `/home/claude`
- Node.js: v22.22.2 / npm: 10.9.7（npm 镜像已切换为 npmmirror）
- Go: 已安装（用于编译 weclaw）
- 网络：**国内服务器，无法访问外网**，GitHub 可通过镜像访问

---

## 已安装的组件

| 组件 | 路径 | 版本 |
|------|------|------|
| weclaw | `~/.local/bin/weclaw` | v0.7.1 |
| claude (Claude Code CLI) | `~/.npm-global/bin/claude` | - |
| claude-agent-acp | `~/.npm-global/bin/claude-agent-acp` | 0.39.0 |

---

## 当前配置

**`~/.weclaw/config.json`：**

```json
{
  "default_agent": "claude",
  "agents": {
    "claude": {
      "type": "acp",
      "command": "/home/claude/.npm-global/bin/claude-agent-acp",
      "model": "kimi-k2.6",
      "args": ["--dangerously-skip-permissions"],
      "env": {
        "ANTHROPIC_AUTH_TOKEN": "sk-kimi-msaPigZptdWHUWg7uRpLT4SAlfvUXCbVhVbFYFepJc5U4LcgZouyHswGqVMmxnaj",
        "ANTHROPIC_BASE_URL": "https://api.kimi.com/coding",
        "ANTHROPIC_DEFAULT_HAIKU_MODEL": "kimi-k2.6",
        "ANTHROPIC_DEFAULT_OPUS_MODEL": "kimi-k2.6",
        "ANTHROPIC_DEFAULT_SONNET_MODEL": "kimi-k2.6",
        "ANTHROPIC_MODEL": "kimi-k2.6",
        "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
        "DISABLE_AUTOUPDATER": "1"
      }
    }
  }
}
```

**`~/.claude/settings.json`（Claude Code 配置）：**

```json
{
  "env": {
    "ANTHROPIC_AUTH_TOKEN": "sk-kimi-msaPigZptdWHUWg7uRpLT4SAlfvUXCbVhVbFYFepJc5U4LcgZouyHswGqVMmxnaj",
    "ANTHROPIC_BASE_URL": "https://api.kimi.com/coding",
    "ANTHROPIC_DEFAULT_HAIKU_MODEL": "kimi-k2.6",
    "ANTHROPIC_DEFAULT_OPUS_MODEL": "kimi-k2.6",
    "ANTHROPIC_DEFAULT_SONNET_MODEL": "kimi-k2.6",
    "ANTHROPIC_MODEL": "kimi-k2.6",
    "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
    "DISABLE_AUTOUPDATER": "1"
  },
  "theme": "dark"
}
```

---

## 运行架构

```
微信 → WeClaw → claude-agent-acp → Kimi k2.6 API → 回复
```

---

## 当前问题

日志中所有非文字消息都被直接跳过：

```
[handler] received non-text message from xxx@im.wechat, skipping
```

ACP Agent 已声明支持图片能力：

```json
"promptCapabilities": {"image": true, "embeddedContext": true}
```

但 handler 层在分发给 Agent 之前就过滤掉了，导致图片和文件无法处理。

---

## 期望行为

**图片消息：** 收到微信图片后，下载图片内容，以 base64 或 URL 形式附带文字（如果有）一起转发给 ACP Agent。

**文件消息：** 收到微信文件后，下载文件，将文件名、类型、内容（文本类可直接传内容，二进制传文件名+说明）转发给 Agent。

**语音消息：** README 提到会自动调用微信语音转文字后转发，确认是否已实现，如未实现一并补上。

---

## 需要修改的地方

在 handler 层找到 `skipping` 逻辑，改为：

1. 识别消息类型（图片 / 文件 / 视频 / 语音）
2. 下载对应资源
3. 构造包含媒体内容的消息转发给 ACP Agent

---

## 编译和部署

源码 clone 到本地后，编译并替换二进制：

```bash
cd ~/weclaw
go build -o weclaw .
cp weclaw ~/.local/bin/weclaw
weclaw stop && weclaw start
```


我想把服务器的weclaw卸载了包括数据文件，然后重新部署

16:26
很简单，按顺序执行：

bash
# 停止服务
weclaw stop
kill -9 $(pgrep -f weclaw) 2>/dev/null; true

# 删除二进制
rm ~/.local/bin/weclaw

# 删除所有数据文件
rm -rf ~/.weclaw

# 确认清干净了
which weclaw
ls ~/.weclaw
两条确认命令都应该报"找不到"才算清干净。

重新部署直接一行安装：

bash
curl -sSL https://raw.githubusercontent.com/fastclaw-ai/weclaw/main/install.sh | sh
装完后：

bash
weclaw login   # 扫码登录
weclaw start   # 启动
tail -f ~/.weclaw/weclaw.log
我本地打包好了weclaw   命名是weclaw_linux

16:30
直接用 scp 上传替换就行：

powershell
# Windows PowerShell 里执行
scp weclaw_linux claude@106.53.182.106:/home/claude/weclaw_linux
上传完后在服务器上：

bash
# 安装到正确位置
mkdir -p ~/.local/bin
cp ~/weclaw_linux ~/.local/bin/weclaw
chmod +x ~/.local/bin/weclaw

# 确认可以运行
weclaw --version

# 登录
weclaw login

# 启动
weclaw start
tail -f ~/.weclaw/weclaw.log
