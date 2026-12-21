package agents

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/monsterterminal/connector/internal/protocol"
)

// «Resoconto intelligente» lato connettore (ADR 0410 A7, spec §1.8 «Testo con consenso», §2.17, piano
// L1 dell'8/12/2026). L'evento agent.summary è l'unico che porta testo del cliente: i titoli dei
// compiti e l'ultimo messaggio dell'agente, MAI l'output del terminale e MAI il prompt dell'utente.
// Due cancelli, entrambi necessari (decisione BOSS 1): summary=yes nel file dell'host (Host) e
// summary: true nel welcome dello spazio (SetSpaceConsent). Senza uno dei due: nessun evento, nessun
// testo in memoria oltre il necessario — l'hook non manda nemmeno il testo sul socket, perché il
// connettore gli risponde «no» alla stretta di mano (SummaryReply) — e un log info una volta per sessione.
//
// Tetti: data ≤ 4 KiB (protocol.FitSummary), al più un agent.summary ogni Window per (sessione, kind)
// (coalescenza, D9), una sola lista di compiti in memoria per sessione, cancellata a SessionEnd e
// quando la sessione tmux sparisce (Forget).

// HookSummary è la SECONDA riga dell'hook sul socket, scritta solo dopo il «sì» del connettore: il
// materiale del resoconto, già nei massimi dei campi (l'hook taglia a 2000/200 rune e lo dice).
type HookSummary struct {
	// Text è last_assistant_message di Stop (Claude Code).
	Text      string `json:"text,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	// TaskID, TaskSubject, TaskStatus: TaskCreated (pending) e TaskCompleted (completed) di Claude Code.
	TaskID      string `json:"taskId,omitempty"`
	TaskSubject string `json:"taskSubject,omitempty"`
	TaskStatus  string `json:"taskStatus,omitempty"`
	// TranscriptPath è il rollout di Codex (Stop, PostToolUse): il connettore lo legge lui, sotto la
	// cartella delle sessioni di Codex soltanto.
	TranscriptPath string `json:"transcriptPath,omitempty"`
}

// SummaryReply è la risposta del connettore alla riga con summaryOffer: Summary vero = «manda il testo».
type SummaryReply struct {
	Summary bool `json:"summary"`
}

// SummaryWindow è la finestra di coalescenza per (sessione, kind).
const SummaryWindow = 2 * time.Second

// SummariesConfig configura Summaries.
type SummariesConfig struct {
	// Host è summary=yes nel file dell'host (§1.11): il primo cancello, fisso per tutta la corsa.
	Host bool
	// CodexRoot è la cartella delle sessioni di Codex (CodexSessionsRoot); vuota = niente piani.
	CodexRoot string
	Journal   Appender
	Now       func() time.Time
	Logger    *slog.Logger
	// Window: zero = SummaryWindow. After: sostituibile nei test; nil = time.AfterFunc.
	Window time.Duration
	After  func(d time.Duration, f func()) *time.Timer
}

type taskEntry struct {
	id, title, status string
}

type sessionSummary struct {
	agent     string
	tasks     []taskEntry // in ordine d'arrivo; al più protocol.MaxSummaryItems, le più recenti
	dropped   bool        // compiti scartati oltre il tetto: truncated
	text      string
	textCut   bool
	planPath  string
	dirty     map[string]bool        // kind con qualcosa di nuovo da emettere
	timers    map[string]*time.Timer // timer armato alla fine della finestra, per kind
	lastEmit  map[string]time.Time
	offLogged bool
	// planEvent è l'evento di Codex dell'ultima offerta del piano (Stop o PostToolUse); noPlanSent dice
	// che il «no-plan-tool» è già partito e non va ripetuto finché non compare un piano vero (ADR 0410
	// A9 punto 7).
	planEvent  string
	noPlanSent bool
}

func newSessionSummary() *sessionSummary {
	return &sessionSummary{dirty: map[string]bool{}, timers: map[string]*time.Timer{}, lastEmit: map[string]time.Time{}}
}

// Summaries tiene il resoconto per sessione e lo scrive nel giornale come agent.summary.
type Summaries struct {
	cfg SummariesConfig
	log *slog.Logger

	mu       sync.Mutex
	space    bool
	welcomed bool // il primo consenso del processo è arrivato (e loggato anche se spento)
	sessions map[string]*sessionSummary
}

// NewSummaries crea il registro. Non parte nulla: lavora a ogni riga dell'hook.
func NewSummaries(cfg SummariesConfig) *Summaries {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if cfg.Window == 0 {
		cfg.Window = SummaryWindow
	}
	if cfg.After == nil {
		cfg.After = time.AfterFunc
	}
	return &Summaries{cfg: cfg, log: cfg.Logger, sessions: map[string]*sessionSummary{}}
}

// HostConsent è il primo cancello (summary=yes), fisso per la corsa.
func (s *Summaries) HostConsent() bool { return s.cfg.Host }

// SetSpaceConsent registra welcome.summary e space.summary (il secondo cancello). Lo spegnimento cancella
// subito ogni testo in memoria e i timer: «nessun testo oltre il necessario». Il primo consenso del
// processo si logga anche quando è spento e resta spento (ADR 0410 A9 punto 10), col motivo.
func (s *Summaries) SetSpaceConsent(on bool) {
	s.mu.Lock()
	was, first := s.space, !s.welcomed
	s.welcomed = true
	s.space = on
	if !on {
		for _, ss := range s.sessions {
			ss.stopTimers()
		}
		s.sessions = map[string]*sessionSummary{}
	}
	s.mu.Unlock()
	if first && !on && !was {
		s.log.Info("Resoconto spento al collegamento: " + offReason(s.cfg.Host, false))
	}
	if on != was {
		if on && !s.cfg.Host {
			s.log.Info("lo spazio di lavoro ha acceso il Resoconto, ma summary=no nel file dell'host: nessun resoconto")
		} else if on {
			s.log.Info("Resoconto acceso: compiti ed esito delle sessioni vanno al backend (mai l'output, mai i prompt)")
		} else {
			s.log.Info("Resoconto spento dallo spazio di lavoro: testo in memoria cancellato")
		}
	}
}

// Wanted dice se il consenso doppio è valido adesso: solo allora l'hook riceve «sì» e il testo passa.
func (s *Summaries) Wanted() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.Host && s.space
}

// NoteOff logga, una volta per sessione, perché il resoconto è spento, quando un hook lo offre.
func (s *Summaries) NoteOff(session string) {
	s.mu.Lock()
	ss := s.sessions[session]
	if ss == nil {
		ss = newSessionSummary()
		s.sessions[session] = ss
	}
	seen := ss.offLogged
	ss.offLogged = true
	host, space := s.cfg.Host, s.space
	s.mu.Unlock()
	if seen {
		return
	}
	s.log.Info("resoconto spento: "+offReason(host, space), "sessione", session)
}

// offReason dice perché il resoconto è spento: il file dell'host prima, poi lo spazio di lavoro.
func offReason(host, space bool) string {
	if host && !space {
		return "lo spazio di lavoro non ha acceso l'interruttore Resoconto"
	}
	return "summary=no nel file dell'host"
}

// Offers dice se l'evento dell'agente può portare materiale per il resoconto (e quindi l'hook deve
// fare la stretta di mano): Stop, TaskCreated, TaskCompleted di Claude Code; Stop e PostToolUse di Codex.
func Offers(agent, event string) bool {
	switch agent {
	case protocol.AgentClaude:
		return event == "Stop" || event == "TaskCreated" || event == "TaskCompleted"
	case protocol.AgentCodex:
		return event == "Stop" || event == "PostToolUse"
	}
	return false
}

// Handle applica la seconda riga dell'hook. Si chiama solo con Wanted() vero.
func (s *Summaries) Handle(m HookMessage, h HookSummary) {
	if !protocol.IsSessionName(m.Session) {
		return
	}
	agent := m.AgentID()
	s.mu.Lock()
	if !(s.cfg.Host && s.space) {
		s.mu.Unlock()
		return
	}
	ss := s.sessions[m.Session]
	if ss == nil {
		ss = newSessionSummary()
		s.sessions[m.Session] = ss
	}
	ss.agent = agent
	var kind string
	switch {
	case agent == protocol.AgentClaude && m.Event == "Stop" && h.Text != "":
		ss.text, ss.textCut = protocol.CutRunes(h.Text, protocol.MaxSummaryTextRunes)
		ss.textCut = ss.textCut || h.Truncated
		kind = protocol.SummaryLastMessage
	case agent == protocol.AgentClaude && (m.Event == "TaskCreated" || m.Event == "TaskCompleted") && h.TaskSubject != "":
		status := protocol.ItemPending
		if m.Event == "TaskCompleted" {
			status = protocol.ItemCompleted
		}
		id := h.TaskID
		if id == "" {
			id = h.TaskSubject
		}
		title, cut := protocol.CutRunes(h.TaskSubject, protocol.MaxSummaryTitleRunes)
		ss.dropped = ss.dropped || cut
		found := false
		for i := range ss.tasks {
			if ss.tasks[i].id == id {
				ss.tasks[i].status = status
				ss.tasks[i].title = title
				found = true
			}
		}
		if !found {
			ss.tasks = append(ss.tasks, taskEntry{id: id, title: title, status: status})
			if len(ss.tasks) > protocol.MaxSummaryItems {
				ss.tasks = append([]taskEntry(nil), ss.tasks[len(ss.tasks)-protocol.MaxSummaryItems:]...)
				ss.dropped = true
			}
		}
		kind = protocol.SummaryTasks
	case agent == protocol.AgentCodex && h.TranscriptPath != "" && s.cfg.CodexRoot != "":
		ss.planPath = h.TranscriptPath
		ss.planEvent = m.Event
		kind = protocol.SummaryPlan
	default:
		s.mu.Unlock()
		return
	}
	now := s.scheduleLocked(m.Session, ss, kind)
	s.mu.Unlock()
	if now {
		s.emit(m.Session, kind)
	}
}

// scheduleLocked segna il kind da emettere. Se dall'ultima emissione del kind è passata la finestra
// (o non c'è mai stata) risponde true: chi chiama emette subito, fuori dal lock. Altrimenti arma, una
// volta sola, il timer alla fine della finestra: coalescenza per (sessione, kind), D9.
func (s *Summaries) scheduleLocked(session string, ss *sessionSummary, kind string) (now bool) {
	ss.dirty[kind] = true
	if ss.timers[kind] != nil {
		return false
	}
	last, ok := ss.lastEmit[kind]
	since := s.cfg.Now().Sub(last)
	if !ok || since >= s.cfg.Window {
		return true
	}
	ss.timers[kind] = s.cfg.After(s.cfg.Window-since, func() { s.emit(session, kind) })
	return false
}

// emit costruisce e scrive l'agent.summary del kind, se c'è qualcosa di nuovo e il consenso regge.
func (s *Summaries) emit(session, kind string) {
	s.mu.Lock()
	ss := s.sessions[session]
	if ss == nil || !(s.cfg.Host && s.space) {
		s.mu.Unlock()
		return
	}
	delete(ss.timers, kind)
	if !ss.dirty[kind] {
		s.mu.Unlock()
		return
	}
	delete(ss.dirty, kind)
	ss.lastEmit[kind] = s.cfg.Now()
	sum := protocol.AgentSummary{Session: session, Agent: ss.agent, Kind: kind, Source: protocol.SummarySourceHook}
	switch kind {
	case protocol.SummaryLastMessage:
		sum.Text, sum.Truncated = ss.text, ss.textCut
	case protocol.SummaryTasks:
		sum.Items = make([]protocol.SummaryItem, 0, len(ss.tasks))
		for _, t := range ss.tasks {
			sum.Items = append(sum.Items, protocol.SummaryItem{Title: t.title, Status: t.status})
		}
		sum.Truncated = ss.dropped
	case protocol.SummaryPlan:
		path, root, event := ss.planPath, s.cfg.CodexRoot, ss.planEvent
		s.mu.Unlock()
		items, found, err := ReadCodexPlan(path, root)
		if err != nil {
			s.log.Info("piano di Codex non letto", "sessione", session, "motivo", err.Error())
			return
		}
		s.mu.Lock()
		ss = s.sessions[session]
		if ss == nil || !(s.cfg.Host && s.space) {
			s.mu.Unlock()
			return
		}
		sum.Source = protocol.SummarySourceRollout
		if found {
			sum.Items = items
			ss.noPlanSent = false
			break
		}
		// Rollout senza update_plan (Codex 0.172.0 non offre lo strumento in sessione singola, collaudo
		// L4 del 21/12): invece di tacere si dice «no-plan-tool» (schemi 0.15.0, ADR 0410 A9 punto 7),
		// solo allo Stop — a turno finito, non a ogni PostToolUse — e una volta per sessione finché non
		// compare un piano vero. Forget e lo spegnimento del consenso azzerano (la sessione sparisce).
		if event != "Stop" || ss.noPlanSent {
			s.mu.Unlock()
			return
		}
		ss.noPlanSent = true
		sum.Items, sum.Reason = []protocol.SummaryItem{}, protocol.SummaryReasonNoPlanTool
	}
	s.mu.Unlock()
	sum = protocol.FitSummary(sum)
	if err := sum.Validate(); err != nil {
		s.log.Info("resoconto non emesso", "sessione", session, "kind", kind, "motivo", err.Error())
		return
	}
	if _, err := s.cfg.Journal.Append(protocol.KindAgentSummary, sum); err != nil {
		s.log.Warn("resoconto non registrato", "sessione", session, "kind", kind, "errore", err.Error())
		return
	}
	raw, _ := json.Marshal(sum)
	args := []any{"sessione", session, "agente", sum.Agent, "kind", kind, "voci", len(sum.Items), "byte", len(raw), "troncato", sum.Truncated}
	if sum.Reason != "" {
		args = append(args, "motivo", sum.Reason)
	}
	s.log.Info("resoconto inviato", args...)
}

// Forget cancella il resoconto della sessione (SessionEnd, sessione tmux sparita): niente evento.
func (s *Summaries) Forget(session string) {
	s.mu.Lock()
	if ss := s.sessions[session]; ss != nil {
		ss.stopTimers()
		delete(s.sessions, session)
	}
	s.mu.Unlock()
}

func (ss *sessionSummary) stopTimers() {
	for k, t := range ss.timers {
		if t != nil {
			t.Stop()
		}
		delete(ss.timers, k)
	}
}

// Offer è il lato hook della stretta di mano (D1 del piano L1): manda la riga dell'evento con
// summaryOffer, legge la risposta del connettore e SOLO con «summary: true» manda la seconda riga
// con il materiale. Senza connettore, senza risposta o con «false» il testo non lascia il processo
// dell'hook. hs nil = nessuna offerta: come Send.
func Offer(path string, m HookMessage, hs *HookSummary, timeout time.Duration) error {
	if hs == nil {
		return Send(path, m, timeout)
	}
	m.SummaryOffer = true
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if len(raw) > MaxHookLine {
		return fmt.Errorf("riga di hook troppo lunga")
	}
	c, err := net.DialTimeout("unix", path, timeout)
	if err != nil {
		return err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(timeout))
	if _, err := c.Write(append(raw, '\n')); err != nil {
		return err
	}
	line, ok := readLine(c, timeout)
	if !ok {
		return nil // nessuna risposta: il testo resta qui
	}
	var r SummaryReply
	if protocol.DecodeStrict([]byte(line), &r) != nil || !r.Summary {
		return nil
	}
	second, err := json.Marshal(hs)
	if err != nil || len(second) > MaxHookLine {
		return nil
	}
	_ = c.SetDeadline(time.Now().Add(timeout))
	_, err = c.Write(append(second, '\n'))
	return err
}
