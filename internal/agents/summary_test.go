// Test di funzionamento (regola #24, asse A) del resoconto lato connettore (ADR 0410 A7, spec §1.8
// «Testo con consenso», §2.17, piano L1 dell'8/12/2026): compiti ed esito per sessione, coalescenza
// per (sessione, kind), tetti, cancellazione a SessionEnd e alla sparizione della sessione tmux, log
// senza testo. Il materiale arriva già estratto dallo stdin dell'hook (lo fa il comando, provato in
// cmd/); qui si prova il registro.
package agents

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/monsterterminal/connector/internal/protocol"
)

// summaryJournal raccoglie agent.state e agent.summary, con i byte grezzi come andrebbero nel giornale.
type summaryJournal struct {
	mu     sync.Mutex
	states []protocol.AgentState
	sums   []protocol.AgentSummary
	raws   [][]byte
}

func (j *summaryJournal) Append(kind string, data any) (protocol.Event, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return protocol.Event{}, err
	}
	if len(raw) > protocol.MaxEventDataBytes {
		return protocol.Event{}, fmt.Errorf("data di %d byte", len(raw))
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.raws = append(j.raws, raw)
	switch kind {
	case protocol.KindAgentState:
		j.states = append(j.states, data.(protocol.AgentState))
	case protocol.KindAgentSummary:
		j.sums = append(j.sums, data.(protocol.AgentSummary))
	default:
		panic("kind " + kind)
	}
	return protocol.Event{}, nil
}

func (j *summaryJournal) summaries() []protocol.AgentSummary {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]protocol.AgentSummary(nil), j.sums...)
}

func (j *summaryJournal) contains(s string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, r := range j.raws {
		if bytes.Contains(r, []byte(s)) {
			return true
		}
	}
	return false
}

// fakeTimers cattura i timer della coalescenza: fire() li fa scattare tutti.
type fakeTimers struct {
	mu  sync.Mutex
	fns []func()
	ds  []time.Duration
}

func (f *fakeTimers) after(d time.Duration, fn func()) *time.Timer {
	f.mu.Lock()
	f.fns = append(f.fns, fn)
	f.ds = append(f.ds, d)
	f.mu.Unlock()
	return time.NewTimer(time.Hour)
}

func (f *fakeTimers) fire() int {
	f.mu.Lock()
	fns := f.fns
	f.fns, f.ds = nil, nil
	f.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
	return len(fns)
}

func (f *fakeTimers) pending() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.fns)
}

type sumBench struct {
	j   *summaryJournal
	ck  *clock
	tm  *fakeTimers
	log *bytes.Buffer
	s   *Summaries
}

func newSummaries(t *testing.T, host, space bool) *sumBench {
	t.Helper()
	b := &sumBench{j: &summaryJournal{}, ck: &clock{t: time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)}, tm: &fakeTimers{}, log: &bytes.Buffer{}}
	b.s = NewSummaries(SummariesConfig{Host: host, Journal: b.j, Now: b.ck.now, Logger: slog.New(slog.NewTextHandler(b.log, nil)), After: b.tm.after})
	b.s.SetSpaceConsent(space)
	return b
}

func claude(event, session string) HookMessage { return HookMessage{Event: event, Session: session} }

