package hostconf

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// ADR 0410 A9 punto 4, spec §1.11 emendata: `monsterterminal-connector config set summary yes|no`. Il
// parser rifiuta una chiave ripetuta e ferma l'avvio, perciò il vecchio suggerimento `tee -a` con la
// chiave già presente spegneva l'host. Set rimpiazza la riga (o la aggiunge), riscrive il file per intero
// in modo atomico e non riavvia nulla.

// ErrNeedRoot dice che il file non si può riscrivere con l'utente corrente: serve root. Lo restituisce
// Set PRIMA di toccare il file (e prima di creare il temporaneo).
var ErrNeedRoot = errors.New("serve root")

// ErrInformativeKey è una chiave che scrive l'installatore e che run non usa per decidere (user, server,
// installed_version): cambiarla a mano non cambierebbe niente, quindi `config set` non la scrive.
var ErrInformativeKey = errors.New("chiave informativa: la scrive l'installatore, config set non la cambia")

// Keys sono tutte le chiavi del file, nell'ordine di `config get` (quello di install.sh, render_conf,
// con summary in coda alle booleane).
func Keys() []string {
	return []string{"user", "auto_update", "catalog_install", "summary", "server", "installed_version"}
}

// SettableKeys sono le chiavi che `config set` scrive: le impostazioni decise dal cliente.
func SettableKeys() []string { return []string{"auto_update", "catalog_install", "summary"} }

// fileHeader sono le due righe di commento di install.sh (render_conf): un file creato da Set comincia
// come uno dell'installatore.
const fileHeader = "# MonsterTerminal connector — impostazioni decise dal cliente su questo host (§1.11).\n" +
	"# Cambiarle qui e riavviare il servizio: il backend non le può modificare.\n"

// newFileMode sono i permessi di un file creato da Set: come quello di install.sh (0644 root).
const newFileMode os.FileMode = 0o644

// wOK è W_OK di access(2): il pacchetto syscall non lo esporta.
const wOK = 0x2

// Value è il valore canonico della chiave in cfg, come lo stampa `config get` (yes/no per le booleane).
func Value(cfg Config, key string) (string, error) {
	yn := func(b bool) string {
		if b {
			return "yes"
		}
		return "no"
	}
	switch key {
	case "auto_update":
		return yn(cfg.AutoUpdate), nil
	case "catalog_install":
		return yn(cfg.CatalogInstall), nil
	case "summary":
		return yn(cfg.Summary), nil
	case "user":
		return cfg.User, nil
	case "server":
		return cfg.Server, nil
	case "installed_version":
		return cfg.InstalledVersion, nil
	}
	return "", fmt.Errorf("%w %q", ErrUnknownKey, key)
}

// CanonicalValue valida key=value con la stessa regola del parser e restituisce il valore come Set lo
// scrive (yes/no). Errori: ErrUnknownKey, ErrInformativeKey, oppure quello di parseBool.
func CanonicalValue(key, value string) (string, error) {
	cfg := Default()
	if err := applyKey(&cfg, key, strings.TrimSpace(value)); err != nil {
		return "", err
	}
	settable := false
	for _, k := range SettableKeys() {
		if k == key {
			settable = true
		}
	}
	if !settable {
		return "", fmt.Errorf("%s: %w", key, ErrInformativeKey)
	}
	return Value(cfg, key)
}

