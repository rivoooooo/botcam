package stage

import (
	"math"
	"math/rand"
	"time"

	"github.com/nsgo-dev/game/pkg/physics"
	"github.com/nsgo-dev/nsgo/core"

	"botcam/internal/avatar"
	"botcam/internal/vision"
)

// VisionInput carries normalized camera tracking telemetry into the game engine.
// FaceX/FaceY and HandX/HandY are in [-1, +1] (+X right, +Y down).
type VisionInput struct {
	Active        bool
	HasFace       bool
	FaceX         float64
	FaceY         float64
	HasHand       bool
	HandX         float64
	HandY         float64
	Grab          bool
	Gesture       vision.GestureKind
	FingerCount   int
	HandScale     float64
	HandLandmarks []vision.HandLandmark
	HandEngine    string
	HandVX        float64 // normalized units/sec
	HandVY        float64 // normalized units/sec
	Source        string
}

type trailPoint struct {
	x, y float32
}

type ballPalette struct {
	core      core.Color
	glow      core.Color
	deep      core.Color
	rim       core.Color
	styleKind uint8 // 0=plasma ring, 1=star core, 2=dual meridian
}

type ballEntity struct {
	body      *physics.RigidBody
	prevX     float32
	prevY     float32
	prevAng   float32
	radius    float32
	pal       ballPalette
	trail     []trailPoint
	hits      int
	squash    float32 // 0..0.38 transient compression on impact
	squashAng float32 // impact normal angle in radians
	flash     float32 // 0..1 impact glow boost
}

type fxParticle struct {
	x, y   float32
	vx, vy float32
	size   float32
	life   float32
	maxL   float32
	color  core.Color
	kind   uint8 // 0=dot, 1=star/spark, 2=ring, 3=zzz
}

type heldBall struct {
	active     bool
	x, y       float32
	startX     float32
	startY     float32
	vx, vy     float32
	radius     float32
	pal        ballPalette
	source     string // "pointer" or "hand"
	dragged    bool
	age        float64
	idleTime   float64
}

// Engine is the pure-Go NSGo Game simulation backing the interactive Avatar stage.
// It uses nsgo-game's RigidWorld for full-screen ball physics, gyroscope gravity,
// ball-to-ball/wall/avatar collisions, and drives avatar.Controller.
type Engine struct {
	Avatar *avatar.Controller
	BgMode avatar.BackgroundMode

	world      *physics.RigidWorld
	avatarBody *physics.RigidBody
	walls      []*physics.RigidBody
	balls      []*ballEntity
	held       heldBall
	particles  []fxParticle

	// Virtual stage dimensions (updated dynamically from screen.Viewport ModeExpand).
	stageW, stageH float32
	avatarX        float32
	avatarY        float32
	avatarSize     float32

	// Gyroscope / accelerometer gravity vector (in g units, screen-aligned: +X right, +Y down).
	GyroEnabled bool
	gyroGX      float32
	gyroGY      float32
	gyroActive  bool
	lastWakeGX  float32
	lastWakeGY  float32

	// Tracking & stats.
	ShowHandSkeleton bool
	HandStyle        HandRenderMode
	hand3D           *hand3DRenderer
	vision           VisionInput
	hasSmoothHand    bool
	prevHandLM       [21]vision.HandLandmark
	currHandLM       [21]vision.HandLandmark
	interpHandLM     [21]vision.HandLandmark
	prevHandGrb      bool
	prevGesture      vision.GestureKind
	gestureCooldown  float64
	JuggleCombo      int
	TotalHits   int
	Gravity     float32
	Bounciness  float32
	clock       float64
	ambientAcc  float64
	rng         *rand.Rand

	// Callbacks for external sync (e.g. WebSocket broadcast).
	OnBallThrow func(normX, normY, normVX, normVY float64)
	OnStats     func(juggles, totalHits, activeBalls int)
}

var ballPalettes = []ballPalette{
	{core: core.RGB(0x0EA5E9), glow: core.RGB(0x7DD3FC), deep: core.RGB(0x0C4A6E), rim: core.RGB(0xBAE6FD), styleKind: 0}, // cyan plasma
	{core: core.RGB(0xEC4899), glow: core.RGB(0xF9A8D4), deep: core.RGB(0x831843), rim: core.RGB(0xFCE7F3), styleKind: 1}, // sakura neon
	{core: core.RGB(0x10B981), glow: core.RGB(0x6EE7B7), deep: core.RGB(0x064E3B), rim: core.RGB(0xD1FAE5), styleKind: 2}, // emerald orb
	{core: core.RGB(0xF59E0B), glow: core.RGB(0xFDE68A), deep: core.RGB(0x78350F), rim: core.RGB(0xFEF3C7), styleKind: 1}, // solar amber
	{core: core.RGB(0x8B5CF6), glow: core.RGB(0xC4B5FD), deep: core.RGB(0x4C1D95), rim: core.RGB(0xEDE9FE), styleKind: 0}, // amethyst
	{core: core.RGB(0xFB7185), glow: core.RGB(0xFECDD3), deep: core.RGB(0x881337), rim: core.RGB(0xFFE4E6), styleKind: 2}, // coral sunset
}

const maxActiveBalls = 16

// NewEngine builds an interactive Avatar Game Engine with OLED pure-black default.
func NewEngine() *Engine {
	e := &Engine{
		Avatar:           avatar.NewController(),
		BgMode:           avatar.BgOLED,
		Gravity:          860,
		Bounciness:       0.84,
		GyroEnabled:      true,
		ShowHandSkeleton: true,
		HandStyle:        HandRender3D,
		hand3D:           newHand3DRenderer(),
		gyroGY:           1.0,
		stageW:           640,
		stageH:           480,
		rng:              rand.New(rand.NewSource(time.Now().UnixNano())),
	}
	e.world = &physics.RigidWorld{
		GravityX:     0,
		GravityY:     e.Gravity,
		Substeps:     4,
		DisableSleep: true,
	}
	e.rebuildBounds(640, 480)
	return e
}

