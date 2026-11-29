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

func TestSyncFastDLFiltersSecrets(t *testing.T) {
	tmp := t.TempDir()
	stage := filepath.Join(tmp, "stage")
	mount := filepath.Join(tmp, "mount")
	cfg := filepath.Join(tmp, "config")
	os.MkdirAll(filepath.Join(stage, "maps"), 0o755)
	os.MkdirAll(mount, 0o755)
	os.MkdirAll(filepath.Join(cfg, "maps"), 0o755)
	os.MkdirAll(filepath.Join(cfg, "addons", "amxmodx"), 0o755)

	os.WriteFile(filepath.Join(stage, "maps", "fy_iceworld.bsp"), []byte("bsp"), 0o644)
	os.WriteFile(filepath.Join(cfg, "maps", "custom.bsp"), []byte("custom"), 0o644)
	os.WriteFile(filepath.Join(cfg, "server.cfg"), []byte("rcon_password secret"), 0o644)
	os.WriteFile(filepath.Join(cfg, "addons", "amxmodx", "users.ini"), []byte("secret"), 0o644)

	if err := syncFastDL(stage, mount, cfg); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"maps/fy_iceworld.bsp", "maps/custom.bsp"} {
		if _, err := os.Stat(filepath.Join(mount, rel)); err != nil {
			t.Errorf("missing expected fastdl file %s: %v", rel, err)
		}
	}
	for _, secret := range []string{"server.cfg", "addons/amxmodx/users.ini"} {
		if _, err := os.Stat(filepath.Join(mount, secret)); err == nil {
			t.Errorf("secret leaked into fastdl: %s", secret)
		}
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
