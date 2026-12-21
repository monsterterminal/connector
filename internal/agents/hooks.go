package agents

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/monsterterminal/connector/internal/protocol"
)

// HookEvents sono gli eventi di Claude Code che l'adattatore ascolta e che hooks install scrive (spec
// §1.21; PermissionRequest e PostToolUse dalla fetta 2, §2.12; TaskCreated e TaskCompleted dalla
// 0.11.0 per il resoconto, ADR 0410 A7).
var HookEvents = []string{"UserPromptSubmit", "Notification", "PermissionRequest", "PostToolUse", "Stop", "StopFailure", "SessionEnd", "TaskCreated", "TaskCompleted"}

// baseHookEvents sono gli eventi che bastano per la capacità `hooks` (richieste alla card, stati): un
// host con gli hook della 0.10.0 li ha tutti e resta `hooks` anche dopo l'aggiornamento (piano L1 D4).
var baseHookEvents = HookEvents[:7]

// SummaryHookEvents sono gli hook dei compiti (ADR 0410 A7): senza, il resoconto porta solo
// l'ultimo messaggio (Stop è di base); hooks install li aggiunge a un'installazione precedente.
var SummaryHookEvents = HookEvents[7:]

// CodexHookEvents sono gli eventi di Codex CLI 0.172.0 che l'adattatore ascolta (spec §1.23 punto 5):
// quelli che Codex emette davvero (`hooks/src/lib.rs` al tag rust-v0.172.0), più Interrupt (turno
// interrotto); non esistono Notification né StopFailure.
var CodexHookEvents = []string{"UserPromptSubmit", "PermissionRequest", "PostToolUse", "Stop", "Interrupt", "SessionEnd"}

// hookTimeoutSeconds: il comando `hook` esce subito; il tetto protegge Claude Code se il socket non risponde.
const hookTimeoutSeconds = 10

// PermissionHookTimeoutSeconds: l'hook di permesso aspetta la risposta dalla card per tutta la
// finestra adattiva, al più 60 minuti (§2.12); un minuto in più perché sia il connettore a chiuderla.
const PermissionHookTimeoutSeconds = 3660

// CodexPermissionHookTimeoutSeconds: l'hook di permesso di Codex aspetta al più codexHookWaitSeconds
// (tetto 600, §1.11); un minuto in più perché sia il connettore a chiuderlo. Il file è statico: l'attesa
// vera la impone il connettore con il valore della configurazione, questo è solo la rete di sicurezza.
const CodexPermissionHookTimeoutSeconds = protocol.MaxCodexHookWaitSeconds + 60

// codexShortHookTimeoutSeconds: Codex 0.172.0 taglia a 3 s il timeout di SessionEnd e Interrupt e
// avvisa se ne dichiariamo uno più lungo (`hooks/src/engine/discovery.rs`, normalize_command_hook).
const codexShortHookTimeoutSeconds = 3

// HookTimeout è il timeout scritto nelle impostazioni di Claude Code per l'evento.
func HookTimeout(event string) int { return HookTimeoutFor(protocol.AgentClaude, event) }

// HookTimeoutFor è il timeout scritto nel file degli hook dell'agente per l'evento.
func HookTimeoutFor(agent, event string) int {
	if agent == protocol.AgentCodex {
		switch event {
		case "PermissionRequest":
			return CodexPermissionHookTimeoutSeconds
		case "SessionEnd", "Interrupt":
			return codexShortHookTimeoutSeconds
		}
		return hookTimeoutSeconds
	}
	if event == "PermissionRequest" {
		return PermissionHookTimeoutSeconds
	}
	return hookTimeoutSeconds
}

// hookEventsFor sono gli eventi che hooks install registra per l'agente; nil per un agente senza
// adattatore con hook.
func hookEventsFor(agent string) []string {
	switch agent {
	case protocol.AgentClaude:
		return HookEvents
	case protocol.AgentCodex:
		return CodexHookEvents
	}
	return nil
}

// requiredEventsFor sono gli eventi che devono esserci perché l'adattatore valga (capacità `hooks`):
// per Claude Code i sette di base, per Codex tutti.
func requiredEventsFor(agent string) []string {
	if agent == protocol.AgentClaude {
		return baseHookEvents
	}
	return hookEventsFor(agent)
}

