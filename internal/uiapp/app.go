package uiapp

import (
	"encoding/json"
	"fmt"
	"math"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"botcam/internal/avatar"
	"botcam/internal/hooks"
	"botcam/internal/stage"
	"botcam/internal/syncws"
	"botcam/internal/vision"
)

// Root is the top-level NSGo component.
// Architecture boundary:
//   - stage.StageView (NSGo Game Engine) renders the 2.5D avatar, ball physics, particles, and vision overlay.
//   - NSGo native UI renders ONLY the floating OLED-aware HUD and collapsible control drawer.
func Root(cx *core.Scope) core.Node {
	ui.SetAdapt(cx, ui.Adapt{
		Touch:   ui.TouchAuto,
		Compact: ui.CompactAuto,
		System:  ui.SystemAuto,
	})

	eng := stage.NewEngine()

	// Reactive UI state signals.
	drawerOpen := core.NewSignal(cx, false)
	zenOLED := core.NewSignal(cx, false)
	activeTab := core.NewSignal(cx, "avatar")

	// Avatar / Maker signals (default to the official bot-avatar.com Rin web pack!).
	presetID := core.NewSignal(cx, avatar.PackWebRin)
	bgMode := core.NewSignal(cx, string(avatar.BgOLED))
	headDepth := core.NewSignal(cx, eng.Avatar.Config.HeadDepth)
	hairDepth := core.NewSignal(cx, eng.Avatar.Config.HairDepth)
	shadeStr := core.NewSignal(cx, eng.Avatar.Config.ShadeStrength)
	eyeScale := core.NewSignal(cx, eng.Avatar.Config.EyeScale)
	autoBlink := core.NewSignal(cx, eng.Avatar.Config.AutoBlink)
	oledShift := core.NewSignal(cx, eng.Avatar.Config.OLEDShift)
	packPath := core.NewSignal(cx, "")
	packStatus := core.NewSignal(cx, "Loaded official bot-avatar.com web pack: Rin (Web)")

	// Agent & Hooks signals.
	agentName := core.NewSignal(cx, "ready")
	agentState := core.NewSignal(cx, string(avatar.StateIdle))
	agentDetail := core.NewSignal(cx, "Move pointer, toss ball, or trigger agent hook")
	hookAgents := core.NewSignalFunc(cx, hooks.DetectAll(), nil)
	hookMsg := core.NewSignal(cx, "")

	// Vision, Permissions, Orientation & Ball Physics signals.
	visionMode := core.NewSignal(cx, string(vision.ModeOff))
	visionStatus := core.NewSignal(cx, "Camera Off — tap Cam to enable on-device camera")
	visionTelemetry := core.NewSignal(cx, "Face: -- · Hand: --")
	visionFrameInfo := core.NewSignal(cx, "")
	camPermStatus := core.NewSignal(cx, "Checking...")
	camPermDenied := core.NewSignal(cx, false)
	showCamPiP := core.NewSignal(cx, true)
	showHandSkeleton := core.NewSignal(cx, true)
	handStyle := core.NewSignal(cx, string(stage.HandRender3D))
	gestureStatus := core.NewSignal(cx, "Gesture: -- · Polyfork 3D Hand Ready")
	streamCamToHost := core.NewSignal(cx, true)
	camRotMode := core.NewSignal(cx, "auto")     // "auto" | "0" | "90" | "180" | "270"
	camMirrorMode := core.NewSignal(cx, "auto")  // "auto" | "on" | "off"
	orientLock := core.NewSignal(cx, "free")     // "free" | "portrait" | "landscape"
	camWebRef := &core.Ref{}
	juggleCombo := core.NewSignal(cx, 0)
	totalHits := core.NewSignal(cx, 0)
	activeBalls := core.NewSignal(cx, 0)
	gravity := core.NewSignal(cx, float64(eng.Gravity))
	bounciness := core.NewSignal(cx, float64(eng.Bounciness))
	gyroEnabled := core.NewSignal(cx, true)
	gyroStatus := core.NewSignal(cx, "Gyro Gravity: Ready (tilt phone to roll & collide balls)")

	// WebSocket Pairing signals.
	serverRunning := core.NewSignal(cx, false)
	pairCode := core.NewSignal(cx, "")
	companionURL := core.NewSignal(cx, "")
	wsURL := core.NewSignal(cx, "")
	hookURL := core.NewSignal(cx, "http://127.0.0.1:8765/api/hook")
	peers := core.NewSignalFunc(cx, []syncws.PeerInfo(nil), nil)
	clientHost := core.NewSignal(cx, "192.168.1.100:8765")
	clientCode := core.NewSignal(cx, "")
	clientConnected := core.NewSignal(cx, false)
	clientStatus := core.NewSignal(cx, "Disconnected")
	qrScannerOpen := core.NewSignal(cx, false)
	qrScanStatus := core.NewSignal(cx, "Point rear camera at desktop BotCam QR code")
	qrWebRef := &core.Ref{}
	var qrDecoding atomic.Bool
	var prevVisionBeforeQR vision.Mode

	// WebSocket Server (desktop host) & Client (phone/remote).
	wsSrv := syncws.NewServer(8765)
	var wsCli *syncws.Client

	// Start Vision Manager -> feeds directly into Game Engine (and optionally relays phone cam -> desktop).
	var vMgr *vision.Manager
	var lastVisionUITick time.Time
	var lastVisionGesture vision.GestureKind
	var lastVisionActive bool
	vMgr = vision.NewManager(func(obs vision.Observation) {
		cx.Post(func() {
			// Feed Game Engine immediately on every single camera frame (zero throttling, 60fps!).
			eng.SetVision(stage.VisionInput{
				Active:        obs.Active,
				HasFace:       obs.HasFace,
				FaceX:         obs.FaceX,
				FaceY:         obs.FaceY,
				HasHand:       obs.HasHand,
				HandX:         obs.HandX,
				HandY:         obs.HandY,
				Grab:          obs.Grab,
				Gesture:       obs.Gesture,
				FingerCount:   obs.FingerCount,
				HandScale:     obs.HandScale,
				HandLandmarks: obs.HandLandmarks,
				HandEngine:    obs.HandEngine,
				HandVX:        obs.HandVX,
				HandVY:        obs.HandVY,
				Source:        obs.Source,
			})

			// Throttle native UI text signal updates (~6 Hz) unless state transitions,
			// preventing 60fps text re-layouts from stealing frame budget from the game stage!
			now := time.Now()
			stateChanged := obs.Active != lastVisionActive || obs.Gesture != lastVisionGesture
			if stateChanged || now.Sub(lastVisionUITick) >= 160*time.Millisecond {
				lastVisionUITick = now
				lastVisionActive = obs.Active
				lastVisionGesture = obs.Gesture
				visionStatus.Set(obs.Status)
				faceStr := "--"
				if obs.HasFace {
					faceStr = fmt.Sprintf("(%.2f, %.2f)", obs.FaceX, obs.FaceY)
				}
				handStr := "--"
				if obs.HasHand {
					g := vision.GestureDisplayName(obs.Gesture)
					if g == "NONE" {
						if obs.Grab {
							g = "GRAB"
						} else {
							g = "OPEN"
						}
					}
					handStr = fmt.Sprintf("(%.2f, %.2f) %s", obs.HandX, obs.HandY, g)
					engTag := obs.HandEngine
					if engTag == "" {
						engTag = "21pt"
					}
					gestureStatus.Set(fmt.Sprintf("Gesture: %s · %d/5 fingers · %d pts [%s]", g, obs.FingerCount, len(obs.HandLandmarks), engTag))
				} else {
					gestureStatus.Set("Gesture: -- · Show palm or tap Hand to preview skeleton")
				}
				visionTelemetry.Set(fmt.Sprintf("Face: %s · Hand: %s · %.0f fps", faceStr, handStr, obs.FPS))
				if obs.FrameW > 0 && obs.FrameH > 0 {
					visionFrameInfo.Set(fmt.Sprintf("Frame %dx%d · Rot %d°", obs.FrameW, obs.FrameH, obs.AppliedRotation))
				}
			}

			// If paired as a mobile/remote client and using on-device camera, stream vision telemetry to host!
			if streamCamToHost.GetUntracked() && obs.Source == "native-cam" && wsCli != nil && wsCli.Connected() {
				cp := obs
				_ = wsCli.Send(syncws.Message{Type: "vision", Vision: &cp})
			}
		})
	})

	updateCamPerm := func(st core.PermissionStatus) {
		camPermStatus.Set(formatPermStatus(st))
		camPermDenied.Set(st == core.PermissionDenied)
	}
	cx.PermissionStatus(core.PermissionCamera, updateCamPerm)

	// Reactively track device interface orientation & window aspect ratio and
	// push live rotation/mirror updates to both pure-Go vision.Manager and WebView camera!
	resolveOrient := func() (vision.OrientationConfig, bool) {
		win := cx.Env().Window()
		io := cx.Env().InterfaceOrientation()
		scr := interfaceToVisionOrient(io, win)
		land := scr.IsLandscape()
		if io == 0 && win.Width > 0 && win.Height > 0 {
			land = win.Width > win.Height
		}
		rot := parseRotationMode(camRotMode.Get())
		mStr := camMirrorMode.Get()
		cfg := vision.OrientationConfig{
			Screen:     scr,
			ScreenW:    int(win.Width),
			ScreenH:    int(win.Height),
			Rotation:   rot,
			AutoMirror: mStr == "auto",
			MirrorX:    mStr == "on",
		}
		return cfg, land
	}

	pushWebViewOrient := func() {
		cfg, land := resolveOrient()
		vMgr.SetOrientation(cfg)
		if visionMode.Get() == string(vision.ModeWebView) {
			mStr := camMirrorMode.Get()
			js := fmt.Sprintf(
				"window.botcamSetOrientation && window.botcamSetOrientation(%d, %t, %d, %q)",
				int(cfg.Screen), land, int(cfg.Rotation), mStr,
			)
			camWebRef.Evaluate(js, func(string, error) {})
		}
	}
	cx.Effect(pushWebViewOrient)

	// Optional screen orientation lock using NSGo's native RequestOrientation API.
	cx.Effect(func() {
		switch orientLock.Get() {
		case "portrait":
			cx.RequestOrientation(core.OrientationPortrait | core.OrientationPortraitUpsideDown)
		case "landscape":
			cx.RequestOrientation(core.OrientationLandscape)
		default:
			cx.RequestOrientation(0)
		}
	})

	// Gyroscope / Accelerometer motion stream driving real-time screen-space gravity
	// & shake impulses so balls fall, roll, and collide across the entire screen!
	var motionStream *core.SensorStream
	stopMotion := func() {
		if motionStream != nil {
			motionStream.Stop()
			motionStream = nil
		}
	}
	var startMotionWith func(sensors core.MotionSensors, allowFallback bool)
	startMotionWith = func(sensors core.MotionSensors, allowFallback bool) {
		stopMotion()
		cx.Run(func() {
			cx.RequestPermission(core.PermissionMotion, func(st core.PermissionStatus) {
				if !gyroEnabled.GetUntracked() {
					return
				}
				if !st.Allowed() && st != core.PermissionUnknown {
					gyroStatus.Set("Gyro unavailable (" + formatPermStatus(st) + ") — using screen-down gravity")
					return
				}
				opts := core.MotionOptions{
					Sensors:  sensors,
					Interval: 20 * time.Millisecond,
				}
				var lastGUpdate time.Time
				var lastFusedAt time.Time
				stream, err := cx.WatchMotion(opts, func(s core.MotionSample) {
					if !gyroEnabled.GetUntracked() {
						return
					}
					io := cx.Env().InterfaceOrientation()
					const g0 = 9.80665
					now := time.Now()
					hasGravity := false
					var gx, gy float64
					if s.Sensor == core.SensorDeviceMotion {
						gv := s.Gravity
						if math.Hypot(math.Hypot(gv.X, gv.Y), gv.Z) > 0.5 {
							ov := gv.InOrientation(io)
							gx = -ov.X / g0
							gy = ov.Y / g0
							hasGravity = true
							lastFusedAt = now
						}
						ua := s.UserAcceleration.InOrientation(io)
						if math.Hypot(ua.X, ua.Y) > 2.4 {
							eng.ApplyMotionImpulse(-ua.X*26, ua.Y*26)
						}
					} else if s.Sensor == core.SensorAccelerometer {
						// Use raw accelerometer only when fused DeviceMotion gravity isn't active.
						if now.Sub(lastFusedAt) > 250*time.Millisecond {
							ov := s.Vector.InOrientation(io)
							gx = -ov.X / g0
							gy = ov.Y / g0
							hasGravity = true
						}
					} else if s.Sensor == core.SensorGyroscope {
						rr := s.Vector.InOrientation(io)
						if math.Abs(rr.Z) > 2.2 {
							eng.ApplyMotionImpulse(-rr.Z*34, -math.Abs(rr.Z)*18)
						}
					}
					if hasGravity {
						eng.SetMotionGravity(gx, gy)
						if now.Sub(lastGUpdate) > 180*time.Millisecond {
							lastGUpdate = now
							egx, egy := eng.GravityVector()
							gyroStatus.Set(fmt.Sprintf("Gyro Active · Gravity (%.2fg, %.2fg)", egx/eng.Gravity, egy/eng.Gravity))
						}
					}
				}, func(err error) {
					if err != nil {
						if allowFallback && sensors != core.SensorAccelerometer {
							startMotionWith(core.SensorAccelerometer, false)
							return
						}
						gyroStatus.Set("Gyro fallback (screen-down): " + err.Error())
					}
				})
				if err != nil {
					if allowFallback && sensors != core.SensorAccelerometer {
						startMotionWith(core.SensorAccelerometer, false)
						return
					}
					gyroStatus.Set("Gyro unavailable: " + err.Error())
					return
				}
				motionStream = stream
				gyroStatus.Set("Gyro Gravity Active — tilt or rotate device!")
			})
		})
	}
	startMotion := func() {
		startMotionWith(core.SensorDeviceMotion|core.SensorAccelerometer|core.SensorGyroscope, true)
	}
	if runtime.GOOS == "android" || runtime.GOOS == "ios" {
		startMotion()
	}

	// enableDeviceCamera requests OS camera permission first, then activates
	// native core.WebView(Media: core.WebCamera) on mobile/desktop or Web WASM getUserMedia.
	enableDeviceCamera := func() {
		cx.Run(func() {
			cx.RequestPermission(core.PermissionCamera, func(st core.PermissionStatus) {
				updateCamPerm(st)
				if !st.Allowed() && st != core.PermissionUnavailable && st != core.PermissionUnknown {
					visionStatus.Set("Camera permission " + formatPermStatus(st) + " — open System Settings to allow")
					return
				}
				if runtime.GOOS != "js" && cx.Env().HasWebView() {
					visionMode.Set(string(vision.ModeWebView))
					vMgr.SetMode(vision.ModeWebView)
				} else {
					visionMode.Set(string(vision.ModeLocalCam))
					vMgr.SetMode(vision.ModeLocalCam)
				}
			})
		})
	}

	connectToDesktop := func(host, code string) {
		host = strings.TrimSpace(host)
		code = strings.TrimSpace(code)
		if host == "" {
			clientStatus.Set("Enter desktop IP:Port or scan Desktop QR")
			return
		}
		clientHost.Set(host)
		clientCode.Set(code)
		cx.Run(func() {
			cx.RequestPermission(core.PermissionLocalNetwork, func(core.PermissionStatus) {
				role := "mobile"
				if runtime.GOOS == "linux" || runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
					role = "desktop"
				}
				wsCli.Connect(host, code, "BotCam-"+runtime.GOOS, role)
			})
		})
	}

	closeQRScanner := func(restoreCam bool) {
		qrWebRef.Evaluate("window.botcamQRStop && window.botcamQRStop()", func(string, error) {})
		qrScannerOpen.Set(false)
		if restoreCam && prevVisionBeforeQR == vision.ModeWebView {
			prevVisionBeforeQR = vision.ModeOff
			visionMode.Set(string(vision.ModeWebView))
			vMgr.SetMode(vision.ModeWebView)
		} else {
			prevVisionBeforeQR = vision.ModeOff
		}
	}

	openQRScanner := func() {
		if !cx.Env().HasWebView() {
			clientStatus.Set("QR camera scanner requires WebView support")
			return
		}
		cx.Run(func() {
			cx.RequestPermission(core.PermissionCamera, func(st core.PermissionStatus) {
				updateCamPerm(st)
				if !st.Allowed() && st != core.PermissionUnavailable && st != core.PermissionUnknown {
					clientStatus.Set("Camera permission " + formatPermStatus(st) + " — allow Camera in Settings to scan QR")
					return
				}
				// Temporarily pause front tracking camera so rear QR scanner acquires hardware cleanly!
				if vMgr.Mode() == vision.ModeWebView {
					prevVisionBeforeQR = vision.ModeWebView
					visionMode.Set(string(vision.ModeOff))
					vMgr.SetMode(vision.ModeOff)
				} else {
					prevVisionBeforeQR = vision.ModeOff
				}
				qrScanStatus.Set("Point rear camera at desktop BotCam QR code")
				qrScannerOpen.Set(true)
			})
		})
	}

	applyScannedQRText := func(text string) {
		host, code, ok := syncws.ParsePairingQR(text)
		if !ok {
			preview := text
			if len(preview) > 48 {
				preview = preview[:48] + "..."
			}
			qrScanStatus.Set("Unrecognized QR: " + preview)
			return
		}
		closeQRScanner(false)
		activeTab.Set("pair")
		clientStatus.Set("Scanned " + host + " (PIN " + code + ") — connecting...")
		connectToDesktop(host, code)
	}

	handleQRWebMessage := func(raw string) {
		var msg struct {
			Type    string `json:"type"`
			Text    string `json:"text"`
			DataURL string `json:"dataUrl"`
			Status  string `json:"status"`
		}
		if err := json.Unmarshal([]byte(raw), &msg); err != nil {
			return
		}
		switch msg.Type {
		case "qr_status":
			if msg.Status != "" {
				qrScanStatus.Set(msg.Status)
			}
		case "qr_result":
			applyScannedQRText(msg.Text)
		case "qr_frame":
			if msg.DataURL == "" || !qrScannerOpen.GetUntracked() {
				return
			}
			if !qrDecoding.CompareAndSwap(false, true) {
				return
			}
			dataURL := msg.DataURL
			go func() {
				defer qrDecoding.Store(false)
				if txt, err := syncws.DecodeQRDataURL(dataURL); err == nil && txt != "" {
					cx.Post(func() {
						if qrScannerOpen.GetUntracked() {
							applyScannedQRText(txt)
						}
					})
				}
			}()
		}
	}

	applyAgentState := func(agent string, st avatar.AgentState, detail string, broadcast bool) {
		eng.Avatar.SetAgentState(agent, st, detail)
		if agent == "" {
			agent = "agent"
		}
		agentName.Set(agent)
		agentState.Set(string(st))
		if detail == "" {
			detail = avatar.StateLabel(st)
		}
		agentDetail.Set(detail)
		wsSrv.UpdateSnapshot(agent, st, detail, presetID.GetUntracked(), eng.BgMode)
		if broadcast {
			msg := syncws.Message{Type: "agent_state", Agent: agent, State: st, Detail: detail}
			wsSrv.BroadcastAll(msg)
			_ = wsCli.Send(msg)
		}
	}

	applyPreset := func(id string, broadcast bool) {
		if bp := avatar.BuiltinPack(id); bp != nil {
			eng.Avatar.Pack = bp
			presetID.Set(id)
			packStatus.Set("Official bot-avatar.com pack: " + bp.Name)
		} else {
			cfg := avatar.PresetByID(id)
			cfg.AutoBlink = autoBlink.GetUntracked()
			cfg.OLEDShift = oledShift.GetUntracked()
			eng.Avatar.Config = cfg
			eng.Avatar.Pack = nil
			presetID.Set(cfg.PresetID)
			headDepth.Set(cfg.HeadDepth)
			hairDepth.Set(cfg.HairDepth)
			shadeStr.Set(cfg.ShadeStrength)
			eyeScale.Set(cfg.EyeScale)
			packStatus.Set("Procedural Maker Preset: " + cfg.Name)
		}
		wsSrv.UpdateSnapshot(agentName.GetUntracked(), avatar.AgentState(agentState.GetUntracked()), agentDetail.GetUntracked(), presetID.GetUntracked(), eng.BgMode)
		if broadcast {
			msg := syncws.Message{Type: "avatar_config", PresetID: presetID.GetUntracked(), BgMode: eng.BgMode}
			wsSrv.BroadcastAll(msg)
			_ = wsCli.Send(msg)
		}
	}

	applyBg := func(m avatar.BackgroundMode, broadcast bool) {
		eng.BgMode = m
		bgMode.Set(string(m))
		wsSrv.UpdateSnapshot(agentName.GetUntracked(), avatar.AgentState(agentState.GetUntracked()), agentDetail.GetUntracked(), presetID.GetUntracked(), m)
		if broadcast {
			msg := syncws.Message{Type: "avatar_config", PresetID: presetID.GetUntracked(), BgMode: m}
			wsSrv.BroadcastAll(msg)
			_ = wsCli.Send(msg)
		}
	}

	handleIncomingWS := func(msg syncws.Message) {
		switch msg.Type {
		case "pair_ok", "agent_state":
			if msg.State != "" {
				applyAgentState(msg.Agent, msg.State, msg.Detail, false)
			}
			if msg.PresetID != "" && msg.PresetID != presetID.GetUntracked() {
				applyPreset(msg.PresetID, false)
			}
			if msg.BgMode != "" && string(msg.BgMode) != bgMode.GetUntracked() {
				applyBg(msg.BgMode, false)
			}
		case "avatar_config":
			if msg.PresetID != "" {
				applyPreset(msg.PresetID, false)
			}
			if msg.BgMode != "" {
				applyBg(msg.BgMode, false)
			}
		case "action":
			if msg.Action != "" {
				eng.Avatar.Play(msg.Action)
			}
		case "ball_throw":
			if msg.Ball != nil {
				eng.SpawnRemoteBall(msg.Ball.X, msg.Ball.Y, msg.Ball.VX, msg.Ball.VY)
			}
		case "vision":
			if msg.Vision != nil {
				visionMode.Set(string(vision.ModeRemoteWS))
				vMgr.FeedRemote(*msg.Vision)
			}
		}
	}

	wsSrv.OnHook = func(agent string, st avatar.AgentState, detail string) {
		cx.Post(func() { applyAgentState(agent, st, detail, false) })
	}
	wsSrv.OnPeers = func(list []syncws.PeerInfo) {
		cx.Post(func() { peers.Set(list) })
	}
	wsSrv.OnMessage = func(msg syncws.Message, _ syncws.PeerInfo) {
		cx.Post(func() { handleIncomingWS(msg) })
	}

	wsCli = syncws.NewClient(
		func(msg syncws.Message) {
			cx.Post(func() { handleIncomingWS(msg) })
		},
		func(conn bool, st string) {
			cx.Post(func() {
				clientConnected.Set(conn)
				clientStatus.Set(st)
			})
		},
	)

	// Wire game engine stats & ball throw broadcast.
	eng.OnStats = func(j, h, n int) {
		juggleCombo.Set(j)
		totalHits.Set(h)
		activeBalls.Set(n)
	}
	eng.OnBallThrow = func(nx, ny, nvx, nvy float64) {
		msg := syncws.Message{
			Type: "ball_throw",
			Ball: &syncws.BallPayload{X: nx, Y: ny, VX: nvx, VY: nvy},
		}
		wsSrv.BroadcastAll(msg)
		_ = wsCli.Send(msg)
	}

	// Auto-start desktop WebSocket pairing & hook server on non-web desktop platforms.
	if runtime.GOOS != "js" && runtime.GOOS != "android" && runtime.GOOS != "ios" {
		if err := wsSrv.Start(); err == nil {
			serverRunning.Set(true)
			pairCode.Set(wsSrv.PairCode())
			companionURL.Set(wsSrv.CompanionURL())
			wsURL.Set(wsSrv.WSURL())
			hookURL.Set(wsSrv.HookURL())
		}
	}

	cx.Cleanup(func() {
		stopMotion()
		vMgr.Stop()
		wsCli.Disconnect()
		wsSrv.Stop()
	})

	// Keyboard shortcuts on desktop.
	cx.OnKey("space", func() { eng.SpawnQuickBall() })
	cx.OnKey("o", func() {
		if eng.BgMode == avatar.BgOLED {
			applyBg(avatar.BgObsidian, true)
		} else {
			applyBg(avatar.BgOLED, true)
		}
	})
	cx.OnKey("z", func() { zenOLED.Update(func(v bool) bool { return !v }) })
	cycleHandStyle := func() {
		var next stage.HandRenderMode
		switch stage.HandRenderMode(handStyle.GetUntracked()) {
		case stage.HandRender3D:
			next = stage.HandRenderSkeleton
		case stage.HandRenderSkeleton:
			next = stage.HandRender3DSkel
		default:
			next = stage.HandRender3D
		}
		handStyle.Set(string(next))
		eng.HandStyle = next
		showHandSkeleton.Set(true)
		eng.ShowHandSkeleton = true
		if visionMode.GetUntracked() == string(vision.ModeOff) {
			visionMode.Set(string(vision.ModeSimulated))
			vMgr.SetMode(vision.ModeSimulated)
		}
	}
	cx.OnKey("h", cycleHandStyle)

	// Helper styles that stay pure black in OLED mode.
	surfaceBg := func() core.Color {
		if bgMode.Get() == string(avatar.BgOLED) {
			return core.RGBA(0x06070A, 0.92)
		}
		if bgMode.Get() == string(avatar.BgLight) {
			return core.RGBA(0xFFFFFF, 0.93)
		}
		return core.RGBA(0x0E111A, 0.92)
	}
	textPrimary := func() core.Color {
		if bgMode.Get() == string(avatar.BgLight) {
			return core.RGB(0x0F172A)
		}
		return core.RGB(0xF8FAFC)
	}
	textMuted := func() core.Color {
		if bgMode.Get() == string(avatar.BgLight) {
			return core.RGB(0x475569)
		}
		return core.RGB(0x94A3B8)
	}
	borderCol := func() core.Color {
		if bgMode.Get() == string(avatar.BgLight) {
			return core.RGBA(0x0F172A, 0.12)
		}
		return core.RGBA(0xFFFFFF, 0.14)
	}

	// Tab 1: Avatar Maker & OLED
	avatarTab := func(cx *core.Scope) core.Node {
		return core.View{
			Style: core.Style{Gap: 12},
			Children: []core.Node{
				sectionTitle("Official bot-avatar.com Web Packs & Presets", textMuted),
				core.View{
					Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8},
					Children: []core.Node{
						presetChip("Rin (Web)", avatar.PackWebRin, presetID, func() { applyPreset(avatar.PackWebRin, true) }),
						presetChip("Nadeshiko (Web)", avatar.PackWebNadeshiko, presetID, func() { applyPreset(avatar.PackWebNadeshiko, true) }),
						presetChip("OLED Nova", "cyber", presetID, func() { applyPreset("cyber", true) }),
						presetChip("Mint Fox", "mint", presetID, func() { applyPreset("mint", true) }),
						presetChip("Vector Rin", "rin", presetID, func() { applyPreset("rin", true) }),
					},
				},
				sectionTitle("Backdrop & OLED Optimization", textMuted),
				core.View{
					Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8},
					Children: []core.Node{
						presetChip("OLED #000", string(avatar.BgOLED), bgMode, func() { applyBg(avatar.BgOLED, true) }),
						presetChip("Obsidian", string(avatar.BgObsidian), bgMode, func() { applyBg(avatar.BgObsidian, true) }),
						presetChip("Midnight", string(avatar.BgMidnight), bgMode, func() { applyBg(avatar.BgMidnight, true) }),
						presetChip("Light", string(avatar.BgLight), bgMode, func() { applyBg(avatar.BgLight, true) }),
					},
				},
				rowSwitch("Auto Blink", autoBlink.Get, func(v bool) {
					autoBlink.Set(v)
					eng.Avatar.Config.AutoBlink = v
				}, textPrimary),
				rowSwitch("OLED Anti-Burn-In Pixel Drift", oledShift.Get, func(v bool) {
					oledShift.Set(v)
					eng.Avatar.Config.OLEDShift = v
				}, textPrimary),

				sectionTitle("2.5D Maker Geometry", textMuted),
				sliderRow("Head Depth", headDepth.Get, 0.25, 0.65, 0.01, func(v float64) {
					headDepth.Set(v)
					eng.Avatar.Config.HeadDepth = v
				}, textPrimary),
				sliderRow("Hair Parallax", hairDepth.Get, 0.04, 0.22, 0.01, func(v float64) {
					hairDepth.Set(v)
					eng.Avatar.Config.HairDepth = v
				}, textPrimary),
				sliderRow("Turn Shading", shadeStr.Get, 0.0, 0.80, 0.02, func(v float64) {
					shadeStr.Set(v)
					eng.Avatar.Config.ShadeStrength = v
				}, textPrimary),
				sliderRow("Eye Scale", eyeScale.Get, 0.75, 1.35, 0.02, func(v float64) {
					eyeScale.Set(v)
					eng.Avatar.Config.EyeScale = v
				}, textPrimary),

				sectionTitle("Actions & Expressions", textMuted),
				core.View{
					Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8},
					Children: []core.Node{
						actionBtn("Blink", func() { triggerAction(eng, wsSrv, wsCli, avatar.ActionBlink) }),
						actionBtn("Nod", func() { triggerAction(eng, wsSrv, wsCli, avatar.ActionNod) }),
						actionBtn("Shake", func() { triggerAction(eng, wsSrv, wsCli, avatar.ActionShake) }),
						actionBtn("Happy", func() { triggerAction(eng, wsSrv, wsCli, avatar.ActionHappy) }),
						actionBtn("Angry", func() { triggerAction(eng, wsSrv, wsCli, avatar.ActionAngry) }),
					},
				},

				sectionTitle("Import bot-avatar.com/#/maker .json Pack", textMuted),
				ui.Input{
					Value:       packPath.Get,
					OnChange:    packPath.Set,
					Placeholder: "/path/to/my-avatar-pack.json",
					Label:       "Bot Avatar Pack JSON Path",
				},
				core.View{
					Style: core.Style{Direction: core.Row, Gap: 8},
					Children: []core.Node{
						ui.Button{
							Text:    "Load .json Pack",
							Size:    ui.SizeSmall,
							Variant: ui.ButtonPrimary,
							OnPress: func() {
								p := strings.TrimSpace(packPath.GetUntracked())
								if p == "" {
									packStatus.Set("Enter a path to a bot-avatar-pack .json file")
									return
								}
								lp, err := avatar.LoadPackFile(p)
								if err != nil {
									packStatus.Set("Load failed: " + err.Error())
									return
								}
								eng.Avatar.Pack = lp
								packStatus.Set("Loaded 2.5D Pack: " + lp.Name)
							},
						},
						ui.Button{
							Text:    "Use Built-in",
							Size:    ui.SizeSmall,
							Variant: ui.ButtonSecondary,
							OnPress: func() {
								eng.Avatar.Pack = nil
								packStatus.Set("Restored built-in Maker preset")
							},
						},
					},
				},
				core.Text{
					ContentFunc: packStatus.Get,
					StyleFunc:   func() core.Style { return core.Style{FontSize: 11, Color: textMuted()} },
				},
			},
		}
	}

	// Tab 2: Agent Hooks (pi, codex, agy, claude code)
	agentsTab := func(cx *core.Scope) core.Node {
		return core.View{
			Style: core.Style{Gap: 12},
			Children: []core.Node{
				sectionTitle("Live Agent State Preview", textMuted),
				core.View{
					Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8},
					Children: []core.Node{
						stateBtn("Idle", avatar.StateIdle, agentState, func() { applyAgentState("demo", avatar.StateIdle, "Standing by", true) }),
						stateBtn("Thinking", avatar.StateThinking, agentState, func() { applyAgentState("claude", avatar.StateThinking, "Reasoning...", true) }),
						stateBtn("Coding", avatar.StateCoding, agentState, func() { applyAgentState("codex", avatar.StateCoding, "Editing files", true) }),
						stateBtn("Waiting", avatar.StateWaiting, agentState, func() { applyAgentState("agy", avatar.StateWaiting, "Awaiting approval", true) }),
						stateBtn("Success", avatar.StateSuccess, agentState, func() { applyAgentState("pi", avatar.StateSuccess, "All tests pass!", true) }),
						stateBtn("Error", avatar.StateError, agentState, func() { applyAgentState("codex", avatar.StateError, "Build failed", true) }),
						stateBtn("Sleeping", avatar.StateSleeping, agentState, func() { applyAgentState("idle", avatar.StateSleeping, "Zzz...", true) }),
					},
				},

				sectionTitle("Desktop Agent Hook Integrations", textMuted),
				core.Text{
					ContentFunc: func() string { return "Webhook: POST " + hookURL.Get() },
					StyleFunc:   func() core.Style { return core.Style{FontSize: 11, Color: textMuted()} },
				},
				core.Show{
					When: func() bool { return hooks.Supported() },
					Then: func(cx *core.Scope) core.Node {
						return core.Dynamic(func(cx *core.Scope) core.Node {
							list := hookAgents.Get()
							rows := make([]core.Node, 0, len(list))
							for _, item := range list {
								ag := item
								btnLabel := "Install Hook"
								btnVar := ui.ButtonPrimary
								if ag.Installed {
									btnLabel = "Remove Hook"
									btnVar = ui.ButtonDanger
								}
								badge := "Not found"
								if ag.Detected {
									badge = "Detected"
								}
								if ag.Installed {
									badge = "Hook Active"
								}
								rows = append(rows, core.View{
									StyleFunc: func() core.Style {
										return core.Style{
											Padding:      core.All(10),
											CornerRadius: 10,
											BorderWidth:  1,
											BorderColor:  borderCol(),
											Gap:          6,
										}
									},
									Children: []core.Node{
										core.View{
											Style: core.Style{Direction: core.Row, JustifyContent: core.JustifySpaceBetween, AlignItems: core.AlignCenter, Gap: 8},
											Children: []core.Node{
												core.View{
													Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), Gap: 2},
													Children: []core.Node{
														core.Text{
															Content:   ag.Name + " · " + badge,
															StyleFunc: func() core.Style { return core.Style{FontSize: 13, FontWeight: core.FontWeightSemibold, Color: textPrimary()} },
														},
														core.Text{
															Content:   ag.ConfigPath,
															StyleFunc: func() core.Style { return core.Style{FontSize: 10, Color: textMuted()} },
														},
													},
												},
												ui.Button{
													Text:    btnLabel,
													Size:    ui.SizeSmall,
													Variant: btnVar,
													OnPress: func() {
														var err error
														if ag.Installed {
															err = hooks.Uninstall(ag.ID)
															if err == nil {
																hookMsg.Set("Removed hook for " + ag.Name)
															}
														} else {
															err = hooks.Install(ag.ID, hookURL.GetUntracked())
															if err == nil {
																hookMsg.Set("Installed hook for " + ag.Name + " (backup saved)")
															}
														}
														if err != nil {
															hookMsg.Set("Error: " + err.Error())
														}
														hookAgents.Set(hooks.DetectAll())
													},
												},
											},
										},
									},
								})
							}
							return core.View{Style: core.Style{Gap: 8}, Children: rows}
						})
					},
					Else: func(cx *core.Scope) core.Node {
						return core.Text{
							Content:   "Pair this phone to your desktop BotCam host (Pair tab) to receive live Claude Code, Codex, Pi, and AGY states.",
							StyleFunc: func() core.Style { return core.Style{FontSize: 12, Color: textMuted()} },
						}
					},
				},
				core.Text{
					ContentFunc: hookMsg.Get,
					StyleFunc:   func() core.Style { return core.Style{FontSize: 11, Color: core.RGB(0x34D399)} },
				},
			},
		}
	}

	// Tab 3: WebSocket Pairing (Desktop <-> Phone)
	pairTab := func(cx *core.Scope) core.Node {
		phonePairSection := core.View{
			Style: core.Style{Gap: 10},
			Children: []core.Node{
				sectionTitle("Pair to Desktop Host (Scan QR / PIN)", textMuted),
				core.View{
					Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8},
					Children: []core.Node{
						ui.Button{
							Text:    "Scan Desktop QR",
							TestID:  "scan-qr-btn",
							Size:    ui.SizeSmall,
							Variant: ui.ButtonPrimary,
							OnPress: openQRScanner,
						},
						ui.Button{
							Text:    "Pair & Connect",
							TestID:  "pair-connect-btn",
							Size:    ui.SizeSmall,
							Variant: ui.ButtonSecondary,
							OnPress: func() {
								connectToDesktop(clientHost.GetUntracked(), clientCode.GetUntracked())
							},
						},
						ui.Button{
							Text:    "Disconnect",
							Size:    ui.SizeSmall,
							Variant: ui.ButtonSecondary,
							OnPress: func() { wsCli.Disconnect() },
						},
					},
				},
				core.Text{
					TestID: "pair-client-status",
					ContentFunc: func() string {
						if clientConnected.Get() {
							return "Connected: " + clientStatus.Get()
						}
						return "Client: " + clientStatus.Get()
					},
					StyleFunc: func() core.Style {
						col := textMuted()
						if clientConnected.Get() {
							col = core.RGB(0x34D399)
						}
						return core.Style{FontSize: 12, Color: col}
					},
				},
				ui.Input{
					Value:       clientHost.Get,
					OnChange:    clientHost.Set,
					Placeholder: "192.168.1.100:8765",
					Label:       "Desktop Host IP:Port",
				},
				ui.Input{
					Value:       clientCode.Get,
					OnChange:    clientCode.Set,
					Placeholder: "6-digit Pairing PIN",
					Label:       "Pairing PIN",
				},
			},
		}

		desktopHostSection := core.Show{
			When: func() bool { return runtime.GOOS != "js" },
			Then: func(cx *core.Scope) core.Node {
				return core.View{
					Style: core.Style{Gap: 10},
					Children: []core.Node{
						sectionTitle("Desktop WebSocket Host", textMuted),
						core.View{
							Style: core.Style{Direction: core.Row, Gap: 8, AlignItems: core.AlignCenter},
							Children: []core.Node{
								ui.Button{
									Text:    "Start / Restart Hub",
									Size:    ui.SizeSmall,
									Variant: ui.ButtonPrimary,
									OnPress: func() {
										wsSrv.Stop()
										if err := wsSrv.Start(); err == nil {
											serverRunning.Set(true)
											pairCode.Set(wsSrv.PairCode())
											companionURL.Set(wsSrv.CompanionURL())
											wsURL.Set(wsSrv.WSURL())
											hookURL.Set(wsSrv.HookURL())
										}
									},
								},
								ui.Button{
									Text:    "New PIN",
									Size:    ui.SizeSmall,
									Variant: ui.ButtonSecondary,
									OnPress: func() {
										pairCode.Set(wsSrv.RotatePairCode())
										companionURL.Set(wsSrv.CompanionURL())
										wsURL.Set(wsSrv.WSURL())
									},
								},
							},
						},
						core.Show{
							When: serverRunning.Get,
							Then: func(cx *core.Scope) core.Node {
								return core.View{
									Style: core.Style{Gap: 8, AlignItems: core.AlignCenter},
									Children: []core.Node{
										QRView{DataFunc: companionURL.Get, Size: 156},
										core.Text{
											ContentFunc: func() string { return "Pairing PIN: " + pairCode.Get() },
											StyleFunc:   func() core.Style { return core.Style{FontSize: 16, FontWeight: core.FontWeightBold, Color: core.RGB(0x38BDF8)} },
										},
										core.Text{
											ContentFunc: func() string { return "Phone Browser / Cam: " + companionURL.Get() },
											StyleFunc:   func() core.Style { return core.Style{FontSize: 11, Color: textMuted()} },
										},
										core.Text{
											ContentFunc: func() string { return "Native WS: " + wsURL.Get() },
											StyleFunc:   func() core.Style { return core.Style{FontSize: 11, Color: textMuted()} },
										},
										core.Text{
											ContentFunc: func() string {
												ps := peers.Get()
												if len(ps) == 0 {
													return "Paired Devices: none yet"
												}
												names := make([]string, 0, len(ps))
												for _, p := range ps {
													names = append(names, p.DeviceName+" ("+p.Role+")")
												}
												return "Paired (" + fmt.Sprintf("%d", len(ps)) + "): " + strings.Join(names, ", ")
											},
											StyleFunc: func() core.Style { return core.Style{FontSize: 12, Color: core.RGB(0x34D399)} },
										},
									},
								}
							},
						},
					},
				}
			},
		}

		// On phones (Android/iOS), put "Scan Desktop QR" right at the top of the Pair tab!
		var children []core.Node
		if runtime.GOOS == "android" || runtime.GOOS == "ios" {
			children = []core.Node{phonePairSection, desktopHostSection}
		} else {
			children = []core.Node{desktopHostSection, phonePairSection}
		}
		return core.View{
			Style:    core.Style{Gap: 14},
			Children: children,
		}
	}

	// Tab 4: Camera Gaze, Mobile Permissions, Hand Grab & Ball Physics
	camTab := func(cx *core.Scope) core.Node {
		return core.View{
			Style: core.Style{Gap: 12},
			Children: []core.Node{
				sectionTitle("Camera Permissions & Device Tracking", textMuted),
				core.View{
					StyleFunc: func() core.Style {
						return core.Style{
							Direction:      core.Row,
							JustifyContent: core.JustifySpaceBetween,
							AlignItems:     core.AlignCenter,
							Padding:        core.All(10),
							CornerRadius:   10,
							BorderWidth:    1,
							BorderColor:    borderCol(),
							Gap:            8,
						}
					},
					Children: []core.Node{
						core.Text{
							TestID:      "camera-perm-status",
							ContentFunc: func() string { return "Camera Permission: " + camPermStatus.Get() },
							StyleFunc:   func() core.Style { return core.Style{FontSize: 12, FontWeight: core.FontWeightSemibold, Color: textPrimary()} },
						},
						core.Show{
							When: camPermDenied.Get,
							Then: func(cx *core.Scope) core.Node {
								return ui.Button{
									Text:    "Settings",
									TestID:  "open-cam-settings",
									Size:    ui.SizeSmall,
									Variant: ui.ButtonDanger,
									OnPress: func() { cx.OpenPermissionSettings(core.PermissionCamera, func(bool) {}) },
								}
							},
							Else: func(cx *core.Scope) core.Node {
								return ui.Button{
									Text:    "Grant",
									TestID:  "request-cam-perm",
									Size:    ui.SizeSmall,
									Variant: ui.ButtonSecondary,
									OnPress: func() {
										cx.RequestPermission(core.PermissionCamera, updateCamPerm)
									},
								}
							},
						},
					},
				},

				core.View{
					Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8},
					Children: []core.Node{
						presetChip("Off", string(vision.ModeOff), visionMode, func() {
							visionMode.Set(string(vision.ModeOff))
							vMgr.SetMode(vision.ModeOff)
						}),
						presetChip("Device Cam", string(vision.ModeWebView), visionMode, enableDeviceCamera),
						presetChip("FFmpeg Cam", string(vision.ModeLocalCam), visionMode, func() {
							visionMode.Set(string(vision.ModeLocalCam))
							vMgr.SetMode(vision.ModeLocalCam)
						}),
						presetChip("Remote WS", string(vision.ModeRemoteWS), visionMode, func() {
							visionMode.Set(string(vision.ModeRemoteWS))
							vMgr.SetMode(vision.ModeRemoteWS)
						}),
						presetChip("Simulator", string(vision.ModeSimulated), visionMode, func() {
							visionMode.Set(string(vision.ModeSimulated))
							vMgr.SetMode(vision.ModeSimulated)
						}),
					},
				},
				core.Show{
					When: func() bool { return visionMode.Get() == string(vision.ModeWebView) },
					Then: func(cx *core.Scope) core.Node {
						return core.View{
							Style: core.Style{Gap: 8},
							Children: []core.Node{
								core.View{
									Style: core.Style{Direction: core.Row, Gap: 8},
									Children: []core.Node{
										ui.Button{
											Text:    "Flip Front / Back",
											Size:    ui.SizeSmall,
											Variant: ui.ButtonSecondary,
											OnPress: func() {
												camWebRef.Evaluate("window.botcamFlip && window.botcamFlip()", func(string, error) {})
											},
										},
									},
								},
								rowSwitch("Show Camera PiP Preview", showCamPiP.Get, showCamPiP.Set, textPrimary),
								rowSwitch("Stream Phone Cam -> Desktop", streamCamToHost.Get, streamCamToHost.Set, textPrimary),
							},
						}
					},
				},
				core.Text{
					ContentFunc: visionStatus.Get,
					StyleFunc:   func() core.Style { return core.Style{FontSize: 12, Color: textPrimary()} },
				},
				rowSwitch("Show Virtual Hand (3D / Lines)", showHandSkeleton.Get, func(v bool) {
					showHandSkeleton.Set(v)
					eng.ShowHandSkeleton = v
				}, textPrimary),
				core.View{
					Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 6},
					Children: []core.Node{
						presetChip("3D Model", string(stage.HandRender3D), handStyle, func() {
							handStyle.Set(string(stage.HandRender3D))
							eng.HandStyle = stage.HandRender3D
						}),
						presetChip("Line Debug", string(stage.HandRenderSkeleton), handStyle, func() {
							handStyle.Set(string(stage.HandRenderSkeleton))
							eng.HandStyle = stage.HandRenderSkeleton
						}),
						presetChip("3D + Lines", string(stage.HandRender3DSkel), handStyle, func() {
							handStyle.Set(string(stage.HandRender3DSkel))
							eng.HandStyle = stage.HandRender3DSkel
						}),
					},
				},
				core.Text{
					TestID:      "gesture-status",
					ContentFunc: gestureStatus.Get,
					StyleFunc:   func() core.Style { return core.Style{FontSize: 11, FontWeight: core.FontWeightSemibold, Color: core.RGB(0x34D399)} },
				},
				core.Text{
					ContentFunc: visionTelemetry.Get,
					StyleFunc:   func() core.Style { return core.Style{FontSize: 11, Color: textMuted()} },
				},

				core.Text{
					TestID: "screen-orient-status",
					ContentFunc: func() string {
						cfg, _ := resolveOrient()
						info := visionFrameInfo.Get()
						if info != "" {
							return "Screen: " + cfg.Screen.String() + " · " + info
						}
						return "Screen: " + cfg.Screen.String()
					},
					StyleFunc: func() core.Style { return core.Style{FontSize: 11, Color: core.RGB(0x38BDF8)} },
				},

				sectionTitle("Screen Orientation & Camera Rotation", textMuted),
				core.View{
					Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 6},
					Children: []core.Node{
						presetChip("Rot Auto", "auto", camRotMode, func() { camRotMode.Set("auto") }),
						presetChip("0°", "0", camRotMode, func() { camRotMode.Set("0") }),
						presetChip("90°", "90", camRotMode, func() { camRotMode.Set("90") }),
						presetChip("180°", "180", camRotMode, func() { camRotMode.Set("180") }),
						presetChip("270°", "270", camRotMode, func() { camRotMode.Set("270") }),
					},
				},
				core.View{
					Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 6},
					Children: []core.Node{
						presetChip("Mirror Auto", "auto", camMirrorMode, func() { camMirrorMode.Set("auto") }),
						presetChip("Mirror On", "on", camMirrorMode, func() { camMirrorMode.Set("on") }),
						presetChip("Mirror Off", "off", camMirrorMode, func() { camMirrorMode.Set("off") }),
					},
				},
				core.View{
					Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 6},
					Children: []core.Node{
						presetChip("Lock: Free", "free", orientLock, func() { orientLock.Set("free") }),
						presetChip("Portrait", "portrait", orientLock, func() { orientLock.Set("portrait") }),
						presetChip("Landscape", "landscape", orientLock, func() { orientLock.Set("landscape") }),
					},
				},

				sectionTitle("Interactive Ball Physics & Gyroscope (NSGo Game)", textMuted),
				core.Text{
					Content:   "Tip: Tap Ball or Drop ×5 to drop glossy orbs; tilt/shake your phone to roll & collide them across the whole screen and bounce off the avatar!",
					StyleFunc: func() core.Style { return core.Style{FontSize: 11, Color: textMuted()} },
				},
				rowSwitch("Gyroscope Tilt Gravity", gyroEnabled.Get, func(v bool) {
					gyroEnabled.Set(v)
					eng.GyroEnabled = v
					if v {
						startMotion()
					} else {
						stopMotion()
						gyroStatus.Set("Gyro Off — standard downward gravity")
					}
				}, textPrimary),
				core.Text{
					TestID:      "gyro-status",
					ContentFunc: gyroStatus.Get,
					StyleFunc:   func() core.Style { return core.Style{FontSize: 11, Color: core.RGB(0x38BDF8)} },
				},
				core.View{
					Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8},
					Children: []core.Node{
						ui.Button{
							Text:    "Drop Ball",
							Size:    ui.SizeSmall,
							Variant: ui.ButtonPrimary,
							OnPress: func() { eng.SpawnQuickBall() },
						},
						ui.Button{
							Text:    "Drop ×5",
							TestID:  "drop-five-balls",
							Size:    ui.SizeSmall,
							Variant: ui.ButtonPrimary,
							OnPress: func() { eng.DropBalls(5) },
						},
						ui.Button{
							Text:    "Clear",
							Size:    ui.SizeSmall,
							Variant: ui.ButtonSecondary,
							OnPress: func() { eng.ClearBalls() },
						},
					},
				},
				core.Text{
					ContentFunc: func() string {
						return fmt.Sprintf("Active Balls: %d · Juggle Combo: %d · Total Hits: %d",
							activeBalls.Get(), juggleCombo.Get(), totalHits.Get())
					},
					StyleFunc: func() core.Style { return core.Style{FontSize: 12, Color: core.RGB(0xFBBF24)} },
				},
				sliderRow("Gravity", gravity.Get, 200, 1400, 20, func(v float64) {
					gravity.Set(v)
					eng.Gravity = float32(v)
				}, textPrimary),
				sliderRow("Bounciness", bounciness.Get, 0.3, 0.98, 0.02, func(v float64) {
					bounciness.Set(v)
					eng.Bounciness = float32(v)
				}, textPrimary),
			},
		}
	}

	return core.View{
		StyleFunc: func() core.Style {
			bg := core.RGB(0x000000)
			if bgMode.Get() == string(avatar.BgLight) {
				bg = core.RGB(0xF8FAFC)
			}
			return core.Style{
				FlexGrow:   1,
				FlexShrink: core.Shrink(1),
				Width:      core.Pct(100),
				Height:     core.Pct(100),
				Background: bg,
			}
		},
		Children: []core.Node{
			// Layer 1: Full-bleed NSGo Game Engine Stage (2.5D Avatar + Physics Ball + FX).
			stage.StageView{Engine: eng},

			// Layer 2: Minimal Floating Native UI Top Bar (hidden in Pure OLED Zen Mode).
			core.Show{
				When: func() bool { return !zenOLED.Get() },
				Then: func(cx *core.Scope) core.Node {
					return core.View{
						StyleFunc: func() core.Style {
							return core.Style{
								Position:       core.Absolute,
								Top:            core.Pt(12),
								Left:           core.Pt(12),
								Right:          core.Pt(12),
								Direction:      core.Row,
								Wrap:           core.Wrap,
								JustifyContent: core.JustifySpaceBetween,
								AlignItems:     core.AlignCenter,
								Gap:            8,
								PaddingEnv:     core.EnvEdges{Top: core.EnvSafeArea},
							}
						},
						Children: []core.Node{
							// Live Agent Status Pill
							core.View{
								StyleFunc: func() core.Style {
									return core.Style{
										Direction:    core.Row,
										AlignItems:   core.AlignCenter,
										Gap:          8,
										Padding:      core.Symmetric(6, 12),
										CornerRadius: 999,
										Background:   surfaceBg(),
										BorderWidth:  1,
										BorderColor:  borderCol(),
									}
								},
								Children: []core.Node{
									core.View{
										StyleFunc: func() core.Style {
											return core.Style{
												Width:        core.Pt(9),
												Height:       core.Pt(9),
												CornerRadius: 99,
												Background:   avatar.StateAccent(avatar.AgentState(agentState.Get())),
											}
										},
									},
									core.Text{
										TestID: "agent-status-pill",
										ContentFunc: func() string {
											st := avatar.StateLabel(avatar.AgentState(agentState.Get()))
											ag := agentName.Get()
											if ag != "" && ag != "ready" {
												return ag + " · " + st
											}
											return "BotCam · " + st
										},
										StyleFunc: func() core.Style {
											return core.Style{FontSize: 12, FontWeight: core.FontWeightSemibold, Color: textPrimary()}
										},
									},
								},
							},

							// Quick Action Native Buttons
							core.View{
								Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 6, AlignItems: core.AlignCenter},
								Children: []core.Node{
									core.Dynamic(func(*core.Scope) core.Node {
										active := visionMode.Get() == string(vision.ModeWebView) || visionMode.Get() == string(vision.ModeLocalCam)
										v := ui.ButtonSecondary
										if active {
											v = ui.ButtonPrimary
										}
										return ui.Button{
											Text:    "Cam",
											TestID:  "quick-cam",
											Size:    ui.SizeSmall,
											Variant: v,
											OnPress: func() {
												if active {
													visionMode.Set(string(vision.ModeOff))
													vMgr.SetMode(vision.ModeOff)
												} else {
													enableDeviceCamera()
												}
											},
										}
									}),
									core.Dynamic(func(*core.Scope) core.Node {
										simOn := visionMode.Get() == string(vision.ModeSimulated)
										v := ui.ButtonSecondary
										if simOn || (visionMode.Get() != string(vision.ModeOff) && showHandSkeleton.Get()) {
											v = ui.ButtonPrimary
										}
										return ui.Button{
											Text:    "Hand",
											TestID:  "quick-hand",
											Size:    ui.SizeSmall,
											Variant: v,
											OnPress: func() {
												m := visionMode.GetUntracked()
												if m == string(vision.ModeOff) {
													showHandSkeleton.Set(true)
													eng.ShowHandSkeleton = true
													visionMode.Set(string(vision.ModeSimulated))
													vMgr.SetMode(vision.ModeSimulated)
												} else if m == string(vision.ModeSimulated) {
													visionMode.Set(string(vision.ModeOff))
													vMgr.SetMode(vision.ModeOff)
												} else {
													next := !showHandSkeleton.GetUntracked()
													showHandSkeleton.Set(next)
													eng.ShowHandSkeleton = next
												}
											},
										}
									}),
									core.Dynamic(func(*core.Scope) core.Node {
										m := stage.HandRenderMode(handStyle.Get())
										lbl := "3D"
										v := ui.ButtonSecondary
										switch m {
										case stage.HandRenderSkeleton:
											lbl = "Lines"
											v = ui.ButtonPrimary
										case stage.HandRender3DSkel:
											lbl = "3D+L"
											v = ui.ButtonPrimary
										default:
											lbl = "3D"
											if visionMode.Get() != string(vision.ModeOff) && showHandSkeleton.Get() {
												v = ui.ButtonPrimary
											}
										}
										return ui.Button{
											Text:    lbl,
											TestID:  "quick-hand-mode",
											Size:    ui.SizeSmall,
											Variant: v,
											OnPress: cycleHandStyle,
										}
									}),
									ui.Button{
										Text:    "Ball",
										TestID:  "quick-ball",
										Size:    ui.SizeSmall,
										Variant: ui.ButtonSecondary,
										OnPress: func() { eng.SpawnQuickBall() },
									},
									ui.Button{
										Text:    "OLED",
										TestID:  "quick-oled",
										Size:    ui.SizeSmall,
										Variant: ui.ButtonSecondary,
										OnPress: func() {
											if eng.BgMode == avatar.BgOLED {
												applyBg(avatar.BgObsidian, true)
											} else {
												applyBg(avatar.BgOLED, true)
											}
										},
									},
									ui.Button{
										Text:    "Zen",
										TestID:  "quick-zen",
										Size:    ui.SizeSmall,
										Variant: ui.ButtonGhost,
										OnPress: func() {
											drawerOpen.Set(false)
											zenOLED.Set(true)
										},
									},
									ui.Button{
										Text:    "Menu",
										TestID:  "toggle-drawer",
										Size:    ui.SizeSmall,
										Variant: ui.ButtonPrimary,
										OnPress: func() { drawerOpen.Update(func(v bool) bool { return !v }) },
									},
								},
							},
						},
					}
				},
				Else: func(cx *core.Scope) core.Node {
					// Tiny ultra-dim OLED restore pill in top-right corner.
					return core.View{
						Style: core.Style{
							Position:   core.Absolute,
							Top:        core.Pt(12),
							Right:      core.Pt(12),
							PaddingEnv: core.EnvEdges{Top: core.EnvSafeArea},
						},
						Children: []core.Node{
							ui.Button{
								Text:    "UI",
								TestID:  "exit-zen",
								Size:    ui.SizeSmall,
								Variant: ui.ButtonGhost,
								OnPress: func() { zenOLED.Set(false) },
							},
						},
					}
				},
			},

			// Layer 1b: Native Mobile/Desktop Camera Sensor & PiP Preview (WebView with Media: core.WebCamera).
			core.Show{
				When: func() bool {
					return visionMode.Get() == string(vision.ModeWebView) && cx.Env().HasWebView()
				},
				Then: func(cx *core.Scope) core.Node {
					return core.View{
						TestID: "native-camera-pip",
						StyleFunc: func() core.Style {
							if zenOLED.Get() || !showCamPiP.Get() {
								// Keep sensor alive while staying invisible for pure OLED #000000 black!
								return core.Style{
									Position: core.Absolute,
									Bottom:   core.Pt(0),
									Left:     core.Pt(0),
									Width:    core.Pt(2),
									Height:   core.Pt(2),
									Opacity:  core.Alpha(0.01),
								}
							}
							_, land := resolveOrient()
							pipW, pipH := core.Points(96), core.Points(128)
							if land {
								pipW, pipH = 132, 96
							}
							return core.Style{
								Position:     core.Absolute,
								Bottom:       core.Pt(14),
								Left:         core.Pt(14),
								Width:        core.Pt(pipW),
								Height:       core.Pt(pipH),
								CornerRadius: 12,
								Overflow:     core.Hidden,
								BorderWidth:  1,
								BorderColor:  borderCol(),
								Background:   core.RGB(0x000000),
								PaddingEnv:   core.EnvEdges{Bottom: core.EnvSafeArea, Left: core.EnvSafeArea},
							}
						},
						Children: []core.Node{
							core.WebView{
								Ref:            camWebRef,
								TestID:         "camera-webview",
								Media:          core.WebCamera,
								Muted:          true,
								NoScroll:       true,
								MessageOrigins: []string{"*"},
								Source: core.WebSource{
									HTML:    vision.CameraTrackerHTML,
									BaseURL: "https://botcam.local/",
								},
								Style: core.Style{
									Width:  core.Pct(100),
									Height: core.Pct(100),
								},
								OnLoad: func(core.WebNavigation) {
									pushWebViewOrient()
								},
								OnMessage: func(data string) {
									vMgr.FeedWebView(data)
								},
								OnError: func(err error) {
									if err != nil {
										visionStatus.Set("WebView camera error: " + err.Error())
									}
								},
							},
						},
					}
				},
			},

			// Layer 3: Collapsible Native UI Control Drawer (Avatar Maker / Agent Hooks / WS Pair / Camera).
			core.Show{
				When: func() bool { return drawerOpen.Get() && !zenOLED.Get() },
				Then: func(cx *core.Scope) core.Node {
					return core.View{
						TestID: "control-drawer",
						StyleFunc: func() core.Style {
							win := cx.Env().Window()
							safe := cx.Env().SafeArea()
							portraitCompact := win.Width > 0 && win.Width < 640 && win.Height >= win.Width
							landscapePhone := win.Width > 0 && win.Width > win.Height && win.Height < 520
							st := core.Style{
								Position:     core.Absolute,
								Background:   surfaceBg(),
								BorderWidth:  1,
								BorderColor:  borderCol(),
								CornerRadius: 16,
								Padding:      core.All(14),
								Gap:          12,
							}
							if portraitCompact {
								st.Left = core.Pt(10)
								st.Right = core.Pt(10)
								st.Bottom = core.Pt(10)
								st.MaxHeight = core.Pct(64)
								st.PaddingEnv = core.EnvEdges{Bottom: core.EnvSafeArea}
							} else if landscapePhone {
								st.Top = core.Pt(safe.Top + 62)
								st.Right = core.Pt(safe.Right + 12)
								st.Bottom = core.Pt(safe.Bottom + 10)
								st.Width = core.Pt(320)
							} else {
								st.Top = core.Pt(safe.Top + 62)
								st.Right = core.Pt(safe.Right + 14)
								st.Bottom = core.Pt(safe.Bottom + 14)
								st.Width = core.Pt(350)
							}
							return st
						},
						Children: []core.Node{
							ui.Tabs[string]{
								Variant: ui.TabsSegmented,
								Size:    ui.SizeSmall,
								Equal:   true,
								Options: []ui.Option[string]{
									{Value: "avatar", Label: "Avatar"},
									{Value: "agents", Label: "Hooks"},
									{Value: "pair", Label: "Pair"},
									{Value: "cam", Label: "Cam"},
								},
								Value:    activeTab.Get,
								OnChange: activeTab.Set,
								Label:    "Inspector Sections",
							},
							core.Scroll{
								Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1)},
								Children: []core.Node{
									core.Dynamic(func(cx *core.Scope) core.Node {
										switch activeTab.Get() {
										case "agents":
											return agentsTab(cx)
										case "pair":
											return pairTab(cx)
										case "cam":
											return camTab(cx)
										default:
											return avatarTab(cx)
										}
									}),
								},
							},
						},
					}
				},
			},

			// Layer 4: Full-featured Rear-Camera QR Scanner Overlay (scans Desktop BotCam QR to auto-pair!).
			core.Show{
				When: func() bool { return qrScannerOpen.Get() && cx.Env().HasWebView() },
				Then: func(cx *core.Scope) core.Node {
					return core.View{
						TestID: "qr-scanner-modal",
						StyleFunc: func() core.Style {
							safe := cx.Env().SafeArea()
							return core.Style{
								Position:       core.Absolute,
								Top:            core.Pt(0),
								Left:           core.Pt(0),
								Right:          core.Pt(0),
								Bottom:         core.Pt(0),
								Background:     core.RGBA(0x000000, 0.86),
								AlignItems:     core.AlignCenter,
								JustifyContent: core.JustifyCenter,
								Padding: core.Edges{
									Top:    safe.Top + 14,
									Bottom: safe.Bottom + 14,
									Left:   safe.Left + 14,
									Right:  safe.Right + 14,
								},
							}
						},
						Children: []core.Node{
							core.View{
								StyleFunc: func() core.Style {
									win := cx.Env().Window()
									land := win.Width > win.Height && win.Height > 0
									cardW := core.Pct(96)
									cardH := core.Pct(78)
									if land {
										cardW = core.Pct(72)
										cardH = core.Pct(92)
									}
									return core.Style{
										Width:        cardW,
										Height:       cardH,
										MaxWidth:     core.Pt(520),
										MaxHeight:    core.Pt(560),
										Background:   surfaceBg(),
										BorderWidth:  1,
										BorderColor:  borderCol(),
										CornerRadius: 18,
										Padding:      core.All(12),
										Gap:          10,
									}
								},
								Children: []core.Node{
									core.View{
										Style: core.Style{
											Direction:      core.Row,
											JustifyContent: core.JustifySpaceBetween,
											AlignItems:     core.AlignCenter,
											Gap:            8,
										},
										Children: []core.Node{
											core.Text{
												Content:   "Scan Desktop QR Code",
												StyleFunc: func() core.Style { return core.Style{FontSize: 15, FontWeight: core.FontWeightBold, Color: textPrimary()} },
											},
											core.View{
												Style: core.Style{Direction: core.Row, Gap: 6},
												Children: []core.Node{
													ui.Button{
														Text:    "Flip",
														TestID:  "qr-flip-btn",
														Size:    ui.SizeSmall,
														Variant: ui.ButtonSecondary,
														OnPress: func() {
															qrWebRef.Evaluate("window.botcamQRFlip && window.botcamQRFlip()", func(string, error) {})
														},
													},
													ui.Button{
														Text:    "Close",
														TestID:  "qr-close-btn",
														Size:    ui.SizeSmall,
														Variant: ui.ButtonDanger,
														OnPress: func() { closeQRScanner(true) },
													},
												},
											},
										},
									},
									core.View{
										StyleFunc: func() core.Style {
											return core.Style{
												FlexGrow:     1,
												FlexShrink:   core.Shrink(1),
												Width:        core.Pct(100),
												CornerRadius: 12,
												Overflow:     core.Hidden,
												BorderWidth:  1,
												BorderColor:  borderCol(),
												Background:   core.RGB(0x000000),
											}
										},
										Children: []core.Node{
											core.WebView{
												Ref:            qrWebRef,
												TestID:         "qr-scanner-webview",
												Media:          core.WebCamera,
												Muted:          true,
												NoScroll:       true,
												MessageOrigins: []string{"*"},
												Source: core.WebSource{
													HTML:    vision.QRScannerHTML,
													BaseURL: "https://botcam.local/",
												},
												Style: core.Style{
													Width:  core.Pct(100),
													Height: core.Pct(100),
												},
												OnMessage: handleQRWebMessage,
												OnError: func(err error) {
													if err != nil {
														qrScanStatus.Set("Scanner error: " + err.Error())
													}
												},
											},
										},
									},
									core.Text{
										TestID:      "qr-scan-status",
										ContentFunc: qrScanStatus.Get,
										StyleFunc:   func() core.Style { return core.Style{FontSize: 12, Color: core.RGB(0x38BDF8)} },
									},
								},
							},
						},
					}
				},
			},
		},
	}
}

