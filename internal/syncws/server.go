//go:build !js

package syncws

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"botcam/internal/avatar"
)

type wsClient struct {
	info PeerInfo
	conn *websocket.Conn
	send chan []byte
}

// Server is the desktop WebSocket pairing hub, HTTP Agent Hook receiver
// (/api/hook), and embedded Mobile OLED + Camera Companion (/cam).
type Server struct {
	mu       sync.RWMutex
	port     int
	pairCode string
	lanIP    string
	running  bool
	srv      *http.Server
	clients  map[*wsClient]struct{}
	nextID   int

	lastAgent  string
	lastState  avatar.AgentState
	lastDetail string
	lastPreset string
	lastBgMode avatar.BackgroundMode

	OnMessage func(Message, PeerInfo)
	OnPeers   func([]PeerInfo)
	OnHook    func(agent string, st avatar.AgentState, detail string)
}

// NewServer constructs a desktop WebSocket hub with a fresh 6-digit pairing code.
func NewServer(port int) *Server {
	if port <= 0 {
		port = 8765
	}
	return &Server{
		port:       port,
		pairCode:   generatePairCode(),
		lanIP:      detectLANIP(),
		clients:    make(map[*wsClient]struct{}),
		lastState:  avatar.StateIdle,
		lastPreset: avatar.PackWebRin,
		lastBgMode: avatar.BgOLED,
	}
}

// Start binds the HTTP + WebSocket server on 0.0.0.0:<port>.
func (s *Server) Start() error {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return nil
	}
	addr := fmt.Sprintf("0.0.0.0:%d", s.port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", s.handleWS)
	mux.HandleFunc("/api/hook", s.handleHook)
	mux.HandleFunc("/api/status", s.handleStatus)
	mux.HandleFunc("/cam", s.handleCompanionPage)
	mux.HandleFunc("/", s.handleCompanionPage)

	s.srv = &http.Server{Handler: mux}
	s.running = true
	s.lanIP = detectLANIP()
	s.mu.Unlock()

	go func() {
		_ = s.srv.Serve(ln)
	}()
	return nil
}

// Stop shuts down the server and closes connected clients.
func (s *Server) Stop() {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return
	}
	s.running = false
	srv := s.srv
	for c := range s.clients {
		_ = c.conn.Close(websocket.StatusGoingAway, "server stopped")
		delete(s.clients, c)
	}
	s.mu.Unlock()

	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}
	s.notifyPeers()
}

// Running reports whether the WebSocket server is listening.
func (s *Server) Running() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.running
}

// Port returns the configured TCP port.
func (s *Server) Port() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.port
}

// PairCode returns the current 6-digit pairing PIN.
func (s *Server) PairCode() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.pairCode
}

// RotatePairCode issues a new 6-digit pairing PIN.
func (s *Server) RotatePairCode() string {
	code := generatePairCode()
	s.mu.Lock()
	s.pairCode = code
	s.mu.Unlock()
	return code
}

// LocalIP returns the detected LAN IPv4 address.
func (s *Server) LocalIP() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lanIP
}

// CompanionURL returns the HTTP URL a phone can scan via QR code to pair & use phone camera.
func (s *Server) CompanionURL() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return fmt.Sprintf("http://%s:%d/cam?code=%s", s.lanIP, s.port, s.pairCode)
}

// WSURL returns the direct WebSocket pairing URL for native mobile clients.
func (s *Server) WSURL() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return fmt.Sprintf("ws://%s:%d/ws?code=%s", s.lanIP, s.port, s.pairCode)
}

// HookURL returns the local HTTP endpoint for coding agent hooks.
func (s *Server) HookURL() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return fmt.Sprintf("http://127.0.0.1:%d/api/hook", s.port)
}

// Peers returns a snapshot of connected paired devices.
func (s *Server) Peers() []PeerInfo {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]PeerInfo, 0, len(s.clients))
	for c := range s.clients {
		out = append(out, c.info)
	}
	return out
}

