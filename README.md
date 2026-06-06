# Grass Worker

A high-performance Grass network proxy worker built with Go. Supports multiple user IDs, multiple proxies per user, and real-time monitoring via a web-based GUI.

## Features

- **Multi-User Support**: Configure multiple user IDs, each with its own proxy pool
- **High Performance**: Built with Go's goroutine-based concurrency for efficient parallel proxy management
- **Web GUI**: Browser-based interface for configuration and real-time monitoring
- **Smart Reconnection**: Automatic reconnection with configurable limits
  - Stops after 10 consecutive WebSocket disconnections
  - Stops after 5 proxy connection failures (proxy unreachable)
  - 1-minute retry delay for checkin failures
- **Compact Binary**: Single ~7MB executable, no external dependencies
- **Cross-Platform**: Runs on Windows, Linux, and macOS

## Quick Start

### Download

Download the latest release from the [Releases](releases) page.

### Run

```bash
./grass-go.exe
```

The application will automatically open your browser with the GUI interface.

### Build from Source

```bash
# Clone the repository
git clone https://github.com/yourusername/grass-go.git
cd grass-go

# Set Go proxy (for users in China)
set GOPROXY=https://goproxy.cn,direct

# Build
go build -ldflags="-s -w" -o grass-go.exe .

# Run
./grass-go.exe
```

## Configuration

### User Configuration

| Field | Description |
|-------|-------------|
| User ID | Any string identifier (no UUID format required) |
| Proxy Count | Number of proxies to assign from the pool |
| Enabled | Whether to include this user in worker startup |

### Proxy Format

Each proxy should be in the format:

```
host:port:username:password
```

Example:

```
gate.nstproxy.io:24125:username:password
```

### Auto-Start

Enable "Auto-Start" in the GUI to automatically start workers when the application launches.

## Architecture

```
grass-go/
├── main.go                    # Application entry point
├── go.mod                     # Go module definition
└── internal/
    ├── config/config.go       # Configuration management
    ├── proxy/proxy.go         # SOCKS5 proxy dialer
    ├── worker/
    │   ├── worker.go          # GrassWorker goroutine logic
    │   └── httprequest.go     # HTTP request execution via proxy
    ├── manager/manager.go     # Worker lifecycle management
    └── gui/gui.go             # Web-based GUI (embedded HTML)
```

## How It Works

1. **Checkin**: Each worker sends a checkin request to `director.getgrass.io` via SOCKS5 proxy
2. **WebSocket Connection**: Connects to the provided destinations via WebSocket
3. **Message Handling**: Responds to server messages (AUTH, HTTP_REQUEST, PING)
4. **Health Monitoring**: Sends periodic pings and monitors connection liveness
5. **Auto-Reconnection**: Automatically reconnects on disconnection with smart limits

## Reconnection Logic

| Scenario | Behavior |
|----------|----------|
| WebSocket disconnect | Try next destination, then re-checkin |
| 10 consecutive WS disconnects | Stop worker permanently |
| 5 proxy connection failures | Stop worker (proxy unreachable) |
| Checkin failure | Retry after 1 minute |
| Liveness timeout (129s) | Force close and reconnect |

## API Endpoints

The GUI communicates with the Go backend via these endpoints:

| Endpoint | Method | Description |
|----------|--------|-------------|
| `/` | GET | GUI interface |
| `/ws` | WebSocket | Real-time status updates |
| `/api/config` | GET/POST | Get/save configuration |
| `/api/proxies` | GET/POST | Manage proxy pool |
| `/api/workers/start` | POST | Start all workers |
| `/api/workers/stop` | POST | Stop all workers |
| `/api/workers/stop-one` | POST | Stop a specific worker |
| `/api/workers/restart-one` | POST | Restart a specific worker |

## Dependencies

- [gorilla/websocket](https://github.com/gorilla/websocket) - WebSocket implementation
- [google/uuid](https://github.com/google/uuid) - UUID generation
- [golang.org/x/net](https://pkg.go.dev/golang.org/x/net) - SOCKS5 proxy support

## License

MIT License

## Disclaimer

This tool is for educational purposes only. Use at your own risk and in compliance with the Grass network's terms of service.
