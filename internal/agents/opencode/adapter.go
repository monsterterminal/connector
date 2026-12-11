package opencode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/monsterterminal/connector/internal/agents"
	"github.com/monsterterminal/connector/internal/protocol"
)

// Config configura l'adattatore.
type Config struct {
	// ServicePath è il file di registrazione; vuoto = ServicePath(Home, XDGStateHome).
	ServicePath        string
	Home, XDGStateHome string
	// Panes elenca i pane tmux; nil = TmuxPanes(Tmux, Socket).
	Panes        PaneLister
	Tmux, Socket string
	Requests     *agents.Requests
	Tracker      *agents.Tracker
	// HTTPClient per le chiamate al servizio; nil = client senza timeout complessivo (il flusso SSE
	// resta aperto; le chiamate puntuali hanno il loro contesto).
	HTTPClient *http.Client
	Logger     *slog.Logger
	Now        func() time.Time
	// Quiet: silenzio del flusso oltre il quale si riconnette; zero = 45 s (tre heartbeat).
	Quiet time.Duration
	// CallTimeout: tetto di una chiamata puntuale (info, sessione, pendenti); zero = 5 s.
	CallTimeout time.Duration
	// Reread: ogni quanto si rilegge il file del servizio quando non c'è; zero = 60 s.
	Reread time.Duration
	// BackoffMin, BackoffMax: attesa fra due tentativi dopo una caduta; zero = 1 s / 30 s.
	BackoffMin, BackoffMax time.Duration
	// Sleep attende d o finché ctx non termina; sostituibile nei test.
	Sleep func(ctx context.Context, d time.Duration) error
}

// Adapter è l'adattatore local-api di OpenCode.
type Adapter struct {
	cfg    Config
	client *http.Client
	log    *slog.Logger

	mu       sync.Mutex
	up       bool                // il servizio risponde: capability hooks e adapter local-api in hello
	downSaid bool                // l'assenza del servizio è già stata detta nel log
	byPer    map[string]*tracked // richiesta di OpenCode → la nostra
	byID     map[string]*tracked
	// expired ricorda le richieste scadute senza risposta dalla card, dalla più vecchia alla più
	// recente: la richiesta resta pendente nella TUI, e la risposta data lì DOPO la scadenza arriva come
	// permission.replied; senza questo ricordo onReplied non la riconoscerebbe e la sessione resterebbe
	// in attende-input/permesso (spec §1.24 punto 4 vale anche per le scadute). Caso del banco
	// srv2062366, collaudo Fase 2 dell'11/12/2026: richiesta aperta alle 19:03:39 UTC, scaduta alle
	// 19:05:39, risposta nel terminale verso le 19:07 ed eseguita da OpenCode, ma la sessione «lavoro» è
	// rimasta «attende-input/permesso» (state_at 19:03:39) finché un'altra richiesta non l'ha mossa: app
	// in attesa e promemoria del backend su una richiesta già risolta. Tetto maxExpired; si svuota a
	// ogni server.connected, quando le pendenti si rileggono (una richiesta non più pendente in OpenCode
	// non arriverà mai come replied).
	expired   []expiredEntry
	dirs      map[string]dirEntry // cache sessione OpenCode → cartella
	lastPanes []Pane
}

// expiredEntry è una richiesta scaduta: l'id di OpenCode, il nostro requestId (solo per il log) e la
// sessione tmux a cui riportare lo stato.
type expiredEntry struct {
	per, id, session string
}

// maxExpired è il tetto delle richieste scadute ricordate: oltre, cade la più vecchia.
const maxExpired = 256

type tracked struct {
	id, per, sessionID, session string
	timer                       *time.Timer
}

type dirEntry struct {
	dir string
	at  time.Time
}

// dirTTL è la vita della cache sessione → cartella.
const dirTTL = 10 * time.Minute

