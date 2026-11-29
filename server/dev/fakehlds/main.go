// fakehlds is a TEST DOUBLE for cs16-web development, not a game server.
//
// It reproduces the parts of ReHLDS that cs16-web talks to, with the wire
// formats copied from rehlds/engine (sv_main.cpp, sv_log.cpp, host_cmd.cpp):
// the UDP rcon challenge/response, remote logging with sv_logsecret, and the
// text of status / stats / maps / listid / listip / kick / banid / addip.
// It takes hlds_run's command line (-port, +maxplayers, +map) and executes
// cstrike/autoexec.cfg and server.cfg (and the ban files server.cfg execs),
// so it is configured exactly the way start-hlds.sh configures the engine.
//
// Real game clients cannot join it. Instead, `fakehlds join` speaks a tiny
// made-up handshake ("connect <name>") so a test can play the part of a
// player: it is accepted, kicked, or silently dropped by the IP filter the
// same way the real engine treats a banned address.
package main

import (
	"fmt"
	"math/rand"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var hdr = "\xff\xff\xff\xff"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "join" {
		join(os.Args[2:])
		return
	}
	serve()
}

type client struct {
	uid    int
	name   string
	authid string
	addr   *net.UDPAddr
	start  time.Time
	team   string
}

type server struct {
	mu         sync.Mutex
	conn       *net.UDPConn
	cvars      map[string]string
	challenges map[string]uint32
	logAddrs   []*net.UDPAddr
	clients    map[int]*client
	nextUID    int
	ipBans     []string
	idBans     []string
	mapName    string
	maps       []string
	started    time.Time
	gamedir    string
	port       string
}

func getenv(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func serve() {
	s := &server{
		cvars: map[string]string{
			// Engine defaults: the real values must come from autoexec.cfg.
			"hostname": "Half-Life", "sv_lan": "0", "rcon_password": "", "sv_password": "",
			"sv_logsecret": "0", "sv_rcon_condebug": "1", "log": "on", "maxplayers": "1",
			"mp_timelimit": "20", "mp_maxrounds": "0", "mp_winlimit": "0", "mp_roundtime": "2.0",
			"mp_freezetime": "3", "mp_buytime": "0.5", "mp_startmoney": "800", "mp_c4timer": "35",
			"mp_friendlyfire": "0", "mp_autoteambalance": "1", "mp_limitteams": "1", "mp_footsteps": "1",
			"mp_flashlight": "1", "sv_alltalk": "1", "sv_voiceenable": "1", "sv_gravity": "800",
			"sv_airaccelerate": "10", "sv_maxspeed": "320", "pausable": "0",
			"yb_quota": "0", "yb_quota_mode": "fill", "yb_difficulty": "2",
			"yb_join_after_player": "1", "yb_autovacate": "1", "yb_kick_after_player_connect": "1",
		},
		challenges: map[string]uint32{}, clients: map[int]*client{}, nextUID: 1,
		mapName: "", started: time.Now(),
		gamedir: getenv("CSTRIKE_DIR", "/opt/steam/hlds/cstrike"),
		maps: []string{"as_oilrig", "cs_italy", "cs_office", "de_aztec", "de_dust", "de_dust2", "de_inferno",
			"de_nuke", "de_train", "fy_iceworld", "aim_map", "awp_map", "fy_snow", "de_rats", "surf_ski_2"},
	}
	// hlds_run command line: -port N +maxplayers N +map NAME ...
	port := getenv("PORT", "27015")
	for i := 1; i+1 < len(os.Args); i++ {
		switch os.Args[i] {
		case "-port":
			port = os.Args[i+1]
		case "+maxplayers":
			s.cvars["maxplayers"] = os.Args[i+1]
		case "+map":
			s.mapName = os.Args[i+1]
		}
	}
	s.port = port
	ua, _ := net.ResolveUDPAddr("udp4", "0.0.0.0:"+port)
	conn, err := net.ListenUDP("udp4", ua)
	if err != nil {
		fmt.Println("fakehlds:", err)
		os.Exit(1)
	}
	s.conn = conn
	fmt.Printf("fakehlds (test double, ReHLDS wire formats) on udp %s, map %s, args %v\n", port, s.mapName, os.Args[1:])
	// Like the engine: autoexec.cfg, then server.cfg at map spawn (which in
	// cs16-docker runs `exec listip.cfg`, `exec banned.cfg`, and `exec bots.cfg`).
	s.mu.Lock()
	s.execFile("autoexec.cfg")
	s.execFile("server.cfg")
	s.logf("Log file started (file \"logs/L1128000.log\") (game \"cstrike\") (version \"48/1.1.2.7/Stdio/8684\")")
	s.logf("Loading map \"%s\"", s.mapName)
	s.logf("Started map \"%s\" (CRC \"-1\")", s.mapName)
	s.reconcileBots()
	s.mu.Unlock()

	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscallTERM())
		<-sig
		fmt.Println("fakehlds: shutting down")
		os.Exit(0)
	}()

	buf := make([]byte, 4096)
	for {
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil {
			continue
		}
		pkt := string(buf[:n])
		if !strings.HasPrefix(pkt, hdr) {
			continue
		}
		s.mu.Lock()
		s.handle(strings.TrimRight(pkt[4:], "\x00"), from)
		s.mu.Unlock()
	}
}

