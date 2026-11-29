package main

// All persistent state is one small JSON file: the last launch settings
// (without the RCON password), whether the server should be running, and
// the ban list. No database.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type Settings struct {
	Name             string `json:"name"`
	Map              string `json:"map"`
	Network          string `json:"network"` // "lan" or "internet"
	MaxPlayers       int    `json:"maxPlayers"`
	Port             int    `json:"port"`
	RCONPassword     string `json:"rconPassword,omitempty"` // request only; never stored
	Secure           bool   `json:"secure"`
	BotsEnabled      bool   `json:"botsEnabled"`
	BotQuotaMode     string `json:"botQuotaMode"`     // "fill" or "normal"
	BotQuota         int    `json:"botQuota"`         // 1..32
	BotDifficulty    int    `json:"botDifficulty"`    // 0..4 (Beginner..Expert)
	BotWaitForPlayer bool   `json:"botWaitForPlayer"` // yb_join_after_player
}

type Ban struct {
	Kind  string    `json:"kind"` // "id" or "ip"
	Value string    `json:"value"`
	Name  string    `json:"name,omitempty"`
	Added time.Time `json:"added"`
}

type persisted struct {
	Settings Settings `json:"settings"`
	Running  bool     `json:"running"` // start HLDS when the container starts
	Bans     []Ban    `json:"bans"`
}

type Store struct {
	mu   sync.Mutex
	path string
	d    persisted
}

func (s *Settings) normalizeBotDefaults() {
	if s.BotQuota == 0 {
		s.BotQuotaMode = "fill"
		s.BotQuota = 8
		s.BotDifficulty = 2
		s.BotWaitForPlayer = true
		return
	}
	if s.BotQuotaMode != "fill" && s.BotQuotaMode != "normal" {
		s.BotQuotaMode = "fill"
	}
	if s.BotDifficulty < 0 || s.BotDifficulty > 4 {
		s.BotDifficulty = 2
	}
}

// OpenStore loads state.json, or starts from defaults (normally taken from
// the container's environment) waiting for Start Server in the dialog.
func OpenStore(dir string, defaults Settings) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	defaults.normalizeBotDefaults()
	s := &Store{path: filepath.Join(dir, "state.json")}
	s.d.Settings, s.d.Running = defaults, false
	b, err := os.ReadFile(s.path)
	if err == nil {
		if err := json.Unmarshal(b, &s.d); err != nil {
			return nil, err
		}
		s.d.Settings.normalizeBotDefaults()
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
	return d
}
