package catalog

// [#26 asse B] ADR 0410 A9 punto 9 (§1.9): `catalog link <binario> <nome>` crea il collegamento in
// ~/.local/bin, così opencode e codex si trovano anche dalle sessioni tmux già aperte. Idempotente,
// aggiorna un collegamento diverso, non tocca un file o una cartella dell'utente; bersaglio nella home,
// file eseguibile; nome di un solo segmento; ogni scrittura dentro os.Root sulla home.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func eseguibile(t *testing.T, p string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
}

func TestLinkCreaEIdempotente(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, ".local/opencode/opencode")
	eseguibile(t, bin, 0o755)
	changed, path, err := Link(home, ".local/opencode/opencode", "opencode")
	if err != nil || !changed || path != filepath.Join(home, ".local/bin/opencode") {
		t.Fatalf("prima volta: %v %q %v", changed, path, err)
	}
	if got, _ := os.Readlink(path); got != bin {
		t.Fatalf("collegamento → %q, atteso %q", got, bin)
	}
	if fi, _ := os.Stat(filepath.Join(home, ".local/bin")); !fi.IsDir() || fi.Mode().Perm() != 0o755 {
		t.Fatalf("cartella ~/.local/bin: %v", fi.Mode())
	}
	// Seconda volta, anche col percorso assoluto: nulla cambia.
	if changed, _, err := Link(home, bin, "opencode"); err != nil || changed {
		t.Fatalf("seconda volta: %v %v", changed, err)
	}
	// Un collegamento che punta altrove si aggiorna.
	nuovo := filepath.Join(home, ".npm-global/bin/codex")
	eseguibile(t, nuovo, 0o755)
	if changed, _, err := Link(home, ".npm-global/bin/codex", "opencode"); err != nil || !changed {
		t.Fatalf("aggiornamento: %v %v", changed, err)
	}
	if got, _ := os.Readlink(path); got != nuovo {
		t.Fatalf("dopo l'aggiornamento → %q", got)
	}
	// Nessun temporaneo rimasto.
	entries, _ := os.ReadDir(filepath.Join(home, ".local/bin"))
	if len(entries) != 1 {
		t.Fatalf("~/.local/bin: %v", entries)
	}
}

// Il bersaglio di npm è a sua volta un collegamento dentro la home: vale, e il collegamento punta al
// percorso dato, non a quello risolto.
func TestLinkBersaglioCollegatoNellaHome(t *testing.T) {
	home := t.TempDir()
	vero := filepath.Join(home, ".npm-global/lib/node_modules/@openai/codex/bin/codex.js")
	eseguibile(t, vero, 0o755)
	npm := filepath.Join(home, ".npm-global/bin/codex")
	_ = os.MkdirAll(filepath.Dir(npm), 0o755)
	if err := os.Symlink("../lib/node_modules/@openai/codex/bin/codex.js", npm); err != nil {
		t.Fatal(err)
	}
	changed, path, err := Link(home, ".npm-global/bin/codex", "codex")
	if err != nil || !changed {
		t.Fatalf("link: %v %v", changed, err)
	}
	if got, _ := os.Readlink(path); got != npm {
		t.Fatalf("→ %q, atteso %q", got, npm)
	}
}

func TestLinkRifiuti(t *testing.T) {
	home := t.TempDir()
	fuori := t.TempDir()
	eseguibile(t, filepath.Join(home, "bin/ok"), 0o755)
	eseguibile(t, filepath.Join(home, "bin/nonx"), 0o644)
	eseguibile(t, filepath.Join(fuori, "evaso"), 0o755)
	_ = os.Symlink(filepath.Join(fuori, "evaso"), filepath.Join(home, "bin/porta-fuori"))
	_ = os.MkdirAll(filepath.Join(home, "bin/cartella"), 0o755)

	for name, c := range map[string][2]string{
		"bersaglio fuori assoluto":       {filepath.Join(fuori, "evaso"), "x"},
		"bersaglio fuori con ..":         {"../evaso", "x"},
		"bersaglio che porta fuori":      {"bin/porta-fuori", "x"},
		"bersaglio non eseguibile":       {"bin/nonx", "x"},
		"bersaglio cartella":             {"bin/cartella", "x"},
		"bersaglio assente":              {"bin/manca", "x"},
		"bersaglio con tilde":            {"~/bin/ok", "x"},
		"nome con barra":                 {"bin/ok", "a/b"},
		"nome vuoto":                     {"bin/ok", ""},
		"nome punto punto":               {"bin/ok", ".."},
		"nome nascosto":                  {"bin/ok", ".x"},
		"nome col trattino":              {"bin/ok", "-x"},
		"nome lungo":                     {"bin/ok", strings.Repeat("a", MaxLinkName+1)},
		"nome con caratteri della shell": {"bin/ok", "a;b"},
	} {
		if changed, _, err := Link(home, c[0], c[1]); err == nil || changed {
			t.Errorf("%s: accettato", name)
		}
	}
	if _, err := os.Lstat(filepath.Join(home, ".local/bin/x")); err == nil {
		t.Fatal("un rifiuto ha lasciato il collegamento")
	}
	if _, _, err := Link("", "bin/ok", "ok"); err == nil {
		t.Fatal("home vuota accettata")
	}
	// Al tetto esatto il nome vale.
	if changed, _, err := Link(home, "bin/ok", strings.Repeat("a", MaxLinkName)); err != nil || !changed {
		t.Fatalf("nome al tetto: %v %v", changed, err)
	}
}

// Un file regolare o una cartella dell'utente con quel nome restano come sono.
func TestLinkNonToccaIFileDellUtente(t *testing.T) {
	home := t.TempDir()
	eseguibile(t, filepath.Join(home, "bin/ok"), 0o755)
	mio := filepath.Join(home, ".local/bin/opencode")
	eseguibile(t, mio, 0o700)
	_, _, err := Link(home, "bin/ok", "opencode")
	if err == nil || !strings.Contains(err.Error(), "esiste già e non è un collegamento del catalogo: non lo tocco") {
		t.Fatalf("file dell'utente: %v", err)
	}
	if fi, _ := os.Lstat(mio); !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o700 {
		t.Fatalf("file dell'utente toccato: %v", fi.Mode())
	}
	_ = os.MkdirAll(filepath.Join(home, ".local/bin/codex"), 0o755)
	if _, _, err := Link(home, "bin/ok", "codex"); err == nil {
		t.Fatal("cartella dell'utente sostituita")
	}
}

// ~/.local/bin che porta fuori dalla home: os.Root rifiuta, fuori non nasce niente.
func TestLinkCartellaCheEsceDallaHome(t *testing.T) {
	home := t.TempDir()
	fuori := t.TempDir()
	eseguibile(t, filepath.Join(home, "bin/ok"), 0o755)
	_ = os.MkdirAll(filepath.Join(home, ".local"), 0o755)
	if err := os.Symlink(fuori, filepath.Join(home, ".local/bin")); err != nil {
		t.Fatal(err)
	}
	if changed, _, err := Link(home, "bin/ok", "ok"); err == nil || changed {
		t.Fatalf("collegamento attraverso un link che esce: %v %v", changed, err)
	}
	if entries, _ := os.ReadDir(fuori); len(entries) != 0 {
		t.Fatalf("scritto fuori dalla home: %v", entries)
	}
}