func (e *Engine) rebuildBounds(w, h float32) {
	if w < 120 || h < 120 {
		return
	}
	if math.Abs(float64(w-e.stageW)) < 1 && math.Abs(float64(h-e.stageH)) < 1 && e.avatarBody != nil {
		return
	}
	e.stageW, e.stageH = w, h
	e.avatarX = w * 0.5
	e.avatarY = h * 0.50
	minDim := w
	if h < minDim {
		minDim = h
	}
	e.avatarSize = minDim * 0.72
	if e.avatarSize > 380 {
		e.avatarSize = 380
	}
	if e.avatarSize < 180 {
		e.avatarSize = 180
	}

	// Remove old walls & avatar body.
	for _, wb := range e.walls {
		e.world.RemoveBody(wb)
	}
	e.walls = nil
	if e.avatarBody != nil {
		e.world.RemoveBody(e.avatarBody)
	}

	// Thick solid arena walls outside the 4 screen edges (zero tunneling at any speed).
	const thick = float32(60)
	wallDefs := [4][4]float32{
		{w * 0.5, h + thick*0.5 - 4, w + thick*2, thick}, // floor
		{w * 0.5, -thick*0.5 + 4, w + thick*2, thick},    // ceiling
		{-thick*0.5 + 4, h * 0.5, thick, h + thick*2},    // left
		{w + thick*0.5 - 4, h * 0.5, thick, h + thick*2}, // right
	}
	for _, wd := range wallDefs {
		wb := physics.NewStaticRigidBox(wd[0], wd[1], wd[2], wd[3])
		wb.Restitution = 0.78
		wb.Friction = 0.14
		wb.Tag = "wall"
		e.world.AddBody(wb)
		e.walls = append(e.walls, wb)
	}

	// Avatar head physics collider (centered on the 2.5D head ellipsoid).
	headR := e.avatarSize * 0.30
	ab := physics.NewStaticRigidCircle(e.avatarX, e.avatarY-e.avatarSize*0.02, headR)
	ab.Restitution = 0.92
	ab.Friction = 0.08
	ab.Tag = "avatar"
	ab.UserData = "avatar"
	e.world.AddBody(ab)
	e.avatarBody = ab

	// Keep any flying balls safely inside the new rotated arena bounds.
	for _, b := range e.balls {
		b.body.X = clampF32(b.body.X, b.radius+12, w-b.radius-12)
		b.body.Y = clampF32(b.body.Y, b.radius+12, h-b.radius-12)
		b.prevX = b.body.X
		b.prevY = b.body.Y
		b.body.Wake()
	}
}

// SetMotionGravity updates the live screen-space gravity vector (in g units,
// +X right, +Y down) from the device's accelerometer/device-motion sensor.
// When the device is nearly flat (low X/Y tilt), gravity smoothly blends toward
// current screen-down (0, +1g) so balls never freeze or float weightlessly.
func (e *Engine) SetMotionGravity(gx, gy float64) {
	rx := float64(clampF32(float32(gx), -1.6, 1.6))
	ry := float64(clampF32(float32(gy), -1.6, 1.6))

	mag := math.Hypot(rx, ry)
	if mag < 0.30 {
		// Smoothly blend toward screen-down (0, +1.0g) when phone lies nearly flat.
		t := mag / 0.30 // 0 when flat -> 1 at 0.30g tilt
		rx = rx * t
		ry = (1.0-t)*1.0 + ry*t
		mag = math.Hypot(rx, ry)
	}
	if mag > 0.01 && mag < 0.90 {
		// Boost gentle tilts to at least 0.90g so balls always fall and roll briskly!
		scale := 0.90 / mag
		rx *= scale
		ry *= scale
	}

	fx := float32(rx)
	fy := float32(ry)
	if !e.gyroActive {
		e.gyroGX = fx
		e.gyroGY = fy
		e.gyroActive = true
	} else {
		e.gyroGX = e.gyroGX*0.60 + fx*0.40
		e.gyroGY = e.gyroGY*0.60 + fy*0.40
	}
	// Wake sleeping balls on even subtle tilt changes so they never stay fixed!
	if math.Hypot(float64(e.gyroGX-e.lastWakeGX), float64(e.gyroGY-e.lastWakeGY)) > 0.018 {
		e.lastWakeGX = e.gyroGX
		e.lastWakeGY = e.gyroGY
		for _, b := range e.balls {
			b.body.Wake()
		}
	}
}

// ApplyMotionImpulse injects a screen-space velocity impulse into all active balls
// (e.g., from a phone shake or sharp gyroscope wrist flick).
func (e *Engine) ApplyMotionImpulse(ix, iy float64) {
	if !e.GyroEnabled || len(e.balls) == 0 {
		return
	}
	fx := clampF32(float32(ix), -520, 520)
	fy := clampF32(float32(iy), -520, 520)
	if math.Hypot(float64(fx), float64(fy)) < 25 {
		return
	}
	for _, b := range e.balls {
		b.body.Wake()
		b.body.ApplyImpulse(fx*b.body.Mass, fy*b.body.Mass)
		b.body.AngularVel += fx * 0.012
	}
}

// GravityVector returns the active world gravity (gx, gy) in virtual px/s².
func (e *Engine) GravityVector() (float32, float32) {
	if e.GyroEnabled && e.gyroActive {
		return e.gyroGX * e.Gravity, e.gyroGY * e.Gravity
	}
	return 0, e.Gravity
}

// SetVision updates the latest camera face/hand observation.
func (e *Engine) SetVision(v VisionInput) {
	e.vision = v
}

// PointerMove updates gaze (when no ball is flying) and moves a pointer-grabbed ball.
func (e *Engine) PointerMove(gx, gy float32) {
	if e.held.active && e.held.source == "pointer" {
		dx := gx - e.held.x
		dy := gy - e.held.y
		e.held.vx = e.held.vx*0.55 + (dx*38)*0.45
		e.held.vy = e.held.vy*0.55 + (dy*38)*0.45
		e.held.x = gx
		e.held.y = gy
		e.held.idleTime = 0
		if math.Hypot(float64(gx-e.held.startX), float64(gy-e.held.startY)) > 10 {
			e.held.dragged = true
		}
		e.lookAtPoint(gx, gy)
		return
	}
	if len(e.balls) == 0 && (!e.vision.Active || !e.vision.HasFace) {
		e.lookAtPoint(gx, gy)
	}
}

// PointerDown spawns & grabs a ball directly on the stage, or pokes the avatar if tapping its face.
func (e *Engine) PointerDown(gx, gy float32) {
	// Ignore taps in the top HUD bar strip so button taps never spawn a floating ball underneath.
	if gy < 62 {
		return
	}
	dx := gx - e.avatarX
	dy := gy - (e.avatarY - e.avatarSize*0.02)
	if dx*dx+dy*dy < (e.avatarSize*0.26)*(e.avatarSize*0.26) {
		e.Avatar.Play(avatar.ActionHappy)
		e.emitBurst(gx, gy, 14, core.RGB(0xFBBF24), 1)
		return
	}
	e.beginGrab(gx, gy, "pointer")
}