// New crea l'adattatore. Non parte: Run lo fa.
func New(cfg Config) *Adapter {
	if cfg.ServicePath == "" {
		cfg.ServicePath = ServicePath(cfg.Home, cfg.XDGStateHome)
	}
	if cfg.Panes == nil {
		cfg.Panes = TmuxPanes(cfg.Tmux, cfg.Socket)
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Quiet == 0 {
		cfg.Quiet = 45 * time.Second
	}
	if cfg.CallTimeout == 0 {
		cfg.CallTimeout = 5 * time.Second
	}
	if cfg.Reread == 0 {
		cfg.Reread = 60 * time.Second
	}
	if cfg.BackoffMin == 0 {
		cfg.BackoffMin = time.Second
	}
	if cfg.BackoffMax == 0 {
		cfg.BackoffMax = 30 * time.Second
	}
	if cfg.Sleep == nil {
		cfg.Sleep = sleepCtx
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{}
	}
	return &Adapter{
		cfg: cfg, client: client, log: cfg.Logger,
		byPer: map[string]*tracked{}, byID: map[string]*tracked{}, dirs: map[string]dirEntry{},
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Reachable dice se il servizio di OpenCode risponde: con true l'host dichiara la capability hooks
// e adapter local-api per opencode in hello; con false opencode resta al livello generico.
func (a *Adapter) Reachable() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.up
}

// AdapterKind è il valore di hello.agents[].adapter per opencode.
func (a *Adapter) AdapterKind() string {
	if a.Reachable() {
		return protocol.AdapterLocalAPI
	}
	return protocol.AdapterGeneric
}

// Run tiene l'adattatore vivo finché ctx non termina: scopre il servizio, ascolta gli eventi,
// riconnette con attesa crescente, rilegge il file quando il servizio non c'è o è cambiato.
func (a *Adapter) Run(ctx context.Context) {
	bo := &backoff{min: a.cfg.BackoffMin, max: a.cfg.BackoffMax}
	for ctx.Err() == nil {
		svc, err := a.discover(ctx)
		if err != nil {
			a.setUp(false, err)
			if a.cfg.Sleep(ctx, a.cfg.Reread) != nil {
				return
			}
			continue
		}
		a.setUp(true, nil)
		err = stream(ctx, a.client, svc, a.cfg.Quiet,
			func() { bo.reset(); a.catchUp(ctx, svc) },
			func(f frame) { a.onFrame(ctx, svc, f) })
		if ctx.Err() != nil {
			return
		}
		a.log.Info("flusso degli eventi di OpenCode caduto, nuovo tentativo", "motivo", err.Error())
		if a.cfg.Sleep(ctx, bo.next()) != nil {
			return
		}
	}
}

// discover legge il file e sonda il servizio.
func (a *Adapter) discover(ctx context.Context) (Service, error) {
	svc, loose, err := ReadService(a.cfg.ServicePath)
	if err != nil {
		return Service{}, err
	}
	if loose {
		a.log.Warn("il file di registrazione di OpenCode è leggibile da altri utenti", "file", a.cfg.ServicePath)
	}
	if !Alive(svc.PID) {
		return Service{}, errors.New("il processo del servizio OpenCode registrato non esiste più")
	}
	cctx, cancel := context.WithTimeout(ctx, a.cfg.CallTimeout)
	defer cancel()
	if err := Probe(cctx, a.client, svc); err != nil {
		return Service{}, err
	}
	return svc, nil
}

// setUp registra lo stato del servizio e lo dice nel log una volta per cambio.
func (a *Adapter) setUp(up bool, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if up {
		if !a.up {
			a.log.Info("servizio OpenCode raggiungibile: le richieste di permesso arrivano alla card")
		}
		a.up, a.downSaid = true, false
		return
	}
	if a.up || !a.downSaid {
		a.log.Info("servizio OpenCode non disponibile: le sue sessioni restano al livello generico", "motivo", err.Error())
		a.downSaid = true
	}
	a.up = false
}

// onFrame smista un evento.
func (a *Adapter) onFrame(ctx context.Context, svc Service, f frame) {
	switch f.Type {
	case eventAsked:
		var r Request
		if json.Unmarshal(f.Data, &r) != nil || r.ID == "" || r.SessionID == "" || r.Action == "" {
			a.log.Warn("permission.asked non decodificabile, scartato")
			return
		}
		a.onAsked(ctx, svc, r)
	case eventReplied:
		var r replied
		if json.Unmarshal(f.Data, &r) != nil || r.RequestID == "" {
			return
		}
		a.onReplied(r)
	}
}

// onAsked apre la richiesta sulla card, se la sessione OpenCode si abbina a una sessione tmux.
func (a *Adapter) onAsked(ctx context.Context, svc Service, r Request) {
	a.mu.Lock()
	if _, known := a.byPer[r.ID]; known {
		a.mu.Unlock()
		return
	}
	a.mu.Unlock()
	panes := a.panes(ctx)
	dir := a.sessionDir(ctx, svc, r.SessionID)
	session, n, ok := matchSession(panes, dir)
	if !ok {
		a.log.Info("richiesta di OpenCode non abbinabile a una sessione tmux: resta al terminale",
			"sessioneOpenCode", r.SessionID, "richiesta", r.ID, "paneOpencode", n)
		return
	}
	t := &tracked{per: r.ID, sessionID: r.SessionID, session: session}
	id, deadline, ok := a.cfg.Requests.OpenExternal(agents.ExternalRequest{
		Session: session, Agent: agentID, Action: r.Action, Detail: Detail(r),
		Reply: a.replyFunc(svc, t),
	})
	if !ok {
		return
	}
	a.mu.Lock()
	t.id = id // sotto il lock: la card può rispondere prima che OpenExternal sia tornata
	t.timer = time.AfterFunc(deadline.Sub(a.cfg.Now()), func() { a.expire(id) })
	a.byPer[r.ID] = t
	a.byID[id] = t
	a.takeExpiredLocked(r.ID) // tornata viva: la risposta la riconosce la mappa delle vive
	a.mu.Unlock()
	a.log.Info("richiesta di OpenCode portata alla card", "sessione", session, "requestId", id, "richiesta", r.ID, "azione", r.Action)
}

// expire: finestra scaduta senza risposta dalla card. La richiesta resta pendente nella TUI; la
// nostra si chiude senza messaggio e una card tardiva riceve «superata». L'abbinamento per_… →
// sessione passa in expired (sotto lo stesso lock: una replied nel mezzo non deve trovare il vuoto),
// così la risposta data poi nel terminale riporta comunque la sessione a «lavora».
func (a *Adapter) expire(id string) {
	a.mu.Lock()
	t := a.forgetLocked(id)
	if t != nil {
		a.rememberExpiredLocked(expiredEntry{per: t.per, id: t.id, session: t.session})
	}
	a.mu.Unlock()
	if t != nil {
		a.cfg.Requests.CloseExternal(id)
		a.log.Info("finestra scaduta, la richiesta di OpenCode resta nel terminale", "requestId", id)
	}
}

// onReplied: la richiesta è stata risolta (nel terminale, da noi, o in cascata da «always»/«reject»):
// l'agente torna a lavorare. La transizione chiude la nostra richiesta come superata, senza
// messaggio: il backend la tratta già così. Nessun request.closed, perché non è stata annullata.
// Vale anche per una richiesta già scaduta (expired): la card è chiusa da tempo, ma lo stato della
// sessione va mosso lo stesso; nessun messaggio oltre all'agent.state, nessuna reply a OpenCode.
func (a *Adapter) onReplied(r replied) {
	a.mu.Lock()
	var e expiredEntry
	expired := false
	t := a.byPer[r.RequestID]
	if t != nil {
		a.forgetLocked(t.id)
		e = expiredEntry{per: t.per, id: t.id, session: t.session}
	} else {
		e, expired = a.takeExpiredLocked(r.RequestID)
	}
	a.mu.Unlock()
	if t == nil && !expired {
		return
	}
	if _, err := a.cfg.Tracker.Apply(e.session, agentID, protocol.StateWorking, protocol.SourceHook, ""); err != nil {
		a.log.Warn("stato dell'agente non registrato", "errore", err.Error())
	}
	a.log.Info("richiesta di OpenCode risolta", "sessione", e.session, "requestId", e.id, "risposta", r.Reply, "scaduta", expired)
}

// rememberExpiredLocked aggiunge una scaduta in coda; oltre maxExpired cade la più vecchia. Chi
// chiama tiene a.mu.
func (a *Adapter) rememberExpiredLocked(e expiredEntry) {
	a.takeExpiredLocked(e.per)
	a.expired = append(a.expired, e)
	if n := len(a.expired) - maxExpired; n > 0 {
		a.expired = append(a.expired[:0:0], a.expired[n:]...)
	}
}

// takeExpiredLocked toglie e restituisce la scaduta con quell'id di OpenCode. Chi chiama tiene a.mu.
func (a *Adapter) takeExpiredLocked(per string) (expiredEntry, bool) {
	for i, e := range a.expired {
		if e.per == per {
			a.expired = append(a.expired[:i], a.expired[i+1:]...)
			return e, true
		}
	}
	return expiredEntry{}, false
}

func (a *Adapter) forget(id string) *tracked {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.forgetLocked(id)
}

// forgetLocked toglie la richiesta dalle mappe delle vive e ferma il suo timer. Chi chiama tiene a.mu.
func (a *Adapter) forgetLocked(id string) *tracked {
	t := a.byID[id]
	if t == nil {
		return nil
	}
	if t.timer != nil {
		t.timer.Stop()
	}
	delete(a.byID, id)
	delete(a.byPer, t.per)
	return t
}

// replyFunc consegna la decisione della card a OpenCode: 204 → consegnata; 404 (non più pendente:
// risolta nel terminale prima di noi) → superata; altro → non-supportata e la richiesta resta aperta.
func (a *Adapter) replyFunc(svc Service, t *tracked) func(context.Context, agents.Decision) string {
	return func(ctx context.Context, d agents.Decision) string {
		body, ok := replyFor(d)
		if !ok {
			return protocol.OutcomeUnsupported
		}
		a.mu.Lock()
		id := t.id
		a.mu.Unlock()
		raw, _ := json.Marshal(body)
		u := svc.URL + "/api/session/" + url.PathEscape(t.sessionID) + "/permission/" + url.PathEscape(t.per) + "/reply"
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(raw))
		if err != nil {
			return protocol.OutcomeUnsupported
		}
		req.Header.Set("Content-Type", "application/json")
		if h := svc.Password.authorization(); h != "" {
			req.Header.Set("Authorization", h)
		}
		resp, err := a.client.Do(req)
		if err != nil {
			a.log.Warn("risposta non consegnata a OpenCode", "requestId", id, "errore", redactErr(err).Error())
			return protocol.OutcomeUnsupported
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		switch resp.StatusCode {
		case http.StatusNoContent, http.StatusOK:
			a.log.Info("risposta consegnata a OpenCode", "requestId", id, "decisione", body.Decision)
			return protocol.OutcomeDelivered
		case http.StatusNotFound:
			a.forget(id)
			a.log.Info("richiesta di OpenCode già risolta nel terminale", "requestId", id)
			return protocol.OutcomeSuperseded
		}
		a.log.Warn("risposta non consegnata a OpenCode", "requestId", id, "http", resp.StatusCode)
		return protocol.OutcomeUnsupported
	}
}

// catchUp rilegge le richieste pendenti dopo ogni (ri)connessione: il flusso non ha replay. Le
// pendenti sono per location: una chiamata per ogni cartella dei pane opencode.
func (a *Adapter) catchUp(ctx context.Context, svc Service) {
	// Le scadute si svuotano: ciò che è ancora pendente in OpenCode torna qui sotto come richiesta viva;
	// ciò che non lo è più non arriverà mai come replied (il flusso non ha replay).
	a.mu.Lock()
	a.expired = nil
	a.mu.Unlock()
	panes := a.panes(ctx)
	for _, dir := range directories(panes) {
		q := url.Values{}
		q.Set("location[directory]", dir)
		var out struct {
			Data []Request `json:"data"`
		}
		if err := a.getJSON(ctx, svc, "/api/permission/request?"+q.Encode(), &out); err != nil {
			a.log.Warn("richieste pendenti di OpenCode non lette", "errore", err.Error())
			continue
		}
		for _, r := range out.Data {
			if r.ID != "" && r.SessionID != "" && r.Action != "" {
				a.onAsked(ctx, svc, r)
			}
		}
	}
}

// sessionDir legge la cartella della sessione OpenCode (data.location.directory), con cache. Vuota
// se la sessione non si legge: vale solo l'abbinamento diretto.
func (a *Adapter) sessionDir(ctx context.Context, svc Service, sessionID string) string {
	now := a.cfg.Now()
	a.mu.Lock()
	if e, ok := a.dirs[sessionID]; ok && now.Sub(e.at) < dirTTL {
		a.mu.Unlock()
		return e.dir
	}
	a.mu.Unlock()
	var out struct {
		Data struct {
			Location struct {
				Directory string `json:"directory"`
			} `json:"location"`
		} `json:"data"`
	}
	if err := a.getJSON(ctx, svc, "/api/session/"+url.PathEscape(sessionID), &out); err != nil {
		return ""
	}
	dir := out.Data.Location.Directory
	if dir != "" {
		a.mu.Lock()
		a.dirs[sessionID] = dirEntry{dir: dir, at: now}
		a.mu.Unlock()
	}
	return dir
}

func (a *Adapter) getJSON(ctx context.Context, svc Service, path string, v any) error {
	cctx, cancel := context.WithTimeout(ctx, a.cfg.CallTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, svc.URL+path, nil)
	if err != nil {
		return err
	}
	if h := svc.Password.authorization(); h != "" {
		req.Header.Set("Authorization", h)
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return redactErr(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New("HTTP " + resp.Status)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, maxFrame)).Decode(v)
}

func (a *Adapter) panes(ctx context.Context) []Pane {
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return a.cfg.Panes(cctx)
}