// UpdateSnapshot stores the host's latest avatar/agent state so newly paired
// phones immediately synchronize on connect.
func (s *Server) UpdateSnapshot(agent string, st avatar.AgentState, detail, preset string, bg avatar.BackgroundMode) {
	s.mu.Lock()
	s.lastAgent = agent
	s.lastState = st
	s.lastDetail = detail
	if preset != "" {
		s.lastPreset = preset
	}
	if bg != "" {
		s.lastBgMode = bg
	}
	s.mu.Unlock()
}

// BroadcastAll sends a Message to every connected WebSocket client.
func (s *Server) BroadcastAll(msg Message) {
	s.Broadcast(msg, nil)
}

// Broadcast sends a Message to every connected WebSocket client (optionally skipping one).
func (s *Server) Broadcast(msg Message, exclude *wsClient) {
	data, err := json.Marshal(msg)
	if err != nil {
		return
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for c := range s.clients {
		if c == exclude {
			continue
		}
		select {
		case c.send <- data:
		default:
		}
	}
}

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	code := strings.TrimSpace(q.Get("code"))
	s.mu.RLock()
	expected := s.pairCode
	s.mu.RUnlock()
	if code != expected {
		http.Error(w, "invalid pairing code", http.StatusUnauthorized)
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}

	devName := strings.TrimSpace(q.Get("device"))
	if devName == "" {
		devName = "Paired Device"
	}
	role := strings.TrimSpace(q.Get("role"))
	if role == "" {
		role = "mobile"
	}

	s.mu.Lock()
	s.nextID++
	cl := &wsClient{
		info: PeerInfo{
			ID:         fmt.Sprintf("peer-%d", s.nextID),
			DeviceName: devName,
			Role:       role,
			RemoteAddr: r.RemoteAddr,
		},
		conn: conn,
		send: make(chan []byte, 32),
	}
	s.clients[cl] = struct{}{}
	snapAgent, snapState, snapDetail := s.lastAgent, s.lastState, s.lastDetail
	snapPreset, snapBg := s.lastPreset, s.lastBgMode
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		delete(s.clients, cl)
		s.mu.Unlock()
		close(cl.send)
		_ = conn.Close(websocket.StatusNormalClosure, "")
		s.notifyPeers()
	}()

	s.notifyPeers()

	// Writer goroutine.
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() {
		for data := range cl.send {
			wctx, wcancel := context.WithTimeout(ctx, 2*time.Second)
			err := conn.Write(wctx, websocket.MessageText, data)
			wcancel()
			if err != nil {
				cancel()
				return
			}
		}
	}()

	// Send initial sync snapshot to the newly paired device.
	if b, err := json.Marshal(Message{
		Type:     "pair_ok",
		Agent:    snapAgent,
		State:    snapState,
		Detail:   snapDetail,
		PresetID: snapPreset,
		BgMode:   snapBg,
		Peers:    s.Peers(),
	}); err == nil {
		cl.send <- b
	}

	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var msg Message
		if json.Unmarshal(data, &msg) != nil {
			continue
		}
		if s.OnMessage != nil {
			s.OnMessage(msg, cl.info)
		}
		// Relay non-vision state updates to other paired devices.
		if msg.Type == "ball_throw" || msg.Type == "action" || msg.Type == "agent_state" || msg.Type == "avatar_config" {
			s.Broadcast(msg, cl)
		}
	}
}

func (s *Server) handleHook(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	var payload HookPayload
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&payload); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if payload.Agent == "" {
		payload.Agent = "agent"
	}
	st, detail := NormalizeHookState(payload)

	s.mu.Lock()
	s.lastAgent = payload.Agent
	s.lastState = st
	s.lastDetail = detail
	s.mu.Unlock()

	if s.OnHook != nil {
		s.OnHook(payload.Agent, st, detail)
	}
	s.Broadcast(Message{
		Type:   "agent_state",
		Agent:  payload.Agent,
		State:  st,
		Detail: detail,
	}, nil)

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":     true,
		"agent":  payload.Agent,
		"state":  st,
		"detail": detail,
	})
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	s.mu.RLock()
	resp := map[string]any{
		"running":  s.running,
		"port":     s.port,
		"lanIP":    s.lanIP,
		"agent":    s.lastAgent,
		"state":    s.lastState,
		"detail":   s.lastDetail,
		"presetId": s.lastPreset,
		"bgMode":   s.lastBgMode,
		"peers":    len(s.clients),
	}
	s.mu.RUnlock()
	_ = json.NewEncoder(w).Encode(resp)
}

