// Test di corrispondenza a spec §1.21 (modalità dei permessi, 02/12/2026): hooks install scrive per
// Claude Code `permissions.defaultMode = "default"` quando la chiave manca o vale una modalità che non
// chiede (auto, bypassPermissions, dontAsk), lascia le altre e ogni altra chiave; Codex non cambia;
// hooks remove non tocca `permissions`; il tracker avvisa una volta per sessione e valore.
package agents

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/monsterterminal/connector/internal/protocol"
)

const (
	tBin   = "/usr/local/bin/monsterterminal-connector"
	tState = "/var/lib/monsterterminal"
)

var tNow = time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

func writeJSON(t *testing.T, path string, v any) []byte {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(v)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return raw
}

func readJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func defaultModeOf(t *testing.T, path string) (any, bool) {
	t.Helper()
	p, ok := readJSON(t, path)["permissions"].(map[string]any)
	if !ok {
		return nil, false
	}
	v, ok := p["defaultMode"]
	return v, ok
}

// §1.21 D1: file senza `permissions` → aggiunge {"defaultMode":"default"} e gli hook, con la copia di prima.
func TestModalitaPermessiInstallSenzaPermissions(t *testing.T) {
	path := filepath.Join(shortDir(t), ".claude", "settings.json")
	before := writeJSON(t, path, map[string]any{"model": "opus"})
	r, err := InstallResultFor(protocol.AgentClaude, path, tBin, tState, tNow)
	if err != nil || !r.Changed || !r.ModeSet || r.Backup == "" {
		t.Fatalf("esito %+v, errore %v", r, err)
	}
	if b, _ := os.ReadFile(r.Backup); !bytes.Equal(b, before) {
		t.Fatal("la copia di sicurezza non è il file di prima")
	}
	if v, ok := defaultModeOf(t, path); !ok || v != "default" {
		t.Fatalf("permissions.defaultMode = %v (%v), atteso \"default\"", v, ok)
	}
	if p := readJSON(t, path)["permissions"].(map[string]any); len(p) != 1 {
		t.Fatalf("permissions con chiavi in più: %v", p)
	}
	if !Installed(path) {
		t.Fatal("hook non installati")
	}
	// File assente: stessa cosa, senza copia.
	path2 := filepath.Join(shortDir(t), ".claude", "settings.json")
	r, err = InstallResultFor(protocol.AgentClaude, path2, tBin, tState, tNow)
	if err != nil || !r.Changed || !r.ModeSet || r.Backup != "" {
		t.Fatalf("file assente: %+v %v", r, err)
	}
	if v, _ := defaultModeOf(t, path2); v != "default" {
		t.Fatalf("file assente: defaultMode %v", v)
	}
}

// §1.21 D1: auto, bypassPermissions, dontAsk → "default"; le altre chiavi di `permissions` restano.
func TestModalitaPermessiInstallSostituisceQuelleCheNonChiedono(t *testing.T) {
	for _, mode := range []string{"auto", "bypassPermissions", "dontAsk"} {
		t.Run(mode, func(t *testing.T) {
			path := filepath.Join(shortDir(t), ".claude", "settings.json")
			writeJSON(t, path, map[string]any{
				"permissions": map[string]any{"defaultMode": mode, "allow": []any{"Bash(ls:*)"}, "deny": []any{"Read(./.env)"}},
			})
			r, err := InstallResultFor(protocol.AgentClaude, path, tBin, tState, tNow)
			if err != nil || !r.Changed || !r.ModeSet {
				t.Fatalf("esito %+v, errore %v", r, err)
			}
			p := readJSON(t, path)["permissions"].(map[string]any)
			if p["defaultMode"] != "default" {
				t.Fatalf("defaultMode %v", p["defaultMode"])
			}
			if a, _ := p["allow"].([]any); len(a) != 1 || a[0] != "Bash(ls:*)" {
				t.Fatalf("allow toccato: %v", p["allow"])
			}
			if d, _ := p["deny"].([]any); len(d) != 1 || d[0] != "Read(./.env)" {
				t.Fatalf("deny toccato: %v", p["deny"])
			}
		})
	}
}

