// Package agents traduce gli eventi degli agenti AI negli stati comuni di ADR 0410 D1 e li scrive nel
// giornale come agent.state (spec monsterterminal-saas.md §1.8, §1.21).
//
// Due sorgenti nella fetta 1: gli hook di Claude Code (adattatore con hook, ADR 0410 D2), che arrivano dal
// comando `hook` su un socket Unix locale, e il timer di inattività per le sessioni senza adattatore
// (livello generico, ADR 0410 D3). Dalla Fase 2 (ADR 0410 A5, §1.23) lo stesso comando e lo stesso
// socket servono gli hook di Codex CLI: la riga porta l'agente. Gli eventi portano solo metadati: mai
// prompt, output o comandi.
package agents

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"sync"
	"time"

	"github.com/monsterterminal/connector/internal/protocol"
)

// HookMessage è la riga che il comando `hook` manda al connettore. Solo metadati (§1.21).
type HookMessage struct {
	Event   string `json:"event"`
	Session string `json:"session"`
	// Agent (Fase 2, §1.23): protocol.AgentClaude o protocol.AgentCodex; vuoto vale Claude Code, così
	// una riga di un binario precedente resta leggibile.
	Agent string `json:"agent,omitempty"`
	// ClaudeSession è il session_id dell'agente (anche per Codex: la chiave JSON resta quella storica
	// del socket).
	ClaudeSession    string `json:"claudeSession,omitempty"`
	NotificationType string `json:"notificationType,omitempty"`
	// Solo con PermissionRequest (spec §1.21 «Hook di permesso», §2.12): lo strumento e il suo input
	// già ridotto al contesto della richiesta (comando esatto o input compatto), al più
	// protocol.MaxRequestDetail byte, con l'avviso di troncamento.
	Action          string `json:"action,omitempty"`
	Detail          string `json:"detail,omitempty"`
	DetailTruncated bool   `json:"detailTruncated,omitempty"`
	// Kind (fetta 3b, §2.14): protocol.KindQuestion quando lo strumento è AskUserQuestion, con le
	// domande già nei tetti dello schema (protocol.NormalizeQuestions); vuoto = permesso.
	Kind      string              `json:"kind,omitempty"`
	Questions []protocol.Question `json:"questions,omitempty"`
	// PermissionMode (§1.21, «modalità dei permessi», 02/12/2026): il permission_mode di Claude Code
	// per ogni evento che lo porta. Dalla 0.14.0 (ADR 0410 A7 punto 3) va anche al backend, in
	// agent.state, normalizzato (manual → default) e sticky per sessione.
	PermissionMode string `json:"permissionMode,omitempty"`
	// SummaryOffer (ADR 0410 A7, piano L1 D1): l'hook HA materiale per il resoconto (ultimo messaggio,
	// compito, rollout) e chiede se mandarlo. Il connettore risponde SummaryReply sulla stessa
	// connessione; solo con «true» arriva la seconda riga (HookSummary). Il testo non passa mai sul
	// socket senza il consenso doppio (§1.21 emendata l'8/12, A7).
	SummaryOffer bool `json:"summaryOffer,omitempty"`
}

// Decision è la riga che il connettore scrive all'hook di permesso in attesa (§2.12): Behavior vuoto
// = nessuna decisione, il prompt nel terminale resta l'unica via. Answers (§2.14) solo per una
// domanda: una risposta per domanda, nell'ordine delle domande, che l'hook mette in updatedInput.
type Decision struct {
	Behavior string            `json:"behavior,omitempty"`
	Message  string            `json:"message,omitempty"`
	Answers  []protocol.Answer `json:"answers,omitempty"`
}

// MaxHookLine è la lunghezza massima di una riga sul socket: il contesto di un permesso (16 KiB), le
// domande di AskUserQuestion nei tetti dello schema (meno di 32 KiB, §2.14) e i metadati.
const MaxHookLine = 64 << 10

// PermissionHandler prende in carico la connessione di un hook di permesso, che resta aperta finché
// arriva la risposta dalla card o scade la finestra (§2.12).
type PermissionHandler interface {
	HandlePermission(m HookMessage, c net.Conn)
}