// logf mirrors Log_Printf: console echo plus one OOB packet per logaddress.
func (s *server) logf(format string, a ...any) {
	t := time.Now()
	line := fmt.Sprintf("L %02d/%02d/%04d - %02d:%02d:%02d: ", t.Month(), t.Day(), t.Year(), t.Hour(), t.Minute(), t.Second()) +
		fmt.Sprintf(format, a...) + "\n"
	fmt.Print(line)
	for _, a := range s.logAddrs {
		var p string
		if sec := s.cvars["sv_logsecret"]; sec == "0" || sec == "" {
			p = hdr + "log " + line + "\x00"
		} else {
			p = hdr + "S" + sec + line + "\x00"
		}
		s.conn.WriteToUDP([]byte(p), a)
	}
}

func (s *server) filtered(ip string) bool {
	for _, b := range s.ipBans {
		if b == ip || (strings.Contains(b, "/") && cidrHas(b, ip)) {
			return true
		}
	}
	return false
}

func cidrHas(cidr, ip string) bool {
	_, n, err := net.ParseCIDR(cidr)
	return err == nil && n.Contains(net.ParseIP(ip))
}

func (s *server) handle(msg string, from *net.UDPAddr) {
	// SV_FilterPacket: banned addresses are ignored entirely.
	if s.filtered(from.IP.String()) {
		return
	}
	line := strings.TrimRight(msg, "\n")
	switch {
	case line == "challenge rcon":
		ch, ok := s.challenges[from.String()]
		if !ok {
			ch = rand.Uint32()
			s.challenges[from.String()] = ch
		}
		s.conn.WriteToUDP([]byte(fmt.Sprintf("%schallenge rcon %d\n\x00", hdr, ch)), from)
	case strings.HasPrefix(line, "rcon "):
		s.rcon(line, from)
	case strings.HasPrefix(line, "connect "):
		s.connect(strings.TrimPrefix(line, "connect "), from)
	case line == "disconnect":
		for id, c := range s.clients {
			if c.addr != nil && c.addr.String() == from.String() {
				s.logf("\"%s<%d><%s><%s>\" disconnected", c.name, c.uid, c.authid, c.team)
				delete(s.clients, id)
			}
		}
		s.reconcileBots()
	}
}

