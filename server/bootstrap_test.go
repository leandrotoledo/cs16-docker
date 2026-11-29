package main

import (
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveWebPassword(t *testing.T) {
	t.Setenv("WEB_PASSWORD", "")
	t.Setenv("WEB_PASSWORD_FILE", "")

	// Loopback with no password -> allowed, passwordless
	pw, err := resolveWebPassword("127.0.0.1")
	if err != nil || pw != "" {
		t.Fatalf("loopback without password: got (%q, %v), want (\"\", nil)", pw, err)
	}
	if !NewAuth("").Valid(&http.Request{}) {
		t.Fatal("passwordless Auth should treat requests as valid")
	}

	// Non-loopback without password -> refused
	if _, err := resolveWebPassword("192.168.1.50"); err == nil {
		t.Fatal("expected error for non-loopback WEB_BIND without WEB_PASSWORD")
	}

	// Short password -> refused even on loopback
	t.Setenv("WEB_PASSWORD", "short")
	if _, err := resolveWebPassword("127.0.0.1"); err == nil {
		t.Fatal("expected error for short WEB_PASSWORD")
	}

	// Valid password -> accepted on LAN IP
	t.Setenv("WEB_PASSWORD", "lanparty2004")
	pw, err = resolveWebPassword("192.168.1.50")
	if err != nil || pw != "lanparty2004" {
		t.Fatalf("valid password: got (%q, %v)", pw, err)
	}
}

func TestOpenStoreDefaultsStopped(t *testing.T) {
	st, err := OpenStore(t.TempDir(), Settings{Name: "Test", Map: "de_dust2", MaxPlayers: 10, Port: 27015})
	if err != nil {
		t.Fatal(err)
	}
	if st.Get().Running {
		t.Fatal("first boot should default Running=false so Start Dedicated Server dialog is authoritative")
	}
}

func TestWriteAutoexecAndAMXXAdmins(t *testing.T) {
	dir := t.TempDir()
	if err := writeAutoexec(dir, Settings{Name: "My \"LAN\"\nServer", Network: "lan"}, "rconpw", "", "http://10.0.0.1:8080/cstrike/"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "autoexec.cfg"))
	if err != nil {
		t.Fatal(err)
	}
	txt := string(raw)
	if !strings.Contains(txt, `hostname "My \"LAN\"Server"`) {
		t.Fatalf("hostname not escaped properly:\n%s", txt)
	}

	users := filepath.Join(dir, "users.ini")
	if err := os.WriteFile(users, []byte("; header\n\"existing\" \"\" \"a\" \"ce\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := syncAMXXAdmins(users, "STEAM_0:1:123 , STEAM_0:0:456", "192.168.1.5", "abc"); err != nil {
		t.Fatal(err)
	}
	first, _ := os.ReadFile(users)
	if !strings.Contains(string(first), `"STEAM_0:1:123" "" "abc" "ce"`) || !strings.Contains(string(first), `"192.168.1.5" "" "abc" "de"`) {
		t.Fatalf("unexpected users.ini:\n%s", first)
	}
	// Idempotent second run
	if err := syncAMXXAdmins(users, "STEAM_0:1:123, STEAM_0:0:456", "192.168.1.5", "abc"); err != nil {
		t.Fatal(err)
	}
	second, _ := os.ReadFile(users)
	if string(second) != string(first) {
		t.Fatalf("syncAMXXAdmins not idempotent:\n--- first ---\n%s\n--- second ---\n%s", first, second)
	}
}

func TestRunHealthcheck(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "stopped")
	os.WriteFile(marker, nil, 0o644)
	if code := runHealthcheck(1, marker); code != 0 {
		t.Fatalf("stopped marker should return 0, got %d", code)
	}
	os.Remove(marker)

	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	go func() {
		buf := make([]byte, 512)
		if _, addr, err := pc.ReadFrom(buf); err == nil {
			_, _ = pc.WriteTo([]byte("\xff\xff\xff\xffI\x30test\x00"), addr)
		}
	}()
	port := pc.LocalAddr().(*net.UDPAddr).Port
	if code := runHealthcheck(port, marker); code != 0 {
		t.Fatalf("live UDP A2S_INFO should return 0, got %d", code)
	}
}

