package hostconf

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Corrispondenza alla spec §1.11 e ADR 0409 D6/D7: le impostazioni decise dal cliente sull'host
// (aggiornamenti automatici, installazione dal catalogo, utente) vengono dal file del connettore,
// con default «acceso» quando il file non dice altro. Eccezione: summary (ADR 0410 A7, spec §1.8
// «Testo con consenso», decisione BOSS 2026-12-08) nasce SPENTO e si accende solo con summary=yes.

func TestFileDiInstallSh(t *testing.T) {
	// Esattamente ciò che scrive packaging/install.sh (render_conf).
	in := "# MonsterTerminal connector — impostazioni decise dal cliente su questo host (§1.11).\n" +
		"# Cambiarle qui e riavviare il servizio: il backend non le può modificare.\n" +
		"user=monsterterminal\nauto_update=no\ncatalog_install=yes\n" +
		"server=https://connect.monsterterminal.com\ninstalled_version=0.2.0\n"
	cfg, err := Parse(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	want := Config{AutoUpdate: false, CatalogInstall: true, User: "monsterterminal",
		Server: "https://connect.monsterterminal.com", InstalledVersion: "0.2.0"}
	if cfg != want {
		t.Fatalf("letto %+v, atteso %+v", cfg, want)
	}
}

func TestDefaultTuttoAcceso(t *testing.T) {
	cfg, err := Parse(strings.NewReader(""))
	if err != nil || cfg != Default() || !cfg.AutoUpdate || !cfg.CatalogInstall {
		t.Fatalf("file vuoto: %+v, %v", cfg, err)
	}
}

func TestFormeDeiBooleaniESpazi(t *testing.T) {
	for _, in := range []string{
		"auto_update = off\ncatalog_install=FALSE",
		"  auto_update=0  \n\n catalog_install = No \n",
	} {
		cfg, err := Parse(strings.NewReader(in))
		if err != nil || cfg.AutoUpdate || cfg.CatalogInstall {
			t.Fatalf("%q: %+v, %v", in, cfg, err)
		}
	}
}

func TestErroriConNumeroDiRiga(t *testing.T) {
	cases := map[string]string{
		"# ok\nauto_updat=no":               `riga 2: chiave sconosciuta "auto_updat"`,
		"auto_update=forse":                 `riga 1: auto_update: valore "forse" non valido`,
		"user=a\ncatalog_install":           "riga 2: attesa la forma chiave=valore",
		"auto_update=no\n\nauto_update=yes": `riga 3: chiave "auto_update" ripetuta`,
		"catalog_install=":                  `riga 1: catalog_install: valore "" non valido`,
	}
	for in, want := range cases {
		cfg, err := Parse(strings.NewReader(in))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%q: errore %v, atteso %q", in, err, want)
		}
		if cfg != Default() {
			t.Fatalf("%q: con errore la configurazione deve essere quella di default, non %+v", in, cfg)
		}
	}
}

func TestLoadFileAssenteEPresente(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "connector.conf")
	cfg, found, err := Load(p)
	if err != nil || found || cfg != Default() {
		t.Fatalf("assente: %+v %v %v", cfg, found, err)
	}
	if err := os.WriteFile(p, []byte("auto_update=no\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, found, err = Load(p)
	if err != nil || !found || cfg.AutoUpdate || !cfg.CatalogInstall {
		t.Fatalf("presente: %+v %v %v", cfg, found, err)
	}
	if err := os.WriteFile(p, []byte("boh=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, found, err = Load(p)
	if err == nil || !found || !strings.Contains(err.Error(), p) {
		t.Fatalf("malformato: l'errore deve nominare il file: %v (found %v)", err, found)
	}
}

// TestSummaryNasceSpento — [#26 asse B] ADR 0410 A7, spec §1.11/§1.8 «Testo con consenso»: la chiave
// summary del file dell'host accetta yes/no come le altre booleane, ma il suo default è NO (decisione
// BOSS 2026-12-08: il testo dei compiti lascia l'host solo col sì esplicito del padrone della macchina).
// Un file di install.sh di oggi, che non la scrive, lascia il resoconto spento.
func TestSummaryNasceSpento(t *testing.T) {
	if Default().Summary {
		t.Fatal("summary deve nascere spento")
	}
	cfg, err := Parse(strings.NewReader("auto_update=yes\ncatalog_install=yes\n"))
	if err != nil || cfg.Summary {
		t.Fatalf("senza la chiave il resoconto resta spento: %+v, %v", cfg, err)
	}
	for in, want := range map[string]bool{
		"summary=yes":                       true,
		"summary = on":                      true,
		"summary=1":                         true,
		"summary=no":                        false,
		"summary=false":                     false,
		"catalog_install=no\nsummary=YES":   true,
		"summary=yes\ncatalog_install=no\n": true,
	} {
		cfg, err := Parse(strings.NewReader(in))
		if err != nil || cfg.Summary != want {
			t.Fatalf("%q: summary %v (err %v), atteso %v", in, cfg.Summary, err, want)
		}
	}
	for in, wantErr := range map[string]string{
		"summary=forse":           `riga 1: summary: valore "forse" non valido`,
		"summary=":                `riga 1: summary: valore "" non valido`,
		"summary=yes\nsummary=no": `riga 2: chiave "summary" ripetuta`,
	} {
		cfg, err := Parse(strings.NewReader(in))
		if err == nil || !strings.Contains(err.Error(), wantErr) {
			t.Fatalf("%q: errore %v, atteso %q", in, err, wantErr)
		}
		if cfg != Default() || cfg.Summary {
			t.Fatalf("%q: con errore la configurazione deve essere quella di default (resoconto spento), non %+v", in, cfg)
		}
	}
	// Il file che scrive install.sh oggi (TestFileDiInstallSh) non porta la chiave: summary resta false.
	cfg, err = Parse(strings.NewReader("user=monsterterminal\nauto_update=no\ncatalog_install=yes\n"))
	if err != nil || cfg.Summary || !cfg.CatalogInstall {
		t.Fatalf("file di install.sh: %+v, %v", cfg, err)
	}
}