func (s *server) rcon(line string, from *net.UDPAddr) {
	args := tokenize(line)
	var out strings.Builder
	valid := 0 // 0 ok, 1 bad pw, 2 bad challenge
	if len(args) < 3 {
		valid = 1
	} else if ch, err := strconv.ParseUint(args[1], 10, 32); err != nil || uint32(ch) != s.challenges[from.String()] {
		valid = 2
	} else if s.cvars["rcon_password"] == "" || args[2] != s.cvars["rcon_password"] {
		valid = 1
	}
	if s.cvars["sv_rcon_condebug"] != "0" {
		bad := ""
		if valid != 0 {
			bad = "Bad "
		}
		s.logf("%sRcon: \"%s\" from \"%s\"", bad, strings.TrimPrefix(line, "rcon"), from.String())
	}
	switch valid {
	case 1:
		out.WriteString("Bad rcon_password.\n")
	case 2:
		out.WriteString("Bad rcon_password.\nBad challenge.\n")
	default:
		// Skip "rcon", challenge and password tokens (COM_Parse x3).
		rest := line
		for i := 0; i < 3; i++ {
			rest = skipToken(rest)
		}
		out.WriteString(s.exec(strings.TrimSpace(rest)))
	}
	// SV_FlushRedirect: 'l' packets of at most ~1400 bytes, always at least one.
	text := out.String()
	for {
		chunk := text
		if len(chunk) > 1380 {
			chunk = chunk[:1380]
		}
		s.conn.WriteToUDP([]byte(hdr+"l"+chunk+"\x00\x00"), from)
		text = text[len(chunk):]
		if text == "" {
			break
		}
	}
}

func (s *server) execFile(name string) {
	b, err := os.ReadFile(filepath.Join(s.gamedir, name))
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(b), "\n") {
		if i := strings.Index(line, "//"); i >= 0 {
			line = line[:i]
		}
		if line = strings.TrimSpace(line); line != "" {
			s.exec(line)
		}
	}
}

