package main

import (
	"errors"
	"fmt"
	"log"
	"strconv"
	"time"
)

// ---- monitor loop --------------------------------------------------------------

func (c *Controller) Run() {
	for {
		c.tick()
		time.Sleep(time.Second)
	}
}

func (c *Controller) tick() {
	c.mu.Lock()
	phase, ready, authFailed := c.phase, c.ready, c.authFailed
	c.mu.Unlock()
	switch {
	case phase != "starting" && phase != "running", authFailed:
		return
	case !ready:
		c.setup()
	default:
		c.poll()
	}
}

// setup runs once per server start, as soon as RCON answers.
func (c *Controller) setup() {
	out, err := c.rcon.Exec("status", 1500*time.Millisecond)
	if err != nil {
		c.mu.Lock()
		if errors.Is(err, ErrBadPassword) {
			c.authFailed = true
			c.lastErr = "The server rejected the RCON password (is rcon_password set in ./config/server.cfg?). Remove it there so the password from the dialog applies."
			c.messageLocked("RCON", c.lastErr)
			c.changedLocked()
		} else if c.phase == "starting" && !c.startedAt.IsZero() && c.lastErr == "" && time.Since(c.startedAt) >= 30*time.Second {
			c.lastErr = "HLDS has not answered RCON after 30s. Check `docker logs` for startup errors."
			c.changedLocked()
		}
		c.mu.Unlock()
		return // still booting
	}

	secret := strconv.FormatUint(uint64(1+randUint32()%2000000000), 10)
	c.feed.Expect("127.0.0.1", secret)
	// sv_rcon_condebug 0 stops ReHLDS logging our rcon packets (password
	// included) into its log files and back into our own feed.
	var notes []string
	for _, cmd := range []string{"sv_rcon_condebug 0", "sv_logsecret " + secret, "log on",
		fmt.Sprintf("logaddress_add 127.0.0.1 %d", c.cfg.LogPort)} {
		if _, err := c.rcon.Exec(cmd, 2*time.Second); err != nil {
			notes = append(notes, "cs16-web: "+cmd+": "+err.Error())
		}
	}
	notes = append(notes, fmt.Sprintf("cs16-web: remote logging to 127.0.0.1:%d enabled", c.cfg.LogPort))
	c.applyBans()

	st := ParseStatus(out)
	c.mu.Lock()
	if c.phase == "starting" {
		c.ready, c.phase, c.lastErr = true, "running", ""
	}
	c.applyStatusLocked(st)
	c.lastAssert = time.Now()
	c.consoleLocked(notes...)
	c.changedLocked()
	c.mu.Unlock()
	log.Printf("HLDS is up on %s", st.Map)
}

func (c *Controller) applyBans() {
	for _, b := range c.store.Get().Bans {
		c.rcon.Exec(banCommand(b), 2*time.Second)
	}
}

// poll refreshes ping/frags and statistics while someone is watching, and
// periodically re-asserts the log address (cheap, idempotent).
func (c *Controller) poll() {
	c.mu.Lock()
	watching := len(c.subs) > 0
	now := time.Now()
	doStatus := watching && now.Sub(c.lastStatus) >= 10*time.Second
	doStats := watching && now.Sub(c.lastStats) >= 5*time.Second
	doAssert := now.Sub(c.lastAssert) >= time.Minute
	c.mu.Unlock()

	if doAssert {
		c.rcon.Exec(fmt.Sprintf("logaddress_add 127.0.0.1 %d", c.cfg.LogPort), 2*time.Second)
		c.mu.Lock()
		c.lastAssert = now
		c.mu.Unlock()
	}
	if doStats {
		if out, err := c.rcon.Exec("stats", 2*time.Second); err == nil {
			if s, ok := ParseStats(out); ok {
				s.At = now.Unix()
				c.mu.Lock()
				c.stats = append(c.stats, s)
				if len(c.stats) > 120 {
					c.stats = c.stats[len(c.stats)-120:]
				}
				c.lastStats = now
				c.changedLocked()
				c.mu.Unlock()
			}
		}
	}
	if doStatus {
		c.refreshStatus()
	}
}

func (c *Controller) refreshStatus() {
	out, err := c.rcon.Exec("status", 2*time.Second)
	if err != nil {
		return
	}
	c.mu.Lock()
	c.applyStatusLocked(ParseStatus(out))
	c.lastStatus = time.Now()
	c.changedLocked()
	c.mu.Unlock()
}

// applyStatusLocked merges `status` (authoritative for spawned players, and
// the only source of ping/loss/frags) with players known only from log
// events (still connecting, not yet listed by status).
func (c *Controller) applyStatusLocked(st StatusInfo) {
	if st.Hostname != "" {
		c.hostname = st.Hostname
	}
	if st.Map != "" {
		c.curMap = st.Map
	}
	if st.MaxPlayers > 0 {
		c.maxPlayers = st.MaxPlayers
	}
	next := map[int]*Player{}
	for i := range st.Players {
		p := st.Players[i]
		if old, ok := c.players[p.UserID]; ok {
			if p.Address == "" {
				p.Address = old.Address
			}
			p.Team = old.Team
		}
		next[p.UserID] = &p
	}
	for id, p := range c.players {
		if _, ok := next[id]; !ok && p.State == "connecting" {
			next[id] = p
		}
	}
	c.players = next
}

// ---- log events ----------------------------------------------------------------

func (c *Controller) onLogLine(line string) {
	if isRconLogLine(line) {
		return
	}
	ev := ParseLogLine(line)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.consoleLocked(line)
	p := ev.Player
	switch ev.Kind {
	case "connect":
		c.players[p.UserID] = &Player{UserID: p.UserID, Name: p.Name, AuthID: p.AuthID,
			Address: ev.Address, State: "connecting", Time: "00:00"}
	case "enter":
		if pl, ok := c.players[p.UserID]; ok {
			pl.State, pl.Name = "active", p.Name
		} else {
			c.players[p.UserID] = &Player{UserID: p.UserID, Name: p.Name, AuthID: p.AuthID, State: "active"}
		}
	case "disconnect", "kick":
		delete(c.players, p.UserID)
	case "rename":
		if pl, ok := c.players[p.UserID]; ok {
			pl.Name = ev.NewName
		}
	case "team":
		if pl, ok := c.players[p.UserID]; ok {
			pl.Team = ev.Team
		}
	case "map":
		c.curMap = ev.Map
		c.lastStatus = time.Now().Add(-8 * time.Second) // re-read status shortly
	default:
		return
	}
	c.changedLocked()
}
