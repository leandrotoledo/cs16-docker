package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"
)

func (c *Controller) requireReady() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.ready {
		return errors.New("The server is not running.")
	}
	return nil
}

// Command runs a console command typed by the admin and echoes it, with its
// output, into everyone's Console tab.
func (c *Controller) Command(cmd string) (string, error) {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" || len(cmd) > 400 {
		return "", errors.New("Command must be 1-400 characters.")
	}
	if err := c.requireReady(); err != nil {
		return "", err
	}
	out, err := c.rcon.Exec(cmd, 4*time.Second)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.consoleLocked("] " + cmd)
	if err != nil {
		c.consoleLocked(err.Error())
		return "", err
	}
	for _, l := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if l != "" {
			c.consoleLocked(l)
		}
	}
	return out, nil
}

func (c *Controller) ChangeMap(m string) error {
	if !reMapName.MatchString(m) {
		return errors.New("Invalid map name.")
	}
	if maps := c.listMaps(); len(maps) > 0 && !contains(maps, m) {
		return fmt.Errorf("Map %q is not installed.", m)
	}
	_, err := c.Command("changelevel " + m)
	return err
}

func (c *Controller) player(uid int) (Player, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.players[uid]
	if !ok {
		return Player{}, errors.New("That player is no longer connected.")
	}
	return *p, nil
}

func (c *Controller) Kick(uid int, reason string) error {
	if _, err := c.player(uid); err != nil {
		return err
	}
	cmd := fmt.Sprintf("kick #%d", uid)
	if r := strings.Map(func(r rune) rune {
		if r == '"' || r == ';' || r < 32 {
			return -1
		}
		return r
	}, reason); r != "" {
		cmd += ` "` + r + `"`
	}
	_, err := c.Command(cmd)
	if err == nil {
		go func() { time.Sleep(time.Second); c.refreshStatus() }()
	}
	return err
}

// BanPlayer bans a connected player permanently and kicks them. Players with
// a real SteamID are banned by ID; LAN/pending IDs are shared by everyone, so
// those players are banned by IP.
func (c *Controller) BanPlayer(uid int) (Ban, error) {
	p, err := c.player(uid)
	if err != nil {
		return Ban{}, err
	}
	if strings.EqualFold(p.AuthID, "BOT") {
		return Ban{}, errors.New("CPU bots cannot be banned. Disable bots on the Bots tab instead.")
	}
	b := Ban{Name: p.Name, Added: time.Now().UTC()}
	switch {
	case UniqueAuthID(p.AuthID):
		b.Kind, b.Value = "id", strings.ToUpper(p.AuthID)
	case p.Address != "" && net.ParseIP(hostOnly(p.Address)) != nil:
		b.Kind, b.Value = "ip", hostOnly(p.Address)
	default:
		return Ban{}, fmt.Errorf("%s has no unique ID (%s) and no known IP address yet.", p.Name, p.AuthID)
	}
	if err := c.addBan(b); err != nil {
		return Ban{}, err
	}
	return b, c.Kick(uid, "Banned by admin")
}

// future map changes/restarts, and applies them live via RCON if running.
func (c *Controller) UpdateBots(b BotSettings) error {
	if err := b.validate(); err != nil {
		return err
	}
	var updated Settings
	if err := c.store.Update(func(p *persisted) {
		p.Settings.BotsEnabled = b.BotsEnabled
		p.Settings.BotQuotaMode = b.BotQuotaMode
		p.Settings.BotQuota = b.BotQuota
		p.Settings.BotDifficulty = b.BotDifficulty
		p.Settings.BotWaitForPlayer = b.BotWaitForPlayer
		updated = p.Settings
	}); err != nil {
		return err
	}
	if err := os.MkdirAll(c.cfg.GameDir, 0o755); err != nil {
		return fmt.Errorf("preparing game dir: %v", err)
	}
	if err := writeBotsCfg(c.cfg.GameDir, updated); err != nil {
		return fmt.Errorf("writing bots.cfg: %v", err)
	}
	if c.requireReady() == nil {
		var cmds []string
		if !b.BotsEnabled {
			cmds = []string{`yb_quota "0"`, "yb removebots"}
		} else {
			wait := "0"
			if b.BotWaitForPlayer {
				wait = "1"
			}
			cmds = []string{
				`yb_autovacate "1"`,
				`yb_kick_after_player_connect "1"`,
				fmt.Sprintf(`yb_quota_mode "%s"`, b.BotQuotaMode),
				fmt.Sprintf(`yb_difficulty "%d"`, b.BotDifficulty),
				fmt.Sprintf(`yb_join_after_player "%s"`, wait),
				fmt.Sprintf(`yb_quota "%d"`, b.BotQuota),
			}
		}
		for _, cmd := range cmds {
			if _, err := c.Command(cmd); err != nil {
				return err
			}
		}
		go func() { time.Sleep(500 * time.Millisecond); c.refreshStatus() }()
	}
	c.mu.Lock()
	c.changedLocked()
	c.mu.Unlock()
	return nil
}

// Cvars shown on the Configure tab.
var configCvars = []string{
	"hostname", "sv_password", "mp_timelimit", "mp_maxrounds", "mp_winlimit",
	"mp_roundtime", "mp_freezetime", "mp_buytime", "mp_startmoney", "mp_c4timer",
	"mp_friendlyfire", "mp_autoteambalance", "mp_limitteams", "mp_footsteps",
	"mp_flashlight", "sv_alltalk", "sv_voiceenable", "sv_gravity",
	"sv_airaccelerate", "sv_maxspeed", "pausable",
}

type Cvar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

func (c *Controller) Cvars() ([]Cvar, error) {
	if err := c.requireReady(); err != nil {
		return nil, err
	}
	var out []Cvar
	for _, n := range configCvars {
		o, err := c.rcon.Exec(n, 2*time.Second)
		if err != nil {
			return nil, err
		}
		v, _ := ParseCvar(o)
		out = append(out, Cvar{n, v})
	}
	return out, nil
}

func (c *Controller) SetCvar(name, value string) error {
	if !contains(configCvars, name) || !reCvarNm.MatchString(name) {
		return errors.New("That variable cannot be changed here; use the Console tab.")
	}
	if strings.ContainsAny(value, "\";\r\n") || len(value) > 100 {
		return errors.New("Value may not contain quotes or semicolons.")
	}
	_, err := c.Command(fmt.Sprintf(`%s "%s"`, name, value))
	return err
}
