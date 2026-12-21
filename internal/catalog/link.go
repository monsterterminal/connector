package catalog

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// LinkDir è la cartella dei collegamenti di `catalog link`, relativa alla home: è nel PATH delle shell di
// login di Ubuntu e Debian (~/.profile la aggiunge se esiste) e dei servizi che la prevedono (catalogEnv).
const LinkDir = ".local/bin"

// MaxLinkName è la lunghezza massima del nome di un collegamento.
const MaxLinkName = 64

// Link crea in ~/.local/bin il collegamento simbolico name → target (ADR 0410 A9 punto 9, §1.9):
// `catalog path-add` scrive solo in ~/.profile e vale per le shell di login nuove, mentre un collegamento
// in una cartella già nel PATH si trova anche dalle sessioni tmux aperte. Il bersaglio, relativo alla home
// se non assoluto, deve stare nella home anche dopo aver risolto i collegamenti ed essere un file regolare
// eseguibile; il collegamento punta al percorso dato, non a quello risolto (un aggiornamento che sposta il
// file dietro un link di npm resta valido). name è un solo segmento di nome ([A-Za-z0-9._+-], non vuoto,
// al massimo 64 caratteri, senza punto o trattino in testa).
//
// Idempotente: un collegamento che punta già al bersaglio resta (changed=false); uno che punta altrove si
// sostituisce in modo atomico (collegamento temporaneo e rename); un file regolare o una cartella con quel
// nome sono un errore e restano come sono. Ogni scrittura passa da os.Root aperto sulla home, come
// WriteDefault: una ~/.local o ~/.local/bin che è un collegamento verso fuori dalla home è rifiutata.
// Restituisce il percorso assoluto del collegamento.
func Link(home, target, name string) (changed bool, path string, err error) {
	if home == "" || !filepath.IsAbs(home) {
		return false, "", errors.New("home dell'utente del connettore sconosciuta")
	}
	if err := checkLinkName(name); err != nil {
		return false, "", err
	}
	rel := filepath.Join(LinkDir, name)
	path = filepath.Join(home, rel)
	abs, err := ResolveDir(home, target)
	if err != nil {
		return false, path, fmt.Errorf("bersaglio: %w", err)
	}
	if err := checkLinkTarget(home, abs); err != nil {
		return false, path, err
	}
	root, err := os.OpenRoot(home)
	if err != nil {
		return false, path, err
	}
	defer root.Close()
	if err := root.MkdirAll(LinkDir, 0o755); err != nil {
		return false, path, fmt.Errorf("cartella %s: %w", filepath.Join(home, LinkDir), err)
	}
	fi, err := root.Lstat(rel)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := root.Symlink(abs, rel); err != nil {
			return false, path, err
		}
		return true, path, nil
	case err != nil:
		return false, path, err
	case fi.Mode()&fs.ModeSymlink == 0:
		return false, path, fmt.Errorf("%s esiste già e non è un collegamento del catalogo: non lo tocco", path)
	}
	if cur, err := root.Readlink(rel); err == nil && cur == abs {
		return false, path, nil
	}
	tmp := filepath.Join(LinkDir, fmt.Sprintf(".%s.monsterterminal-%d", name, os.Getpid()))
	_ = root.Remove(tmp) // un avanzo di un tentativo interrotto
	if err := root.Symlink(abs, tmp); err != nil {
		return false, path, err
	}
	if err := root.Rename(tmp, rel); err != nil {
		_ = root.Remove(tmp)
		return false, path, err
	}
	return true, path, nil
}

func checkLinkName(name string) error {
	switch {
	case name == "":
		return errors.New("nome del collegamento vuoto")
	case len(name) > MaxLinkName:
		return fmt.Errorf("nome del collegamento oltre %d caratteri", MaxLinkName)
	case name == "." || name == "..", strings.HasPrefix(name, "."), strings.HasPrefix(name, "-"):
		return fmt.Errorf("%q: il nome del collegamento non comincia con un punto o un trattino", name)
	}
	for _, r := range name {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' || r == '+'
		if !ok {
			return fmt.Errorf("%q: il nome del collegamento è un solo segmento di lettere, cifre, . _ + -", name)
		}
	}
	return nil
}

// checkLinkTarget: il bersaglio, risolti i collegamenti, sta nella home ed è un file regolare eseguibile.
func checkLinkTarget(home, abs string) error {
	realHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		return fmt.Errorf("home: %w", err)
	}
	if !within(home, abs) {
		return fmt.Errorf("bersaglio %s fuori dalla home", abs)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return fmt.Errorf("bersaglio %s: %w", abs, err)
	}
	if !within(realHome, resolved) {
		return fmt.Errorf("bersaglio %s: porta fuori dalla home (%s)", abs, resolved)
	}
	fi, err := os.Stat(resolved)
	if err != nil {
		return fmt.Errorf("bersaglio %s: %w", abs, err)
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("bersaglio %s: non è un file eseguibile", abs)
	}
	return nil
}

// within dice se p sta dentro dir (dir esclusa).
func within(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, "../") && !filepath.IsAbs(rel)
}
