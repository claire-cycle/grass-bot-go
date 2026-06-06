package gui

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os/exec"
	"runtime"
	"strings"
	"sync"

	"grass-go/internal/config"
	"grass-go/internal/manager"
	"grass-go/internal/worker"

	"github.com/gorilla/websocket"
)

type GUI struct {
	manager    *manager.Manager
	cfg        *config.AppConfig
	configPath string

	wsClients   map[*websocket.Conn]bool
	wsMu        sync.Mutex
	upgrader    websocket.Upgrader
	logBuffer   []worker.LogEntry
	logMu       sync.Mutex
}

func NewGUI(cfg *config.AppConfig, mgr *manager.Manager, configPath string) *GUI {
	return &GUI{
		manager:    mgr,
		cfg:        cfg,
		configPath: configPath,
		wsClients:  make(map[*websocket.Conn]bool),
		upgrader:   websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }},
		logBuffer:  make([]worker.LogEntry, 0, 500),
	}
}

func (g *GUI) Run() error {
	mux := http.NewServeMux()
	mux.HandleFunc("/", g.handleIndex)
	mux.HandleFunc("/api/config", g.handleConfig)
	mux.HandleFunc("/api/proxies", g.handleProxies)
	mux.HandleFunc("/api/proxies/load", g.handleLoadProxies)
	mux.HandleFunc("/api/workers/start", g.handleStart)
	mux.HandleFunc("/api/workers/stop", g.handleStop)
	mux.HandleFunc("/api/workers/stop-one", g.handleStopOne)
	mux.HandleFunc("/api/workers/restart-one", g.handleRestartOne)
	mux.HandleFunc("/ws", g.handleWebSocket)

	// Find a free port
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	addr := listener.Addr().(*net.TCPAddr)
	url := fmt.Sprintf("http://127.0.0.1:%d", addr.Port)

	// Set manager callbacks
	g.manager.OnStatusUpdate(func(statuses []worker.WorkerStatus) {
		g.broadcast("status", statuses)
	})
	g.manager.OnLogEntry(func(entry worker.LogEntry) {
		g.logMu.Lock()
		g.logBuffer = append(g.logBuffer, entry)
		if len(g.logBuffer) > 500 {
			g.logBuffer = g.logBuffer[len(g.logBuffer)-500:]
		}
		g.logMu.Unlock()
		g.broadcast("log", entry)
	})

	log.Printf("GUI 启动: %s", url)

	// Open browser
	go func() {
		switch runtime.GOOS {
		case "windows":
			exec.Command("cmd", "/c", "start", url).Start()
		}
	}()

	return http.Serve(listener, mux)
}

func (g *GUI) broadcast(msgType string, data interface{}) {
	msg := map[string]interface{}{
		"type": msgType,
		"data": data,
	}
	jsonData, _ := json.Marshal(msg)

	g.wsMu.Lock()
	defer g.wsMu.Unlock()
	for conn := range g.wsClients {
		conn.WriteMessage(websocket.TextMessage, jsonData)
	}
}

func (g *GUI) handleIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write([]byte(indexHTML))
}

func (g *GUI) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	conn, err := g.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	g.wsMu.Lock()
	g.wsClients[conn] = true
	g.wsMu.Unlock()

	defer func() {
		g.wsMu.Lock()
		delete(g.wsClients, conn)
		g.wsMu.Unlock()
	}()

	// Send initial state
	g.sendJSON(conn, "config", g.cfg)
	g.sendJSON(conn, "status", g.manager.GetStatuses())

	g.logMu.Lock()
	logs := make([]worker.LogEntry, len(g.logBuffer))
	copy(logs, g.logBuffer)
	g.logMu.Unlock()
	g.sendJSON(conn, "logs", logs)

	for {
		_, _, err := conn.ReadMessage()
		if err != nil {
			break
		}
	}
}

