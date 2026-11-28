package main

import (
	"errors"
	"fmt"
	"log"
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const cstrikeDir = "/opt/steam/hlds/cstrike"

type Config struct {
	Container string
	Image     string
	LogPort   int
}

type Event struct {
	Type string `json:"type"` // console | state | message
	Data any    `json:"data"`
}

type Message struct {
	Title string `json:"title"`
	Text  string `json:"text"`
}

type Controller struct {
	cfg    Config
	docker *Docker
	rcon   *RCON
	feed   *LogFeed
	store  *Store

	mu         sync.Mutex
	phase      string // stopped | starting | running | stopping
	busy       bool   // a start/stop request is in flight
	ready      bool   // rcon reachable and remote logging configured
	startedAt  string // container State.StartedAt we configured for
	serverIP   string
	gateway    string
	hostname   string
	curMap     string
	maxPlayers int
	players    map[int]*Player
	stats      []Stats
	lastErr    string
	authFailed bool
	console    []string
	subs       map[chan Event]struct{}
	lastStatus time.Time
	lastStats  time.Time
	lastAssert time.Time
}

func NewController(cfg Config, d *Docker, store *Store) *Controller {
	c := &Controller{cfg: cfg, docker: d, rcon: &RCON{}, store: store,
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
		Maps: p.Maps, Stats: append([]Stats(nil), c.stats...), StartedAt: c.startedAt}
	v.Settings.RCONPassword = ""
	for _, pl := range c.players {
		v.Players = append(v.Players, *pl)
	}
	sort.Slice(v.Players, func(i, j int) bool { return v.Players[i].UserID < v.Players[j].UserID })
	if v.Bans == nil {
		v.Bans = []Ban{}
	}
	if v.Players == nil {
		v.Players = []Player{}
	}
	if v.Stats == nil {
		v.Stats = []Stats{}
	}
	if v.Maps == nil {
		v.Maps = []string{}
	}
	return v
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
	busy := c.busy
	c.mu.Unlock()
	if busy {
		return
	}
	info, err := c.docker.Inspect(c.cfg.Container)
	if err != nil && !errors.Is(err, ErrNotFound) {
		c.mu.Lock()
		if c.lastErr != err.Error() {
			c.lastErr = err.Error()
			c.changedLocked()
		}
		c.mu.Unlock()
		return
	}
	if info == nil || !info.State.Running {
		c.mu.Lock()
		if c.phase != "stopped" {
			if info != nil && c.phase != "stopping" {
				c.lastErr = fmt.Sprintf("The server process exited (exit code %d). Check `docker logs %s`.", info.State.ExitCode, c.cfg.Container)
				c.messageLocked("Server stopped", c.lastErr)
			}
			c.resetLocked()
			c.changedLocked()
		}
		c.mu.Unlock()
		return
	}

	c.mu.Lock()
	if info.State.StartedAt != c.startedAt {
		// New container or restarted by Docker's restart policy: reconfigure.
		c.resetLocked()
		c.startedAt = info.State.StartedAt
		c.phase = "starting"
		c.serverIP, c.gateway = info.Addr()
		port := info.Env("PORT")
		if port == "" {
			port = "27015"
		}
		c.rcon.Configure(net.JoinHostPort(c.serverIP, port), info.Env("RCON_PASSWORD"))
		c.changedLocked()
	}
	ready, authFailed := c.ready, c.authFailed
	c.mu.Unlock()

	if authFailed {
		return
	}
	if !ready {
		c.setup()
		return
	}
	c.poll()
}

func (c *Controller) resetLocked() {
	c.phase, c.ready, c.authFailed = "stopped", false, false
	c.startedAt, c.hostname, c.curMap = "", "", ""
	c.players = map[int]*Player{}
	c.stats = nil
	c.rcon.Close()
	c.feed.Expect("", "") // keep the socket, accept nothing until reconfigured
}

// setup runs once per container start, as soon as RCON answers.
func (c *Controller) setup() {
	out, err := c.rcon.Exec("status", 1500*time.Millisecond)
	if err != nil {
		if errors.Is(err, ErrBadPassword) {
			c.mu.Lock()
			c.authFailed = true
			c.lastErr = "The server rejected the RCON password. Stop the server and start it again from this page so the password is known."
			c.messageLocked("RCON", c.lastErr)
			c.changedLocked()
			c.mu.Unlock()
		}
		return // still booting
	}

	c.mu.Lock()
	ip, gw := c.serverIP, c.gateway
	c.mu.Unlock()

	secret := strconv.FormatUint(uint64(1+randUint32()%2000000000), 10)
	logAddr := net.JoinHostPort(gw, strconv.Itoa(c.cfg.LogPort))
	var notes []string
	if err := c.feed.Listen(logAddr); err != nil {
		notes = append(notes, "cs16-web: cannot listen for logs on "+logAddr+": "+err.Error())
	} else {
		c.feed.Expect(ip, secret)
		// sv_rcon_condebug 0 stops ReHLDS logging our rcon packets (password
		// included) into its log files and back into our own feed.
		for _, cmd := range []string{"sv_rcon_condebug 0", "sv_logsecret " + secret, "log on",
			fmt.Sprintf("logaddress_add %s %d", gw, c.cfg.LogPort)} {
			if _, err := c.rcon.Exec(cmd, 2*time.Second); err != nil {
				notes = append(notes, "cs16-web: "+cmd+": "+err.Error())
			}
		}
		notes = append(notes, "cs16-web: remote logging to "+logAddr+" enabled")
	}
	c.applyBans()

	maps := []string{}
	if mo, err := c.rcon.Exec("maps *", 3*time.Second); err == nil {
		maps = ParseMaps(mo)
		sort.Strings(maps)
		if len(maps) > 0 {
			c.store.Update(func(p *persisted) { p.Maps = maps })
		}
	}

	st := ParseStatus(out)
	c.mu.Lock()
	c.ready, c.phase, c.lastErr = true, "running", ""
	c.applyStatusLocked(st)
	c.lastAssert = time.Now()
	c.consoleLocked(notes...)
	c.changedLocked()
	c.mu.Unlock()
	log.Printf("connected to %s (%s), %d maps", ip, st.Map, len(maps))
}

func (c *Controller) applyBans() {
	for _, b := range c.store.Get().Bans {
		c.rcon.Exec(banCommand(b), 2*time.Second)
	}
	c.rcon.Exec("writeip", 2*time.Second)
	c.rcon.Exec("writeid", 2*time.Second)
}

func banCommand(b Ban) string {
	if b.Kind == "ip" {
		return "addip 0 " + b.Value
	}
	return "banid 0 " + b.Value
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
	gw := c.gateway
	c.mu.Unlock()

	if doAssert {
		c.rcon.Exec(fmt.Sprintf("logaddress_add %s %d", gw, c.cfg.LogPort), 2*time.Second)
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

var reEnvSafe = regexp.MustCompile(`^[^"\r\n\x00]{1,63}$`)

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
	case s.Port < 1024 || s.Port > 65535:
		return errors.New("UDP Port must be between 1024 and 65535.")
	case s.RCONPassword != "" && !ValidRCONPassword(s.RCONPassword):
		return errors.New("RCON Password may not contain spaces, quotes, backslashes or semicolons.")
	}
	return nil
}

func (c *Controller) Start(s Settings) error {
	if err := s.validate(); err != nil {
		return err
	}
	if maps := c.store.Get().Maps; len(maps) > 0 && !contains(maps, s.Map) {
		return fmt.Errorf("Map %q is not installed on the server.", s.Map)
	}
	c.mu.Lock()
	if c.busy || c.phase != "stopped" {
		c.mu.Unlock()
		return errors.New("The server is already running.")
	}
	c.busy, c.phase, c.lastErr = true, "starting", ""
	c.console = nil // a fresh console per server run, as in the original
	c.publishLocked(Event{"backlog", []string{}})
	c.consoleLocked(fmt.Sprintf("cs16-web: starting %q on %s, port %d/udp", s.Name, s.Map, s.Port))
	c.changedLocked()
	c.mu.Unlock()

	go func() {
		err := c.startContainer(s)
		c.mu.Lock()
		defer c.mu.Unlock()
		c.busy = false
		if err != nil {
			c.phase, c.lastErr = "stopped", err.Error()
			c.messageLocked("Start Server", err.Error())
			c.consoleLocked("cs16-web: " + err.Error())
		}
		c.changedLocked()
	}()
	return nil
}

func (c *Controller) startContainer(s Settings) error {
	if s.RCONPassword == "" {
		// HLDS refuses all rcon with an empty password, and we need rcon.
		s.RCONPassword = randomHex(12)
	}
	info, err := c.docker.Inspect(c.cfg.Container)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	var tmpl map[string]any
	if info != nil {
		if info.State.Running {
			return errors.New("The server container is already running.")
		}
		tmpl = templateFromContainer(info)
	} else if t := c.store.Get().Template; t != nil {
		tmpl = t
	} else {
		tmpl = map[string]any{"Image": c.cfg.Image, "Tty": true, "OpenStdin": true,
			"HostConfig": map[string]any{"RestartPolicy": map[string]any{"Name": "no"}}}
	}
	body := applySettings(deepCopy(tmpl), s)
	if info != nil {
		if err := c.docker.Remove(info.ID); err != nil {
			return err
		}
	}
	id, err := c.docker.Create(c.cfg.Container, body)
	if err != nil {
		return err
	}
	// Bans go in before the first packet: server.cfg execs these files.
	if err := c.docker.PutFiles(id, cstrikeDir, banFiles(c.store.Get().Bans)); err != nil {
		log.Printf("warning: could not pre-seed ban files: %v", err)
	}
	if err := c.docker.Start(id); err != nil {
		return err
	}
	stored := s
	stored.RCONPassword = ""
	return c.store.Update(func(p *persisted) { p.Settings, p.Template = stored, tmpl })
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

// templateFromContainer turns an inspected container (normally the one
// `docker compose up` created) into a create request, so volumes, networks,
// labels and restart policy are kept exactly as compose defined them.
func templateFromContainer(ci *ContainerInfo) map[string]any {
	var cfg, hc map[string]any
	_ = jsonInto(ci.Raw["Config"], &cfg)
	_ = jsonInto(ci.Raw["HostConfig"], &hc)
	delete(cfg, "Hostname")
	delete(cfg, "Domainname")
	// The template is persisted: never write the old RCON password to disk.
	if env, ok := cfg["Env"].([]any); ok {
		var kept []any
		for _, kv := range env {
			if !strings.HasPrefix(fmt.Sprint(kv), "RCON_PASSWORD=") {
				kept = append(kept, kv)
			}
		}
		cfg["Env"] = kept
	}
	body := cfg
	body["HostConfig"] = hc
	eps := map[string]any{}
	short := ci.ID
	if len(short) > 12 {
		short = short[:12]
	}
	for name, n := range ci.NetworkSettings.Networks {
		ep := map[string]any{}
		var aliases []string
		for _, a := range n.Aliases {
			if a != short && a != ci.ID {
				aliases = append(aliases, a)
			}
		}
		if len(aliases) > 0 && name != "bridge" && name != "host" {
			ep["Aliases"] = aliases
		}
		eps[name] = ep
	}
	if hc["NetworkMode"] != "host" && len(eps) > 0 {
		body["NetworkingConfig"] = map[string]any{"EndpointsConfig": eps}
	}
	return body
}

func applySettings(body map[string]any, s Settings) map[string]any {
	env := map[string]string{}
	var order []string
	if list, ok := body["Env"].([]any); ok {
		for _, kv := range list {
			k, v, _ := strings.Cut(fmt.Sprint(kv), "=")
			if _, seen := env[k]; !seen {
				order = append(order, k)
			}
			env[k] = v
		}
	}
	set := func(k, v string) {
		if _, seen := env[k]; !seen {
			order = append(order, k)
		}
		env[k] = v
	}
	lan := "1"
	if s.Network == "internet" {
		lan = "0"
	}
	set("SERVER_NAME", s.Name)
	set("START_MAP", s.Map)
	set("MAX_PLAYERS", strconv.Itoa(s.MaxPlayers))
	set("PORT", strconv.Itoa(s.Port))
	set("SV_LAN", lan)
	set("RCON_PASSWORD", s.RCONPassword)
	delete(env, "RCON_PASSWORD_FILE") // would override the password we set
	var extra []string
	for _, f := range strings.Fields(env["EXTRA_ARGS"]) {
		if f != "-insecure" && f != "-secure" {
			extra = append(extra, f)
		}
	}
	if !s.Secure {
		extra = append(extra, "-insecure")
	}
	set("EXTRA_ARGS", strings.Join(extra, " "))
	var list []any
	for _, k := range order {
		if v, ok := env[k]; ok {
			list = append(list, k+"="+v)
		}
	}
	body["Env"] = list

	// Publish the chosen port; keep any other published ports (e.g. 26900)
	// and keep the host IP the old game port was bound to.
	hc, _ := body["HostConfig"].(map[string]any)
	if hc == nil {
		hc = map[string]any{}
		body["HostConfig"] = hc
	}
	oldBind, _ := hc["PortBindings"].(map[string]any)
	oldPort := ""
	if exposed, ok := body["ExposedPorts"].(map[string]any); ok {
		for k := range exposed {
			if strings.HasSuffix(k, "/udp") && (oldPort == "" || k < oldPort) && k != "26900/udp" {
				oldPort = strings.TrimSuffix(k, "/udp")
			}
		}
	}
	hostIP := ""
	if b, ok := oldBind[oldPort+"/udp"].([]any); ok && len(b) > 0 {
		if m, ok := b[0].(map[string]any); ok {
			hostIP, _ = m["HostIp"].(string)
		}
	}
	bind := map[string]any{}
	exposed := map[string]any{}
	for k, v := range oldBind {
		if oldPort != "" && (k == oldPort+"/udp" || k == oldPort+"/tcp") {
			continue
		}
		bind[k] = v
		exposed[k] = map[string]any{}
	}
	p := strconv.Itoa(s.Port)
	for _, proto := range []string{"udp", "tcp"} {
		bind[p+"/"+proto] = []any{map[string]any{"HostIp": hostIP, "HostPort": p}}
		exposed[p+"/"+proto] = map[string]any{}
	}
	hc["PortBindings"] = bind
	body["ExposedPorts"] = exposed
	return body
}

func (c *Controller) Stop() error {
	c.mu.Lock()
	if c.busy || c.phase == "stopped" {
		c.mu.Unlock()
		return errors.New("The server is not running.")
	}
	c.busy, c.phase = true, "stopping"
	c.consoleLocked("cs16-web: stopping server")
	c.changedLocked()
	c.mu.Unlock()
	go func() {
		err := c.docker.Stop(c.cfg.Container, 10)
		c.mu.Lock()
		defer c.mu.Unlock()
		c.busy = false
		c.resetLocked()
		if err != nil && !errors.Is(err, ErrNotFound) {
			c.lastErr = err.Error()
			c.messageLocked("Stop Server", err.Error())
		}
		c.changedLocked()
	}()
	return nil
}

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
	if maps := c.store.Get().Maps; len(maps) > 0 && !contains(maps, m) {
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
	if b.Kind == "ip" {
		c.mu.Lock()
		gw := c.gateway
		c.mu.Unlock()
		if gw != "" && ipCovers(b.Value, gw) {
			return fmt.Errorf("%s is the Docker host itself: everyone playing on this machine appears as %s, "+
				"and so does this page's RCON connection. Banning it would lock cs16-web out of the server.", b.Value, gw)
		}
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
	if c.requireReady() == nil {
		c.Command(banCommand(b))
		c.Command(map[string]string{"ip": "writeip", "id": "writeid"}[b.Kind])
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
	if c.requireReady() == nil {
		if found.Kind == "ip" {
			c.Command("removeip " + found.Value)
			c.Command("writeip")
		} else {
			c.Command("removeid " + found.Value)
			c.Command("writeid")
		}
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

// ipCovers reports whether ban value v (an IPv4 address or CIDR) matches ip.
func ipCovers(v, ip string) bool {
	if _, n, err := net.ParseCIDR(v); err == nil {
		return n.Contains(net.ParseIP(ip))
	}
	return v == ip
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