func interfaceToVisionOrient(o core.Orientation, win core.Size) vision.ScreenOrientation {
	switch o {
	case core.OrientationLandscapeLeft:
		return vision.OrientLandscapeLeft
	case core.OrientationPortraitUpsideDown:
		return vision.OrientPortraitUpsideDown
	case core.OrientationLandscapeRight:
		return vision.OrientLandscapeRight
	case core.OrientationPortrait:
		return vision.OrientPortrait
	default:
		if win.Width > win.Height && win.Height > 0 {
			return vision.OrientLandscapeLeft
		}
		return vision.OrientPortrait
	}
}

func parseRotationMode(s string) vision.RotationMode {
	switch s {
	case "0":
		return vision.Rotate0
	case "90":
		return vision.Rotate90
	case "180":
		return vision.Rotate180
	case "270":
		return vision.Rotate270
	default:
		return vision.RotateAuto
	}
}

func formatPermStatus(st core.PermissionStatus) string {
	switch st {
	case core.PermissionGranted:
		return "Granted"
	case core.PermissionLimited:
		return "Limited"
	case core.PermissionNotAsked:
		return "Not Asked"
	case core.PermissionDenied:
		return "Denied"
	case core.PermissionNotGated:
		return "Allowed (Not Gated)"
	case core.PermissionUnavailable:
		return "Unavailable"
	default:
		return "Unknown"
	}
}

