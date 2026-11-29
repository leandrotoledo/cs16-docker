package main

// One password, one kind of user. Sessions live in memory (restarting the
// binary logs everyone out), cookies are HttpOnly + SameSite=Strict, and
// state-changing requests must carry a custom header that a cross-site form
// or image tag cannot send.

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	cookieName  = "cs16web_session"
	sessionTTL  = 12 * time.Hour
	csrfHeader  = "X-CS16Web"
	maxSessions = 64
)

type Auth struct {
	disabled bool
	passHash [32]byte
	mu       sync.Mutex
	sessions map[string]time.Time
	failures int
	lastFail time.Time
}

func NewAuth(password string) *Auth {
	if password == "" {
		return &Auth{disabled: true, sessions: map[string]time.Time{}}
	}
	return &Auth{passHash: sha256.Sum256([]byte(password)), sessions: map[string]time.Time{}}
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// Login checks the password. Failures are throttled globally: each failure
// in a burst adds a second of delay, capped at 10s.
func (a *Auth) Login(password string) (string, bool) {
	if a.disabled {
		return randomHex(32), true
	}
	a.mu.Lock()
	if time.Since(a.lastFail) > 5*time.Minute {
		a.failures = 0
	}
	delay := time.Duration(a.failures) * time.Second
	a.mu.Unlock()
	if delay > 10*time.Second {
		delay = 10 * time.Second
	}
	time.Sleep(delay)

	h := sha256.Sum256([]byte(password))
	if subtle.ConstantTimeCompare(h[:], a.passHash[:]) != 1 {
		a.mu.Lock()
		a.failures++
		a.lastFail = time.Now()
		a.mu.Unlock()
		time.Sleep(500 * time.Millisecond)
		return "", false
	}
	tok := randomHex(32)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.failures = 0
	now := time.Now()
	for t, exp := range a.sessions {
		if now.After(exp) || len(a.sessions) >= maxSessions {
			delete(a.sessions, t)
		}
	}
	a.sessions[tok] = now.Add(sessionTTL)
	return tok, true
}

func (a *Auth) Valid(r *http.Request) bool {
	if a.disabled {
		return true
	}
	c, err := r.Cookie(cookieName)
	if err != nil {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	exp, ok := a.sessions[c.Value]
	if !ok || time.Now().After(exp) {
		delete(a.sessions, c.Value)
		return false
	}
	return true
}

func (a *Auth) Logout(r *http.Request) {
	if c, err := r.Cookie(cookieName); err == nil {
		a.mu.Lock()
		delete(a.sessions, c.Value)
		a.mu.Unlock()
	}
}

// ---- network policy ----------------------------------------------------------

var cgnat = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

// lanIP is true for loopback, RFC 1918 / ULA, link-local and CGNAT
// (100.64/10, used by Tailscale and similar overlay VPNs).
func lanIP(ip net.IP) bool {
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || cgnat.Contains(ip))
}

// guard rejects requests from non-LAN sources and with unexpected Host
// headers (DNS rebinding), and sets restrictive response headers.
func guard(allowedHosts map[string]bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil || !lanIP(net.ParseIP(host)) {
			http.Error(w, "forbidden: cs16-server only answers LAN addresses", http.StatusForbidden)
			return
		}
		h := r.Host
		if hh, _, err := net.SplitHostPort(h); err == nil {
			h = hh
		}
		h = strings.Trim(strings.ToLower(h), "[]")
		if net.ParseIP(h) == nil && h != "localhost" && !allowedHosts[h] {
			http.Error(w, "forbidden: unknown Host header (add it to WEB_ALLOWED_HOSTS)", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self'; frame-ancestors 'none'; form-action 'self'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}
