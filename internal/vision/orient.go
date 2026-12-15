package vision

import (
	"fmt"
	"math"
)

// ScreenOrientation represents the device's current UI rotation in degrees clockwise
// from natural upright portrait.
type ScreenOrientation int

const (
	OrientPortrait           ScreenOrientation = 0
	OrientLandscapeLeft      ScreenOrientation = 90
	OrientPortraitUpsideDown ScreenOrientation = 180
	OrientLandscapeRight     ScreenOrientation = 270
)

// String returns a human-readable orientation label.
func (o ScreenOrientation) String() string {
	switch NormalizeDegrees(int(o)) {
	case 90:
		return "Landscape Left (90°)"
	case 180:
		return "Portrait Inverted (180°)"
	case 270:
		return "Landscape Right (270°)"
	default:
		return "Portrait (0°)"
	}
}

// IsLandscape reports whether the screen orientation is horizontal (90° or 270°).
func (o ScreenOrientation) IsLandscape() bool {
	d := NormalizeDegrees(int(o))
	return d == 90 || d == 270
}

// RotationMode controls how camera coordinates are rotated to match the screen.
// -1 means Auto; 0, 90, 180, 270 apply a fixed clockwise rotation override.
type RotationMode int

const (
	RotateAuto RotationMode = -1
	Rotate0    RotationMode = 0
	Rotate90   RotationMode = 90
	Rotate180  RotationMode = 180
	Rotate270  RotationMode = 270
)

// OrientationConfig defines screen orientation and user rotation/mirror overrides
// applied to camera tracking.
type OrientationConfig struct {
	Screen      ScreenOrientation `json:"screen"`
	ScreenW     int               `json:"screenW"`
	ScreenH     int               `json:"screenH"`
	Rotation    RotationMode      `json:"rotation"` // -1 Auto, or 0/90/180/270
	MirrorX     bool              `json:"mirrorX"`
	AutoMirror  bool              `json:"autoMirror"` // true = mirror front cam, unmirror back cam
}

// DefaultOrientationConfig returns Auto rotation + Auto mirror.
func DefaultOrientationConfig() OrientationConfig {
	return OrientationConfig{
		Screen:     OrientPortrait,
		Rotation:   RotateAuto,
		MirrorX:    true,
		AutoMirror: true,
	}
}

// NormalizeDegrees snaps any angle in degrees to {0, 90, 180, 270}.
func NormalizeDegrees(deg int) int {
	d := ((deg % 360) + 360) % 360
	switch {
	case d >= 45 && d < 135:
		return 90
	case d >= 135 && d < 225:
		return 180
	case d >= 225 && d < 315:
		return 270
	default:
		return 0
	}
}

// EffectiveRotationDeg resolves the clockwise rotation (0/90/180/270) needed
// to align a raw frame of size (frameW, frameH) with cfg.
//
// In RotateAuto mode:
//   - If the camera frame's aspect already matches the screen's aspect
//     (e.g. modern Android/iOS WebView auto-rotated the stream), returns 0°.
//   - If the camera frame is unrotated sensor-landscape (frameW > frameH) while
//     the screen is portrait (or vice versa), rotates using cfg.Screen so
//     screen-up always aligns with real-world up!
func EffectiveRotationDeg(cfg OrientationConfig, frameW, frameH int) int {
	if cfg.Rotation != RotateAuto {
		return NormalizeDegrees(int(cfg.Rotation))
	}
	if frameW <= 0 || frameH <= 0 {
		return 0
	}
	frameLandscape := frameW > frameH
	screenLandscape := cfg.Screen.IsLandscape()
	if cfg.ScreenW > 0 && cfg.ScreenH > 0 {
		screenLandscape = cfg.ScreenW > cfg.ScreenH
	}
	if frameLandscape == screenLandscape {
		// Stream already matches screen orientation (except 180° inverted).
		if NormalizeDegrees(int(cfg.Screen)) == 180 {
			return 180
		}
		return 0
	}
	// Camera buffer orientation disagrees with screen orientation (common on
	// Android camera HALs returning fixed landscape buffers in portrait mode).
	switch NormalizeDegrees(int(cfg.Screen)) {
	case 0:
		return 270
	case 90:
		return 90
	case 180:
		return 90
	case 270:
		return 270
	default:
		return 0
	}
}

// RotateVec2 rotates a normalized screen-space vector (+X right, +Y down)
// clockwise by deg (0, 90, 180, or 270).
func RotateVec2(x, y float64, deg int) (float64, float64) {
	switch NormalizeDegrees(deg) {
	case 90:
		// 90° clockwise in +X right, +Y down space: (x, y) -> (-y, x)
		return -y, x
	case 180:
		return -x, -y
	case 270:
		// 270° clockwise (90° CCW): (x, y) -> (y, -x)
		return y, -x
	default:
		return x, y
	}
}

// TransformObservation applies rotation (deg) and optional horizontal mirror to
// face coordinates, hand coordinates, and hand velocity vectors.
func TransformObservation(obs Observation, deg int, flipX bool) Observation {
	d := NormalizeDegrees(deg)
	if d != 0 {
		if obs.HasFace {
			obs.FaceX, obs.FaceY = RotateVec2(obs.FaceX, obs.FaceY, d)
		}
		if obs.HasHand {
			obs.HandX, obs.HandY = RotateVec2(obs.HandX, obs.HandY, d)
			obs.HandVX, obs.HandVY = RotateVec2(obs.HandVX, obs.HandVY, d)
			for i := range obs.HandLandmarks {
				obs.HandLandmarks[i].X, obs.HandLandmarks[i].Y = RotateVec2(obs.HandLandmarks[i].X, obs.HandLandmarks[i].Y, d)
			}
		}
	}
	if flipX {
		obs.FaceX = -obs.FaceX
		obs.HandX = -obs.HandX
		obs.HandVX = -obs.HandVX
		for i := range obs.HandLandmarks {
			obs.HandLandmarks[i].X = -obs.HandLandmarks[i].X
		}
	}
	obs.FaceX = clampUnit(obs.FaceX)
	obs.FaceY = clampUnit(obs.FaceY)
	obs.HandX = clampUnit(obs.HandX)
	obs.HandY = clampUnit(obs.HandY)
	obs.AppliedRotation = d
	return obs
}

// FormatRotationMode formats a RotationMode for UI display.
func FormatRotationMode(m RotationMode) string {
	if m == RotateAuto {
		return "Auto"
	}
	return fmt.Sprintf("%d°", NormalizeDegrees(int(m)))
}

func clampUnit(v float64) float64 {
	return math.Max(-1.2, math.Min(1.2, v))
}
