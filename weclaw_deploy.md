# WeClaw 部署文档

## 环境信息

- 本地：Windows
- 服务器：Ubuntu Server，用户 `claude`，IP `106.53.182.106`
- weclaw 安装路径：`~/.local/bin/weclaw`
- 配置文件：`~/.weclaw/config.json`
- 日志：`~/.weclaw/weclaw.log`
- npm 全局路径：`~/.npm-global/bin`

## 编译（linux）

在 PowerShell 中，进入源码目录后执行：

```powershell
$env:GOOS="linux"
$env:GOARCH="amd64"
go build -o weclaw_linux .
```

编译完成后目录下会生成 `weclaw_linux` 文件。

## 编译（Windows）

在 PowerShell 中，进入源码目录后执行：

```powershell
$env:GOOS="windows"
$env:GOARCH="amd64"
go build -o weclaw.exe .
```

编译完成后目录下会生成 `weclaw_linux` 文件。

## 一、卸载旧版本

```bash
# 停止服务
weclaw stop
kill -9 $(pgrep -f weclaw) 2>/dev/null; true

# 删除二进制和数据文件
rm ~/.local/bin/weclaw
rm -rf ~/.weclaw

# 确认清干净（两条都应该报"找不到"）
which weclaw
ls ~/.weclaw
```

---



## 二、上传本地编译的二进制

在 Windows PowerShell 中执行：

```powershell
scp weclaw_linux claude@106.53.182.106:/home/claude/weclaw_linux
```

---



## 三、安装到服务器

```bash
mkdir -p ~/.local/bin
cp ~/weclaw_linux ~/.local/bin/weclaw
chmod +x ~/.local/bin/weclaw

# 确认可以运行
weclaw --version
```

---



## 四、写入配置文件

```bash
mkdir -p ~/.weclaw
vim ~/.weclaw/config.json
```

粘贴以下内容，`Ctrl+O` 保存，`Ctrl+X` 退出：

```json
{
  "default_agent": "claude",
  "per_user_agent": true,
  "max_user_agents": 3,
  "agents": {
    "claude": {
      "type": "acp",
      "command": "/home/claude/.npm-global/bin/claude-agent-acp",
      "model": "sonnet"
    }
  }
}
```

---



## 五、登录并启动

```bash
weclaw login    # 扫码登录
weclaw start    # 后台启动
tail -f ~/.weclaw/weclaw.log  # 查看日志
```

---



## 六、环境信息


| 项目    | 值                                    |
| ----- | ------------------------------------ |
| 服务器   | Ubuntu Server                        |
| 用户    | claude                               |
| IP    | 106.53.182.106                       |
| 二进制路径 | `~/.local/bin/weclaw`                |
| 配置文件  | `~/.weclaw/config.json`              |
| 日志    | `~/.weclaw/weclaw.log`               |
| Agent | `~/.npm-global/bin/claude-agent-acp` |
| 模型    | mimo-v2.5[1M]                        |


