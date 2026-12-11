// Banco di prova dell'adattatore local-api: un servizio OpenCode finto (httptest) con /api/info,
// il flusso SSE /api/event, le richieste pendenti per location, la sessione e la rotta reply; un
// file service.json 0600 in una cartella temporanea; pane tmux finti; backend finto (fakeOut) e
// giornale finto. Nessun tmux, nessuna rete oltre il loopback.
package opencode

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/monsterterminal/connector/internal/agents"
	"github.com/monsterterminal/connector/internal/protocol"
)

const testPassword = "segretissima-0123456789"

type control struct {
	typ, re string
	body    any
}

type fakeOut struct {
	mu   sync.Mutex
	sent []control
}

func (f *fakeOut) Control(typ, re string, body any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, control{typ, re, body})
	return nil
}

func (f *fakeOut) ofType(typ string) []control {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []control
	for _, c := range f.sent {
		if c.typ == typ {
			out = append(out, c)
		}
	}
	return out
}

// safeBuf è un buffer di log leggibile mentre l'adattatore vi scrive.
type safeBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safeBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *safeBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type fakeJournal struct {
	mu  sync.Mutex
	evs []protocol.AgentState
}

func (f *fakeJournal) Append(kind string, data any) (protocol.Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if kind != protocol.KindAgentState {
		panic("kind " + kind)
	}
	f.evs = append(f.evs, data.(protocol.AgentState))
	return protocol.Event{}, nil
}

func (f *fakeJournal) all() []protocol.AgentState {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]protocol.AgentState(nil), f.evs...)
}

// replyCall è una chiamata registrata alla rotta reply.
type replyCall struct {
	sessionID, requestID, auth string
	body                       Reply
}

// fakeService è il servizio OpenCode finto.
type fakeService struct {
	t   *testing.T
	srv *httptest.Server
	pid int

	mu          sync.Mutex
	subs        map[chan string]struct{}
	connections atomic.Int32
	pending     map[string][]Request // per directory
	sessions    map[string]string    // sessionID → directory
	replies     []replyCall
	replyStatus int
	listedDirs  []string
	infoStatus  int
	unauth      bool
	down        bool // il servizio è caduto: ogni connessione nuova si chiude senza risposta
}

