package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/monsterterminal/connector/internal/agents"
	"github.com/monsterterminal/connector/internal/agents/opencode"
	"github.com/monsterterminal/connector/internal/journal"
	"github.com/monsterterminal/connector/internal/protocol"
)

// hookSocket è il socket locale degli hook nella cartella di stato (spec §1.21).
func hookSocket(stateDir string) string { return filepath.Join(stateDir, "hook.sock") }

// tmuxPaneSession ricava il nome della sessione tmux del pannello. tmux trova il proprio server dalla
// variabile TMUX, ereditata dal processo dell'hook.
func tmuxPaneSession(pane string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "tmux", "display-message", "-p", "-t", pane, "#S").Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// cmdHook è il comando che Claude Code (spec §1.21) o Codex (§1.23, `-agent codex`) esegue a ogni
// evento. Non scrive mai sullo standard output, non fallisce mai: fuori da tmux, senza connettore
// attivo, con un evento o un agente ignoto non fa nulla. ctx finisce col SIGTERM che Claude Code manda
// all'hook di permesso in attesa quando l'utente annulla il prompt con Esc (§2.14): l'hook chiude la
// connessione ed esce senza decisione. Codex invece uccide il gruppo di processi: l'EOF arriva da sé.
// Restituisce il codice d'uscita: sempre exitOK, salvo l'unica eccezione di §1.21 («modalità dei
// permessi», 02/12/2026): UserPromptSubmit di Claude Code in una modalità che non chiede esce con 2.
func (a app) cmdHook(ctx context.Context, event, stateDir, agent string) int {
	known := false
	for _, e := range hookEventsOf(agent) {
		if e == event {
			known = true
		}
	}
	pane := a.getenv("TMUX_PANE")
	// L'input va letto comunque: l'agente lo scrive e si aspetta che venga consumato.
	raw, _ := io.ReadAll(io.LimitReader(a.stdin, 1<<20))
	if !known || pane == "" {
		return exitOK
	}
	var in hookInput
	_ = json.Unmarshal(raw, &in)
	session, err := a.paneSession(pane)
	if err != nil || !protocol.IsSessionName(session) {
		return exitOK
	}
	msg := agents.HookMessage{Event: event, Session: session, NotificationType: in.NotificationType}
	if agent != protocol.AgentClaude {
		msg.Agent = agent // vuoto = Claude Code: la riga resta quella di sempre
	} else if len(in.PermissionMode) <= 64 {
		msg.PermissionMode = in.PermissionMode
	}
	if len(in.SessionID) <= 128 {
		msg.ClaudeSession = in.SessionID
	}
	if agent == protocol.AgentClaude && event == "UserPromptSubmit" && agents.NonAskingPermissionMode(in.PermissionMode) {
		// §1.21, D2 del 02/12/2026: l'unica eccezione a «un hook non blocca mai Claude Code». In questa
		// modalità le richieste non arriverebbero sul telefono: il prompt è bloccato (exit 2), lo stderr
		// è mostrato nel terminale e al connettore non va nulla, perché l'agente non lavora.
		fmt.Fprintf(a.stderr, permissionModeBlocked, in.PermissionMode, in.PermissionMode)
		return exitPromptBlocked
	}
	if event != "PermissionRequest" {
		// Resoconto (ADR 0410 A7, piano L1 D1): per gli eventi che portano materiale l'hook lo OFFRE e lo
		// manda solo dopo il «sì» del connettore, che lo dà con il consenso doppio. Mai il prompt
		// (UserPromptSubmit non è fra gli eventi che offrono, e `prompt` non è nemmeno decodificato).
		var hs *agents.HookSummary
		if agents.Offers(agent, event) {
			hs = summaryMaterial(agent, event, in)
		}
		_ = agents.Offer(hookSocket(stateDir), msg, hs, time.Second)
		return exitOK
	}
	// Hook di permesso (§1.21 «Hook di permesso», §2.12; §1.23 per Codex): porta al connettore lo
	// strumento e il suo input e aspetta la decisione dalla card: per Claude Code la finestra adattiva,
	// col prompt nel terminale in parallelo (chi risponde prima vince); per Codex l'attesa configurata,
	// perché finché l'hook vive la TUI non mostra il prompt.
	if in.ToolName == "" {
		return exitOK
	}
	msg.Action = in.ToolName
	if agent == protocol.AgentClaude && in.ToolName == toolAskUserQuestion {
		// Fetta 3b (§2.14): le domande di Claude Code arrivano come PermissionRequest di AskUserQuestion.
		// Solo Claude Code: Codex non ha lo strumento, e un `updatedInput` nella decisione lo farebbe
		// fallire chiuso (hooks/src/schema.rs, PermissionRequestDecisionWire).
		msg.Kind = protocol.KindQuestion
		msg.Questions = askQuestions(in.ToolInput)
		msg.Detail, msg.DetailTruncated = protocol.TruncateDetail(questionDetail(msg.Questions))
	} else {
		msg.Detail, msg.DetailTruncated = protocol.TruncateDetail(permissionDetail(in.ToolInput))
	}
	wait := time.Duration(agents.HookTimeoutFor(agent, "PermissionRequest")) * time.Second
	d, err := agents.Ask(ctx, hookSocket(stateDir), msg, time.Second, wait)
	if err != nil || d.Behavior == "" {
		return exitOK
	}
	var decision map[string]any
	if msg.Kind == protocol.KindQuestion {
		decision = questionDecision(d, in.ToolInput, msg.Questions)
	} else {
		decision = permissionDecision(d)
	}
	if decision == nil {
		return exitOK
	}
	// La riga nella forma documentata da entrambi gli agenti (Claude Code §1.21; Codex 0.172.0
	// hooks/src/schema.rs): hookEventName poi decision, in quest'ordine, così il test la confronta
	// byte per byte.
	out := hookOutput{Output: hookSpecificOutput{HookEventName: "PermissionRequest", Decision: decision}}
	enc, err := json.Marshal(out)
	if err != nil {
		return exitOK
	}
	fmt.Fprintln(a.stdout, string(enc))
	return exitOK
}

