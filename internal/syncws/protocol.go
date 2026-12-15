package syncws

import (
	"strings"

	"botcam/internal/avatar"
	"botcam/internal/vision"
)

// PeerInfo describes a paired client connected to the WebSocket hub.
type PeerInfo struct {
	ID         string `json:"id"`
	DeviceName string `json:"deviceName"`
	Role       string `json:"role"` // "mobile", "desktop", "web-cam"
	RemoteAddr string `json:"remoteAddr,omitempty"`
}

// BallPayload transmits a normalized ball launch across paired devices.
type BallPayload struct {
	X  float64 `json:"x"`
	Y  float64 `json:"y"`
	VX float64 `json:"vx"`
	VY float64 `json:"vy"`
}

// Message is the JSON wire envelope exchanged over WebSocket.
type Message struct {
	Type       string              `json:"type"`
	Agent      string              `json:"agent,omitempty"`
	State      avatar.AgentState   `json:"state,omitempty"`
	Detail     string              `json:"detail,omitempty"`
	PresetID   string              `json:"presetId,omitempty"`
	BgMode     avatar.BackgroundMode `json:"bgMode,omitempty"`
	Action     avatar.ActionName   `json:"action,omitempty"`
	Ball       *BallPayload        `json:"ball,omitempty"`
	Vision     *vision.Observation `json:"vision,omitempty"`
	Peers      []PeerInfo          `json:"peers,omitempty"`
	PairCode   string              `json:"pairCode,omitempty"`
	DeviceName string              `json:"deviceName,omitempty"`
	Role       string              `json:"role,omitempty"`
}

// HookPayload is sent by desktop Agent Hooks (claude, codex, pi, agy) to POST /api/hook.
type HookPayload struct {
	Agent   string `json:"agent"`
	Event   string `json:"event"`
	State   string `json:"state"`
	Tool    string `json:"tool,omitempty"`
	Message string `json:"message,omitempty"`
}

// NormalizeHookState maps raw coding-agent lifecycle events from Claude Code,
// Codex, Pi, and AGY (Antigravity) into a unified avatar.AgentState.
func NormalizeHookState(p HookPayload) (avatar.AgentState, string) {
	if p.State != "" {
		switch strings.ToLower(strings.TrimSpace(p.State)) {
		case "idle":
			return avatar.StateIdle, p.Message
		case "thinking":
			return avatar.StateThinking, p.Message
		case "coding", "tool", "tool_use", "working":
			return avatar.StateCoding, firstNonEmpty(p.Tool, p.Message)
		case "waiting", "permission", "ask", "input":
			return avatar.StateWaiting, firstNonEmpty(p.Message, p.Tool)
		case "success", "done", "complete", "completed":
			return avatar.StateSuccess, p.Message
		case "error", "fail", "failed", "failure":
			return avatar.StateError, p.Message
		case "sleeping", "sleep":
			return avatar.StateSleeping, p.Message
		}
	}

	ev := strings.ToLower(strings.TrimSpace(p.Event))
	switch ev {
	case "userpromptsubmit", "preinvocation", "agent_start", "turn_start":
		return avatar.StateThinking, firstNonEmpty(p.Message, "Thinking...")
	case "pretooluse", "tool_call":
		return avatar.StateCoding, firstNonEmpty(p.Tool, p.Message, "Running tool")
	case "posttooluse", "tool_result", "postinvocation":
		return avatar.StateThinking, firstNonEmpty(p.Tool, p.Message)
	case "permissionrequest", "elicitation", "waiting":
		return avatar.StateWaiting, firstNonEmpty(p.Tool, p.Message, "Needs input")
	case "stop", "agent_settled", "agent_end", "subagentstop":
		return avatar.StateSuccess, firstNonEmpty(p.Message, "Turn complete")
	case "stopfailure", "posttoolusefailure", "interrupt", "error":
		return avatar.StateError, firstNonEmpty(p.Message, p.Tool, "Error occurred")
	case "sessionstart", "session_start":
		return avatar.StateIdle, firstNonEmpty(p.Message, "Session ready")
	case "sessionend", "session_shutdown":
		return avatar.StateSleeping, firstNonEmpty(p.Message, "Session ended")
	default:
		return avatar.StateIdle, p.Message
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
