package manager

import (
	"fmt"
	"sync"
	"time"

	"grass-go/internal/config"
	"grass-go/internal/worker"
)

type Manager struct {
	workers     map[string]*worker.GrassWorker
	workerMu    sync.RWMutex
	statusCache map[string]worker.WorkerStatus
	statusMu    sync.RWMutex
	logCh       chan worker.LogEntry
	statusCh    chan worker.WorkerStatus

	onStatusUpdate func([]worker.WorkerStatus)
	onLogEntry     func(worker.LogEntry)

	stopBroadcast chan struct{}
	running       bool
}

type Assignment struct {
	Proxy  config.ProxyInfo
	UserID string
}

func NewManager() *Manager {
	return &Manager{
		workers:       make(map[string]*worker.GrassWorker),
		statusCache:   make(map[string]worker.WorkerStatus),
		logCh:         make(chan worker.LogEntry, 256),
		statusCh:      make(chan worker.WorkerStatus, 128),
		stopBroadcast: make(chan struct{}),
	}
}

func (m *Manager) OnStatusUpdate(fn func([]worker.WorkerStatus)) {
	m.onStatusUpdate = fn
}

func (m *Manager) OnLogEntry(fn func(worker.LogEntry)) {
	m.onLogEntry = fn
}

func (m *Manager) StartAll(cfg *config.AppConfig) {
	m.StopAll()
	time.Sleep(100 * time.Millisecond)

	assignments := m.assignProxies(cfg)
	if len(assignments) == 0 {
		m.logCh <- worker.LogEntry{
			Timestamp: time.Now().Format("15:04:05.000"),
			Message:   "没有可用的代理分配",
		}
		return
	}

	m.logCh <- worker.LogEntry{
		Timestamp: time.Now().Format("15:04:05.000"),
		Message:   "启动 " + fmtInt(len(assignments)) + " 个 workers...",
	}

	m.stopBroadcast = make(chan struct{})
	m.running = true
	go m.runBroadcastLoop()

	for _, a := range assignments {
		w, err := worker.NewWorker(a.Proxy, a.UserID, m.statusCh, m.logCh)
		if err != nil {
			m.logCh <- worker.LogEntry{
				Timestamp: time.Now().Format("15:04:05.000"),
				Message:   "创建 worker 失败: " + err.Error(),
			}
			continue
		}
		m.workerMu.Lock()
		m.workers[w.WorkerID()] = w
		m.workerMu.Unlock()
		w.Start()
	}
}

func (m *Manager) StopAll() {
	if m.running {
		m.running = false
		close(m.stopBroadcast)
	}

	m.workerMu.Lock()
	for _, w := range m.workers {
		w.Stop()
	}
	m.workers = make(map[string]*worker.GrassWorker)
	m.workerMu.Unlock()

	m.statusMu.Lock()
	m.statusCache = make(map[string]worker.WorkerStatus)
	m.statusMu.Unlock()

	if m.onStatusUpdate != nil {
		m.onStatusUpdate([]worker.WorkerStatus{})
	}
}

func (m *Manager) StopWorker(workerID string) {
	m.workerMu.Lock()
	w, ok := m.workers[workerID]
	if ok {
		w.Stop()
		delete(m.workers, workerID)
	}
	m.workerMu.Unlock()

	if ok {
		m.statusMu.Lock()
		delete(m.statusCache, workerID)
		m.statusMu.Unlock()
	}
}

func (m *Manager) RestartWorker(workerID string) {
	m.workerMu.RLock()
	w, ok := m.workers[workerID]
	if !ok {
		m.workerMu.RUnlock()
		return
	}
	proxyInfo := w.Proxy()
	userID := w.UserID()
	m.workerMu.RUnlock()

	m.StopWorker(workerID)

	newW, err := worker.NewWorker(proxyInfo, userID, m.statusCh, m.logCh)
	if err != nil {
		return
	}

	m.workerMu.Lock()
	m.workers[newW.WorkerID()] = newW
	m.workerMu.Unlock()
	newW.Start()
}

func (m *Manager) GetStatuses() []worker.WorkerStatus {
	m.statusMu.RLock()
	defer m.statusMu.RUnlock()

	statuses := make([]worker.WorkerStatus, 0, len(m.statusCache))
	for _, s := range m.statusCache {
		statuses = append(statuses, s)
	}
	return statuses
}

func (m *Manager) IsRunning() bool {
	return m.running
}

func (m *Manager) assignProxies(cfg *config.AppConfig) []Assignment {
	available := make([]string, len(cfg.Proxies))
	copy(available, cfg.Proxies)

	var assignments []Assignment

	for _, uc := range cfg.UserConfigs {
		if !uc.Enabled {
			continue
		}
		count := uc.ProxyCount
		if count > len(available) {
			count = len(available)
		}
		selected := available[:count]
		available = available[count:]

		proxies := config.ParseProxyLines(selected)
		for _, p := range proxies {
			assignments = append(assignments, Assignment{
				Proxy:  p,
				UserID: uc.UserID,
			})
		}
	}

	return assignments
}

func (m *Manager) runBroadcastLoop() {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-m.stopBroadcast:
			return
		case status := <-m.statusCh:
			m.statusMu.Lock()
			m.statusCache[status.WorkerID] = status
			m.statusMu.Unlock()
		case logEntry := <-m.logCh:
			if m.onLogEntry != nil {
				m.onLogEntry(logEntry)
			}
		case <-ticker.C:
			if m.onStatusUpdate != nil {
				m.onStatusUpdate(m.GetStatuses())
			}
		}
	}
}

func fmtInt(n int) string {
	return fmt.Sprintf("%d", n)
}