// hookInput sono i SOLI campi dello stdin dell'hook che il comando legge (Claude Code §1.21, doc degli
// hook del 2026-12-08; Codex §1.23). Il `prompt` di UserPromptSubmit NON c'è, di proposito (ADR 0410 A7
// decisione 5): non si legge, non si manda, nemmeno con il consenso.
type hookInput struct {
	SessionID        string          `json:"session_id"`
	PermissionMode   string          `json:"permission_mode"`
	NotificationType string          `json:"notification_type"`
	ToolName         string          `json:"tool_name"`
	ToolInput        json.RawMessage `json:"tool_input"`
	// Stop di Claude Code: il testo dell'ultima risposta (doc: «usa questo campo, non il transcript»).
	LastAssistantMessage string `json:"last_assistant_message"`
	// TaskCreated / TaskCompleted di Claude Code.
	TaskID      string `json:"task_id"`
	TaskSubject string `json:"task_subject"`
	// Codex: il percorso del rollout della sessione (Fase 0 §3.1); null per Claude Code lo lascia vuoto.
	TranscriptPath string `json:"transcript_path"`
}

// summaryMaterial è il materiale del resoconto per l'evento, già nei massimi dei campi (2000 rune di
// testo, 200 di titolo, con l'avviso di taglio); nil se l'evento non ne porta.
func summaryMaterial(agent, event string, in hookInput) *agents.HookSummary {
	switch {
	case agent == protocol.AgentClaude && event == "Stop":
		if in.LastAssistantMessage == "" {
			return nil
		}
		text, cut := protocol.CutRunes(in.LastAssistantMessage, protocol.MaxSummaryTextRunes)
		return &agents.HookSummary{Text: text, Truncated: cut}
	case agent == protocol.AgentClaude && (event == "TaskCreated" || event == "TaskCompleted"):
		if in.TaskSubject == "" {
			return nil
		}
		title, cut := protocol.CutRunes(in.TaskSubject, protocol.MaxSummaryTitleRunes)
		id := in.TaskID
		if len(id) > 128 {
			id = id[:128]
		}
		status := protocol.ItemPending
		if event == "TaskCompleted" {
			status = protocol.ItemCompleted
		}
		return &agents.HookSummary{TaskID: id, TaskSubject: title, TaskStatus: status, Truncated: cut}
	case agent == protocol.AgentCodex && (event == "Stop" || event == "PostToolUse"):
		if in.TranscriptPath == "" || len(in.TranscriptPath) > 4096 {
			return nil
		}
		return &agents.HookSummary{TranscriptPath: in.TranscriptPath}
	}
	return nil
}