func triggerAction(eng *stage.Engine, srv *syncws.Server, cli *syncws.Client, act avatar.ActionName) {
	eng.Avatar.Play(act)
	msg := syncws.Message{Type: "action", Action: act}
	srv.BroadcastAll(msg)
	_ = cli.Send(msg)
}

func sectionTitle(title string, colorFn func() core.Color) core.Node {
	return core.Text{
		Content: title,
		StyleFunc: func() core.Style {
			return core.Style{
				FontSize:   11,
				FontWeight: core.FontWeightBold,
				Color:      colorFn(),
				Margin:     core.Edges{Top: 4},
			}
		},
	}
}

func presetChip(label, val string, current *core.Signal[string], onPress func()) core.Node {
	return core.Dynamic(func(*core.Scope) core.Node {
		v := ui.ButtonSecondary
		if current.Get() == val {
			v = ui.ButtonPrimary
		}
		return ui.Button{
			Text:    label,
			Size:    ui.SizeSmall,
			Variant: v,
			OnPress: onPress,
		}
	})
}

func stateBtn(label string, st avatar.AgentState, current *core.Signal[string], onPress func()) core.Node {
	return presetChip(label, string(st), current, onPress)
}

func actionBtn(label string, onPress func()) core.Node {
	return ui.Button{
		Text:    label,
		Size:    ui.SizeSmall,
		Variant: ui.ButtonOutline,
		OnPress: onPress,
	}
}

