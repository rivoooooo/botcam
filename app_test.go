package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"math"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"rsc.io/qr"

	"botcam/internal/avatar"
	"botcam/internal/stage"
	"botcam/internal/syncws"
	"botcam/internal/uiapp"
	"botcam/internal/vision"
)

func TestBotCamRootUI(t *testing.T) {
	app := nsgotest.Start(t, uiapp.Root)
	if !app.Exists("id:avatar-game-canvas") {
		t.Fatal("expected game stage canvas to mount")
	}
	if !app.Exists("id:agent-status-pill") {
		t.Fatal("expected native agent status pill")
	}
	// Quick toggle between 3D Hand Model, Line Debug, and 3D+Lines.
	if !app.Exists("id:quick-hand-mode") {
		t.Fatal("expected quick 3D/Lines mode switcher button in top bar")
	}
	app.Press("id:quick-hand-mode") // 3D -> Lines
	if !app.Exists("text:Lines") {
		t.Fatal("expected quick-hand-mode to switch to Lines")
	}
	app.Press("id:quick-hand-mode") // Lines -> 3D+L
	if !app.Exists("text:3D+L") {
		t.Fatal("expected quick-hand-mode to switch to 3D+L")
	}
	app.Press("id:quick-hand-mode") // 3D+L -> 3D
	if !app.Exists("text:3D") {
		t.Fatal("expected quick-hand-mode to cycle back to 3D")
	}
	// Open native inspector drawer.
	app.Press("id:toggle-drawer")
	if !app.Exists("id:control-drawer") {
		t.Fatal("expected control drawer to open on Menu press")
	}
	// Enter Pure OLED Zen mode and exit cleanly.
	app.Press("id:quick-zen")
	if app.Exists("id:control-drawer") {
		t.Fatal("expected control drawer to hide in Zen mode")
	}
	app.Press("id:exit-zen")
	if !app.Exists("id:agent-status-pill") {
		t.Fatal("expected HUD pill after exiting Zen mode")
	}
}

func TestBuiltinWebAvatarPacks(t *testing.T) {
	for _, id := range []string{avatar.PackWebRin, avatar.PackWebNadeshiko} {
		lp := avatar.BuiltinPack(id)
		if lp == nil || !lp.HasImg {
			t.Fatalf("expected embedded bot-avatar.com pack %q to load cleanly", id)
		}
		if lp.Back.Empty() || lp.Face.Empty() || lp.Eyes.Empty() || lp.Front.Empty() {
			t.Fatalf("pack %q missing one of back/face/eyes/front layers", id)
		}
		if len(lp.Mesh.TriIdx) == 0 {
			t.Fatalf("pack %q has empty skull mesh", id)
		}
		// Render via NSGo canvas and verify hair crown region actually has visible non-black pixels!
		eng := stage.NewEngine()
		eng.Avatar.Pack = lp
		eng.Avatar.SetLookTarget(0.25, -0.1)
		for i := 0; i < 15; i++ {
			eng.Update(16 * time.Millisecond)
		}
		d := core.NewDrawing(nil)
		eng.Draw(d, core.Size{Width: 480, Height: 480}, 1.0)
		img, err := nsgotest.Render(d, core.Size{Width: 480, Height: 480}, 1.0)
		if err != nil {
			t.Fatalf("render %q failed: %v", id, err)
		}
		if outDir := os.Getenv("BOTCAM_DUMP_RENDERS"); outDir != "" {
			if f, err := os.Create(outDir + "/" + id + ".png"); err == nil {
				_ = png.Encode(f, img)
				_ = f.Close()
			}
		}
		// Check top hair/bun region around (x=240, y=130..190) has non-black rendered hair pixels.
		hairPixels := 0
		for y := 115; y < 200; y++ {
			for x := 190; x < 290; x++ {
				c := img.RGBAAt(x, y)
				if int(c.R)+int(c.G)+int(c.B) > 90 {
					hairPixels++
				}
			}
		}
		if hairPixels < 400 {
			t.Fatalf("pack %q appears to be missing hair in upper head region (only %d lit pixels)", id, hairPixels)
		}
	}
}