// Stop → last-message con il testo; TaskCreated → tasks/pending; TaskCompleted dello stesso id →
// completed, una sola voce aggiornata in posto; un TaskCompleted di un id mai visto entra come completed.
func TestResocontoClaudeCompitiEdEsito(t *testing.T) {
	b := newSummaries(t, true, true)
	b.s.Handle(claude("Stop", "lavoro"), HookSummary{Text: "Ho finito il refactoring."})
	b.ck.t = b.ck.t.Add(3 * time.Second)
	b.s.Handle(claude("TaskCreated", "lavoro"), HookSummary{TaskID: "1", TaskSubject: "Implementare il login", TaskStatus: protocol.ItemPending})
	b.ck.t = b.ck.t.Add(3 * time.Second)
	b.s.Handle(claude("TaskCompleted", "lavoro"), HookSummary{TaskID: "1", TaskSubject: "Implementare il login", TaskStatus: protocol.ItemCompleted})
	b.ck.t = b.ck.t.Add(3 * time.Second)
	b.s.Handle(claude("TaskCompleted", "lavoro"), HookSummary{TaskID: "9", TaskSubject: "Mai creato", TaskStatus: protocol.ItemCompleted})
	got := b.j.summaries()
	if len(got) != 4 {
		t.Fatalf("%d eventi: %+v", len(got), got)
	}
	if got[0].Kind != protocol.SummaryLastMessage || got[0].Text != "Ho finito il refactoring." || got[0].Items != nil || got[0].Source != protocol.SummarySourceHook || got[0].Agent != protocol.AgentClaude || got[0].Truncated {
		t.Fatalf("last-message %+v", got[0])
	}
	if got[1].Kind != protocol.SummaryTasks || len(got[1].Items) != 1 || got[1].Items[0] != (protocol.SummaryItem{Title: "Implementare il login", Status: protocol.ItemPending}) || got[1].Text != "" {
		t.Fatalf("tasks %+v", got[1])
	}
	if len(got[2].Items) != 1 || got[2].Items[0].Status != protocol.ItemCompleted {
		t.Fatalf("completato %+v", got[2])
	}
	if len(got[3].Items) != 2 || got[3].Items[1] != (protocol.SummaryItem{Title: "Mai creato", Status: protocol.ItemCompleted}) {
		t.Fatalf("mai creato %+v", got[3])
	}
	for _, g := range got {
		if err := g.Validate(); err != nil {
			t.Fatal(err)
		}
	}
}

// 51 compiti → i 50 più recenti e truncated; un titolo di 201 rune → 200 e truncated; il testo tagliato
// dall'hook (Truncated) resta tagliato.
func TestResocontoTetti(t *testing.T) {
	b := newSummaries(t, true, true)
	for i := 0; i < 51; i++ {
		b.ck.t = b.ck.t.Add(3 * time.Second)
		b.s.Handle(claude("TaskCreated", "lavoro"), HookSummary{TaskID: fmt.Sprint(i), TaskSubject: fmt.Sprintf("compito %d", i)})
	}
	got := b.j.summaries()
	last := got[len(got)-1]
	if len(last.Items) != 50 || !last.Truncated || last.Items[0].Title != "compito 1" || last.Items[49].Title != "compito 50" {
		t.Fatalf("voci %d, truncated %v, prima %q, ultima %q", len(last.Items), last.Truncated, last.Items[0].Title, last.Items[49].Title)
	}
	b2 := newSummaries(t, true, true)
	b2.s.Handle(claude("TaskCreated", "x"), HookSummary{TaskID: "1", TaskSubject: strings.Repeat("à", 201)})
	if g := b2.j.summaries(); len(g) != 1 || !g[0].Truncated || len([]rune(g[0].Items[0].Title)) != 200 {
		t.Fatalf("%+v", g)
	}
	b3 := newSummaries(t, true, true)
	b3.s.Handle(claude("Stop", "x"), HookSummary{Text: "troncato dall'hook", Truncated: true})
	if g := b3.j.summaries(); len(g) != 1 || !g[0].Truncated {
		t.Fatalf("%+v", g)
	}
	if err := last.Validate(); err != nil {
		t.Fatal(err)
	}
}