func (s *server) exec(cmdline string) string {
	args := tokenize(cmdline)
	if len(args) == 0 {
		return ""
	}
	var o strings.Builder
	p := func(f string, a ...any) { fmt.Fprintf(&o, f, a...) }
	switch strings.ToLower(args[0]) {
	case "status":
		p("hostname:  %s\n", s.cvars["hostname"])
		p("version :  48/1.1.2.7/Stdio 8684 secure  (10)\n")
		p("tcp/ip  :  0.0.0.0:%s\n", s.port)
		p("map     :  %s at: 0 x, 0 y, 0 z\n", s.mapName)
		p("players :  %d active (%s max)\n\n", len(s.clients), s.cvars["maxplayers"])
		p("#      name userid uniqueid frag time ping loss adr\n")
		ids := []int{}
		for id := range s.clients {
			ids = append(ids, id)
		}
		sort.Ints(ids)
		for i, id := range ids {
			c := s.clients[id]
			d := time.Since(c.start)
			p("#%2d %8s %d %s", i+1, `"`+c.name+`"`, c.uid, c.authid)
			p(" %3d", 0)
			p(" %02d:%02d", int(d.Minutes()), int(d.Seconds())%60)
			if c.addr == nil {
				p(" %4d  %3d\n", 0, 0)
			} else {
				p(" %4d  %3d %s\n", 5+rand.Intn(10), 0, c.addr.String())
			}
		}
		p("%d users\n", len(s.clients))
	case "stats":
		p("CPU   In    Out   Uptime  Users   FPS    Players\n")
		p("%5.2f %5.2f %5.2f %7d %5d %7.2f %7d\n", 2+rand.Float64()*3, rand.Float64()*2, rand.Float64()*3,
			int(time.Since(s.started).Minutes()), s.nextUID-1, 990+rand.Float64()*9, len(s.clients))
	case "maps":
		p("-------------\n")
		for _, m := range s.maps {
			p("%s.bsp\n", m)
		}
	case "changelevel":
		if len(args) < 2 {
			p("changelevel <levelname> : continue game on a new level\n")
			break
		}
		found := false
		for _, m := range s.maps {
			found = found || m == args[1]
		}
		if !found {
			p("changelevel failed: '%s' not found on server.\n", args[1])
			break
		}
		s.mapName = args[1]
		s.logf("Loading map \"%s\"", s.mapName)
		s.execFile("server.cfg")
		s.logf("Started map \"%s\" (CRC \"-1\")", s.mapName)
		s.reconcileBots()
	case "logaddress_add":
		if len(args) != 3 {
			p("logaddress_add:  usage\nlogaddress_add ip port\n")
			break
		}
		a, err := net.ResolveUDPAddr("udp4", net.JoinHostPort(args[1], args[2]))
		if err != nil {
			p("logaddress_add:  unable to resolve %s\n", args[1])
			break
		}
		for _, x := range s.logAddrs {
			if x.String() == a.String() {
				p("logaddress_add:  address already in list\n")
				return o.String()
			}
		}
		s.logAddrs = append(s.logAddrs, a)
		p("logaddress_add:  %s\n", a.String())
	case "logaddress_delall":
		s.logAddrs = nil
	case "kick":
		if len(args) < 2 {
			p("usage:  kick < name > | < # userid > [reason]\n")
			break
		}
		var target *client
		reason := ""
		if strings.HasPrefix(args[1], "#") {
			uid, _ := strconv.Atoi(strings.TrimPrefix(args[1], "#"))
			target = s.clients[uid]
			if len(args) > 2 {
				reason = args[2]
			}
		} else {
			for _, c := range s.clients {
				if c.name == args[1] {
					target = c
				}
			}
		}
		if target == nil {
			break
		}
		wasBot := target.authid == "BOT"
		s.logf("Kick: \"%s<%d><%s><>\" was kicked by \"Console\" (message \"%s\")", target.name, target.uid, target.authid, reason)
		s.logf("\"%s<%d><%s><%s>\" disconnected", target.name, target.uid, target.authid, target.team)
		if target.addr != nil {
			s.conn.WriteToUDP([]byte(hdr+"kicked "+reason), target.addr)
		}
		delete(s.clients, target.uid)
		if !wasBot {
			s.reconcileBots()
		}
	case "yb":
		sub := ""
		if len(args) > 1 {
			sub = strings.ToLower(args[1])
		}
		switch sub {
		case "removebots":
			s.cvars["yb_quota"] = "0"
			s.reconcileBots()
			p("All bots removed from game.\n")
		default:
			p("YaPB v4.4.957 (quota=%s mode=%s difficulty=%s)\n",
				s.cvars["yb_quota"], s.cvars["yb_quota_mode"], s.cvars["yb_difficulty"])
		}
	case "addip":
		if len(args) != 3 {
			p("Usage: addip <minutes> <ipaddress>\n")
			break
		}
		if !contains(s.ipBans, args[2]) {
			s.ipBans = append(s.ipBans, args[2])
		}
	case "removeip":
		if len(args) != 2 {
			break
		}
		if i := index(s.ipBans, args[1]); i >= 0 {
			s.ipBans = append(s.ipBans[:i], s.ipBans[i+1:]...)
			p("IP filter removed.\n")
		} else {
			p("removeip:  couldn't find %s.\n", args[1])
		}
	case "listip":
		if len(s.ipBans) == 0 {
			p("IP filter list: empty\n")
			break
		}
		p("IP filter list:\n")
		for _, b := range s.ipBans {
			p("%s : permanent\n", b)
		}
	case "writeip":
		os.WriteFile(filepath.Join(s.gamedir, "listip.cfg"), []byte(joinCmd("addip 0 ", s.ipBans)), 0o666)
	case "banid":
		// Cmd_TokenizeString splits STEAM_0:1:2 at ':' — tokenize() keeps it whole.
		if len(args) < 3 {
			p("Usage:  banid <minutes> <uniqueid or #userid> { kick }\n")
			break
		}
		id := strings.ToUpper(args[2])
		if strings.HasPrefix(id, "#") {
			uid, _ := strconv.Atoi(id[1:])
			c := s.clients[uid]
			if c == nil {
				p("SV_BanId_f:  Couldn't find #userid %d\n", uid)
				break
			}
			id = c.authid
		}
		if !contains(s.idBans, id) {
			s.idBans = append(s.idBans, id)
		}
		s.logf("Banid: \"<><%s><>\" was banned \"permanently\" by \"Console\"", id)
	case "removeid":
		if len(args) < 2 {
			break
		}
		id := strings.ToUpper(args[1])
		if i := index(s.idBans, id); i >= 0 {
			s.idBans = append(s.idBans[:i], s.idBans[i+1:]...)
			p("UserID filter removed for %s\n", id)
		} else {
			p("removeid:  couldn't find %s\n", id)
		}
	case "listid":
		if len(s.idBans) == 0 {
			p("UserID filter list: empty\n")
			break
		}
		p("UserID filter list: %d entries\n", len(s.idBans))
		for i, b := range s.idBans {
			p("%d %s : permanent\n", i+1, b)
		}
	case "writeid":
		os.WriteFile(filepath.Join(s.gamedir, "banned.cfg"), []byte(joinCmd("banid 0 ", s.idBans)), 0o666)
	case "exec":
		if len(args) > 1 {
			s.execFile(args[1])
		}
	case "say":
		s.logf("Server say \"%s\"", strings.Join(args[1:], " "))
	case "quit", "exit":
		os.Exit(0)
	default:
		name := strings.ToLower(args[0])
		v, ok := s.cvars[name]
		if !ok && len(args) == 1 {
			p("Unknown command \"%s\"\n", args[0])
			break
		}
		if len(args) == 1 {
			p("\"%s\" is \"%s\"\n", name, v)
		} else {
			s.cvars[name] = args[1]
			if name != "rcon_password" && name != "sv_logsecret" {
				s.logf("Server cvar \"%s\" = \"%s\"", name, args[1])
			}
			if strings.HasPrefix(name, "yb_") && s.mapName != "" && len(s.logAddrs) > 0 {
				s.reconcileBots()
			} else if strings.HasPrefix(name, "yb_") && s.mapName != "" {
				s.reconcileBots()
			}
		}
	}
	return o.String()
}

