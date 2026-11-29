// cs16-server: integrated supervisor, healthcheck, and 2003 HLDS-style web UI
// for cs16-docker. Runs inside the server container, performs one-time setup,
// and supervises HLDS as a child process. One binary, one JSON state file.
package main

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const defaultStoppedMarker = "/tmp/cs16server.stopped"

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func inContainer() bool {
	_, err := os.Stat("/.dockerenv")
	return err == nil
}

func main() {
	log.SetFlags(log.LstdFlags)
	log.SetPrefix("cs16-server: ")

	port, err := strconv.Atoi(env("PORT", "27015"))
	if err != nil || port < 1 || port > 65535 {
		log.Fatal("PORT must be a valid port number")
	}
	stoppedMarker := env("STOPPED_MARKER", defaultStoppedMarker)

	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(runHealthcheck(port, stoppedMarker))
	}

	hldsDir := env("HLDS_DIR", "/opt/steam/hlds")
	if err := bootstrapContainer(hldsDir); err != nil {
		log.Fatalf("bootstrap: %v", err)
	}

	webBind := env("WEB_BIND", "127.0.0.1")
	webPort := env("WEB_PORT", "8027")
	allowWildcard := os.Getenv("WEB_ALLOW_WILDCARD") == "1"
	if err := checkListen(net.JoinHostPort(webBind, webPort), allowWildcard); err != nil {
		log.Fatalf("refusing to start: WEB_BIND=%s: %v", webBind, err)
	}

	password, err := resolveWebPassword(webBind)
	if err != nil {
		log.Fatalf("refusing to start: %v", err)
	}

	logPort, err := strconv.Atoi(env("WEB_LOG_PORT", "27099"))
	if err != nil || logPort < 1024 || logPort > 65535 {
		log.Fatal("WEB_LOG_PORT must be a port number between 1024 and 65535")
	}

	store, err := OpenStore(env("DATA_DIR", "/data"), envDefaults(port))
	if err != nil {
		log.Fatalf("state: %v", err)
	}
	allowed := map[string]bool{}
	for _, h := range strings.Split(os.Getenv("WEB_ALLOWED_HOSTS"), ",") {
		if h = strings.ToLower(strings.TrimSpace(h)); h != "" {
			allowed[h] = true
		}
	}

	var extra []string
	for i, a := range os.Args {
		if a == "--" {
			extra = os.Args[i+1:]
			break
		}
	}
	ctl := NewController(Config{
		HLDSDir:       hldsDir,
		GameDir:       filepath.Join(hldsDir, "cstrike"),
		ExtraCLI:      extra,
		Port:          port,
		LogPort:       logPort,
		StoppedMarker: stoppedMarker,
	}, store)
	if err := ctl.feed.Listen(net.JoinHostPort("127.0.0.1", strconv.Itoa(logPort))); err != nil {
		log.Fatalf("log feed: %v", err)
	}
	go ctl.Run()

	// The Start Dedicated Server dialog is authoritative: first boot starts
	// stopped; subsequent restarts restore whatever state was last chosen.
	if st := store.Get(); st.Running {
		if err := ctl.Start(st.Settings); err != nil {
			log.Printf("autostart: %v", err)
		}
	} else {
		_ = os.WriteFile(ctl.cfg.StoppedMarker, nil, 0o644)
		log.Printf("waiting for Start Server on http://%s", net.JoinHostPort(webBind, webPort))
	}

	// docker stop: shut HLDS down cleanly before exiting.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		<-sig
		log.Printf("stopping")
		ctl.Shutdown()
		os.Exit(0)
	}()

	fastdlPort, err := strconv.Atoi(env("FASTDL_PORT", "8080"))
	if err != nil || fastdlPort < 0 || fastdlPort > 65535 {
		log.Fatal("FASTDL_PORT must be 0 (disabled) or a port number between 1 and 65535")
	}
	if fastdlPort > 0 {
		fastdlAddr := net.JoinHostPort("0.0.0.0", strconv.Itoa(fastdlPort))
		fastdlSrv := &http.Server{
			Addr:              fastdlAddr,
			Handler:           newFastDLHandler(env("CONFIG_MOUNT", "/config"), env("FASTDL_STAGE", "/opt/steam/fastdl")),
			ReadHeaderTimeout: 10 * time.Second,
		}
		go func() {
			log.Printf("FastDL HTTP server on http://%s/cstrike/", fastdlAddr)
			if err := fastdlSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Fatalf("fastdl server: %v", err)
			}
		}()
	} else {
		log.Printf("built-in FastDL disabled (FASTDL_PORT=0)")
	}

	// Inside Docker the host port mapping (WEB_BIND) controls exposure; outside
	// Docker we bind directly to WEB_BIND.
	listenAddr := net.JoinHostPort(webBind, webPort)
	if inContainer() {
		listenAddr = net.JoinHostPort("0.0.0.0", webPort)
	}

	api := &API{c: ctl, auth: NewAuth(password)}
	srv := &http.Server{
		Addr:              listenAddr,
		Handler:           guard(allowed, api.Routes()),
		ReadHeaderTimeout: 10 * time.Second,
	}
	if password == "" {
		log.Printf("web UI on http://%s (localhost only, no login password)", net.JoinHostPort(webBind, webPort))
	} else {
		log.Printf("web UI on http://%s (LAN only, password required)", net.JoinHostPort(webBind, webPort))
	}
	log.Fatal(srv.ListenAndServe())
}

