package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"time"
)

//go:embed static
var staticFS embed.FS

type API struct {
	c    *Controller
	auth *Auth
}

func (a *API) Routes() http.Handler {
	mux := http.NewServeMux()
	sub, _ := fs.Sub(staticFS, "static")
	files := http.FileServer(http.FS(sub))
	mux.Handle("GET /", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		files.ServeHTTP(w, r)
	}))

	mux.HandleFunc("POST /api/login", a.login)
	mux.HandleFunc("POST /api/logout", a.authed(a.logout))
	mux.HandleFunc("GET /api/session", a.authed(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]bool{"ok": true, "auth": !a.auth.disabled})
	}))
	mux.HandleFunc("GET /api/state", a.authed(func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, a.c.View()) }))
	mux.HandleFunc("GET /api/events", a.authed(a.events))

	mux.HandleFunc("POST /api/start", a.authed(func(w http.ResponseWriter, r *http.Request) {
		var s Settings
		if !readJSON(w, r, &s) {
			return
		}
		reply(w, nil, a.c.Start(s))
	}))
	mux.HandleFunc("POST /api/stop", a.authed(func(w http.ResponseWriter, r *http.Request) { reply(w, nil, a.c.Stop()) }))
	mux.HandleFunc("POST /api/command", a.authed(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Command string }
		if !readJSON(w, r, &in) {
			return
		}
		out, err := a.c.Command(in.Command)
		reply(w, map[string]string{"output": out}, err)
	}))
	mux.HandleFunc("POST /api/changelevel", a.authed(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Map string }
		if !readJSON(w, r, &in) {
			return
		}
		reply(w, nil, a.c.ChangeMap(in.Map))
	}))
	mux.HandleFunc("POST /api/kick", a.authed(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			UserID int
			Reason string
		}
		if !readJSON(w, r, &in) {
			return
		}
		reply(w, nil, a.c.Kick(in.UserID, in.Reason))
	}))
	mux.HandleFunc("POST /api/ban", a.authed(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ UserID int }
		if !readJSON(w, r, &in) {
			return
		}
		b, err := a.c.BanPlayer(in.UserID)
		reply(w, b, err)
	}))
	mux.HandleFunc("POST /api/bans/add", a.authed(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Value, Name string }
		if !readJSON(w, r, &in) {
			return
		}
		b, err := a.c.AddBan(in.Value, in.Name)
		reply(w, b, err)
	}))
	mux.HandleFunc("POST /api/bans/remove", a.authed(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Value string }
		if !readJSON(w, r, &in) {
			return
		}
		reply(w, nil, a.c.RemoveBan(in.Value))
	}))
	mux.HandleFunc("GET /api/cvars", a.authed(func(w http.ResponseWriter, r *http.Request) {
		cv, err := a.c.Cvars()
		reply(w, cv, err)
	}))
	mux.HandleFunc("POST /api/cvars", a.authed(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Name, Value string }
		if !readJSON(w, r, &in) {
			return
		}
		reply(w, nil, a.c.SetCvar(in.Name, in.Value))
	}))
	mux.HandleFunc("POST /api/bots", a.authed(func(w http.ResponseWriter, r *http.Request) {
		var in BotSettings
		if !readJSON(w, r, &in) {
			return
		}
		reply(w, nil, a.c.UpdateBots(in))
	}))
	return mux
}

// authed requires a session; non-GET requests also need the CSRF header.
func (a *API) authed(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Header.Get(csrfHeader) != "1" {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "missing " + csrfHeader + " header"})
			return
		}
		if !a.auth.Valid(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Please log in."})
			return
		}
		h(w, r)
	}
}

func (a *API) login(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get(csrfHeader) != "1" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "missing " + csrfHeader + " header"})
		return
	}
	var in struct{ Password string }
	if !readJSON(w, r, &in) {
		return
	}
	tok, ok := a.auth.Login(in.Password)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Incorrect password."})
		return
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: tok, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, MaxAge: int(sessionTTL.Seconds()), Secure: r.TLS != nil})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *API) logout(w http.ResponseWriter, r *http.Request) {
	a.auth.Logout(r)
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// events is a Server-Sent Events stream: console backlog, then live console
// lines, state snapshots and message boxes.
func (a *API) events(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", 500)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	ch, backlog := a.c.Subscribe()
	defer a.c.Unsubscribe(ch)
	send := func(e Event) bool {
		b, _ := json.Marshal(e.Data)
		_, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e.Type, b)
		return err == nil
	}
	send(Event{"backlog", backlog})
	send(Event{"state", a.c.View()})
	fl.Flush()
	keep := time.NewTicker(20 * time.Second)
	defer keep.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case e := <-ch:
			if !send(e) {
				return
			}
			// Coalesce bursts (e.g. a map change) into one flush.
		drain:
			for n := 0; n < 200; n++ {
				select {
				case e = <-ch:
					if !send(e) {
						return
					}
				default:
					break drain
				}
			}
			fl.Flush()
		case <-keep.C:
			if !a.auth.Valid(r) {
				return
			}
			fmt.Fprint(w, ": keepalive\n\n")
			fl.Flush()
		}
	}
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeJSON(w, 400, map[string]string{"error": "bad request: " + err.Error()})
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func reply(w http.ResponseWriter, v any, err error) {
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	if v == nil {
		v = map[string]bool{"ok": true}
	}
	writeJSON(w, 200, v)
}