// AgentID è l'agente della riga: vuoto vale Claude Code.
func (m HookMessage) AgentID() string {
	if m.Agent == "" {
		return protocol.AgentClaude
	}
	return m.Agent
}

// HookAgents sono gli agenti serviti dal comando `hook` (adattatore con hook, ADR 0410 D2 e A5).
var HookAgents = []string{protocol.AgentClaude, protocol.AgentCodex}

// IsHookAgent dice se l'agente ha l'adattatore con hook.
func IsHookAgent(agent string) bool {
	for _, a := range HookAgents {
		if a == agent {
			return true
		}
	}
	return false
}

// StateFor traduce un evento dell'agente nello stato comune (tabella di §1.21 per Claude Code, §1.23
// per Codex). ok=false per gli eventi che non producono stati e per un agente sconosciuto.
func StateFor(m HookMessage) (state, waitingFor string, ok bool) {
	switch m.AgentID() {
	case protocol.AgentClaude:
		return stateForClaude(m)
	case protocol.AgentCodex:
		return stateForCodex(m)
	}
	return "", "", false
}

// stateForCodex: gli eventi che Codex 0.172.0 emette davvero (sorgenti al tag rust-v0.172.0,
// `hooks/src/lib.rs`): niente Notification né StopFailure. Interrupt è il turno interrotto dalla
// persona (`core/src/hook_runtime.rs` run_turn_interrupt_hooks): l'agente torna ad aspettare il prompt,
// come dopo Stop. Da confermare con la registrazione della sequenza reale sul banco (piano L1, R1).
func stateForCodex(m HookMessage) (state, waitingFor string, ok bool) {
	switch m.Event {
	case "UserPromptSubmit":
		return protocol.StateWorking, "", true
	case "PermissionRequest":
		return protocol.StateWaiting, protocol.WaitPermission, true
	case "PostToolUse":
		return protocol.StateWorking, "", true
	case "Stop", "Interrupt":
		return protocol.StateFinished, "", true
	case "SessionEnd":
		return protocol.StateIdle, "", true
	}
	return "", "", false
}

// stateForClaude è la tabella degli eventi di Claude Code (§1.21).
func stateForClaude(m HookMessage) (state, waitingFor string, ok bool) {
	switch m.Event {
	case "UserPromptSubmit":
		return protocol.StateWorking, "", true
	case "Notification":
		switch m.NotificationType {
		case "permission_prompt":
			return protocol.StateWaiting, protocol.WaitPermission, true
		case "idle_prompt":
			return protocol.StateWaiting, protocol.WaitUnknown, true
		}
	case "PermissionRequest":
		if m.Kind == protocol.KindQuestion {
			// Fetta 3b (§1.21, §2.14): AskUserQuestion arriva come PermissionRequest.
			return protocol.StateWaiting, protocol.WaitQuestion, true
		}
		return protocol.StateWaiting, protocol.WaitPermission, true
	case "PostToolUse":
		// Fetta 2 (§1.21 «Hook di permesso», §2.12): lo strumento ha girato, l'agente lavora; serve a
		// chiudere subito una richiesta di permesso risolta nel terminale.
		return protocol.StateWorking, "", true
	case "Stop":
		return protocol.StateFinished, "", true
	case "StopFailure":
		return protocol.StateError, "", true
	case "SessionEnd":
		return protocol.StateIdle, "", true
	}
	return "", "", false
}

// Appender scrive un evento nel giornale (implementato da *journal.Journal).
type Appender interface {
	Append(kind string, data any) (protocol.Event, error)
}

type key struct{ agent, state, waiting, requestID, mode string }

// Transition è ciò che un osservatore vede a ogni stato scritto nel giornale.
type Transition struct{ Session, Agent, State, WaitingFor, RequestID string }

