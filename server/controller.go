package main

// The controller runs inside the cs16-docker container and supervises HLDS
// as a child process (start-hlds.sh -> hlds_run -> hlds_linux). No Docker
// socket: starting and stopping the game server is starting and stopping a
// process, so the page has no more power than the container it lives in.

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type Config struct {
	HLDSDir       string   // /opt/steam/hlds
	GameDir       string   // /opt/steam/hlds/cstrike
	ExtraCLI      []string // container arguments, passed through to hlds_run
	Port          int      // PORT: fixed by the container's port mapping
	LogPort       int      // loopback UDP port for the log feed
	StoppedMarker string   // tells healthcheck the stop was intentional
}

type Event struct {
	Type string `json:"type"` // backlog | console | state | message
	Data any    `json:"data"`
}

type Message struct {
	Title string `json:"title"`
	Text  string `json:"text"`
}

type Controller struct {
	cfg   Config
	rcon  *RCON
	feed  *LogFeed
	store *Store

	mu          sync.Mutex
	phase       string // stopped | starting | running | stopping
	ready       bool   // rcon reachable and remote logging configured
	cmd         *exec.Cmd
	intentional bool // the current process is being stopped on purpose
	startedAt   time.Time
	hostname    string
	curMap      string
	maxPlayers  int
	players     map[int]*Player
	stats       []Stats
	lastErr     string
	authFailed  bool
	console     []string
	subs        map[chan Event]struct{}
	lastStatus  time.Time
	lastStats   time.Time
	lastAssert  time.Time
}

func NewController(cfg Config, store *Store) *Controller {
	c := &Controller{cfg: cfg, rcon: &RCON{}, store: store,
		phase: "stopped", players: map[int]*Player{}, subs: map[chan Event]struct{}{}}
	c.feed = NewLogFeed(c.onLogLine)
	return c
}

// ---- pub/sub -----------------------------------------------------------------

func (c *Controller) Subscribe() (chan Event, []string) {
	ch := make(chan Event, 512)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.subs[ch] = struct{}{}
	return ch, append([]string(nil), c.console...)
}

func (c *Controller) Unsubscribe(ch chan Event) {
	c.mu.Lock()
	delete(c.subs, ch)
	c.mu.Unlock()
}

func (c *Controller) publishLocked(e Event) {
	for ch := range c.subs {
		select {
		case ch <- e:
		default: // slow client: it will resync from the next state event
		}
	}
}

func (c *Controller) consoleLocked(lines ...string) {
	for _, l := range lines {
		c.console = append(c.console, l)
		c.publishLocked(Event{"console", l})
	}
	if over := len(c.console) - 1000; over > 0 {
		c.console = append([]string(nil), c.console[over:]...)
	}
}

func (c *Controller) messageLocked(title, text string) {
	c.publishLocked(Event{"message", Message{title, text}})
}

func (c *Controller) changedLocked() { c.publishLocked(Event{"state", c.viewLocked()}) }

// ---- state view --------------------------------------------------------------

type StateView struct {
	Phase      string   `json:"phase"`
	Ready      bool     `json:"ready"`
	Error      string   `json:"error"`
	Settings   Settings `json:"settings"`
	Hostname   string   `json:"hostname"`
	Map        string   `json:"map"`
	MaxPlayers int      `json:"maxPlayers"`
	Players    []Player `json:"players"`
	Bans       []Ban    `json:"bans"`
	Maps       []string `json:"maps"`
	Stats      []Stats  `json:"stats"`
	StartedAt  string   `json:"startedAt"`
}

func (c *Controller) View() StateView {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.viewLocked()
}

func (c *Controller) viewLocked() StateView {
	p := c.store.Get()
	v := StateView{Phase: c.phase, Ready: c.ready, Error: c.lastErr, Settings: p.Settings,
		Hostname: c.hostname, Map: c.curMap, MaxPlayers: c.maxPlayers, Bans: p.Bans,
		Maps: c.listMaps(), Stats: append([]Stats{}, c.stats...)}
	v.Settings.RCONPassword = ""
	v.Settings.Port = c.cfg.Port
	if !c.startedAt.IsZero() {
		v.StartedAt = c.startedAt.UTC().Format(time.RFC3339)
	}
	v.Players = []Player{}
	for _, pl := range c.players {
		v.Players = append(v.Players, *pl)
	}
	sort.Slice(v.Players, func(i, j int) bool { return v.Players[i].UserID < v.Players[j].UserID })
	if v.Bans == nil {
		v.Bans = []Ban{}
	}
	return v
}

