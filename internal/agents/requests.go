package agents

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/monsterterminal/connector/internal/protocol"
)

// Le richieste dell'agente (spec §2.9, §2.12, §2.14; ADR 0410). Un hook PermissionRequest di Claude
// Code apre una richiesta: il connettore manda il contesto al backend fuori dal giornale
// (request.context), scrive attende-input/permesso (o /domanda, fetta 3b) col requestId nel giornale,
// e tiene l'hook in attesa per la finestra adattiva. Chi risponde prima vince: il prompt nel terminale
// (che Claude Code mostra in parallelo, §1.21) o la card (request.respond). L'hook riceve una riga
// Decision; una riga vuota = nessuna decisione, il prompt resta. Se l'hook chiude la connessione prima
// (SIGTERM all'Esc sul prompt, §2.14) la richiesta è annullata: request.closed al backend.
//
// Codex (Fase 2, §1.23, ADR 0410 A5) passa dallo stesso hook con `agent: codex`, ma il suo hook è
// bloccante: finché vive la TUI non mostra il prompt. Perciò l'attesa non è la finestra adattiva ma
// codexHookWaitSeconds della configurazione dell'host (120 s di default, 10..600; §1.11): allo scadere
// l'hook esce senza decisione e il prompt torna al terminale. L'annullamento è lo stesso EOF.

// Out è la connessione vista dal gestore: solo messaggi di controllo.
type Out interface {
	Control(typ, re string, body any) error
}

// SessionProbe dice se un client è collegato alla sessione tmux e quando è stata l'ultima attività.
type SessionProbe func(session string) (attached bool, activity time.Time, ok bool)

// RequestsConfig configura il gestore.
type RequestsConfig struct {
	// ShortWindow vale con un client collegato e attivo; LongWindow altrimenti (decisione BOSS
	// 2026-10-17: 2 e 60 minuti).
	ShortWindow, LongWindow time.Duration
	// ActiveWithin: da quanto l'ultima attività deve essere recente perché il client conti come attivo.
	ActiveWithin time.Duration
	// CodexWait è l'attesa dell'hook di Codex (§1.23): zero = 120 s; la aggiorna SetCodexWait a ogni
	// welcome e config.update.
	CodexWait time.Duration
	// Probe legge la sessione tmux; nil = tmux dal PATH sul socket Socket.
	Probe  SessionProbe
	Tmux   string
	Socket string
	Now    func() time.Time
	Logger *slog.Logger
}

type request struct {
	id       string
	session  string
	deadline time.Time
	conn     net.Conn
	ctx      protocol.RequestContext
	decision chan Decision // bufferizzato: la risposta dalla card
	answered bool
	closed   bool
	// reply (adattatore local-api, ADR 0410 A5, §1.24): consegna la decisione all'agente per la sua
	// via e ne dichiara l'esito; nil per gli hook, che la ricevono sulla connessione.
	reply func(context.Context, Decision) string
}

// ExternalReplyTimeout è il tetto della consegna di una decisione a un adattatore local-api: il
// backend aspetta request.respond.result per 10 secondi.
const ExternalReplyTimeout = 5 * time.Second

// ExternalRequest è una richiesta di permesso aperta da un adattatore senza hook (local-api, ADR 0410
// A5, §1.24): l'agente la ha già aperta per conto suo, il connettore la porta alla card.
type ExternalRequest struct {
	Session, Agent, Action, Detail string
	// Reply consegna la decisione della card all'agente e dichiara l'esito: protocol.OutcomeDelivered,
	// protocol.OutcomeSuperseded (già risolta nel terminale) o protocol.OutcomeUnsupported (non
	// consegnabile: la richiesta resta aperta).
	Reply func(context.Context, Decision) string
}

// kind della richiesta: permesso, o domanda con le sue domande (vuote = domanda senza questions).
func (q *request) kind() string { return q.ctx.Kind }

// Requests tiene le richieste aperte dell'host.
type Requests struct {
	cfg RequestsConfig
	tr  *Tracker

	mu        sync.Mutex
	out       Out
	byID      map[string]*request
	bySession map[string]*request
}