// PointerUp releases a pointer-grabbed ball with throw momentum (or drops it under gravity on a quick tap).
func (e *Engine) PointerUp(gx, gy float32) {
	if !e.held.active || e.held.source != "pointer" {
		return
	}
	vx, vy := e.held.vx, e.held.vy
	if !e.held.dragged || math.Hypot(float64(vx), float64(vy)) < 75 {
		// Quick tap -> drop naturally under live gravity with slight horizontal drift!
		vx = (e.rng.Float32() - 0.5) * 90
		vy = 15
	}
	e.releaseGrab(vx, vy, true)
}

// SpawnQuickBall drops a glossy physics ball from the upper arena with gentle
// horizontal drift so it falls, bounces off Rin, and collides across the screen.
func (e *Engine) SpawnQuickBall() {
	margin := float32(46)
	span := e.stageW - margin*2
	if span < 80 {
		span = 80
	}
	x := margin + e.rng.Float32()*span
	y := float32(34 + e.rng.Float32()*28)
	// Slight horizontal drift toward center so falling balls love bouncing off Rin!
	vx := (e.avatarX-x)*0.45 + (e.rng.Float32()-0.5)*150
	vy := float32(30 + e.rng.Float32()*70)
	e.spawnBall(x, y, vx, vy, true)
}

// DropBalls spawns a cascade of n colorful physics balls across the top of the screen.
func (e *Engine) DropBalls(n int) {
	if n < 1 {
		n = 1
	}
	if n > 8 {
		n = 8
	}
	margin := float32(48)
	span := e.stageW - margin*2
	if span < 80 {
		span = 80
	}
	for i := 0; i < n; i++ {
		frac := (float32(i) + 0.5) / float32(n)
		x := margin + frac*span + (e.rng.Float32()-0.5)*24
		y := float32(28 + float32(i%3)*26)
		vx := (e.rng.Float32() - 0.5) * 180
		vy := float32(20 + e.rng.Float32()*90)
		e.spawnBall(x, y, vx, vy, i == 0)
	}
}

// SpawnRemoteBall spawns a ball synced from a paired device over WebSocket.
func (e *Engine) SpawnRemoteBall(normX, normY, normVX, normVY float64) {
	x := float32((normX*0.5 + 0.5)) * e.stageW
	y := float32((normY*0.5 + 0.5)) * e.stageH
	vx := float32(normVX) * e.stageW * 0.5
	vy := float32(normVY) * e.stageH * 0.5
	e.spawnBall(x, y, vx, vy, false)
}

// ClearBalls removes all active balls and resets combo.
func (e *Engine) ClearBalls() {
	for _, b := range e.balls {
		e.world.RemoveBody(b.body)
	}
	e.balls = nil
	e.held.active = false
	e.JuggleCombo = 0
	e.notifyStats()
}

// BallCount returns the number of currently active physics balls.
func (e *Engine) BallCount() int {
	return len(e.balls)
}

// BallPositions returns current (x, y) coordinates of all active balls (for testing/telemetry).
func (e *Engine) BallPositions() [][2]float32 {
	out := make([][2]float32, len(e.balls))
	for i, b := range e.balls {
		out[i] = [2]float32{b.body.X, b.body.Y}
	}
	return out
}

func (e *Engine) beginGrab(x, y float32, source string) {
	pal := ballPalettes[e.rng.Intn(len(ballPalettes))]
	e.held = heldBall{
		active: true,
		x:      x,
		y:      y,
		startX: x,
		startY: y,
		radius: float32(19 + e.rng.Intn(7)),
		pal:    pal,
		source: source,
	}
	e.emitBurst(x, y, 10, pal.glow, 0)
	e.lookAtPoint(x, y)
}

func (e *Engine) releaseGrab(vx, vy float32, broadcast bool) {
	if !e.held.active {
		return
	}
	maxV := float32(1200)
	sp := float32(math.Hypot(float64(vx), float64(vy)))
	if sp > maxV {
		vx = vx / sp * maxV
		vy = vy / sp * maxV
	}
	e.spawnBallWithPalette(e.held.x, e.held.y, vx, vy, e.held.radius, e.held.pal, broadcast)
	e.held.active = false
}

func (e *Engine) spawnBall(x, y, vx, vy float32, broadcast bool) {
	pal := ballPalettes[e.rng.Intn(len(ballPalettes))]
	r := float32(17 + e.rng.Intn(10)) // varied 17..26pt orbs with proportional mass!
	e.spawnBallWithPalette(x, y, vx, vy, r, pal, broadcast)
}

func (e *Engine) spawnBallWithPalette(x, y, vx, vy, radius float32, pal ballPalette, broadcast bool) {
	if len(e.balls) >= maxActiveBalls {
		oldest := e.balls[0]
		e.world.RemoveBody(oldest.body)
		e.emitBurst(oldest.body.X, oldest.body.Y, 8, oldest.pal.glow, 0)
		e.balls = e.balls[1:]
	}
	x = clampF32(x, radius+10, e.stageW-radius-10)
	y = clampF32(y, radius+10, e.stageH-radius-10)
	mass := (radius / 20.0) * (radius / 20.0)
	rb := physics.NewRigidCircle(x, y, radius, mass)
	rb.VX = vx
	rb.VY = vy
	rb.AngularVel = vx*0.018 + (e.rng.Float32()-0.5)*3.0
	rb.Restitution = e.Bounciness
	rb.Friction = 0.14
	rb.LinearDamping = 0.03
	rb.AngularDamping = 0.06
	// Keep Bullet=false: RigidWorld still sweeps fast bodies against static walls,
	// while avoiding dynamic-vs-dynamic Bullet CCD deadlocks when balls cluster!
	rb.Bullet = false
	rb.Tag = "ball"
	e.world.AddBody(rb)

	be := &ballEntity{
		body:    rb,
		prevX:   x,
		prevY:   y,
		prevAng: 0,
		radius:  radius,
		pal:     pal,
		trail:   make([]trailPoint, 0, 14),
		flash:   0.6,
	}
	rb.UserData = be
	e.balls = append(e.balls, be)
	e.emitBurst(x, y, 8, pal.glow, 0)
	e.notifyStats()

	if broadcast && e.OnBallThrow != nil && e.stageW > 0 && e.stageH > 0 {
		nx := (float64(x)/float64(e.stageW) - 0.5) * 2.0
		ny := (float64(y)/float64(e.stageH) - 0.5) * 2.0
		nvx := float64(vx) / (float64(e.stageW) * 0.5)
		nvy := float64(vy) / (float64(e.stageH) * 0.5)
		e.OnBallThrow(nx, ny, nvx, nvy)
	}
}

func (e *Engine) lookAtPoint(gx, gy float32) {
	if e.stageW <= 0 || e.stageH <= 0 {
		return
	}
	nx := float64(gx-e.avatarX) / (float64(e.stageW) * 0.42)
	ny := float64(gy-e.avatarY) / (float64(e.stageH) * 0.42)
	e.Avatar.SetLookTarget(nx, ny)
}