// exitPromptBlocked è il codice con cui l'hook UserPromptSubmit blocca e cancella il prompt: Claude
// Code mostra lo stderr all'utente (§1.21, D2 del 02/12/2026).
const exitPromptBlocked = 2

// permissionModeBlocked è il messaggio dell'hook UserPromptSubmit in una modalità che non chiede
// (§1.21, D2 del 02/12/2026); i due %s sono la modalità.
const permissionModeBlocked = "MonsterTerminal: Claude Code è in modalità «%s», quindi le richieste di permesso non arrivano sul telefono e il prompt non è stato inviato.\n" +
	"Passa alla modalità che chiede (Shift+Tab fino a «default», oppure riavvia con `claude --permission-mode manual`) e rimanda il prompt.\n" +
	"Se vuoi usare la modalità «%s» senza le card, togli gli hook con `monsterterminal-connector hooks remove`.\n"

// summaryHooksAdded è la riga di hooks install quando aggiunge gli hook dei compiti (ADR 0410 A7).
const summaryHooksAdded = "Hook dei compiti (TaskCreated, TaskCompleted) aggiunti per il Resoconto: con summary=yes nel file dell'host e il Resoconto acceso nello spazio di lavoro, i titoli dei compiti e l'ultimo messaggio dell'agente vanno al backend; mai l'output del terminale, mai i prompt."

// todoToolsHint è la riga di hooks install senza -compiti quando gli strumenti dei compiti di Claude Code
// non sono accesi (ADR 0410 A9 punto 6, §1.21).
const todoToolsHint = "Coi modelli Claude 5 Claude Code tiene spenti gli strumenti dei compiti (TaskCreated/TaskCompleted non scattano, il riquadro «Compiti» resta vuoto). Per accenderli: monsterterminal-connector hooks install -compiti"

// permissionModeSet è la riga di hooks install quando imposta la modalità dei permessi (§1.21, D1).
const permissionModeSet = "Modalità dei permessi di Claude Code impostata su «default» (chiede prima di eseguire): in modalità auto le richieste non arriverebbero sul telefono."

// hookOutput è lo standard output dell'hook di permesso: {"hookSpecificOutput":{"hookEventName":
// "PermissionRequest","decision":{…}}}.
type hookOutput struct {
	Output hookSpecificOutput `json:"hookSpecificOutput"`
}

type hookSpecificOutput struct {
	HookEventName string         `json:"hookEventName"`
	Decision      map[string]any `json:"decision"`
}

// toolAskUserQuestion è lo strumento con cui Claude Code fa le domande (banco del 2026-10-19, §2.14).
const toolAskUserQuestion = "AskUserQuestion"

// hookEventsOf sono gli eventi che il comando hook accetta per l'agente; nessuno per un agente ignoto.
func hookEventsOf(agent string) []string {
	switch agent {
	case protocol.AgentClaude:
		return agents.HookEvents
	case protocol.AgentCodex:
		return agents.CodexHookEvents
	}
	return nil
}

// agentLabel è il nome dell'agente nei messaggi di hooks install.
func agentLabel(agent string) string {
	if agent == protocol.AgentCodex {
		return "Codex"
	}
	return "Claude Code"
}

// askQuestions decodifica tool_input.questions di AskUserQuestion nella forma di Claude Code
// (question, header facoltativo, options[]{label, description}, multiSelect); i campi in più
// dello strumento si ignorano, un input non decodificabile dà nessuna domanda.
func askQuestions(input json.RawMessage) []protocol.Question {
	if len(input) == 0 {
		return nil
	}
	var in struct {
		Questions []protocol.Question `json:"questions"`
	}
	if json.Unmarshal(input, &in) != nil {
		return nil
	}
	return in.Questions
}

// questionDetail è il contesto di una domanda (§2.14): il testo della prima domanda, più
// «(+N domande)» se sono più di una.
func questionDetail(qs []protocol.Question) string {
	if len(qs) == 0 {
		return ""
	}
	if len(qs) == 1 {
		return qs[0].Question
	}
	return fmt.Sprintf("%s (+%d domande)", qs[0].Question, len(qs)-1)
}

