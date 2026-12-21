package hostconf

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// [#26 asse B] ADR 0410 A9 punto 4, spec §1.11 emendata («Chi scrive la chiave lo fa con
// monsterterminal-connector config set summary yes|no»): riga rimpiazzata o aggiunta, file riscritto per
// intero in modo atomico, nessun riavvio implicito. Il parser rifiuta la chiave ripetuta: il comando non
// deve mai produrla, e ripara il file che un `tee -a` ha rotto.

const fileInstallSh = "# MonsterTerminal connector — impostazioni decise dal cliente su questo host (§1.11).\n" +
	"# Cambiarle qui e riavviare il servizio: il backend non le può modificare.\n" +
	"user=monsterterminal\nauto_update=yes\ncatalog_install=yes\n" +
	"server=https://connect.monsterterminal.com\ninstalled_version=0.12.0\n"

func scriviConf(t *testing.T, content string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "connector.conf")
	if err := os.WriteFile(p, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil { // umask
		t.Fatal(err)
	}
	return p
}

func leggi(t *testing.T, p string) string {
	t.Helper()
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestSetAggiungeLaChiaveInCodaEConservaIlResto(t *testing.T) {
	p := scriviConf(t, fileInstallSh, 0o644)
	changed, err := Set(p, "summary", "yes")
	if err != nil || !changed {
		t.Fatalf("set: %v %v", changed, err)
	}
	if got := leggi(t, p); got != fileInstallSh+"summary=yes\n" {
		t.Fatalf("file: %q", got)
	}
	cfg, _, err := Load(p)
	if err != nil || !cfg.Summary || cfg.User != "monsterterminal" || cfg.InstalledVersion != "0.12.0" {
		t.Fatalf("riletto: %+v %v", cfg, err)
	}
}

func TestSetRimpiazzaLaRigaAlSuoPosto(t *testing.T) {
	in := "# commento in testa\nsummary = yes   \n\n# commento in mezzo\nauto_update=no\n"
	p := scriviConf(t, in, 0o644)
	changed, err := Set(p, "summary", "off")
	if err != nil || !changed {
		t.Fatalf("set: %v %v", changed, err)
	}
	want := "# commento in testa\nsummary=no\n\n# commento in mezzo\nauto_update=no\n"
	if got := leggi(t, p); got != want {
		t.Fatalf("file:\n%q\natteso:\n%q", got, want)
	}
	// Un file senza a capo finale: la riga nuova non si incolla all'ultima.
	p = scriviConf(t, "auto_update=no", 0o644)
	if _, err := Set(p, "summary", "1"); err != nil {
		t.Fatal(err)
	}
	if got := leggi(t, p); got != "auto_update=no\nsummary=yes\n" {
		t.Fatalf("senza a capo: %q", got)
	}
}

func TestSetIdempotente(t *testing.T) {
	p := scriviConf(t, fileInstallSh+"summary=on\n", 0o644)
	before, _ := os.Stat(p)
	for _, v := range []string{"yes", "YES", "true", "1"} {
		changed, err := Set(p, "summary", v)
		if err != nil || changed {
			t.Fatalf("%s: changed=%v err=%v", v, changed, err)
		}
	}
	after, _ := os.Stat(p)
	if leggi(t, p) != fileInstallSh+"summary=on\n" || !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("file riscritto senza bisogno")
	}
	// Il default vale come valore in vigore: summary=no su un file che non porta la chiave, o assente,
	// non scrive nulla.
	p = scriviConf(t, fileInstallSh, 0o644)
	if changed, err := Set(p, "summary", "no"); err != nil || changed || leggi(t, p) != fileInstallSh {
		t.Fatalf("default: %v %v", changed, err)
	}
	assente := filepath.Join(t.TempDir(), "connector.conf")
	if changed, err := Set(assente, "summary", "no"); err != nil || changed {
		t.Fatalf("assente col default: %v %v", changed, err)
	}
	if _, err := os.Stat(assente); err == nil {
		t.Fatal("creato un file per scrivere il default")
	}
}

// Il caso del 21/12: `tee -a` ha aggiunto summary=yes a un file che la aveva già; il parser lo rifiuta e
// l'host non parte. config set lascia una sola riga.
func TestSetRiparaLaChiaveRipetuta(t *testing.T) {
	p := scriviConf(t, fileInstallSh+"summary=no\nsummary=yes\n", 0o644)
	if _, _, err := Load(p); err == nil {
		t.Fatal("precondizione: il file deve essere rifiutato")
	}
	changed, err := Set(p, "summary", "yes")
	if err != nil || !changed {
		t.Fatalf("set: %v %v", changed, err)
	}
	if got := leggi(t, p); got != fileInstallSh+"summary=yes\n" {
		t.Fatalf("file: %q", got)
	}
	if cfg, _, err := Load(p); err != nil || !cfg.Summary {
		t.Fatalf("riletto: %+v %v", cfg, err)
	}
}