// Update advances the NSGo Game physics world (including gyroscope gravity),
// camera hand-grab logic, avatar controller, and particles at a fixed 60 Hz step.
func (e *Engine) Update(dt time.Duration) {
	s := dt.Seconds()
	if s <= 0 || s > 0.1 {
		s = 1.0 / 60.0
	}
	e.clock += s
	e.world.GravityX, e.world.GravityY = e.GravityVector()

	// 1. Handle Camera Hand-Gesture Grab, Throw & Expressive Gestures!
	if e.gestureCooldown > 0 {
		e.gestureCooldown -= s
	}
	if e.vision.Active && e.vision.HasHand {
		// Smoothly chase 21 hand landmarks at 60Hz so Draw() interpolates silkily at 120Hz!
		targetPts := e.vision.HandLandmarks
		if len(targetPts) < 21 {
			g := e.vision.Gesture
			if g == "" || g == vision.GestureNone {
				if e.vision.Grab {
					g = vision.GestureGrab
				} else {
					g = vision.GestureOpen
				}
			}
			sc := e.vision.HandScale
			if sc <= 0 {
				sc = 0.24
			}
			targetPts = vision.SynthesizeHandSkeleton(e.vision.HandX, e.vision.HandY, sc, 0, vision.CurlsForGesture(g))
		}
		if !e.hasSmoothHand {
			for i := 0; i < 21; i++ {
				e.prevHandLM[i] = targetPts[i]
				e.currHandLM[i] = targetPts[i]
			}
			e.hasSmoothHand = true
		} else {
			blend := 1.0 - math.Exp(-30.0*s)
			for i := 0; i < 21; i++ {
				e.prevHandLM[i] = e.currHandLM[i]
				e.currHandLM[i].X += (targetPts[i].X - e.currHandLM[i].X) * blend
				e.currHandLM[i].Y += (targetPts[i].Y - e.currHandLM[i].Y) * blend
				e.currHandLM[i].Z += (targetPts[i].Z - e.currHandLM[i].Z) * blend
			}
		}

		hx := float32((e.vision.HandX*0.5 + 0.5)) * e.stageW
		hy := float32((e.vision.HandY*0.5 + 0.5)) * e.stageH
		// Anchor held ball directly to smoothed pinch midpoint or palm core!
		px, py := projectHandLandmarks(e.currHandLM[:], e.stageW, e.stageH)
		if e.vision.Gesture == vision.GesturePinch {
			hx = (px[4] + px[8]) * 0.5
			hy = (py[4] + py[8]) * 0.5
		} else {
			hx = (px[0] + px[9]) * 0.5
			hy = (py[0] + py[9]) * 0.5
		}

		// Expressive non-grab gesture triggers on transition (Peace -> Happy, ThumbsUp -> Nod).
		if e.vision.Gesture != e.prevGesture && e.gestureCooldown <= 0 {
			switch e.vision.Gesture {
			case vision.GesturePeace:
				e.Avatar.Play(avatar.ActionHappy)
				e.emitBurst(hx, hy, 12, core.RGB(0xF472B6), 1)
				e.gestureCooldown = 1.6
			case vision.GestureThumbsUp:
				e.Avatar.Play(avatar.ActionNod)
				e.emitBurst(hx, hy, 10, core.RGB(0x60A5FA), 1)
				e.gestureCooldown = 1.6
			}
		}
		e.prevGesture = e.vision.Gesture

		if e.vision.Grab {
			if !e.prevHandGrb && (!e.held.active || e.held.source == "hand") {
				e.beginGrab(hx, hy, "hand")
			} else if e.held.active && e.held.source == "hand" {
				nx := e.held.x + (hx-e.held.x)*0.45
				ny := e.held.y + (hy-e.held.y)*0.45
				e.held.vx = float32(e.vision.HandVX) * e.stageW * 0.65
				e.held.vy = float32(e.vision.HandVY) * e.stageH * 0.65
				e.held.x = nx
				e.held.y = ny
			}
		} else if e.prevHandGrb && e.held.active && e.held.source == "hand" {
			vx := e.held.vx
			vy := e.held.vy
			if math.Hypot(float64(vx), float64(vy)) < 140 {
				vx = (e.avatarX - e.held.x) * 2.2
				vy = (e.avatarY - e.held.y)*2.2 - 260
			}
			e.releaseGrab(vx, vy, true)
		}
		e.prevHandGrb = e.vision.Grab
	} else {
		if e.held.active && e.held.source == "hand" {
			e.releaseGrab(e.held.vx, e.held.vy, true)
		}
		e.prevHandGrb = false
		e.prevGesture = vision.GestureNone
		e.hasSmoothHand = false
	}

	// Auto-release stale pointer-held balls (e.g. if touch lifted outside view) so no ball ever stays fixed in mid-air!
	if e.held.active && e.held.source == "pointer" {
		e.held.age += s
		e.held.idleTime += s
		if (!e.held.dragged && e.held.age > 0.22) || e.held.idleTime > 0.65 {
			e.releaseGrab(e.held.vx, e.held.vy+20, true)
		}
	}

	// 2. Save previous ball poses, decay squash/flash, and prevent balls from balancing stuck on Rin's head.
	fs := float32(s)
	headY := e.avatarY - e.avatarSize*0.02
	headR := e.avatarSize * 0.30
	for _, b := range e.balls {
		b.prevX = b.body.X
		b.prevY = b.body.Y
		b.prevAng = b.body.Angle
		b.body.Restitution = e.Bounciness
		if b.squash > 0 {
			b.squash -= fs * 2.6
			if b.squash < 0 {
				b.squash = 0
			}
		}
		if b.flash > 0 {
			b.flash -= fs * 3.2
			if b.flash < 0 {
				b.flash = 0
			}
		}
		// Never let a ball stay perched/balanced on the avatar's head: nudge it off smoothly!
		dx := b.body.X - e.avatarX
		dy := b.body.Y - headY
		dist := float32(math.Hypot(float64(dx), float64(dy)))
		if dist < headR+b.radius+5 && math.Hypot(float64(b.body.VX), float64(b.body.VY)) < 40 {
			b.body.Wake()
			pushDir := float32(1)
			if dx < 0 {
				pushDir = -1
			}
			b.body.ApplyImpulse(pushDir*65*b.body.Mass, -45*b.body.Mass)
		}
	}

	// 3. Step NSGo Game RigidWorld!
	e.world.Step(dt)

	// 4. Process ALL collisions: Avatar <-> Ball, Ball <-> Ball, Ball <-> Wall!
	for _, ev := range e.world.ContactEvents() {
		if ev.Kind != physics.ContactBegin || ev.BodyA == nil || ev.BodyB == nil {
			continue
		}
		tagA, tagB := ev.BodyA.Tag, ev.BodyB.Tag
		ptX, ptY := float32(ev.Point.X), float32(ev.Point.Y)
		impactAng := float32(math.Atan2(float64(ev.NormalY), float64(ev.NormalX)))

		// Case A: Avatar <-> Ball
		if (tagA == "avatar" && tagB == "ball") || (tagB == "avatar" && tagA == "ball") {
			var ball *ballEntity
			nx, ny := ev.NormalX, ev.NormalY
			if tagA == "avatar" {
				ball, _ = ev.BodyB.UserData.(*ballEntity)
			} else {
				ball, _ = ev.BodyA.UserData.(*ballEntity)
				nx, ny = -nx, -ny
			}
			if ball == nil {
				continue
			}
			ball.hits++
			e.TotalHits++
			ball.squash = clampF32(ev.ApproachSpeed/1350.0, 0.14, 0.36)
			ball.squashAng = impactAng
			ball.flash = 1.0

			gentle := ev.ApproachSpeed < 420 || ny < -0.35
			if gentle && ev.ApproachSpeed > 95 {
				e.JuggleCombo++
				// Boop playfully along surface normal & slightly opposite active gravity!
				gx, gy := e.GravityVector()
				gMag := float32(math.Hypot(float64(gx), float64(gy)))
				upX, upY := float32(0), float32(-1)
				if gMag > 10 {
					upX, upY = -gx/gMag, -gy/gMag
				}
				boost := clampF32(ev.ApproachSpeed*0.45, 110, 260)
				ball.body.VX += nx*boost*0.75 + upX*boost*0.55
				ball.body.VY += ny*boost*0.75 + upY*boost*0.55
				ball.body.AngularVel += (e.rng.Float32() - 0.5) * 10
				e.Avatar.ApplyBallImpact(float64(nx), float64(ny), float64(ev.ApproachSpeed), true)
				e.emitBurst(ptX, ptY, 14, core.RGB(0xFBBF24), 1)
				e.emitRing(ptX, ptY, ball.pal.glow)
			} else if ev.ApproachSpeed >= 420 {
				e.JuggleCombo = 0
				e.Avatar.ApplyBallImpact(float64(nx), float64(ny), float64(ev.ApproachSpeed), false)
				e.emitBurst(ptX, ptY, 20, core.RGB(0xF87171), 1)
				e.emitRing(ptX, ptY, core.RGB(0xFB7185))
			}
			e.notifyStats()
			continue
		}

		// Case B: Ball <-> Ball elastic clack & sparks!
		if tagA == "ball" && tagB == "ball" {
			bA, _ := ev.BodyA.UserData.(*ballEntity)
			bB, _ := ev.BodyB.UserData.(*ballEntity)
			if ev.ApproachSpeed > 65 {
				sq := clampF32(ev.ApproachSpeed/1500.0, 0.08, 0.30)
				if bA != nil {
					bA.squash = maxF32(bA.squash, sq)
					bA.squashAng = impactAng
					bA.flash = maxF32(bA.flash, clampF32(ev.ApproachSpeed/450.0, 0.3, 1.0))
				}
				if bB != nil {
					bB.squash = maxF32(bB.squash, sq)
					bB.squashAng = impactAng
					bB.flash = maxF32(bB.flash, clampF32(ev.ApproachSpeed/450.0, 0.3, 1.0))
				}
				if ev.ApproachSpeed > 110 {
					col := core.RGB(0xFFFFFF)
					if bA != nil {
						col = bA.pal.glow
					}
					e.emitBurst(ptX, ptY, 8, col, 1)
					e.emitRing(ptX, ptY, col)
				}
			}
			continue
		}

		// Case C: Ball <-> Wall bounce squash & sparkle!
		if (tagA == "ball" && tagB == "wall") || (tagB == "ball" && tagA == "wall") {
			var b *ballEntity
			if tagA == "ball" {
				b, _ = ev.BodyA.UserData.(*ballEntity)
			} else {
				b, _ = ev.BodyB.UserData.(*ballEntity)
			}
			if b != nil && ev.ApproachSpeed > 95 {
				b.squash = maxF32(b.squash, clampF32(ev.ApproachSpeed/1600.0, 0.08, 0.28))
				b.squashAng = impactAng
				b.flash = maxF32(b.flash, clampF32(ev.ApproachSpeed/600.0, 0.2, 0.85))
				if ev.ApproachSpeed > 180 {
					e.emitBurst(ptX, ptY, 6, b.pal.glow, 0)
				}
			}
		}
	}

	// 5. Update ball motion trails (only grow trail while moving fast).
	for _, b := range e.balls {
		spd := math.Hypot(float64(b.body.VX), float64(b.body.VY))
		if spd > 45 {
			b.trail = append(b.trail, trailPoint{b.body.X, b.body.Y})
			if len(b.trail) > 12 {
				b.trail = b.trail[1:]
			}
		} else if len(b.trail) > 0 {
			b.trail = b.trail[1:]
		}
	}

	// 6. Avatar gaze priority:
	//    (1) Held ball -> (2) Fastest moving ball -> (3) Camera person face!
	if e.held.active {
		e.lookAtPoint(e.held.x, e.held.y)
	} else if fast := e.fastestBall(); fast != nil {
		e.lookAtPoint(fast.body.X, fast.body.Y)
	} else if e.vision.Active && e.vision.HasFace {
		e.Avatar.SetLookTarget(e.vision.FaceX, e.vision.FaceY)
	}

	// 7. Advance 2.5D avatar spring physics & animations.
	e.Avatar.Update(dt)

	// 8. Emit agent-state ambient particles & advance all FX particles.
	e.stepParticles(s)
}

