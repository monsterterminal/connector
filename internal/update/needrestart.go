package update

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Il file di needrestart che esclude il servizio dai riavvii automatici dopo gli aggiornamenti di
// sistema (PR #50, verbale del 9/12/2026: sei riavvii in 39 s su un host di prova per un binario Go
// statico che non usa le librerie aggiornate). install.sh lo scrive all'installazione; l'updater root
// lo riscrive a ogni aggiornamento applicato, così vale anche per gli host installati prima della
// v0.11.0, che install.sh non lo rieseguono.
const (
	// DefaultNeedrestartDir è la cartella dei frammenti di needrestart (MT_NEEDRESTART_DIR di install.sh).
	DefaultNeedrestartDir = "/etc/needrestart/conf.d"
	// maxNeedrestartBytes è il tetto di lettura del file esistente: il nostro è di poche centinaia di byte.
	maxNeedrestartBytes = 64 << 10
)

// NeedrestartFile è il nome del file per l'unità (MT_NEEDRESTART_FILE di install.sh).
func NeedrestartFile(unit string) string { return unit + ".conf" }

// RenderNeedrestartConf è render_needrestart_conf di packaging/install.sh, byte per byte (commenti
// compresi): lo prova TestRenderNeedrestartConfComeInstallSh eseguendo lo script. Chi cambia l'uno
// cambia l'altro. Sintassi: $nrconf{override_rc} di needrestart.conf (liske/needrestart 3.x), una
// chiave sola (regex ancorata sull'unità esatta) con valore 0 = non riavviare.
func RenderNeedrestartConf(unit string) []byte {
	var b bytes.Buffer
	for _, l := range []string{
		"# MonsterTerminal connector: needrestart non riavvia il servizio dopo gli aggiornamenti di sistema.",
		"# Perché: è un binario Go statico e non usa le librerie aggiornate; ogni riavvio",
		"# interrompeva il collegamento per qualche secondo.",
		"# Sintassi: $nrconf{override_rc} di needrestart.conf (github.com/liske/needrestart, 3.x),",
		"# regex sul nome dell'unità => 0 (non riavviare).",
		"# Scritto da install.sh di MonsterTerminal: non modificare, --uninstall lo rimuove.",
		`$nrconf{override_rc}{qr(^` + unit + `\.service$)} = 0;`,
	} {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	return b.Bytes()
}

// WriteNeedrestartConf scrive dir/<unit>.conf come install.sh: crea la cartella se manca (0755, come
// `mkdir -p` sotto l'umask di root: l'unità dell'updater ha UMask=0077, quindi il modo si impone),
// scrive <file>.new 0644 e lo rinomina sopra il file (atomico, dal descrittore della cartella: un
// symlink al posto del file viene sostituito, mai seguito). Idempotente: se il file è già un file
// regolare 0644 con lo stesso contenuto non riscrive nulla e changed è false.
func WriteNeedrestartConf(dir, unit string) (changed bool, err error) {
	if err := mkdirAll0755(dir); err != nil {
		return false, err
	}
	d, _, err := OpenDir(dir)
	if err != nil {
		return false, err
	}
	defer d.Close()
	name := NeedrestartFile(unit)
	want := RenderNeedrestartConf(unit)
	if got, rerr := d.readSmall(name, maxNeedrestartBytes); rerr == nil && bytes.Equal(got, want) {
		if st, serr := d.root.Lstat(name); serr == nil && st.Mode().Perm() == 0o644 {
			return false, nil
		}
	}
	// Qualunque altra cosa (assente, diverso, symlink, modo sbagliato, illeggibile) si sostituisce.
	tmp := name + NewSuffix
	if err := d.writeExclusive(tmp, want, 0o644); err != nil {
		_ = d.Remove(tmp)
		return false, fmt.Errorf("%s: %w", filepath.Join(dir, tmp), err)
	}
	if err := d.root.Rename(tmp, name); err != nil {
		_ = d.Remove(tmp)
		return false, fmt.Errorf("rinomina su %s: %w", filepath.Join(dir, name), err)
	}
	return true, nil
}

// mkdirAll0755 è `mkdir -p` con il modo 0755 imposto sulle sole cartelle che crea (le esistenti non
// si toccano). Un componente che esiste e non è una cartella è un errore.
func mkdirAll0755(dir string) error {
	dir = filepath.Clean(dir)
	st, err := os.Stat(dir)
	if err == nil {
		if !st.IsDir() {
			return fmt.Errorf("%s non è una cartella", dir)
		}
		return nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if parent := filepath.Dir(dir); parent != dir {
		if err := mkdirAll0755(parent); err != nil {
			return err
		}
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return nil
		}
		return err
	}
	return os.Chmod(dir, 0o755)
}
