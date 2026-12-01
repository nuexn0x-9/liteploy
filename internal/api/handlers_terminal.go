package api

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/liteploy/liteploy/internal/application"
)

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// handleApplicationTerminal renders the interactive web terminal page for a specific application.
func (s *Server) handleApplicationTerminal(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	app, err := s.appSvc.Get(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	s.renderPage(w, r, "application_terminal.html", map[string]any{
		"App":     app,
		"Session": sessionFromContext(r.Context()),
	})
}

// handleUnifiedTerminal renders a global terminal selector page across all applications.
func (s *Server) handleUnifiedTerminal(w http.ResponseWriter, r *http.Request) {
	apps := s.appSvc.List()
	selectedAppID := r.URL.Query().Get("app_id")
	var selectedApp *application.Application
	if selectedAppID != "" {
		selectedApp, _ = s.appSvc.Get(selectedAppID)
	} else {
		// Prefer first running app with a container, fallback to first app.
		for _, a := range apps {
			if a.Status == application.StatusRunning && a.ContainerID != "" {
				selectedApp = a
				break
			}
		}
		if selectedApp == nil && len(apps) > 0 {
			selectedApp = apps[0]
		}
	}

	s.renderPage(w, r, "terminal.html", map[string]any{
		"Apps":        apps,
		"SelectedApp": selectedApp,
		"Session":     sessionFromContext(r.Context()),
	})
}

// resolveTerminalShell maps a user-selected shell option to a safe allowlisted command.
func resolveTerminalShell(shell string) ([]string, bool) {
	switch strings.ToLower(strings.TrimSpace(shell)) {
	case "", "auto":
		return []string{
			"/bin/sh",
			"-c",
			"if command -v bash >/dev/null 2>&1; then exec bash; elif command -v ash >/dev/null 2>&1; then exec ash; else exec sh; fi",
		}, true
	case "sh":
		return []string{"/bin/sh"}, true
	case "bash":
		return []string{"/bin/bash"}, true
	case "ash":
		return []string{"/bin/ash"}, true
	default:
		return nil, false
	}
}

// isSameOriginWS verifies that the WebSocket Origin header (if sent) matches the request Host.
func isSameOriginWS(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

type terminalControlMsg struct {
	Type string `json:"type"`
	Data string `json:"data,omitempty"`
	Cols uint   `json:"cols,omitempty"`
	Rows uint   `json:"rows,omitempty"`
}

// handleContainerTerminalWS upgrades the HTTP connection to a WebSocket and bridges
// bidirectional TTY I/O between the browser terminal and Docker Exec.
func (s *Server) handleContainerTerminalWS(w http.ResponseWriter, r *http.Request) {
	if !isSameOriginWS(r) {
		http.Error(w, "forbidden cross-origin websocket", http.StatusForbidden)
		return
	}

	id := r.PathValue("id")
	app, err := s.appSvc.Get(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	cmd, ok := resolveTerminalShell(r.URL.Query().Get("shell"))
	if !ok {
		http.Error(w, "invalid shell parameter", http.StatusBadRequest)
		return
	}

	cols := parseBoundedUint(r.URL.Query().Get("cols"), 80, 20, 500)
	rows := parseBoundedUint(r.URL.Query().Get("rows"), 24, 5, 200)

	ws, err := upgradeWebSocket(w, r)
	if err != nil {
		s.logger.Warn("terminal websocket upgrade failed", "app_id", id, "error", err)
		return
	}
	defer ws.Close()

	if s.dockerCli == nil {
		_ = ws.WriteBinary([]byte("\r\n\x1b[31m[terminal] Docker service is unavailable.\x1b[0m\r\n"))
		_ = ws.WriteClose(1011, "docker unavailable")
		return
	}
	if app.ContainerID == "" {
		_ = ws.WriteBinary([]byte("\r\n\x1b[33m[terminal] No container found. Deploy the application first.\x1b[0m\r\n"))
		_ = ws.WriteClose(1008, "no container")
		return
	}

	execCtx, execCancel := context.WithCancel(context.Background())
	defer execCancel()

	session, err := s.dockerCli.ExecContainer(execCtx, app.ContainerID, cmd)
	if err != nil {
		msg := fmt.Sprintf("\r\n\x1b[31m[terminal] Failed to attach to container: %v\x1b[0m\r\n", err)
		_ = ws.WriteBinary([]byte(msg))
		_ = ws.WriteClose(1011, "exec failed")
		return
	}
	defer session.Conn.Close()

	if err := s.dockerCli.ResizeExec(execCtx, session.ExecID, cols, rows); err != nil {
		s.logger.Debug("initial exec resize warning", "app_id", id, "error", err)
	}

	s.logger.Info("terminal session started", "app_id", id, "container", shortSafe(app.ContainerID, 12))

	done := make(chan struct{})
	var closeOnce sync.Once
	shutdown := func() {
		closeOnce.Do(func() {
			execCancel()
			_ = session.Conn.Close()
			_ = ws.Close()
			close(done)
		})
	}

	// Keepalive ping every 25s so proxies/Cloudflare Tunnel keep the WS open while idle.
	go func() {
		ticker := time.NewTicker(25 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if err := ws.WritePing([]byte("ping")); err != nil {
					shutdown()
					return
				}
			}
		}
	}()

	// Container PTY -> WebSocket binary frames.
	go func() {
		defer shutdown()
		buf := make([]byte, 4096)
		for {
			n, err := session.Reader.Read(buf)
			if n > 0 {
				if wErr := ws.WriteBinary(buf[:n]); wErr != nil {
					return
				}
			}
			if err != nil {
				if !errors.Is(err, io.EOF) {
					_ = ws.WriteBinary([]byte(fmt.Sprintf("\r\n\x1b[33m[terminal] Session closed: %v\x1b[0m\r\n", err)))
				} else {
					_ = ws.WriteBinary([]byte("\r\n\x1b[90m[terminal] Shell exited.\x1b[0m\r\n"))
				}
				_ = ws.WriteClose(1000, "shell exited")
				return
			}
		}
	}()

	// WebSocket frames -> Container PTY stdin / resize.
	for {
		opcode, payload, err := ws.ReadFrame()
		if err != nil {
			shutdown()
			return
		}
		switch opcode {
		case wsOpText:
			var msg terminalControlMsg
			if jsonErr := json.Unmarshal(payload, &msg); jsonErr == nil && msg.Type != "" {
				switch msg.Type {
				case "input":
					if msg.Data != "" {
						if _, wErr := session.Conn.Write([]byte(msg.Data)); wErr != nil {
							shutdown()
							return
						}
					}
				case "resize":
					w := clampUint(msg.Cols, 20, 500)
					h := clampUint(msg.Rows, 5, 200)
					_ = s.dockerCli.ResizeExec(execCtx, session.ExecID, w, h)
				}
			} else {
				if _, wErr := session.Conn.Write(payload); wErr != nil {
					shutdown()
					return
				}
			}
		case wsOpBinary:
			if _, wErr := session.Conn.Write(payload); wErr != nil {
				shutdown()
				return
			}
		}
	}
}

func shortSafe(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func parseBoundedUint(raw string, def, min, max uint) uint {
	if raw == "" {
		return def
	}
	v, err := strconv.ParseUint(raw, 10, 32)
	if err != nil {
		return def
	}
	return clampUint(uint(v), min, max)
}

func clampUint(v, min, max uint) uint {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

// --- Minimal RFC 6455 WebSocket implementation (stdlib-only) ---

const (
	wsOpContinuation byte = 0x0
	wsOpText         byte = 0x1
	wsOpBinary       byte = 0x2
	wsOpClose        byte = 0x8
	wsOpPing         byte = 0x9
	wsOpPong         byte = 0xA
)

type wsConn struct {
	conn net.Conn
	br   *bufio.Reader
	mu   sync.Mutex
}

func upgradeWebSocket(w http.ResponseWriter, r *http.Request) (*wsConn, error) {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		http.Error(w, "upgrade required", http.StatusUpgradeRequired)
		return nil, errors.New("missing Upgrade: websocket")
	}
	if !headerContainsToken(r.Header.Get("Connection"), "upgrade") {
		http.Error(w, "bad connection header", http.StatusBadRequest)
		return nil, errors.New("missing Connection: upgrade")
	}
	key := strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key"))
	if key == "" {
		http.Error(w, "missing websocket key", http.StatusBadRequest)
		return nil, errors.New("missing Sec-WebSocket-Key")
	}

	// Clear HTTP server read/write deadlines before hijacking so idle terminals stay open.
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})

	conn, rw, err := rc.Hijack()
	if err != nil {
		http.Error(w, "hijack failed", http.StatusInternalServerError)
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})

	sum := sha1.Sum([]byte(key + wsGUID))
	accept := base64.StdEncoding.EncodeToString(sum[:])

	resp := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + accept + "\r\n\r\n"
	if _, err := rw.WriteString(resp); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := rw.Flush(); err != nil {
		_ = conn.Close()
		return nil, err
	}

	return &wsConn{
		conn: conn,
		br:   rw.Reader,
	}, nil
}