// resolveWebPassword loads WEB_PASSWORD / WEB_PASSWORD_FILE. When unset,
// passwordless access is allowed on loopback only; any non-loopback WEB_BIND
// requires an explicit password of at least 8 characters.
func resolveWebPassword(webBind string) (string, error) {
	password := os.Getenv("WEB_PASSWORD")
	if f := os.Getenv("WEB_PASSWORD_FILE"); f != "" {
		b, err := os.ReadFile(f)
		if err != nil {
			return "", err
		}
		password = strings.TrimRight(string(b), "\r\n")
	}
	if password == "" {
		if !isLoopbackHost(webBind) {
			return "", fmt.Errorf("WEB_PASSWORD (at least 8 characters) is required when WEB_BIND=%s is not localhost", webBind)
		}
		return "", nil
	}
	if len(password) < 8 {
		return "", fmt.Errorf("WEB_PASSWORD must be at least 8 characters")
	}
	return password, nil
}

// envDefaults fills the dialog on first boot from the container's environment.
func envDefaults(port int) Settings {
	maxp, err := strconv.Atoi(env("MAX_PLAYERS", "10"))
	if err != nil {
		maxp = 10
	}
	network := "lan"
	if os.Getenv("SV_LAN") == "0" {
		network = "internet"
	}
	botsEnabled := os.Getenv("BOTS_ENABLED") == "1" || strings.EqualFold(os.Getenv("BOTS_ENABLED"), "true")
	botMode := strings.ToLower(strings.TrimSpace(env("BOT_QUOTA_MODE", "fill")))
	if botMode != "fill" && botMode != "normal" {
		botMode = "fill"
	}
	botQuota, err := strconv.Atoi(env("BOT_QUOTA", "8"))
	if err != nil || botQuota < 1 || botQuota > 32 {
		botQuota = 8
	}
	botDiff, err := strconv.Atoi(env("BOT_DIFFICULTY", "2"))
	if err != nil || botDiff < 0 || botDiff > 4 {
		botDiff = 2
	}
	waitEnv := strings.TrimSpace(env("BOT_JOIN_AFTER_PLAYER", "1"))
	botWait := waitEnv != "0" && !strings.EqualFold(waitEnv, "false")
	return Settings{
		Name: env("SERVER_NAME", "CS 1.6 LAN Server"), Map: env("START_MAP", "de_dust2"),
		Network: network, MaxPlayers: maxp, Port: port,
		Secure:           !strings.Contains(" "+os.Getenv("EXTRA_ARGS")+" ", " -insecure "),
		BotsEnabled:      botsEnabled,
		BotQuotaMode:     botMode,
		BotQuota:         botQuota,
		BotDifficulty:    botDiff,
		BotWaitForPlayer: botWait,
	}
}

// checkListen enforces the LAN-only policy at bind time: loopback, private,
// link-local and CGNAT addresses are fine; public addresses are always
// refused; the wildcard address needs an explicit opt-in because on a host
// with a public interface it means "the internet".
func checkListen(addr string, allowWildcard bool) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("%q: %v", addr, err)
	}
	if _, err := strconv.Atoi(port); err != nil {
		return fmt.Errorf("%q: bad port", addr)
	}
	if host == "localhost" {
		return nil
	}
	ip := net.ParseIP(host)
	switch {
	case ip == nil:
		return fmt.Errorf("%q: use an IP address (e.g. 127.0.0.1 or 192.168.1.50)", addr)
	case ip.IsUnspecified():
		if allowWildcard {
			log.Printf("WARNING: listening on all interfaces (WEB_ALLOW_WILDCARD=1); requests from non-LAN addresses are still rejected")
			return nil
		}
		return fmt.Errorf("%q binds every interface, including public ones. Use this machine's LAN IP (e.g. 192.168.1.50)", addr)
	case !lanIP(ip):
		return fmt.Errorf("%q is a public address. cs16-server is LAN-only", addr)
	}
	return nil
}

func randUint32() uint32 {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return binary.BigEndian.Uint32(b[:])
}
