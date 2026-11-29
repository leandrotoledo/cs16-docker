package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestFastDLHandler(t *testing.T) {
	tmp := t.TempDir()
	cfgDir := filepath.Join(tmp, "config")
	stageDir := filepath.Join(tmp, "fastdl")
	outside := filepath.Join(tmp, "secret.bsp")

	for _, dir := range []string{
		filepath.Join(cfgDir, "maps"),
		filepath.Join(cfgDir, "addons", "amxmodx", "configs"),
		filepath.Join(stageDir, "maps"),
		filepath.Join(stageDir, "sound", "AQS"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	write := func(p, body string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write(filepath.Join(stageDir, "maps", "fy_iceworld.bsp"), "stage-bsp")
	write(filepath.Join(stageDir, "maps", "fy_iceworld.bsp.bz2"), "stage-bz2")
	write(filepath.Join(stageDir, "maps", "fy_iceworld.res"), "de_vegas.wad\n")
	write(filepath.Join(stageDir, "de_vegas.wad"), "wad-bytes")
	write(filepath.Join(stageDir, "sound", "AQS", "headshot.wav"), "wav-bytes")
	write(filepath.Join(cfgDir, "maps", "fy_iceworld.bsp"), "override-bsp")
	write(filepath.Join(cfgDir, "maps", "custom_lan.bsp"), "custom-bsp")
	write(filepath.Join(cfgDir, "server.cfg"), "rcon_password secret")
	write(filepath.Join(cfgDir, ".env"), "WEB_PASSWORD=secret")
	write(filepath.Join(cfgDir, "addons", "amxmodx", "configs", "users.ini"), "admin")
	write(filepath.Join(cfgDir, "addons", "bad.bsp"), "blocked-addons")
	write(outside, "outside-secret")
	_ = os.Symlink(outside, filepath.Join(cfgDir, "maps", "escape.bsp"))

	h := newFastDLHandler(cfgDir, stageDir)

	// /healthz returns 200 ok\n
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "ok\n" {
		t.Fatalf("/healthz: got %d %q", rec.Code, rec.Body.String())
	}

	// Allowlisted assets + /config precedence over stageDir
	cases := []struct {
		path string
		body string
	}{
		{"/cstrike/maps/fy_iceworld.bsp", "override-bsp"},
		{"/cstrike/maps/fy_iceworld.bsp.bz2", "stage-bz2"},
		{"/cstrike/maps/fy_iceworld.res", "de_vegas.wad\n"},
		{"/cstrike/maps/custom_lan.bsp", "custom-bsp"},
		{"/cstrike/de_vegas.wad", "wad-bytes"},
		{"/cstrike/sound/AQS/headshot.wav", "wav-bytes"},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s: got %d, want 200", tc.path, rec.Code)
			continue
		}
		if rec.Body.String() != tc.body {
			t.Errorf("GET %s: body=%q, want %q", tc.path, rec.Body.String(), tc.body)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=86400" {
			t.Errorf("GET %s: Cache-Control=%q", tc.path, cc)
		}
	}

	// Blocked paths must all return 404
	blocked := []string{
		"/",
		"/api/state",
		"/api/session",
		"/cstrike/",
		"/cstrike/maps/",
		"/cstrike/server.cfg",
		"/cstrike/bots.cfg",
		"/cstrike/.env",
		"/cstrike/addons/amxmodx/configs/users.ini",
		"/cstrike/addons/yapb/data/graph/de_dust2.graph",
		"/cstrike/addons/bad.bsp",
		"/cstrike/maps/escape.bsp",
		"/cstrike/../secret.bsp",
	}
	for _, p := range blocked {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s: got %d, want 404", p, rec.Code)
		}
	}

	// Non-GET/HEAD methods return 404
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/cstrike/maps/custom_lan.bsp", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("POST fastdl: got %d, want 404", rec.Code)
	}
}
