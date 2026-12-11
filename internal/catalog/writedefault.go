package catalog

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// MaxWriteDefaultBytes è il tetto del contenuto di `catalog write-default`: un file di configurazione
// di partenza, non un artefatto.
const MaxWriteDefaultBytes = 64 << 10

// WriteDefault scrive content in file SOLO se il file non esiste: la configurazione del cliente non si
// sovrascrive mai (written=false e nessun cambiamento se c'è già qualcosa a quel percorso). Il file è
// relativo alla home dell'utente del connettore (senza shell `~` non si espande) e deve restare dentro
// la home: un percorso che esce, assoluto o no, e un link simbolico che porta fuori sono rifiutati, perché
// ogni scrittura passa da os.Root aperto sulla home. Le cartelle intermedie nascono 0700, il file 0600.
// Un file che finisce in .json deve portare JSON valido: una configurazione rotta è peggio di nessuna.
// Restituisce il percorso assoluto del file.
func WriteDefault(home, file, content string) (written bool, path string, err error) {
	abs, err := ResolveDir(home, file)
	if err != nil {
		return false, "", err
	}
	if home == "" || !filepath.IsAbs(home) {
		return false, "", errors.New("home dell'utente del connettore sconosciuta")
	}
	rel, err := filepath.Rel(home, abs)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		return false, "", fmt.Errorf("%q non è un file dentro la home", file)
	}
	switch {
	case content == "":
		return false, abs, errors.New("contenuto vuoto")
	case len(content) > MaxWriteDefaultBytes:
		return false, abs, fmt.Errorf("contenuto di %d byte oltre il tetto di %d", len(content), MaxWriteDefaultBytes)
	case strings.HasSuffix(abs, ".json") && !json.Valid([]byte(content)):
		return false, abs, fmt.Errorf("%q: il contenuto non è JSON valido", file)
	}
	root, err := os.OpenRoot(home)
	if err != nil {
		return false, abs, err
	}
	defer root.Close()
	if dir := filepath.Dir(rel); dir != "." {
		if err := root.MkdirAll(dir, 0o700); err != nil {
			return false, abs, fmt.Errorf("cartella %s: %w", filepath.Dir(abs), err)
		}
	}
	f, err := root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return false, abs, nil
		}
		return false, abs, err
	}
	if _, err := f.WriteString(content); err != nil {
		f.Close()
		_ = root.Remove(rel)
		return false, abs, err
	}
	if err := f.Close(); err != nil {
		_ = root.Remove(rel)
		return false, abs, err
	}
	return true, abs, nil
}