func (s *Server) notifyPeers() {
	peers := s.Peers()
	if s.OnPeers != nil {
		s.OnPeers(peers)
	}
	s.Broadcast(Message{Type: "peer_list", Peers: peers}, nil)
}

func generatePairCode() string {
	n, err := rand.Int(rand.Reader, big.NewInt(900000))
	if err != nil {
		return "482915"
	}
	return fmt.Sprintf("%06d", 100000+n.Int64())
}

func detectLANIP() string {
	// Preferred non-loopback IPv4 address via UDP dial trick.
	if conn, err := net.Dial("udp", "8.8.8.8:80"); err == nil {
		defer conn.Close()
		if addr, ok := conn.LocalAddr().(*net.UDPAddr); ok && addr.IP != nil && !addr.IP.IsLoopback() {
			return addr.IP.String()
		}
	}
	if ifaces, err := net.Interfaces(); err == nil {
		for _, iface := range ifaces {
			if (iface.Flags&net.FlagUp) == 0 || (iface.Flags&net.FlagLoopback) != 0 {
				continue
			}
			addrs, _ := iface.Addrs()
			for _, a := range addrs {
				if ipnet, ok := a.(*net.IPNet); ok && ipnet.IP.To4() != nil && !ipnet.IP.IsLoopback() {
					return ipnet.IP.String()
				}
			}
		}
	}
	return "127.0.0.1"
}

// handleCompanionPage serves a sleek OLED mobile companion page that pairs over
// WebSocket, streams front-camera face & hand-grab tracking, and lets the user
// toss balls or trigger reactions directly from their phone browser.
func (s *Server) handleCompanionPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(companionHTML))
}