// listMaps reads cstrike/maps/*.bsp straight from disk, so the dialog has
// the real list (including maps added under ./config) even while stopped.
func (c *Controller) listMaps() []string {
	files, _ := filepath.Glob(filepath.Join(c.cfg.GameDir, "maps", "*.bsp"))
	maps := []string{}
	for _, f := range files {
		maps = append(maps, strings.TrimSuffix(filepath.Base(f), ".bsp"))
	}
	sort.Strings(maps)
	return maps
}

// ---- process lifecycle ---------------------------------------------------------

var reEnvSafe = regexp.MustCompile(`^[^"\r\n\x00]{1,63}$`)

type BotSettings struct {
	BotsEnabled      bool   `json:"botsEnabled"`
	BotQuotaMode     string `json:"botQuotaMode"`
	BotQuota         int    `json:"botQuota"`
	BotDifficulty    int    `json:"botDifficulty"`
	BotWaitForPlayer bool   `json:"botWaitForPlayer"`
}

func (b *BotSettings) validate() error {
	b.BotQuotaMode = strings.ToLower(strings.TrimSpace(b.BotQuotaMode))
	switch {
	case b.BotQuotaMode != "fill" && b.BotQuotaMode != "normal":
		return errors.New("Bot Mode must be fill or normal.")
	case b.BotQuota < 1 || b.BotQuota > 32:
		return errors.New("Bot count must be between 1 and 32.")
	case b.BotDifficulty < 0 || b.BotDifficulty > 4:
		return errors.New("Bot Difficulty must be between 0 (Beginner) and 4 (Expert).")
	}
	return nil
}

func (s *Settings) botSettings() BotSettings {
	return BotSettings{
		BotsEnabled:      s.BotsEnabled,
		BotQuotaMode:     s.BotQuotaMode,
		BotQuota:         s.BotQuota,
		BotDifficulty:    s.BotDifficulty,
		BotWaitForPlayer: s.BotWaitForPlayer,
	}
}

func (s *Settings) validate() error {
	s.Name = strings.TrimSpace(s.Name)
	switch {
	case !reEnvSafe.MatchString(s.Name):
		return errors.New("Server Name must be 1-63 characters and may not contain quotes.")
	case !reMapName.MatchString(s.Map):
		return errors.New("Choose a map.")
	case s.Network != "lan" && s.Network != "internet":
		return errors.New("Network must be LAN or Internet.")
	case s.MaxPlayers < 2 || s.MaxPlayers > 32:
		return errors.New("Max. players must be between 2 and 32.")
	case s.RCONPassword != "" && !ValidRCONPassword(s.RCONPassword):
		return errors.New("RCON Password may not contain spaces, quotes, backslashes or semicolons.")
	}
	bs := s.botSettings()
	if err := bs.validate(); err != nil {
		return err
	}
	s.BotQuotaMode = bs.BotQuotaMode
	return nil
}

// Start launches HLDS with the dialog's settings.
func (c *Controller) Start(s Settings) error {
	if err := s.validate(); err != nil {
		return err
	}
	if maps := c.listMaps(); len(maps) > 0 && !contains(maps, s.Map) {
		return fmt.Errorf("Map %q is not installed on the server.", s.Map)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.phase != "stopped" {
		return errors.New("The server is already running.")
	}
	password := s.RCONPassword
	if password == "" {
		// Keep the operator's RCON_PASSWORD (for in-game rcon) unless it is
		// unset or the insecure default; HLDS refuses rcon with an empty one.
		if env := os.Getenv("RCON_PASSWORD"); env != "" && env != "changeme" && ValidRCONPassword(env) {
			password = env
		} else {
			password = randomHex(12)
		}
	}
	// Bans go in before the first packet: server.cfg execs these files.
	for name, body := range banFiles(c.store.Get().Bans) {
		if err := os.WriteFile(filepath.Join(c.cfg.GameDir, name), []byte(body), 0o644); err != nil {
			return fmt.Errorf("writing %s: %v", name, err)
		}
	}

	s.Port = c.cfg.Port
	if err := writeAutoexec(c.cfg.GameDir, s, password, os.Getenv("SV_PASSWORD"), os.Getenv("FASTDL_URL")); err != nil {
		return fmt.Errorf("writing autoexec.cfg: %v", err)
	}
	if err := writeBotsCfg(c.cfg.GameDir, s); err != nil {
		return fmt.Errorf("writing bots.cfg: %v", err)
	}

	args := hldsArgs(s, os.Getenv("EXTRA_ARGS"), c.cfg.ExtraCLI)
	cmd := exec.Command(filepath.Join(c.cfg.HLDSDir, "hlds_run"), args...)
	cmd.Dir = c.cfg.HLDSDir
	cmd.Env = launchEnv(os.Environ(), s, password)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr // `docker logs` keeps the real console
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("starting HLDS: %v", err)
	}
	os.Remove(c.cfg.StoppedMarker)

	c.cmd, c.intentional = cmd, false
	c.resetLocked()
	c.phase, c.startedAt, c.lastErr = "starting", time.Now(), ""
	c.rcon.Configure(net.JoinHostPort("127.0.0.1", strconv.Itoa(c.cfg.Port)), password)
	c.console = nil // a fresh console per server run, as in the original
	c.publishLocked(Event{"backlog", []string{}})
	c.consoleLocked(fmt.Sprintf("cs16-server: starting %q on %s (pid %d)", s.Name, s.Map, cmd.Process.Pid))
	c.changedLocked()

	stored := s
	stored.RCONPassword, stored.Port = "", c.cfg.Port
	c.store.Update(func(p *persisted) { p.Settings, p.Running = stored, true })
	go c.wait(cmd)
	return nil
}

