package avatar

import "github.com/nsgo-dev/nsgo/core"

// AgentState represents the high-level lifecycle state reported by coding agents
// (pi, codex, agy, claude code) or local tests.
type AgentState string

const (
	StateIdle     AgentState = "idle"
	StateThinking AgentState = "thinking"
	StateCoding   AgentState = "coding"
	StateWaiting  AgentState = "waiting"
	StateSuccess  AgentState = "success"
	StateError    AgentState = "error"
	StateSleeping AgentState = "sleeping"
)

// Expression represents a sustained facial expression.
type Expression string

const (
	ExprNeutral   Expression = "neutral"
	ExprHappy     Expression = "happy"
	ExprAngry     Expression = "angry"
	ExprSurprised Expression = "surprised"
	ExprFocused   Expression = "focused"
	ExprSleepy    Expression = "sleepy"
)

// ActionName is a one-shot keyframed animation matching bot-avatar.com actions
// plus interactive ball reactions.
type ActionName string

const (
	ActionBlink  ActionName = "blink"
	ActionBlink2 ActionName = "blink2"
	ActionNod    ActionName = "nod"
	ActionShake  ActionName = "shake"
	ActionHappy  ActionName = "happy"
	ActionAngry  ActionName = "angry"
	ActionBonk   ActionName = "bonk"
	ActionCatch  ActionName = "catch"
)

// BackgroundMode controls the stage backdrop. OLED renders pure #000000 black.
type BackgroundMode string

const (
	BgOLED     BackgroundMode = "oled"
	BgObsidian BackgroundMode = "obsidian"
	BgMidnight BackgroundMode = "midnight"
	BgLight    BackgroundMode = "light"
)

// StyleKind distinguishes built-in procedural 2.5D silhouettes.
type StyleKind string

const (
	StyleBobBun  StyleKind = "bob-bun"   // Rin-inspired layered bob + high bun
	StyleLong    StyleKind = "long-soft" // Nadeshiko-inspired soft side locks
	StyleCyber   StyleKind = "cyber-bot" // Sleek OLED companion bot with ear pods & halo
	StyleMintBot StyleKind = "mint-cat"  // Playful twin-tuft companion
)

// MakerConfig holds customizable bot-avatar maker parameters.
type MakerConfig struct {
	PresetID      string    `json:"presetId"`
	Name          string    `json:"name"`
	Style         StyleKind `json:"style"`
	SkinHex       uint32    `json:"skinHex"`
	HairHex       uint32    `json:"hairHex"`
	HairDarkHex   uint32    `json:"hairDarkHex"`
	HairLightHex  uint32    `json:"hairLightHex"`
	EyeHex        uint32    `json:"eyeHex"`
	AccentHex     uint32    `json:"accentHex"`
	OutfitHex     uint32    `json:"outfitHex"`
	HeadDepth     float64   `json:"headDepth"`     // 0.25 .. 0.65 (default 0.42)
	HairDepth     float64   `json:"hairDepth"`     // 0.04 .. 0.22 (default 0.11)
	ShadeStrength float64   `json:"shadeStrength"` // 0.0 .. 0.8 (default 0.45)
	EyeScale      float64   `json:"eyeScale"`      // 0.75 .. 1.35 (default 1.0)
	AutoBlink     bool      `json:"autoBlink"`
	OLEDShift     bool      `json:"oledShift"` // subtle anti-burn-in pixel drift
}