// questionDecision è la decisione dell'hook per AskUserQuestion (§2.14 fatto 3): allow con
// updatedInput = tool_input originale, tutti i campi, più answers {«testo della domanda»: «risposta»}.
// Le risposte del connettore sono per posizione: la chiave è il testo originale della domanda in
// tool_input (non quello troncato ai tetti dello schema), così Claude Code la riconosce. Senza
// risposte nessuna decisione: il prompt resta nel terminale.
func questionDecision(d agents.Decision, input json.RawMessage, qs []protocol.Question) map[string]any {
	if d.Behavior != "allow" || len(d.Answers) == 0 {
		return nil
	}
	updated := map[string]any{}
	if len(input) > 0 {
		if err := json.Unmarshal(input, &updated); err != nil {
			return nil
		}
	}
	answers := map[string]string{}
	for i, a := range d.Answers {
		key := a.Question
		if i < len(qs) {
			key = qs[i].Question
		}
		answers[key] = a.Text
	}
	updated["answers"] = answers
	return map[string]any{"behavior": "allow", "updatedInput": updated}
}

// permissionDetail riduce tool_input al contesto della richiesta: il comando esatto quando c'è
// (Bash), altrimenti l'input compatto. Mai altro che questo (§1.8: il giornale resta pulito; qui si
// viaggia fuori dal giornale, §2.9 punto 2).
func permissionDetail(input json.RawMessage) string {
	if len(input) == 0 {
		return ""
	}
	var cmd struct {
		Command string `json:"command"`
	}
	if json.Unmarshal(input, &cmd) == nil && cmd.Command != "" {
		return cmd.Command
	}
	var compact bytes.Buffer
	if json.Compact(&compact, input) == nil {
		return compact.String()
	}
	return string(input)
}

// permissionDecision è l'oggetto decision dell'hook PermissionRequest di Claude Code.
func permissionDecision(d agents.Decision) map[string]any {
	out := map[string]any{"behavior": d.Behavior}
	if d.Behavior == "deny" && d.Message != "" {
		out["message"] = d.Message
	}
	return out
}

// cmdHooks installa o toglie gli hook di Claude Code (spec §1.21) o di Codex (`-agent codex`, §1.23),
// con la domanda di consenso.
//
// Con -compiti (solo install, solo Claude Code; ADR 0410 A9 punto 6) accende anche gli strumenti dei
// compiti nel blocco env di settings.json; senza, se sono spenti, stampa come accenderli.
func (a app) cmdHooks(action, stateDir string, yes, compiti bool, agent string) error {
	home, err := a.home()
	if err != nil {
		return err
	}
	path, ok := agents.HooksPathFor(agent, home, a.getenv("CODEX_HOME"))
	if !ok {
		return fmt.Errorf("hooks: agente %q sconosciuto (claude-code oppure codex)", agent)
	}
	if compiti && (action != "install" || agent != protocol.AgentClaude) {
		return errors.New("hooks: -compiti vale solo con hooks install di Claude Code")
	}
	label := agentLabel(agent)
	switch action {
	case "remove":
		changed, backup, err := agents.Remove(path, a.now())
		if err != nil {
			return err
		}
		if !changed {
			fmt.Fprintln(a.stdout, "Nessun hook del connettore da togliere.")
			return nil
		}
		fmt.Fprintf(a.stdout, "Hook del connettore tolti da %s (copia di prima: %s).\n", path, backup)
		return nil
	case "install":
	default:
		return fmt.Errorf("hooks: azione %q sconosciuta (install o remove)", action)
	}
	if !a.agentFound(home, agent) {
		fmt.Fprintf(a.stdout, "%s non trovato su questo host: nessun hook installato.\n", label)
		return nil
	}
	// Gli hook già presenti non bastano: per Claude Code anche la modalità dei permessi deve chiedere
	// (§1.21, D1 del 02/12/2026), altrimenti l'install la corregge; e devono esserci anche gli hook dei
	// compiti (ADR 0410 A7), che un'installazione della 0.10.0 non ha.
	summaryBefore := agent != protocol.AgentClaude || agents.SummaryHooksInstalled(path)
	if agents.InstalledFor(agent, path) && summaryBefore && (agent != protocol.AgentClaude || !agents.PermissionModeNeedsFix(path)) {
		fmt.Fprintf(a.stdout, "Le notifiche di %s sono già attive.\n", label)
		return a.todoTools(path, agent, compiti)
	}
	if !yes {
		fmt.Fprintf(a.stdout, "Ho trovato %s: attivo le notifiche? [S/n] ", label)
		line, err := bufio.NewReader(a.stdin).ReadString('\n')
		if err != nil && line == "" {
			fmt.Fprintln(a.stdout)
			return errors.New("nessuna risposta: notifiche non attivate (per rispondere sì senza terminale usare -yes)")
		}
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "", "s", "si", "sì", "y", "yes":
		default:
			fmt.Fprintln(a.stdout, "Notifiche non attivate.")
			return nil
		}
	}
	bin, err := a.executable()
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(bin); err == nil {
		bin = resolved
	}
	abs, err := filepath.Abs(stateDir)
	if err != nil {
		return err
	}
	res, err := agents.InstallResultFor(agent, path, bin, abs, a.now())
	if err != nil {
		return err
	}
	msg := fmt.Sprintf("Notifiche di %s attivate: hook aggiunti in %s.", label, path)
	if res.Backup != "" {
		msg += fmt.Sprintf(" Copia di prima: %s.", res.Backup)
	}
	fmt.Fprintln(a.stdout, msg)
	if res.ModeSet {
		fmt.Fprintln(a.stdout, permissionModeSet)
	}
	if agent == protocol.AgentClaude && !summaryBefore {
		fmt.Fprintln(a.stdout, summaryHooksAdded)
	}
	if err := a.todoTools(path, agent, compiti); err != nil {
		return err
	}
	if agent == protocol.AgentCodex {
		// §1.23 «Fiducia agli hook» (decisione BOSS 2026-11-29): finché la persona non li approva, Codex
		// ignora hooks.json e la card non riceve nulla; il connettore non può darla al posto suo.
		fmt.Fprintln(a.stdout, "Codex esegue gli hook solo dopo che li hai approvati: nella TUI digita /hooks e dai fiducia a quelli di monsterterminal-connector. L'attesa della risposta dalla card è di 120 secondi (regolabile nel pannello del server); poi la domanda torna al terminale.")
	}
	return nil
}

