//go:build !js && !android && !ios

package hooks

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// AgentID identifies a supported coding agent CLI.
type AgentID string

const (
	AgentClaude AgentID = "claude"
	AgentCodex  AgentID = "codex"
	AgentPi     AgentID = "pi"
	AgentAGY    AgentID = "agy"
)

// AgentInfo reports detection & BotCam hook installation state for one agent.
type AgentInfo struct {
	ID         AgentID
	Name       string
	ConfigPath string
	Detected   bool
	Installed  bool
	Events     string
}

const hookMarker = "botcam-hook"

// Supported reports whether local desktop agent hook management is available.
func Supported() bool { return true }

// DetectAll inspects Claude Code, Codex, Pi, and AGY config locations.
func DetectAll() []AgentInfo {
	home, _ := os.UserHomeDir()
	agents := []AgentInfo{
		{
			ID:         AgentClaude,
			Name:       "Claude Code",
			ConfigPath: filepath.Join(home, ".claude", "settings.json"),
			Events:     "SessionStart, UserPromptSubmit, PreToolUse, PostToolUse, PermissionRequest, Stop, StopFailure",
		},
		{
			ID:         AgentCodex,
			Name:       "Codex CLI",
			ConfigPath: filepath.Join(home, ".codex", "hooks.json"),
			Events:     "SessionStart, UserPromptSubmit, PreToolUse, PostToolUse, PermissionRequest, Stop, Interrupt",
		},
		{
			ID:         AgentPi,
			Name:       "Pi Agent",
			ConfigPath: filepath.Join(home, ".pi", "agent", "extensions", "botcam-avatar.ts"),
			Events:     "session_start, agent_start, tool_call, tool_result, agent_settled, session_shutdown",
		},
		{
			ID:         AgentAGY,
			Name:       "Antigravity (AGY)",
			ConfigPath: filepath.Join(home, ".gemini", "config", "hooks.json"),
			Events:     "SessionStart, PreInvocation, PreToolUse, PostToolUse, PostInvocation, Stop",
		},
	}

	for i := range agents {
		a := &agents[i]
		dir := filepath.Dir(a.ConfigPath)
		if a.ID == AgentPi {
			dir = filepath.Join(home, ".pi")
		} else if a.ID == AgentAGY {
			// Detect either ~/.gemini/antigravity-cli or ~/.gemini/config
			if _, err := os.Stat(filepath.Join(home, ".gemini", "antigravity-cli")); err == nil {
				a.Detected = true
			}
		}
		if _, err := os.Stat(dir); err == nil {
			a.Detected = true
		}
		a.Installed = isInstalled(a.ID, a.ConfigPath)
	}
	return agents
}

func isInstalled(id AgentID, path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	switch id {
	case AgentPi:
		return strings.Contains(string(data), hookMarker)
	case AgentAGY:
		return strings.Contains(string(data), `"botcam-avatar"`)
	default:
		return strings.Contains(string(data), hookMarker)
	}
}

// Install safely installs (or updates) the BotCam avatar state hook for id.
// Existing user hooks are preserved and a .botcam.bak backup is written first.
func Install(id AgentID, hookURL string) error {
	if hookURL == "" {
		hookURL = "http://127.0.0.1:8765/api/hook"
	}
	info := findInfo(id)
	if info == nil {
		return fmt.Errorf("unknown agent %q", id)
	}
	if err := os.MkdirAll(filepath.Dir(info.ConfigPath), 0o755); err != nil {
		return err
	}
	backupFile(info.ConfigPath)

	switch id {
	case AgentClaude:
		return installJSONHooks(info.ConfigPath, "claude", hookURL, []string{
			"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse",
			"PostToolUseFailure", "PermissionRequest", "Stop", "StopFailure", "SessionEnd",
		}, true)
	case AgentCodex:
		return installJSONHooks(info.ConfigPath, "codex", hookURL, []string{
			"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse",
			"PermissionRequest", "Stop", "Interrupt",
		}, false)
	case AgentAGY:
		return installAGYHooks(info.ConfigPath, hookURL)
	case AgentPi:
		return installPiExtension(info.ConfigPath, hookURL)
	default:
		return fmt.Errorf("unsupported agent %q", id)
	}
}

// Uninstall cleanly removes only BotCam's managed hook entries for id.
func Uninstall(id AgentID) error {
	info := findInfo(id)
	if info == nil {
		return fmt.Errorf("unknown agent %q", id)
	}
	switch id {
	case AgentPi:
		err := os.Remove(info.ConfigPath)
		if os.IsNotExist(err) {
			return nil
		}
		return err
	case AgentAGY:
		return uninstallAGYHooks(info.ConfigPath)
	case AgentClaude, AgentCodex:
		return uninstallJSONHooks(info.ConfigPath)
	default:
		return nil
	}
}

func findInfo(id AgentID) *AgentInfo {
	for _, a := range DetectAll() {
		if a.ID == id {
			cp := a
			return &cp
		}
	}
	return nil
}

func backupFile(path string) {
	if data, err := os.ReadFile(path); err == nil {
		_ = os.WriteFile(path+".botcam.bak", data, 0o600)
	}
}