func newFakeService(t *testing.T) *fakeService {
	t.Helper()
	f := &fakeService{t: t, pid: os.Getpid(), subs: map[chan string]struct{}{}, pending: map[string][]Request{},
		sessions: map[string]string{}, replyStatus: http.StatusNoContent, infoStatus: http.StatusOK}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/info", func(w http.ResponseWriter, r *http.Request) {
		if !f.authorized(w, r) {
			return
		}
		f.mu.Lock()
		st := f.infoStatus
		f.mu.Unlock()
		if st != http.StatusOK {
			w.WriteHeader(st)
			return
		}
		fmt.Fprintf(w, `{"version":"2.4.2","pid":%d}`, f.pid)
	})
	mux.HandleFunc("/api/event", func(w http.ResponseWriter, r *http.Request) {
		if !f.authorized(w, r) {
			return
		}
		if got := r.URL.Query()["types"]; len(got) != 2 || got[0] != "permission.asked" || got[1] != "permission.replied" {
			t.Errorf("types nella sottoscrizione: %v", got)
		}
		fl, _ := w.(http.Flusher)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		ch := make(chan string, 64)
		f.mu.Lock()
		f.subs[ch] = struct{}{}
		f.mu.Unlock()
		f.connections.Add(1)
		defer func() {
			f.mu.Lock()
			delete(f.subs, ch)
			f.mu.Unlock()
		}()
		fmt.Fprintf(w, "data: {\"id\":\"evt_1\",\"type\":\"server.connected\",\"data\":{}}\n\n")
		fl.Flush()
		// Heartbeat come il servizio vero (ogni 15 s dal vivo): senza, il silenzio oltre Quiet (2 s nel
		// banco, pari alla finestra lunga) farebbe riconnettere il flusso proprio alla scadenza di una
		// richiesta, e la rilettura delle pendenti svuoterebbe le scadute.
		hb := time.NewTicker(500 * time.Millisecond)
		defer hb.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-hb.C:
				fmt.Fprint(w, ": heartbeat\n\n")
				fl.Flush()
			case s, ok := <-ch:
				if !ok {
					return
				}
				fmt.Fprint(w, s)
				fl.Flush()
			}
		}
	})
	mux.HandleFunc("/api/permission/request", func(w http.ResponseWriter, r *http.Request) {
		if !f.authorized(w, r) {
			return
		}
		dir := r.URL.Query().Get("location[directory]")
		f.mu.Lock()
		f.listedDirs = append(f.listedDirs, dir)
		list := f.pending[dir]
		f.mu.Unlock()
		if list == nil {
			list = []Request{}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"location": map[string]string{"directory": dir}, "data": list})
	})
	mux.HandleFunc("/api/session/", func(w http.ResponseWriter, r *http.Request) {
		if !f.authorized(w, r) {
			return
		}
		rest := strings.TrimPrefix(r.URL.Path, "/api/session/")
		parts := strings.Split(rest, "/")
		switch {
		case len(parts) == 1 && r.Method == http.MethodGet:
			f.mu.Lock()
			dir, ok := f.sessions[parts[0]]
			f.mu.Unlock()
			if !ok {
				http.Error(w, `{"name":"SessionNotFoundError"}`, http.StatusNotFound)
				return
			}
			fmt.Fprintf(w, `{"data":{"id":%q,"location":{"directory":%q}}}`, parts[0], dir)
		case len(parts) == 4 && parts[1] == "permission" && parts[3] == "reply" && r.Method == http.MethodPost:
			var body Reply
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, "body", http.StatusBadRequest)
				return
			}
			f.mu.Lock()
			f.replies = append(f.replies, replyCall{sessionID: parts[0], requestID: parts[2], auth: r.Header.Get("Authorization"), body: body})
			st := f.replyStatus
			f.mu.Unlock()
			if st == http.StatusNotFound {
				http.Error(w, `{"name":"PermissionNotFoundError"}`, st)
				return
			}
			w.WriteHeader(st)
		default:
			http.NotFound(w, r)
		}
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeService) authorized(w http.ResponseWriter, r *http.Request) bool {
	f.mu.Lock()
	unauth, down := f.unauth, f.down
	f.mu.Unlock()
	if down {
		if hj, ok := w.(http.Hijacker); ok {
			if c, _, err := hj.Hijack(); err == nil {
				c.Close()
			}
		}
		return false
	}
	want := Password(testPassword).authorization()
	if unauth || r.Header.Get("Authorization") != want {
		w.WriteHeader(http.StatusUnauthorized)
		return false
	}
	return true
}

// emit manda un evento a tutti i flussi aperti.
func (f *fakeService) emit(typ string, data any) {
	raw, _ := json.Marshal(map[string]any{"id": "evt_x", "type": typ, "data": data})
	fr := "data: " + string(raw) + "\n\n"
	f.mu.Lock()
	defer f.mu.Unlock()
	for ch := range f.subs {
		ch <- fr
	}
}

// drop chiude tutti i flussi aperti (caduta del servizio).
func (f *fakeService) drop() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for ch := range f.subs {
		close(ch)
		delete(f.subs, ch)
	}
}

func (f *fakeService) repliesSeen() []replyCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]replyCall(nil), f.replies...)
}

// setDown simula la caduta del servizio: i flussi aperti si chiudono, le connessioni nuove cadono.
func (f *fakeService) setDown() {
	f.mu.Lock()
	f.down = true
	f.mu.Unlock()
	f.drop()
}

func (f *fakeService) setReplyStatus(st int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.replyStatus = st
}