// Tracker tiene l'ultimo stato per sessione e scrive agent.state solo alle transizioni.
type Tracker struct {
	j   Appender
	now func() time.Time
	log *slog.Logger

	mu          sync.Mutex
	last        map[string]key
	adapterSeen map[string]time.Time // ultimo stato da un adattatore, per escludere il timer generico
	modeWarned  map[[2]string]bool   // (sessione, modalità) già segnalate nel log (§1.21)
	modes       map[string]string    // modalità dei permessi per sessione, sticky (A7 punto 3, D5)
	observers   []func(Transition)
	// Timer di inattività (idle.go, ADR 0410 A9 punto 10): l'ultimo ridisegno chiesto dal connettore per
	// sessione (NoteRedraw), l'ultima attività accettata dal timer, e le sessioni che il timer ha messo in
	// «inattivo» col nome dell'adattatore dopo il suo silenzio (quiet).
	redraws  map[string]time.Time
	activity map[string]time.Time
	quiet    map[string]bool

	// Permission, se presente, riceve le connessioni degli hook PermissionRequest (fetta 2).
	Permission PermissionHandler
	// Summaries, se presente, riceve il materiale del resoconto (ADR 0410 A7) e decide la stretta di mano.
	Summaries *Summaries
}

// OnTransition registra un osservatore chiamato, fuori dal lock, a ogni stato scritto nel giornale.
func (t *Tracker) OnTransition(fn func(Transition)) {
	t.mu.Lock()
	t.observers = append(t.observers, fn)
	t.mu.Unlock()
}

// NewTracker crea il tracker.
func NewTracker(j Appender, now func() time.Time, log *slog.Logger) *Tracker {
	if now == nil {
		now = time.Now
	}
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Tracker{j: j, now: now, log: log, last: map[string]key{}, adapterSeen: map[string]time.Time{}, modeWarned: map[[2]string]bool{}, modes: map[string]string{},
		redraws: map[string]time.Time{}, activity: map[string]time.Time{}, quiet: map[string]bool{}}
}

// Apply registra uno stato. Restituisce true se è una transizione (e quindi è stato scritto).
func (t *Tracker) Apply(session, agent, state, source, waitingFor string) (bool, error) {
	return t.ApplyRequest(session, agent, state, source, waitingFor, "")
}

// ApplyRequest è Apply con il requestId di una richiesta aperta (§2.9 punto 1): un permesso nuovo
// sulla stessa sessione è una transizione anche se lo stato non cambia.
func (t *Tracker) ApplyRequest(session, agent, state, source, waitingFor, requestID string) (bool, error) {
	if !protocol.IsSessionName(session) {
		return false, errors.New("nome di sessione fuori regola")
	}
	if state != protocol.StateWaiting {
		waitingFor, requestID = "", ""
	}
	t.mu.Lock()
	mode := ""
	if agent != protocol.AgentGeneric {
		mode = t.modes[session] // il livello generico non la manda (A7 punto 3)
	}
	k := key{agent, state, waitingFor, requestID, mode}
	if source != protocol.SourceIdle {
		t.adapterSeen[session] = t.now()
		delete(t.quiet, session) // l'adattatore è tornato a parlare: il timer non lo tiene più
	}
	prev, had := t.last[session]
	if had && prev == k {
		t.mu.Unlock()
		return false, nil
	}
	// La stessa attesa senza requestId non è una transizione: dopo un PermissionRequest arriva la
	// Notification permission_prompt di Claude Code (§1.21), che dice la stessa cosa senza conoscere
	// la richiesta. Se la cambiassimo di chiave chiuderemmo la richiesta appena aperta come superata
	// (prova dal vivo del 2026-10-18) e scriveremmo un agent.state doppio nel giornale.
	// Lo stesso vale per una domanda aperta (fetta 3b, §2.14): AskUserQuestion arriva come
	// PermissionRequest e la Notification che segue dice «permesso», ma la richiesta aperta è la
	// domanda: la stessa Notification non deve chiuderla.
	if had && requestID == "" && state == protocol.StateWaiting && prev.agent == agent &&
		prev.state == state && prev.requestID != "" &&
		(prev.waiting == waitingFor || (prev.waiting == protocol.WaitQuestion && waitingFor == protocol.WaitPermission)) {
		t.mu.Unlock()
		return false, nil
	}
	t.last[session] = k
	obs := append([]func(Transition){}, t.observers...)
	t.mu.Unlock()
	_, err := t.j.Append(protocol.KindAgentState, protocol.AgentState{
		Session: session, Agent: agent, State: state, Source: source, WaitingFor: waitingFor, RequestID: requestID, PermissionMode: mode,
	})
	if err != nil {
		return true, err
	}
	t.log.Info("stato dell'agente", "sessione", session, "agente", agent, "stato", state, "attesa", waitingFor)
	for _, fn := range obs {
		fn(Transition{Session: session, Agent: agent, State: state, WaitingFor: waitingFor, RequestID: requestID})
	}
	return true, nil
}

