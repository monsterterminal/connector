package main

// [#26 asse B] ADR 0410 A9 punto 4, spec §1.11 emendata: `monsterterminal-connector config set summary
// yes|no` (riga rimpiazzata o aggiunta, file riscritto in modo atomico, nessun riavvio implicito) e
// `config get`. Il comando stampa il riavvio da fare, non lo fa; senza i diritti dice «serve root» prima
// di toccare il file.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func (h *harness) config(args ...string) int {
	h.stdout.mu.Lock()
	h.stdout.b.Reset()
	h.stdout.mu.Unlock()
	h.stderr.mu.Lock()
	h.stderr.b.Reset()
	h.stderr.mu.Unlock()
	return h.app().run(context.Background(), append([]string{"config", "-config", h.confFile}, args...))
}

func TestComandoConfigSetEGet(t *testing.T) {
	h := newHarness(t)
	if err := os.MkdirAll(filepath.Dir(h.confFile), 0o755); err != nil {
		t.Fatal(err)
	}
	base := "# commento\nuser=monsterterminal\nauto_update=yes\ncatalog_install=yes\n"
	if err := os.WriteFile(h.confFile, []byte(base), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := h.config("set", "summary", "yes"); code != exitOK {
		t.Fatalf("set: %d %s", code, h.stderr.String())
	}
	want := "Scritto " + h.confFile + ": summary=yes. Non riavvio nulla: per applicarlo sudo systemctl restart monsterterminal-connector\n"
	if h.stdout.String() != want {
		t.Fatalf("stdout %q, atteso %q", h.stdout.String(), want)
	}
	if raw, _ := os.ReadFile(h.confFile); string(raw) != base+"summary=yes\n" {
		t.Fatalf("file: %q", raw)
	}
	// Idempotente: la seconda volta nessuna scrittura e lo dice.
	if code := h.config("set", "summary", "on"); code != exitOK || h.stdout.String() != "Già summary=yes in "+h.confFile+": nessuna modifica.\n" {
		t.Fatalf("seconda volta: %d %q", code, h.stdout.String())
	}
	if code := h.config("set", "summary", "no"); code != exitOK || !strings.Contains(h.stdout.String(), "summary=no. Non riavvio nulla") {
		t.Fatalf("spento: %d %q", code, h.stdout.String())
	}
	if raw, _ := os.ReadFile(h.confFile); strings.Count(string(raw), "summary=") != 1 || !strings.Contains(string(raw), "summary=no\n") {
		t.Fatalf("file: %q", raw)
	}
	// get: tutte le chiavi in forma canonica, oppure una.
	if code := h.config("get"); code != exitOK {
		t.Fatalf("get: %d %s", code, h.stderr.String())
	}
	if got := h.stdout.String(); got != "user=monsterterminal\nauto_update=yes\ncatalog_install=yes\nsummary=no\nserver=\ninstalled_version=\n" {
		t.Fatalf("get: %q", got)
	}
	if code := h.config("get", "summary"); code != exitOK || h.stdout.String() != "summary=no\n" {
		t.Fatalf("get summary: %d %q", code, h.stdout.String())
	}
	// Errori d'uso: chiave ignota o informativa, argomenti sbagliati. Valore non valido: errore.
	for _, args := range [][]string{
		{"set", "summry", "yes"}, {"set", "server", "https://x"}, {"get", "boh"},
		{}, {"set", "summary"}, {"set", "summary", "yes", "altro"}, {"get", "a", "b"}, {"togli", "summary"},
	} {
		if code := h.config(args...); code != exitUsage {
			t.Errorf("%v: uscita %d, attesa %d", args, code, exitUsage)
		}
	}
	if code := h.config("set", "summary", "forse"); code != exitError || !strings.Contains(h.stderr.String(), `valore "forse" non valido: atteso yes oppure no`) {
		t.Fatalf("valore non valido: %d %q", code, h.stderr.String())
	}
	if raw, _ := os.ReadFile(h.confFile); strings.Count(string(raw), "summary=") != 1 {
		t.Fatalf("file toccato dagli errori: %q", raw)
	}
}

func TestComandoConfigServeRoot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("da root ogni cartella è scrivibile")
	}
	h := newHarness(t)
	dir := filepath.Dir(h.confFile)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.confFile, []byte("auto_update=yes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	code := h.config("set", "summary", "yes")
	want := "serve root: sudo monsterterminal-connector config -config " + h.confFile + " set summary yes\n"
	if code != exitError || h.stderr.String() != want || h.stdout.String() != "" {
		t.Fatalf("uscita %d, stderr %q (atteso %q), stdout %q", code, h.stderr.String(), want, h.stdout.String())
	}
	if raw, _ := os.ReadFile(h.confFile); string(raw) != "auto_update=yes\n" {
		t.Fatalf("file toccato: %q", raw)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("temporanei nella cartella: %v", entries)
	}
}

// Senza file: get dice i default, set lo crea.
func TestComandoConfigSenzaFile(t *testing.T) {
	h := newHarness(t)
	if err := os.MkdirAll(filepath.Dir(h.confFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if code := h.config("get", "summary"); code != exitOK || h.stdout.String() != "summary=no\n" || !strings.Contains(h.stderr.String(), "non esiste: valori di default") {
		t.Fatalf("get: %d %q %q", code, h.stdout.String(), h.stderr.String())
	}
	if code := h.config("set", "summary", "yes"); code != exitOK {
		t.Fatalf("set: %d %s", code, h.stderr.String())
	}
	if raw, _ := os.ReadFile(h.confFile); !strings.HasSuffix(string(raw), "\nsummary=yes\n") || !strings.HasPrefix(string(raw), "# MonsterTerminal connector") {
		t.Fatalf("file: %q", raw)
	}
}
