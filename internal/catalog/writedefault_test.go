package catalog

// Test di `catalog write-default` (TD-MT-RICETTA-OPENCODE-PERMESSI, collaudo Fase 2 dell'11/12/2026):
// scrive una configurazione di partenza solo se il file manca, dentro la home, 0600 in cartelle 0700;
// non tocca mai un file che c'è già; rifiuta percorsi fuori dalla home, link che escono, JSON rotto in un
// .json e contenuti oltre il tetto.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const openCodeDefault = `{"$schema":"https://opencode.ai/config.json","permission":{"bash":"ask","edit":"ask"}}`

func TestWriteDefaultScriveSoloSeManca(t *testing.T) {
	home := t.TempDir()
	written, path, err := WriteDefault(home, ".config/opencode/opencode.json", openCodeDefault)
	if err != nil || !written || path != filepath.Join(home, ".config/opencode/opencode.json") {
		t.Fatalf("prima volta: %v %q %v", written, path, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != openCodeDefault {
		t.Fatalf("contenuto: %q %v", raw, err)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("file %v, atteso 0600", fi.Mode().Perm())
	}
	for _, d := range []string{".config", ".config/opencode"} {
		if fi, _ := os.Stat(filepath.Join(home, d)); fi.Mode().Perm() != 0o700 {
			t.Fatalf("cartella %s %v, attesa 0700", d, fi.Mode().Perm())
		}
	}
	// La seconda volta, con un contenuto diverso: il file del cliente resta com'è.
	written, path2, err := WriteDefault(home, ".config/opencode/opencode.json", `{"permission":{"bash":"allow"}}`)
	if err != nil || written || path2 != path {
		t.Fatalf("seconda volta: %v %q %v", written, path2, err)
	}
	if raw, _ := os.ReadFile(path); string(raw) != openCodeDefault {
		t.Fatalf("file sovrascritto: %q", raw)
	}
	// Un file già scritto dal cliente, con i suoi permessi: intatto, permessi compresi.
	mio := filepath.Join(home, "mio.json")
	if err := os.WriteFile(mio, []byte(`{"a":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if written, _, err := WriteDefault(home, "mio.json", `{"a":2}`); err != nil || written {
		t.Fatalf("file del cliente: %v %v", written, err)
	}
	raw, _ = os.ReadFile(mio)
	fi, _ := os.Stat(mio)
	if string(raw) != `{"a":1}` || fi.Mode().Perm() != 0o644 {
		t.Fatalf("file del cliente toccato: %q %v", raw, fi.Mode().Perm())
	}
	// Non .json: nessun controllo sul contenuto.
	if written, _, err := WriteDefault(home, ".config/x/prova.toml", "a = 1\n"); err != nil || !written {
		t.Fatalf("toml: %v %v", written, err)
	}
}

func TestWriteDefaultRifiuti(t *testing.T) {
	home := t.TempDir()
	fuori := t.TempDir()
	// Un link nella home che porta fuori: la scrittura attraverso il link è rifiutata, fuori non nasce niente.
	if err := os.Symlink(fuori, filepath.Join(home, "link")); err != nil {
		t.Fatal(err)
	}
	cases := map[string][3]string{
		"vuoto":                     {"", openCodeDefault},
		"tilde":                     {"~/.config/opencode/opencode.json", openCodeDefault},
		"fuori con ..":              {"../evaso.json", openCodeDefault},
		"assoluto fuori":            {filepath.Join(fuori, "evaso.json"), openCodeDefault},
		"la home stessa":            {".", openCodeDefault},
		"attraverso un link":        {"link/evaso.json", openCodeDefault},
		"cartella sotto un link":    {"link/sotto/evaso.json", openCodeDefault},
		"json rotto":                {".config/opencode/opencode.json", `{"permission":`},
		"contenuto vuoto":           {".config/opencode/opencode.json", ""},
		"oltre il tetto":            {"grande.txt", strings.Repeat("x", MaxWriteDefaultBytes+1)},
		"caratteri da shell":        {"a;b.json", openCodeDefault},
		"home relativa sconosciuta": {"", openCodeDefault},
	}
	for name, c := range cases {
		h := home
		if name == "home relativa sconosciuta" {
			h, c[0] = "", "x.json"
		}
		if written, _, err := WriteDefault(h, c[0], c[1]); err == nil || written {
			t.Errorf("%s: accettato (%v)", name, written)
		}
	}
	entries, _ := os.ReadDir(fuori)
	if len(entries) != 0 {
		t.Fatalf("scritto fuori dalla home: %v", entries)
	}
	if _, err := os.Stat(filepath.Join(home, ".config/opencode/opencode.json")); err == nil {
		t.Fatal("un rifiuto ha lasciato il file")
	}
	// Al tetto esatto si scrive.
	if written, _, err := WriteDefault(home, "pieno.txt", strings.Repeat("x", MaxWriteDefaultBytes)); err != nil || !written {
		t.Fatalf("al tetto: %v %v", written, err)
	}
}

// Il contenuto JSON di un passo run comincia con `{`: ExpandArgs sostituisce solo `{work}`, il JSON
// arriva all'aiutante tal quale.
func TestExpandArgsLasciaIlContenutoJSON(t *testing.T) {
	args := ExpandArgs([]string{"/usr/local/bin/monsterterminal-connector", "catalog", "write-default", ".config/opencode/opencode.json", openCodeDefault}, "/w")
	if args[4] != openCodeDefault {
		t.Fatalf("contenuto cambiato: %q", args[4])
	}
}
