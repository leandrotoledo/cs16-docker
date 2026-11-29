package main

// Live event feed via HLDS remote logging (logaddress_add <ip> <port>).
//
// Every Log_Printf line is also sent as a connectionless UDP packet
// (rehlds/engine/sv_log.cpp). With sv_logsecret 0 the payload is
//
//	FF FF FF FF "log L 11/28/2026 - 23:01:02: <message>\n\0"
//
// and with a non-zero sv_logsecret it is
//
//	FF FF FF FF 'S' <secret> "L 11/28/2026 - 23:01:02: <message>\n\0"
//
// We always set a random secret and only accept packets that carry it from
// the game server's own IP, so other hosts cannot inject fake events.

import (
	"bytes"
	"log"
	"net"
	"regexp"
	"strings"
	"sync"
)

type LogFeed struct {
	mu       sync.Mutex
	conn     *net.UDPConn
	bindAddr string
	secret   string
	sourceIP string
	onLine   func(string)
}

func NewLogFeed(onLine func(string)) *LogFeed { return &LogFeed{onLine: onLine} }

// Listen (re)binds the UDP listener on addr ("ip:port"). It is bound to a
// specific interface (the Docker bridge the game server lives on), never to
// the wildcard address.
func (f *LogFeed) Listen(addr string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.conn != nil && f.bindAddr == addr {
		return nil
	}
	if f.conn != nil {
		f.conn.Close()
		f.conn = nil
	}
	ua, err := net.ResolveUDPAddr("udp4", addr)
	if err != nil {
		return err
	}
	c, err := net.ListenUDP("udp4", ua)
	if err != nil {
		return err
	}
	f.conn, f.bindAddr = c, addr
	go f.readLoop(c)
	log.Printf("log feed listening on udp %s", addr)
	return nil
}

// Expect sets which source IP and secret are accepted.
func (f *LogFeed) Expect(sourceIP, secret string) {
	f.mu.Lock()
	f.sourceIP, f.secret = sourceIP, secret
	f.mu.Unlock()
}

func (f *LogFeed) readLoop(c *net.UDPConn) {
	buf := make([]byte, 4096)
	for {
		n, from, err := c.ReadFromUDP(buf)
		if err != nil {
			return // closed by Listen
		}
		f.mu.Lock()
		src, secret := f.sourceIP, f.secret
		f.mu.Unlock()
		if src != "" && from.IP.String() != src {
			continue
		}
		if line, ok := decodeLogPacket(buf[:n], secret); ok {
			f.onLine(line)
		}
	}
}

func decodeLogPacket(p []byte, secret string) (string, bool) {
	if !bytes.HasPrefix(p, oobHeader) {
		return "", false
	}
	s := string(p[4:])
	switch {
	case secret != "" && strings.HasPrefix(s, "S"+secret+"L "):
		s = s[1+len(secret):]
	case secret == "" && strings.HasPrefix(s, "log L "):
		s = s[4:]
	default:
		return "", false
	}
	return strings.TrimRight(s, "\x00\r\n"), true
}

// ---- log line parsing -------------------------------------------------------

type LogEvent struct {
	Kind    string // connect, enter, disconnect, rename, team, kick, map, other
	Player  LogPlayer
	Address string // connect
	NewName string // rename
	Team    string // team
	Map     string // map
}

type LogPlayer struct {
	Name   string
	UserID int
	AuthID string
	Team   string
}

var (
	reLogLine = regexp.MustCompile(`^L \d\d/\d\d/\d{4} - \d\d:\d\d:\d\d: (.*)$`)
	// Lazy name match: the first <uid><authid><team>" sequence ends the name.
	rePlayerAct = regexp.MustCompile(`^"(.*?)<(-?\d+)><([^>]*)><([^>]*)>" (.*)$`)
	reConnected = regexp.MustCompile(`^connected, address "([^"]*)"`)
	reRenamed   = regexp.MustCompile(`^changed name to "(.*)"$`)
	reJoined    = regexp.MustCompile(`^joined team "([^"]*)"`)
	reKick      = regexp.MustCompile(`^Kick: "(.*?)<(-?\d+)><([^>]*)><([^>]*)>" was kicked`)
	reMap       = regexp.MustCompile(`^Started map "([^"]+)"`)
)

// ParseLogLine extracts the events the controller cares about. Everything
// else is still shown verbatim in the Console tab.
func ParseLogLine(line string) LogEvent {
	m := reLogLine.FindStringSubmatch(line)
	if m == nil {
		return LogEvent{Kind: "other"}
	}
	msg := m[1]
	if k := reKick.FindStringSubmatch(msg); k != nil {
		return LogEvent{Kind: "kick", Player: mkPlayer(k[1:5])}
	}
	if mm := reMap.FindStringSubmatch(msg); mm != nil {
		return LogEvent{Kind: "map", Map: mm[1]}
	}
	pm := rePlayerAct.FindStringSubmatch(msg)
	if pm == nil {
		return LogEvent{Kind: "other"}
	}
	p, rest := mkPlayer(pm[1:5]), pm[5]
	switch {
	case reConnected.MatchString(rest):
		return LogEvent{Kind: "connect", Player: p, Address: reConnected.FindStringSubmatch(rest)[1]}
	case rest == "entered the game":
		return LogEvent{Kind: "enter", Player: p}
	case strings.HasPrefix(rest, "disconnected"):
		return LogEvent{Kind: "disconnect", Player: p}
	case reRenamed.MatchString(rest):
		return LogEvent{Kind: "rename", Player: p, NewName: reRenamed.FindStringSubmatch(rest)[1]}
	case reJoined.MatchString(rest):
		return LogEvent{Kind: "team", Player: p, Team: reJoined.FindStringSubmatch(rest)[1]}
	}
	return LogEvent{Kind: "other", Player: p}
}

func mkPlayer(f []string) LogPlayer {
	uid := 0
	for _, c := range f[1] {
		if c >= '0' && c <= '9' {
			uid = uid*10 + int(c-'0')
		}
	}
	return LogPlayer{Name: f[0], UserID: uid, AuthID: f[2], Team: f[3]}
}

// reRconLog matches the engine's own record of rcon commands, which (with
// sv_rcon_condebug 1, the ReHLDS default) includes the password in clear.
var reRconLog = regexp.MustCompile(`^L [^:]+:\d\d:\d\d: (Bad )?Rcon: `)

func isRconLogLine(line string) bool { return reRconLog.MatchString(line) }