// FindClaude cerca Claude Code sull'host: nel PATH, poi nei percorsi d'installazione più comuni.
func FindClaude(home string) (string, bool) {
	if p, err := exec.LookPath("claude"); err == nil {
		return p, true
	}
	for _, p := range []string{
		filepath.Join(home, ".npm-global", "bin", "claude"),
		filepath.Join(home, ".local", "bin", "claude"),
		filepath.Join(home, ".claude", "local", "claude"),
		"/usr/local/bin/claude",
	} {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p, true
		}
	}
	return "", false
}

// SettingsPath è il file delle impostazioni utente di Claude Code.
func SettingsPath(home string) string { return filepath.Join(home, ".claude", "settings.json") }

// CodexHooksPath è il file degli hook utente di Codex (§1.23): `$CODEX_HOME/hooks.json`, default
// `~/.codex/hooks.json` (Codex 0.172.0, `hooks/src/engine/discovery.rs` load_hooks_json sulla cartella
// del layer utente). codexHome è il valore di CODEX_HOME, vuoto se non impostato.
func CodexHooksPath(home, codexHome string) string {
	if codexHome == "" {
		codexHome = filepath.Join(home, ".codex")
	}
	return filepath.Join(codexHome, "hooks.json")
}

// HooksPathFor è il file degli hook dell'agente; ok=false per un agente senza adattatore con hook.
func HooksPathFor(agent, home, codexHome string) (string, bool) {
	switch agent {
	case protocol.AgentClaude:
		return SettingsPath(home), true
	case protocol.AgentCodex:
		return CodexHooksPath(home, codexHome), true
	}
	return "", false
}

// isOurs riconosce un comando di hook scritto da questo connettore, anche se il binario è stato spostato.
func isOurs(cmd string) bool {
	return strings.Contains(cmd, "monsterterminal-connector") && strings.Contains(cmd, " hook ")
}

// HookCommand è il comando che Claude Code esegue per un evento.
func HookCommand(bin, stateDir, event string) (string, error) {
	return HookCommandFor(protocol.AgentClaude, bin, stateDir, event)
}

// HookCommandFor è il comando che l'agente esegue per un evento. Per Claude Code è quello di sempre;
// per Codex porta `-agent codex` prima di -state-dir (§1.23: lo stesso comando `hook` riconosce
// l'agente dal comando installato). Il flag è deterministico e visibile nel file, a differenza di
// un'inferenza dai campi dello stdin, che cambiano fra versioni.
func HookCommandFor(agent, bin, stateDir, event string) (string, error) {
	for _, s := range []string{bin, stateDir} {
		if s == "" || strings.ContainsAny(s, " \t\n'\"\\$`;&|<>") {
			return "", fmt.Errorf("percorso non utilizzabile in un comando di hook: %q", s)
		}
	}
	switch agent {
	case protocol.AgentClaude:
		return fmt.Sprintf("%s hook -state-dir %s %s", bin, stateDir, event), nil
	case protocol.AgentCodex:
		return fmt.Sprintf("%s hook -agent %s -state-dir %s %s", bin, protocol.AgentCodex, stateDir, event), nil
	}
	return "", fmt.Errorf("agente %q senza adattatore con hook", agent)
}

func readSettings(path string) (map[string]any, os.FileMode, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]any{}, 0o600, nil
	}
	if err != nil {
		return nil, 0, err
	}
	fi, err := os.Stat(path)
	if err != nil {
		return nil, 0, err
	}
	var m map[string]any
	if len(strings.TrimSpace(string(raw))) == 0 {
		m = map[string]any{}
	} else if err := json.Unmarshal(raw, &m); err != nil {
		return nil, 0, fmt.Errorf("%s non è JSON valido: non lo modifico: %w", path, err)
	}
	if m == nil {
		m = map[string]any{}
	}
	return m, fi.Mode().Perm(), nil
}