// Coalescenza per (sessione, kind), D9: il primo evento parte subito; tre TaskCreated in 500 ms →
// UN evento alla fine della finestra con tre voci; uno Stop nella stessa finestra viaggia da sé (altro
// kind); un'altra sessione non è toccata.
func TestResocontoCoalescenzaPerSessioneEKind(t *testing.T) {
	b := newSummaries(t, true, true)
	b.s.Handle(claude("TaskCreated", "lavoro"), HookSummary{TaskID: "1", TaskSubject: "uno"})
	if n := len(b.j.summaries()); n != 1 {
		t.Fatalf("il primo evento parte subito: %d", n)
	}
	for i, id := range []string{"2", "3", "4"} {
		b.ck.t = b.ck.t.Add(100 * time.Millisecond)
		b.s.Handle(claude("TaskCreated", "lavoro"), HookSummary{TaskID: id, TaskSubject: "altro " + id})
		if n := len(b.j.summaries()); n != 1 {
			t.Fatalf("evento %d nella finestra emesso subito: %d", i, n)
		}
	}
	if b.tm.pending() != 1 || b.tm.ds[0] != SummaryWindow-100*time.Millisecond {
		t.Fatalf("timer %d, attese %v: %v", b.tm.pending(), SummaryWindow-100*time.Millisecond, b.tm.ds)
	}
	b.s.Handle(claude("Stop", "lavoro"), HookSummary{Text: "fatto"})
	b.s.Handle(claude("TaskCreated", "altra"), HookSummary{TaskID: "1", TaskSubject: "altra sessione"})
	if got := b.j.summaries(); len(got) != 3 || got[1].Kind != protocol.SummaryLastMessage || got[2].Session != "altra" {
		t.Fatalf("altri kind e sessioni non aspettano: %+v", got)
	}
	b.ck.t = b.ck.t.Add(SummaryWindow)
	if n := b.tm.fire(); n != 1 {
		t.Fatalf("timer scattati %d", n)
	}
	got := b.j.summaries()
	if len(got) != 4 || len(got[3].Items) != 4 || got[3].Items[3].Title != "altro 4" || got[3].Truncated {
		t.Fatalf("coalescenza: %+v", got)
	}
	// Dopo lo scatto senza novità un altro scatto non emette nulla.
	b.s.emit("lavoro", protocol.SummaryTasks)
	if n := len(b.j.summaries()); n != 4 {
		t.Fatalf("emissione senza novità: %d", n)
	}
}

// SessionEnd (HandleHook) e sessione tmux sparita (CheckIdle con elenco letto) cancellano il resoconto:
// nessun evento, timer fermati, il compito successivo riparte da zero. Con tmux che non risponde (nil)
// non si dimentica nulla.
func TestResocontoCancellatoAFineSessione(t *testing.T) {
	b := newSummaries(t, true, true)
	tr := NewTracker(b.j, b.ck.now, nil)
	tr.Summaries = b.s
	b.s.Handle(claude("TaskCreated", "lavoro"), HookSummary{TaskID: "1", TaskSubject: "uno"})
	b.s.Handle(claude("TaskCreated", "lavoro"), HookSummary{TaskID: "2", TaskSubject: "due"}) // in finestra: timer
	if err := tr.HandleHook(claude("SessionEnd", "lavoro")); err != nil {
		t.Fatal(err)
	}
	b.ck.t = b.ck.t.Add(SummaryWindow)
	b.tm.fire()
	if got := b.j.summaries(); len(got) != 1 {
		t.Fatalf("dopo SessionEnd: %+v", got)
	}
	b.ck.t = b.ck.t.Add(time.Minute)
	b.s.Handle(claude("TaskCreated", "lavoro"), HookSummary{TaskID: "3", TaskSubject: "tre"})
	if got := b.j.summaries(); len(got) != 2 || len(got[1].Items) != 1 || got[1].Items[0].Title != "tre" {
		t.Fatalf("riparte da zero: %+v", got)
	}
	// Sessione sparita da tmux.
	_ = tr.HandleHook(claude("UserPromptSubmit", "lavoro"))
	th := NewThresholds()
	if err := tr.CheckIdle(nil, th, 30*time.Minute); err != nil {
		t.Fatal(err)
	}
	b.ck.t = b.ck.t.Add(time.Minute)
	b.s.Handle(claude("TaskCreated", "lavoro"), HookSummary{TaskID: "4", TaskSubject: "quattro"})
	if got := b.j.summaries(); len(got[len(got)-1].Items) != 2 {
		t.Fatalf("con tmux muto si dimentica: %+v", got)
	}
	if err := tr.CheckIdle([]SessionActivity{{Name: "altra", Activity: b.ck.t}}, th, 30*time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, ok := tr.lastState("lavoro"); ok {
		t.Fatal("stato della sessione sparita non dimenticato")
	}
	b.ck.t = b.ck.t.Add(time.Minute)
	b.s.Handle(claude("TaskCreated", "lavoro"), HookSummary{TaskID: "5", TaskSubject: "cinque"})
	if got := b.j.summaries(); len(got[len(got)-1].Items) != 1 {
		t.Fatalf("sessione sparita non dimenticata: %+v", got)
	}
}

// Spegnere il consenso dello spazio cancella subito il testo in memoria e ferma i timer; riacceso,
// si riparte da zero.
func TestResocontoRevocaCancellaLaMemoria(t *testing.T) {
	b := newSummaries(t, true, true)
	b.s.Handle(claude("Stop", "lavoro"), HookSummary{Text: "segreto-uno"})
	b.s.Handle(claude("Stop", "lavoro"), HookSummary{Text: "segreto-due"}) // in finestra
	b.s.SetSpaceConsent(false)
	b.tm.fire()
	if got := b.j.summaries(); len(got) != 1 || b.j.contains("segreto-due") {
		t.Fatalf("%+v", got)
	}
	if b.s.Wanted() {
		t.Fatal("Wanted con lo spazio spento")
	}
	b.s.mu.Lock()
	n := len(b.s.sessions)
	b.s.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d sessioni in memoria dopo la revoca", n)
	}
	b.s.SetSpaceConsent(true)
	b.ck.t = b.ck.t.Add(time.Minute)
	b.s.Handle(claude("TaskCreated", "lavoro"), HookSummary{TaskID: "1", TaskSubject: "nuovo"})
	if got := b.j.summaries(); len(got) != 2 || len(got[1].Items) != 1 {
		t.Fatalf("%+v", got)
	}
}

