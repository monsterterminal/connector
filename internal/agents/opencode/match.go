package opencode

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/monsterterminal/connector/internal/protocol"
)

// Abbinamento sessione OpenCode ↔ sessione tmux (piano Fase 2 decisione 4, §1.24). OpenCode non sa
// in quale terminale gira la sua TUI: il connettore cerca i pane tmux il cui processo in primo piano
// è `opencode` (il binario nativo della ricetta; le installazioni npm mostrano `node`/`bun` e NON
// sono abbinate: limite dichiarato) e confronta la cartella della sessione OpenCode
// (GET /api/session/:id → data.location.directory) con pane_current_path. Con un solo pane opencode
// sull'host l'abbinamento è diretto; con più pane serve una sola cartella uguale; altrimenti la
// richiesta resta al livello generico (ADR 0410 D3).

// paneCommand è il nome del processo della TUI nativa.
const paneCommand = "opencode"

// Pane è un pane tmux: sessione, processo in primo piano, cartella corrente.
type Pane struct {
	Session, Command, Path string
}

// PaneLister elenca i pane dell'host.
type PaneLister func(ctx context.Context) []Pane

// TmuxPanes legge i pane dal server tmux (list-panes -a). Senza server l'elenco è vuoto. Si leggono
// solo metadati: mai il contenuto del pane.
func TmuxPanes(tmux, socket string) PaneLister {
	if tmux == "" {
		tmux = "tmux"
	}
	return func(ctx context.Context) []Pane {
		args := []string{"list-panes", "-a", "-F", "#{session_name}\t#{pane_current_command}\t#{pane_current_path}"}
		if socket != "" {
			args = append([]string{"-S", socket}, args...)
		}
		out, err := exec.CommandContext(ctx, tmux, args...).Output()
		if err != nil {
			return nil
		}
		var res []Pane
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			f := strings.Split(line, "\t")
			if len(f) != 3 || !protocol.IsSessionName(f[0]) {
				continue
			}
			res = append(res, Pane{Session: f[0], Command: f[1], Path: f[2]})
		}
		return res
	}
}

// candidates sono i pane con la TUI di OpenCode in primo piano.
func candidates(panes []Pane) []Pane {
	var out []Pane
	for _, p := range panes {
		if p.Command == paneCommand && protocol.IsSessionName(p.Session) {
			out = append(out, p)
		}
	}
	return out
}

// matchSession abbina la cartella di una sessione OpenCode a UNA sessione tmux. dir vuota = la
// sessione non si è potuta leggere: vale solo l'abbinamento diretto. n sono i candidati visti.
func matchSession(panes []Pane, dir string) (session string, n int, ok bool) {
	cs := candidates(panes)
	if len(cs) == 1 {
		return cs[0].Session, 1, true
	}
	if dir == "" {
		return "", len(cs), false
	}
	want := canonical(dir)
	var hits []string
	for _, p := range cs {
		if canonical(p.Path) == want {
			hits = append(hits, p.Session)
		}
	}
	if len(hits) == 1 {
		return hits[0], len(cs), true
	}
	return "", len(cs), false
}

// directories sono le cartelle distinte dei pane opencode, per rileggere le richieste pendenti per
// location dopo una riconnessione.
func directories(panes []Pane) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range candidates(panes) {
		d := canonical(p.Path)
		if d == "" || seen[d] {
			continue
		}
		seen[d] = true
		out = append(out, d)
	}
	return out
}

// canonical risolve i link simbolici e normalizza il percorso; se non risolvibile resta pulito.
func canonical(p string) string {
	if p == "" {
		return ""
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return filepath.Clean(p)
}