func (g *GUI) sendJSON(conn *websocket.Conn, msgType string, data interface{}) {
	msg := map[string]interface{}{
		"type": msgType,
		"data": data,
	}
	jsonData, _ := json.Marshal(msg)
	conn.WriteMessage(websocket.TextMessage, jsonData)
}

func (g *GUI) handleConfig(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method == "GET" {
		json.NewEncoder(w).Encode(g.cfg)
		return
	}
	if r.Method == "POST" {
		var cfg config.AppConfig
		if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		g.cfg = &cfg
		config.SaveConfig(g.configPath, g.cfg)
		json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
		return
	}
}

func (g *GUI) handleProxies(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method == "POST" {
		var body struct {
			Action string   `json:"action"`
			Lines  []string `json:"lines"`
		}
		json.NewDecoder(r.Body).Decode(&body)

		switch body.Action {
		case "add":
			existing := make(map[string]bool)
			for _, p := range g.cfg.Proxies {
				existing[p] = true
			}
			for _, line := range body.Lines {
				line = strings.TrimSpace(line)
				if line != "" && !existing[line] {
					g.cfg.Proxies = append(g.cfg.Proxies, line)
					existing[line] = true
				}
			}
		case "clear":
			g.cfg.Proxies = []string{}
		case "remove":
			if len(body.Lines) > 0 {
				idx := -1
				for i, p := range g.cfg.Proxies {
					if p == body.Lines[0] {
						idx = i
						break
					}
				}
				if idx >= 0 {
					g.cfg.Proxies = append(g.cfg.Proxies[:idx], g.cfg.Proxies[idx+1:]...)
				}
			}
		}
		config.SaveConfig(g.configPath, g.cfg)
	}
	json.NewEncoder(w).Encode(g.cfg.Proxies)
}