func curlCommand(agent, event, hookURL string, printEmptyJSON bool) string {
	body := fmt.Sprintf(`{"agent":"%s","event":"%s"}`, agent, event)
	cmd := fmt.Sprintf(`# %s
(curl -fsS --max-time 1 -X POST -H 'Content-Type: application/json' -d '%s' '%s' >/dev/null 2>&1 || true)`, hookMarker, body, hookURL)
	if printEmptyJSON {
		return fmt.Sprintf(`sh -c "(curl -fsS --max-time 1 -X POST -H 'Content-Type: application/json' -d '%s' '%s' >/dev/null 2>&1 || true); printf '{}'" # %s`, body, hookURL, hookMarker)
	}
	return cmd
}

func installJSONHooks(path, agent, hookURL string, events []string, withMatcher bool) error {
	root := map[string]any{}
	if data, err := os.ReadFile(path); err == nil && len(strings.TrimSpace(string(data))) > 0 {
		if err := json.Unmarshal(data, &root); err != nil {
			return fmt.Errorf("parse %s: %w", path, err)
		}
	}
	hooksMap, ok := root["hooks"].(map[string]any)
	if !ok || hooksMap == nil {
		hooksMap = map[string]any{}
	}

	for _, ev := range events {
		existing := filterOutManaged(asSlice(hooksMap[ev]))
		entry := map[string]any{
			"hooks": []any{
				map[string]any{
					"type":    "command",
					"command": curlCommand(agent, ev, hookURL, false),
					"timeout": 5,
				},
			},
		}
		if withMatcher {
			entry["matcher"] = "*"
		}
		hooksMap[ev] = append(existing, entry)
	}
	root["hooks"] = hooksMap
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(out, '\n'), 0o600)
}

func uninstallJSONHooks(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	root := map[string]any{}
	if err := json.Unmarshal(data, &root); err != nil {
		return err
	}
	hooksMap, ok := root["hooks"].(map[string]any)
	if !ok || hooksMap == nil {
		return nil
	}
	for ev, raw := range hooksMap {
		filtered := filterOutManaged(asSlice(raw))
		if len(filtered) == 0 {
			delete(hooksMap, ev)
		} else {
			hooksMap[ev] = filtered
		}
	}
	root["hooks"] = hooksMap
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(out, '\n'), 0o600)
}

func installAGYHooks(path, hookURL string) error {
	root := map[string]any{}
	if data, err := os.ReadFile(path); err == nil && len(strings.TrimSpace(string(data))) > 0 {
		if err := json.Unmarshal(data, &root); err != nil {
			return fmt.Errorf("parse %s: %w", path, err)
		}
	}
	flat := func(ev string) []any {
		return []any{
			map[string]any{
				"type":    "command",
				"command": curlCommand("agy", ev, hookURL, true),
				"timeout": 5,
			},
		}
	}
	grouped := func(ev string) []any {
		return []any{
			map[string]any{
				"matcher": "*",
				"hooks":   flat(ev),
			},
		}
	}
	root["botcam-avatar"] = map[string]any{
		"enabled":        true,
		"SessionStart":   flat("SessionStart"),
		"PreInvocation":  flat("PreInvocation"),
		"PreToolUse":     grouped("PreToolUse"),
		"PostToolUse":    grouped("PostToolUse"),
		"PostInvocation": flat("PostInvocation"),
		"Stop":           flat("Stop"),
	}
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(out, '\n'), 0o600)
}

func uninstallAGYHooks(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	root := map[string]any{}
	if err := json.Unmarshal(data, &root); err != nil {
		return err
	}
	delete(root, "botcam-avatar")
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(out, '\n'), 0o600)
}

func installPiExtension(path, hookURL string) error {
	src := fmt.Sprintf(`// %s: managed by BotCam — pushes Pi agent lifecycle states to the BotCam avatar.
// @ts-nocheck

const HOOK_URL = %q;

function notify(event, detail = "") {
  try {
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), 800);
    fetch(HOOK_URL, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ agent: "pi", event, message: detail }),
      signal: controller.signal,
    }).catch(() => {}).finally(() => clearTimeout(timer));
  } catch {}
}

export default function (pi) {
  pi.on("session_start", () => notify("session_start", "Pi session started"));
  pi.on("agent_start", () => notify("agent_start", "Pi thinking"));
  pi.on("turn_start", () => notify("turn_start", "Pi reasoning"));
  pi.on("tool_call", (ev) => notify("tool_call", ev?.toolName || "Running tool"));
  pi.on("tool_result", (ev) => notify("tool_result", ev?.toolName || "Tool finished"));
  pi.on("agent_settled", () => notify("agent_settled", "Pi finished"));
  pi.on("agent_end", () => notify("agent_end", "Pi finished"));
  pi.on("session_shutdown", () => notify("session_shutdown", "Pi session ended"));
}
`, hookMarker, hookURL)
	return os.WriteFile(path, []byte(src), 0o644)
}

func asSlice(v any) []any {
	if s, ok := v.([]any); ok {
		return s
	}
	return nil
}

func filterOutManaged(items []any) []any {
	out := make([]any, 0, len(items))
	for _, it := range items {
		b, err := json.Marshal(it)
		if err == nil && strings.Contains(string(b), hookMarker) {
			continue
		}
		out = append(out, it)
	}
	return out
}