func TestMobileCameraPermissionAndWebView(t *testing.T) {
	app := nsgotest.Start(t, uiapp.Root, nsgotest.Environment(core.Environment{
		OS:                   core.OSAndroid,
		HasWebView:           true,
		InterfaceOrientation: core.OrientationPortrait,
	}))
	app.Resize(390, 844)
	app.GrantPermission(core.PermissionCamera)
	app.Press("id:quick-cam")
	if !app.Exists("id:camera-webview") {
		t.Fatal("expected native camera WebView to mount after granting camera permission")
	}
	pipPortrait := app.Find("id:native-camera-pip")
	if b := pipPortrait.Bounds(); b.Size.Width >= b.Size.Height {
		t.Fatalf("expected portrait PiP to be taller than wide, got %+v", b.Size)
	}

	// Rotate phone to Landscape Left -> PiP preview should become wider than tall.
	app.SetEnvironment(core.Environment{
		OS:                   core.OSAndroid,
		HasWebView:           true,
		InterfaceOrientation: core.OrientationLandscapeLeft,
	})
	app.Resize(844, 390)
	pipLand := app.Find("id:native-camera-pip")
	if b := pipLand.Bounds(); b.Size.Width <= b.Size.Height {
		t.Fatalf("expected landscape PiP to be wider than tall, got %+v", b.Size)
	}
}

func TestVisionOrientationAdaptation(t *testing.T) {
	// 1. Unrotated landscape sensor frame (160x120) on portrait screen -> auto rotates 270°.
	cfgPort := vision.OrientationConfig{
		Screen:   vision.OrientPortrait,
		ScreenW:  390,
		ScreenH:  844,
		Rotation: vision.RotateAuto,
	}
	if deg := vision.EffectiveRotationDeg(cfgPort, 160, 120); deg != 270 {
		t.Fatalf("expected 270° for landscape frame in portrait screen, got %d°", deg)
	}
	// Auto-rotated portrait stream (120x160) on portrait screen -> 0°.
	if deg := vision.EffectiveRotationDeg(cfgPort, 120, 160); deg != 0 {
		t.Fatalf("expected 0° for already-portrait frame in portrait screen, got %d°", deg)
	}
	// Upside-down portrait (180°) with upright stream -> 180°.
	cfgInv := cfgPort
	cfgInv.Screen = vision.OrientPortraitUpsideDown
	if deg := vision.EffectiveRotationDeg(cfgInv, 120, 160); deg != 180 {
		t.Fatalf("expected 180° for upside-down portrait, got %d°", deg)
	}

	// 2. Verify ProcessRGBOriented aligns a raw frame rotated 90° CW so face coordinates match screen space.
	const w, h = 160, 120
	rgb := make([]byte, w*h*3)
	// Paint skin blob in upper-right quadrant of raw sensor frame (x in [110..145], y in [20..55]).
	for y := 20; y < 55; y++ {
		for x := 110; x < 145; x++ {
			off := (y*w + x) * 3
			rgb[off], rgb[off+1], rgb[off+2] = 228, 176, 148
		}
	}
	proc := vision.NewProcessor()
	obs90 := proc.ProcessRGBOriented(rgb, w, h, time.Now(), "test", vision.OrientationConfig{
		Screen:     vision.OrientLandscapeLeft,
		Rotation:   vision.Rotate90,
		AutoMirror: false,
		MirrorX:    false,
	})
	if !obs90.HasFace || obs90.AppliedRotation != 90 {
		t.Fatalf("expected face detection at 90°, got %+v", obs90)
	}
	// After 90° CW rotation, top-right of raw frame moves to bottom-right (+X, +Y).
	if obs90.FaceX <= 0 || obs90.FaceY <= 0 {
		t.Fatalf("expected 90° rotated blob in (+X, +Y), got (%.2f, %.2f)", obs90.FaceX, obs90.FaceY)
	}

	// 3. Verify TransformObservation rotates hand velocity vectors consistently.
	tr := vision.TransformObservation(vision.Observation{
		HasHand: true, HandX: 0.5, HandY: 0, HandVX: 1.0, HandVY: 0,
	}, 90, false)
	if tr.HandX != 0 || tr.HandY != 0.5 || tr.HandVX != 0 || tr.HandVY != 1.0 {
		t.Fatalf("unexpected 90° velocity transform: %+v", tr)
	}
}