func headerContainsToken(headerVal, token string) bool {
	for _, part := range strings.Split(headerVal, ",") {
		if strings.EqualFold(strings.TrimSpace(part), token) {
			return true
		}
	}
	return false
}

func (c *wsConn) Close() error {
	return c.conn.Close()
}

func (c *wsConn) WriteBinary(data []byte) error {
	return c.writeFrame(wsOpBinary, data)
}

func (c *wsConn) WritePing(data []byte) error {
	return c.writeFrame(wsOpPing, data)
}

func (c *wsConn) WriteClose(code uint16, reason string) error {
	payload := make([]byte, 2+len(reason))
	binary.BigEndian.PutUint16(payload[:2], code)
	copy(payload[2:], reason)
	return c.writeFrame(wsOpClose, payload)
}

func (c *wsConn) writeFrame(opcode byte, data []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	var header [10]byte
	header[0] = 0x80 | opcode // FIN=1

	n := len(data)
	hlen := 2
	switch {
	case n <= 125:
		header[1] = byte(n)
	case n <= 65535:
		header[1] = 126
		binary.BigEndian.PutUint16(header[2:4], uint16(n))
		hlen = 4
	default:
		header[1] = 127
		binary.BigEndian.PutUint64(header[2:10], uint64(n))
		hlen = 10
	}

	if _, err := c.conn.Write(header[:hlen]); err != nil {
		return err
	}
	if n > 0 {
		if _, err := c.conn.Write(data); err != nil {
			return err
		}
	}
	return nil
}

