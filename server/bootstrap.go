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
// RCON secret file, /config overlay, /fastdl sync, FASTDL_URL normalization,
// and idempotent AMX Mod X admin injection.
func bootstrapContainer(hldsDir string) error {
	cstrikeDir := filepath.Join(hldsDir, "cstrike")
	configMount := env("CONFIG_MOUNT", "/config")
	fastdlStage := env("FASTDL_STAGE", "/opt/steam/fastdl")
	fastdlMount := env("FASTDL_MOUNT", "/fastdl")

	loadRCONPassword()

	if dirHasFiles(configMount) {
		log.Printf("syncing config overrides from %s into %s", configMount, cstrikeDir)
		if err := copyDir(configMount, cstrikeDir, func(rel string) bool {
			return filepath.Base(rel) == "README.md"
		}); err != nil {
			return fmt.Errorf("sync config: %w", err)
		}
	}

	if err := syncFastDL(fastdlStage, fastdlMount, configMount); err != nil {
		return fmt.Errorf("sync fastdl: %w", err)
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

func isWritableDir(dir string) bool {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	f, err := os.CreateTemp(dir, ".write-probe-*")
	if err != nil {
		return false
	}
	name := f.Name()
	f.Close()
	os.Remove(name)
	return true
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

func syncFastDL(stageDir, mountDir, configMount string) error {
	if !isWritableDir(mountDir) || !dirHasFiles(stageDir) {
		return nil
	}
	log.Printf("syncing FastDL assets into %s", mountDir)
	// Clear previous staged contents (never removing mountDir itself).
	entries, err := os.ReadDir(mountDir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(mountDir, e.Name())); err != nil {
			return err
		}
	}
	if err := copyDir(stageDir, mountDir, nil); err != nil {
		return err
	}
	if !dirHasFiles(configMount) {
		return nil
	}
	return filepath.WalkDir(configMount, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(configMount, path)
		if err != nil || rel == "." {
			return err
		}
		slash := filepath.ToSlash(rel)
		if d.IsDir() {
			if slash == "addons" || strings.HasPrefix(slash, "addons/") {
				return filepath.SkipDir
			}
			return nil
		}
		if !isFastDLAsset(rel) {
			return nil
		}
		return copyFile(path, filepath.Join(mountDir, rel))
	})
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

func hldsArgs(s Settings, extraArgsEnv string, extraCLI []string) []string {
	args := []string{
		"-game", "cstrike",
		"-console",
		"-norestart",
		"-port", strconv.Itoa(s.Port),
		"+ip", "0.0.0.0",
		"+maxplayers", strconv.Itoa(s.MaxPlayers),
		"+map", s.Map,
		"+sv_tags", "cs16-docker,rehlds,amxmodx,quakesounds",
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