const companionHTML = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width,initial-scale=1,maximum-scale=1,user-scalable=no" />
<title>BotCam OLED Companion</title>
<style>
  * { box-sizing: border-box; -webkit-tap-highlight-color: transparent; }
  html, body { margin: 0; padding: 0; background: #000000; color: #f8fafc; font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif; min-height: 100vh; }
  .wrap { max-width: 460px; margin: 0 auto; padding: 18px 16px 36px; display: flex; flex-direction: column; gap: 14px; }
  .card { background: #090b10; border: 1px solid #1e2433; border-radius: 16px; padding: 14px; }
  h1 { font-size: 18px; margin: 0 0 4px; display: flex; align-items: center; justify-content: space-between; }
  .pill { font-size: 12px; padding: 4px 10px; border-radius: 999px; background: #1e293b; color: #94a3b8; }
  .pill.ok { background: #064e3b; color: #34d399; }
  .row { display: flex; gap: 8px; flex-wrap: wrap; }
  input { flex: 1; background: #020409; border: 1px solid #263044; color: #fff; border-radius: 10px; padding: 10px 12px; font-size: 15px; }
  button { background: #2563eb; color: #fff; border: 0; border-radius: 10px; padding: 10px 14px; font-size: 14px; font-weight: 600; cursor: pointer; }
  button.sec { background: #161b26; border: 1px solid #263044; color: #e2e8f0; }
  button.active { background: #059669; }
  .state-box { text-align: center; padding: 18px 10px; }
  .state-name { font-size: 26px; font-weight: 800; letter-spacing: 0.02em; }
  .state-sub { font-size: 13px; color: #94a3b8; margin-top: 4px; }
  #pad { height: 150px; background: #03050a; border: 1px dashed #293548; border-radius: 14px; display: flex; align-items: center; justify-content: center; color: #64748b; font-size: 13px; touch-action: none; user-select: none; position: relative; overflow: hidden; }
  video { width: 100%; border-radius: 12px; background: #000; transform: scaleX(-1); display: none; }
  .meta { font-size: 12px; color: #94a3b8; }
</style>
</head>
<body>
<div class="wrap">
  <div class="card">
    <h1><span>BotCam Companion</span><span id="status" class="pill">Offline</span></h1>
    <div class="row" style="margin-top:10px">
      <input id="code" placeholder="6-digit Pair Code" inputmode="numeric" />
      <button id="connectBtn">Pair</button>
    </div>
  </div>

  <div class="card state-box">
    <div id="agentState" class="state-name">IDLE</div>
    <div id="agentDetail" class="state-sub">Waiting for desktop agent hook...</div>
    <div class="row" style="justify-content:center; margin-top:12px">
      <button class="sec" onclick="sendAction('happy')">Happy</button>
      <button class="sec" onclick="sendAction('nod')">Nod</button>
      <button class="sec" onclick="sendAction('shake')">Shake</button>
      <button class="sec" onclick="sendAction('angry')">Angry</button>
    </div>
  </div>

  <div class="card">
    <div class="row" style="align-items:center; justify-content:space-between; margin-bottom:10px">
      <strong>Phone Camera Gaze &amp; Hand Grab</strong>
      <button id="camBtn" class="sec">Start Camera</button>
    </div>
    <video id="vid" playsinline muted></video>
    <div id="camMeta" class="meta">Streams face position &amp; hand-grab ball toss to desktop over WebSocket.</div>
  </div>

  <div class="card">
    <div style="margin-bottom:8px; font-weight:600">Swipe Pad — Flick to Toss Ball to Desktop</div>
    <div id="pad">Press, drag &amp; flick upward to throw a ball!</div>
  </div>
</div>
<script>
const params = new URLSearchParams(location.search);
const codeEl = document.getElementById('code');
const statusEl = document.getElementById('status');
const stateEl = document.getElementById('agentState');
const detailEl = document.getElementById('agentDetail');
const camBtn = document.getElementById('camBtn');
const camMeta = document.getElementById('camMeta');
const vid = document.getElementById('vid');
if (params.get('code')) codeEl.value = params.get('code');

let ws = null;
function connect() {
  if (ws) ws.close();
  const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
  const url = proto + '//' + location.host + '/ws?code=' + encodeURIComponent(codeEl.value.trim()) + '&role=web-cam&device=PhoneBrowser';
  ws = new WebSocket(url);
  ws.onopen = () => { statusEl.textContent = 'Paired'; statusEl.className = 'pill ok'; };
  ws.onclose = () => { statusEl.textContent = 'Offline'; statusEl.className = 'pill'; };
  ws.onmessage = (e) => {
    try {
      const m = JSON.parse(e.data);
      if (m.state) {
        stateEl.textContent = (m.state || 'idle').toUpperCase();
        detailEl.textContent = (m.agent ? m.agent + ' · ' : '') + (m.detail || 'Active');
      }
    } catch {}
  };
}
document.getElementById('connectBtn').onclick = connect;
if (codeEl.value) connect();

function send(obj) {
  if (ws && ws.readyState === 1) ws.send(JSON.stringify(obj));
}
function sendAction(a) { send({ type: 'action', action: a }); }

// Flick pad to throw ball straight to desktop avatar!
const pad = document.getElementById('pad');
let drag = null;
pad.addEventListener('pointerdown', (e) => {
  pad.setPointerCapture(e.pointerId);
  const r = pad.getBoundingClientRect();
  drag = { x: e.clientX, y: e.clientY, t: performance.now(), r };
});
pad.addEventListener('pointerup', (e) => {
  if (!drag) return;
  const dt = Math.max(0.04, (performance.now() - drag.t) / 1000);
  const nx = ((e.clientX - drag.r.left) / drag.r.width) * 2 - 1;
  const ny = ((e.clientY - drag.r.top) / drag.r.height) * 2 - 1;
  const vx = ((e.clientX - drag.x) / drag.r.width) / dt * 1.4;
  const vy = ((e.clientY - drag.y) / drag.r.height) / dt * 1.4;
  send({ type: 'ball_throw', ball: { x: nx, y: ny, vx: vx, vy: vy } });
  drag = null;
});

// Lightweight skin-blob face + hand-grab tracker in phone browser.
let camTimer = null, stream = null;
const cvs = document.createElement('canvas');
cvs.width = 80; cvs.height = 60;
const ctx = cvs.getContext('2d', { willReadFrequently: true });
let prevHX = 0, prevHY = 0, emaArea = 0;

camBtn.onclick = async () => {
  if (camTimer) {
    clearInterval(camTimer); camTimer = null;
    if (stream) stream.getTracks().forEach(t => t.stop());
    vid.style.display = 'none';
    camBtn.textContent = 'Start Camera';
    camBtn.classList.remove('active');
    return;
  }
  try {
    stream = await navigator.mediaDevices.getUserMedia({ video: { facingMode: 'user', width: 160, height: 120 } });
    vid.srcObject = stream;
    await vid.play();
    vid.style.display = 'block';
    camBtn.textContent = 'Stop Camera';
    camBtn.classList.add('active');
    camTimer = setInterval(processFrame, 65);
  } catch (err) {
    camMeta.textContent = 'Camera error (note: browsers require HTTPS or localhost for camera on non-local IPs): ' + err;
  }
};

function processFrame() {
  if (vid.readyState < 2) return;
  const vw = vid.videoWidth || 80, vh = vid.videoHeight || 60;
  const W = vh > vw ? 60 : 80, H = vh > vw ? 80 : 60;
  if (cvs.width !== W || cvs.height !== H) { cvs.width = W; cvs.height = H; }
  ctx.drawImage(vid, 0, 0, W, H);
  const d = ctx.getImageData(0, 0, W, H).data;
  let fSumX = 0, fSumY = 0, fCnt = 0;
  let hSumX = 0, hSumY = 0, hCnt = 0, hMinX = W, hMaxX = 0, hMinY = H, hMaxY = 0;
  for (let y = 0; y < H; y += 2) {
    for (let x = 0; x < W; x += 2) {
      const i = (y * W + x) * 4;
      const r = d[i], g = d[i+1], b = d[i+2];
      const Y = 0.299*r + 0.587*g + 0.114*b;
      const Cb = 128 - 0.1687*r - 0.3313*g + 0.5*b;
      const Cr = 128 + 0.5*r - 0.4187*g - 0.0813*b;
      if (Y > 45 && Cb >= 76 && Cb <= 128 && Cr >= 132 && Cr <= 176) {
        const mx = (W - 1) - x;
        if (y < H * 0.60 && mx > W * 0.22 && mx < W * 0.78) { fSumX += mx; fSumY += y; fCnt++; }
        else { hSumX += mx; hSumY += y; hCnt++; if (mx<hMinX)hMinX=mx; if(mx>hMaxX)hMaxX=mx; if(y<hMinY)hMinY=y; if(y>hMaxY)hMaxY=y; }
      }
    }
  }
  const hasFace = fCnt > 12;
  const faceX = hasFace ? (fSumX / fCnt / W) * 2 - 1 : 0;
  const faceY = hasFace ? (fSumY / fCnt / H) * 2 - 1 : 0;
  const hasHand = hCnt > 8;
  const handX = hasHand ? (hSumX / hCnt / W) * 2 - 1 : 0;
  const handY = hasHand ? (hSumY / hCnt / H) * 2 - 1 : 0;
  const handVX = (handX - prevHX) / 0.065;
  const handVY = (handY - prevHY) / 0.065;
  prevHX = handX; prevHY = handY;
  const boxA = Math.max(1, ((hMaxX - hMinX + 2)/2) * ((hMaxY - hMinY + 2)/2));
  const solidity = hCnt / boxA;
  if (hCnt > emaArea) emaArea = emaArea * 0.85 + hCnt * 0.15;
  const grab = hasHand && (solidity > 0.62 || (emaArea > 14 && hCnt < emaArea * 0.72));
  camMeta.textContent = (W > H ? '[LAND] ' : '[PORT] ') + (hasFace ? 'Face ('+faceX.toFixed(2)+','+faceY.toFixed(2)+') ' : 'No face ') + (hasHand ? (grab ? '· HAND GRAB!' : '· Hand open') : '');
  send({ type: 'vision', vision: { active: true, hasFace, faceX, faceY, hasHand, handX, handY, grab, handVX, handVY, source: 'phone-cam', status: camMeta.textContent, fps: 15, frameW: vw, frameH: vh } });
}
</script>
</body>
</html>`