func TestAvatar25DAndMakerPack(t *testing.T) {
	ctrl := avatar.NewController()
	ctrl.SetLookTarget(0.8, -0.5)
	for i := 0; i < 30; i++ {
		ctrl.Update(16 * time.Millisecond)
	}
	p := ctrl.PoseAt(1.0)
	if p.Yaw <= 2.0 || p.GazeX <= 0.3 {
		t.Fatalf("expected avatar to look right, got yaw=%.2f gazeX=%.2f", p.Yaw, p.GazeX)
	}

	// Trigger happy expression & verify bot-avatar bend curve engages.
	ctrl.SetAgentState("claude", avatar.StateSuccess, "tests passed")
	for i := 0; i < 18; i++ {
		ctrl.Update(16 * time.Millisecond)
	}
	p = ctrl.PoseAt(1.0)
	if p.Bend < 0.5 {
		t.Fatalf("expected happy bend arc > 0.5, got %.2f", p.Bend)
	}

	// Verify bot-avatar.com/#/maker .json pack loader.
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	img.Set(8, 8, color.RGBA{255, 220, 200, 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	dataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
	rawPack, _ := json.Marshal(avatar.Pack{
		Format:  "bot-avatar-pack",
		Version: 1,
		Name:    "TestBot",
		Rig:     avatar.DefaultRig(),
		Layers:  map[string]string{"face": dataURL},
	})
	lp, err := avatar.ParsePackJSON(rawPack)
	if err != nil {
		t.Fatalf("ParsePackJSON failed: %v", err)
	}
	if lp.Name != "TestBot" || !lp.HasImg || len(lp.Mesh.TriIdx) == 0 {
		t.Fatalf("invalid parsed pack: %+v", lp)
	}
}

func TestStageBallPhysicsAndAvatarInteraction(t *testing.T) {
	eng := stage.NewEngine()
	// Simulate hand grab -> release throwing a ball straight at the avatar!
	eng.SetVision(stage.VisionInput{
		Active: true, HasFace: true, FaceX: 0.1, FaceY: 0.0,
		HasHand: true, HandX: -0.6, HandY: -0.2, Grab: true,
	})
	for i := 0; i < 4; i++ {
		eng.Update(16 * time.Millisecond)
	}
	// Release hand with velocity aimed at center avatar.
	eng.SetVision(stage.VisionInput{
		Active: true, HasFace: true, FaceX: 0.1, FaceY: 0.0,
		HasHand: true, HandX: -0.4, HandY: -0.2, Grab: false,
		HandVX: 1.8, HandVY: -0.2,
	})
	for i := 0; i < 60; i++ {
		eng.Update(16 * time.Millisecond)
	}
	if eng.TotalHits == 0 {
		t.Fatalf("expected thrown ball to collide with avatar head rigid body")
	}
}

func TestBallPhysicsFallAndGyroGravity(t *testing.T) {
	eng := stage.NewEngine()
	eng.Bounciness = 0.45
	eng.DropBalls(6)
	if eng.BallCount() != 6 {
		t.Fatalf("expected 6 dropped balls, got %d", eng.BallCount())
	}
	// Let balls fall & settle: ZERO balls may stay stuck high in mid-air!
	for i := 0; i < 360; i++ {
		eng.Update(16 * time.Millisecond)
	}
	before := eng.BallPositions()
	for i := 0; i < 30; i++ {
		eng.Update(16 * time.Millisecond)
	}
	after := eng.BallPositions()
	for idx, pos := range after {
		if pos[1] < 340 {
			// Only fail if a ball is actually frozen high in mid-air (not actively mid-bounce off Rin!).
			moved := math.Hypot(float64(pos[0]-before[idx][0]), float64(pos[1]-before[idx][1]))
			if moved < 15 {
				t.Fatalf("ball %d stayed stuck high in mid-air at (%.1f, %.1f) (moved %.1fpx)", idx, pos[0], pos[1], moved)
			}
		}
	}

	// Tilt device right (gyro +X gravity) and verify ALL balls roll to the right half!
	for i := 0; i < 10; i++ {
		eng.SetMotionGravity(1.0, 0.0)
	}
	gx, gy := eng.GravityVector()
	if gx <= 400 {
		t.Fatalf("expected rightward tilted gravity vector, got (%.1f, %.1f)", gx, gy)
	}
	for i := 0; i < 240; i++ {
		eng.Update(16 * time.Millisecond)
	}
	for idx, pos := range eng.BallPositions() {
		if pos[0] < 400 {
			t.Fatalf("ball %d failed to roll right under tilted gravity, stuck at (%.1f, %.1f)", idx, pos[0], pos[1])
		}
	}

	// Verify flat-phone (0, 0) tilt still keeps strong downward screen gravity (no zero-G freeze!).
	engFlat := stage.NewEngine()
	for i := 0; i < 10; i++ {
		engFlat.SetMotionGravity(0.0, 0.0)
	}
	fgx, fgy := engFlat.GravityVector()
	if fgy < 600 || fgx > 50 || fgx < -50 {
		t.Fatalf("expected strong screen-down gravity when device is flat, got (%.1f, %.1f)", fgx, fgy)
	}

	// Verify quick tap never leaves a stuck floating held ball.
	engFlat.PointerDown(160, 180)
	for i := 0; i < 20; i++ {
		engFlat.Update(16 * time.Millisecond)
	}
	if engFlat.BallCount() != 1 {
		t.Fatalf("expected stale pointer-held ball to auto-drop into RigidWorld, got %d balls", engFlat.BallCount())
	}

	d := core.NewDrawing(nil)
	eng.Draw(d, core.Size{Width: 640, Height: 480}, 1.0)
	img, err := nsgotest.Render(d, core.Size{Width: 640, Height: 480}, 1.0)
	if err != nil {
		t.Fatalf("render balls failed: %v", err)
	}
	if outDir := os.Getenv("BOTCAM_DUMP_RENDERS"); outDir != "" {
		if f, err := os.Create(outDir + "/balls_preview.png"); err == nil {
			_ = png.Encode(f, img)
			_ = f.Close()
		}
	}
}

func TestVisionFaceAndHandGrabProcessor(t *testing.T) {
	proc := vision.NewProcessor()
	const w, h = 160, 120
	rgb := make([]byte, w*h*3)
	paintSkin := func(x0, y0, x1, y1 int) {
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				off := (y*w + x) * 3
				// Warm skin tone (Y ~ 185, Cb ~ 105, Cr ~ 148)
				rgb[off] = 228
				rgb[off+1] = 176
				rgb[off+2] = 148
			}
		}
	}
	// Paint face near center and a compact fist/grab hand on the right side.
	paintSkin(64, 24, 96, 60)
	paintSkin(12, 56, 36, 80) // mirrored X -> right side of screen!

	now := time.Now()
	var obs vision.Observation
	for i := 0; i < 3; i++ {
		obs = proc.ProcessRGB(rgb, w, h, now.Add(time.Duration(i)*50*time.Millisecond), "test")
	}
	if !obs.HasFace {
		t.Fatalf("expected face detection, got %+v", obs)
	}
	if !obs.HasHand || !obs.Grab {
		t.Fatalf("expected compact hand GRAB detection, got %+v", obs)
	}
	if len(obs.HandLandmarks) != 21 {
		t.Fatalf("expected 21 hand landmarks from pure-Go processor, got %d", len(obs.HandLandmarks))
	}
}

