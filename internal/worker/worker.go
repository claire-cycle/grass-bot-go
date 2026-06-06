package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"grass-go/internal/config"
	pxy "grass-go/internal/proxy"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

const (
	PingInterval              = 2 * time.Minute
	ReconnectDelay            = 500 * time.Millisecond
	CheckinRetryDelay         = 1 * time.Minute
	LivenessTimeoutSeconds    = 129
	MaxConsecutiveDisconnects = 10
	MaxProxyConnectErrors     = 5
	ConnectionTimeout         = 30 * time.Second
	LivenessCheckInterval     = 30 * time.Second
	Version                   = "6.1.3"
	ExtensionID               = "lkbnfiajjmbhnfledhphioinpickokdi"
	UserAgent                 = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/148.0.0.0 Safari/537.36 Edg/148.0.0.0"
)

type WorkerStatus struct {
	WorkerID               string      `json:"workerId"`
	ProxyID                int         `json:"proxyId"`
	ProxyLabel             string      `json:"proxyLabel"`
	UserID                 string      `json:"userId"`
	BrowserID              string      `json:"browserId"`
	IsRunning              bool        `json:"isRunning"`
	Status                 string      `json:"status"`
	WsState                string      `json:"wsState"`
	CurrentDest            string      `json:"currentDest"`
	ConsecutiveDisconnects int         `json:"consecutiveDisconnects"`
	ProxyErrors            int         `json:"proxyErrors"`
	Stats                  WorkerStats `json:"stats"`
}

type WorkerStats struct {
	Checkins     int `json:"checkins"`
	HTTPRequests int `json:"httpRequests"`
	Errors       int `json:"errors"`
	Reconnects   int `json:"reconnects"`
}

type LogEntry struct {
	Timestamp string `json:"timestamp"`
	WorkerID  string `json:"workerId"`
	Message   string `json:"message"`
}

type CheckinResult struct {
	Destinations []string `json:"destinations"`
	Token        string   `json:"token"`
}

type WSMessage struct {
	ID           string          `json:"id"`
	Action       string          `json:"action"`
	OriginAction string          `json:"origin_action"`
	Version      string          `json:"version"`
	Data         json.RawMessage `json:"data"`
}

type GrassWorker struct {
	proxy     config.ProxyInfo
	browserID string
	userID    string
	workerID  string
	dialer    *pxy.SOCKS5Dialer

	isRunning    bool
	status       string
	wsConn       *websocket.Conn
	lastMsgTime  int64
	destinations []string
	currentDest  int
	token        string
	consecDiscon int
	proxyErrors  int // 代理连接错误计数
	stats        WorkerStats

	stopCh   chan struct{}
	statusCh chan WorkerStatus
	logCh    chan LogEntry
}

func NewWorker(proxyInfo config.ProxyInfo, userID string, statusCh chan WorkerStatus, logCh chan LogEntry) (*GrassWorker, error) {
	d, err := pxy.NewSOCKS5Dialer(proxyInfo)
	if err != nil {
		return nil, err
	}

	workerID := fmt.Sprintf("%s-%d", userID[:min(8, len(userID))], proxyInfo.ID)

	return &GrassWorker{
		proxy:     proxyInfo,
		browserID: proxyInfo.BrowserID,
		userID:    userID,
		workerID:  workerID,
		dialer:    d,
		status:    "IDLE",
		stopCh:    make(chan struct{}),
		statusCh:  statusCh,
		logCh:     logCh,
	}, nil
}

func (w *GrassWorker) Start() {
	w.isRunning = true
	w.status = "CONNECTING"
	w.log("启动")
	w.emitStatus()
	go w.run()
}

func (w *GrassWorker) Stop() {
	if !w.isRunning {
		return
	}
	w.isRunning = false
	select {
	case <-w.stopCh:
	default:
		close(w.stopCh)
	}
	if w.wsConn != nil {
		w.wsConn.Close()
		w.wsConn = nil
	}
	w.status = "CLOSED"
	w.log("已停止")
	w.emitStatus()
}

func (w *GrassWorker) WorkerID() string {
	return w.workerID
}

func (w *GrassWorker) Proxy() config.ProxyInfo {
	return w.proxy
}

func (w *GrassWorker) UserID() string {
	return w.userID
}

func (w *GrassWorker) run() {
	for w.isRunning {
		checkinResult := w.checkin()
		if checkinResult == nil {
			w.log(fmt.Sprintf("Checkin 失败，%d秒后重试...", int(CheckinRetryDelay.Seconds())))
			w.sleepOrStop(CheckinRetryDelay)
			continue
		}

		w.destinations = checkinResult.Destinations
		w.token = checkinResult.Token
		w.currentDest = 0

		w.connectAndRunWebSocket()
	}
}