var botNames = []string{"Brad", "Ivan", "Yuri", "Viktor", "Sasha", "Boris", "Alexei", "Nikolai", "Mikhail", "Dmitri"}

func (s *server) reconcileBots() {
	humans := 0
	var botUIDs []int
	for uid, c := range s.clients {
		if c.authid == "BOT" {
			botUIDs = append(botUIDs, uid)
		} else {
			humans++
		}
	}
	sort.Ints(botUIDs)

	quota, _ := strconv.Atoi(s.cvars["yb_quota"])
	maxP, _ := strconv.Atoi(s.cvars["maxplayers"])
	desired := 0
	switch {
	case quota <= 0:
		desired = 0
	case s.cvars["yb_join_after_player"] == "1" && humans == 0:
		desired = 0
	case strings.EqualFold(s.cvars["yb_quota_mode"], "normal"):
		desired = quota
	default: // fill
		if quota > humans {
			desired = quota - humans
		}
	}
	if maxP > 0 {
		reserve := 0
		if s.cvars["yb_autovacate"] == "1" {
			reserve = 1
		}
		capBots := maxP - humans - reserve
		if capBots < 0 {
			capBots = 0
		}
		if desired > capBots {
			desired = capBots
		}
	}

	for len(botUIDs) > desired {
		uid := botUIDs[len(botUIDs)-1]
		botUIDs = botUIDs[:len(botUIDs)-1]
		if c := s.clients[uid]; c != nil {
			s.logf("\"%s<%d><BOT><%s>\" disconnected", c.name, c.uid, c.team)
			delete(s.clients, uid)
		}
	}
	for len(botUIDs) < desired {
		uid := s.nextUID
		s.nextUID++
		name := botNames[(uid-1)%len(botNames)]
		team := "TERRORIST"
		if len(botUIDs)%2 == 1 {
			team = "CT"
		}
		s.clients[uid] = &client{uid: uid, name: name, authid: "BOT", start: time.Now(), team: team}
		s.logf("\"%s<%d><BOT><>\" entered the game", name, uid)
		s.logf("\"%s<%d><BOT><>\" joined team \"%s\"", name, uid, team)
		botUIDs = append(botUIDs, uid)
	}
}