// NewRequests crea il gestore e lo aggancia al tracker: riceve gli hook di permesso e osserva le
// transizioni per chiudere da sé le richieste superate.
func NewRequests(cfg RequestsConfig, tr *Tracker) *Requests {
	if cfg.ShortWindow == 0 {
		cfg.ShortWindow = 2 * time.Minute
	}
	if cfg.LongWindow == 0 {
		cfg.LongWindow = 60 * time.Minute
	}
	if cfg.ActiveWithin == 0 {
		cfg.ActiveWithin = 5 * time.Minute
	}
	if cfg.CodexWait == 0 {
		cfg.CodexWait = protocol.DefaultCodexHookWaitSeconds * time.Second
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if cfg.Probe == nil {
		cfg.Probe = tmuxProbe(cfg.Tmux, cfg.Socket)
	}
	r := &Requests{cfg: cfg, tr: tr, byID: map[string]*request{}, bySession: map[string]*request{}}
	tr.mu.Lock()
	tr.Permission = r
	tr.mu.Unlock()
	tr.OnTransition(r.onTransition)
	return r
}

// Attach collega il gestore a una connessione nuova e rimanda il contesto delle richieste ancora
// aperte (§2.12: request.context non ha conferma né giornale).
func (r *Requests) Attach(out Out) {
	r.mu.Lock()
	r.out = out
	open := make([]protocol.RequestContext, 0, len(r.byID))
	for _, q := range r.byID {
		if !q.closed {
			open = append(open, q.ctx)
		}
	}
	r.mu.Unlock()
	for _, c := range open {
		_ = out.Control(protocol.TypeRequestContext, "", c)
	}
}

// Detach scollega il gestore: le richieste restano aperte, gli hook continuano ad aspettare.
func (r *Requests) Detach() {
	r.mu.Lock()
	r.out = nil
	r.mu.Unlock()
}

// Handle tratta request.respond (§2.9 punto 3) e risponde con request.respond.result.
func (r *Requests) Handle(env protocol.Envelope) bool {
	if env.Type != protocol.TypeRequestRespond {
		return false
	}
	body, err := protocol.DecodeRequestRespond(env.Body)
	if err != nil {
		msg := err.Error()
		if len(msg) > 2000 {
			msg = msg[:2000]
		}
		r.send(protocol.TypeError, env.ID, protocol.ErrorBody{Code: protocol.CodeMessageInvalid, Message: msg})
		return true
	}
	outcome := r.respond(body)
	r.send(protocol.TypeRequestRespondResult, env.ID, protocol.RequestRespondResult{RequestID: body.RequestID, Outcome: outcome})
	return true
}

// Window è la finestra adattiva della sessione (§2.12).
func (r *Requests) Window(session string) time.Duration {
	attached, activity, ok := r.cfg.Probe(session)
	if ok && attached && r.cfg.Now().Sub(activity) < r.cfg.ActiveWithin {
		return r.cfg.ShortWindow
	}
	return r.cfg.LongWindow
}

// SetCodexWait applica l'attesa dell'hook di Codex ricevuta in welcome o config.update (§1.11). Vale
// per le richieste aperte da qui in avanti: quella in corso tiene la scadenza già annunciata alla card.
func (r *Requests) SetCodexWait(d time.Duration) {
	if d <= 0 {
		return
	}
	r.mu.Lock()
	r.cfg.CodexWait = d
	r.mu.Unlock()
}

// windowFor è l'attesa di una richiesta: per Codex l'attesa configurata (§1.23), per gli altri la
// finestra adattiva della sessione (§2.12).
func (r *Requests) windowFor(agent, session string) time.Duration {
	if agent == protocol.AgentCodex {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.cfg.CodexWait
	}
	return r.Window(session)
}

// Open conta le richieste aperte (per i test e i log).
func (r *Requests) Open() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.byID)
}