func TestSetRifiutaChiaviEValoriSenzaToccareIlFile(t *testing.T) {
	p := scriviConf(t, fileInstallSh, 0o644)
	for _, c := range []struct {
		key, value string
		is         error
		msg        string
	}{
		{"summry", "yes", ErrUnknownKey, `chiave sconosciuta "summry"`},
		{"summary", "forse", nil, `summary: valore "forse" non valido: atteso yes oppure no`},
		{"summary", "", nil, `valore "" non valido`},
		{"user", "root", ErrInformativeKey, "user: chiave informativa"},
		{"installed_version", "9.9.9", ErrInformativeKey, "chiave informativa"},
	} {
		changed, err := Set(p, c.key, c.value)
		if err == nil || changed || !strings.Contains(err.Error(), c.msg) || (c.is != nil && !errors.Is(err, c.is)) {
			t.Errorf("%s=%s: changed=%v err=%v", c.key, c.value, changed, err)
		}
	}
	if leggi(t, p) != fileInstallSh {
		t.Fatal("file toccato da un set rifiutato")
	}
	// Una riga malformata che non riguarda la chiave resta un errore: Set non scrive un file che il
	// parser rifiuterebbe.
	p = scriviConf(t, "auto_update=forse\n", 0o644)
	if changed, err := Set(p, "summary", "yes"); err == nil || changed || leggi(t, p) != "auto_update=forse\n" {
		t.Fatalf("file malformato: %v %v", changed, err)
	}
}

func TestSetConservaPermessiEProprietario(t *testing.T) {
	p := scriviConf(t, fileInstallSh, 0o640)
	before, _ := os.Stat(p)
	if _, err := Set(p, "summary", "yes"); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(p)
	if after.Mode().Perm() != 0o640 {
		t.Fatalf("permessi %v", after.Mode().Perm())
	}
	b, a := before.Sys().(*syscall.Stat_t), after.Sys().(*syscall.Stat_t)
	if a.Uid != b.Uid || a.Gid != b.Gid {
		t.Fatalf("proprietario %d:%d, prima %d:%d", a.Uid, a.Gid, b.Uid, b.Gid)
	}
	if b.Ino == a.Ino {
		t.Fatal("stesso inode: il file non è stato sostituito con un rename")
	}
	// Nessun temporaneo rimasto nella cartella.
	entries, _ := os.ReadDir(filepath.Dir(p))
	if len(entries) != 1 {
		t.Fatalf("cartella: %v", entries)
	}
}

func TestSetFileAssenteNasceComeQuelloDiInstallSh(t *testing.T) {
	p := filepath.Join(t.TempDir(), "connector.conf")
	changed, err := Set(p, "summary", "yes")
	if err != nil || !changed {
		t.Fatalf("set: %v %v", changed, err)
	}
	want := "# MonsterTerminal connector — impostazioni decise dal cliente su questo host (§1.11).\n" +
		"# Cambiarle qui e riavviare il servizio: il backend non le può modificare.\nsummary=yes\n"
	if got := leggi(t, p); got != want {
		t.Fatalf("file: %q", got)
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o644 {
		t.Fatalf("permessi %v", fi.Mode().Perm())
	}
}

func TestSetServeRootPrimaDiToccare(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("da root ogni cartella è scrivibile")
	}
	p := scriviConf(t, fileInstallSh, 0o644)
	dir := filepath.Dir(p)
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	changed, err := Set(p, "summary", "yes")
	if !errors.Is(err, ErrNeedRoot) || changed {
		t.Fatalf("set: %v %v", changed, err)
	}
	if leggi(t, p) != fileInstallSh {
		t.Fatal("file toccato")
	}
	// Il valore già in vigore non chiede root: si risponde leggendo.
	if changed, err := Set(p, "auto_update", "yes"); err != nil || changed {
		t.Fatalf("idempotente senza root: %v %v", changed, err)
	}
}

func TestValueEKeys(t *testing.T) {
	cfg := Config{AutoUpdate: true, Summary: false, User: "u"}
	for k, want := range map[string]string{"auto_update": "yes", "catalog_install": "no", "summary": "no", "user": "u", "server": ""} {
		if v, err := Value(cfg, k); err != nil || v != want {
			t.Errorf("%s: %q %v", k, v, err)
		}
	}
	if _, err := Value(cfg, "boh"); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("chiave ignota: %v", err)
	}
	// Ogni chiave di Keys è una chiave che il parser accetta.
	for _, k := range Keys() {
		v := "x"
		if k == "auto_update" || k == "catalog_install" || k == "summary" {
			v = "yes"
		}
		if _, err := Parse(strings.NewReader(k + "=" + v)); err != nil {
			t.Errorf("%s: %v", k, err)
		}
	}
	if len(SettableKeys()) != 3 {
		t.Fatalf("SettableKeys: %v", SettableKeys())
	}
}