func (f *fakeService) setSession(id, dir string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sessions[id] = dir
}

func (f *fakeService) setPending(dir string, rs ...Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pending[dir] = rs
}

// writeServiceFile scrive service.json 0600 e ne restituisce il percorso.
func writeServiceFile(t *testing.T, dir, url string, pid int, password string) string {
	t.Helper()
	p := filepath.Join(dir, "opencode", "service.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	m := map[string]any{"id": "svc_1", "url": url, "pid": pid, "version": "2.4.2"}
	if password != "" {
		m["password"] = password
	}
	raw, _ := json.Marshal(m)
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// bench mette insieme adattatore, richieste, tracker e servizio finto.
type bench struct {
	svc   *fakeService
	j     *fakeJournal
	tr    *agents.Tracker
	rq    *agents.Requests
	out   *fakeOut
	ad    *Adapter
	logs  *safeBuf
	panes []Pane
	mu    sync.Mutex
	dir   string
}

func newBench(t *testing.T, panes []Pane) *bench {
	t.Helper()
	b := &bench{svc: newFakeService(t), j: &fakeJournal{}, out: &fakeOut{}, logs: &safeBuf{}, panes: panes}
	b.dir = t.TempDir()
	path := writeServiceFile(t, b.dir, b.svc.srv.URL, os.Getpid(), testPassword)
	b.tr = agents.NewTracker(b.j, nil, nil)
	b.rq = agents.NewRequests(agents.RequestsConfig{
		ShortWindow: 300 * time.Millisecond, LongWindow: 2 * time.Second, ActiveWithin: time.Minute,
		Probe: func(string) (bool, time.Time, bool) { return false, time.Time{}, false },
	}, b.tr)
	b.rq.Attach(b.out)
	log := slog.New(slog.NewTextHandler(b.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	b.ad = New(Config{
		ServicePath: path, Requests: b.rq, Tracker: b.tr, Logger: log,
		Panes: func(context.Context) []Pane { return b.currentPanes() },
		Quiet: 2 * time.Second, CallTimeout: time.Second, Reread: 50 * time.Millisecond,
		BackoffMin: 20 * time.Millisecond, BackoffMax: 50 * time.Millisecond,
	})
	return b
}

func (b *bench) currentPanes() []Pane {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]Pane(nil), b.panes...)
}

func (b *bench) setPanes(p []Pane) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.panes = p
}

// eventually ripete cond fino a 3 s.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s: non è successo in tempo", what)
}

// never verifica che cond resti falsa per un po'.
func never(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(250 * time.Millisecond)
	for time.Now().Before(deadline) {
		if cond() {
			t.Fatalf("%s: è successo e non doveva", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (b *bench) contexts() []protocol.RequestContext {
	var out []protocol.RequestContext
	for _, c := range b.out.ofType(protocol.TypeRequestContext) {
		out = append(out, c.body.(protocol.RequestContext))
	}
	return out
}

func (b *bench) results() []protocol.RequestRespondResult {
	var out []protocol.RequestRespondResult
	for _, c := range b.out.ofType(protocol.TypeRequestRespondResult) {
		out = append(out, c.body.(protocol.RequestRespondResult))
	}
	return out
}

// respond simula request.respond dal backend e restituisce l'esito.
func (b *bench) respond(t *testing.T, id, answer, text string) string {
	t.Helper()
	body := map[string]any{"requestId": id, "answer": answer}
	if text != "" {
		body["text"] = text
	}
	raw, _ := json.Marshal(body)
	n := len(b.results())
	if !b.rq.Handle(protocol.Envelope{Type: protocol.TypeRequestRespond, ID: protocol.NewUUID(), Body: raw}) {
		t.Fatal("request.respond non gestito")
	}
	rs := b.results()
	if len(rs) != n+1 {
		t.Fatalf("esiti: %d, attesi %d", len(rs), n+1)
	}
	return rs[n].Outcome
}