func (w *GrassWorker) connectAndRunWebSocket() {
	for w.currentDest < len(w.destinations) && w.isRunning {
		dest := w.destinations[w.currentDest]
		wsURL := "ws://" + dest + "?token=" + w.token

		w.log(fmt.Sprintf("连接 WebSocket: %s (%d/%d)", dest, w.currentDest+1, len(w.destinations)))
		w.status = "CONNECTING"
		w.emitStatus()

		wsDialer := &websocket.Dialer{
			NetDialContext:   w.dialer.DialContext,
			HandshakeTimeout: ConnectionTimeout,
		}

		headers := http.Header{}
		headers.Set("accept-language", "zh-CN,zh;q=0.9,en;q=0.8,en-GB;q=0.7,en-US;q=0.6")
		headers.Set("cache-control", "no-cache")
		headers.Set("pragma", "no-cache")

		ctx, cancel := context.WithTimeout(context.Background(), ConnectionTimeout)
		conn, _, err := wsDialer.DialContext(ctx, wsURL, headers)
		cancel()

		if err != nil {
			w.log(fmt.Sprintf("WebSocket 连接失败: %v", err))
			w.stats.Errors++

			// 判断是否是代理本身连接失败
			if isProxyConnectError(err) {
				w.proxyErrors++
				w.log(fmt.Sprintf("代理连接错误: %d/%d", w.proxyErrors, MaxProxyConnectErrors))
				if w.proxyErrors >= MaxProxyConnectErrors {
					w.log("代理连接错误次数达到上限，停止此代理")
					w.isRunning = false
					w.status = "STOPPED_PROXY_ERROR"
					w.emitStatus()
					return
				}
			}

			w.currentDest++
			if w.currentDest < len(w.destinations) {
				w.sleepOrStop(ReconnectDelay)
			}
			continue
		}

		w.wsConn = conn
		w.status = "OPEN"
		w.consecDiscon = 0
		w.proxyErrors = 0 // 连接成功重置代理错误计数
		w.lastMsgTime = time.Now().Unix()
		w.emitStatus()

		w.runMessageLoop(conn)

		conn.Close()
		w.wsConn = nil

		w.consecDiscon++
		w.log(fmt.Sprintf("连续断开次数: %d/%d", w.consecDiscon, MaxConsecutiveDisconnects))

		if w.consecDiscon >= MaxConsecutiveDisconnects {
			w.log("达到连续断开上限，停止此代理")
			w.isRunning = false
			w.status = "STOPPED_DC_LIMIT"
			w.emitStatus()
			return
		}

		w.currentDest++
		if w.currentDest >= len(w.destinations) {
			w.log("所有目标地址已尝试，重新 checkin...")
			w.scheduleReconnect()
			return
		}

		w.sleepOrStop(ReconnectDelay)
	}
}

func (w *GrassWorker) runMessageLoop(conn *websocket.Conn) {
	msgCh := make(chan []byte, 16)
	errCh := make(chan error, 1)

	go func() {
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				errCh <- err
				return
			}
			msgCh <- data
		}
	}()

	pingTicker := time.NewTicker(PingInterval)
	defer pingTicker.Stop()

	for w.isRunning {
		select {
		case <-w.stopCh:
			return
		case <-pingTicker.C:
			w.sendPing(conn)
		case data := <-msgCh:
			w.lastMsgTime = time.Now().Unix()
			w.handleMessage(conn, data)
		case <-errCh:
			return
		case <-time.After(LivenessCheckInterval):
			elapsed := time.Now().Unix() - w.lastMsgTime
			if elapsed > LivenessTimeoutSeconds {
				w.log(fmt.Sprintf("连接不活跃 (%d秒无消息)，关闭重连...", elapsed))
				return
			}
		}
	}
}

func (w *GrassWorker) checkin() *CheckinResult {
	w.log("执行 checkin...")

	body := map[string]string{
		"browserId":   w.browserID,
		"userId":      w.userID,
		"version":     Version,
		"extensionId": ExtensionID,
		"userAgent":   UserAgent,
		"deviceType":  "extension",
	}
	bodyJSON, _ := json.Marshal(body)

	req, err := http.NewRequest("POST", "https://director.getgrass.io/checkin", bytes.NewReader(bodyJSON))
	if err != nil {
		w.log(fmt.Sprintf("Checkin 请求创建失败: %v", err))
		return nil
	}

	req.Header.Set("accept", "*/*")
	req.Header.Set("accept-language", "zh-CN,zh;q=0.9,en;q=0.8,en-GB;q=0.7,en-US;q=0.6")
	req.Header.Set("cache-control", "no-cache")
	req.Header.Set("content-type", "application/json")
	req.Header.Set("pragma", "no-cache")
	req.Header.Set("sec-fetch-dest", "empty")
	req.Header.Set("sec-fetch-mode", "cors")
	req.Header.Set("sec-fetch-site", "none")
	req.Header.Set("sec-fetch-storage-access", "active")

	client := &http.Client{
		Transport: w.dialer.HTTPTransport(),
	}

	resp, err := client.Do(req)
	if err != nil {
		w.log(fmt.Sprintf("Checkin 请求失败: %v", err))
		return nil
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		w.log(fmt.Sprintf("Checkin 响应读取失败: %v", err))
		return nil
	}

	text := string(data)
	if strings.Contains(text, "Limit exceeded") {
		w.log("Checkin 被限流")
		return nil
	}

	var result CheckinResult
	if err := json.Unmarshal(data, &result); err != nil {
		w.log(fmt.Sprintf("Checkin 响应解析失败: %v", err))
		return nil
	}

	w.stats.Checkins++
	w.log(fmt.Sprintf("Checkin 成功 | destinations: %s", strings.Join(result.Destinations, ", ")))
	return &result
}