// adapterActiveSince dice se un adattatore ha dato uno stato per la sessione dopo t0.
func (t *Tracker) adapterActiveSince(session string, t0 time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	at, ok := t.adapterSeen[session]
	return ok && at.After(t0)
}

func (t *Tracker) lastState(session string) (key, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	k, ok := t.last[session]
	return k, ok
}

// notePermissionMode logga a livello WARN, una volta per sessione tmux e valore, che Claude Code è in
// una modalità che non chiede (§1.21, D3 del 02/12/2026): le richieste di permesso non partono, quindi
// non arrivano sulla card.
func (t *Tracker) notePermissionMode(m HookMessage) {
	if !NonAskingPermissionMode(m.PermissionMode) {
		return
	}
	k := [2]string{m.Session, m.PermissionMode}
	t.mu.Lock()
	seen := t.modeWarned[k]
	t.modeWarned[k] = true
	t.mu.Unlock()
	if seen {
		return
	}
	t.log.Warn(fmt.Sprintf("Claude Code in modalità %s nella sessione %s: le richieste non arriveranno sulla card", m.PermissionMode, m.Session),
		"sessione", m.Session, "modalità", m.PermissionMode)
}

// setMode registra la modalità dei permessi della sessione (sticky: un evento che non la porta non la
// cancella), normalizzata al protocollo; un valore fuori enum si ignora.
func (t *Tracker) setMode(m HookMessage) {
	mode := protocol.NormalizePermissionMode(m.PermissionMode)
	if mode == "" {
		return
	}
	t.mu.Lock()
	t.modes[m.Session] = mode
	t.mu.Unlock()
}

// HandleHook applica una riga del socket. A SessionEnd il resoconto della sessione si cancella (A7:
// «cancellata a session.ended»).
func (t *Tracker) HandleHook(m HookMessage) error {
	t.notePermissionMode(m)
	t.setMode(m)
	if m.Event == "SessionEnd" && t.Summaries != nil {
		t.Summaries.Forget(m.Session)
	}
	state, waiting, ok := StateFor(m)
	if !ok {
		return nil
	}
	_, err := t.Apply(m.Session, m.AgentID(), state, protocol.SourceHook, waiting)
	return err
}

// Listen apre il socket degli hook e lo serve finché ctx non termina. Il socket è 0600: lo usa solo
// l'utente del connettore, lo stesso che esegue Claude Code (ADR 0409 D5).
func Listen(ctx context.Context, path string, t *Tracker) error {
	_ = os.Remove(path) // un socket rimasto da un'uscita brusca
	l, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		l.Close()
		return err
	}
	go func() {
		<-ctx.Done()
		l.Close()
	}()
	defer os.Remove(path)
	for {
		c, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		// Una connessione alla volta, nell'ordine di arrivo: due hook ravvicinati (Notification e poi
		// Stop) serviti in parallelo potrebbero applicarsi al contrario e lasciare lo stato sbagliato.
		// Le righe sono piccole e il tetto di 2 s impedisce a un client lento di fermare gli altri a lungo.
		t.serve(c)
	}
}

