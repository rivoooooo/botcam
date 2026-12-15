package syncws

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"net/url"
	"strings"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
)

// ParsePairingQR extracts the desktop host ("ip:port") and 6-digit pairing PIN
// from a scanned BotCam QR code payload.
//
// Supported payloads:
//   - http://192.168.1.10:8765/cam?code=123456
//   - ws://192.168.1.10:8765/ws?code=123456
//   - https://... / wss://...
//   - botcam://pair?host=192.168.1.10:8765&code=123456
//   - {"host":"192.168.1.10:8765","code":"123456"}
//   - 192.168.1.10:8765|123456
func ParsePairingQR(raw string) (host, code string, ok bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", false
	}

	// 1. JSON payload {"host":"...","code":"..."}
	if strings.HasPrefix(s, "{") {
		var obj struct {
			Host string `json:"host"`
			WS   string `json:"ws"`
			URL  string `json:"url"`
			Code string `json:"code"`
			PIN  string `json:"pin"`
		}
		if err := json.Unmarshal([]byte(s), &obj); err == nil {
			h := strings.TrimSpace(obj.Host)
			c := strings.TrimSpace(obj.Code)
			if c == "" {
				c = strings.TrimSpace(obj.PIN)
			}
			if h == "" && obj.WS != "" {
				if ph, pc, pok := ParsePairingQR(obj.WS); pok {
					if c == "" {
						c = pc
					}
					return ph, c, true
				}
			}
			if h == "" && obj.URL != "" {
				if ph, pc, pok := ParsePairingQR(obj.URL); pok {
					if c == "" {
						c = pc
					}
					return ph, c, true
				}
			}
			if h != "" {
				return h, c, true
			}
		}
	}

	// 2. Pipe-delimited "192.168.1.10:8765|123456"
	if strings.Contains(s, "|") && !strings.Contains(s, "://") {
		parts := strings.SplitN(s, "|", 2)
		h := strings.TrimSpace(parts[0])
		c := strings.TrimSpace(parts[1])
		if h != "" && c != "" {
			return h, c, true
		}
	}

	// 3. Standard URL / custom scheme (http, https, ws, wss, botcam)
	candidate := s
	if !strings.Contains(candidate, "://") {
		candidate = "http://" + candidate
	}
	u, err := url.Parse(candidate)
	if err != nil || u.Host == "" {
		return "", "", false
	}
	q := u.Query()
	c := strings.TrimSpace(q.Get("code"))
	if c == "" {
		c = strings.TrimSpace(q.Get("pin"))
	}
	h := u.Host
	if strings.EqualFold(u.Scheme, "botcam") {
		if qh := strings.TrimSpace(q.Get("host")); qh != "" {
			h = qh
		} else if h == "pair" {
			return "", "", false
		}
	}
	if !strings.Contains(h, ":") {
		if strings.EqualFold(u.Scheme, "http") || strings.EqualFold(u.Scheme, "ws") {
			h += ":8765"
		}
	}
	if c == "" {
		// Accept host-only only if it explicitly looks like a BotCam path (/cam or /ws).
		if !strings.HasPrefix(u.Path, "/cam") && !strings.HasPrefix(u.Path, "/ws") {
			return "", "", false
		}
	}
	return h, c, true
}

// DecodeQRImage decodes a QR code directly from an in-memory Go image (pure Go, zero-cgo).
func DecodeQRImage(img image.Image) (string, error) {
	if img == nil {
		return "", errors.New("nil image")
	}
	bmp, err := gozxing.NewBinaryBitmapFromImage(img)
	if err != nil {
		return "", err
	}
	reader := qrcode.NewQRCodeReader()
	res, err := reader.Decode(bmp, map[gozxing.DecodeHintType]interface{}{
		gozxing.DecodeHintType_TRY_HARDER: true,
	})
	if err != nil {
		return "", err
	}
	return res.GetText(), nil
}

// DecodeQRDataURL decodes a QR code from a browser canvas data URL (image/jpeg or image/png).
func DecodeQRDataURL(dataURL string) (string, error) {
	comma := strings.IndexByte(dataURL, ',')
	if comma < 0 || comma+1 >= len(dataURL) {
		return "", errors.New("invalid data URL")
	}
	raw, err := base64.StdEncoding.DecodeString(dataURL[comma+1:])
	if err != nil {
		return "", err
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	return DecodeQRImage(img)
}
