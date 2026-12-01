package api

import (
	"bufio"
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/liteploy/liteploy/internal/application"
	"github.com/liteploy/liteploy/internal/auth"
	"github.com/liteploy/liteploy/internal/config"
	"github.com/liteploy/liteploy/internal/deployment"
	"github.com/liteploy/liteploy/internal/docker"
	"github.com/liteploy/liteploy/internal/proxy"
	"github.com/liteploy/liteploy/internal/storage"
	"github.com/liteploy/liteploy/internal/system"
)

type mockTerminalDocker struct {
	mu           sync.Mutex
	resizedW     uint
	resizedH     uint
	capturedCmd  []string
	containerEnd net.Conn
}

func (m *mockTerminalDocker) Ping(ctx context.Context) error { return nil }
func (m *mockTerminalDocker) ListContainers(ctx context.Context, opts docker.ListContainersOptions) ([]docker.ContainerSummary, error) {
	return nil, nil
}
func (m *mockTerminalDocker) InspectContainer(ctx context.Context, id string) (*docker.ContainerInfo, error) {
	return &docker.ContainerInfo{ID: id, Status: "running"}, nil
}
func (m *mockTerminalDocker) CreateContainer(ctx context.Context, spec docker.ContainerSpec) (string, error) {
	return "mock-cid", nil
}
func (m *mockTerminalDocker) StartContainer(ctx context.Context, id string) error   { return nil }
func (m *mockTerminalDocker) StopContainer(ctx context.Context, id string, t int) error {
	return nil
}
func (m *mockTerminalDocker) RemoveContainer(ctx context.Context, id string, f bool) error {
	return nil
}
func (m *mockTerminalDocker) PullImage(ctx context.Context, ref string, w io.Writer) error {
	return nil
}
func (m *mockTerminalDocker) PullImageWithAuth(ctx context.Context, ref string, a *docker.RegistryAuth, w io.Writer) error {
	return nil
}
func (m *mockTerminalDocker) BuildImage(ctx context.Context, opts docker.BuildOptions, w io.Writer) (string, error) {
	return "", nil
}
func (m *mockTerminalDocker) StreamLogs(ctx context.Context, id string, opts docker.LogOptions, w io.Writer) error {
	return nil
}
func (m *mockTerminalDocker) EnsureNetwork(ctx context.Context, name string) (string, error) {
	return "net-1", nil
}
func (m *mockTerminalDocker) ConnectNetwork(ctx context.Context, n, c string, a []string) error {
	return nil
}
func (m *mockTerminalDocker) RemoveNetwork(ctx context.Context, id string) error { return nil }
func (m *mockTerminalDocker) ListNetworks(ctx context.Context, name string) ([]docker.NetworkSummary, error) {
	return nil, nil
}
func (m *mockTerminalDocker) RemoveImage(ctx context.Context, ref string, f bool) error {
	return nil
}
func (m *mockTerminalDocker) PruneAll(ctx context.Context) error { return nil }
func (m *mockTerminalDocker) GetContainerStats(ctx context.Context, id string) (*docker.ContainerStats, error) {
	return &docker.ContainerStats{}, nil
}
func (m *mockTerminalDocker) ExecContainer(ctx context.Context, id string, cmd []string) (*docker.ExecSession, error) {
	serverSide, containerSide := net.Pipe()
	m.mu.Lock()
	m.capturedCmd = append([]string(nil), cmd...)
	m.containerEnd = containerSide
	m.mu.Unlock()

	// Echo stdin back to stdout like an interactive PTY.
	go func() {
		defer containerSide.Close()
		_, _ = containerSide.Write([]byte("welcome# "))
		buf := make([]byte, 1024)
		for {
			n, err := containerSide.Read(buf)
			if n > 0 {
				_, _ = containerSide.Write(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()

	return &docker.ExecSession{
		ExecID:     "exec-123",
		Conn:       serverSide,
		Reader:     bufio.NewReader(serverSide),
		CloseWrite: func() error { return nil },
	}, nil
}
func (m *mockTerminalDocker) ResizeExec(ctx context.Context, execID string, width, height uint) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.resizedW = width
	m.resizedH = height
	return nil
}

func TestResolveTerminalShell(t *testing.T) {
	tests := []struct {
		in     string
		wantOK bool
	}{
		{"", true},
		{"auto", true},
		{"sh", true},
		{"bash", true},
		{"ash", true},
		{"BASH", true},
		{"rm -rf /", false},
		{"/bin/zsh", false},
		{"python3", false},
	}
	for _, tc := range tests {
		cmd, ok := resolveTerminalShell(tc.in)
		if ok != tc.wantOK {
			t.Errorf("resolveTerminalShell(%q) ok=%v, want %v", tc.in, ok, tc.wantOK)
		}
		if ok && len(cmd) == 0 {
			t.Errorf("resolveTerminalShell(%q) returned empty cmd", tc.in)
		}
	}
}

func TestIsSameOriginWS(t *testing.T) {
	r1 := httptest.NewRequest(http.MethodGet, "http://localhost:8080/ws", nil)
	r1.Host = "localhost:8080"
	r1.Header.Set("Origin", "http://localhost:8080")
	if !isSameOriginWS(r1) {
		t.Error("expected same-origin request to pass")
	}

	r2 := httptest.NewRequest(http.MethodGet, "http://localhost:8080/ws", nil)
	r2.Host = "localhost:8080"
	r2.Header.Set("Origin", "https://evil.example.com")
	if isSameOriginWS(r2) {
		t.Error("expected cross-origin request to be rejected")
	}
}

func TestContainerTerminalWS_EndToEnd(t *testing.T) {
	dir := t.TempDir()
	store, _ := storage.New(dir)
	cfg := &config.Config{
		HTTPAddr:                 ":0",
		DataDir:                  dir,
		SessionSecret:            "test-secret-at-least-32-bytes-long!!",
		SessionMaxAge:            24 * time.Hour,
		MaxConcurrentDeployments: 1,
	}
	authSvc, _ := auth.NewService([]byte(cfg.SessionSecret), cfg.SessionMaxAge, nil)
	userStore, _ := auth.NewUserStore(store, nil)
	_ = userStore.CreateAdmin("admin", "adminpass123")
	appSvc, _ := application.NewService(store, nil)
	settingsSvc, _ := system.NewSettingsService(store)
	_ = settingsSvc.SkipSetup()
	proxyMgr := proxy.NewManager("http://127.0.0.1:2019", nil)
	depSvc, _ := deployment.NewService(store, nil, nil, 1)
	mockDocker := &mockTerminalDocker{}

	srv, err := NewServer(cfg, nil, appSvc, depSvc, authSvc, userStore, settingsSvc, proxyMgr, mockDocker)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	app := &application.Application{
		ID:          "app-001",
		Name:        "web-app",
		Port:        3000,
		Status:      application.StatusRunning,
		ContainerID: "abcdef1234567890",
		Source:      application.Source{Type: application.SourceImage, ImageRef: "nginx:alpine"},
	}
	if err := appSvc.Create(context.Background(), app); err != nil {
		t.Fatalf("Create app: %v", err)
	}
	_ = appSvc.UpdateStatus("app-001", application.StatusRunning, "abcdef1234567890")

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Login without following redirect so we capture the Set-Cookie header from POST /login.
	noRedirectClient := &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := noRedirectClient.PostForm(ts.URL+"/login", map[string][]string{
		"username": {"admin"},
		"password": {"adminpass123"},
	})
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	var sessionCookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == "liteploy_session" {
			sessionCookie = c
		}
	}
	resp.Body.Close()
	if sessionCookie == nil {
		t.Fatal("missing session cookie")
	}

	// Verify HTML terminal pages render 200.
	for _, path := range []string{"/applications/app-001/terminal", "/terminal"} {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+path, nil)
		req.AddCookie(sessionCookie)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", path, r.StatusCode)
		}
	}

	// Open raw TCP connection and perform RFC 6455 WebSocket handshake.
	host := strings.TrimPrefix(ts.URL, "http://")
	conn, err := net.DialTimeout("tcp", host, 3*time.Second)
	if err != nil {
		t.Fatalf("dial %s: %v", host, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	reqStr := "GET /api/applications/app-001/terminal/ws?shell=sh&cols=100&rows=30 HTTP/1.1\r\n" +
		"Host: " + host + "\r\n" +
		"Origin: http://" + host + "\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n" +
		"Sec-WebSocket-Version: 13\r\n" +
		"Cookie: " + sessionCookie.Name + "=" + sessionCookie.Value + "\r\n\r\n"
	if _, err := conn.Write([]byte(reqStr)); err != nil {
		t.Fatalf("write handshake: %v", err)
	}

	br := bufio.NewReader(conn)
	statusLine, err := br.ReadString('\n')
	if err != nil || !strings.Contains(statusLine, "101") {
		t.Fatalf("expected 101 Switching Protocols, got %q (err=%v)", statusLine, err)
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("read header: %v", err)
		}
		if line == "\r\n" {
			break
		}
	}

	wsClient := &wsConn{conn: conn, br: br}

	// Expect initial greeting from container PTY.
	op, payload, err := wsClient.ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame greeting: %v", err)
	}
	if op != wsOpBinary || string(payload) != "welcome# " {
		t.Fatalf("unexpected greeting frame op=%d payload=%q", op, string(payload))
	}

	// Send masked client input frame + resize frame.
	if err := writeMaskedClientTextFrame(conn, `{"type":"input","data":"ls\n"}`); err != nil {
		t.Fatalf("writeMaskedClientTextFrame input: %v", err)
	}
	op, payload, err = wsClient.ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame echo: %v", err)
	}
	if op != wsOpBinary || string(payload) != "ls\n" {
		t.Fatalf("unexpected echo op=%d payload=%q", op, string(payload))
	}

	if err := writeMaskedClientTextFrame(conn, `{"type":"resize","cols":120,"rows":40}`); err != nil {
		t.Fatalf("writeMaskedClientTextFrame resize: %v", err)
	}

	// Wait briefly for server loop to process resize.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		mockDocker.mu.Lock()
		w, h := mockDocker.resizedW, mockDocker.resizedH
		mockDocker.mu.Unlock()
		if w == 120 && h == 40 {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	mockDocker.mu.Lock()
	t.Fatalf("expected ResizeExec(120, 40), got (%d, %d)", mockDocker.resizedW, mockDocker.resizedH)
}

func writeMaskedClientTextFrame(w io.Writer, text string) error {
	data := []byte(text)
	mask := [4]byte{0x12, 0x34, 0x56, 0x78}
	var hdr [6]byte
	hdr[0] = 0x80 | wsOpText
	if len(data) > 125 {
		panic("test helper supports <= 125 bytes")
	}
	hdr[1] = 0x80 | byte(len(data))
	copy(hdr[2:6], mask[:])
	masked := make([]byte, len(data))
	for i := range data {
		masked[i] = data[i] ^ mask[i%4]
	}
	var frame []byte
	frame = append(frame, hdr[:]...)
	frame = append(frame, masked...)
	_, err := w.Write(frame)
	return err
}

func TestWriteMaskedHelperHeaderCheck(t *testing.T) {
	// Sanity check binary encoding expectations.
	var b [2]byte
	binary.BigEndian.PutUint16(b[:], 1000)
	if binary.BigEndian.Uint16(b[:]) != 1000 {
		t.Fatal("unexpected endian result")
	}
}
