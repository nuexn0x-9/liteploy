package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/liteploy/liteploy/internal/application"
	"github.com/liteploy/liteploy/internal/auth"
	"github.com/liteploy/liteploy/internal/config"
	"github.com/liteploy/liteploy/internal/deployment"
	"github.com/liteploy/liteploy/internal/proxy"
	"github.com/liteploy/liteploy/internal/storage"
	"github.com/liteploy/liteploy/internal/system"
)

func TestTemplates_ParseAndRenderAllPages(t *testing.T) {
	s := &Server{}
	tmpl, err := s.loadTemplates()
	if err != nil {
		t.Fatalf("failed to load embedded templates: %v", err)
	}

	mockApp := &application.Application{
		ID:          "app-mock-001",
		Name:        "mock-service",
		ProjectID:   "proj-mock",
		ServiceType: application.ServiceTypeAPI,
		Status:      application.StatusRunning,
		Port:        8080,
		Source: application.Source{
			Type:        application.SourceGit,
			GitURL:      "https://github.com/example/repo",
			GitBranch:   "main",
			ServicePath: "apps/api",
		},
		Domains:   []string{"api.example.com"},
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}

	mockDep := &deployment.Deployment{
		ID:          "dep-001",
		AppID:       mockApp.ID,
		Status:      deployment.StatusSuccess,
		Stage:       "completed",
		TriggeredBy: "manual",
		CommitSHA:   "abc1234",
		Duration:    4.5,
		CreatedAt:   time.Now(),
	}

	testCases := []struct {
		page string
		data map[string]any
	}{
		{
			page: "dashboard.html",
			data: map[string]any{
				"Title":             "Dashboard",
				"ServerIP":          "192.168.1.10",
				"Apps":              []*application.Application{mockApp},
				"Deployments":       []*deployment.Deployment{mockDep},
				"AppCount":          1,
				"DepCount":          1,
				"DomainCount":       1,
				"Stats":             system.SystemStats{MemoryPercent: 25, CPUPercent: 12, DiskPercent: 40, ContainersPercent: 15, ContainersRunning: 2, ContainersTotal: 3},
				"CaddyRunning":      true,
				"PrimaryDomain":     "example.com",
				"QuickAction":       "create",
			},
		},
		{
			page: "applications.html",
			data: map[string]any{
				"Title":        "Applications",
				"ServerIP":     "192.168.1.10",
				"Applications": []*application.Application{mockApp},
			},
		},
		{
			page: "application_new.html",
			data: map[string]any{
				"Title":    "New Application",
				"ServerIP": "192.168.1.10",
			},
		},
		{
			page: "application_detail.html",
			data: map[string]any{
				"Title":       mockApp.Name,
				"ServerIP":    "192.168.1.10",
				"App":         mockApp,
				"Deployments": []*deployment.Deployment{mockDep},
				"Project":     &application.Project{ID: "proj-mock", Name: "Demo Project"},
			},
		},
		{
			page: "application_logs.html",
			data: map[string]any{
				"Title":    "Logs",
				"ServerIP": "192.168.1.10",
				"App":      mockApp,
			},
		},
		{
			page: "application_terminal.html",
			data: map[string]any{
				"Title":    "Terminal",
				"ServerIP": "192.168.1.10",
				"App":      mockApp,
			},
		},
		{
			page: "terminal.html",
			data: map[string]any{
				"Title":       "Container Terminal",
				"ServerIP":    "192.168.1.10",
				"Apps":        []*application.Application{mockApp},
				"SelectedApp": mockApp,
			},
		},
		{
			page: "deployments.html",
			data: map[string]any{
				"Title":        "Deployments",
				"ServerIP":     "192.168.1.10",
				"Deployments":  []*deployment.Deployment{mockDep},
				"AppNames":     map[string]string{mockApp.ID: mockApp.Name},
				"Applications": []*application.Application{mockApp},
			},
		},
		{
			page: "deployment_detail.html",
			data: map[string]any{
				"Title":      "Deployment #" + mockDep.ID,
				"ServerIP":   "192.168.1.10",
				"App":        mockApp,
				"Deployment": mockDep,
				"BuildLog":   "2026-09-09 Step 1/5 Build OK\n",
			},
		},
		{
			page: "domains.html",
			data: map[string]any{
				"Title":         "Domains",
				"ServerIP":      "192.168.1.10",
				"PrimaryDomain": "example.com",
				"Applications":  []*application.Application{mockApp},
			},
		},
		{
			page: "logs.html",
			data: map[string]any{
				"Title":        "System Logs",
				"ServerIP":     "192.168.1.10",
				"Applications": []*application.Application{mockApp},
			},
		},
		{
			page: "settings.html",
			data: map[string]any{
				"Title":    "Settings",
				"ServerIP": "192.168.1.10",
				"Settings": &system.SystemSettings{ServerIP: "192.168.1.10", PrimaryDomain: "example.com"},
				"Version":  system.Version,
			},
		},
		{
			page: "setup.html",
			data: map[string]any{
				"Title": "Initial Setup",
			},
		},
		{
			page: "setup_domain.html",
			data: map[string]any{
				"Title":    "Setup Domain",
				"ServerIP": "192.168.1.10",
			},
		},
		{
			page: "login.html",
			data: map[string]any{
				"Title": "Login",
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.page, func(t *testing.T) {
			var buf bytes.Buffer
			err := tmpl.ExecuteTemplate(&buf, tc.page, tc.data)
			if err != nil {
				t.Fatalf("failed to render template %s: %v", tc.page, err)
			}
			if buf.Len() == 0 {
				t.Errorf("rendered template %s is empty", tc.page)
			}
		})
	}
}

func TestServer_HealthEndpoints(t *testing.T) {
	cfg := &config.Config{
		HTTPAddr: ":8080",
		DataDir:  t.TempDir(),
	}

	s := &Server{
		cfg: cfg,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", s.handleHealth)
	mux.HandleFunc("GET /ready", s.handleReady)

	// Test /health
	req := httptest.NewRequest("GET", "/health", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /health, got %d", rec.Code)
	}
	var healthResp map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &healthResp); err != nil {
		t.Fatalf("failed to decode health response: %v", err)
	}
	if healthResp["status"] != "ok" {
		t.Fatalf("expected status ok, got %q", healthResp["status"])
	}
	if healthResp["version"] != system.Version {
		t.Fatalf("expected version %s, got %s", system.Version, healthResp["version"])
	}

	// Test /ready
	reqReady := httptest.NewRequest("GET", "/ready", nil)
	recReady := httptest.NewRecorder()
	mux.ServeHTTP(recReady, reqReady)

	if recReady.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /ready, got %d", recReady.Code)
	}
}