// Il log non porta mai il testo né i titoli: solo sessione, kind, conteggi e byte.
func TestResocontoLogSenzaTesto(t *testing.T) {
	b := newSummaries(t, true, true)
	b.s.Handle(claude("Stop", "lavoro"), HookSummary{Text: "TESTO-SEGRETO"})
	b.ck.t = b.ck.t.Add(3 * time.Second)
	b.s.Handle(claude("TaskCreated", "lavoro"), HookSummary{TaskID: "1", TaskSubject: "TITOLO-SEGRETO"})
	out := b.log.String()
	if strings.Contains(out, "SEGRETO") {
		t.Fatalf("testo nel log:\n%s", out)
	}
	if strings.Count(out, "resoconto inviato") != 2 || !strings.Contains(out, "kind=tasks") || !strings.Contains(out, "voci=1") {
		t.Fatalf("log:\n%s", out)
	}
}

// ADR 0410 A9 punto 10: il primo consenso del processo si logga anche spento, col motivo (prima il file
// dell'host, poi lo spazio); un welcome successivo uguale non ripete il log. Con il consenso acceso i log
// restano quelli di prima.
func TestResocontoLogDelWelcomeSenzaConsenso(t *testing.T) {
	for _, c := range []struct {
		host, space bool
		want, not   string
	}{
		{false, false, "Resoconto spento al collegamento: summary=no nel file dell'host", "Resoconto acceso"},
		{true, false, "Resoconto spento al collegamento: lo spazio di lavoro non ha acceso l'interruttore Resoconto", "Resoconto acceso"},
		{true, true, "Resoconto acceso", "spento al collegamento"},
		{false, true, "ma summary=no nel file dell'host", "spento al collegamento"},
	} {
		b := newSummaries(t, c.host, c.space) // il primo SetSpaceConsent è il welcome
		b.s.SetSpaceConsent(c.space)          // un secondo welcome uguale
		out := b.log.String()
		if strings.Count(out, c.want) != 1 || strings.Contains(out, c.not) {
			t.Errorf("host=%v spazio=%v: atteso una volta %q e mai %q nel log:\n%s", c.host, c.space, c.want, c.not, out)
		}
	}
}

// Codex: il piano si legge dal rollout al momento dell'emissione (Stop/PostToolUse), source rollout;
// fuori dalla cartella delle sessioni niente evento; un piano uguale al precedente viaggia comunque
// (è il backend a sovrascrivere la riga).
func TestResocontoCodexDalRollout(t *testing.T) {
	root := strings.TrimSuffix(scriviRollout(t, t.TempDir()+"/sessions", "r.jsonl", rolloutFixture), "/2026/12/08/r.jsonl")
	b := newSummaries(t, true, true)
	b.s.cfg.CodexRoot = root
	m := HookMessage{Event: "Stop", Session: "codice", Agent: protocol.AgentCodex}
	b.s.Handle(m, HookSummary{TranscriptPath: root + "/2026/12/08/r.jsonl"})
	got := b.j.summaries()
	if len(got) != 1 || got[0].Kind != protocol.SummaryPlan || got[0].Source != protocol.SummarySourceRollout || got[0].Agent != protocol.AgentCodex || len(got[0].Items) != 4 {
		t.Fatalf("%+v", got)
	}
	b.ck.t = b.ck.t.Add(3 * time.Second)
	b.s.Handle(HookMessage{Event: "PostToolUse", Session: "codice", Agent: protocol.AgentCodex}, HookSummary{TranscriptPath: "/etc/passwd"})
	if got := b.j.summaries(); len(got) != 1 || !strings.Contains(b.log.String(), "piano di Codex non letto") {
		t.Fatalf("%+v\n%s", got, b.log.String())
	}
	// Senza radice configurata l'offerta di Codex non produce nulla.
	b2 := newSummaries(t, true, true)
	b2.s.Handle(m, HookSummary{TranscriptPath: root + "/2026/12/08/r.jsonl"})
	if n := len(b2.j.summaries()); n != 0 {
		t.Fatalf("%d", n)
	}
}

