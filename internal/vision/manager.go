package vision

import (
	"context"
	"encoding/json"
	"math"
	"sync"
	"time"
)

// Manager coordinates Local Camera, WebView Camera, Virtual Simulator, and
// Remote WebSocket camera feeds, delivering screen-orientation-adapted
// Observations to a callback.
type Manager struct {
	mu      sync.Mutex
	mode    Mode
	orient  OrientationConfig
	cancel  context.CancelFunc
	onObs   func(Observation)
	lastObs Observation
}

// NewManager constructs a vision Manager with Auto orientation adaptation.
func NewManager(onObs func(Observation)) *Manager {
	return &Manager{
		mode:   ModeOff,
		orient: DefaultOrientationConfig(),
		onObs:  onObs,
	}
}

// SetOrientation updates the live screen orientation and camera rotation/mirror settings.
func (m *Manager) SetOrientation(cfg OrientationConfig) {
	m.mu.Lock()
	m.orient = cfg
	m.mu.Unlock()
}

// Orientation returns a snapshot of the active OrientationConfig.
func (m *Manager) Orientation() OrientationConfig {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.orient
}

// Mode returns the currently active vision source mode.
func (m *Manager) Mode() Mode {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.mode
}

// Last returns the most recent Observation.
func (m *Manager) Last() Observation {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastObs
}

// Stop halts any active local camera or simulator goroutine.
func (m *Manager) Stop() {
	m.mu.Lock()
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	m.mode = ModeOff
	obs := Observation{Active: false, Source: "off", Status: "Camera Off"}
	m.lastObs = obs
	cb := m.onObs
	m.mu.Unlock()
	if cb != nil {
		cb(obs)
	}
}

