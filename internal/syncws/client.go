package syncws

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// Client connects a phone, browser, or secondary device to a BotCam desktop
// WebSocket server using a LAN address and 6-digit pairing code.
type Client struct {
	mu        sync.Mutex
	conn      *websocket.Conn
	cancel    context.CancelFunc
	connected bool
	status    string

	OnMessage func(Message)
	OnStatus  func(connected bool, status string)
}

// NewClient constructs an idle WebSocket pairing client.
func NewClient(onMsg func(Message), onStatus func(bool, string)) *Client {
	return &Client{
		status:    "Disconnected",
		OnMessage: onMsg,
		OnStatus:  onStatus,
	}
}

// Connect starts connecting (and auto-reconnecting) to rawAddr with pairCode.
// rawAddr may be "192.168.1.10:8765", "ws://192.168.1.10:8765/ws", or an http URL.
func (c *Client) Connect(rawAddr, pairCode, deviceName, role string) {
	c.Disconnect()
	wsURL := normalizeWSURL(rawAddr, pairCode, deviceName, role)
	ctx, cancel := context.WithCancel(context.Background())

	c.mu.Lock()
	c.cancel = cancel
	c.status = "Connecting..."
	c.mu.Unlock()
	c.notify(false, "Connecting to "+wsURL)

	go c.run(ctx, wsURL)
}

// Disconnect closes any active connection and stops reconnect attempts.
func (c *Client) Disconnect() {
	c.mu.Lock()
	if c.cancel != nil {
		c.cancel()
		c.cancel = nil
	}
	if c.conn != nil {
		_ = c.conn.Close(websocket.StatusNormalClosure, "bye")
		c.conn = nil
	}
	c.connected = false
	c.status = "Disconnected"
	c.mu.Unlock()
	c.notify(false, "Disconnected")
}

// Connected reports whether the client currently holds an open WebSocket link.
func (c *Client) Connected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.connected
}

// Send transmits a Message to the paired host if connected.
func (c *Client) Send(msg Message) error {
	c.mu.Lock()
	conn := c.conn
	c.mu.Unlock()
	if conn == nil {
		return nil
	}
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return conn.Write(ctx, websocket.MessageText, data)
}

func (c *Client) run(ctx context.Context, wsURL string) {
	backoff := 1 * time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		dialCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
		conn, _, err := websocket.Dial(dialCtx, wsURL, nil)
		cancel()
		if err != nil {
			c.notify(false, fmt.Sprintf("Retry in %s: %v", backoff, err))
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < 6*time.Second {
				backoff += time.Second
			}
			continue
		}

		backoff = time.Second
		c.mu.Lock()
		c.conn = conn
		c.connected = true
		c.status = "Paired"
		c.mu.Unlock()
		c.notify(true, "Paired with host")

		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				break
			}
			var msg Message
			if json.Unmarshal(data, &msg) == nil && c.OnMessage != nil {
				c.OnMessage(msg)
			}
		}

		_ = conn.Close(websocket.StatusNormalClosure, "")
		c.mu.Lock()
		if c.conn == conn {
			c.conn = nil
		}
		c.connected = false
		c.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		c.notify(false, "Reconnecting...")
		select {
		case <-ctx.Done():
			return
		case <-time.After(1500 * time.Millisecond):
		}
	}
}

func (c *Client) notify(connected bool, status string) {
	if c.OnStatus != nil {
		c.OnStatus(connected, status)
	}
}

func normalizeWSURL(rawAddr, code, device, role string) string {
	s := strings.TrimSpace(rawAddr)
	if s == "" {
		s = "127.0.0.1:8765"
	}
	if strings.HasPrefix(s, "http://") {
		s = "ws://" + strings.TrimPrefix(s, "http://")
	} else if strings.HasPrefix(s, "https://") {
		s = "wss://" + strings.TrimPrefix(s, "https://")
	} else if !strings.HasPrefix(s, "ws://") && !strings.HasPrefix(s, "wss://") {
		s = "ws://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return s
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = "/ws"
	}
	q := u.Query()
	if code != "" {
		q.Set("code", strings.TrimSpace(code))
	}
	if device != "" {
		q.Set("device", device)
	}
	if role != "" {
		q.Set("role", role)
	}
	u.RawQuery = q.Encode()
	return u.String()
}
