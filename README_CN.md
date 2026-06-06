# Grass Worker

基于 Go 语言开发的高性能 Grass 网络代理 Worker。支持多用户ID、每用户多代理配置，以及基于 Web 的实时监控界面。

## 功能特性

- **多用户支持**：可配置多个用户ID，每个用户独立分配代理池
- **高性能**：基于 Go 协程实现高并发代理管理
- **Web GUI**：浏览器界面，支持配置管理和实时状态监控
- **智能重连**：自动重连机制，具备多重保护
  - 连续断开 10 次 WebSocket 自动停止
  - 代理本身连接失败 5 次自动停止
  - Checkin 失败后 1 分钟重试
- **体积小巧**：单文件约 7MB，无外部依赖
- **跨平台**：支持 Windows、Linux、macOS

## 快速开始

### 下载

从 [Releases](releases) 页面下载最新版本。

### 运行

```bash
./grass-go.exe
```

程序会自动打开浏览器显示 GUI 界面。

### 从源码编译

```bash
# 克隆仓库
git clone https://github.com/yourusername/grass-go.git
cd grass-go

# 设置 Go 代理（国内用户）
set GOPROXY=https://goproxy.cn,direct

# 编译
go build -ldflags="-s -w" -o grass-go.exe .

# 运行
./grass-go.exe
```

## 配置说明

### 用户配置

| 字段 | 说明 |
|------|------|
| 用户ID | 任意字符串标识符（不要求 UUID 格式） |
| 代理数 | 从代理池中分配的代理数量 |
| 启用 | 是否在启动时包含该用户 |

### 代理格式

每个代理格式为：

```
主机:端口:用户名:密码
```

示例：

```
gate.nstproxy.io:24125:用户名:密码
```

### 自动启动

在 GUI 中勾选"自动启动"，程序启动时将自动运行所有 Worker。

## 项目结构

```
grass-go/
├── main.go                    # 程序入口
├── go.mod                     # Go 模块定义
└── internal/
    ├── config/config.go       # 配置管理
    ├── proxy/proxy.go         # SOCKS5 代理拨号器
    ├── worker/
    │   ├── worker.go          # GrassWorker 协程逻辑
    │   └── httprequest.go     # 通过代理执行 HTTP 请求
    ├── manager/manager.go     # Worker 生命周期管理
    └── gui/gui.go             # Web GUI（内嵌 HTML）
```

## 工作原理

1. **Checkin**：每个 Worker 通过 SOCKS5 代理向 `director.getgrass.io` 发送签到请求
2. **WebSocket 连接**：连接到服务器返回的目标地址
3. **消息处理**：响应服务器消息（AUTH、HTTP_REQUEST、PING）
4. **健康监控**：定期发送心跳并检测连接活性
5. **自动重连**：断开后自动重连，具备智能限制

## 重连策略

| 场景 | 行为 |
|------|------|
| WebSocket 断开 | 尝试下一个目标地址，然后重新 Checkin |
| 连续 10 次 WS 断开 | 永久停止该 Worker |
| 5 次代理连接失败 | 停止该 Worker（代理不可达） |
| Checkin 失败 | 1 分钟后重试 |
| 活性超时（129秒） | 强制关闭并重连 |

## API 接口

GUI 通过以下接口与 Go 后端通信：

| 接口 | 方法 | 说明 |
|------|------|------|
| `/` | GET | GUI 界面 |
| `/ws` | WebSocket | 实时状态推送 |
| `/api/config` | GET/POST | 获取/保存配置 |
| `/api/proxies` | GET/POST | 管理代理池 |
| `/api/workers/start` | POST | 启动所有 Worker |
| `/api/workers/stop` | POST | 停止所有 Worker |
| `/api/workers/stop-one` | POST | 停止指定 Worker |
| `/api/workers/restart-one` | POST | 重启指定 Worker |

## 依赖库

- [gorilla/websocket](https://github.com/gorilla/websocket) - WebSocket 实现
- [google/uuid](https://github.com/google/uuid) - UUID 生成
- [golang.org/x/net](https://pkg.go.dev/golang.org/x/net) - SOCKS5 代理支持

## 许可证

MIT 许可证

## 免责声明

本工具仅供学习交流使用。使用风险自担，请遵守 Grass 网络的服务条款。
