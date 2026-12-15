package avatar

import (
	"math"
	"math/rand"
	"time"
)

// Pose is the evaluated per-frame 2.5D avatar state consumed by Renderer.
type Pose struct {
	Yaw       float64 // head yaw in degrees (-24..+24)
	Pitch     float64 // head pitch in degrees (-16..+14)
	Roll      float64 // head roll in degrees
	GazeX     float64 // normalized eye shift (-1..+1)
	GazeY     float64 // normalized eye shift (-1..+1)
	LockSwing float64 // hanging side-lock swing radians
	BodyX     float64 // horizontal bounce/recoil offset (model units)
	BodyY     float64 // vertical hop/breathing offset (model units, + = up)
	ScaleX    float64 // squash/stretch X
	ScaleY    float64 // squash/stretch Y
	Lid       float64 // eyelid openness: 1 open -> 0 closed (bot-avatar uFormK.x)
	Bend      float64 // happy ^ eye arc: 0 flat -> 1 curved (bot-avatar uFormK.y)
	Cut       float64 // angry slanted brow/lid: 0 -> 1 (bot-avatar uFormK.z)
	MouthOpen float64 // 0..1
	MouthMood float64 // -1 frown .. 0 neutral .. +1 big smile
	Blush     float64 // 0..1 cheek blush intensity
	Breath    float64 // subtle idle breathing phase
	GlowPulse float64 // 0..1 agent aura pulse
	OLEDDrift [2]float64
	State     AgentState
	AgentName string
	Detail    string
}

type keyframe struct {
	t     float64
	v     float64
	mode  string // "", "base", "from"
	ease  string // "in", "out", "inOut", "outBack", "linear"
}

type actionClip struct {
	layer  string // "blink" or "action"
	tracks map[string][]keyframe
	dur    float64
}

type activeClip struct {
	clip  actionClip
	t     float64
	from  map[string]float64
}

// Controller drives the bot-avatar spring physics, keyframed expressions,
// blinking, gaze tracking, agent states, and ball impact impulses.
type Controller struct {
	Config MakerConfig
	Pack   *LoadedPack

	// Targets in normalized [-1, +1] screen space (where +X right, +Y down).
	targetX, targetY float64
	hasTarget        bool
	targetDecay      float64

	// Spring states (matching bot-avatar.com stiffness/damping constants).
	yaw, vYaw         float64
	pitch, vPitch     float64
	gazeX, vGazeX     float64
	gazeY, vGazeY     float64
	lockSwing, vLock  float64
	recoilX, vRecoilX float64
	recoilY, vRecoilY float64
	recoilRoll, vRoll float64

	// Expression & agent state.
	expr            Expression
	agentState      AgentState
	agentName       string
	agentDetail     string
	stateTimer      float64
	transientRevert float64 // >0 means revert success/error back to idle after timer

	// Layered keyframed clips (blink layer + action layer, just like bot-avatar.com).
	blinkClip  *activeClip
	actionClip *activeClip

	clock          float64
	nextBlinkIn    float64
	rng            *rand.Rand
	pose           Pose
	prevPose       Pose
	hasPrevPose    bool
}

// NewController constructs a Controller defaulting to the embedded official
// bot-avatar.com Rin 2.5D web pack for immediate testing.
func NewController() *Controller {
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	c := &Controller{
		Config:      PresetByID("rin"),
		Pack:        BuiltinPack(PackWebRin),
		expr:        ExprNeutral,
		agentState:  StateIdle,
		nextBlinkIn: 2.2 + rng.Float64()*2.0,
		rng:         rng,
	}
	c.pose = c.evalPose()
	c.prevPose = c.pose
	return c
}

// SetLookTarget points the avatar toward normalized coordinates x, y in [-1, 1].
// +X is right, +Y is down (screen coordinates).
func (c *Controller) SetLookTarget(x, y float64) {
	c.targetX = clamp(x, -1.25, 1.25)
	c.targetY = clamp(y, -1.25, 1.25)
	c.hasTarget = true
	c.targetDecay = 0
}