func writeSettings(path string, m map[string]any, mode os.FileMode, now time.Time) (backup string, err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	if old, err := os.ReadFile(path); err == nil {
		backup = fmt.Sprintf("%s.monsterterminal-%s.bak", path, now.UTC().Format("20060102T150405Z"))
		// Due scritture nello stesso secondo (hooks install -compiti: gli hook, poi il blocco env) danno
		// lo stesso nome: la copia che c'è già è il file di prima della prima scrittura, e resta quella.
		f, err := os.OpenFile(backup, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		switch {
		case errors.Is(err, os.ErrExist):
		case err != nil:
			return "", err
		default:
			if _, err := f.Write(old); err != nil {
				f.Close()
				return "", err
			}
			if err := f.Close(); err != nil {
				return "", err
			}
		}
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return backup, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".settings-*.json")
	if err != nil {
		return backup, err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		tmp.Close()
		return backup, err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return backup, err
	}
	if err := tmp.Close(); err != nil {
		return backup, err
	}
	return backup, os.Rename(name, path)
}

func hooksMap(m map[string]any) (map[string]any, error) {
	h, ok := m["hooks"]
	if !ok {
		return map[string]any{}, nil
	}
	hm, ok := h.(map[string]any)
	if !ok {
		return nil, errors.New(`"hooks" nelle impostazioni non è un oggetto: non lo modifico`)
	}
	return hm, nil
}

func entryHasOurs(entry any) bool {
	e, _ := entry.(map[string]any)
	list, _ := e["hooks"].([]any)
	for _, h := range list {
		hm, _ := h.(map[string]any)
		if c, _ := hm["command"].(string); isOurs(c) {
			return true
		}
	}
	return false
}

// Installed dice se gli hook del connettore per Claude Code sono nelle impostazioni (capacità `hooks`
// di hello).
func Installed(path string) bool { return InstalledFor(protocol.AgentClaude, path) }

// InstalledFor dice se nel file ci sono i nostri hook per tutti gli eventi dell'agente. Il file di Codex
// (`hooks.json`) ha la stessa forma di `settings.json#hooks`: evento → gruppi → handler (sorgenti
// 0.172.0, `protocol/src/hooks.rs` MatcherGroup e HookHandlerConfig).
func InstalledFor(agent, path string) bool {
	return eventsInstalled(requiredEventsFor(agent), path)
}

// SummaryHooksInstalled dice se nel file di Claude Code ci sono anche gli hook dei compiti (ADR 0410
// A7): se no, il resoconto della sessione porta solo l'ultimo messaggio finché non si rilancia
// hooks install.
func SummaryHooksInstalled(path string) bool { return eventsInstalled(SummaryHookEvents, path) }

func eventsInstalled(events []string, path string) bool {
	if events == nil {
		return false
	}
	m, _, err := readSettings(path)
	if err != nil {
		return false
	}
	hm, err := hooksMap(m)
	if err != nil {
		return false
	}
	for _, ev := range events {
		list, _ := hm[ev].([]any)
		found := false
		for _, e := range list {
			if entryHasOurs(e) {
				found = true
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// Install aggiunge gli hook di Claude Code mancanti e lascia intatti tutti gli altri. Idempotente: se
// sono già tutti presenti non scrive nulla. Prima di scrivere copia il file com'era.
func Install(path, bin, stateDir string, now time.Time) (changed bool, backup string, err error) {
	return InstallFor(protocol.AgentClaude, path, bin, stateDir, now)
}

// InstallFor è Install per l'agente: stesso file per forma, eventi, comando e timeout dell'agente. Per
// Codex non aggiunge chiavi di primo livello oltre a `hooks`: Codex rifiuta un `hooks.json` con altre
// chiavi (`config/src/hook_config.rs`, deny_unknown_fields: solo `description` e `hooks`). Per Claude
// Code imposta anche la modalità dei permessi quando non chiede (§1.21, vedi InstallResultFor).
func InstallFor(agent, path, bin, stateDir string, now time.Time) (changed bool, backup string, err error) {
	r, err := InstallResultFor(agent, path, bin, stateDir, now)
	return r.Changed, r.Backup, err
}

// InstallResult è l'esito di InstallResultFor: Changed se il file è stato scritto, Backup la copia di
// prima (vuota se il file non c'era), ModeSet se è stata impostata la modalità dei permessi.
type InstallResult struct {
	Changed bool
	Backup  string
	ModeSet bool
}

// DefaultPermissionMode è la modalità dei permessi che hooks install scrive per Claude Code (§1.21,
// «modalità dei permessi», 02/12/2026): chiede prima di eseguire, quindi emette PermissionRequest.
const DefaultPermissionMode = "default"

// NonAskingPermissionMode dice se la modalità dei permessi di Claude Code decide senza chiedere, e
// quindi non emette mai l'hook PermissionRequest: auto, bypassPermissions, dontAsk (§1.21). acceptEdits,
// plan, default e il suo alias manual chiedono ancora per i comandi.
func NonAskingPermissionMode(mode string) bool {
	switch mode {
	case "auto", "bypassPermissions", "dontAsk":
		return true
	}
	return false
}

// permissionsNeedMode dice se `permissions.defaultMode` va impostato: la chiave manca oppure vale una
// modalità che non chiede. Un valore di altro tipo si lascia com'è (è dell'utente).
func permissionsNeedMode(m map[string]any) (map[string]any, bool, error) {
	p, ok := m["permissions"]
	if !ok {
		return map[string]any{}, true, nil
	}
	pm, ok := p.(map[string]any)
	if !ok {
		return nil, false, errors.New(`"permissions" nelle impostazioni non è un oggetto: non lo modifico`)
	}
	v, ok := pm["defaultMode"]
	if !ok {
		return pm, true, nil
	}
	s, _ := v.(string)
	return pm, NonAskingPermissionMode(s), nil
}

// PermissionModeNeedsFix dice se hooks install cambierebbe la modalità dei permessi di Claude Code nel
// file delle impostazioni (§1.21). Un file illeggibile non ha nulla da cambiare: lo dirà InstallFor.
func PermissionModeNeedsFix(path string) bool {
	m, _, err := readSettings(path)
	if err != nil {
		return false
	}
	_, need, err := permissionsNeedMode(m)
	return err == nil && need
}

// InstallResultFor è InstallFor con l'esito completo. Solo per Claude Code (§1.21, D1 del 02/12/2026)
// scrive anche `permissions.defaultMode = "default"` quando la chiave manca o vale auto,
// bypassPermissions o dontAsk: in quelle modalità Claude Code non chiede e l'hook PermissionRequest non
// parte mai, quindi nessuna richiesta arriva sulla card. Lascia acceptEdits, plan, default e manual, e
// ogni altra chiave di `permissions`. Idempotente: se non c'è nulla da cambiare non scrive.
func InstallResultFor(agent, path, bin, stateDir string, now time.Time) (InstallResult, error) {
	events := hookEventsFor(agent)
	if events == nil {
		return InstallResult{}, fmt.Errorf("agente %q senza adattatore con hook", agent)
	}
	m, mode, err := readSettings(path)
	if err != nil {
		return InstallResult{}, err
	}
	hm, err := hooksMap(m)
	if err != nil {
		return InstallResult{}, err
	}
	var perms map[string]any
	setMode := false
	if agent == protocol.AgentClaude {
		if perms, setMode, err = permissionsNeedMode(m); err != nil {
			return InstallResult{}, err
		}
	}
	changed := false
	for _, ev := range events {
		cmd, err := HookCommandFor(agent, bin, stateDir, ev)
		if err != nil {
			return InstallResult{}, err
		}
		list, _ := hm[ev].([]any)
		present := false
		for _, e := range list {
			if entryHasOurs(e) {
				present = true
			}
		}
		if present {
			continue
		}
		hm[ev] = append(list, map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": cmd, "timeout": HookTimeoutFor(agent, ev)}},
		})
		changed = true
	}
	if !changed && !setMode {
		return InstallResult{}, nil
	}
	if changed {
		m["hooks"] = hm
	}
	if setMode {
		perms["defaultMode"] = DefaultPermissionMode
		m["permissions"] = perms
	}
	backup, err := writeSettings(path, m, mode, now)
	return InstallResult{Changed: true, Backup: backup, ModeSet: setMode}, err
}

// Remove toglie solo gli hook del connettore. Idempotente. Non tocca `permissions`: la modalità dei
// permessi scritta da InstallFor resta una scelta dell'utente (§1.21).
func Remove(path string, now time.Time) (changed bool, backup string, err error) {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return false, "", nil
	}
	m, mode, err := readSettings(path)
	if err != nil {
		return false, "", err
	}
	hm, err := hooksMap(m)
	if err != nil {
		return false, "", err
	}
	for ev, v := range hm {
		list, ok := v.([]any)
		if !ok {
			continue
		}
		var keep []any
		for _, e := range list {
			em, ok := e.(map[string]any)
			if !ok {
				keep = append(keep, e)
				continue
			}
			hooks, _ := em["hooks"].([]any)
			var rest []any
			for _, h := range hooks {
				hmm, _ := h.(map[string]any)
				if c, _ := hmm["command"].(string); isOurs(c) {
					changed = true
					continue
				}
				rest = append(rest, h)
			}
			if len(rest) == 0 && len(hooks) > 0 {
				continue // la voce conteneva solo i nostri
			}
			em["hooks"] = rest
			keep = append(keep, em)
		}
		if len(keep) == 0 {
			delete(hm, ev)
		} else {
			hm[ev] = keep
		}
	}
	if !changed {
		return false, "", nil
	}
	if len(hm) == 0 {
		delete(m, "hooks")
	} else {
		m["hooks"] = hm
	}
	backup, err = writeSettings(path, m, mode, now)
	return true, backup, err
}
