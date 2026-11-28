package main

// Minimal Docker Engine API client over the unix socket: just the handful of
// calls needed to recreate, start, stop and inspect one container. Using the
// official SDK would add ~40 modules for six HTTP requests.

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Docker struct {
	hc *http.Client
}

var ErrNotFound = errors.New("docker: no such container")

func NewDocker(socket string) *Docker {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
	}
	return &Docker{hc: &http.Client{Transport: tr}}
}

func (d *Docker) do(method, path string, q url.Values, body io.Reader, ctype string, timeout time.Duration) (*http.Response, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	u := "http://docker" + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		cancel()
		return nil, err
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	resp, err := d.hc.Do(req)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("docker: %w", err)
	}
	resp.Body = &cancelBody{resp.Body, cancel}
	if resp.StatusCode == 404 && strings.HasPrefix(path, "/containers/") && !strings.HasSuffix(path, "/create") {
		resp.Body.Close()
		return nil, ErrNotFound
	}
	if resp.StatusCode >= 300 && resp.StatusCode != 304 {
		defer resp.Body.Close()
		var e struct{ Message string }
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if json.Unmarshal(b, &e) == nil && e.Message != "" {
			return nil, fmt.Errorf("docker: %s", e.Message)
		}
		return nil, fmt.Errorf("docker: %s %s: HTTP %d", method, path, resp.StatusCode)
	}
	return resp, nil
}

type cancelBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *cancelBody) Close() error { err := c.ReadCloser.Close(); c.cancel(); return err }

func (d *Docker) doJSON(method, path string, q url.Values, in, out any, timeout time.Duration) error {
	var body io.Reader
	ctype := ""
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body, ctype = bytes.NewReader(b), "application/json"
	}
	resp, err := d.do(method, path, q, body, ctype, timeout)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

// ContainerInfo is the subset of GET /containers/{id}/json we read. Raw keeps
// the full Config/HostConfig so a container can be recreated faithfully.
type ContainerInfo struct {
	ID    string
	Name  string
	State struct {
		Status     string
		Running    bool
		ExitCode   int
		Error      string
		StartedAt  string
		FinishedAt string
	}
	Config struct {
		Image string
		Env   []string
	}
	HostConfig struct {
		NetworkMode string
	}
	NetworkSettings struct {
		Networks map[string]struct {
			IPAddress string
			Gateway   string
			Aliases   []string
		}
	}
	Raw map[string]json.RawMessage `json:"-"`
}

func (c *ContainerInfo) Env(key string) string {
	for _, kv := range c.Config.Env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == key {
			return v
		}
	}
	return ""
}

// Addr returns the container's IP and the host-side gateway IP on its first
// network (or loopback for network_mode: host).
func (c *ContainerInfo) Addr() (ip, gateway string) {
	if c.HostConfig.NetworkMode == "host" {
		return "127.0.0.1", "127.0.0.1"
	}
	best := ""
	for name, n := range c.NetworkSettings.Networks {
		if n.IPAddress == "" {
			continue
		}
		if best == "" || name < best { // deterministic choice
			best, ip, gateway = name, n.IPAddress, n.Gateway
		}
	}
	return ip, gateway
}

func (d *Docker) Inspect(name string) (*ContainerInfo, error) {
	resp, err := d.do("GET", "/containers/"+url.PathEscape(name)+"/json", nil, nil, "", 10*time.Second)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	var ci ContainerInfo
	if err := json.Unmarshal(b, &ci); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &ci.Raw); err != nil {
		return nil, err
	}
	return &ci, nil
}

func (d *Docker) Create(name string, body map[string]any) (string, error) {
	var out struct{ Id string }
	err := d.doJSON("POST", "/containers/create", url.Values{"name": {name}}, body, &out, 30*time.Second)
	return out.Id, err
}

func (d *Docker) Start(id string) error {
	return d.doJSON("POST", "/containers/"+url.PathEscape(id)+"/start", nil, nil, nil, 30*time.Second)
}

func (d *Docker) Stop(id string, grace int) error {
	return d.doJSON("POST", "/containers/"+url.PathEscape(id)+"/stop",
		url.Values{"t": {fmt.Sprint(grace)}}, nil, nil, time.Duration(grace+20)*time.Second)
}

func (d *Docker) Remove(id string) error {
	return d.doJSON("DELETE", "/containers/"+url.PathEscape(id), url.Values{"force": {"1"}}, nil, nil, 30*time.Second)
}

// PutFiles writes small files into a (created, not yet started) container.
func (d *Docker) PutFiles(id, dir string, files map[string]string) error {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for name, content := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o666, Size: int64(len(content)), ModTime: time.Now()}); err != nil {
			return err
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	resp, err := d.do("PUT", "/containers/"+url.PathEscape(id)+"/archive", url.Values{"path": {dir}}, &buf, "application/x-tar", 30*time.Second)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// ListDir returns the names of regular files directly inside dir, read from
// the container filesystem (works on stopped containers). Only tar headers
// are kept; contents are streamed past.
func (d *Docker) ListDir(id, dir string) ([]string, error) {
	resp, err := d.do("GET", "/containers/"+url.PathEscape(id)+"/archive", url.Values{"path": {dir}}, nil, "", 2*time.Minute)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	tr := tar.NewReader(resp.Body)
	var names []string
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return names, nil
		}
		if err != nil {
			return names, err
		}
		parts := strings.Split(strings.TrimSuffix(h.Name, "/"), "/")
		if len(parts) == 2 && (h.Typeflag == tar.TypeReg || h.Typeflag == tar.TypeSymlink) {
			names = append(names, parts[1])
		}
	}
}