// Set scrive key=value nel file. Idempotente: se il valore in vigore è già quello (scritto in
// qualunque forma accettata dal parser, o di default con il file assente o senza la chiave) non
// scrive nulla e changed=false. Altrimenti rimpiazza LA riga della chiave
// conservando commenti, ordine e il resto del file — anche le righe ripetute della stessa chiave
// lasciate da un `tee -a` collassano in una, così il comando ripara il file che il parser rifiuta —
// oppure la aggiunge in coda; il file assente nasce con le righe di commento di install.sh. Il
// contenuto nuovo deve passare Parse per intero, poi va su disco in modo atomico: temporaneo nella
// stessa cartella con i permessi e il proprietario del file, fsync, rename. Non riavvia nulla.
//
// Senza i diritti per riscrivere (cartella non scrivibile, o file di un altro utente che non si
// potrebbe restituire al suo proprietario) restituisce ErrNeedRoot prima di toccare qualunque cosa.
func Set(path, key, value string) (changed bool, err error) {
	canon, err := CanonicalValue(key, value)
	if err != nil {
		return false, err
	}
	old, err := os.ReadFile(path)
	exists := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	// Il valore in vigore: quello del file se si legge, il default se il file manca. Un file che il
	// parser rifiuta (per esempio la chiave ripetuta da un `tee -a`) si riscrive sempre.
	cur, perr := Default(), error(nil)
	if exists {
		cur, perr = Parse(bytes.NewReader(old))
	}
	if perr == nil {
		if v, _ := Value(cur, key); v == canon {
			return false, nil
		}
	}
	mode, uid, gid := newFileMode, -1, -1
	if exists {
		fi, err := os.Stat(path)
		if err != nil {
			return false, err
		}
		mode = fi.Mode().Perm()
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			uid, gid = int(st.Uid), int(st.Gid)
		}
	}
	dir := filepath.Dir(path)
	if os.Geteuid() != 0 {
		if err := syscall.Access(dir, wOK); err != nil {
			return false, fmt.Errorf("%w: %s non è scrivibile", ErrNeedRoot, dir)
		}
		if exists && uid >= 0 && uid != os.Geteuid() {
			return false, fmt.Errorf("%w: %s è di un altro utente", ErrNeedRoot, path)
		}
	}
	var content []byte
	if exists {
		content = replaceKey(old, key, canon)
	} else {
		content = []byte(fileHeader + key + "=" + canon + "\n")
	}
	if _, err := Parse(bytes.NewReader(content)); err != nil {
		return false, fmt.Errorf("%s: il file dopo la modifica non sarebbe valido, non lo tocco: %w", path, err)
	}
	if err := writeAtomic(path, content, mode, uid, gid); err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return false, fmt.Errorf("%w: %v", ErrNeedRoot, err)
		}
		return false, err
	}
	return true, nil
}

// keyOf è la chiave di una riga del file, "" per righe vuote, commenti e righe senza `=`.
func keyOf(line string) string {
	t := strings.TrimSpace(line)
	if t == "" || strings.HasPrefix(t, "#") {
		return ""
	}
	k, _, ok := strings.Cut(t, "=")
	if !ok {
		return ""
	}
	return strings.TrimSpace(k)
}

// replaceKey rimpiazza la prima riga della chiave con key=value e toglie le successive; senza la chiave
// la aggiunge in coda. Le altre righe restano byte per byte.
func replaceKey(old []byte, key, value string) []byte {
	text := strings.TrimSuffix(string(old), "\n")
	var lines []string
	if text != "" {
		lines = strings.Split(text, "\n")
	}
	out := make([]string, 0, len(lines)+1)
	done := false
	for _, line := range lines {
		if keyOf(line) != key {
			out = append(out, line)
			continue
		}
		if !done {
			out = append(out, key+"="+value)
			done = true
		}
	}
	if !done {
		out = append(out, key+"="+value)
	}
	// Il file riscritto finisce sempre con un a capo, come quello di install.sh.
	return []byte(strings.Join(out, "\n") + "\n")
}

// writeAtomic scrive content in path passando da un temporaneo nella stessa cartella: chi legge vede il
// file vecchio o quello nuovo, mai uno a metà. uid/gid < 0 = proprietario di chi scrive.
func writeAtomic(path string, content []byte, mode os.FileMode, uid, gid int) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name) // dopo il rename non c'è più: Remove fallisce in silenzio
	if _, err := tmp.Write(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if uid >= 0 && gid >= 0 {
		fi, err := tmp.Stat()
		if err != nil {
			tmp.Close()
			return err
		}
		if st, ok := fi.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != uid || int(st.Gid) != gid {
			if err := tmp.Chown(uid, gid); err != nil {
				tmp.Close()
				return err
			}
		}
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}