func (c *wsConn) ReadFrame() (byte, []byte, error) {
	var msgOpcode byte
	var fullPayload []byte

	for {
		var hdr [2]byte
		if _, err := io.ReadFull(c.br, hdr[:]); err != nil {
			return 0, nil, err
		}

		fin := (hdr[0] & 0x80) != 0
		opcode := hdr[0] & 0x0F
		masked := (hdr[1] & 0x80) != 0
		length := uint64(hdr[1] & 0x7F)

		switch length {
		case 126:
			var ext [2]byte
			if _, err := io.ReadFull(c.br, ext[:]); err != nil {
				return 0, nil, err
			}
			length = uint64(binary.BigEndian.Uint16(ext[:]))
		case 127:
			var ext [8]byte
			if _, err := io.ReadFull(c.br, ext[:]); err != nil {
				return 0, nil, err
			}
			length = binary.BigEndian.Uint64(ext[:])
		}

		// Guard against oversized payloads (1 MiB max per terminal message).
		if length > 1<<20 {
			_ = c.WriteClose(1009, "message too large")
			return 0, nil, errors.New("websocket frame too large")
		}

		var maskKey [4]byte
		if masked {
			if _, err := io.ReadFull(c.br, maskKey[:]); err != nil {
				return 0, nil, err
			}
		}

		payload := make([]byte, length)
		if length > 0 {
			if _, err := io.ReadFull(c.br, payload); err != nil {
				return 0, nil, err
			}
			if masked {
				for i := range payload {
					payload[i] ^= maskKey[i%4]
				}
			}
		}

		switch opcode {
		case wsOpClose:
			_ = c.WriteClose(1000, "")
			return wsOpClose, nil, io.EOF
		case wsOpPing:
			_ = c.writeFrame(wsOpPong, payload)
			continue
		case wsOpPong:
			continue
		case wsOpText, wsOpBinary:
			msgOpcode = opcode
			fullPayload = append(fullPayload, payload...)
			if fin {
				return msgOpcode, fullPayload, nil
			}
		case wsOpContinuation:
			fullPayload = append(fullPayload, payload...)
			if fin {
				return msgOpcode, fullPayload, nil
			}
		default:
			return 0, nil, fmt.Errorf("unsupported websocket opcode %d", opcode)
		}
	}
}
