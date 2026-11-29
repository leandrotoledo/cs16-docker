package main

// The controller runs inside the cs16-docker container and supervises HLDS
// as a child process (start-hlds.sh -> hlds_run -> hlds_linux). No Docker
// socket: starting and stopping the game server is starting and stopping a
// process, so the page has no more power than the container it lives in.

import (
	"errors"
	"fmt"
	"log"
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

func banFiles(bans []Ban) map[string]string {
	var ids, ips strings.Builder
	for _, b := range bans {
		if b.Kind == "ip" {
			ips.WriteString(banCommand(b) + "\n")
		} else {
			ids.WriteString(banCommand(b) + "\n")
		}
	}
	return map[string]string{"banned.cfg": ids.String(), "listip.cfg": ips.String()}
}

func banCommand(b Ban) string {
	if b.Kind == "ip" {
		return "addip 0 " + b.Value
	}
	return "banid 0 " + b.Value
}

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

// ---- actions -------------------------------------------------------------------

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

func (c *Controller) AddBan(value, name string) (Ban, error) {
	kind, v, problem := BanKindFor(value)
	if problem != "" {
		return Ban{}, errors.New(problem)
	}
	b := Ban{Kind: kind, Value: v, Name: strings.TrimSpace(name), Added: time.Now().UTC()}
	return b, c.addBan(b)
}

func (c *Controller) addBan(b Ban) error {
	if b.Kind == "ip" && ipCovers(b.Value, "127.0.0.1") {
		return errors.New("That range includes 127.0.0.1, which is how this page talks to the server. Banning it would lock cs16-web out.")
	}
	if err := c.store.Update(func(p *persisted) {
		for _, x := range p.Bans {
			if x.Value == b.Value {
				return
			}
		}
		p.Bans = append(p.Bans, b)
	}); err != nil {
		return err
	}
	c.writeBanFiles()
	if c.requireReady() == nil {
		c.Command(banCommand(b))
	}
	c.mu.Lock()
	c.changedLocked()
	c.mu.Unlock()
	return nil
}

func (c *Controller) RemoveBan(value string) error {
	var found *Ban
	if err := c.store.Update(func(p *persisted) {
		for i, x := range p.Bans {
			if x.Value == value {
				found = &x
				p.Bans = append(p.Bans[:i], p.Bans[i+1:]...)
				return
			}
		}
	}); err != nil {
		return err
	}
	if found == nil {
		return errors.New("No such ban.")
	}
	c.writeBanFiles()
	if c.requireReady() == nil {
		if found.Kind == "ip" {
			c.Command("removeip " + found.Value)
		} else {
			c.Command("removeid " + found.Value)
		}
	}
	c.mu.Lock()
	c.changedLocked()
	c.mu.Unlock()
	return nil
}

// writeBanFiles keeps banned.cfg/listip.cfg in step with the JSON list, so
// a map change (server.cfg re-execs them) or a restart applies the same bans.
func (c *Controller) writeBanFiles() {
	for name, body := range banFiles(c.store.Get().Bans) {
		if err := os.WriteFile(filepath.Join(c.cfg.GameDir, name), []byte(body), 0o644); err != nil {
			log.Printf("warning: %v", err)
		}
	}
}

// UpdateBots persists CPU player settings, rewrites cstrike/bots.cfg for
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

// ---- helpers -------------------------------------------------------------------

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// ipCovers reports whether ban value v (an IPv4 address or CIDR) matches ip.
func ipCovers(v, ip string) bool {
	if _, n, err := net.ParseCIDR(v); err == nil {
		return n.Contains(net.ParseIP(ip))
	}
	return v == ip
}