func TestSyncYaPBDataAndFastDLIsolation(t *testing.T) {
	tmp := t.TempDir()
	cstrike := filepath.Join(tmp, "cstrike")
	dataDir := filepath.Join(tmp, "data")

	stockGraphDir := filepath.Join(cstrike, "addons", "yapb", "data", "graph")
	if err := os.MkdirAll(stockGraphDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stockGraphDir, "de_dust2.graph"), []byte("stock-dust2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stockGraphDir, "fy_iceworld.graph"), []byte("stock-ice"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Pre-populate /data/yapb/data/graph with a custom map graph and a user-customized fy_iceworld.graph.
	persistedGraphDir := filepath.Join(dataDir, "yapb", "data", "graph")
	if err := os.MkdirAll(persistedGraphDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(persistedGraphDir, "aim_texture.graph"), []byte("analyzed-aim"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(persistedGraphDir, "fy_iceworld.graph"), []byte("cached-ice"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := syncYaPBData(cstrike, dataDir); err != nil {
		t.Fatal(err)
	}

	// cstrike/addons/yapb/data must now be a symlink pointing to /data/yapb/data.
	linkPath := filepath.Join(cstrike, "addons", "yapb", "data")
	fi, err := os.Lstat(linkPath)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected %s to be a symlink, got info=%v err=%v", linkPath, fi, err)
	}

	// Stock de_dust2 seeded, while existing fy_iceworld and aim_texture are preserved untouched.
	for name, want := range map[string]string{
		"de_dust2.graph":    "stock-dust2",
		"fy_iceworld.graph": "cached-ice",
		"aim_texture.graph": "analyzed-aim",
	} {
		b, err := os.ReadFile(filepath.Join(linkPath, "graph", name))
		if err != nil || string(b) != want {
			t.Fatalf("%s: got (%q, %v), want %q", name, string(b), err, want)
		}
	}

	// Idempotent second run when already symlinked.
	if err := syncYaPBData(cstrike, dataDir); err != nil {
		t.Fatalf("second syncYaPBData failed: %v", err)
	}

	// FastDL must reject both addons/yapb/... and .graph files anywhere.
	for _, blocked := range []string{
		"addons/yapb/data/graph/de_dust2.graph",
		"maps/de_dust2.graph",
		"bots.cfg",
	} {
		if isFastDLAsset(blocked) {
			t.Errorf("isFastDLAsset(%q) = true, want false", blocked)
		}
	}
}

func TestWriteBotsCfg(t *testing.T) {
	dir := t.TempDir()

	// Disabled -> yb_quota "0" only
	if err := writeBotsCfg(dir, Settings{BotsEnabled: false, BotQuota: 8, BotQuotaMode: "fill", BotDifficulty: 2}); err != nil {
		t.Fatal(err)
	}
	offRaw, err := os.ReadFile(filepath.Join(dir, "bots.cfg"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(offRaw), `yb_quota "0"`) || strings.Contains(string(offRaw), `yb_quota "8"`) {
		t.Fatalf("unexpected disabled bots.cfg:\n%s", offRaw)
	}

	// Enabled fill mode with wait-for-player
	if err := writeBotsCfg(dir, Settings{
		BotsEnabled: true, BotQuotaMode: "fill", BotQuota: 8, BotDifficulty: 2, BotWaitForPlayer: true,
	}); err != nil {
		t.Fatal(err)
	}
	fillRaw, err := os.ReadFile(filepath.Join(dir, "bots.cfg"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`yb_autovacate "1"`,
		`yb_kick_after_player_connect "1"`,
		`yb_quota_mode "fill"`,
		`yb_difficulty "2"`,
		`yb_join_after_player "1"`,
		`yb_quota "8"`,
	} {
		if !strings.Contains(string(fillRaw), want) {
			t.Errorf("fill bots.cfg missing %q:\n%s", want, fillRaw)
		}
	}

	// Enabled normal mode without wait-for-player
	if err := writeBotsCfg(dir, Settings{
		BotsEnabled: true, BotQuotaMode: "normal", BotQuota: 5, BotDifficulty: 4, BotWaitForPlayer: false,
	}); err != nil {
		t.Fatal(err)
	}
	normRaw, _ := os.ReadFile(filepath.Join(dir, "bots.cfg"))
	for _, want := range []string{`yb_quota_mode "normal"`, `yb_difficulty "4"`, `yb_join_after_player "0"`, `yb_quota "5"`} {
		if !strings.Contains(string(normRaw), want) {
			t.Errorf("normal bots.cfg missing %q:\n%s", want, normRaw)
		}
	}
}

func TestBotSettingsDefaultsMigrationAndValidation(t *testing.T) {
	for _, k := range []string{"BOTS_ENABLED", "BOT_QUOTA_MODE", "BOT_QUOTA", "BOT_DIFFICULTY", "BOT_JOIN_AFTER_PLAYER"} {
		t.Setenv(k, "")
	}
	def := envDefaults(27015)
	if def.BotsEnabled || def.BotQuotaMode != "fill" || def.BotQuota != 8 || def.BotDifficulty != 2 || !def.BotWaitForPlayer {
		t.Fatalf("unexpected first-boot envDefaults: %+v", def)
	}

	t.Setenv("BOTS_ENABLED", "1")
	t.Setenv("BOT_QUOTA_MODE", "normal")
	t.Setenv("BOT_QUOTA", "6")
	t.Setenv("BOT_DIFFICULTY", "3")
	t.Setenv("BOT_JOIN_AFTER_PLAYER", "0")
	ovr := envDefaults(27015)
	if !ovr.BotsEnabled || ovr.BotQuotaMode != "normal" || ovr.BotQuota != 6 || ovr.BotDifficulty != 3 || ovr.BotWaitForPlayer {
		t.Fatalf("unexpected env-overridden defaults: %+v", ovr)
	}

	// Pre-existing state.json written before bot fields existed: BotsEnabled stays false, UI defaults populated.
	stateDir := t.TempDir()
	legacyJSON := `{"settings":{"name":"Old LAN","map":"de_dust2","network":"lan","maxPlayers":12,"port":27015,"secure":true},"running":true,"bans":[]}`
	if err := os.WriteFile(filepath.Join(stateDir, "state.json"), []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := OpenStore(stateDir, def)
	if err != nil {
		t.Fatal(err)
	}
	got := st.Get().Settings
	if got.BotsEnabled || got.BotQuotaMode != "fill" || got.BotQuota != 8 || got.BotDifficulty != 2 || !got.BotWaitForPlayer {
		t.Fatalf("legacy state.json migration failed: %+v", got)
	}

	// Validation checks
	valid := Settings{
		Name: "LAN", Map: "de_dust2", Network: "lan", MaxPlayers: 10,
		BotsEnabled: true, BotQuotaMode: "FILL", BotQuota: 8, BotDifficulty: 2,
	}
	if err := valid.validate(); err != nil || valid.BotQuotaMode != "fill" {
		t.Fatalf("expected valid settings, got mode=%q err=%v", valid.BotQuotaMode, err)
	}

	for _, bad := range []BotSettings{
		{BotQuotaMode: "match", BotQuota: 8, BotDifficulty: 2},
		{BotQuotaMode: "fill", BotQuota: 0, BotDifficulty: 2},
		{BotQuotaMode: "fill", BotQuota: 33, BotDifficulty: 2},
		{BotQuotaMode: "fill", BotQuota: 8, BotDifficulty: -1},
		{BotQuotaMode: "fill", BotQuota: 8, BotDifficulty: 5},
	} {
		if err := bad.validate(); err == nil {
			t.Errorf("expected validation error for %+v", bad)
		}
	}
}
