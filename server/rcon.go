package main

// GoldSrc RCON client.
//
// This is NOT Source RCON (TCP, length-prefixed packets). GoldSrc/ReHLDS speak
// a connectionless UDP challenge-response protocol (rehlds/engine/sv_main.cpp,
// SVC_ServiceChallenge + SV_Rcon):
//
//	-> FF FF FF FF "challenge rcon\n"
//	<- FF FF FF FF "challenge rcon <uint32>\n\0"
//	-> FF FF FF FF "rcon <challenge> \"<password>\" <command>\n"
//	<- FF FF FF FF 'l' <text> \0 \0        (one or more packets)
//
// Output is redirected into a ~1400-byte buffer that is flushed as a packet
// whenever it fills and once more at the end, so a reply is one or more
// packets with no terminator; we read until the socket has been quiet for a
// short while. Replies carry no request id, so commands are serialised.
//
// Failed passwords count towards sv_rcon_maxfailures and get the source IP
// addip-banned, so a bad password latches the client shut until the password
// is changed instead of being retried by background polling.

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

const followUpWait = 60 * time.Millisecond

var (
	ErrBadPassword = errors.New("rcon: bad rcon_password")
	ErrNoReply     = errors.New("rcon: no reply from server")
	oobHeader      = []byte{0xff, 0xff, 0xff, 0xff}
)

type RCON struct {
	mu        sync.Mutex
	addr      string
	password  string
	conn      *net.UDPConn
	challenge string
	locked    bool // set after a bad password; cleared by Configure
}

// Configure points the client at a server and resets any cached socket,
// challenge, and lockout state so a restarted HLDS process starts fresh.
func (r *RCON) Configure(addr, password string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closeLocked()
	r.addr, r.password, r.locked = addr, password, false
}

func (r *RCON) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closeLocked()
	r.addr, r.locked = "", false
}

func (r *RCON) closeLocked() {
	if r.conn != nil {
		r.conn.Close()
		r.conn = nil
	}
	r.challenge = ""
}

// Exec runs one command and returns its console output.
func (r *RCON) Exec(cmd string, timeout time.Duration) (string, error) {
	if strings.ContainsAny(cmd, "\r\n\x00") {
		return "", errors.New("rcon: command may not contain newlines")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.addr == "" {
		return "", errors.New("rcon: server address not known yet")
	}
	if r.locked {
		return "", ErrBadPassword
	}
	if err := r.dialLocked(); err != nil {
		return "", err
	}
	for attempt := 0; attempt < 2; attempt++ {
		if r.challenge == "" {
			if err := r.fetchChallengeLocked(); err != nil {
				return "", err
			}
		}
		out, err := r.sendLocked(cmd, timeout)
		if err != nil {
			return "", err
		}
		switch {
		case strings.HasPrefix(out, "Bad rcon_password.\nBad challenge."):
			r.challenge = "" // challenge expired or server restarted: refresh once
			continue
		case strings.HasPrefix(out, "Bad rcon_password."):
			if attempt == 0 {
				r.challenge = "" // ReHLDS also replies bare "Bad rcon_password." on a stale challenge
				continue
			}
			r.locked = true
			return "", ErrBadPassword
		}
		return out, nil
	}
	return "", errors.New("rcon: server keeps rejecting the challenge")
}

func (r *RCON) dialLocked() error {
	if r.conn != nil {
		return nil
	}
	ua, err := net.ResolveUDPAddr("udp4", r.addr)
	if err != nil {
		return err
	}
	// A connected socket only receives datagrams from the server address.
	c, err := net.DialUDP("udp4", nil, ua)
	if err != nil {
		return err
	}
	r.conn = c
	return nil
}

// drainLocked discards late replies to an earlier, timed-out command so they
// are not mistaken for the answer to the next one.
func (r *RCON) drainLocked() {
	buf := make([]byte, 2048)
	for {
		r.conn.SetReadDeadline(time.Now().Add(time.Millisecond))
		if _, err := r.conn.Read(buf); err != nil {
			return
		}
	}
}

func (r *RCON) fetchChallengeLocked() error {
	r.drainLocked()
	req := append(append([]byte{}, oobHeader...), "challenge rcon\n"...)
	buf := make([]byte, 2048)
	for try := 0; try < 3; try++ {
		if _, err := r.conn.Write(req); err != nil {
			return err
		}
		deadline := time.Now().Add(1500 * time.Millisecond)
		for {
			r.conn.SetReadDeadline(deadline)
			n, err := r.conn.Read(buf)
			if err != nil {
				break // timeout: resend
			}
			if c, ok := parseChallenge(buf[:n]); ok {
				r.challenge = c
				return nil
			}
		}
	}
	return ErrNoReply
}

func parseChallenge(p []byte) (string, bool) {
	if !bytes.HasPrefix(p, oobHeader) {
		return "", false
	}
	s := strings.TrimRight(string(p[4:]), "\x00\n ")
	const prefix = "challenge rcon "
	if !strings.HasPrefix(s, prefix) {
		return "", false
	}
	num := strings.TrimSpace(s[len(prefix):])
	if _, err := strconv.ParseUint(num, 10, 32); err != nil {
		return "", false
	}
	return num, true
}

func (r *RCON) sendLocked(cmd string, timeout time.Duration) (string, error) {
	r.drainLocked()
	pkt := append(append([]byte{}, oobHeader...),
		fmt.Sprintf("rcon %s \"%s\" %s\n", r.challenge, r.password, cmd)...)
	if _, err := r.conn.Write(pkt); err != nil {
		return "", err
	}
	var out strings.Builder
	buf := make([]byte, 4096)
	got := false
	deadline := time.Now().Add(timeout)
	for {
		r.conn.SetReadDeadline(deadline)
		n, err := r.conn.Read(buf)
		if err != nil {
			if got {
				return out.String(), nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				return "", ErrNoReply
			}
			return "", err
		}
		p := buf[:n]
		if !bytes.HasPrefix(p, oobHeader) || len(p) < 5 || p[4] != 'l' {
			continue
		}
		out.WriteString(strings.TrimRight(string(p[5:]), "\x00"))
		got = true
		// The engine flushes every packet of one reply inside the same
		// server frame, so follow-ups arrive back-to-back; a short quiet
		// period means the reply is complete.
		deadline = time.Now().Add(followUpWait)
	}
}

// ValidRCONPassword reports whether a password can be carried inside the
// quoted argument of an rcon packet (the engine tokenizer has no escapes).
func ValidRCONPassword(p string) bool {
	return p != "" && len(p) <= 64 && !strings.ContainsAny(p, "\"\\;\r\n\x00 ")
}