// §1.21 D1: acceptEdits, plan, manual, default chiedono ancora → invariati; un valore non stringa è
// dell'utente → invariato.
func TestModalitaPermessiInstallLasciaQuelleCheChiedono(t *testing.T) {
	for _, mode := range []any{"acceptEdits", "plan", "manual", "default", 42.0} {
		path := filepath.Join(shortDir(t), ".claude", "settings.json")
		writeJSON(t, path, map[string]any{"permissions": map[string]any{"defaultMode": mode}})
		r, err := InstallResultFor(protocol.AgentClaude, path, tBin, tState, tNow)
		if err != nil || !r.Changed || r.ModeSet {
			t.Fatalf("%v: esito %+v, errore %v", mode, r, err)
		}
		if v, _ := defaultModeOf(t, path); v != mode {
			t.Fatalf("%v: defaultMode diventato %v", mode, v)
		}
		if PermissionModeNeedsFix(path) {
			t.Fatalf("%v: PermissionModeNeedsFix = true", mode)
		}
	}
}

// §1.21 D1: già a posto (hook + default) → nessuna scrittura; hook presenti ma modalità auto → scrive
// solo la modalità.
func TestModalitaPermessiInstallIdempotente(t *testing.T) {
	path := filepath.Join(shortDir(t), ".claude", "settings.json")
	if _, err := InstallResultFor(protocol.AgentClaude, path, tBin, tState, tNow); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(path)
	r, err := InstallResultFor(protocol.AgentClaude, path, tBin, tState, tNow.Add(time.Hour))
	if err != nil || r.Changed || r.ModeSet || r.Backup != "" {
		t.Fatalf("seconda installazione: %+v %v", r, err)
	}
	if fi2, _ := os.Stat(path); !fi2.ModTime().Equal(fi.ModTime()) {
		t.Fatal("file riscritto senza nulla da cambiare")
	}
	if changed, backup, err := InstallFor(protocol.AgentClaude, path, tBin, tState, tNow); err != nil || changed || backup != "" {
		t.Fatalf("InstallFor: %v %q %v", changed, backup, err)
	}

	// L'utente rimette auto: gli hook ci sono già, cambia solo la modalità.
	m := readJSON(t, path)
	m["permissions"] = map[string]any{"defaultMode": "auto"}
	writeJSON(t, path, m)
	if !PermissionModeNeedsFix(path) {
		t.Fatal("PermissionModeNeedsFix = false con auto")
	}
	r, err = InstallResultFor(protocol.AgentClaude, path, tBin, tState, tNow)
	if err != nil || !r.Changed || !r.ModeSet || r.Backup == "" {
		t.Fatalf("hook presenti, modalità auto: %+v %v", r, err)
	}
	if v, _ := defaultModeOf(t, path); v != "default" {
		t.Fatalf("defaultMode %v", v)
	}
	if hm := readJSON(t, path)["hooks"].(map[string]any); len(hm["Stop"].([]any)) != 1 {
		t.Fatal("hook duplicati")
	}
}