// ClearLookTarget lets the avatar ease back toward its gentle idle gaze.
func (c *Controller) ClearLookTarget() {
	c.hasTarget = false
}

// SetExpression sets the resting facial expression.
func (c *Controller) SetExpression(e Expression) {
	c.expr = e
}

// Expression returns the current sustained expression.
func (c *Controller) Expression() Expression {
	return c.expr
}

// SetAgentState updates the avatar to reflect an AI coding agent lifecycle state.
func (c *Controller) SetAgentState(agentName string, st AgentState, detail string) {
	prev := c.agentState
	c.agentState = st
	if agentName != "" {
		c.agentName = agentName
	}
	c.agentDetail = detail
	c.stateTimer = 0
	c.transientRevert = 0

	switch st {
	case StateIdle:
		c.expr = ExprNeutral
		if prev != StateIdle {
			c.Play(ActionBlink)
		}
	case StateThinking:
		c.expr = ExprNeutral
		c.Play(ActionBlink)
	case StateCoding:
		c.expr = ExprFocused
		c.Play(ActionNod)
	case StateWaiting:
		c.expr = ExprSurprised
		c.Play(ActionBlink2)
	case StateSuccess:
		c.expr = ExprHappy
		c.Play(ActionHappy)
		c.transientRevert = 6.0
	case StateError:
		c.expr = ExprAngry
		c.Play(ActionAngry)
		c.transientRevert = 5.5
	case StateSleeping:
		c.expr = ExprSleepy
	}
}

// AgentStateInfo returns current agent state metadata.
func (c *Controller) AgentStateInfo() (agent string, st AgentState, detail string) {
	return c.agentName, c.agentState, c.agentDetail
}

// ApplyBallImpact applies a physical recoil impulse + expressive reaction when a ball hits or gets juggled.
func (c *Controller) ApplyBallImpact(nx, ny, speed float64, gentle bool) {
	if gentle {
		c.vRecoilY += 0.35
		c.vPitch -= 42
		c.vLock += nx * 1.4
		c.Play(ActionCatch)
		return
	}
	mag := clamp(speed/550.0, 0.35, 1.4)
	c.vRecoilX += nx * 0.45 * mag
	c.vRecoilY -= ny * 0.35 * mag
	c.vYaw += nx * 165 * mag
	c.vPitch += ny * 110 * mag
	c.vRoll += nx * 130 * mag
	c.vLock += nx * 2.8 * mag
	if speed > 420 {
		c.Play(ActionBonk)
	} else {
		c.Play(ActionCatch)
	}
}

// Play triggers one of bot-avatar.com's keyframed actions (or ball reactions).
func (c *Controller) Play(name ActionName) {
	clip, ok := builtinActions[name]
	if !ok {
		return
	}
	ac := &activeClip{
		clip: clip,
		t:    0,
		from: map[string]float64{
			"lid":  c.pose.Lid,
			"bend": c.pose.Bend,
			"cut":  c.pose.Cut,
		},
	}
	if clip.layer == "blink" {
		c.blinkClip = ac
	} else {
		c.actionClip = ac
	}
}

