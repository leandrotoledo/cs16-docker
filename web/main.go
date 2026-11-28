// cs16-web: a small LAN-only web front end for the cs16-docker server, shaped
// like Valve's 2003 HLDS dialog. One binary, one JSON state file.
package main

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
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
	listen := env("CS16WEB_LISTEN", "127.0.0.1:8027")
	if err := checkListen(listen, os.Getenv("CS16WEB_ALLOW_WILDCARD") == "1"); err != nil {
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
		log.Fatal("refusing to start: set CS16WEB_PASSWORD (at least 8 characters). " +
			"This page can start and stop the server and holds its RCON password.")
	}

	logPort, err := strconv.Atoi(env("CS16WEB_LOG_PORT", "27099"))
	if err != nil || logPort < 1024 || logPort > 65535 {
		log.Fatal("CS16WEB_LOG_PORT must be a port number between 1024 and 65535")
	}
	store, err := OpenStore(env("CS16WEB_DATA", "/data"))
	if err != nil {
		log.Fatalf("state: %v", err)
	}
	allowed := map[string]bool{}
	for _, h := range strings.Split(os.Getenv("CS16WEB_ALLOWED_HOSTS"), ",") {
		if h = strings.ToLower(strings.TrimSpace(h)); h != "" {
			allowed[h] = true
		}
	}

	ctl := NewController(Config{
		Container: env("CS16WEB_CONTAINER", "cs16-server"),
		Image:     env("CS16WEB_IMAGE", "cs16-docker:latest"),
		LogPort:   logPort,
	}, NewDocker(env("CS16WEB_DOCKER_SOCKET", "/var/run/docker.sock")), store)
	go ctl.Run()

	api := &API{c: ctl, auth: NewAuth(password)}
	srv := &http.Server{
		Addr:              listen,
		Handler:           guard(allowed, api.Routes()),
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Printf("cs16-web listening on http://%s (LAN only)", listen)
	log.Fatal(srv.ListenAndServe())
}

// checkListen enforces the LAN-only policy at bind time: loopback, private,
// link-local and CGNAT addresses are fine; public addresses are always
// refused; the wildcard address needs an explicit opt-in because on a host
// with a public interface it means "the internet".
func checkListen(addr string, allowWildcard bool) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("CS16WEB_LISTEN=%q: %v", addr, err)
	}
	if _, err := strconv.Atoi(port); err != nil {
		return fmt.Errorf("CS16WEB_LISTEN=%q: bad port", addr)
	}
	if host == "localhost" {
		return nil
	}
	ip := net.ParseIP(host)
	switch {
	case ip == nil:
		return fmt.Errorf("CS16WEB_LISTEN=%q: use an IP address (e.g. 127.0.0.1:8027 or 192.168.1.50:8027)", addr)
	case ip.IsUnspecified():
		if allowWildcard {
			log.Printf("WARNING: listening on all interfaces (CS16WEB_ALLOW_WILDCARD=1); requests from non-LAN addresses are still rejected")
			return nil
		}
		return fmt.Errorf("CS16WEB_LISTEN=%q binds every interface, including public ones. Use this machine's LAN IP (e.g. 192.168.1.50:8027)", addr)
	case !lanIP(ip):
		return fmt.Errorf("CS16WEB_LISTEN=%q is a public address. cs16-web is LAN-only", addr)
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

func jsonInto(raw json.RawMessage, v any) error {
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, v)
}

func deepCopy(m map[string]any) map[string]any {
	b, _ := json.Marshal(m)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}