// `permissions` non oggetto: non si tocca il file (come per `hooks`).
func TestModalitaPermessiInstallPermissionsNonOggetto(t *testing.T) {
	path := filepath.Join(shortDir(t), ".claude", "settings.json")
	before := writeJSON(t, path, map[string]any{"permissions": "auto"})
	if _, err := InstallResultFor(protocol.AgentClaude, path, tBin, tState, tNow); err == nil {
		t.Fatal("permissions non oggetto: atteso errore")
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(after, before) {
		t.Fatal("file modificato")
	}
	if PermissionModeNeedsFix(path) {
		t.Fatal("PermissionModeNeedsFix = true su un file che non si modifica")
	}
}

// §1.21 D4: Codex non riceve `permissions` (hooks.json ha deny_unknown_fields).
func TestModalitaPermessiCodexInvariato(t *testing.T) {
	path := filepath.Join(shortDir(t), ".codex", "hooks.json")
	r, err := InstallResultFor(protocol.AgentCodex, path, tBin, tState, tNow)
	if err != nil || !r.Changed || r.ModeSet {
		t.Fatalf("esito %+v, errore %v", r, err)
	}
	m := readJSON(t, path)
	if _, ok := m["permissions"]; ok || len(m) != 1 {
		t.Fatalf("chiavi di primo livello in hooks.json: %v", m)
	}
}

// §1.21 D1: hooks remove non tocca `permissions` (è una scelta dell'utente).
func TestModalitaPermessiRemoveLasciaPermissions(t *testing.T) {
	path := filepath.Join(shortDir(t), ".claude", "settings.json")
	writeJSON(t, path, map[string]any{"permissions": map[string]any{"defaultMode": "auto", "allow": []any{"Bash(ls:*)"}}})
	if _, err := InstallResultFor(protocol.AgentClaude, path, tBin, tState, tNow); err != nil {
		t.Fatal(err)
	}
	changed, _, err := Remove(path, tNow)
	if err != nil || !changed {
		t.Fatalf("rimozione: %v %v", changed, err)
	}
	p := readJSON(t, path)["permissions"].(map[string]any)
	if p["defaultMode"] != "default" || len(p["allow"].([]any)) != 1 {
		t.Fatalf("permissions toccato dalla rimozione: %v", p)
	}
}

// Le modalità che non chiedono, una per una (§1.21).
func TestModalitaCheNonChiedono(t *testing.T) {
	for mode, want := range map[string]bool{
		"auto": true, "bypassPermissions": true, "dontAsk": true,
		"default": false, "manual": false, "acceptEdits": false, "plan": false, "": false, "AUTO": false,
	} {
		if got := NonAskingPermissionMode(mode); got != want {
			t.Errorf("%q: %v, atteso %v", mode, got, want)
		}
	}
}

// §1.21 D3: WARN una volta per (sessione, valore), per le righe di stato e per PermissionRequest; nulla
// per le modalità che chiedono; il campo non cambia gli stati.
func TestModalitaPermessiWarnNelTracker(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	j := &fakeJournal{}
	tr := NewTracker(j, nil, log)
	for _, m := range []HookMessage{
		{Event: "UserPromptSubmit", Session: "lavoro", PermissionMode: "default"},
		{Event: "PostToolUse", Session: "lavoro", PermissionMode: "auto"},
		{Event: "Stop", Session: "lavoro", PermissionMode: "auto"},
		{Event: "UserPromptSubmit", Session: "lavoro", PermissionMode: "auto"},
		{Event: "Stop", Session: "lavoro", PermissionMode: "dontAsk"},
		{Event: "Stop", Session: "altra", PermissionMode: "auto"},
		{Event: "Stop", Session: "altra", PermissionMode: "acceptEdits"},
	} {
		if err := tr.HandleHook(m); err != nil {
			t.Fatal(err)
		}
	}
	tr.notePermissionMode(HookMessage{Event: "PermissionRequest", Session: "altra", PermissionMode: "auto"})
	out := buf.String()
	for _, want := range []string{
		"Claude Code in modalità auto nella sessione lavoro: le richieste non arriveranno sulla card",
		"Claude Code in modalità dontAsk nella sessione lavoro: le richieste non arriveranno sulla card",
		"Claude Code in modalità auto nella sessione altra: le richieste non arriveranno sulla card",
	} {
		if strings.Count(out, want) != 1 {
			t.Errorf("%q compare %d volte, attesa una:\n%s", want, strings.Count(out, want), out)
		}
	}
	if n := strings.Count(out, "level=WARN"); n != 3 {
		t.Errorf("%d WARN, attesi 3:\n%s", n, out)
	}
	if strings.Contains(out, "modalità default") || strings.Contains(out, "modalità acceptEdits") {
		t.Errorf("WARN per una modalità che chiede:\n%s", out)
	}
	// Dalla 0.14.0 (ADR 0410 A7 punto 3) la modalità entra in agent.state, sticky per sessione, e un
	// cambio di modalità a stato uguale è una transizione (piano L1 D5): sette stati, sette modalità.
	got := j.all()
	want := []string{"default", "auto", "auto", "auto", "dontAsk", "auto", "acceptEdits"}
	if len(got) != len(want) {
		raw, _ := json.Marshal(got)
		t.Fatalf("%d stati, attesi %d: %s", len(got), len(want), raw)
	}
	for i, w := range want {
		if got[i].PermissionMode != w {
			t.Errorf("stato %d: modalità %q, attesa %q", i, got[i].PermissionMode, w)
		}
	}
}

// §1.21 D3: la riga del socket porta permissionMode (omesso se vuoto) e il socket la accetta.
func TestModalitaPermessiRigaDelSocket(t *testing.T) {
	raw, _ := json.Marshal(HookMessage{Event: "Stop", Session: "s", PermissionMode: "default"})
	if !strings.Contains(string(raw), `"permissionMode":"default"`) {
		t.Fatalf("riga %s", raw)
	}
	raw, _ = json.Marshal(HookMessage{Event: "Stop", Session: "s"})
	if strings.Contains(string(raw), "permissionMode") {
		t.Fatalf("campo vuoto non omesso: %s", raw)
	}
	var m HookMessage
	if err := protocol.DecodeStrict([]byte(`{"event":"Stop","session":"s","permissionMode":"auto"}`), &m); err != nil || m.PermissionMode != "auto" {
		t.Fatalf("decodifica stretta: %+v %v", m, err)
	}
}

// ADR 0410 A7, piano L1 D4: un'installazione della 0.10.0 (i sette eventi di base) vale ancora per
// la capacità `hooks`; hooks install aggiunge SOLO i due hook dei compiti (backup, altro intatto);
// SummaryHooksInstalled li riconosce; Remove toglie anche quelli; Codex non ha eventi dei compiti.
func TestHookDeiCompitiAggiuntiAUnaInstallazionePrecedente(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	bin, state := "/usr/local/bin/monsterterminal-connector", "/var/lib/monsterterminal"
	// Il file come lo scriveva la 0.10.0: solo i sette eventi di base, più una chiave dell'utente.
	hm := map[string]any{}
	for _, ev := range baseHookEvents {
		cmd, _ := HookCommand(bin, state, ev)
		hm[ev] = []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": cmd, "timeout": HookTimeout(ev)}}}}
	}
	raw, _ := json.Marshal(map[string]any{"hooks": hm, "permissions": map[string]any{"defaultMode": "default"}, "theme": "dark"})
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if !InstalledFor(protocol.AgentClaude, path) || !Installed(path) {
		t.Fatal("i sette di base devono bastare per la capacità hooks")
	}
	if SummaryHooksInstalled(path) {
		t.Fatal("hook dei compiti dichiarati presenti")
	}
	if len(HookEvents) != 9 || len(baseHookEvents) != 7 || len(SummaryHookEvents) != 2 || SummaryHookEvents[0] != "TaskCreated" || SummaryHookEvents[1] != "TaskCompleted" {
		t.Fatalf("eventi: %v / %v / %v", HookEvents, baseHookEvents, SummaryHookEvents)
	}
	res, err := InstallResultFor(protocol.AgentClaude, path, bin, state, time.Now())
	if err != nil || !res.Changed || res.Backup == "" || res.ModeSet {
		t.Fatalf("%+v %v", res, err)
	}
	if !SummaryHooksInstalled(path) || !InstalledFor(protocol.AgentClaude, path) {
		t.Fatal("hook dei compiti non installati")
	}
	m, _, _ := readSettings(path)
	got, _ := hooksMap(m)
	if len(got) != 9 || m["theme"] != "dark" {
		t.Fatalf("hook %d, theme %v", len(got), m["theme"])
	}
	for _, ev := range SummaryHookEvents {
		list := got[ev].([]any)
		cmd := list[0].(map[string]any)["hooks"].([]any)[0].(map[string]any)["command"].(string)
		if cmd != bin+" hook -state-dir "+state+" "+ev || list[0].(map[string]any)["hooks"].([]any)[0].(map[string]any)["timeout"].(float64) != float64(hookTimeoutSeconds) {
			t.Fatalf("%s: %v", ev, list)
		}
	}
	// Idempotente; Remove toglie tutto.
	if res, err := InstallResultFor(protocol.AgentClaude, path, bin, state, time.Now()); err != nil || res.Changed {
		t.Fatalf("seconda install: %+v %v", res, err)
	}
	if changed, _, err := Remove(path, time.Now()); err != nil || !changed || InstalledFor(protocol.AgentClaude, path) || SummaryHooksInstalled(path) {
		t.Fatalf("remove: %v %v", changed, err)
	}
	for _, ev := range CodexHookEvents {
		if ev == "TaskCreated" || ev == "TaskCompleted" {
			t.Fatal("Codex non ha gli hook dei compiti")
		}
	}
	if InstalledFor(protocol.AgentCodex, path) || SummaryHooksInstalled(filepath.Join(dir, "manca.json")) {
		t.Fatal("falsi positivi")
	}
}