// HandlePermission prende in carico un hook di permesso: apre la richiesta e tiene la connessione
// finché arriva una decisione o scade la finestra. Gira nella propria goroutine.
func (r *Requests) HandlePermission(m HookMessage, c net.Conn) {
	defer c.Close()
	if !protocol.IsSessionName(m.Session) || m.Action == "" {
		return
	}
	detail, truncated := protocol.TruncateDetail(m.Detail)
	action := m.Action
	if len(action) > protocol.MaxRequestAction {
		action = action[:protocol.MaxRequestAction]
	}
	kind := protocol.KindPermission
	var questions []protocol.Question
	if m.Kind == protocol.KindQuestion {
		// Fetta 3b (§2.14): le domande nei tetti dello schema; rifiutate, la card resta al testo libero.
		kind = protocol.KindQuestion
		var cut, ok bool
		questions, cut, ok = protocol.NormalizeQuestions(m.Questions)
		if cut {
			r.cfg.Logger.Info("domande troncate ai tetti dello schema", "sessione", m.Session)
		}
		if !ok && len(m.Questions) > 0 {
			r.cfg.Logger.Warn("domande fuori dallo schema, la card resta al testo libero", "sessione", m.Session, "domande", len(m.Questions))
		}
	}
	agent := m.AgentID()
	if !IsHookAgent(agent) {
		return // una riga di un agente sconosciuto non apre niente: il prompt resta nel terminale
	}
	now := r.cfg.Now()
	q := &request{
		id: protocol.NewUUID(), session: m.Session, conn: c, decision: make(chan Decision, 1),
		deadline: now.Add(r.windowFor(agent, m.Session)),
	}
	q.ctx = protocol.RequestContext{
		RequestID: q.id, Session: m.Session, Agent: agent, Kind: kind,
		Action: action, Detail: detail, Deadline: protocol.Deadline(q.deadline), Questions: questions,
	}
	waitingFor := protocol.WaitPermission
	if kind == protocol.KindQuestion {
		waitingFor = protocol.WaitQuestion
	}
	r.mu.Lock()
	if prev := r.bySession[m.Session]; prev != nil {
		r.closeLocked(prev) // una sola richiesta aperta per sessione (§2.12)
	}
	r.byID[q.id] = q
	r.bySession[m.Session] = q
	out := r.out
	r.mu.Unlock()
	if truncated || m.DetailTruncated {
		r.cfg.Logger.Info("contesto della richiesta troncato", "sessione", m.Session)
	}
	if out != nil {
		_ = out.Control(protocol.TypeRequestContext, "", q.ctx)
	}
	if _, err := r.tr.ApplyRequest(m.Session, agent, protocol.StateWaiting, protocol.SourceHook, waitingFor, q.id); err != nil {
		r.cfg.Logger.Warn("stato dell'agente non registrato", "errore", err.Error())
	}
	r.cfg.Logger.Info("richiesta aperta", "sessione", m.Session, "agente", agent, "requestId", q.id, "tipo", kind, "domande", len(questions), "finestra", q.deadline.Sub(now).String())

	// L'hook non scrive più nulla dopo la sua riga: una lettura che finisce (EOF o errore) prima della
	// decisione vuol dire che il processo dell'hook è morto, cioè l'utente ha annullato il prompt nel
	// terminale (SIGTERM entro ~100 ms, §2.14 fatto 4). La chiusura della connessione da parte nostra,
	// alla fine, sblocca comunque questa lettura.
	gone := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, c)
		close(gone)
	}()

	timer := time.NewTimer(q.deadline.Sub(now))
	defer timer.Stop()
	var d Decision
	cancelled := false
	select {
	case d = <-q.decision:
	case <-timer.C:
		r.cfg.Logger.Info("finestra scaduta, il prompt resta nel terminale", "requestId", q.id)
	case <-gone:
		r.mu.Lock()
		// Una decisione arrivata nello stesso istante vale: la richiesta è risposta, non annullata.
		if q.answered || q.closed {
			r.mu.Unlock()
			select {
			case d = <-q.decision:
			default:
			}
			break
		}
		cancelled = true
		r.forgetLocked(q)
		r.mu.Unlock()
	}
	r.mu.Lock()
	r.forgetLocked(q)
	r.mu.Unlock()
	if cancelled {
		r.cfg.Logger.Info("richiesta annullata nel terminale", "sessione", m.Session, "requestId", q.id)
		r.send(protocol.TypeRequestClosed, "", protocol.RequestClosed{RequestID: q.id, Reason: protocol.ReasonCancelled})
		return
	}
	writeDecision(c, d)
}