func (t *Tracker) serve(c net.Conn) {
	keep := false
	defer func() {
		if !keep {
			c.Close()
		}
	}()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	sc := bufio.NewScanner(io.LimitReader(c, MaxHookLine+1))
	sc.Buffer(make([]byte, MaxHookLine+1), MaxHookLine+1)
	if !sc.Scan() {
		return
	}
	var m HookMessage
	if err := protocol.DecodeStrict(sc.Bytes(), &m); err != nil {
		t.log.Warn("riga di hook non valida, scartata")
		return
	}
	if m.Event == "PermissionRequest" {
		t.notePermissionMode(m)
		t.setMode(m)
		t.mu.Lock()
		h := t.Permission
		t.mu.Unlock()
		if h == nil {
			return // senza gestore delle richieste l'hook esce subito: il prompt resta nel terminale
		}
		// La connessione passa al gestore, che la tiene aperta per tutta la finestra: non deve
		// fermare la coda degli altri hook.
		_ = c.SetDeadline(time.Time{})
		keep = true
		go h.HandlePermission(m, c)
		return
	}
	if err := t.HandleHook(m); err != nil {
		t.log.Warn("stato dell'agente non registrato", "errore", err.Error())
	}
	if !m.SummaryOffer {
		return
	}
	// Stretta di mano del resoconto (ADR 0410 A7, D1): «sì» solo con il consenso doppio; il testo
	// arriva come seconda riga solo dopo il sì. Senza consenso l'hook esce e il testo muore con lui.
	want := t.Summaries != nil && t.Summaries.Wanted() && Offers(m.AgentID(), m.Event)
	raw, _ := json.Marshal(SummaryReply{Summary: want})
	if _, err := c.Write(append(raw, '\n')); err != nil {
		return
	}
	if !want {
		if t.Summaries != nil && !t.Summaries.Wanted() {
			t.Summaries.NoteOff(m.Session) // il motivo è il consenso; un'offerta su un evento che non ne porta tace
		}
		return
	}
	if !sc.Scan() {
		return
	}
	var h HookSummary
	if err := protocol.DecodeStrict(sc.Bytes(), &h); err != nil {
		t.log.Warn("riga del resoconto non valida, scartata")
		return
	}
	t.Summaries.Handle(m, h)
}

// Ask manda un hook di permesso al connettore attivo e aspetta la sua decisione (§2.12): la
// connessione resta aperta finché la card risponde o la finestra scade. Senza connettore restituisce
// subito nessuna decisione. Una decisione vuota = il prompt del terminale resta l'unica via.
// Alla fine di ctx (il SIGTERM che Claude Code manda all'hook quando l'utente annulla il prompt con
// Esc, §2.14) la connessione si chiude subito: per il connettore è il segnale che la richiesta è
// annullata nel terminale. Codex non manda SIGTERM: uccide il gruppo di processi dell'hook
// (`hooks/src/engine/command_runner.rs`, ProcessTreeGuard) e il connettore vede lo stesso EOF (§1.23).
func Ask(ctx context.Context, path string, m HookMessage, connectTimeout, wait time.Duration) (Decision, error) {
	raw, err := json.Marshal(m)
	if err != nil {
		return Decision{}, err
	}
	if len(raw) > MaxHookLine {
		return Decision{}, errors.New("riga di hook troppo lunga")
	}
	c, err := net.DialTimeout("unix", path, connectTimeout)
	if err != nil {
		return Decision{}, err
	}
	defer c.Close()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			c.Close() // sblocca la lettura: l'hook esce senza decisione
		case <-done:
		}
	}()
	_ = c.SetWriteDeadline(time.Now().Add(connectTimeout))
	if _, err := c.Write(append(raw, '\n')); err != nil {
		return Decision{}, err
	}
	_ = c.SetReadDeadline(time.Now().Add(wait))
	sc := bufio.NewScanner(io.LimitReader(c, MaxHookLine+1))
	sc.Buffer(make([]byte, MaxHookLine+1), MaxHookLine+1)
	if !sc.Scan() {
		return Decision{}, nil // connettore fermato o finestra chiusa senza riga: nessuna decisione
	}
	var d Decision
	if err := protocol.DecodeStrict(sc.Bytes(), &d); err != nil {
		return Decision{}, err
	}
	return d, nil
}

// Send manda una riga al connettore attivo; errore se non risponde entro il tempo.
func Send(path string, m HookMessage, timeout time.Duration) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if len(raw) > MaxHookLine {
		return errors.New("riga di hook troppo lunga")
	}
	c, err := net.DialTimeout("unix", path, timeout)
	if err != nil {
		return err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(timeout))
	_, err = c.Write(append(raw, '\n'))
	return err
}