// Rollout di Codex senza update_plan (ADR 0410 A9 punto 7, schemi 0.15.0; Codex 0.172.0 in sessione
// singola): PostToolUse non dice nulla; Stop dice plan vuoto con reason no-plan-tool, una volta sola; un
// piano vero riporta il piano e riarma il «no-plan-tool»; Forget azzera. Ogni evento rispetta lo schema.
func TestResocontoCodexSenzaPianoDiceNoPlanTool(t *testing.T) {
	const senzaPiano = `{"timestamp":"2026-12-21T10:00:00.000Z","type":"session_meta","payload":{"id":"019b","cwd":"/home/u/prj","originator":"codex_cli_rs","cli_version":"0.172.0"}}
{"timestamp":"2026-12-21T10:00:01.000Z","type":"response_item","payload":{"type":"custom_tool_call","name":"apply_patch","input":"*** Begin Patch","call_id":"call_1"}}
`
	sessions := t.TempDir() + "/sessions"
	vuoto := scriviRollout(t, sessions, "vuoto.jsonl", senzaPiano)
	pieno := scriviRollout(t, sessions, "pieno.jsonl", rolloutFixture)
	b := newSummaries(t, true, true)
	b.s.cfg.CodexRoot = sessions
	codex := func(event, path string) {
		t.Helper()
		b.ck.t = b.ck.t.Add(3 * time.Second) // fuori dalla finestra di coalescenza: si emette subito
		b.s.Handle(HookMessage{Event: event, Session: "codice", Agent: protocol.AgentCodex}, HookSummary{TranscriptPath: path})
	}
	noPlan := func(s protocol.AgentSummary) bool {
		return s.Kind == protocol.SummaryPlan && s.Reason == protocol.SummaryReasonNoPlanTool && s.Items != nil &&
			len(s.Items) == 0 && s.Source == protocol.SummarySourceRollout && s.Agent == protocol.AgentCodex
	}

	codex("PostToolUse", vuoto)
	if n := len(b.j.summaries()); n != 0 {
		t.Fatalf("PostToolUse senza piano: %d eventi, atteso nessuno", n)
	}
	codex("Stop", vuoto)
	got := b.j.summaries()
	if len(got) != 1 || !noPlan(got[0]) {
		t.Fatalf("Stop senza piano: %+v", got)
	}
	if err := got[0].Validate(); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(got[0])
	if !strings.Contains(string(raw), `"reason":"no-plan-tool"`) || !strings.Contains(string(raw), `"items":[]`) {
		t.Fatalf("serializzato %s", raw)
	}
	if !strings.Contains(b.log.String(), "motivo=no-plan-tool") {
		t.Fatalf("log senza motivo:\n%s", b.log.String())
	}
	codex("Stop", vuoto)
	if n := len(b.j.summaries()); n != 1 {
		t.Fatalf("secondo Stop senza piano: %d eventi, il no-plan-tool va detto una volta", n)
	}
	codex("PostToolUse", pieno)
	got = b.j.summaries()
	if len(got) != 2 || got[1].Reason != "" || len(got[1].Items) != 4 {
		t.Fatalf("piano vero: %+v", got)
	}
	codex("Stop", vuoto)
	got = b.j.summaries()
	if len(got) != 3 || !noPlan(got[2]) {
		t.Fatalf("Stop senza piano dopo un piano vero: %+v", got)
	}
	// Forget azzera: la sessione rinata lo dice di nuovo al primo Stop.
	b.s.Forget("codice")
	codex("Stop", vuoto)
	got = b.j.summaries()
	if len(got) != 4 || !noPlan(got[3]) {
		t.Fatalf("dopo Forget: %+v", got)
	}
	for i, s := range got {
		if err := s.Validate(); err != nil {
			t.Fatalf("evento %d fuori schema: %v", i, err)
		}
	}
}