func (w *GrassWorker) handleMessage(conn *websocket.Conn, data []byte) {
	var msg WSMessage
	if err := json.Unmarshal(data, &msg); err != nil {
		w.log(fmt.Sprintf("消息解析失败: %s", string(data)))
		return
	}

	if msg.OriginAction == "PONG" {
		return
	}

	var result interface{}

	switch msg.Action {
	case "AUTH":
		w.log("收到 AUTH 请求，返回认证信息")
		result = w.getAuthData()
	case "HTTP_REQUEST":
		var reqData HTTPRequestData
		if err := json.Unmarshal(msg.Data, &reqData); err != nil {
			w.log(fmt.Sprintf("HTTP_REQUEST 数据解析失败: %v", err))
			return
		}
		w.log(fmt.Sprintf("收到 HTTP_REQUEST: %s", reqData.URL))
		resp := ExecuteHTTPViaProxy(w.dialer, reqData)
		result = resp
		w.stats.HTTPRequests++
	case "PING":
		w.log("收到 PING，回复 PONG")
		result = map[string]interface{}{}
	default:
		w.log(fmt.Sprintf("未知 action: %s", msg.Action))
		return
	}

	response := map[string]interface{}{
		"id":           msg.ID,
		"origin_action": msg.Action,
		"result":       result,
	}
	responseJSON, _ := json.Marshal(response)

	if conn != nil {
		conn.WriteMessage(websocket.TextMessage, responseJSON)
	}
	w.emitStatus()
}

func (w *GrassWorker) getAuthData() map[string]interface{} {
	return map[string]interface{}{
		"browser_id":   w.browserID,
		"user_id":      w.userID,
		"user_agent":   UserAgent,
		"timestamp":    time.Now().Unix(),
		"device_type":  "extension",
		"version":      Version,
		"extension_id": ExtensionID,
	}
}

func (w *GrassWorker) sendPing(conn *websocket.Conn) {
	ping := map[string]interface{}{
		"id":      uuid.New().String(),
		"version": "1.0.0",
		"action":  "PING",
		"data":    map[string]interface{}{},
	}
	data, _ := json.Marshal(ping)
	if conn != nil {
		conn.WriteMessage(websocket.TextMessage, data)
	}
}

func (w *GrassWorker) scheduleReconnect() {
	w.stats.Reconnects++
	w.emitStatus()
	w.sleepOrStop(ReconnectDelay)
}

func (w *GrassWorker) sleepOrStop(d time.Duration) bool {
	select {
	case <-w.stopCh:
		return false
	case <-time.After(d):
		return true
	}
}

// isProxyConnectError 判断是否是代理本身连接失败
func isProxyConnectError(err error) bool {
	errStr := err.Error()
	// SOCKS5 代理连接失败的常见错误
	proxyErrors := []string{
		"connection refused",
		"no route to host",
		"network is unreachable",
		"i/o timeout",
		"socks connect",
		"dial tcp",
		"connectex",
		"An existing connection was forcibly closed",
		"No connection could be made because the target machine actively refused it",
	}
	for _, pe := range proxyErrors {
		if strings.Contains(errStr, pe) {
			return true
		}
	}
	return false
}

func (w *GrassWorker) emitStatus() {
	if w.statusCh == nil {
		return
	}
	dest := "N/A"
	if w.currentDest < len(w.destinations) {
		dest = w.destinations[w.currentDest]
	}
	wsState := "NONE"
	if w.wsConn != nil {
		wsState = "OPEN"
	}

	status := WorkerStatus{
		WorkerID:               w.workerID,
		ProxyID:                w.proxy.ID,
		ProxyLabel:             fmt.Sprintf("%s:%d", w.proxy.Host, w.proxy.Port),
		UserID:                 w.userID,
		BrowserID:              w.browserID,
		IsRunning:              w.isRunning,
		Status:                 w.status,
		WsState:                wsState,
		CurrentDest:            dest,
		ConsecutiveDisconnects: w.consecDiscon,
		ProxyErrors:            w.proxyErrors,
		Stats:                  w.stats,
	}

	select {
	case w.statusCh <- status:
	default:
	}
}

func (w *GrassWorker) log(msg string) {
	timestamp := time.Now().Format("15:04:05.000")
	entry := LogEntry{
		Timestamp: timestamp,
		WorkerID:  w.workerID,
		Message:   msg,
	}
	log.Printf("[%s][%s] %s", timestamp, w.workerID, msg)
	if w.logCh != nil {
		select {
		case w.logCh <- entry:
		default:
		}
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