// Update advances the simulation by a fixed dt (called from gameloop.Loop).
func (c *Controller) Update(dt time.Duration) {
	s := dt.Seconds()
	if s <= 0 || s > 0.1 {
		s = 1.0 / 60.0
	}
	c.prevPose = c.pose
	c.hasPrevPose = true
	c.clock += s
	c.stateTimer += s

	// Revert transient success/error states gently back to idle.
	if c.transientRevert > 0 {
		c.transientRevert -= s
		if c.transientRevert <= 0 {
			c.agentState = StateIdle
			c.expr = ExprNeutral
		}
	}

	// Auto-blink scheduler (skip while sleeping).
	if c.Config.AutoBlink && c.agentState != StateSleeping {
		c.nextBlinkIn -= s
		if c.nextBlinkIn <= 0 {
			if c.rng.Float64() < 0.18 {
				c.Play(ActionBlink2)
			} else {
				c.Play(ActionBlink)
			}
			c.nextBlinkIn = 2.4 + c.rng.Float64()*3.0
		}
	}

	// Determine target yaw/pitch & gaze.
	tYaw, tPitch := 0.0, 0.0
	tGazeX, tGazeY := 0.0, 0.0
	if c.hasTarget {
		c.targetDecay += s
		// Gently return to idle if no fresh pointer/camera update for 6s.
		if c.targetDecay > 6.0 {
			c.hasTarget = false
		} else {
			tYaw = clamp(c.targetX*20.0, -22, 22)
			tPitch = clamp(c.targetY*13.0, -14, 12)
			tGazeX = clamp(c.targetX, -1.0, 1.0)
			tGazeY = clamp(c.targetY, -1.0, 1.0)
		}
	}

	// Layer subtle autonomous motion per AgentState when not rigidly overridden.
	switch c.agentState {
	case StateIdle:
		if !c.hasTarget {
			tYaw = math.Sin(c.clock*0.55) * 6.5
			tPitch = math.Cos(c.clock*0.42)*3.5 - 1.5
			tGazeX = math.Sin(c.clock*0.65) * 0.28
			tGazeY = math.Cos(c.clock*0.48) * 0.18
		}
	case StateThinking:
		// Look upward & slightly aside thoughtfully.
		tYaw += math.Sin(c.clock*0.9)*7.0 + 7.5
		tPitch += -7.5 + math.Sin(c.clock*1.4)*2.0
		tGazeX = clamp(tGazeX*0.3+0.42+math.Sin(c.clock*1.1)*0.18, -1, 1)
		tGazeY = clamp(tGazeY*0.3-0.55, -1, 1)
	case StateCoding:
		// Focused reading/typing scan across screen.
		tYaw += math.Sin(c.clock*2.2) * 5.0
		tPitch += 4.5 + math.Sin(c.clock*3.6)*1.8
		tGazeX = clamp(math.Sin(c.clock*3.1)*0.48, -1, 1)
		tGazeY = clamp(0.22+math.Cos(c.clock*2.4)*0.12, -1, 1)
	case StateWaiting:
		// Attentive slight head tilt looking straight at user.
		if !c.hasTarget {
			tYaw = math.Sin(c.clock*1.3) * 4.0
			tPitch = -3.0
		}
	case StateSleeping:
		tYaw = math.Sin(c.clock*0.4) * 3.0
		tPitch = 9.0 + math.Sin(c.clock*0.8)*1.5
		tGazeX = 0
		tGazeY = 0.4
	}

	// Advance springs using bot-avatar.com's exact stiffness/damping ratios:
	// Head: stiffness 110, damping 0.8
	// Gaze: stiffness 520, damping 0.85
	// Locks: stiffness 60, damping 0.45
	c.yaw, c.vYaw = stepSpring(c.yaw, c.vYaw, tYaw, 110, 0.80, s)
	c.pitch, c.vPitch = stepSpring(c.pitch, c.vPitch, tPitch, 110, 0.80, s)
	c.gazeX, c.vGazeX = stepSpring(c.gazeX, c.vGazeX, tGazeX, 520, 0.85, s)
	c.gazeY, c.vGazeY = stepSpring(c.gazeY, c.vGazeY, tGazeY, 520, 0.85, s)

	// Hair side-locks lag behind head yaw velocity and roll.
	lockTarget := clamp(-c.vYaw*0.0022-c.recoilRoll*0.008, -0.22, 0.22)
	c.lockSwing, c.vLock = stepSpring(c.lockSwing, c.vLock, lockTarget, 60, 0.45, s)

	// Impact recoil springs.
	c.recoilX, c.vRecoilX = stepSpring(c.recoilX, c.vRecoilX, 0, 140, 0.62, s)
	c.recoilY, c.vRecoilY = stepSpring(c.recoilY, c.vRecoilY, 0, 140, 0.62, s)
	c.recoilRoll, c.vRoll = stepSpring(c.recoilRoll, c.vRoll, 0, 120, 0.58, s)

	// Advance active keyframe clips.
	if c.blinkClip != nil {
		c.blinkClip.t += s
		if c.blinkClip.t >= c.blinkClip.clip.dur {
			c.blinkClip = nil
		}
	}
	if c.actionClip != nil {
		c.actionClip.t += s
		if c.actionClip.t >= c.actionClip.clip.dur {
			c.actionClip = nil
		}
	}

	c.pose = c.evalPose()
}

