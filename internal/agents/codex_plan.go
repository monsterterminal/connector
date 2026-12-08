package agents

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/monsterterminal/connector/internal/protocol"
)

// Piano di Codex dal rollout (ADR 0410 A7 decisione 2: «Codex plan da turn/plan/updated o dal rollout,
// source: rollout»; piano L1 D6). La TUI di Codex non pubblica turn/plan/updated (lo fa solo
// l'app-server per i thread che conduce lui, Fase 0 §3.3): la via è il file di rollout
// `$CODEX_HOME/sessions/YYYY/MM/DD/rollout-<ts>-<thread>.jsonl`, il cui percorso arriva allo stdin
// dell'hook come transcript_path (Fase 0 §3.1). Lo strumento è `update_plan`
// (codex-rs/protocol/src/plan_tool.rs: UpdatePlanArgs{explanation?, plan:[{step, status}]}, status
// snake_case pending|in_progress|completed); nel rollout è un `response_item` con payload
// `function_call` (`name`, `arguments` stringa JSON) — la storia del modello, persistita per
// definizione — e, se persistito, un `event_msg` `plan_update` con lo stesso corpo. Vince l'ultimo
// in ordine di file. Il connettore legge SOLO la coda del file e SOLO sotto la cartella delle sessioni
// di Codex: un percorso fuori (o che vi arriva per symlink) è rifiutato.

// CodexSessionsRoot è la cartella dei rollout: $CODEX_HOME/sessions, altrimenti ~/.codex/sessions.
func CodexSessionsRoot(home, codexHome string) string {
	if codexHome == "" {
		codexHome = filepath.Join(home, ".codex")
	}
	return filepath.Join(codexHome, "sessions")
}

// maxRolloutTail è quanto si legge dalla fine del rollout: i piani sono piccoli e l'ultimo
// update_plan sta negli ultimi KiB; il resto del file (anche centinaia di MiB) non si tocca.
const maxRolloutTail = 256 << 10

// ErrRolloutOutsideRoot: il percorso non sta sotto la cartella delle sessioni di Codex.
var ErrRolloutOutsideRoot = errors.New("rollout fuori dalla cartella delle sessioni di Codex")

type rolloutLine struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

type rolloutPayload struct {
	Type      string          `json:"type"`
	Name      string          `json:"name"`
	Arguments string          `json:"arguments"`
	Plan      json.RawMessage `json:"plan"`
}

type planArgs struct {
	Plan []struct {
		Step   string `json:"step"`
		Status string `json:"status"`
	} `json:"plan"`
}

// ReadCodexPlan legge l'ultimo update_plan dalla coda del rollout. found=false se il file non ha
// alcun piano. root è la cartella delle sessioni; il percorso si risolve (symlink compresi) e deve
// starci sotto.
func ReadCodexPlan(transcriptPath, root string) (items []protocol.SummaryItem, found bool, err error) {
	if transcriptPath == "" || root == "" {
		return nil, false, ErrRolloutOutsideRoot
	}
	real, err := filepath.EvalSymlinks(transcriptPath)
	if err != nil {
		return nil, false, err
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, false, err
	}
	if !strings.HasPrefix(real, realRoot+string(filepath.Separator)) {
		return nil, false, ErrRolloutOutsideRoot
	}
	f, err := os.Open(real)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	if !fi.Mode().IsRegular() {
		return nil, false, errors.New("rollout non è un file regolare")
	}
	start := int64(0)
	if fi.Size() > maxRolloutTail {
		start = fi.Size() - maxRolloutTail
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, false, err
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxRolloutTail+1))
	if err != nil {
		return nil, false, err
	}
	lines := bytes.Split(raw, []byte("\n"))
	if start > 0 && len(lines) > 0 {
		lines = lines[1:] // la prima riga è spezzata
	}
	var last *planArgs
	for _, ln := range lines {
		ln = bytes.TrimSpace(ln)
		if len(ln) == 0 {
			continue
		}
		var rl rolloutLine
		if json.Unmarshal(ln, &rl) != nil || len(rl.Payload) == 0 {
			continue
		}
		var p rolloutPayload
		if json.Unmarshal(rl.Payload, &p) != nil {
			continue
		}
		var args planArgs
		switch {
		case rl.Type == "response_item" && p.Type == "function_call" && p.Name == "update_plan":
			if json.Unmarshal([]byte(p.Arguments), &args) != nil {
				continue
			}
		case rl.Type == "event_msg" && p.Type == "plan_update" && len(p.Plan) > 0:
			if json.Unmarshal(rl.Payload, &args) != nil {
				continue
			}
		default:
			continue
		}
		a := args
		last = &a
	}
	if last == nil {
		return nil, false, nil
	}
	items = []protocol.SummaryItem{}
	for _, st := range last.Plan {
		if strings.TrimSpace(st.Step) == "" {
			continue
		}
		status := st.Status
		switch status {
		case protocol.ItemPending, protocol.ItemInProgress, protocol.ItemCompleted:
		default:
			status = protocol.ItemPending // uno stato ignoto non deve far cadere lo schema
		}
		items = append(items, protocol.SummaryItem{Title: st.Step, Status: status})
	}
	return items, true, nil
}
