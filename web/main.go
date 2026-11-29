// cs16-web: a small LAN-only web front end for the cs16-docker server, shaped
// like Valve's 2003 HLDS dialog. It runs inside the server's own container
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

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	log.SetFlags(log.LstdFlags)
	log.SetPrefix("cs16-web: ")
	listen := env("CS16WEB_LISTEN", "127.0.0.1:8027")
	allowWildcard := os.Getenv("CS16WEB_ALLOW_WILDCARD") == "1"
	// Inside the container we listen on the container interface; exposure
	// is decided by the host address the port is published on, which
	// docker-compose.yml passes in as CS16WEB_PUBLISH_IP (from WEB_BIND).
	if pub := os.Getenv("CS16WEB_PUBLISH_IP"); pub != "" {
		if err := checkListen(net.JoinHostPort(pub, "8027"), allowWildcard); err != nil {
			log.Fatalf("refusing to start: WEB_BIND=%s: %v", pub, err)
		}
	} else if err := checkListen(listen, allowWildcard); err != nil {
		log.Fatalf("refusing to start: %v", err)
	}

	password := os.Getenv("CS16WEB_PASSWORD")
	if f := os.Getenv("CS16WEB_PASSWORD_FILE"); f != "" {
		b, err := os.ReadFile(f)
		if err != nil {
			log.Fatalf("refusing to start: %v", err)
		}
		password = strings.TrimRight(string(b), "\r\n")
	}
	if len(password) < 8 {
		log.Fatal("refusing to start: WEB_PASSWORD must be at least 8 characters. " +
			"This page can start and stop the server and holds its RCON password.")
	}

	logPort, err := strconv.Atoi(env("CS16WEB_LOG_PORT", "27099"))
	if err != nil || logPort < 1024 || logPort > 65535 {
		log.Fatal("CS16WEB_LOG_PORT must be a port number between 1024 and 65535")
	}
	port, err := strconv.Atoi(env("PORT", "27015"))
	if err != nil {
		log.Fatal("PORT must be a number")
	}
	store, err := OpenStore(env("CS16WEB_DATA", "/data"), envDefaults(port))
	if err != nil {
		log.Fatalf("state: %v", err)
	}
	allowed := map[string]bool{}
	for _, h := range strings.Split(os.Getenv("CS16WEB_ALLOWED_HOSTS"), ",") {
		if h = strings.ToLower(strings.TrimSpace(h)); h != "" {
			allowed[h] = true
		}
	}

	hldsDir := env("HLDS_DIR", "/opt/steam/hlds")
	var extra []string
	for i, a := range os.Args {
		if a == "--" {
			extra = os.Args[i+1:]
			break
		}
	}
	ctl := NewController(Config{
		GameDir:       filepath.Join(hldsDir, "cstrike"),
		StartScript:   filepath.Join(hldsDir, "start-hlds.sh"),
		ExtraCLI:      extra,
		Port:          port,
		LogPort:       logPort,
		StoppedMarker: env("CS16WEB_STOPPED_MARKER", "/tmp/cs16web.stopped"),
	}, store)
	if err := ctl.feed.Listen(net.JoinHostPort("127.0.0.1", strconv.Itoa(logPort))); err != nil {
		log.Fatalf("log feed: %v", err)
	}
	go ctl.Run()

	// Bring the server back up with the container unless it was stopped
	// from the page last time.
	if st := store.Get(); st.Running {
		if err := ctl.Start(st.Settings); err != nil {
			log.Printf("autostart: %v", err)
		}
	} else {
		os.WriteFile(ctl.cfg.StoppedMarker, nil, 0o644)
		log.Printf("server was stopped from the web page; waiting for Start Server")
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

	api := &API{c: ctl, auth: NewAuth(password)}
	srv := &http.Server{
		Addr:              listen,
		Handler:           guard(allowed, api.Routes()),
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Printf("web front end on http://%s (published on %s, LAN only)", listen, env("CS16WEB_PUBLISH_IP", "-"))
	log.Fatal(srv.ListenAndServe())
}

// envDefaults fills the dialog on first boot from the same variables the
// plain (no web) mode uses.
func envDefaults(port int) Settings {
	maxp, err := strconv.Atoi(env("MAX_PLAYERS", "10"))
	if err != nil {
		maxp = 10
	}
	network := "lan"
	if os.Getenv("SV_LAN") == "0" {
		network = "internet"
	}
	return Settings{
		Name: env("SERVER_NAME", "CS 1.6 LAN Server"), Map: env("START_MAP", "de_dust2"),
		Network: network, MaxPlayers: maxp, Port: port,
		Secure: !strings.Contains(" "+os.Getenv("EXTRA_ARGS")+" ", " -insecure "),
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
		return fmt.Errorf("%q: use an IP address (e.g. 127.0.0.1:8027 or 192.168.1.50:8027)", addr)
	case ip.IsUnspecified():
		if allowWildcard {
			log.Printf("WARNING: listening on all interfaces (CS16WEB_ALLOW_WILDCARD=1); requests from non-LAN addresses are still rejected")
			return nil
		}
		return fmt.Errorf("%q binds every interface, including public ones. Use this machine's LAN IP (e.g. 192.168.1.50:8027)", addr)
	case !lanIP(ip):
		return fmt.Errorf("%q is a public address. cs16-web is LAN-only", addr)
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
