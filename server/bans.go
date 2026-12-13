package main

import (
	"errors"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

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

// ipCovers reports whether ban value v (an IPv4 address or CIDR) matches ip.
func ipCovers(v, ip string) bool {
	if _, n, err := net.ParseCIDR(v); err == nil {
		return n.Contains(net.ParseIP(ip))
	}
	return v == ip
}