// todoTools è la coda di hooks install per Claude Code (ADR 0410 A9 punto 6, §1.21): con -compiti scrive
// CLAUDE_CODE_ENABLE_TODO_TOOLS=true nel blocco env di settings.json (copia di sicurezza di
// writeSettings), senza stampa todoToolsHint se la variabile manca. Codex non c'entra.
func (a app) todoTools(path, agent string, compiti bool) error {
	if agent != protocol.AgentClaude {
		return nil
	}
	if !compiti {
		if !agents.TodoToolsEnabled(path) {
			fmt.Fprintln(a.stdout, todoToolsHint)
		}
		return nil
	}
	changed, backup, err := agents.EnableTodoTools(path, a.now())
	if err != nil {
		return fmt.Errorf("hooks install -compiti: %w", err)
	}
	if !changed {
		fmt.Fprintf(a.stdout, "Compiti già accesi: %s=true nel blocco env di %s.\n", agents.TodoToolsEnv, path)
		return nil
	}
	msg := fmt.Sprintf("Compiti accesi: %s=true nel blocco env di %s", agents.TodoToolsEnv, path)
	if backup != "" {
		msg += fmt.Sprintf(" (copia di prima: %s)", backup)
	}
	fmt.Fprintln(a.stdout, msg+". Vale per le sessioni di Claude Code avviate da ora.")
	return nil
}

// agentFound dice se l'agente è installato sull'host: Claude Code nei suoi percorsi noti, Codex nel PATH,
// nelle cartelle del profilo (path-add della ricetta) e nei percorsi noti.
func (a app) agentFound(home, agent string) bool {
	if agent == protocol.AgentClaude {
		_, ok := agents.FindClaude(home)
		return ok
	}
	_, ok := a.lookup(home, "codex")
	return ok
}

// adapterFor è hello.agents[].adapter (0.12.0, §1.23, ADR 0410 A5) per gli agenti con hook: hooks se i
// nostri hook sono nel file dell'agente, altrimenti generic. OpenCode lo decide l'adattatore local-api
// (agentsWithAdapter).
func (a app) adapterFor(home, agent string) string {
	switch agent {
	case protocol.AgentClaude, protocol.AgentCodex:
		if path, ok := agents.HooksPathFor(agent, home, a.getenv("CODEX_HOME")); ok && agents.InstalledFor(agent, path) {
			return protocol.AdapterHooks
		}
	}
	return protocol.AdapterGeneric
}

