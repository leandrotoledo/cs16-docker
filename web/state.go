package main

// All persistent state is one small JSON file: the last launch settings
// (without the RCON password), the ban list, the cached map list and the
// container template. No database.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type Settings struct {
	Name         string `json:"name"`
	Map          string `json:"map"`
	Network      string `json:"network"` // "lan" or "internet"
	MaxPlayers   int    `json:"maxPlayers"`
	Port         int    `json:"port"`
	RCONPassword string `json:"rconPassword,omitempty"` // request only; never stored
	Secure       bool   `json:"secure"`
}

type Ban struct {
	Kind  string    `json:"kind"` // "id" or "ip"
	Value string    `json:"value"`
	Name  string    `json:"name,omitempty"`
	Added time.Time `json:"added"`
}

type persisted struct {
	Settings Settings       `json:"settings"`
	Bans     []Ban          `json:"bans"`
	Maps     []string       `json:"maps"`
	Template map[string]any `json:"template,omitempty"`
}

type Store struct {
	mu   sync.Mutex
	path string
	d    persisted
}

func OpenStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{path: filepath.Join(dir, "state.json")}
	s.d.Settings = Settings{Name: "Counter-Strike 1.6 Server", Map: "de_dust2", Network: "lan", MaxPlayers: 12, Port: 27015, Secure: true}
	b, err := os.ReadFile(s.path)
	if err == nil {
		if err := json.Unmarshal(b, &s.d); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	return s, nil
}

func (s *Store) saveLocked() error {
	b, err := json.MarshalIndent(s.d, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

func (s *Store) Update(fn func(*persisted)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(&s.d)
	return s.saveLocked()
}

func (s *Store) Get() persisted {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.d
	d.Bans = append([]Ban(nil), s.d.Bans...)
	d.Maps = append([]string(nil), s.d.Maps...)
	return d
}