func (e *Engine) fastestBall() *ballEntity {
	var best *ballEntity
	bestSpd := 70.0 // only lock eyes onto balls that are actually moving!
	for _, b := range e.balls {
		spd := math.Hypot(float64(b.body.VX), float64(b.body.VY))
		if spd > bestSpd {
			bestSpd = spd
			best = b
		}
	}
	return best
}

func (e *Engine) notifyStats() {
	if e.OnStats != nil {
		e.OnStats(e.JuggleCombo, e.TotalHits, len(e.balls))
	}
}

func (e *Engine) emitBurst(x, y float32, n int, col core.Color, kind uint8) {
	for i := 0; i < n && len(e.particles) < 260; i++ {
		ang := e.rng.Float64() * math.Pi * 2
		spd := 65 + e.rng.Float64()*210
		life := float32(0.32 + e.rng.Float64()*0.42)
		e.particles = append(e.particles, fxParticle{
			x:     x,
			y:     y,
			vx:    float32(math.Cos(ang) * spd),
			vy:    float32(math.Sin(ang)*spd - 30),
			size:  float32(2.8 + e.rng.Float64()*4.2),
			life:  life,
			maxL:  life,
			color: col,
			kind:  kind,
		})
	}
}

func (e *Engine) emitRing(x, y float32, col core.Color) {
	if len(e.particles) >= 260 {
		return
	}
	e.particles = append(e.particles, fxParticle{
		x:     x,
		y:     y,
		size:  12,
		life:  0.30,
		maxL:  0.30,
		color: col,
		kind:  2,
	})
}

