// Package opencode è l'adattatore «local-api» di OpenCode (ADR 0410 A5, spec monsterterminal-saas.md
// §1.24): dal 2.x ogni client di OpenCode, TUI compresa, parla con un servizio locale di sfondo che
// espone HTTP e SSE. Il connettore si collega allo stesso servizio, ascolta le richieste di permesso
// (permission.asked), le porta alla card come request.context e consegna la risposta con la rotta
// reply. Niente hook, niente lettura del terminale: solo l'API locale. Mai prompt, output o comandi
// nel giornale e nei log: nei log vanno solo gli id (sessione OpenCode, per_…, requestId), l'azione e
// l'esito HTTP.
package opencode

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Password è la password del servizio: non compare mai in un log, in un %v o in un JSON.
type Password string

// String nasconde la password a fmt.
func (Password) String() string { return "***" }

// GoString nasconde la password a %#v.
func (Password) GoString() string { return `"***"` }

// LogValue nasconde la password a slog.
func (Password) LogValue() slog.Value { return slog.StringValue("***") }

// MarshalJSON nasconde la password a encoding/json.
func (Password) MarshalJSON() ([]byte, error) { return []byte(`"***"`), nil }

// authorization è l'header Basic opencode:<password>; vuoto senza password.
func (p Password) authorization() string {
	if p == "" {
		return ""
	}
	return "Basic " + base64.StdEncoding.EncodeToString([]byte("opencode:"+string(p)))
}

// Service è la registrazione del servizio locale (service.json: {id?, version?, url, pid, password?}).
type Service struct {
	URL      string
	PID      int
	Version  string
	Password Password
}

// ServicePath è il file di registrazione: $XDG_STATE_HOME/opencode/service.json, altrimenti
// ~/.local/state/opencode/service.json.
func ServicePath(home, xdgStateHome string) string {
	if xdgStateHome != "" {
		return filepath.Join(xdgStateHome, "opencode", "service.json")
	}
	return filepath.Join(home, ".local", "state", "opencode", "service.json")
}

// ErrNoService: nessun servizio registrato (file assente: OpenCode non è mai partito, oppure gira
// con --standalone o --server e il connettore non ha nulla a cui collegarsi).
var ErrNoService = errors.New("nessun servizio OpenCode registrato")

// ReadService legge e valida il file di registrazione. La url deve essere locale (loopback): il
// servizio di OpenCode lo è sempre, e il connettore non manda la password a un host remoto. loose
// dice se il file è leggibile da altri utenti (OpenCode lo scrive 0600).
func ReadService(path string) (svc Service, loose bool, err error) {
	fi, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Service{}, false, ErrNoService
		}
		return Service{}, false, err
	}
	loose = fi.Mode().Perm()&0o077 != 0
	raw, err := os.ReadFile(path)
	if err != nil {
		return Service{}, loose, err
	}
	var in struct {
		URL      string  `json:"url"`
		PID      int     `json:"pid"`
		Version  string  `json:"version"`
		Password *string `json:"password"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return Service{}, loose, fmt.Errorf("service.json non decodificabile")
	}
	if in.PID <= 0 {
		return Service{}, loose, errors.New("service.json senza pid")
	}
	if err := checkLocalURL(in.URL); err != nil {
		return Service{}, loose, err
	}
	svc = Service{URL: strings.TrimRight(in.URL, "/"), PID: in.PID, Version: in.Version}
	if in.Password != nil {
		svc.Password = Password(*in.Password)
	}
	return svc, loose, nil
}

// checkLocalURL ammette solo http(s) verso loopback o localhost.
func checkLocalURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("service.json con url non valida")
	}
	host := u.Hostname()
	if host == "localhost" {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return errors.New("service.json con url non locale: il connettore si collega solo al servizio di questa macchina")
}

// Alive dice se il processo del servizio esiste ancora (segnale 0).
func Alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// Probe chiede /api/info e accetta il servizio solo se risponde 200 con lo stesso pid del file (come
// fa il client ufficiale): un file stantio di un servizio morto, con una porta riusata da altro, non
// passa.
func Probe(ctx context.Context, client *http.Client, svc Service) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, svc.URL+"/api/info", nil)
	if err != nil {
		return err
	}
	if h := svc.Password.authorization(); h != "" {
		req.Header.Set("Authorization", h)
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("servizio non raggiungibile: %w", redactErr(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("servizio: /api/info HTTP %d", resp.StatusCode)
	}
	var info struct {
		PID     int    `json:"pid"`
		Version string `json:"version"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&info); err != nil {
		return errors.New("servizio: /api/info non decodificabile")
	}
	if info.PID != svc.PID {
		return fmt.Errorf("servizio: pid %d in /api/info, %d nel file", info.PID, svc.PID)
	}
	return nil
}

// redactErr toglie dall'errore di rete l'eventuale url completa (potrebbe portare credenziali in
// forma userinfo): resta il tipo d'errore.
func redactErr(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}