func TestHandSkeletonGestureRecognitionAndRender(t *testing.T) {
	cases := []struct {
		wantGesture vision.GestureKind
		wantGrab    bool
		minFingers  int
		maxFingers  int
	}{
		{vision.GestureOpen, false, 4, 5},
		{vision.GestureGrab, true, 0, 1},
		{vision.GesturePinch, true, 2, 4},
		{vision.GesturePoint, false, 1, 2},
		{vision.GesturePeace, false, 2, 3},
		{vision.GestureThumbsUp, false, 1, 1},
	}
	for _, tc := range cases {
		pts := vision.SynthesizeHandSkeleton(0.35, 0.15, 0.28, 0.0, vision.CurlsForGesture(tc.wantGesture))
		if len(pts) != 21 {
			t.Fatalf("gesture %s: expected 21 landmarks, got %d", tc.wantGesture, len(pts))
		}
		gotG, gotF, gotGrab := vision.Classify21Landmarks(pts)
		if gotG != tc.wantGesture || gotGrab != tc.wantGrab {
			t.Errorf("gesture %s: Classify21Landmarks got (%s, fingers=%d, grab=%v), want (%s, grab=%v)",
				tc.wantGesture, gotG, gotF, gotGrab, tc.wantGesture, tc.wantGrab)
		}
		if gotF < tc.minFingers || gotF > tc.maxFingers {
			t.Errorf("gesture %s: finger count %d outside [%d, %d]", tc.wantGesture, gotF, tc.minFingers, tc.maxFingers)
		}
	}

	// Verify embedded Polyfork Base Hand GLB loaded all 3,000 rigged triangles.
	if triCnt := stage.Hand3DTriangleCount(); triCnt != 3000 {
		t.Fatalf("expected 3000 triangles from Polyfork base_hand.glb, got %d", triCnt)
	}

	// Verify Stage Engine renders the 3D rigged Polyfork hand cleanly (default HandRender3D)
	// and throws a physics ball on GRAB -> OPEN transition!
	eng := stage.NewEngine()
	eng.ShowHandSkeleton = true
	eng.HandStyle = stage.HandRender3D
	openPts := vision.SynthesizeHandSkeleton(0.42, 0.12, 0.34, -0.08, vision.CurlsForGesture(vision.GestureOpen))
	grabPts := vision.SynthesizeHandSkeleton(0.38, 0.10, 0.34, 0.05, vision.CurlsForGesture(vision.GestureGrab))

	// Render OPEN PALM 3D hand model beside Rin.
	eng.SetVision(stage.VisionInput{
		Active:        true,
		HasFace:       true,
		FaceX:         -0.15,
		FaceY:         -0.10,
		HasHand:       true,
		HandX:         0.42,
		HandY:         0.12,
		Grab:          false,
		Gesture:       vision.GestureOpen,
		FingerCount:   5,
		HandScale:     0.34,
		HandLandmarks: openPts,
		HandEngine:    "mp-gpu",
		Source:        "test",
	})
	eng.Update(16 * time.Millisecond)

	d := core.NewDrawing(nil)
	eng.Draw(d, core.Size{Width: 640, Height: 480}, 1.0)
	img, err := nsgotest.Render(d, core.Size{Width: 640, Height: 480}, 1.0)
	if err != nil {
		t.Fatalf("render 3D hand model failed: %v", err)
	}
	// Verify warm skin-lit 3D hand pixels are rendered on the right side of the OLED stage!
	handPixels := 0
	for y := 80; y < 420; y++ {
		for x := 380; x < 625; x++ {
			c := img.RGBAAt(x, y)
			if c.R > 90 && c.G > 70 {
				handPixels++
			}
		}
	}
	if handPixels < 1500 {
		t.Fatalf("expected rendered 3D hand model pixels on right side of stage, got only %d", handPixels)
	}
	if outDir := os.Getenv("BOTCAM_DUMP_RENDERS"); outDir != "" {
		if f, err := os.Create(outDir + "/hand3d_open_preview.png"); err == nil {
			_ = png.Encode(f, img)
			_ = f.Close()
		}
	}

	// Verify GRAB -> OPEN spawns and throws a physics ball (and dump 3D GRAB preview).
	eng.SetVision(stage.VisionInput{
		Active:        true,
		HasHand:       true,
		HandX:         0.38,
		HandY:         0.10,
		Grab:          true,
		Gesture:       vision.GestureGrab,
		FingerCount:   0,
		HandScale:     0.34,
		HandLandmarks: grabPts,
		HandEngine:    "mp-gpu",
		HandVX:        -0.8,
		HandVY:        -0.5,
	})
	for i := 0; i < 6; i++ {
		eng.Update(16 * time.Millisecond)
	}
	if outDir := os.Getenv("BOTCAM_DUMP_RENDERS"); outDir != "" {
		dg := core.NewDrawing(nil)
		eng.Draw(dg, core.Size{Width: 640, Height: 480}, 1.0)
		if gimg, err := nsgotest.Render(dg, core.Size{Width: 640, Height: 480}, 1.0); err == nil {
			if f, err := os.Create(outDir + "/hand3d_grab_preview.png"); err == nil {
				_ = png.Encode(f, gimg)
				_ = f.Close()
			}
		}
	}
	eng.SetVision(stage.VisionInput{
		Active:        true,
		HasHand:       true,
		HandX:         0.30,
		HandY:         0.06,
		Grab:          false,
		Gesture:       vision.GestureOpen,
		FingerCount:   5,
		HandScale:     0.34,
		HandLandmarks: openPts,
		HandEngine:    "mediapipe",
	})
	eng.Update(16 * time.Millisecond)
	if eng.BallCount() != 1 {
		t.Fatalf("expected GRAB->OPEN hand gesture to throw 1 ball, got %d", eng.BallCount())
	}

	// Verify Fingerpose-style classifier remains accurate under ±35° hand tilt!
	for _, tilt := range []float64{-0.60, 0.60} {
		tiltedOpen := vision.SynthesizeHandSkeleton(0.2, 0.1, 0.30, tilt, vision.CurlsForGesture(vision.GestureOpen))
		if g, _, isGrab := vision.Classify21Landmarks(tiltedOpen); g != vision.GestureOpen || isGrab {
			t.Fatalf("tilted open hand (%.2f rad) misclassified as %s (grab=%v)", tilt, g, isGrab)
		}
		tiltedPeace := vision.SynthesizeHandSkeleton(0.2, 0.1, 0.30, tilt, vision.CurlsForGesture(vision.GesturePeace))
		if g, _, _ := vision.Classify21Landmarks(tiltedPeace); g != vision.GesturePeace {
			t.Fatalf("tilted peace hand (%.2f rad) misclassified as %s", tilt, g)
		}
	}

	// Verify One Euro Filter suppresses static jitter while tracking fast jumps with low lag.
	oef := vision.NewOneEuroFilter(1.6, 0.12, 1.0)
	v := oef.Filter(0.0, 1.0/60.0)
	maxJitter := 0.0
	for i := 0; i < 20; i++ {
		noise := 0.05
		if i%2 == 1 {
			noise = -0.05
		}
		v = oef.Filter(noise, 1.0/60.0)
		if math.Abs(v) > maxJitter {
			maxJitter = math.Abs(v)
		}
	}
	if maxJitter >= 0.025 {
		t.Fatalf("expected OneEuroFilter to dampen ±0.05 jitter below 0.025, got %.4f", maxJitter)
	}
	// Fast throw step to 1.0 should catch up quickly (low lag).
	for i := 0; i < 6; i++ {
		v = oef.Filter(1.0, 1.0/60.0)
	}
	if v < 0.70 {
		t.Fatalf("expected OneEuroFilter fast-move catch-up >= 0.70 within 100ms, got %.3f", v)
	}
}