func newAuthedTestServer(t *testing.T) (*Server, []*http.Cookie, string) {
	t.Helper()
	dir := t.TempDir()
	store, err := storage.New(dir)
	if err != nil {
		t.Fatalf("storage.New: %v", err)
	}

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

	srv, err := NewServer(cfg, nil, appSvc, depSvc, authSvc, userStore, settingsSvc, proxyMgr, nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	// Login to obtain valid session + CSRF cookies.
	form := url.Values{"username": {"admin"}, "password": {"adminpass123"}}
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	cookies := rec.Result().Cookies()
	var csrf string
	for _, c := range cookies {
		if c.Name == "liteploy_csrf" {
			csrf = c.Value
		}
	}
	if csrf == "" {
		t.Fatal("failed to obtain CSRF cookie on login")
	}

	return srv, cookies, csrf
}

func TestApplicationDetail_SaveConfigVolumesAndEnvPreservation(t *testing.T) {
	srv, cookies, csrf := newAuthedTestServer(t)

	app := &application.Application{
		ID:          "app-001",
		Name:        "my-web",
		Port:        3000,
		ServiceType: application.ServiceTypeWeb,
		Source: application.Source{
			Type:         application.SourceGit,
			GitURL:       "https://github.com/example/repo.git",
			GitBranch:    "main",
			ServicePath:  "apps/web",
			BuildContext: ".",
		},
		Volumes: []application.Volume{
			{HostPath: "/var/data/app", ContainerPath: "/app/data"},
		},
	}
	if err := srv.appSvc.Create(context.Background(), app); err != nil {
		t.Fatalf("Create app: %v", err)
	}
	if err := srv.appSvc.SetEnv("app-001", map[string]string{"OLD_KEY": "old_val"}); err != nil {
		t.Fatalf("SetEnv: %v", err)
	}

	// 1. Save General Configuration (including StartCommand): must stay authenticated and NOT wipe Volumes.
	cfgForm := url.Values{
		"_csrf":           {csrf},
		"name":            {"my-web-renamed"},
		"service_type":    {"api"},
		"port":            {"4000"},
		"start_command":   {"npm run start:prod"},
		"git_url":         {"https://github.com/example/repo.git"},
		"git_branch":      {"main"},
		"dockerfile_path": {"Dockerfile"},
		"service_path":    {"apps/web"},
		"build_context":   {"."},
		"git_auth_type":   {"none"},
		"memory_mb":       {"256"},
	}
	req := httptest.NewRequest(http.MethodPost, "/applications/app-001", strings.NewReader(cfgForm.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/applications/app-001?msg=config_updated" {
		t.Fatalf("config update redirect = %d %q, want 302 /applications/app-001?msg=config_updated", rec.Code, rec.Header().Get("Location"))
	}

	updated, _ := srv.appSvc.Get("app-001")
	if updated.StartCommand != "npm run start:prod" {
		t.Fatalf("expected StartCommand = %q, got %q", "npm run start:prod", updated.StartCommand)
	}
	if len(updated.Volumes) != 1 || updated.Volumes[0].HostPath != "/var/data/app" {
		t.Fatalf("expected volumes to be preserved after saving config, got %+v", updated.Volumes)
	}

	// 2. Save Volumes via /volumes: must NOT wipe ServicePath or BuildContext.
	volForm := url.Values{
		"_csrf":           {csrf},
		"vol_host[]":      {"/var/data/app", "/var/log/app"},
		"vol_container[]": {"/app/data", "/app/logs"},
	}
	reqVol := httptest.NewRequest(http.MethodPost, "/applications/app-001/volumes", strings.NewReader(volForm.Encode()))
	reqVol.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, c := range cookies {
		reqVol.AddCookie(c)
	}
	recVol := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recVol, reqVol)

	if recVol.Code != http.StatusFound || recVol.Header().Get("Location") != "/applications/app-001?msg=volumes_saved" {
		t.Fatalf("volumes update redirect = %d %q, want 302 /applications/app-001?msg=volumes_saved", recVol.Code, recVol.Header().Get("Location"))
	}

	updated, _ = srv.appSvc.Get("app-001")
	if len(updated.Volumes) != 2 {
		t.Fatalf("expected 2 volumes, got %d", len(updated.Volumes))
	}
	if updated.Source.ServicePath != "apps/web" || updated.Source.BuildContext != "." {
		t.Fatalf("saving volumes wiped monorepo fields: %+v", updated.Source)
	}

	// 3. Save Env in KV mode even if raw_env is non-empty: env_mode=kv must take precedence.
	envForm := url.Values{
		"_csrf":     {csrf},
		"env_mode":  {"kv"},
		"env_key[]": {"NEW_KEY"},
		"env_val[]": {"new_val"},
		"raw_env":   {"OLD_KEY=old_val"},
	}
	reqEnv := httptest.NewRequest(http.MethodPost, "/applications/app-001/env", strings.NewReader(envForm.Encode()))
	reqEnv.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, c := range cookies {
		reqEnv.AddCookie(c)
	}
	recEnv := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recEnv, reqEnv)

	if recEnv.Code != http.StatusFound || recEnv.Header().Get("Location") != "/applications/app-001?msg=env_saved" {
		t.Fatalf("env update redirect = %d %q", recEnv.Code, recEnv.Header().Get("Location"))
	}

	env, _ := srv.appSvc.GetEnv("app-001")
	if env["NEW_KEY"] != "new_val" || env["OLD_KEY"] != "" {
		t.Fatalf("expected KV mode to replace env, got %+v", env)
	}

	// 4. Unauthenticated HTMX stats request must return 401 + HX-Redirect instead of swapping login HTML.
	reqHTMX := httptest.NewRequest(http.MethodGet, "/applications/app-001/stats", nil)
	reqHTMX.Header.Set("HX-Request", "true")
	recHTMX := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recHTMX, reqHTMX)
	if recHTMX.Code != http.StatusUnauthorized || !strings.HasPrefix(recHTMX.Header().Get("HX-Redirect"), "/login") {
		t.Fatalf("expected 401 with HX-Redirect=/login..., got %d %q", recHTMX.Code, recHTMX.Header().Get("HX-Redirect"))
	}
}