func rowSwitch(label string, checked func() bool, onChange func(bool), colorFn func() core.Color) core.Node {
	return core.View{
		Style: core.Style{
			Direction:      core.Row,
			JustifyContent: core.JustifySpaceBetween,
			AlignItems:     core.AlignCenter,
			Gap:            8,
		},
		Children: []core.Node{
			core.Text{
				Content:   label,
				StyleFunc: func() core.Style { return core.Style{FontSize: 13, Color: colorFn()} },
			},
			ui.Switch{
				Checked:  checked,
				OnChange: onChange,
				Label:    label,
				Size:     ui.SizeSmall,
			},
		},
	}
}

func sliderRow(label string, val func() float64, minV, maxV, step float64, onChange func(float64), colorFn func() core.Color) core.Node {
	return core.View{
		Style: core.Style{Gap: 4},
		Children: []core.Node{
			core.View{
				Style: core.Style{Direction: core.Row, JustifyContent: core.JustifySpaceBetween},
				Children: []core.Node{
					core.Text{
						Content:   label,
						StyleFunc: func() core.Style { return core.Style{FontSize: 12, Color: colorFn()} },
					},
					core.Text{
						ContentFunc: func() string { return fmt.Sprintf("%.2f", val()) },
						StyleFunc:   func() core.Style { return core.Style{FontSize: 11, Color: core.RGB(0x94A3B8)} },
					},
				},
			},
			ui.Slider{
				Value:    val,
				OnChange: onChange,
				Min:      minV,
				Max:      maxV,
				Step:     step,
				Label:    label,
			},
		},
	}
}