// PoseAt returns the interpolated Pose for display alpha in [0, 1].
func (c *Controller) PoseAt(alpha float64) Pose {
	if !c.hasPrevPose {
		return c.pose
	}
	a := clamp(alpha, 0, 1)
	p0, p1 := c.prevPose, c.pose
	lerp := func(x, y float64) float64 { return x + (y-x)*a }
	return Pose{
		Yaw:       lerp(p0.Yaw, p1.Yaw),
		Pitch:     lerp(p0.Pitch, p1.Pitch),
		Roll:      lerp(p0.Roll, p1.Roll),
		GazeX:     lerp(p0.GazeX, p1.GazeX),
		GazeY:     lerp(p0.GazeY, p1.GazeY),
		LockSwing: lerp(p0.LockSwing, p1.LockSwing),
		BodyX:     lerp(p0.BodyX, p1.BodyX),
		BodyY:     lerp(p0.BodyY, p1.BodyY),
		ScaleX:    lerp(p0.ScaleX, p1.ScaleX),
		ScaleY:    lerp(p0.ScaleY, p1.ScaleY),
		Lid:       lerp(p0.Lid, p1.Lid),
		Bend:      lerp(p0.Bend, p1.Bend),
		Cut:       lerp(p0.Cut, p1.Cut),
		MouthOpen: lerp(p0.MouthOpen, p1.MouthOpen),
		MouthMood: lerp(p0.MouthMood, p1.MouthMood),
		Blush:     lerp(p0.Blush, p1.Blush),
		Breath:    p1.Breath,
		GlowPulse: p1.GlowPulse,
		OLEDDrift: p1.OLEDDrift,
		State:     p1.State,
		AgentName: p1.AgentName,
		Detail:    p1.Detail,
	}
}