// respond consegna una risposta dalla card: consegnata se l'hook è ancora in attesa, superata se la
// richiesta non è aperta (sconosciuta, scaduta, già risposta o superata da un cambio di stato).
// Per una richiesta esterna (local-api) la consegna la fa Reply, fuori dal lock, e l'esito è il suo.
func (r *Requests) respond(b protocol.RequestRespond) string {
	r.mu.Lock()
	q := r.byID[b.RequestID]
	if q == nil || q.closed || q.answered {
		r.mu.Unlock()
		return protocol.OutcomeSuperseded
	}
	d, ok := decisionFor(q, b)
	if !ok {
		// La richiesta resta aperta: la card lo dice e lascia «Apri il terminale» (§2.12, §2.14).
		r.mu.Unlock()
		return protocol.OutcomeUnsupported
	}
	q.answered = true
	if q.reply == nil {
		q.decision <- d
		r.mu.Unlock()
		return protocol.OutcomeDelivered
	}
	r.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), ExternalReplyTimeout)
	defer cancel()
	outcome := q.reply(ctx, d)
	r.mu.Lock()
	defer r.mu.Unlock()
	switch outcome {
	case protocol.OutcomeDelivered, protocol.OutcomeSuperseded:
		r.forgetLocked(q)
	default:
		// Non consegnabile: la richiesta resta aperta, la card lascia «Apri il terminale».
		q.answered = false
		outcome = protocol.OutcomeUnsupported
	}
	return outcome
}

// OpenExternal apre una richiesta di permesso per un adattatore senza hook (local-api, ADR 0410 A5,
// §1.24) con le stesse regole di HandlePermission: requestId UUID v4, una sola richiesta aperta per
// sessione, request.context fuori dal giornale, attende-input/permesso col requestId, deadline =
// finestra adattiva. Nessun timer qui: alla scadenza l'adattatore chiama CloseExternal. ok=false se
// sessione o azione sono fuori regola.
func (r *Requests) OpenExternal(e ExternalRequest) (id string, deadline time.Time, ok bool) {
	if !protocol.IsSessionName(e.Session) || e.Action == "" || e.Agent == "" || e.Reply == nil {
		return "", time.Time{}, false
	}
	detail, truncated := protocol.TruncateDetail(e.Detail)
	action := e.Action
	if len(action) > protocol.MaxRequestAction {
		action = action[:protocol.MaxRequestAction]
	}
	now := r.cfg.Now()
	q := &request{
		id: protocol.NewUUID(), session: e.Session, decision: make(chan Decision, 1), reply: e.Reply,
		deadline: now.Add(r.Window(e.Session)),
	}
	q.ctx = protocol.RequestContext{
		RequestID: q.id, Session: e.Session, Agent: e.Agent, Kind: protocol.KindPermission,
		Action: action, Detail: detail, Deadline: protocol.Deadline(q.deadline),
	}
	r.mu.Lock()
	if prev := r.bySession[e.Session]; prev != nil {
		r.closeLocked(prev) // una sola richiesta aperta per sessione (§2.12)
	}
	r.byID[q.id] = q
	r.bySession[e.Session] = q
	out := r.out
	r.mu.Unlock()
	if truncated {
		r.cfg.Logger.Info("contesto della richiesta troncato", "sessione", e.Session)
	}
	if out != nil {
		_ = out.Control(protocol.TypeRequestContext, "", q.ctx)
	}
	if _, err := r.tr.ApplyRequest(e.Session, e.Agent, protocol.StateWaiting, protocol.SourceHook, protocol.WaitPermission, q.id); err != nil {
		r.cfg.Logger.Warn("stato dell'agente non registrato", "errore", err.Error())
	}
	r.cfg.Logger.Info("richiesta aperta", "sessione", e.Session, "agente", e.Agent, "requestId", q.id, "tipo", protocol.KindPermission, "finestra", q.deadline.Sub(now).String())
	return q.id, q.deadline, true
}

// CloseExternal chiude senza messaggio una richiesta aperta con OpenExternal (finestra scaduta o
// risolta nel terminale): niente request.closed, la richiesta non è stata annullata. Una
// request.respond successiva riceve «superata».
func (r *Requests) CloseExternal(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if q := r.byID[id]; q != nil {
		r.closeLocked(q)
	}
}

