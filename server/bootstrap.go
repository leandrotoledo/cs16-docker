package main

import (
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	adminBlockStart = "; --- BEGIN cs16-docker env admins ---"
	adminBlockEnd   = "; --- END cs16-docker env admins ---"
)

var fastDLExtensions = map[string]bool{
	".bsp": true, ".wad": true, ".wav": true, ".tga": true,
	".spr": true, ".mdl": true, ".bmp": true, ".res": true,
}

// bootstrapContainer performs the one-time container setup on startup:
// RCON secret file, persistent YaPB graph directory, /config overlay,
// FASTDL_URL normalization, and idempotent AMX Mod X admin injection.
func bootstrapContainer(hldsDir string) error {
	cstrikeDir := filepath.Join(hldsDir, "cstrike")
	configMount := env("CONFIG_MOUNT", "/config")
	dataDir := env("DATA_DIR", "/data")

	loadRCONPassword()

	if err := syncYaPBData(cstrikeDir, dataDir); err != nil {
		return fmt.Errorf("sync yapb data: %w", err)
	}

	if dirHasFiles(configMount) {
		log.Printf("syncing config overrides from %s into %s", configMount, cstrikeDir)
		if err := copyDir(configMount, cstrikeDir, func(rel string) bool {
			return filepath.Base(rel) == "README.md"
		}); err != nil {
			return fmt.Errorf("sync config: %w", err)
		}
	}

	if u := os.Getenv("FASTDL_URL"); u != "" && !strings.HasSuffix(u, "/") {
		os.Setenv("FASTDL_URL", u+"/")
	}

	usersIni := filepath.Join(cstrikeDir, "addons", "amxmodx", "configs", "users.ini")
	if err := syncAMXXAdmins(
		usersIni,
		os.Getenv("AMXX_ADMIN_STEAMID"),
		os.Getenv("AMXX_ADMIN_IP"),
		env("AMXX_ADMIN_FLAGS", "abcdefghijklmnopqrstuv"),
	); err != nil {
		return fmt.Errorf("sync amxx admins: %w", err)
	}
	return nil
}

func loadRCONPassword() {
	pw := env("RCON_PASSWORD", "changeme")
	if pwFile := os.Getenv("RCON_PASSWORD_FILE"); pwFile != "" {
		b, err := os.ReadFile(pwFile)
		if err != nil {
			log.Printf("warning: RCON_PASSWORD_FILE=%s: %v", pwFile, err)
		} else {
			pw = strings.TrimRight(string(b), "\r\n")
		}
	}
	os.Setenv("RCON_PASSWORD", pw)
	if pw == "changeme" {
		log.Printf("warning: RCON_PASSWORD is still set to the default \"changeme\"")
	}
}

func dirHasFiles(dir string) bool {
	entries, err := os.ReadDir(dir)
	return err == nil && len(entries) > 0
}