func (c *Controller) evalPose() Pose {
	// Base expression values matching bot-avatar.com's uFormK (lid, bend, cut).
	baseLid, baseBend, baseCut := 1.0, 0.0, 0.0
	mouthMood, mouthOpen, blush := 0.25, 0.0, 0.35

	switch c.expr {
	case ExprHappy:
		baseLid, baseBend, baseCut = 0.0, 1.0, 0.0
		mouthMood, mouthOpen, blush = 1.0, 0.45, 0.72
	case ExprAngry:
		baseLid, baseBend, baseCut = 0.88, 0.0, 1.0
		mouthMood, mouthOpen, blush = -0.8, 0.22, 0.45
	case ExprSurprised:
		baseLid, baseBend, baseCut = 1.08, 0.0, 0.0
		mouthMood, mouthOpen, blush = 0.15, 0.55, 0.42
	case ExprFocused:
		baseLid, baseBend, baseCut = 0.82, 0.0, 0.35
		mouthMood, mouthOpen, blush = 0.1, 0.05, 0.22
	case ExprSleepy:
		baseLid, baseBend, baseCut = 0.02, 0.0, 0.0
		mouthMood, mouthOpen, blush = 0.05, 0.12, 0.28
	}

	lid, bend, cut := baseLid, baseBend, baseCut
	actYaw, actPitch, actRoll := 0.0, 0.0, 0.0
	actY, actSY := 0.0, 0.0

	if c.agentState == StateWaiting {
		actRoll += math.Sin(c.clock*1.5)*5.0 + 4.5
	} else if c.agentState == StateThinking {
		actRoll += -4.0 + math.Sin(c.clock*0.9)*2.5
	}

	// Evaluate action clip tracks.
	if c.actionClip != nil {
		ac := c.actionClip
		if v, ok := evalTrack(ac.clip.tracks["lid"], ac.t, baseLid, ac.from["lid"]); ok {
			lid = v
		}
		if v, ok := evalTrack(ac.clip.tracks["bend"], ac.t, baseBend, ac.from["bend"]); ok {
			bend = v
		}
		if v, ok := evalTrack(ac.clip.tracks["cut"], ac.t, baseCut, ac.from["cut"]); ok {
			cut = v
		}
		if v, ok := evalTrack(ac.clip.tracks["yaw"], ac.t, 0, 0); ok {
			actYaw += v
		}
		if v, ok := evalTrack(ac.clip.tracks["pitch"], ac.t, 0, 0); ok {
			actPitch += v
		}
		if v, ok := evalTrack(ac.clip.tracks["roll"], ac.t, 0, 0); ok {
			actRoll += v
		}
		if v, ok := evalTrack(ac.clip.tracks["y"], ac.t, 0, 0); ok {
			actY += v
		}
		if v, ok := evalTrack(ac.clip.tracks["sy"], ac.t, 0, 0); ok {
			actSY += v
		}
		if bend > 0.3 {
			mouthMood = math.Max(mouthMood, bend)
			mouthOpen = math.Max(mouthOpen, bend*0.5)
			blush = math.Max(blush, 0.72)
		}
		if cut > 0.5 {
			mouthMood = -0.75
		}
	}

	// Blink layer takes priority over open lids (unless already happily bent closed).
	if c.blinkClip != nil && bend < 0.5 {
		if v, ok := evalTrack(c.blinkClip.clip.tracks["lid"], c.blinkClip.t, lid, lid); ok {
			lid = math.Min(lid, v)
		}
	}

	breathFreq := 1.7
	if c.agentState == StateSleeping {
		breathFreq = 0.85
	} else if c.agentState == StateCoding {
		breathFreq = 2.4
	}
	breath := math.Sin(c.clock * breathFreq)
	sy := 1.0 + actSY + breath*0.012
	sx := 1.0 / math.Sqrt(math.Max(0.7, sy)) // volume-preserving squash & stretch

	var drift [2]float64
	if c.Config.OLEDShift {
		// Ultra-slow 3px Lissajous drift over ~3 minutes for OLED burn-in protection.
		drift[0] = math.Sin(c.clock*0.035) * 3.0
		drift[1] = math.Cos(c.clock*0.027) * 2.5
	}

	return Pose{
		Yaw:       clamp(c.yaw+actYaw, -30, 30),
		Pitch:     clamp(c.pitch+actPitch, -20, 20),
		Roll:      clamp(c.recoilRoll+actRoll, -24, 24),
		GazeX:     clamp(c.gazeX, -1, 1),
		GazeY:     clamp(c.gazeY, -1, 1),
		LockSwing: clamp(c.lockSwing, -0.35, 0.35),
		BodyX:     c.recoilX,
		BodyY:     c.recoilY + actY + breath*0.008,
		ScaleX:    sx,
		ScaleY:    sy,
		Lid:       clamp(lid, 0, 1.15),
		Bend:      clamp(bend, 0, 1),
		Cut:       clamp(cut, 0, 1),
		MouthOpen: clamp(mouthOpen, 0, 1),
		MouthMood: clamp(mouthMood, -1, 1),
		Blush:     clamp(blush, 0, 1),
		Breath:    breath,
		GlowPulse: 0.5 + 0.5*math.Sin(c.clock*2.8),
		OLEDDrift: drift,
		State:     c.agentState,
		AgentName: c.agentName,
		Detail:    c.agentDetail,
	}
}