func (s *server) connect(name string, from *net.UDPAddr) {
	authid := "STEAM_ID_LAN"
	if s.cvars["sv_lan"] == "0" {
		h := 0
		for _, c := range name {
			h = h*31 + int(c)
		}
		if h < 0 {
			h = -h
		}
		authid = fmt.Sprintf("STEAM_0:%d:%d", h%2, h%100000000)
	}
	if contains(s.idBans, authid) {
		s.conn.WriteToUDP([]byte(hdr+"9You have been banned from this server.\n"), from)
		return
	}
	uid := s.nextUID
	s.nextUID++
	c := &client{uid: uid, name: name, authid: authid, addr: from, start: time.Now(), team: ""}
	s.clients[uid] = c
	s.logf("\"%s<%d><%s><>\" connected, address \"%s\"", name, uid, authid, from.String())
	s.conn.WriteToUDP([]byte(fmt.Sprintf("%sB %d", hdr, uid)), from)
	s.logf("\"%s<%d><%s><>\" STEAM USERID validated", name, uid, authid)
	s.logf("\"%s<%d><%s><>\" entered the game", name, uid, authid)
	c.team = "CT"
	s.logf("\"%s<%d><%s><>\" joined team \"CT\"", name, uid, authid)
	s.reconcileBots()
}

// ---- fake player --------------------------------------------------------------

func join(args []string) {
	addr, name := "127.0.0.1:27015", "Player"
	for i := 0; i+1 < len(args); i += 2 {
		switch args[i] {
		case "-server":
			addr = args[i+1]
		case "-name":
			name = args[i+1]
		}
	}
	ua, err := net.ResolveUDPAddr("udp4", addr)
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	c, err := net.DialUDP("udp4", nil, ua)
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	c.Write([]byte(hdr + "connect " + name))
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 2048)
	n, err := c.Read(buf)
	if err != nil {
		fmt.Println("JOIN-RESULT: no reply (server ignored us: IP-filtered/banned or down)")
		os.Exit(2)
	}
	r := string(buf[4:n])
	if strings.HasPrefix(r, "9") {
		fmt.Println("JOIN-RESULT: rejected:", strings.TrimSpace(r[1:]))
		os.Exit(4)
	}
	fmt.Println("JOIN-RESULT: connected as", name, "userid", strings.TrimPrefix(r, "B "))
	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscallTERM())
		<-sig
		c.Write([]byte(hdr + "disconnect"))
		os.Exit(0)
	}()
	c.SetReadDeadline(time.Time{})
	for {
		n, err := c.Read(buf)
		if err != nil {
			continue
		}
		if m := string(buf[4:n]); strings.HasPrefix(m, "kicked") {
			fmt.Println("JOIN-RESULT: kicked by server:", strings.TrimSpace(strings.TrimPrefix(m, "kicked")))
			os.Exit(3)
		}
	}
}

// ---- helpers ------------------------------------------------------------------

// tokenize approximates COM_Parse: whitespace-separated, "quoted strings".
func tokenize(s string) []string {
	var out []string
	for {
		s = strings.TrimLeft(s, " \t")
		if s == "" {
			return out
		}
		if s[0] == '"' {
			end := strings.IndexByte(s[1:], '"')
			if end < 0 {
				return append(out, s[1:])
			}
			out = append(out, s[1:1+end])
			s = s[end+2:]
			continue
		}
		end := strings.IndexAny(s, " \t")
		if end < 0 {
			return append(out, s)
		}
		out = append(out, s[:end])
		s = s[end:]
	}
}

func skipToken(s string) string {
	s = strings.TrimLeft(s, " \t")
	if s == "" {
		return s
	}
	if s[0] == '"' {
		if end := strings.IndexByte(s[1:], '"'); end >= 0 {
			return s[end+2:]
		}
		return ""
	}
	if end := strings.IndexAny(s, " \t"); end >= 0 {
		return s[end:]
	}
	return ""
}

func contains(l []string, s string) bool { return index(l, s) >= 0 }

func index(l []string, s string) int {
	for i, x := range l {
		if x == s {
			return i
		}
	}
	return -1
}

func joinCmd(prefix string, l []string) string {
	var b strings.Builder
	for _, x := range l {
		b.WriteString(prefix + x + "\n")
	}
	return b.String()
}