func copyFile(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	// Remove existing target first in case it's a symlink or read-only file.
	_ = os.Remove(dst)
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func copyDir(srcRoot, dstRoot string, skip func(rel string) bool) error {
	return filepath.WalkDir(srcRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(srcRoot, path)
		if err != nil || rel == "." {
			return err
		}
		if skip != nil && skip(rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		dst := filepath.Join(dstRoot, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		// Follow symlinks (matching rsync --copy-links).
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if info.IsDir() {
			return copyDir(path, dst, skip)
		}
		return copyFile(path, dst)
	})
}

func isFastDLAsset(rel string) bool {
	slash := filepath.ToSlash(rel)
	if slash == "addons" || strings.HasPrefix(slash, "addons/") {
		return false
	}
	lower := strings.ToLower(slash)
	lower = strings.TrimSuffix(lower, ".bz2")
	return fastDLExtensions[filepath.Ext(lower)]
}

func syncAMXXAdmins(usersIni, steamIDsCSV, ipsCSV, flags string) error {
	raw, err := os.ReadFile(usersIni)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}

	var kept []string
	skipping := false
	for _, line := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
		if line == adminBlockStart {
			skipping = true
			continue
		}
		if line == adminBlockEnd {
			skipping = false
			continue
		}
		if !skipping {
			kept = append(kept, line)
		}
	}

	var entries []string
	appendCSV := func(csv, mode, label string) {
		for _, part := range strings.Split(csv, ",") {
			item := strings.TrimSpace(part)
			if item == "" {
				continue
			}
			entries = append(entries, fmt.Sprintf(`"%s" "" "%s" "%s"`, item, flags, mode))
			log.Printf("configured AMX Mod X %s admin: %s (flags: %s)", label, item, flags)
		}
	}
	appendCSV(steamIDsCSV, "ce", "SteamID")
	appendCSV(ipsCSV, "de", "IP")

	if len(entries) > 0 {
		for len(kept) > 0 && kept[len(kept)-1] == "" {
			kept = kept[:len(kept)-1]
		}
		kept = append(kept, "", adminBlockStart)
		kept = append(kept, entries...)
		kept = append(kept, adminBlockEnd)
	}

	content := strings.Join(kept, "\n") + "\n"
	tmp, err := os.CreateTemp(filepath.Dir(usersIni), ".users.ini.*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, usersIni)
}

func escapeCfg(v string) string {
	v = strings.ReplaceAll(v, "\r", "")
	v = strings.ReplaceAll(v, "\n", "")
	return strings.ReplaceAll(v, `"`, `\"`)
}

// writeAutoexec writes env/dialog-driven cvars to cstrike/autoexec.cfg so
// spaces in hostname are preserved and config/server.cfg can still override them.
func writeAutoexec(cstrikeDir string, s Settings, rconPassword, svPassword, fastdlURL string) error {
	lan := "1"
	if s.Network == "internet" {
		lan = "0"
	}
	lines := []string{
		"// Auto-generated at every server start by cs16-server",
		fmt.Sprintf(`hostname "%s"`, escapeCfg(s.Name)),
		fmt.Sprintf(`sv_lan "%s"`, escapeCfg(lan)),
		fmt.Sprintf(`rcon_password "%s"`, escapeCfg(rconPassword)),
		fmt.Sprintf(`sv_password "%s"`, escapeCfg(svPassword)),
		fmt.Sprintf(`sv_downloadurl "%s"`, escapeCfg(fastdlURL)),
	}
	return os.WriteFile(filepath.Join(cstrikeDir, "autoexec.cfg"), []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

// syncYaPBData seeds /data/yapb/data from cstrike/addons/yapb/data without
// overwriting already-cached downloaded or auto-analyzed .graph files, then
// replaces cstrike/addons/yapb/data with a symlink into /data.
func syncYaPBData(cstrikeDir, dataDir string) error {
	srcData := filepath.Join(cstrikeDir, "addons", "yapb", "data")
	info, err := os.Lstat(srcData)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	dstData := filepath.Join(dataDir, "yapb", "data")
	for _, sub := range []string{"graph", "logs", "pwf", "train"} {
		if err := os.MkdirAll(filepath.Join(dstData, sub), 0o755); err != nil {
			return err
		}
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil
	}
	if err := filepath.WalkDir(srcData, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcData, path)
		if err != nil || rel == "." {
			return err
		}
		dst := filepath.Join(dstData, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		if _, err := os.Stat(dst); err == nil {
			return nil // preserve existing downloaded/learned graph in /data
		}
		return copyFile(path, dst)
	}); err != nil {
		return err
	}
	if err := os.RemoveAll(srcData); err != nil {
		return err
	}
	return os.Symlink(dstData, srcData)
}

// writeBotsCfg writes cstrike/bots.cfg (executed at the end of server.cfg on
// initial start and every map change) from the persisted Web UI Settings.
func writeBotsCfg(cstrikeDir string, s Settings) error {
	lines := []string{"// Auto-generated by cs16-server"}
	if !s.BotsEnabled {
		lines = append(lines, `yb_quota "0"`)
	} else {
		mode := s.BotQuotaMode
		if mode != "normal" {
			mode = "fill"
		}
		wait := "0"
		if s.BotWaitForPlayer {
			wait = "1"
		}
		lines = append(lines,
			`yb_autovacate "1"`,
			`yb_kick_after_player_connect "1"`,
			fmt.Sprintf(`yb_quota_mode "%s"`, mode),
			fmt.Sprintf(`yb_difficulty "%d"`, s.BotDifficulty),
			fmt.Sprintf(`yb_join_after_player "%s"`, wait),
			fmt.Sprintf(`yb_quota "%d"`, s.BotQuota),
		)
	}
	return os.WriteFile(filepath.Join(cstrikeDir, "bots.cfg"), []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

func hldsArgs(s Settings, extraArgsEnv string, extraCLI []string) []string {
	tags := "cs16-docker,rehlds,amxmodx,quakesounds"
	if s.BotsEnabled {
		tags += ",yapb"
	}
	args := []string{
		"-game", "cstrike",
		"-console",
		"-norestart",
		"-port", strconv.Itoa(s.Port),
		"+ip", "0.0.0.0",
		"+maxplayers", strconv.Itoa(s.MaxPlayers),
		"+map", s.Map,
		"+sv_tags", tags,
	}
	for _, f := range strings.Fields(extraArgsEnv) {
		if f != "-insecure" && f != "-secure" {
			args = append(args, f)
		}
	}
	if !s.Secure {
		args = append(args, "-insecure")
	}
	return append(args, extraCLI...)
}