func TestAPI_CreateAndPatchApplicationStartCommand(t *testing.T) {
	srv, cookies, _ := newAuthedTestServer(t)

	// 1. Create app via POST /api/applications with start_command.
	createBody := `{"name":"api-cmd-app","port":8000,"start_command":"uvicorn main:app --port 8000","source":{"type":"image","image_ref":"python:3.12-slim"}}`
	req := httptest.NewRequest(http.MethodPost, "/api/applications", strings.NewReader(createBody))
	req.Header.Set("Content-Type", "application/json")
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/applications = %d (%s), want 201", rec.Code, rec.Body.String())
	}
	var created application.Application
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created app: %v", err)
	}
	if created.StartCommand != "uvicorn main:app --port 8000" {
		t.Fatalf("created StartCommand = %q, want %q", created.StartCommand, "uvicorn main:app --port 8000")
	}

	// 2. Partial PATCH /api/applications/{id} to change start_command only.
	patchBody := `{"start_command":"npx prisma migrate deploy && node server.js"}`
	reqPatch := httptest.NewRequest(http.MethodPatch, "/api/applications/"+created.ID, strings.NewReader(patchBody))
	reqPatch.Header.Set("Content-Type", "application/json")
	for _, c := range cookies {
		reqPatch.AddCookie(c)
	}
	recPatch := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recPatch, reqPatch)

	if recPatch.Code != http.StatusOK {
		t.Fatalf("PATCH /api/applications/%s = %d (%s), want 200", created.ID, recPatch.Code, recPatch.Body.String())
	}
	var patched application.Application
	if err := json.Unmarshal(recPatch.Body.Bytes(), &patched); err != nil {
		t.Fatalf("decode patched app: %v", err)
	}
	if patched.StartCommand != "npx prisma migrate deploy && node server.js" {
		t.Fatalf("patched StartCommand = %q", patched.StartCommand)
	}
	if patched.Name != "api-cmd-app" || patched.Port != 8000 {
		t.Fatalf("PATCH unintentionally modified name/port: %+v", patched)
	}

	// 3. Invalid unclosed quote in start_command returns 400.
	badPatch := httptest.NewRequest(http.MethodPatch, "/api/applications/"+created.ID, strings.NewReader(`{"start_command":"node \"app.js"}`))
	badPatch.Header.Set("Content-Type", "application/json")
	for _, c := range cookies {
		badPatch.AddCookie(c)
	}
	recBad := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recBad, badPatch)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid start_command, got %d", recBad.Code)
	}

	// 4. Clearing start_command via PATCH "".
	clearPatch := httptest.NewRequest(http.MethodPatch, "/api/applications/"+created.ID, strings.NewReader(`{"start_command":""}`))
	clearPatch.Header.Set("Content-Type", "application/json")
	for _, c := range cookies {
		clearPatch.AddCookie(c)
	}
	recClear := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recClear, clearPatch)
	if recClear.Code != http.StatusOK {
		t.Fatalf("expected 200 clearing start_command, got %d", recClear.Code)
	}
	got, _ := srv.appSvc.Get(created.ID)
	if got.StartCommand != "" {
		t.Fatalf("expected empty StartCommand after clear, got %q", got.StartCommand)
	}
}