func (g *GUI) handleLoadProxies(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	// This endpoint is called when the user selects a file
	// The actual file reading happens client-side via File API
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

func (g *GUI) handleStart(w http.ResponseWriter, r *http.Request) {
	g.manager.StartAll(g.cfg)
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

func (g *GUI) handleStop(w http.ResponseWriter, r *http.Request) {
	g.manager.StopAll()
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

func (g *GUI) handleStopOne(w http.ResponseWriter, r *http.Request) {
	var body struct {
		WorkerID string `json:"workerId"`
	}
	json.NewDecoder(r.Body).Decode(&body)
	g.manager.StopWorker(body.WorkerID)
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

func (g *GUI) handleRestartOne(w http.ResponseWriter, r *http.Request) {
	var body struct {
		WorkerID string `json:"workerId"`
	}
	json.NewDecoder(r.Body).Decode(&body)
	g.manager.RestartWorker(body.WorkerID)
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

const indexHTML = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<title>Grass Worker</title>
<style>
*{margin:0;padding:0;box-sizing:border-box}
:root{--bg:#1a1a2e;--bg2:#16213e;--bg3:#0f3460;--text:#e0e0e0;--text2:#a0a0b0;--accent:#4ecca3;--danger:#e74c3c;--warn:#f39c12;--ok:#2ecc71;--border:#2a2a4a}
body{font-family:'Segoe UI','Microsoft YaHei',sans-serif;background:var(--bg);color:var(--text);height:100vh;display:flex;flex-direction:column;font-size:13px}
header{display:flex;justify-content:space-between;align-items:center;padding:10px 20px;background:var(--bg2);border-bottom:1px solid var(--border)}
header h1{font-size:18px}.badge{background:var(--accent);color:var(--bg);padding:3px 10px;border-radius:12px;font-size:12px;font-weight:600}
.btn{padding:6px 14px;border:1px solid var(--border);border-radius:4px;background:var(--bg3);color:var(--text);cursor:pointer;font-size:12px}
.btn:hover:not(:disabled){background:var(--bg3)}.btn:disabled{opacity:.4;cursor:not-allowed}
.btn-p{background:var(--accent);color:var(--bg);border-color:var(--accent);font-weight:600}
.btn-p:hover:not(:disabled){background:#3dbb94}.btn-d{border-color:var(--danger);color:var(--danger)}
.btn-s{padding:4px 10px;font-size:11px}
main{display:flex;flex:1;overflow:hidden}
aside{width:320px;background:var(--bg2);border-right:1px solid var(--border);overflow-y:auto;flex-shrink:0}
section.panel{padding:15px;border-bottom:1px solid var(--border)}
section.panel h2{font-size:14px;margin-bottom:10px;display:flex;align-items:center;gap:8px}
.rt{flex:1;display:flex;flex-direction:column;overflow:hidden}
.tbl-wrap{flex:1;overflow:auto;padding:10px}
table{width:100%;border-collapse:collapse;font-size:12px}
th{position:sticky;top:0;background:var(--bg2);padding:8px 10px;text-align:left;font-weight:600;border-bottom:2px solid var(--accent);white-space:nowrap}
td{padding:6px 10px;border-bottom:1px solid var(--border);white-space:nowrap}
tr:hover td{background:#2a2a5a}
.st-OPEN{background:var(--ok);color:#fff}.st-CONNECTING{background:var(--warn);color:#fff}
.st-CLOSED{background:var(--danger);color:#fff}.st-STOPPED_DC_LIMIT{background:var(--danger);color:#fff}
.st-STOPPED_PROXY_ERROR{background:var(--danger);color:#fff}
.st-IDLE,.st-NONE{background:#555;color:#ccc}
.ws-OPEN{color:var(--ok)}.ws-CONNECTING{color:var(--warn)}.ws-CLOSED,.ws-CLOSING{color:var(--danger)}.ws-NONE{color:#555}
.cw{color:var(--danger);font-weight:600}
.ab{padding:2px 8px;font-size:11px;border-radius:3px;cursor:pointer;border:1px solid var(--border);background:var(--bg3);color:var(--text);margin-right:4px}
.ab:hover{background:#2a2a5a}
.log-sec{height:200px;border-top:1px solid var(--border);display:flex;flex-direction:column;flex-shrink:0}
.log-hdr{display:flex;justify-content:space-between;align-items:center;padding:6px 10px;background:var(--bg2);border-bottom:1px solid var(--border)}
.log{flex:1;overflow-y:auto;padding:8px 10px;font-family:Consolas,'Courier New',monospace;font-size:11px;line-height:1.5;background:var(--bg);color:var(--text2);white-space:pre-wrap;word-break:break-all}
.log .t{color:#666}.log .w{color:var(--accent)}.log .e{color:var(--danger)}
.user-item{display:flex;align-items:center;gap:6px;padding:6px 8px;background:var(--bg);border-radius:4px;margin-bottom:4px;font-size:12px}
.user-item .uid{flex:1;font-family:monospace;font-size:11px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.user-item input[type=number]{width:50px;padding:2px 6px;background:var(--bg3);border:1px solid var(--border);border-radius:3px;color:var(--text);text-align:center;font-size:12px}
.user-item .xd{background:none;border:none;color:var(--text2);cursor:pointer;font-size:14px;padding:2px 4px;border-radius:3px}
.user-item .xd:hover{color:var(--danger);background:rgba(231,76,60,.1)}
.proxy-item{padding:4px 8px;border-bottom:1px solid var(--border);display:flex;justify-content:space-between;align-items:center;font-family:monospace;font-size:11px}
.proxy-item:hover{background:#2a2a5a}
.proxy-item .xd{background:none;border:none;color:var(--text2);cursor:pointer;font-size:12px;padding:2px 4px}
.proxy-item .xd:hover{color:var(--danger)}
.proxy-actions{display:flex;gap:6px;margin-bottom:10px;flex-wrap:wrap}
.proxy-list{max-height:300px;overflow-y:auto}
dialog{background:var(--bg2);color:var(--text);border:1px solid var(--border);border-radius:8px;padding:0;max-width:450px;width:90%}
dialog::backdrop{background:rgba(0,0,0,.6)}
.dc{padding:20px}.dc h3{margin-bottom:15px}.dc label{display:block;margin-bottom:5px;font-size:12px;color:var(--text2)}
.dc input,.dc textarea{width:100%;padding:8px 10px;background:var(--bg);border:1px solid var(--border);border-radius:4px;color:var(--text);font-family:monospace;font-size:12px;margin-bottom:12px}
.dc textarea{resize:vertical}.dc input:focus,.dc textarea:focus{outline:none;border-color:var(--accent)}
.da{display:flex;justify-content:flex-end;gap:8px;margin-top:15px}
::-webkit-scrollbar{width:6px;height:6px}::-webkit-scrollbar-track{background:var(--bg)}::-webkit-scrollbar-thumb{background:var(--border);border-radius:3px}
</style>
</head>
<body>
<header>
<div style="display:flex;align-items:center;gap:15px"><h1>Grass Worker</h1><span id="wc" class="badge">0 运行中</span></div>
<div style="display:flex;align-items:center;gap:12px">
<label style="display:flex;align-items:center;gap:6px;font-size:12px;color:var(--text2);cursor:pointer"><input type="checkbox" id="as"> 自动启动</label>
<button class="btn btn-p" id="bs" onclick="startAll()">全部启动</button>
<button class="btn btn-d" id="bp" onclick="stopAll()" disabled>全部停止</button>
</div>
</header>
<main>
<aside>
<section class="panel"><h2>用户配置</h2><div id="ul"></div><button class="btn btn-s btn-p" onclick="addUser()">+ 添加用户</button></section>
<section class="panel"><h2>代理池 <span id="pc" class="badge" style="font-size:11px;background:var(--bg3);color:var(--text2)">0</span></h2>
<div class="proxy-actions"><button class="btn btn-s" onclick="loadFile()">加载文件</button><button class="btn btn-s" onclick="addProxy()">+ 添加</button><button class="btn btn-s btn-d" onclick="clearProxy()">清空</button></div>
<div id="pl" class="proxy-list"></div></section>
</aside>
<div class="rt">
<div class="tbl-wrap"><table><thead><tr><th>用户ID</th><th>代理</th><th>状态</th><th>WS</th><th>目标地址</th><th>Checkins</th><th>HTTP</th><th>错误</th><th>重连</th><th>连续断开</th><th>代理错误</th><th>操作</th></tr></thead>
<tbody id="tb"><tr><td colspan="12" style="text-align:center;color:var(--text2);padding:30px">暂无运行中的 Worker</td></tr></tbody></table></div>
<div class="log-sec"><div class="log-hdr"><h3>日志</h3><button class="btn btn-s" onclick="clearLog()">清空</button></div><pre id="log" class="log"></pre></div>
</div>
</main>
<dialog id="dlgUser"><div class="dc"><h3 id="dlgTitle">添加用户</h3>
<label>用户ID:</label><input type="text" id="dlgUid" placeholder="任意字符串">
<label>使用代理数量:</label><input type="number" id="dlgPc" min="1" value="1">
<div class="da"><button class="btn" onclick="document.getElementById('dlgUser').close()">取消</button><button class="btn btn-p" onclick="confirmUser()">确认</button></div></div></dialog>
<dialog id="dlgProxy"><div class="dc"><h3>添加代理</h3>
<label>代理列表 (每行一个, 格式 host:port:user:pass):</label><textarea id="dlgPx" rows="8" placeholder="1.2.3.4:1080:user:pass"></textarea>
<div class="da"><button class="btn" onclick="document.getElementById('dlgProxy').close()">取消</button><button class="btn btn-p" onclick="confirmProxy()">确认</button></div></div></dialog>
<script>
let cfg={userConfigs:[],proxies:[],autoStart:false};
let statuses=[];
let editIdx=-1;
let logLines=0;
const ws=new WebSocket('ws://'+location.host+'/ws');
ws.onmessage=e=>{const m=JSON.parse(e.data);if(m.type==='config'){cfg=m.data;renderUsers();renderProxies();document.getElementById('as').checked=cfg.autoStart}
else if(m.type==='status'){statuses=m.data;renderStatus()}
else if(m.type==='log'){appendLog(m.data)}
else if(m.type==='logs'){m.data.forEach(l=>appendLog(l))}};
function renderUsers(){const c=document.getElementById('ul');c.innerHTML='';
cfg.userConfigs.forEach((u,i)=>{const d=document.createElement('div');d.className='user-item';
d.innerHTML='<input type="checkbox" '+(u.enabled?'checked':'')+' onchange="toggleUser('+i+',this.checked)">'
+'<span class="uid" title="'+u.userId+'">'+(u.userId.length>16?u.userId.slice(0,8)+'...'+u.userId.slice(-4):u.userId)+'</span>'
+'<span>代理数:</span><input type="number" min="1" value="'+u.proxyCount+'" onchange="updatePc('+i+',this.value)">'
+'<button class="xd" onclick="editUser('+i+')">✎</button><button class="xd" onclick="delUser('+i+')">✕</button>';
c.appendChild(d)})}
function renderProxies(){const c=document.getElementById('pl');c.innerHTML='';document.getElementById('pc').textContent=cfg.proxies.length+' 个代理';
cfg.proxies.forEach((p,i)=>{const d=document.createElement('div');d.className='proxy-item';
const mask=p.split(':').slice(0,2).join(':');d.innerHTML='<span title="'+p+'">'+mask+'</span><button class="xd" onclick="delProxy('+i+')">✕</button>';
c.appendChild(d)})}
function renderStatus(){const tb=document.getElementById('tb');
if(!statuses.length){tb.innerHTML='<tr><td colspan="12" style="text-align:center;color:var(--text2);padding:30px">暂无运行中的 Worker</td></tr>';
document.getElementById('wc').textContent='0 运行中';return}
let run=0;tb.innerHTML='';
statuses.forEach(s=>{if(s.isRunning)run++;
const cc=s.consecutiveDisconnects>=7?'cw':'';const pc=s.proxyErrors>=3?'cw':'';
tb.innerHTML+='<tr><td title="'+s.userId+'">'+(s.userId.length>12?s.userId.slice(0,8)+'...':s.userId)+'</td>'
+'<td>'+s.proxyLabel+'</td><td><span class="st-'+s.status+'">'+s.status+'</span></td>'
+'<td class="ws-'+s.wsState+'">'+s.wsState+'</td>'
+'<td>'+(s.currentDest==='N/A'?'N/A':s.currentDest.split('?')[0].slice(0,25)+'...')+'</td>'
+'<td>'+s.stats.checkins+'</td><td>'+s.stats.httpRequests+'</td><td>'+s.stats.errors+'</td><td>'+s.stats.reconnects+'</td>'
+'<td class="'+cc+'">'+s.consecutiveDisconnects+'/10</td>'
+'<td class="'+pc+'">'+s.proxyErrors+'/5</td>'
+'<td><button class="ab" onclick="stopW(\''+s.workerId+'\')">■</button><button class="ab" onclick="restartW(\''+s.workerId+'\')">↻</button></td></tr>'});
document.getElementById('wc').textContent=run+' 运行中';
if(run===0){document.getElementById('bs').disabled=false;document.getElementById('bp').disabled=true}}
function appendLog(e){const log=document.getElementById('log');
const isErr=e.message.includes('失败')||e.message.includes('错误');
log.innerHTML+='<span class="t">['+e.timestamp+']</span> <span class="w">['+(e.workerId||'')+']</span> '+(isErr?'<span class="e">'+e.message+'</span>':e.message)+'\n';
logLines++;if(logLines>500){const lines=log.innerHTML.split('\n');if(lines.length>500){log.innerHTML=lines.slice(lines.length-500).join('\n');logLines=500}}
log.scrollTop=log.scrollHeight}
function clearLog(){document.getElementById('log').innerHTML='';logLines=0}
function addUser(){editIdx=-1;document.getElementById('dlgTitle').textContent='添加用户';document.getElementById('dlgUid').value='';document.getElementById('dlgUid').readOnly=false;document.getElementById('dlgPc').value='1';document.getElementById('dlgUser').showModal()}
function editUser(i){editIdx=i;const u=cfg.userConfigs[i];document.getElementById('dlgTitle').textContent='编辑用户';document.getElementById('dlgUid').value=u.userId;document.getElementById('dlgUid').readOnly=true;document.getElementById('dlgPc').value=u.proxyCount;document.getElementById('dlgUser').showModal()}
function confirmUser(){const uid=document.getElementById('dlgUid').value.trim();const pc=parseInt(document.getElementById('dlgPc').value)||1;
if(!uid){alert('请输入用户ID');return}
if(editIdx===-1){if(cfg.userConfigs.some(u=>u.userId===uid)){alert('该用户ID已存在');return}
cfg.userConfigs.push({userId:uid,proxyCount:pc,enabled:true})}else{cfg.userConfigs[editIdx].proxyCount=pc}
saveConfig();renderUsers();document.getElementById('dlgUser').close()}
function delUser(i){cfg.userConfigs.splice(i,1);saveConfig();renderUsers()}
function toggleUser(i,v){cfg.userConfigs[i].enabled=v;saveConfig()}
function updatePc(i,v){cfg.userConfigs[i].proxyCount=parseInt(v)||1;saveConfig()}
function loadFile(){const inp=document.createElement('input');inp.type='file';inp.accept='.txt';
inp.onchange=e=>{const f=e.target.files[0];if(!f)return;const r=new FileReader();
r.onload=ev=>{const lines=ev.target.result.split('\n').map(l=>l.trim()).filter(l=>l);
const existing=new Set(cfg.proxies);let added=0;lines.forEach(l=>{if(!existing.has(l)){cfg.proxies.push(l);existing.add(l);added++}});
saveConfig();renderProxies()};r.readAsText(f)};inp.click()}
function addProxy(){document.getElementById('dlgPx').value='';document.getElementById('dlgProxy').showModal()}
function confirmProxy(){const text=document.getElementById('dlgPx').value.trim();
if(text){const lines=text.split('\n').map(l=>l.trim()).filter(l=>l);const existing=new Set(cfg.proxies);
lines.forEach(l=>{if(!existing.has(l)){cfg.proxies.push(l);existing.add(l)}});saveConfig();renderProxies()}
document.getElementById('dlgProxy').close()}
function clearProxy(){if(confirm('确定清空所有代理?')){cfg.proxies=[];saveConfig();renderProxies()}}
function delProxy(i){cfg.proxies.splice(i,1);saveConfig();renderProxies()}
function startAll(){cfg.autoStart=document.getElementById('as').checked;saveConfig();
document.getElementById('bs').disabled=true;document.getElementById('bp').disabled=false;fetch('/api/workers/start',{method:'POST'})}
function stopAll(){document.getElementById('bs').disabled=false;document.getElementById('bp').disabled=true;fetch('/api/workers/stop',{method:'POST'})}
function stopW(id){fetch('/api/workers/stop-one',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({workerId:id})})}
function restartW(id){fetch('/api/workers/restart-one',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({workerId:id})})}
function saveConfig(){fetch('/api/config',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(cfg)})}
document.getElementById('as').onchange=function(){cfg.autoStart=this.checked;saveConfig()}
</script>
</body>
</html>`