func (e *Engine) stepParticles(s float64) {
	_, st, _ := e.Avatar.AgentStateInfo()
	e.ambientAcc += s
	rate := 0.0
	switch st {
	case avatar.StateThinking:
		rate = 0.22
	case avatar.StateCoding:
		rate = 0.14
	case avatar.StateSuccess:
		rate = 0.09
	case avatar.StateSleeping:
		rate = 0.65
	case avatar.StateError:
		rate = 0.20
	}
	if rate > 0 && e.ambientAcc >= rate && len(e.particles) < 240 {
		e.ambientAcc = 0
		accent := avatar.StateAccent(st)
		switch st {
		case avatar.StateThinking:
			ang := e.clock*1.9 + e.rng.Float64()*0.4
			r := float64(e.avatarSize) * 0.48
			e.particles = append(e.particles, fxParticle{
				x:     e.avatarX + float32(math.Cos(ang)*r),
				y:     e.avatarY + float32(math.Sin(ang)*r*0.75),
				vx:    float32(-math.Sin(ang) * 28),
				vy:    -18,
				size:  4.5,
				life:  0.9,
				maxL:  0.9,
				color: accent,
				kind:  0,
			})
		case avatar.StateCoding:
			e.particles = append(e.particles, fxParticle{
				x:     e.avatarX + (e.rng.Float32()-0.5)*e.avatarSize*0.85,
				y:     e.avatarY + e.avatarSize*0.35,
				vx:    (e.rng.Float32() - 0.5) * 18,
				vy:    -(55 + e.rng.Float32()*55),
				size:  3.8,
				life:  1.1,
				maxL:  1.1,
				color: accent,
				kind:  1,
			})
		case avatar.StateSuccess:
			col := ballPalettes[e.rng.Intn(len(ballPalettes))].glow
			e.particles = append(e.particles, fxParticle{
				x:     e.avatarX + (e.rng.Float32()-0.5)*e.avatarSize*0.7,
				y:     e.avatarY - e.avatarSize*0.15,
				vx:    (e.rng.Float32() - 0.5) * 140,
				vy:    -(110 + e.rng.Float32()*90),
				size:  5.0,
				life:  1.2,
				maxL:  1.2,
				color: col,
				kind:  1,
			})
		case avatar.StateSleeping:
			e.particles = append(e.particles, fxParticle{
				x:     e.avatarX + e.avatarSize*0.24,
				y:     e.avatarY - e.avatarSize*0.22,
				vx:    16,
				vy:    -26,
				size:  14,
				life:  1.9,
				maxL:  1.9,
				color: core.RGB(0x94A3B8),
				kind:  3,
			})
		case avatar.StateError:
			ang := e.rng.Float64() * math.Pi * 2
			r := float64(e.avatarSize) * 0.38
			e.particles = append(e.particles, fxParticle{
				x:     e.avatarX + float32(math.Cos(ang)*r),
				y:     e.avatarY + float32(math.Sin(ang)*r),
				vx:    float32(math.Cos(ang) * 70),
				vy:    float32(math.Sin(ang) * 70),
				size:  4.2,
				life:  0.55,
				maxL:  0.55,
				color: accent,
				kind:  1,
			})
		}
	}

	fs := float32(s)
	alive := e.particles[:0]
	for _, p := range e.particles {
		p.life -= fs
		if p.life <= 0 {
			continue
		}
		if p.kind == 2 {
			p.size += 185 * fs
		} else {
			p.x += p.vx * fs
			p.y += p.vy * fs
			if p.kind == 1 {
				p.vy += 120 * fs
			}
		}
		alive = append(alive, p)
	}
	e.particles = alive
}

// Draw renders the full NSGo Game scene (backdrop, avatar, 3D glossy physics balls,
// gravity tilt indicator, hand reticle, and particles).
func (e *Engine) Draw(d *core.Drawing, virtualSize core.Size, alpha float64) {
	w, h := float32(virtualSize.Width), float32(virtualSize.Height)
	e.rebuildBounds(w, h)

	// 1. Backdrop (OLED pure #000000 black optimization!).
	oled := e.BgMode == avatar.BgOLED
	switch e.BgMode {
	case avatar.BgOLED:
		d.SetFillColor(core.RGB(0x000000)).FillRect(0, 0, w, h)
	case avatar.BgObsidian:
		d.SetFillGradient(core.CanvasRadial(w*0.5, h*0.48, 20, w*0.5, h*0.5, float32(math.Max(float64(w), float64(h))*0.68),
			core.GradientStop{Offset: 0, Color: core.RGB(0x161925)},
			core.GradientStop{Offset: 1, Color: core.RGB(0x07080D)},
		)).FillRect(0, 0, w, h)
	case avatar.BgMidnight:
		d.SetFillGradient(core.CanvasLinear(0, 0, 0, h,
			core.GradientStop{Offset: 0, Color: core.RGB(0x0F172A)},
			core.GradientStop{Offset: 1, Color: core.RGB(0x1E1B4B)},
		)).FillRect(0, 0, w, h)
	case avatar.BgLight:
		d.SetFillGradient(core.CanvasLinear(0, 0, 0, h,
			core.GradientStop{Offset: 0, Color: core.RGB(0xF8FAFC)},
			core.GradientStop{Offset: 1, Color: core.RGB(0xE2E8F0)},
		)).FillRect(0, 0, w, h)
	}

	// 2. Render the 2.5D Bot Avatar at interpolated pose.
	pose := e.Avatar.PoseAt(alpha)
	avatar.Draw(d, e.Avatar, pose, e.avatarX, e.avatarY, e.avatarSize, oled)

	// 3. Render active 3D-styled glossy physics balls with trails & impact squash!
	a := float32(alpha)
	for _, b := range e.balls {
		bx := b.prevX + (b.body.X-b.prevX)*a
		by := b.prevY + (b.body.Y-b.prevY)*a
		ang := b.prevAng + (b.body.Angle-b.prevAng)*a
		drawBall(d, bx, by, b.radius, ang, b.pal, b.trail, b.squash, b.squashAng, b.flash)
	}

	// 4. Render currently grabbed ball (from hand gesture or pointer press).
	if e.held.active {
		drawHeldBall(d, e.held, float32(e.clock))
	}

	// 5. Render game particles (state FX + ball collision sparks & shockwaves).
	drawParticles(d, e.particles)

	// 6. Subtle gyroscope gravity compass dot when gyro gravity is tilting!
	if e.GyroEnabled && e.gyroActive && len(e.balls) > 0 {
		e.drawGravityIndicator(d, w, h)
	}

	// 7. Render subtle camera tracking HUD (face lock + 120Hz interpolated virtual hand skeleton).
	if e.vision.Active {
		e.drawVisionOverlay(d, w, h, alpha)
	}

	// 8. Render juggle combo badge when actively juggling!
	if e.JuggleCombo >= 2 {
		d.Save()
		d.SetTextAlign(core.TextAlignCenter)
		d.SetFillColor(core.RGB(0xFBBF24))
		d.FillText(formatCombo(e.JuggleCombo), e.avatarX, e.avatarY-e.avatarSize*0.54, core.Font{Size: 18, Weight: core.FontWeightBold})
		d.Restore()
	}
}

