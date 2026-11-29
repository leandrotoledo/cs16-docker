package main

import (
	"bytes"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// miniHLDS answers rcon exactly like rehlds/engine/sv_main.cpp: challenge
// reply with a trailing NUL, 'l' packets, "Bad challenge" for stale
// challenges, multi-packet output for long replies.
func miniHLDS(t *testing.T, password string, rotate *atomic.Bool) (string, *atomic.Int32) {
	t.Helper()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	var badPw atomic.Int32
	challenge := 111
	go func() {
		buf := make([]byte, 2048)
		for {
			n, from, err := c.ReadFromUDP(buf)
			if err != nil {
				return
			}
			s := string(buf[4:n])
			switch {
			case s == "challenge rcon\n":
				if rotate.Load() {
					challenge++
					rotate.Store(false)
				}
				c.WriteToUDP([]byte(fmt.Sprintf("\xff\xff\xff\xffchallenge rcon %d\n\x00", challenge)), from)
			case strings.HasPrefix(s, "rcon "):
				f := strings.SplitN(strings.TrimSuffix(s, "\n"), " ", 4)
				var out string
				switch {
				case f[1] != fmt.Sprint(challenge):
					out = "Bad rcon_password.\nBad challenge.\n"
				case f[2] != `"`+password+`"`:
					badPw.Add(1)
					out = "Bad rcon_password.\n"
				case f[3] == "long":
					c.WriteToUDP([]byte("\xff\xff\xff\xffl"+strings.Repeat("a", 1300)+"\x00\x00"), from)
					out = "b\n"
				default:
					out = "ran " + f[3] + "\n"
				}
				c.WriteToUDP([]byte("\xff\xff\xff\xffl"+out+"\x00\x00"), from)
			}
		}
	}()
	return c.LocalAddr().String(), &badPw
}

func TestRCON(t *testing.T) {
	var rotate atomic.Bool
	addr, badPw := miniHLDS(t, "secret", &rotate)
	r := &RCON{}
	r.Configure(addr, "secret")
	out, err := r.Exec("status", time.Second)
	if err != nil || out != "ran status\n" {
		t.Fatalf("got %q %v", out, err)
	}
	out, err = r.Exec("long", time.Second)
	if err != nil || len(out) != 1302 || !strings.HasSuffix(out, "ab\n") {
		t.Fatalf("multi-packet reply not joined: %d %v", len(out), err)
	}
	rotate.Store(true) // server forgets our challenge
	r.challenge = "999"
	if out, err = r.Exec("stats", time.Second); err != nil || out != "ran stats\n" {
		t.Fatalf("challenge refresh: %q %v", out, err)
	}

	r.Configure(addr, "wrong")
	for i := 0; i < 5; i++ {
		if _, err := r.Exec("status", time.Second); err != ErrBadPassword {
			t.Fatalf("want ErrBadPassword, got %v", err)
		}
	}
	if badPw.Load() != 2 {
		t.Fatalf("bad password was retried %d times; expected 2 (initial + 1 challenge refresh)", badPw.Load())
	}
	if _, err := r.Exec("a\nb", time.Second); err == nil {
		t.Fatal("newline accepted")
	}
}

func TestRCONRestartAndStaleChallenge(t *testing.T) {
	// ReHLDS-style server: replies bare "Bad rcon_password.\n" on stale challenge.
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var challenge atomic.Int32
	challenge.Store(101)
	go func() {
		buf := make([]byte, 2048)
		for {
			n, from, err := c.ReadFromUDP(buf)
			if err != nil {
				return
			}
			s := string(buf[4:n])
			switch {
			case s == "challenge rcon\n":
				c.WriteToUDP([]byte(fmt.Sprintf("\xff\xff\xff\xffchallenge rcon %d\n\x00", challenge.Load())), from)
			case strings.HasPrefix(s, "rcon "):
				f := strings.SplitN(strings.TrimSuffix(s, "\n"), " ", 4)
				var out string
				if f[1] != fmt.Sprint(challenge.Load()) || f[2] != `"secret"` {
					out = "Bad rcon_password.\n"
				} else {
					out = "ran " + f[3] + "\n"
				}
				c.WriteToUDP([]byte("\xff\xff\xff\xffl"+out+"\x00\x00"), from)
			}
		}
	}()

	addr := c.LocalAddr().String()
	r := &RCON{}
	r.Configure(addr, "secret")
	if out, err := r.Exec("status", time.Second); err != nil || out != "ran status\n" {
		t.Fatalf("initial exec: %q %v", out, err)
	}

	// Simulate HLDS restart with the exact same addr and password.
	challenge.Store(202)
	r.Configure(addr, "secret")
	if r.challenge != "" || r.locked {
		t.Fatalf("Configure with same addr+password did not reset state: challenge=%q locked=%v", r.challenge, r.locked)
	}
	if out, err := r.Exec("status", time.Second); err != nil || out != "ran status\n" {
		t.Fatalf("restart with same addr+password: %q %v", out, err)
	}

	// Simulate mid-session stale challenge returning bare "Bad rcon_password.\n".
	challenge.Store(303)
	if out, err := r.Exec("stats", time.Second); err != nil || out != "ran stats\n" {
		t.Fatalf("stale challenge recovery on bare Bad rcon_password: %q %v", out, err)
	}
	if r.locked {
		t.Fatal("client should not be locked after recovering from stale challenge")
	}

	r.Close()
	if r.challenge != "" || r.locked || r.addr != "" {
		t.Fatalf("Close did not clear state: %+v", r)
	}
}

func TestDecodeLogPacket(t *testing.T) {
	line := "L 11/28/2026 - 23:01:02: \"Bob<2><STEAM_ID_LAN><>\" connected, address \"10.0.0.5:27005\"\n\x00"
	if got, ok := decodeLogPacket([]byte("\xff\xff\xff\xffS1234"+line), "1234"); !ok || !strings.HasPrefix(got, "L 11/28") || strings.HasSuffix(got, "\n") {
		t.Fatalf("secret form: %q %v", got, ok)
	}
	if _, ok := decodeLogPacket([]byte("\xff\xff\xff\xffS9999"+line), "1234"); ok {
		t.Fatal("wrong secret accepted")
	}
	if _, ok := decodeLogPacket([]byte("\xff\xff\xff\xfflog "+line), "1234"); ok {
		t.Fatal("unsigned packet accepted while a secret is set")
	}
	if got, ok := decodeLogPacket([]byte("\xff\xff\xff\xfflog "+line), ""); !ok || !strings.HasPrefix(got, "L ") {
		t.Fatalf("plain form: %q", got)
	}
}

func TestParseLogLine(t *testing.T) {
	cases := []struct {
		line, kind, name string
		uid              int
	}{
		{`L 11/28/2026 - 23:01:02: "Bob<2><STEAM_ID_LAN><>" connected, address "10.0.0.5:27005"`, "connect", "Bob", 2},
		{`L 11/28/2026 - 23:01:02: "a <b> c<13><STEAM_0:1:42><CT>" disconnected`, "disconnect", "a <b> c", 13},
		{`L 11/28/2026 - 23:01:02: "Bob<2><STEAM_ID_LAN><>" entered the game`, "enter", "Bob", 2},
		{`L 11/28/2026 - 23:01:02: Kick: "Bob<2><STEAM_ID_LAN><>" was kicked by "Console" (message "")`, "kick", "Bob", 2},
		{`L 11/28/2026 - 23:01:02: "Bob<2><STEAM_ID_LAN><>" changed name to "Rob"`, "rename", "Bob", 2},
		{`L 11/28/2026 - 23:01:02: "Bob<2><STEAM_ID_LAN><TERRORIST>" killed "Al<3><STEAM_ID_LAN><CT>" with "ak47"`, "other", "Bob", 2},
		{`L 11/28/2026 - 23:01:02: Started map "de_dust2" (CRC "1159425449")`, "map", "", 0},
	}
	for _, c := range cases {
		e := ParseLogLine(c.line)
		if e.Kind != c.kind || e.Player.Name != c.name || e.Player.UserID != c.uid {
			t.Errorf("%s\n  got %+v", c.line, e)
		}
	}
	if e := ParseLogLine(cases[0].line); e.Address != "10.0.0.5:27005" {
		t.Errorf("address %q", e.Address)
	}
	if !isRconLogLine(`L 11/28/2026 - 23:01:02: Rcon: "rcon 1 "pw" status" from "1.2.3.4:5"`) {
		t.Error("rcon log line not recognised")
	}
}

func TestParseStatus(t *testing.T) {
	// Built with the exact printf formats from Host_Status_f.
	out := "hostname:  My \"Server\"\nversion :  48/1.1.2.7/Stdio 8684 secure  (10)\ntcp/ip  :  0.0.0.0:27015\n" +
		"map     :  de_dust2 at: 0 x, 0 y, 0 z\nplayers :  2 active (12 max)\n\n" +
		"#      name userid uniqueid frag time ping loss adr\n" +
		fmt.Sprintf("#%2d %8s %d %s %3d %02d:%02d %4d  %3d %s\n", 1, `"Bob"`, 2, "STEAM_ID_LAN", 5, 1, 2, 15, 0, "172.18.0.1:27005") +
		fmt.Sprintf("#%2d %8s %d %s %3d %2d:%02d:%02d %4d  %3d\n", 2, `"we "ird" one"`, 7, "BOT", -1, 1, 2, 3, 0, 0) +
		"2 users\n"
	s := ParseStatus(out)
	if s.Map != "de_dust2" || s.MaxPlayers != 12 || len(s.Players) != 2 {
		t.Fatalf("%+v", s)
	}
	if p := s.Players[0]; p.Name != "Bob" || p.UserID != 2 || p.Frags != 5 || p.Ping != 15 || p.Address != "172.18.0.1:27005" {
		t.Errorf("%+v", p)
	}
	if p := s.Players[1]; p.Name != `we "ird" one` || p.AuthID != "BOT" || p.Frags != -1 || p.Time != "1:02:03" {
		t.Errorf("%+v", p)
	}
}

func TestParseStatsMapsCvar(t *testing.T) {
	st, ok := ParseStats("CPU   In    Out   Uptime  Users   FPS    Players\n" +
		fmt.Sprintf("%5.2f %5.2f %5.2f %7d %5d %7.2f %7d\n", 1.5, 0.25, 3.0, 42, 3, 999.5, 1))
	if !ok || st.Uptime != 42 || st.FPS != 999.5 || st.Players != 1 {
		t.Fatalf("%+v", st)
	}
	maps := ParseMaps("-------------\nde_dust2.bsp\nfy_iceworld.bsp\nOUTDATED:  old.bsp\n")
	if strings.Join(maps, ",") != "de_dust2,fy_iceworld" {
		t.Fatalf("%v", maps)
	}
	if v, ok := ParseCvar(`"mp_timelimit" is "20"` + "\n"); !ok || v != "20" {
		t.Fatal(v)
	}
}

func TestBanKind(t *testing.T) {
	for in, want := range map[string]string{
		"STEAM_0:1:12345": "id", "steam_0:0:1": "id", "192.168.1.20": "ip", "10.0.0.0/24": "ip",
		"STEAM_ID_LAN": "", "STEAM_ID_PENDING": "", "VALVE_ID_LAN": "", "BOT": "", "bob": "",
	} {
		if k, _, _ := BanKindFor(in); k != want {
			t.Errorf("%s: got %q want %q", in, k, want)
		}
	}
}

func TestCheckListen(t *testing.T) {
	for addr, ok := range map[string]bool{
		"127.0.0.1:8027": true, "192.168.1.50:8027": true, "10.1.2.3:80": true, "100.101.1.2:8027": true,
		"localhost:8027": true, "[::1]:8027": true,
		"0.0.0.0:8027": false, ":8027": false, "8.8.8.8:8027": false, "example.com:80": false,
	} {
		if err := checkListen(addr, false); (err == nil) != ok {
			t.Errorf("%s: err=%v", addr, err)
		}
	}
	if checkListen("0.0.0.0:8027", true) != nil {
		t.Error("explicit wildcard opt-in refused")
	}
}

func TestLaunchEnv(t *testing.T) {
	base := []string{"PATH=/bin", "SERVER_NAME=old", "PORT=27015", "RCON_PASSWORD_FILE=/run/secrets/x",
		"EXTRA_ARGS=-pingboost 2 -insecure", "FASTDL_URL=http://x/", "WEB_PASSWORD=webpw", "WEB_PASSWORD_FILE=/run/secrets/web"}
	env := strings.Join(launchEnv(base, Settings{Name: "New", Map: "de_nuke", Network: "lan", MaxPlayers: 8, Secure: true}, "pw"), "\n") + "\n"
	for _, want := range []string{"SERVER_NAME=New\n", "START_MAP=de_nuke\n", "MAX_PLAYERS=8\n", "SV_LAN=1\n",
		"RCON_PASSWORD=pw\n", "EXTRA_ARGS=-pingboost 2\n", "FASTDL_URL=http://x/\n", "PORT=27015\n", "PATH=/bin\n"} {
		if !strings.Contains(env, want) {
			t.Errorf("env missing %q:\n%s", want, env)
		}
	}
	for _, bad := range []string{"SERVER_NAME=old", "RCON_PASSWORD_FILE", "webpw", "-insecure"} {
		if strings.Contains(env, bad) {
			t.Errorf("env should not contain %q:\n%s", bad, env)
		}
	}
	env = strings.Join(launchEnv(base, Settings{Name: "x", Map: "m", Network: "internet", MaxPlayers: 8}, "pw"), "\n")
	if !strings.Contains(env, "SV_LAN=0") || !strings.Contains(env, "EXTRA_ARGS=-pingboost 2 -insecure") {
		t.Errorf("internet/insecure: %s", env)
	}
}

func TestUpdateBotsAPIAndLiveRCON(t *testing.T) {
	var rotate atomic.Bool
	addr, _ := miniHLDS(t, "secret", &rotate)

	tmp := t.TempDir()
	gameDir := filepath.Join(tmp, "cstrike")
	store, err := OpenStore(filepath.Join(tmp, "data"), envDefaults(27015))
	if err != nil {
		t.Fatal(err)
	}
	ctl := NewController(Config{HLDSDir: tmp, GameDir: gameDir, Port: 27015}, store)
	ctl.rcon.Configure(addr, "secret")
	ctl.mu.Lock()
	ctl.phase, ctl.ready = "running", true
	ctl.players[7] = &Player{UserID: 7, Name: "Brad", AuthID: "BOT", State: "active"}
	ctl.mu.Unlock()

	// Banning a BOT must fail cleanly.
	if _, err := ctl.BanPlayer(7); err == nil || !strings.Contains(err.Error(), "CPU bots cannot be banned") {
		t.Fatalf("expected BOT ban rejection, got %v", err)
	}

	h := (&API{c: ctl, auth: NewAuth("")}).Routes()
	postBots := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/bots", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CS16Web", "1")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// Invalid quota rejected with HTTP 400
	if rec := postBots(`{"botsEnabled":true,"botQuotaMode":"fill","botQuota":99,"botDifficulty":2,"botWaitForPlayer":true}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid quota, got %d: %s", rec.Code, rec.Body.String())
	}

	// Enable bots live -> updates state, writes bots.cfg, and echoes yb_* RCON commands
	rec := postBots(`{"botsEnabled":true,"botQuotaMode":"fill","botQuota":6,"botDifficulty":3,"botWaitForPlayer":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("enable bots: got %d: %s", rec.Code, rec.Body.String())
	}
	st := store.Get().Settings
	if !st.BotsEnabled || st.BotQuota != 6 || st.BotDifficulty != 3 || st.BotQuotaMode != "fill" || !st.BotWaitForPlayer {
		t.Fatalf("unexpected persisted settings: %+v", st)
	}
	cfgBytes, err := os.ReadFile(filepath.Join(gameDir, "bots.cfg"))
	if err != nil || !strings.Contains(string(cfgBytes), `yb_quota "6"`) || !strings.Contains(string(cfgBytes), `yb_difficulty "3"`) {
		t.Fatalf("unexpected bots.cfg:\n%s (err=%v)", cfgBytes, err)
	}
	ch1, backlog1 := ctl.Subscribe()
	ctl.Unsubscribe(ch1)
	consoleJoined := strings.Join(backlog1, "\n")
	for _, wantCmd := range []string{`] yb_quota_mode "fill"`, `] yb_difficulty "3"`, `] yb_join_after_player "1"`, `] yb_quota "6"`} {
		if !strings.Contains(consoleJoined, wantCmd) {
			t.Errorf("console missing live RCON %q:\n%s", wantCmd, consoleJoined)
		}
	}

	// Disable bots live -> sets yb_quota "0" and runs yb removebots
	rec = postBots(`{"botsEnabled":false,"botQuotaMode":"fill","botQuota":6,"botDifficulty":3,"botWaitForPlayer":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("disable bots: got %d: %s", rec.Code, rec.Body.String())
	}
	if store.Get().Settings.BotsEnabled {
		t.Fatal("expected BotsEnabled=false after disabling")
	}
	cfgOff, _ := os.ReadFile(filepath.Join(gameDir, "bots.cfg"))
	if !strings.Contains(string(cfgOff), `yb_quota "0"`) {
		t.Fatalf("expected yb_quota 0 in bots.cfg:\n%s", cfgOff)
	}
	ch2, backlog2 := ctl.Subscribe()
	ctl.Unsubscribe(ch2)
	if !strings.Contains(strings.Join(backlog2, "\n"), "] yb removebots") {
		t.Fatalf("expected yb removebots in RCON backlog:\n%s", strings.Join(backlog2, "\n"))
	}
}