func (c *Controller) wait(cmd *exec.Cmd) {
	err := cmd.Wait()
	code := cmd.ProcessState.ExitCode()
	syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // reap anything left in the group
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cmd != cmd {
		return
	}
	if !c.intentional {
		c.lastErr = fmt.Sprintf("The server process exited (exit code %d). See `docker logs` for its output.", code)
		if err != nil && code < 0 {
			c.lastErr = "The server process died: " + err.Error()
		}
		c.messageLocked("Server stopped", c.lastErr)
	}
	c.cmd = nil
	c.resetLocked()
	c.consoleLocked("cs16-web: server process exited")
	c.changedLocked()
}

func (c *Controller) resetLocked() {
	c.phase, c.ready, c.authFailed = "stopped", false, false
	c.startedAt, c.hostname, c.curMap = time.Time{}, "", ""
	c.players = map[int]*Player{}
	c.stats = nil
	c.rcon.Close()
}

// Stop shuts HLDS down: SIGTERM to its process group, SIGKILL after 10s.
func (c *Controller) Stop() error {
	if err := c.stop(true); err != nil {
		return err
	}
	c.store.Update(func(p *persisted) { p.Running = false })
	os.WriteFile(c.cfg.StoppedMarker, nil, 0o644)
	return nil
}

// Shutdown stops HLDS because the container is stopping; the "running"
// preference is kept so the server comes back with the container.
func (c *Controller) Shutdown() {
	if c.stop(false) == nil {
		for i := 0; i < 120; i++ {
			c.mu.Lock()
			done := c.cmd == nil
			c.mu.Unlock()
			if done {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
}

func (c *Controller) stop(announce bool) error {
	c.mu.Lock()
	cmd := c.cmd
	if cmd == nil || c.phase == "stopping" {
		c.mu.Unlock()
		return errors.New("The server is not running.")
	}
	c.intentional, c.phase, c.ready = true, "stopping", false
	c.rcon.Close()
	if announce {
		c.consoleLocked("cs16-web: stopping server")
	}
	c.changedLocked()
	c.mu.Unlock()

	pgid := cmd.Process.Pid
	syscall.Kill(-pgid, syscall.SIGTERM)
	go func() {
		time.Sleep(10 * time.Second)
		c.mu.Lock()
		still := c.cmd == cmd
		c.mu.Unlock()
		if still {
			syscall.Kill(-pgid, syscall.SIGKILL)
		}
	}()
	return nil
}

// launchEnv overrides the variables start-hlds.sh reads with the dialog's
// settings. PORT is left alone: it must match the container's port mapping.
func launchEnv(base []string, s Settings, password string) []string {
	lan := "1"
	if s.Network == "internet" {
		lan = "0"
	}
	var extra []string
	for _, kv := range base {
		if v, ok := strings.CutPrefix(kv, "EXTRA_ARGS="); ok {
			for _, f := range strings.Fields(v) {
				if f != "-insecure" && f != "-secure" {
					extra = append(extra, f)
				}
			}
		}
	}
	if !s.Secure {
		extra = append(extra, "-insecure")
	}
	set := map[string]string{
		"SERVER_NAME": s.Name, "START_MAP": s.Map, "MAX_PLAYERS": strconv.Itoa(s.MaxPlayers),
		"SV_LAN": lan, "RCON_PASSWORD": password, "EXTRA_ARGS": strings.Join(extra, " "),
	}
	var env []string
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if _, over := set[k]; over || k == "RCON_PASSWORD_FILE" || strings.HasPrefix(k, "WEB_PASSWORD") {
			continue // the game server never sees the web login password
		}
		env = append(env, kv)
	}
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		env = append(env, k+"="+set[k])
	}
	return env
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
