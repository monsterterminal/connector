// Test di corrispondenza a spec §1.21 (modalità dei permessi, 02/12/2026): l'hook UserPromptSubmit di
// Claude Code in una modalità che non chiede (auto, bypassPermissions, dontAsk) blocca il prompt con il
// codice 2 e il messaggio del contratto su stderr, senza mandare nulla al connettore; con ogni altro
// valore, o senza campo, fa ciò che faceva (riga sul socket con permissionMode, codice 0); fuori da
// tmux non fa nulla. hooks install imposta la modalità e lo dice.
package main

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/monsterterminal/connector/internal/agents"
)

// socketFinto ascolta sul socket degli hook e consegna ogni riga ricevuta.
func socketFinto(t *testing.T, h *harness) <-chan string {
	t.Helper()
	if err := os.MkdirAll(h.stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", hookSocket(h.stateDir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	lines := make(chan string, 8)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			sc := bufio.NewScanner(c)
			if sc.Scan() {
				lines <- sc.Text()
			}
			c.Close()
		}
	}()
	return lines
}

// Il messaggio del contratto, letterale (§1.21, D2).
func messaggioModalita(mode string) string {
	return "MonsterTerminal: Claude Code è in modalità «" + mode + "», quindi le richieste di permesso non arrivano sul telefono e il prompt non è stato inviato.\n" +
		"Passa alla modalità che chiede (Shift+Tab fino a «default», oppure riavvia con `claude --permission-mode manual`) e rimanda il prompt.\n" +
		"Se vuoi usare la modalità «" + mode + "» senza le card, togli gli hook con `monsterterminal-connector hooks remove`.\n"
}

func TestModalitaPermessiUserPromptSubmitBloccato(t *testing.T) {
	for _, mode := range []string{"auto", "bypassPermissions", "dontAsk"} {
		t.Run(mode, func(t *testing.T) {
			h := newHarness(t)
			h.panes = map[string]string{"%3": "lavoro"}
			lines := socketFinto(t, h)
			code, out := h.hook("UserPromptSubmit", "%3", `{"session_id":"abc","hook_event_name":"UserPromptSubmit","permission_mode":"`+mode+`","prompt":"segreto"}`)
			if code != 2 {
				t.Fatalf("uscita %d, attesa 2", code)
			}
			if out != "" {
				t.Fatalf("stdout %q", out)
			}
			if got := h.stderr.String(); got != messaggioModalita(mode) {
				t.Fatalf("stderr\n%q\natteso\n%q", got, messaggioModalita(mode))
			}
			select {
			case l := <-lines:
				t.Fatalf("riga sul socket con il prompt bloccato: %s", l)
			case <-time.After(300 * time.Millisecond):
			}
		})
	}
}

func TestModalitaPermessiUserPromptSubmitPassa(t *testing.T) {
	for _, c := range []struct{ name, input, want string }{
		{"default", `{"session_id":"abc","permission_mode":"default"}`, "default"},
		{"acceptEdits", `{"session_id":"abc","permission_mode":"acceptEdits"}`, "acceptEdits"},
		{"plan", `{"session_id":"abc","permission_mode":"plan"}`, "plan"},
		{"campo assente", `{"session_id":"abc"}`, ""},
		{"stdin non JSON", `boh`, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.panes = map[string]string{"%3": "lavoro"}
			lines := socketFinto(t, h)
			code, out := h.hook("UserPromptSubmit", "%3", c.input)
			if code != exitOK || out != "" || h.stderr.String() != "" {
				t.Fatalf("uscita %d, stdout %q, stderr %q", code, out, h.stderr.String())
			}
			var l string
			select {
			case l = <-lines:
			case <-time.After(3 * time.Second):
				t.Fatal("nessuna riga sul socket")
			}
			var m map[string]any
			if err := json.Unmarshal([]byte(l), &m); err != nil {
				t.Fatal(err)
			}
			if m["event"] != "UserPromptSubmit" || m["session"] != "lavoro" {
				t.Fatalf("riga %s", l)
			}
			got, has := m["permissionMode"]
			if c.want == "" {
				if has {
					t.Fatalf("permissionMode presente senza campo in input: %s", l)
				}
			} else if got != c.want {
				t.Fatalf("permissionMode %v, atteso %s: %s", got, c.want, l)
			}
		})
	}
}

