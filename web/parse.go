package main

import (
	"net"
	"regexp"
	"strconv"
	"strings"
)

// Player is one row of the Players tab.
type Player struct {
	UserID  int    `json:"userid"`
	Name    string `json:"name"`
	AuthID  string `json:"authid"`
	Team    string `json:"team"`
	Frags   int    `json:"frags"`
	Time    string `json:"time"`
	Ping    int    `json:"ping"`
	Loss    int    `json:"loss"`
	Address string `json:"address"`
	State   string `json:"state"` // "connecting" (log only) or "active" (in status)
}

type StatusInfo struct {
	Hostname   string
	Map        string
	MaxPlayers int
	Players    []Player
}

// Host_Status_f (rehlds/engine/host_cmd.cpp):
//
//	hostname:  CS 1.6 LAN Server
//	map     :  de_dust2 at: 0 x, 0 y, 0 z
//	players :  1 active (12 max)
//	#      name userid uniqueid frag time ping loss adr
//	# 1 "Player" 2 STEAM_ID_LAN   0 01:02    5    0 172.18.0.1:27005
var (
	reStatusHost    = regexp.MustCompile(`(?m)^hostname:\s+(.*)$`)
	reStatusMap     = regexp.MustCompile(`(?m)^map\s+:\s+(\S+)`)
	reStatusPlayers = regexp.MustCompile(`(?m)^players\s+:\s+\d+ active \((\d+) max\)`)
	reStatusRow     = regexp.MustCompile(`^#\s*\d+\s+"(.*)"\s+(\d+)\s+(\S+)\s+(-?\d+)\s+([\d:]+)\s+(\d+)\s+(\d+)(?:\s+(\S+))?\s*$`)
)

func ParseStatus(out string) StatusInfo {
	var s StatusInfo
	if m := reStatusHost.FindStringSubmatch(out); m != nil {
		s.Hostname = strings.TrimSpace(m[1])
	}
	if m := reStatusMap.FindStringSubmatch(out); m != nil {
		s.Map = m[1]
	}
	if m := reStatusPlayers.FindStringSubmatch(out); m != nil {
		s.MaxPlayers, _ = strconv.Atoi(m[1])
	}
	for _, line := range strings.Split(out, "\n") {
		m := reStatusRow.FindStringSubmatch(strings.TrimRight(line, "\r"))
		if m == nil {
			continue
		}
		p := Player{Name: m[1], AuthID: m[3], Time: m[5], Address: m[8], State: "active"}
		p.UserID, _ = strconv.Atoi(m[2])
		p.Frags, _ = strconv.Atoi(m[4])
		p.Ping, _ = strconv.Atoi(m[6])
		p.Loss, _ = strconv.Atoi(m[7])
		s.Players = append(s.Players, p)
	}
	return s
}

// Stats is one sample of the `stats` command:
//
//	CPU   In    Out   Uptime  Users   FPS    Players
//	 0.00  0.00  0.00       3     2  999.83       1
type Stats struct {
	CPU     float64 `json:"cpu"`
	In      float64 `json:"in"`
	Out     float64 `json:"out"`
	Uptime  int     `json:"uptime"` // minutes
	Users   int     `json:"users"`
	FPS     float64 `json:"fps"`
	Players int     `json:"players"`
	At      int64   `json:"at"`
}

func ParseStats(out string) (Stats, bool) {
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) != 7 {
			continue
		}
		var v [7]float64
		ok := true
		for i := range f {
			x, err := strconv.ParseFloat(f[i], 64)
			if err != nil {
				ok = false
				break
			}
			v[i] = x
		}
		if ok {
			return Stats{CPU: v[0], In: v[1], Out: v[2], Uptime: int(v[3]), Users: int(v[4]), FPS: v[5], Players: int(v[6])}, true
		}
	}
	return Stats{}, false
}

// ParseMaps reads `maps *` output (one "name.bsp" per line).
func ParseMaps(out string) []string {
	var maps []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasSuffix(strings.ToLower(line), ".bsp") && !strings.Contains(line, " ") {
			maps = append(maps, strings.TrimSuffix(line, line[len(line)-4:]))
		}
	}
	return maps
}

// ParseCvar reads `"mp_timelimit" is "20"`.
var reCvar = regexp.MustCompile(`"([^"]+)" is "([^"]*)"`)

func ParseCvar(out string) (string, bool) {
	m := reCvar.FindStringSubmatch(out)
	if m == nil {
		return "", false
	}
	return m[2], true
}

var (
	reMapName = regexp.MustCompile(`^[A-Za-z0-9_.\-]{1,60}$`)
	reSteamID = regexp.MustCompile(`^(STEAM|VALVE)_\d:\d:\d+$`)
	reCvarNm  = regexp.MustCompile(`^[A-Za-z0-9_]{1,63}$`)
)

// BanKindFor classifies a Bans-tab entry. In LAN mode (sv_lan 1) every Steam
// client reports the same ID, STEAM_ID_LAN, and SV_CompareUserID compares the
// printed strings, so banning that "ID" would ban everybody; those and the
// other placeholder IDs are refused and the player must be banned by IP.
func BanKindFor(v string) (kind, normalised, problem string) {
	v = strings.TrimSpace(v)
	up := strings.ToUpper(v)
	if reSteamID.MatchString(up) {
		return "id", up, ""
	}
	if strings.HasSuffix(up, "_ID_LAN") || strings.HasSuffix(up, "_ID_PENDING") ||
		up == "BOT" || up == "HLTV" || up == "UNKNOWN" {
		return "", "", v + " is not a unique ID (every LAN player has it). Ban the player's IP address instead."
	}
	if ip := net.ParseIP(v); ip != nil && ip.To4() != nil {
		return "ip", ip.To4().String(), ""
	}
	if _, n, err := net.ParseCIDR(v); err == nil && n.IP.To4() != nil {
		return "ip", n.String(), ""
	}
	return "", "", "Enter a SteamID (STEAM_0:1:12345) or an IPv4 address."
}

// UniqueAuthID reports whether an auth ID identifies exactly one player.
func UniqueAuthID(a string) bool { return reSteamID.MatchString(strings.ToUpper(a)) }

func hostOnly(addr string) string {
	if h, _, err := net.SplitHostPort(addr); err == nil {
		return h
	}
	return addr
}