// Offers: solo gli eventi che portano materiale; mai UserPromptSubmit, mai il livello generico.
func TestResocontoOffers(t *testing.T) {
	for _, c := range []struct {
		agent, event string
		want         bool
	}{
		{protocol.AgentClaude, "Stop", true}, {protocol.AgentClaude, "TaskCreated", true}, {protocol.AgentClaude, "TaskCompleted", true},
		{protocol.AgentClaude, "UserPromptSubmit", false}, {protocol.AgentClaude, "PostToolUse", false}, {protocol.AgentClaude, "Notification", false},
		{protocol.AgentCodex, "Stop", true}, {protocol.AgentCodex, "PostToolUse", true}, {protocol.AgentCodex, "UserPromptSubmit", false},
		{protocol.AgentOpenCode, "Stop", false}, {protocol.AgentGeneric, "Stop", false},
	} {
		if got := Offers(c.agent, c.event); got != c.want {
			t.Errorf("Offers(%s,%s)=%v", c.agent, c.event, got)
		}
	}
}

// Modalità dei permessi sticky (D5): una Notification senza il campo non la perde; manual → default;
// il livello generico non la porta anche se la sessione ne ha una.
func TestModalitaPermessiStickyEGenerico(t *testing.T) {
	j := &summaryJournal{}
	ck := &clock{t: time.Now()}
	tr := NewTracker(j, ck.now, nil)
	_ = tr.HandleHook(HookMessage{Event: "UserPromptSubmit", Session: "lavoro", PermissionMode: "manual"})
	_ = tr.HandleHook(HookMessage{Event: "Notification", Session: "lavoro", NotificationType: "permission_prompt"})
	_ = tr.HandleHook(HookMessage{Event: "PostToolUse", Session: "lavoro", PermissionMode: "boh"})
	_ = tr.HandleHook(HookMessage{Event: "Stop", Session: "lavoro", PermissionMode: "plan"})
	j.mu.Lock()
	st := append([]protocol.AgentState(nil), j.states...)
	j.mu.Unlock()
	want := []string{protocol.ModeDefault, protocol.ModeDefault, protocol.ModeDefault, protocol.ModePlan}
	if len(st) != 4 {
		t.Fatalf("%+v", st)
	}
	for i, w := range want {
		if st[i].PermissionMode != w {
			t.Errorf("stato %d: %q, attesa %q", i, st[i].PermissionMode, w)
		}
	}
	// Dopo il silenzio dell'adattatore il timer tiene il suo nome (ADR 0410 A9 punto 10) e con esso la
	// modalità, che è della sessione di Claude Code.
	ck.t = ck.t.Add(time.Hour)
	th := NewThresholds()
	if err := tr.CheckIdle([]SessionActivity{{Name: "lavoro", Activity: ck.t.Add(-10 * time.Minute)}}, th, 30*time.Minute); err != nil {
		t.Fatal(err)
	}
	j.mu.Lock()
	last := j.states[len(j.states)-1]
	j.mu.Unlock()
	if last.Agent != protocol.AgentClaude || last.State != protocol.StateIdle || last.Source != protocol.SourceIdle || last.PermissionMode != protocol.ModePlan {
		t.Fatalf("silenzio dell'adattatore: %+v", last)
	}
	// Claude Code esce (SessionEnd): dopo il silenzio la sessione è del livello generico, senza modalità.
	_ = tr.HandleHook(HookMessage{Event: "SessionEnd", Session: "lavoro"})
	ck.t = ck.t.Add(time.Hour)
	if err := tr.CheckIdle([]SessionActivity{{Name: "lavoro", Activity: ck.t.Add(-10 * time.Minute)}}, th, 30*time.Minute); err != nil {
		t.Fatal(err)
	}
	j.mu.Lock()
	last = j.states[len(j.states)-1]
	j.mu.Unlock()
	if last.Agent != protocol.AgentGeneric || last.PermissionMode != "" {
		t.Fatalf("il livello generico non manda permissionMode: %+v", last)
	}
}