// Il campo viaggia anche con gli altri eventi (D3), e solo UserPromptSubmit blocca (D2).
func TestModalitaPermessiAltriEventiNonBloccano(t *testing.T) {
	h := newHarness(t)
	h.panes = map[string]string{"%3": "lavoro"}
	lines := socketFinto(t, h)
	code, _ := h.hook("Stop", "%3", `{"session_id":"abc","permission_mode":"auto"}`)
	if code != exitOK || h.stderr.String() != "" {
		t.Fatalf("Stop in auto: uscita %d, stderr %q", code, h.stderr.String())
	}
	select {
	case l := <-lines:
		if !strings.Contains(l, `"permissionMode":"auto"`) || !strings.Contains(l, `"event":"Stop"`) {
			t.Fatalf("riga %s", l)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("nessuna riga sul socket")
	}
}

// Fuori da tmux (TMUX_PANE vuoto) o con un pannello sconosciuto: nulla, anche in auto (fail-open).
func TestModalitaPermessiFuoriDaTmux(t *testing.T) {
	h := newHarness(t)
	h.panes = map[string]string{"%3": "lavoro"}
	lines := socketFinto(t, h)
	for _, pane := range []string{"", "%9"} {
		code, out := h.hook("UserPromptSubmit", pane, `{"permission_mode":"auto"}`)
		if code != exitOK || out != "" || h.stderr.String() != "" {
			t.Fatalf("pannello %q: uscita %d, stdout %q, stderr %q", pane, code, out, h.stderr.String())
		}
	}
	select {
	case l := <-lines:
		t.Fatalf("riga sul socket fuori da tmux: %s", l)
	case <-time.After(300 * time.Millisecond):
	}
}

// Codex non cambia (D4): il permission_mode non blocca e non viaggia.
func TestModalitaPermessiCodexInvariato(t *testing.T) {
	h := newHarness(t)
	h.panes = map[string]string{"%3": "lavoro"}
	lines := socketFinto(t, h)
	h.env["TMUX_PANE"] = "%3"
	a := h.app()
	a.stdin = strings.NewReader(`{"permission_mode":"bypassPermissions"}`)
	if code := a.run(t.Context(), []string{"hook", "-agent", "codex", "-state-dir", h.stateDir, "UserPromptSubmit"}); code != exitOK {
		t.Fatalf("Codex: uscita %d", code)
	}
	select {
	case l := <-lines:
		if strings.Contains(l, "permissionMode") {
			t.Fatalf("permissionMode nella riga di Codex: %s", l)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("nessuna riga sul socket")
	}
}

// hooks install (D1): imposta la modalità e lo dice; con hook già presenti ma in auto la corregge; già a
// posto dice «già attive».
func TestModalitaPermessiHooksInstall(t *testing.T) {
	h := newHarness(t)
	settings := conClaude(t, h, true)
	_ = os.MkdirAll(strings.TrimSuffix(settings, "/settings.json"), 0o700)
	_ = os.WriteFile(settings, []byte(`{"permissions":{"defaultMode":"auto","allow":["Bash(ls:*)"]}}`), 0o600)
	if code := h.hooks(t, "install", "-yes"); code != exitOK {
		t.Fatalf("uscita %d: %s", code, h.stderr.String())
	}
	if !strings.Contains(h.stdout.String(), permissionModeSet) {
		t.Fatalf("riga della modalità assente: %q", h.stdout.String())
	}
	if permissionModeSet != "Modalità dei permessi di Claude Code impostata su «default» (chiede prima di eseguire): in modalità auto le richieste non arriverebbero sul telefono." {
		t.Fatal("riga della modalità diversa dal contratto")
	}
	raw, _ := os.ReadFile(settings)
	if !strings.Contains(string(raw), `"defaultMode": "default"`) || !strings.Contains(string(raw), "Bash(ls:*)") {
		t.Fatalf("impostazioni %s", raw)
	}

	// Gli hook restano, l'utente rimette auto: l'install non dice «già attive», corregge.
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	m["permissions"].(map[string]any)["defaultMode"] = "auto"
	raw, _ = json.Marshal(m)
	_ = os.WriteFile(settings, raw, 0o600)
	h.stdout.mu.Lock()
	h.stdout.b.Reset()
	h.stdout.mu.Unlock()
	if code := h.hooks(t, "install", "-yes"); code != exitOK || strings.Contains(h.stdout.String(), "già attive") || !strings.Contains(h.stdout.String(), permissionModeSet) {
		t.Fatalf("hook presenti in auto: %d %q", code, h.stdout.String())
	}
	h.stdout.mu.Lock()
	h.stdout.b.Reset()
	h.stdout.mu.Unlock()
	if code := h.hooks(t, "install", "-yes"); code != exitOK || !strings.Contains(h.stdout.String(), "già attive") {
		t.Fatalf("già a posto: %d %q", code, h.stdout.String())
	}
	// Modalità che chiede: install non la nomina.
	h2 := newHarness(t)
	s2 := conClaude(t, h2, true)
	_ = os.MkdirAll(strings.TrimSuffix(s2, "/settings.json"), 0o700)
	_ = os.WriteFile(s2, []byte(`{"permissions":{"defaultMode":"plan"}}`), 0o600)
	if code := h2.hooks(t, "install", "-yes"); code != exitOK || strings.Contains(h2.stdout.String(), "Modalità dei permessi") || !agents.Installed(s2) {
		t.Fatalf("plan: %d %q", code, h2.stdout.String())
	}
}
