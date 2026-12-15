//go:build js || android || ios

package hooks

import "errors"

type AgentID string

const (
	AgentClaude AgentID = "claude"
	AgentCodex  AgentID = "codex"
	AgentPi     AgentID = "pi"
	AgentAGY    AgentID = "agy"
)

type AgentInfo struct {
	ID         AgentID
	Name       string
	ConfigPath string
	Detected   bool
	Installed  bool
	Events     string
}

func Supported() bool { return false }

func DetectAll() []AgentInfo { return nil }

func Install(AgentID, string) error {
	return errors.New("agent hooks are configured on the desktop host")
}

func Uninstall(AgentID) error {
	return errors.New("agent hooks are configured on the desktop host")
}