func (e *Engine) drawGravityIndicator(d *core.Drawing, w, h float32) {
	mag := float32(math.Hypot(float64(e.gyroGX), float64(e.gyroGY)))
	if mag < 0.08 {
		return
	}
	nx, ny := e.gyroGX/mag, e.gyroGY/mag
	cx, cy := w*0.5, h-20
	d.Save()
	d.SetStrokeColor(avatar.RGBA8(148, 163, 184, 70)).SetLineWidth(1.5)
	d.BeginPath().Arc(cx, cy, 11, 0, float32(math.Pi*2), false).Stroke()
	d.SetStrokeColor(avatar.RGBA8(56, 189, 248, 180)).SetLineWidth(2.2).SetLineCap(core.CapRound)
	d.BeginPath().MoveTo(cx, cy).LineTo(cx+nx*9.5, cy+ny*9.5).Stroke()
	d.SetFillColor(avatar.RGBA8(125, 211, 252, 220))
	d.BeginPath().Arc(cx+nx*9.5, cy+ny*9.5, 2.4, 0, float32(math.Pi*2), false).Fill()
	d.Restore()
}

func drawBall(
	d *core.Drawing,
	x, y, r, ang float32,
	pal ballPalette,
	trail []trailPoint,
	squash, squashAng, flash float32,
) {
	d.Save()
	// 1. Luminous tapered comet ribbon trail while moving fast.
	if len(trail) >= 2 {
		for i := 0; i < len(trail); i++ {
			frac := float32(i+1) / float32(len(trail)+1)
			d.SetFillColor(avatar.WithAlpha(pal.glow, uint8(frac*frac*90)))
			d.BeginPath().Arc(trail[i].x, trail[i].y, r*(0.24+0.58*frac), 0, float32(math.Pi*2), false).Fill()
		}
	}

	// 2. Soft OLED ambient bloom halo (pulses brighter on collision flash!).
	haloA := uint8(clampF32(78+flash*95, 0, 210))
	haloR := r * (2.05 + flash*0.45)
	d.SetFillGradient(core.CanvasRadial(x, y, r*0.25, x, y, haloR,
		core.GradientStop{Offset: 0, Color: avatar.WithAlpha(pal.glow, haloA)},
		core.GradientStop{Offset: 0.55, Color: avatar.WithAlpha(pal.core, haloA/3)},
		core.GradientStop{Offset: 1, Color: avatar.WithAlpha(pal.core, 0)},
	))
	d.BeginPath().Arc(x, y, haloR, 0, float32(math.Pi*2), false).Fill()

	// 3. Apply impact squash-and-stretch along collision normal!
	d.Translate(x, y)
	if squash > 0.005 {
		d.Rotate(squashAng)
		sx := 1.0 - squash
		sy := 1.0 + squash*0.75
		d.Scale(sx, sy)
		d.Rotate(-squashAng)
	}

	// 4. Deep 3D glass sphere body gradient.
	d.SetFillGradient(core.CanvasRadial(-r*0.32, -r*0.35, r*0.08, 0, 0, r*1.04,
		core.GradientStop{Offset: 0, Color: pal.rim},
		core.GradientStop{Offset: 0.28, Color: pal.glow},
		core.GradientStop{Offset: 0.72, Color: pal.core},
		core.GradientStop{Offset: 1, Color: pal.deep},
	))
	d.BeginPath().Arc(0, 0, r, 0, float32(math.Pi*2), false).Fill()

	// 5. Rotating internal 3D glass pattern (clearly shows angular spin!).
	d.Save()
	d.BeginPath().Arc(0, 0, r*0.95, 0, float32(math.Pi*2), false).Clip()
	d.Rotate(ang)
	switch pal.styleKind {
	case 0:
		// Plasma equatorial band + orbital dot
		d.SetStrokeColor(avatar.WithAlpha(pal.rim, 165)).SetLineWidth(2.4)
		d.BeginPath().EllipseArc(0, 0, r*0.86, r*0.34, 0, 0, float32(math.Pi*2), false).Stroke()
		d.SetFillColor(avatar.RGBA8(255, 255, 255, 200))
		d.BeginPath().Arc(r*0.58, 0, r*0.14, 0, float32(math.Pi*2), false).Fill()
	case 1:
		// Rotating 4-point star emblem inside glass orb
		s := r * 0.48
		d.SetFillColor(avatar.WithAlpha(pal.rim, 175))
		d.BeginPath().
			MoveTo(0, -s).LineTo(s*0.30, -s*0.30).
			LineTo(s, 0).LineTo(s*0.30, s*0.30).
			LineTo(0, s).LineTo(-s*0.30, s*0.30).
			LineTo(-s, 0).LineTo(-s*0.30, -s*0.30).
			ClosePath().Fill()
		d.SetStrokeColor(avatar.WithAlpha(pal.rim, 120)).SetLineWidth(1.6)
		d.BeginPath().Arc(0, 0, r*0.66, 0, float32(math.Pi*2), false).Stroke()
	default:
		// Dual crossed latitude/longitude glass stripes
		d.SetStrokeColor(avatar.WithAlpha(pal.rim, 150)).SetLineWidth(2.0)
		d.BeginPath().EllipseArc(0, 0, r*0.88, r*0.36, 0.35, 0, float32(math.Pi*2), false).Stroke()
		d.BeginPath().EllipseArc(0, 0, r*0.36, r*0.88, 0.35, 0, float32(math.Pi*2), false).Stroke()
	}
	d.Restore()

	// 6. Fresnel rim highlight (pops sharply on pure OLED #000000 black!).
	rimA := uint8(clampF32(145+flash*110, 0, 255))
	d.SetStrokeColor(avatar.WithAlpha(pal.rim, rimA)).SetLineWidth(1.6 + flash*1.2)
	d.BeginPath().Arc(0, 0, r-0.8, 0, float32(math.Pi*2), false).Stroke()

	// 7. Dual studio glass specular highlights (fixed to world light, never spin!).
	d.Save()
	d.Translate(-r*0.32, -r*0.36).Rotate(-0.55)
	d.SetFillColor(avatar.RGBA8(255, 255, 255, 215))
	d.BeginPath().Ellipse(0, 0, r*0.30, r*0.16).Fill()
	d.Restore()
	d.SetFillColor(avatar.RGBA8(255, 255, 255, 160))
	d.BeginPath().Arc(r*0.36, r*0.38, r*0.10, 0, float32(math.Pi*2), false).Fill()

	d.Restore()
}