// SetMode switches between ModeOff, ModeLocalCam, ModeRemoteWS, and ModeSimulated.
func (m *Manager) SetMode(mode Mode) {
	m.mu.Lock()
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	m.mode = mode
	if mode == ModeOff {
		obs := Observation{Active: false, Source: "off", Status: "Camera Off"}
		m.lastObs = obs
		cb := m.onObs
		m.mu.Unlock()
		if cb != nil {
			cb(obs)
		}
		return
	}
	if mode == ModeWebView {
		obs := Observation{Active: true, Source: "native-cam", Status: "Starting device camera (WebView)..."}
		m.lastObs = obs
		cb := m.onObs
		m.mu.Unlock()
		if cb != nil {
			cb(obs)
		}
		return
	}
	if mode == ModeRemoteWS {
		obs := Observation{Active: true, Source: "remote-ws", Status: "Waiting for paired phone camera (/cam)..."}
		m.lastObs = obs
		cb := m.onObs
		m.mu.Unlock()
		if cb != nil {
			cb(obs)
		}
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.mu.Unlock()

	if mode == ModeSimulated {
		go m.runSimulator(ctx)
		return
	}
	if mode == ModeLocalCam {
		go m.runLocalCamera(ctx)
	}
}

// FeedWebView parses JSON observations posted from the native core.WebView camera tracker.
func (m *Manager) FeedWebView(rawJSON string) {
	var obs Observation
	if err := json.Unmarshal([]byte(rawJSON), &obs); err != nil {
		return
	}
	m.mu.Lock()
	if m.mode != ModeWebView {
		m.mu.Unlock()
		return
	}
	obs.Active = true
	if obs.Source == "" {
		obs.Source = "native-cam"
	}
	m.lastObs = obs
	cb := m.onObs
	m.mu.Unlock()
	if cb != nil {
		cb(obs)
	}
}

// FeedRemote injects an Observation received over WebSocket from a paired phone camera.
func (m *Manager) FeedRemote(obs Observation) {
	m.mu.Lock()
	if m.mode == ModeOff {
		m.mode = ModeRemoteWS
	}
	if m.mode != ModeRemoteWS {
		m.mu.Unlock()
		return
	}
	obs.Active = true
	if obs.Source == "" {
		obs.Source = "phone-cam"
	}
	cfg := m.orient
	if cfg.Rotation != RotateAuto {
		obs = TransformObservation(obs, int(cfg.Rotation), !cfg.AutoMirror && !cfg.MirrorX)
	}
	m.lastObs = obs
	cb := m.onObs
	m.mu.Unlock()
	if cb != nil {
		cb(obs)
	}
}

func (m *Manager) emit(obs Observation) {
	m.mu.Lock()
	m.lastObs = obs
	cb := m.onObs
	m.mu.Unlock()
	if cb != nil {
		cb(obs)
	}
}

// runSimulator simulates a real person gently shifting in front of the screen
// and periodically raising a hand, grabbing a ball, aiming, and throwing it!
func (m *Manager) runSimulator(ctx context.Context) {
	ticker := time.NewTicker(33 * time.Millisecond)
	defer ticker.Stop()

	start := time.Now()
	prevHX, prevHY := -0.6, 0.25
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			t := now.Sub(start).Seconds()
			faceX := math.Sin(t*0.75) * 0.55
			faceY := math.Cos(t*0.52)*0.28 - 0.08

			// 6-second cycle: 0..2s open hand appears, 2..3.6s GRAB & aim, 3.6..4.1s flick throw!
			cycle := math.Mod(t, 6.0)
			hasHand := cycle < 4.4
			grab := cycle >= 1.6 && cycle < 3.65

			side := 1.0
			if int(t/6.0)%2 == 1 {
				side = -1.0
			}
			var hx, hy float64
			if cycle < 1.6 {
				hx = side * (0.68 - cycle*0.08)
				hy = 0.22 + math.Sin(cycle*3.0)*0.08
			} else if cycle < 3.65 {
				u := (cycle - 1.6) / 2.05
				hx = side * (0.55 - u*0.30)
				hy = 0.15 - math.Sin(u*math.Pi)*0.22
			} else {
				// Rapid flick toward avatar!
				u := (cycle - 3.65) / 0.75
				hx = side * (0.25 - u*0.55)
				hy = 0.05 - u*0.42
			}
			vx := (hx - prevHX) / 0.033
			vy := (hy - prevHY) / 0.033
			prevHX, prevHY = hx, hy

			// Smoothly animate articulated 21-point virtual hand skeleton across gestures!
			gesture := GestureOpen
			fingerCnt := 5
			var curls [5]float64
			if hasHand {
				if grab {
					gesture = GestureGrab
					fingerCnt = 0
					u := math.Min(1.0, (cycle-1.6)/0.25)
					for i := 0; i < 5; i++ {
						curls[i] = 0.08 + u*0.88
					}
				} else if cycle > 4.0 && cycle < 4.4 {
					gesture = GesturePeace
					fingerCnt = 2
					curls = CurlsForGesture(GesturePeace)
				} else {
					gesture = GestureOpen
					fingerCnt = 5
					// Subtle natural finger wave while open
					for i := 0; i < 5; i++ {
						curls[i] = 0.08 + 0.06*math.Sin(t*4.0+float64(i)*0.7)
					}
				}
			}
			var lms []HandLandmark
			if hasHand {
				tilt := math.Max(-0.35, math.Min(0.35, vx*0.18))
				lms = SynthesizeHandSkeleton(hx, hy, 0.28, tilt, curls)
			}

			status := "Sim: Tracking Person"
			if hasHand && grab {
				status = "Sim: GRAB FIST (21-pt skeleton)"
			} else if hasHand {
				status = "Sim: " + GestureDisplayName(gesture) + " (21-pt skeleton)"
			}
			m.emit(Observation{
				Active:        true,
				HasFace:       true,
				FaceX:         faceX,
				FaceY:         faceY,
				HasHand:       hasHand,
				HandX:         hx,
				HandY:         hy,
				Grab:          grab,
				Gesture:       gesture,
				FingerCount:   fingerCnt,
				HandScale:     0.28,
				HandLandmarks: lms,
				HandEngine:    "sim",
				HandVX:        vx,
				HandVY:        vy,
				Source:        "simulator",
				Status:        status,
				FPS:           30,
			})
		}
	}
}