// decisionFor traduce la risposta della card nella decisione dell'hook. Permesso (§2.12): approva →
// allow, nega → deny, testo → deny col testo come motivo. Domanda (§2.14): solo «testo»; con answers una
// risposta per domanda; senza answers il testo vale come risposta alla sola domanda che c'è, e con
// più domande (o con domande non nei tetti, quindi senza questions) è non-supportata, come approva e
// nega. Le risposte si abbinano per posizione, non per testo: l'hook ricostruisce le chiavi dal
// tool_input originale.
func decisionFor(q *request, b protocol.RequestRespond) (Decision, bool) {
	if q.kind() != protocol.KindQuestion {
		switch b.Answer {
		case protocol.AnswerApprove:
			return Decision{Behavior: "allow"}, true
		case protocol.AnswerDeny:
			return Decision{Behavior: "deny", Message: "Negato dalla card di MonsterTerminal."}, true
		case protocol.AnswerText:
			// Il testo arriva a Claude Code come motivo del rifiuto: lo legge come indicazione
			// dell'utente senza che nessuno scriva nel terminale (§2.12).
			return Decision{Behavior: "deny", Message: b.Text}, true
		}
		return Decision{}, false
	}
	if b.Answer != protocol.AnswerText {
		return Decision{}, false
	}
	qs := q.ctx.Questions
	switch {
	case len(b.Answers) > 0:
		if len(b.Answers) != len(qs) {
			return Decision{}, false
		}
		answers := make([]protocol.Answer, len(qs))
		for i, a := range b.Answers {
			answers[i] = protocol.Answer{Question: qs[i].Question, Text: a.Text}
		}
		return Decision{Behavior: "allow", Answers: answers}, true
	case len(qs) == 1:
		return Decision{Behavior: "allow", Answers: []protocol.Answer{{Question: qs[0].Question, Text: b.Text}}}, true
	}
	return Decision{}, false
}

// onTransition chiude come superata la richiesta aperta di una sessione il cui stato non è più
// l'attesa di quel permesso (risposta data nel terminale: PostToolUse → lavora, Stop, SessionEnd).
func (r *Requests) onTransition(tr Transition) {
	r.mu.Lock()
	defer r.mu.Unlock()
	q := r.bySession[tr.Session]
	if q == nil || q.closed || q.answered {
		return
	}
	if tr.State == protocol.StateWaiting && tr.RequestID == q.id {
		return
	}
	r.cfg.Logger.Info("richiesta superata dal cambio di stato", "requestId", q.id, "stato", tr.State)
	r.closeLocked(q)
}

// closeLocked chiude una richiesta senza decisione: l'hook esce e il prompt resta (o è già risolto).
func (r *Requests) closeLocked(q *request) {
	if q.closed {
		return
	}
	q.closed = true
	select {
	case q.decision <- Decision{}:
	default:
	}
	r.forgetLocked(q)
}

func (r *Requests) forgetLocked(q *request) {
	q.closed = true
	delete(r.byID, q.id)
	if r.bySession[q.session] == q {
		delete(r.bySession, q.session)
	}
}

func (r *Requests) send(typ, re string, body any) {
	r.mu.Lock()
	out := r.out
	r.mu.Unlock()
	if out != nil {
		_ = out.Control(typ, re, body)
	}
}

func writeDecision(c net.Conn, d Decision) {
	raw, err := json.Marshal(d)
	if err != nil {
		return
	}
	_ = c.SetWriteDeadline(time.Now().Add(2 * time.Second))
	_, _ = c.Write(append(raw, '\n'))
}

// tmuxProbe legge session_attached e session_activity della sessione dal server tmux.
func tmuxProbe(tmux, socket string) SessionProbe {
	if tmux == "" {
		tmux = "tmux"
	}
	return func(session string) (bool, time.Time, bool) {
		if !protocol.IsSessionName(session) {
			return false, time.Time{}, false
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		args := []string{"display-message", "-p", "-t", session + ":", "#{session_attached}\t#{session_activity}"}
		if socket != "" {
			args = append([]string{"-S", socket}, args...)
		}
		out, err := exec.CommandContext(ctx, tmux, args...).Output()
		if err != nil {
			return false, time.Time{}, false
		}
		a, at, ok := strings.Cut(strings.TrimSpace(string(out)), "\t")
		if !ok {
			return false, time.Time{}, false
		}
		n, err1 := strconv.Atoi(a)
		sec, err2 := strconv.ParseInt(at, 10, 64)
		if err1 != nil || err2 != nil {
			return false, time.Time{}, false
		}
		return n > 0, time.Unix(sec, 0), true
	}
}

// readLine legge una riga dal socket (usato dai test dell'hook).
func readLine(c net.Conn, wait time.Duration) (string, bool) {
	_ = c.SetReadDeadline(time.Now().Add(wait))
	sc := bufio.NewScanner(io.LimitReader(c, MaxHookLine+1))
	sc.Buffer(make([]byte, MaxHookLine+1), MaxHookLine+1)
	if !sc.Scan() {
		return "", false
	}
	return sc.Text(), true
}
