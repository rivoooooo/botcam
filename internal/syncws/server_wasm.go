//go:build js && wasm

package syncws

import "botcam/internal/avatar"

// Server is a no-op stub on Web/WASM targets (browsers act as WebSocket clients).
type Server struct {
	OnMessage func(Message, PeerInfo)
	OnPeers   func([]PeerInfo)
	OnHook    func(agent string, st avatar.AgentState, detail string)
}

func NewServer(port int) *Server { return &Server{} }
func (s *Server) Start() error   { return nil }
func (s *Server) Stop()          {}
func (s *Server) Running() bool  { return false }
func (s *Server) Port() int      { return 8765 }
func (s *Server) PairCode() string {
	return "------"
}
func (s *Server) RotatePairCode() string { return "------" }
func (s *Server) LocalIP() string        { return "127.0.0.1" }
func (s *Server) CompanionURL() string   { return "" }
func (s *Server) WSURL() string          { return "" }
func (s *Server) HookURL() string        { return "http://127.0.0.1:8765/api/hook" }
func (s *Server) Peers() []PeerInfo      { return nil }
func (s *Server) UpdateSnapshot(string, avatar.AgentState, string, string, avatar.BackgroundMode) {
}
func (s *Server) BroadcastAll(Message) {}