// Presets returns the built-in 2.5D avatar presets modeled after bot-avatar.com.
func Presets() []MakerConfig {
	return []MakerConfig{
		{
			PresetID:      "rin",
			Name:          "Rin 2.5D",
			Style:         StyleBobBun,
			SkinHex:       0xFDEEE2,
			HairHex:       0x5B6FB8,
			HairDarkHex:   0x38467E,
			HairLightHex:  0x8BA0EB,
			EyeHex:        0x4A5B9A,
			AccentHex:     0x79C0FF,
			OutfitHex:     0x2B3352,
			HeadDepth:     0.42,
			HairDepth:     0.12,
			ShadeStrength: 0.45,
			EyeScale:      1.0,
			AutoBlink:     true,
			OLEDShift:     true,
		},
		{
			PresetID:      "nadeshiko",
			Name:          "Nadeshiko 2.5D",
			Style:         StyleLong,
			SkinHex:       0xFFF0E6,
			HairHex:       0xE882A4,
			HairDarkHex:   0xB24E72,
			HairLightHex:  0xFFB7CE,
			EyeHex:        0x5A74C8,
			AccentHex:     0xFF9EC0,
			OutfitHex:     0x3A2B38,
			HeadDepth:     0.40,
			HairDepth:     0.13,
			ShadeStrength: 0.42,
			EyeScale:      1.06,
			AutoBlink:     true,
			OLEDShift:     true,
		},
		{
			PresetID:      "cyber",
			Name:          "OLED Nova Bot",
			Style:         StyleCyber,
			SkinHex:       0x12151E,
			HairHex:       0x1E2538,
			HairDarkHex:   0x0D111A,
			HairLightHex:  0x364468,
			EyeHex:        0x38F2D2,
			AccentHex:     0x38F2D2,
			OutfitHex:     0x171D2B,
			HeadDepth:     0.46,
			HairDepth:     0.10,
			ShadeStrength: 0.48,
			EyeScale:      1.08,
			AutoBlink:     true,
			OLEDShift:     true,
		},
		{
			PresetID:      "mint",
			Name:          "Mint Fox Bot",
			Style:         StyleMintBot,
			SkinHex:       0xFDF2E9,
			HairHex:       0x48B59F,
			HairDarkHex:   0x28786A,
			HairLightHex:  0x88E5D0,
			EyeHex:        0x2D8A7B,
			AccentHex:     0x6EE7B7,
			OutfitHex:     0x223835,
			HeadDepth:     0.42,
			HairDepth:     0.12,
			ShadeStrength: 0.44,
			EyeScale:      1.02,
			AutoBlink:     true,
			OLEDShift:     true,
		},
	}
}

// PresetByID looks up a built-in preset, falling back to the first preset.
func PresetByID(id string) MakerConfig {
	for _, p := range Presets() {
		if p.PresetID == id {
			return p
		}
	}
	return Presets()[0]
}

// StateAccent returns the signature accent color for an AgentState.
func StateAccent(st AgentState) core.Color {
	switch st {
	case StateThinking:
		return core.RGB(0xA78BFA) // violet
	case StateCoding:
		return core.RGB(0x34D399) // emerald
	case StateWaiting:
		return core.RGB(0xFBBF24) // amber
	case StateSuccess:
		return core.RGB(0x38BDF8) // sky
	case StateError:
		return core.RGB(0xF87171) // rose-red
	case StateSleeping:
		return core.RGB(0x64748B) // slate
	default:
		return core.RGB(0x818CF8) // indigo
	}
}

// StateLabel returns a compact human-readable label for an AgentState.
func StateLabel(st AgentState) string {
	switch st {
	case StateThinking:
		return "Thinking"
	case StateCoding:
		return "Coding"
	case StateWaiting:
		return "Waiting Input"
	case StateSuccess:
		return "Done!"
	case StateError:
		return "Error"
	case StateSleeping:
		return "Sleeping"
	default:
		return "Idle"
	}
}

// RGBA8 builds a packed NSGo core.Color (0xRRGGBBAA) from 8-bit channels.
func RGBA8(r, g, b, a uint8) core.Color {
	return core.Color(uint32(r)<<24 | uint32(g)<<16 | uint32(b)<<8 | uint32(a))
}

// WithAlpha returns c with its 8-bit alpha channel replaced by a.
func WithAlpha(c core.Color, a uint8) core.Color {
	return core.Color((uint32(c) & 0xFFFFFF00) | uint32(a))
}

func rgbMul(hex uint32, k float64) core.Color {
	r := float64((hex>>16)&0xFF) * k
	g := float64((hex>>8)&0xFF) * k
	b := float64(hex&0xFF) * k
	return RGBA8(clampU8(r), clampU8(g), clampU8(b), 255)
}

func rgbAlpha(hex uint32, a uint8) core.Color {
	return RGBA8(uint8((hex>>16)&0xFF), uint8((hex>>8)&0xFF), uint8(hex&0xFF), a)
}

func clampU8(v float64) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v + 0.5)
}
