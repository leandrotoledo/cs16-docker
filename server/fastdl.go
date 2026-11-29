package main

import (
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// newFastDLHandler builds an isolated, read-only HTTP handler for GoldSrc
// FastDL downloads under /cstrike/ (plus /healthz). It checks configDir first
// (for user-added maps/WADs) and falls back to stageDir (/opt/steam/fastdl),
// serving only allowlisted public client asset extensions.
func newFastDLHandler(configDir, stageDir string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/healthz" {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			if r.Method == http.MethodGet {
				_, _ = w.Write([]byte("ok\n"))
			}
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/cstrike/") {
			http.NotFound(w, r)
			return
		}
		rel, ok := cleanFastDLRelPath(strings.TrimPrefix(r.URL.Path, "/cstrike/"))
		if !ok || !isFastDLAsset(rel) {
			http.NotFound(w, r)
			return
		}
		for _, root := range []string{configDir, stageDir} {
			if fullPath, found := resolveRegularWithin(root, rel); found {
				w.Header().Set("Cache-Control", "public, max-age=86400")
				w.Header().Set("X-Content-Type-Options", "nosniff")
				http.ServeFile(w, r, fullPath)
				return
			}
		}
		http.NotFound(w, r)
	})
}

func cleanFastDLRelPath(raw string) (string, bool) {
	if raw == "" || strings.HasPrefix(raw, "/") || strings.HasSuffix(raw, "/") || strings.Contains(raw, "\\") {
		return "", false
	}
	for _, seg := range strings.Split(raw, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
			return "", false
		}
	}
	cleaned := path.Clean(raw)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", false
	}
	return cleaned, true
}

func resolveRegularWithin(root, rel string) (string, bool) {
	if root == "" {
		return "", false
	}
	absRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", false
	}
	candidate := filepath.Join(absRoot, filepath.FromSlash(rel))
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", false
	}
	relCheck, err := filepath.Rel(absRoot, resolved)
	if err != nil || relCheck == "." || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return "", false
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	return resolved, true
}