func drawHeldBall(d *core.Drawing, h heldBall, t float32) {
	pulse := float32(1.0 + 0.08*math.Sin(float64(t)*9.0))
	r := h.radius * pulse
	drawBall(d, h.x, h.y, r, t*2.4, h.pal, nil, 0, 0, 0.45)
	d.Save()
	d.SetStrokeColor(avatar.RGBA8(255, 255, 255, 195)).SetLineWidth(2)
	d.SetLineDash(5, 5)
	d.BeginPath().Arc(h.x, h.y, r+9, 0, float32(math.Pi*2), false).Stroke()
	d.SetLineDash()
	d.Restore()
}

func drawParticles(d *core.Drawing, ps []fxParticle) {
	if len(ps) == 0 {
		return
	}
	d.Save()
	for _, p := range ps {
		frac := p.life / p.maxL
		if frac < 0 {
			frac = 0
		}
		a := uint8(frac * 235)
		c := avatar.WithAlpha(p.color, a)
		switch p.kind {
		case 0:
			d.SetFillColor(c)
			d.BeginPath().Arc(p.x, p.y, p.size*frac, 0, float32(math.Pi*2), false).Fill()
		case 1:
			s := p.size * (0.4 + 0.7*frac)
			d.SetFillColor(c)
			d.BeginPath().
				MoveTo(p.x, p.y-s).
				LineTo(p.x+s*0.32, p.y-s*0.32).
				LineTo(p.x+s, p.y).
				LineTo(p.x+s*0.32, p.y+s*0.32).
				LineTo(p.x, p.y+s).
				LineTo(p.x-s*0.32, p.y+s*0.32).
				LineTo(p.x-s, p.y).
				LineTo(p.x-s*0.32, p.y-s*0.32).
				ClosePath().Fill()
		case 2:
			d.SetStrokeColor(c).SetLineWidth(2.4 * frac)
			d.BeginPath().Arc(p.x, p.y, p.size, 0, float32(math.Pi*2), false).Stroke()
		case 3:
			d.SetFillColor(c)
			d.FillText("Z", p.x, p.y, core.Font{Size: core.Points(p.size), Weight: core.FontWeightBold})
		}
	}
	d.Restore()
}

func (e *Engine) drawVisionOverlay(d *core.Drawing, w, h float32, alpha float64) {
	d.Save()
	if e.vision.HasFace {
		fx := float32((e.vision.FaceX*0.5 + 0.5)) * w
		fy := float32((e.vision.FaceY*0.5 + 0.5)) * h
		d.SetStrokeColor(avatar.RGBA8(56, 189, 248, 95)).SetLineWidth(1.5)
		d.BeginPath().Arc(fx, fy, 12, 0, float32(math.Pi*2), false).Stroke()
		d.SetFillColor(avatar.RGBA8(56, 189, 248, 150))
		d.BeginPath().Arc(fx, fy, 3, 0, float32(math.Pi*2), false).Fill()
	}
	if e.vision.HasHand {
		if e.ShowHandSkeleton {
			vis := e.vision
			if e.hasSmoothHand {
				for i := 0; i < 21; i++ {
					e.interpHandLM[i] = vision.HandLandmark{
						X: e.prevHandLM[i].X + (e.currHandLM[i].X-e.prevHandLM[i].X)*alpha,
						Y: e.prevHandLM[i].Y + (e.currHandLM[i].Y-e.prevHandLM[i].Y)*alpha,
						Z: e.prevHandLM[i].Z + (e.currHandLM[i].Z-e.prevHandLM[i].Z)*alpha,
					}
				}
				vis.HandLandmarks = e.interpHandLM[:]
			}
			light := e.BgMode == avatar.BgLight
			switch e.HandStyle {
			case HandRenderSkeleton:
				drawVirtualHandSkeleton(d, w, h, vis, float32(e.clock), light, true)
			case HandRender3DSkel:
				if e.hand3D != nil {
					e.hand3D.Draw(d, w, h, e.avatarX, e.avatarY, vis, float32(e.clock), light)
				}
				drawVirtualHandSkeleton(d, w, h, vis, float32(e.clock), light, e.hand3D == nil)
			default: // HandRender3D (Polyfork rigged 3D Base Hand GLB)
				if e.hand3D != nil {
					e.hand3D.Draw(d, w, h, e.avatarX, e.avatarY, vis, float32(e.clock), light)
				} else {
					drawVirtualHandSkeleton(d, w, h, vis, float32(e.clock), light, true)
				}
			}
		} else {
			hx := float32((e.vision.HandX*0.5 + 0.5)) * w
			hy := float32((e.vision.HandY*0.5 + 0.5)) * h
			if e.vision.Grab {
				d.SetStrokeColor(avatar.RGBA8(52, 211, 153, 220)).SetLineWidth(2.6)
				d.BeginPath().Arc(hx, hy, 18, 0, float32(math.Pi*2), false).Stroke()
			} else {
				d.SetStrokeColor(avatar.RGBA8(251, 191, 36, 180)).SetLineWidth(2.0)
				d.SetLineDash(6, 4)
				d.BeginPath().Arc(hx, hy, 28, 0, float32(math.Pi*2), false).Stroke()
				d.SetLineDash()
			}
		}
	}
	d.Restore()
}

func formatCombo(n int) string {
	return "JUGGLE ×" + itoa(n) + "!"
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [16]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func clampF32(v, lo, hi float32) float32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func maxF32(a, b float32) float32 {
	if a > b {
		return a
	}
	return b
}