// agentsWithAdapter sono gli agenti rilevati con il loro adattatore, per hello: OpenCode porta
// local-api se il suo servizio risponde (§1.24), altrimenti generic.
func (a app) agentsWithAdapter(home string, oc *opencode.Adapter) []protocol.Agent {
	found := a.detect(home)
	out := make([]protocol.Agent, 0, len(found))
	for _, ag := range found {
		ag.Adapter = a.adapterFor(home, ag.Agent)
		if ag.Agent == protocol.AgentOpenCode && oc != nil {
			ag.Adapter = oc.AdapterKind()
		}
		out = append(out, ag)
	}
	return out
}

// startAgents avvia, per run, il socket degli hook, il timer di inattività, il gestore delle
// richieste di permesso (§2.12) e l'adattatore local-api di OpenCode (ADR 0410 A5, §1.24). Restituisce
// anche il tracker, a cui il terminale annota i ridisegni che chiede (ADR 0410 A9 punto 10).
func (a app) startAgents(ctx context.Context, log *slog.Logger, j *journal.Journal, stateDir string, summaryHost bool) (*agents.Tracker, *agents.Thresholds, *agents.Requests, *opencode.Adapter, *agents.Summaries) {
	tr := agents.NewTracker(j, a.now, log)
	th := agents.NewThresholds()
	home0, _ := a.home()
	// Resoconto (ADR 0410 A7): il primo cancello è summary=yes nel file dell'host; il secondo arriva
	// con welcome.summary (OnWelcome). I piani di Codex si leggono solo sotto la sua cartella delle sessioni.
	sm := agents.NewSummaries(agents.SummariesConfig{
		Host: summaryHost, CodexRoot: agents.CodexSessionsRoot(home0, a.getenv("CODEX_HOME")),
		Journal: j, Now: a.now, Logger: log,
	})
	tr.Summaries = sm
	rq := agents.NewRequests(agents.RequestsConfig{Socket: a.tmuxSocket, Now: a.now, Logger: log, Probe: a.sessionProbe}, tr)
	go func() {
		if err := agents.Listen(ctx, hookSocket(stateDir), tr); err != nil {
			log.Warn("socket degli hook non disponibile: gli stati di Claude Code non arrivano", "errore", err.Error())
		}
	}()
	go tr.WatchIdle(ctx, agents.IdleConfig{Socket: a.tmuxSocket}, th)
	home, _ := a.home()
	oc := opencode.New(opencode.Config{
		Home: home, XDGStateHome: a.getenv("XDG_STATE_HOME"), Socket: a.tmuxSocket,
		Requests: rq, Tracker: tr, Logger: log, Now: a.now,
	})
	go oc.Run(ctx)
	return tr, th, rq, oc, sm
}

// capabilities dichiarate in hello (§1.6): `hooks` se almeno un adattatore sa consegnare le richieste
// alla card — gli hook di Claude Code o di Codex installati (§1.23) o il servizio di OpenCode
// raggiungibile (local-api, §1.24); `auto-update` sempre, dalla v0.7.0 (ADR 0438): il connettore sa
// chiedere e preparare un aggiornamento. Che poi lo applichi lo dicono gli interruttori
// (autoUpdateEnabled in hello e l'interruttore del backend), non la capacità. `catalog-install` dalla
// v0.8.0 (ADR 0410 A4, §1.11): solo con catalog_install=yes nel file dell'host.
// `summary` dalla v0.11.0 (ADR 0410 A7 punto 4, §1.11): solo con summary=yes nel file dell'host; dice
// «so emettere agent.summary e il padrone della macchina lo permette», il backend decide il resto.
func (a app) capabilities(catalogInstall, localAPI, summary bool) []string {
	caps := []string{}
	if localAPI {
		caps = append(caps, "hooks")
	} else if home, err := a.home(); err == nil {
		for _, agent := range agents.HookAgents {
			if a.adapterFor(home, agent) == protocol.AdapterHooks {
				caps = append(caps, "hooks")
				break
			}
		}
	}
	if catalogInstall {
		caps = append(caps, protocol.CapabilityCatalogInstall)
	}
	if summary {
		caps = append(caps, protocol.CapabilitySummary)
	}
	return append(caps, "auto-update")
}