func TestWebSocketPairingAndAgentHook(t *testing.T) {
	srv := syncws.NewServer(18765)
	if err := srv.Start(); err != nil {
		t.Fatalf("ws server start: %v", err)
	}
	defer srv.Stop()

	gotCh := make(chan syncws.Message, 4)
	cli := syncws.NewClient(func(m syncws.Message) {
		if m.Type == "agent_state" {
			gotCh <- m
		}
	}, nil)
	cli.Connect("127.0.0.1:18765", srv.PairCode(), "TestPhone", "mobile")
	defer cli.Disconnect()

	// Wait briefly for client to pair.
	deadline := time.Now().Add(3 * time.Second)
	for !cli.Connected() && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	if !cli.Connected() {
		t.Fatal("expected websocket client to pair with host")
	}

	// Post a Claude Code PreToolUse hook event to the desktop webhook.
	body := bytes.NewBufferString(`{"agent":"claude","event":"PreToolUse","tool":"edit_file"}`)
	resp, err := http.Post("http://127.0.0.1:18765/api/hook", "application/json", body)
	if err != nil {
		t.Fatalf("hook post failed: %v", err)
	}
	resp.Body.Close()

	select {
	case msg := <-gotCh:
		if msg.Agent != "claude" || msg.State != avatar.StateCoding {
			t.Fatalf("unexpected synced state: %+v", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for paired phone to receive agent_state over WebSocket")
	}
}

func TestQRPairingEncodeDecodeAndUI(t *testing.T) {
	// 1. Parse all supported desktop BotCam QR formats.
	cases := []struct {
		raw      string
		wantHost string
		wantCode string
		wantOK   bool
	}{
		{"http://192.168.1.42:8765/cam?code=654321", "192.168.1.42:8765", "654321", true},
		{"ws://10.0.0.5:8765/ws?code=112233", "10.0.0.5:8765", "112233", true},
		{"botcam://pair?host=192.168.0.9:8765&code=998877", "192.168.0.9:8765", "998877", true},
		{`{"host":"192.168.1.8:8765","code":"445566"}`, "192.168.1.8:8765", "445566", true},
		{"192.168.1.8:8765|778899", "192.168.1.8:8765", "778899", true},
		{"hello world", "", "", false},
	}
	for _, tc := range cases {
		h, c, ok := syncws.ParsePairingQR(tc.raw)
		if ok != tc.wantOK || h != tc.wantHost || c != tc.wantCode {
			t.Errorf("ParsePairingQR(%q) = (%q, %q, %v), want (%q, %q, %v)",
				tc.raw, h, c, ok, tc.wantHost, tc.wantCode, tc.wantOK)
		}
	}

	// 2. Round-trip encode real BotCam QR image -> pure-Go DecodeQRDataURL -> ParsePairingQR!
	payload := "http://192.168.1.42:8765/cam?code=654321"
	code, err := qr.Encode(payload, qr.M)
	if err != nil {
		t.Fatalf("qr.Encode failed: %v", err)
	}
	// Render crisp 240x240 QR image with quiet zone.
	const quiet = 4
	scale := 6
	dim := (code.Size + quiet*2) * scale
	qrImg := image.NewRGBA(image.Rect(0, 0, dim, dim))
	for y := 0; y < dim; y++ {
		for x := 0; x < dim; x++ {
			qrImg.SetRGBA(x, y, color.RGBA{255, 255, 255, 255})
		}
	}
	for my := 0; my < code.Size; my++ {
		for mx := 0; mx < code.Size; mx++ {
			if code.Black(mx, my) {
				for dy := 0; dy < scale; dy++ {
					for dx := 0; dx < scale; dx++ {
						qrImg.SetRGBA((mx+quiet)*scale+dx, (my+quiet)*scale+dy, color.RGBA{0, 0, 0, 255})
					}
				}
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, qrImg); err != nil {
		t.Fatalf("png.Encode qr failed: %v", err)
	}
	dataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
	decoded, err := syncws.DecodeQRDataURL(dataURL)
	if err != nil {
		t.Fatalf("DecodeQRDataURL failed: %v", err)
	}
	if decoded != payload {
		t.Fatalf("DecodeQRDataURL got %q, want %q", decoded, payload)
	}

	// 3. Verify Scan Desktop QR button opens QR Scanner WebView modal cleanly in UI!
	app := nsgotest.Start(t, uiapp.Root, nsgotest.Environment(core.Environment{
		OS:                   core.OSAndroid,
		HasWebView:           true,
		InterfaceOrientation: core.OrientationPortrait,
	}))
	app.Resize(390, 844)
	app.GrantPermission(core.PermissionCamera)
	app.Press("id:toggle-drawer")
	app.Press("text:Pair")
	if !app.Exists("id:scan-qr-btn") {
		t.Fatal("expected Scan Desktop QR button in Pair tab")
	}
	app.Press("id:scan-qr-btn")
	if !app.Exists("id:qr-scanner-modal") || !app.Exists("id:qr-scanner-webview") {
		t.Fatal("expected QR scanner modal and WebView to open on Scan Desktop QR press")
	}
	app.Press("id:qr-close-btn")
	if app.Exists("id:qr-scanner-modal") {
		t.Fatal("expected QR scanner modal to close on Close press")
	}
}