func stepSpring(x, v, target, stiffness, dampingRatio, dt float64) (float64, float64) {
	c := 2.0 * dampingRatio * math.Sqrt(stiffness)
	a := stiffness*(target-x) - c*v
	v += a * dt
	x += v * dt
	return x, v
}

func evalTrack(kfs []keyframe, t, baseVal, fromVal float64) (float64, bool) {
	if len(kfs) == 0 {
		return 0, false
	}
	resolve := func(k keyframe) float64 {
		switch k.mode {
		case "base":
			return baseVal
		case "from":
			return fromVal
		default:
			return k.v
		}
	}
	if t <= kfs[0].t {
		return resolve(kfs[0]), true
	}
	for i := 1; i < len(kfs); i++ {
		if t < kfs[i].t {
			prev := kfs[i-1]
			cur := kfs[i]
			u := (t - prev.t) / math.Max(1e-6, cur.t-prev.t)
			e := applyEase(cur.ease, u)
			v0, v1 := resolve(prev), resolve(cur)
			return v0 + (v1-v0)*e, true
		}
	}
	return resolve(kfs[len(kfs)-1]), true
}

func applyEase(name string, t float64) float64 {
	t = clamp(t, 0, 1)
	switch name {
	case "linear":
		return t
	case "in":
		return t * t
	case "out":
		return 1 - (1-t)*(1-t)
	case "outBack":
		const c1 = 1.70158
		const c3 = c1 + 1
		u := t - 1
		return 1 + c3*u*u*u + c1*u*u
	default: // inOut
		if t < 0.5 {
			return 2 * t * t
		}
		return 1 - math.Pow(-2*t+2, 2)/2
	}
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// Keyframe tables ported faithfully from bot-avatar.com's Ee action map + ball reactions.
var builtinActions = func() map[ActionName]actionClip {
	raw := map[ActionName]actionClip{
		ActionBlink: {
			layer: "blink",
			tracks: map[string][]keyframe{
				"lid": {{0, 0, "base", ""}, {0.09, 0, "", "in"}, {0.26, 0, "base", "out"}},
			},
		},
		ActionBlink2: {
			layer: "blink",
			tracks: map[string][]keyframe{
				"lid": {
					{0, 0, "base", ""}, {0.08, 0, "", "in"}, {0.20, 0, "base", "out"},
					{0.27, 0, "base", ""}, {0.35, 0, "", "in"}, {0.50, 0, "base", "out"},
				},
			},
		},
		ActionNod: {
			layer: "action",
			tracks: map[string][]keyframe{
				"pitch": {{0, 0, "", ""}, {0.17, 9, "", ""}, {0.36, -2, "", ""}, {0.54, 6, "", ""}, {0.78, 0, "", ""}},
			},
		},
		ActionShake: {
			layer: "action",
			tracks: map[string][]keyframe{
				"yaw": {{0, 0, "", ""}, {0.14, -11, "", "out"}, {0.33, 10, "", ""}, {0.51, -7, "", ""}, {0.67, 4, "", ""}, {0.84, 0, "", ""}},
			},
		},
		ActionHappy: {
			layer: "action",
			tracks: map[string][]keyframe{
				"lid":   {{0, 0, "from", ""}, {0.09, 0, "", "in"}, {1.45, 0, "", ""}, {1.62, 0, "base", "out"}},
				"bend":  {{0.06, 0, "from", ""}, {0.22, 1, "", "outBack"}, {1.30, 1, "", ""}, {1.45, 0, "base", "in"}},
				"y":     {{0.08, 0, "", ""}, {0.24, 0.048, "", "out"}, {0.40, 0, "", "in"}, {0.55, 0.036, "", "out"}, {0.70, 0, "", "in"}},
				"sy":    {{0, 0, "", ""}, {0.08, -0.06, "", "out"}, {0.16, 0.04, "", "out"}, {0.26, 0, "", ""}, {0.40, 0, "", "in"}, {0.43, -0.05, "", "out"}, {0.50, 0.03, "", "out"}, {0.58, 0, "", ""}, {0.73, -0.04, "", "out"}, {0.90, 0, "", "outBack"}},
				"roll":  {{0.05, 0, "", ""}, {0.32, 8, "", ""}, {0.72, -6, "", ""}, {1.10, 4, "", ""}, {1.55, 0, "", ""}},
				"pitch": {{0, 0, "", ""}, {0.25, -5, "", ""}, {1.30, -5, "", ""}, {1.62, 0, "", ""}},
			},
		},
		ActionAngry: {
			layer: "action",
			tracks: map[string][]keyframe{
				"cut":   {{0, 0, "from", ""}, {0.20, 1, "", "out"}, {1.55, 1, "", ""}, {1.80, 0, "base", ""}},
				"lid":   {{0, 0, "from", ""}, {0.20, 0.9, "", "out"}, {1.55, 0.9, "", ""}, {1.80, 0, "base", ""}},
				"bend":  {{0, 0, "from", ""}, {0.12, 0, "", "out"}, {1.62, 0, "", ""}, {1.80, 0, "base", ""}},
				"pitch": {{0, 0, "", ""}, {0.22, 7, "", "out"}, {1.50, 7, "", ""}, {1.80, 0, "", ""}},
				"yaw":   {{0.22, 0, "", ""}, {0.27, 2.5, "", ""}, {0.32, -2.5, "", ""}, {0.37, 2.2, "", ""}, {0.42, -2.2, "", ""}, {0.47, 1.8, "", ""}, {0.52, -1.4, "", ""}, {0.62, 0, "", ""}},
				"sy":    {{0.75, 0, "", ""}, {0.88, 0.05, "", "out"}, {1.02, -0.03, "", ""}, {1.18, 0, "", ""}},
			},
		},
		ActionCatch: {
			layer: "action",
			tracks: map[string][]keyframe{
				"lid":  {{0, 0, "from", ""}, {0.06, 0, "", "in"}, {0.70, 0, "", ""}, {0.88, 0, "base", "out"}},
				"bend": {{0.04, 0, "from", ""}, {0.14, 1, "", "outBack"}, {0.68, 1, "", ""}, {0.85, 0, "base", "in"}},
				"y":    {{0, 0, "", ""}, {0.14, 0.06, "", "out"}, {0.32, 0, "", "in"}},
				"sy":   {{0, 0, "", ""}, {0.06, -0.08, "", "out"}, {0.15, 0.07, "", "out"}, {0.35, 0, "", "outBack"}},
				"roll": {{0, 0, "", ""}, {0.22, 6, "", "out"}, {0.55, -4, "", ""}, {0.82, 0, "", ""}},
			},
		},
		ActionBonk: {
			layer: "action",
			tracks: map[string][]keyframe{
				"lid":  {{0, 0, "from", ""}, {0.05, 0.12, "", "in"}, {0.35, 0.12, "", ""}, {0.65, 0.88, "", "out"}, {1.05, 0, "base", "out"}},
				"cut":  {{0, 0, "from", ""}, {0.08, 0.85, "", "out"}, {0.85, 0.85, "", ""}, {1.08, 0, "base", ""}},
				"sy":   {{0, 0, "", ""}, {0.07, -0.14, "", "out"}, {0.20, 0.08, "", "outBack"}, {0.42, 0, "", "out"}},
				"yaw":  {{0, 0, "", ""}, {0.10, -10, "", "out"}, {0.24, 9, "", ""}, {0.38, -6, "", ""}, {0.54, 3, "", ""}, {0.70, 0, "", ""}},
				"roll": {{0, 0, "", ""}, {0.10, -12, "", "out"}, {0.35, 7, "", ""}, {0.70, 0, "", ""}},
			},
		},
	}
	for name, clip := range raw {
		var dur float64
		for _, kfs := range clip.tracks {
			if len(kfs) > 0 && kfs[len(kfs)-1].t > dur {
				dur = kfs[len(kfs)-1].t
			}
		}
		clip.dur = dur
		raw[name] = clip
	}
	return raw
}()
