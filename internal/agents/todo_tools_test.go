package agents

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// [#26 asse B] ADR 0410 A9 punto 6 (§1.21): `hooks install -compiti` scrive
// CLAUDE_CODE_ENABLE_TODO_TOOLS=true nel blocco env di ~/.claude/settings.json, con la copia di sicurezza
// del file, lasciando ogni altra chiave; idempotente; un env che non è un oggetto non si tocca.

func TestEnableTodoTools(t *testing.T) {
	dir := shortDir(t)
	path := filepath.Join(dir, ".claude", "settings.json")
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

	// File assente: nasce con il solo blocco env, 0600, nessuna copia.
	if TodoToolsEnabled(path) {
		t.Fatal("file assente: compiti accesi?")
	}
	changed, backup, err := EnableTodoTools(path, now)
	if err != nil || !changed || backup != "" {
		t.Fatalf("file assente: %v %q %v", changed, backup, err)
	}
	if !TodoToolsEnabled(path) {
		t.Fatal("dopo EnableTodoTools la variabile manca")
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("permessi %o", fi.Mode().Perm())
	}

	// File dell'utente con un env suo e altre chiavi: restano; copia di prima; permessi conservati.
	user := `{"model":"opus","env":{"FOO":"bar","CLAUDE_CODE_ENABLE_TODO_TOOLS":"false"},"hooks":{"Stop":[{"hooks":[{"type":"command","command":"/home/u/fine.sh"}]}]}}`
	_ = os.WriteFile(path, []byte(user), 0o644)
	_ = os.Chmod(path, 0o644)
	if TodoToolsEnabled(path) {
		t.Fatal(`"false" non è acceso`)
	}
	changed, backup, err = EnableTodoTools(path, now)
	if err != nil || !changed || backup == "" {
		t.Fatalf("file dell'utente: %v %q %v", changed, backup, err)
	}
	if !strings.HasSuffix(backup, ".monsterterminal-20261221T120000Z.bak") {
		t.Fatalf("nome della copia: %s", backup)
	}
	if b, _ := os.ReadFile(backup); string(b) != user {
		t.Fatal("la copia di sicurezza non è il file di prima")
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o644 {
		t.Fatalf("permessi cambiati: %o", fi.Mode().Perm())
	}
	var m map[string]any
	raw, _ := os.ReadFile(path)
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	env := m["env"].(map[string]any)
	if env["FOO"] != "bar" || env[TodoToolsEnv] != "true" || m["model"] != "opus" || !strings.Contains(string(raw), "/home/u/fine.sh") {
		t.Fatalf("file dopo: %s", raw)
	}

	// Idempotente: nessuna scrittura, nessuna copia.
	before, _ := os.ReadFile(path)
	if changed, backup, err := EnableTodoTools(path, now.Add(time.Hour)); err != nil || changed || backup != "" {
		t.Fatalf("seconda volta: %v %q %v", changed, backup, err)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatal("file riscritto senza bisogno")
	}

	// Remove non toglie la variabile: è una scelta dell'utente.
	if _, _, err := InstallFor("claude-code", path, tBin, tState, now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Remove(path, now.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if !TodoToolsEnabled(path) {
		t.Fatal("hooks remove ha tolto la variabile dei compiti")
	}
}

func TestEnableTodoToolsEnvNonOggetto(t *testing.T) {
	dir := shortDir(t)
	path := filepath.Join(dir, "settings.json")
	for _, in := range []string{`{"env":"FOO=bar"}`, `{"env":[1,2]}`, `{"env":`} {
		_ = os.WriteFile(path, []byte(in), 0o600)
		changed, backup, err := EnableTodoTools(path, tNow)
		if err == nil || changed || backup != "" {
			t.Fatalf("%s: %v %q %v", in, changed, backup, err)
		}
		if in != `{"env":` && !strings.Contains(err.Error(), `"env" nelle impostazioni non è un oggetto: non lo modifico`) {
			t.Fatalf("%s: messaggio %v", in, err)
		}
		if b, _ := os.ReadFile(path); string(b) != in {
			t.Fatalf("%s: file toccato: %s", in, b)
		}
		if TodoToolsEnabled(path) {
			t.Fatalf("%s: acceso?", in)
		}
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("copie o temporanei rimasti: %v", entries)
	}
}

// Due scritture nello stesso secondo (gli hook, poi il blocco env) non sovrascrivono la copia: resta
// quella del file di prima della prima scrittura.
func TestCopiaDiSicurezzaNonSovrascrittaNelloStessoSecondo(t *testing.T) {
	dir := shortDir(t)
	path := filepath.Join(dir, ".claude", "settings.json")
	user := `{"model":"opus"}`
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	_ = os.WriteFile(path, []byte(user), 0o600)
	_, backup1, err := InstallFor("claude-code", path, tBin, tState, tNow)
	if err != nil || backup1 == "" {
		t.Fatalf("install: %q %v", backup1, err)
	}
	_, backup2, err := EnableTodoTools(path, tNow)
	if err != nil || backup2 != backup1 {
		t.Fatalf("compiti: %q (install %q) %v", backup2, backup1, err)
	}
	if b, _ := os.ReadFile(backup1); string(b) != user {
		t.Fatalf("copia sovrascritta: %s", b)
	}
}
