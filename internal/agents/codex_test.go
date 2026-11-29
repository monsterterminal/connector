// Test dell'adattatore di Codex CLI (Fase 2: spec monsterterminal-saas.md §1.23 e §1.11, ADR 0410 A5,
// piano L1 del 2026-11-29). Stesso socket e stesso comando `hook` di Claude Code, agente nella riga,
// attesa dalla configurazione dell'host invece della finestra adattiva. Asse B (regola #26): la tabella
// degli eventi e l'attesa sono verificate contro la spec, riga per riga.
package agents

import (
	"net"
	"testing"
	"time"

	"github.com/monsterterminal/connector/internal/protocol"
)

// §1.23 punto 5: la tabella di §1.21 vale per gli eventi che Codex 0.172.0 emette davvero
// (UserPromptSubmit, PermissionRequest, PostToolUse, Stop, SessionEnd); Interrupt in più come «turno
// interrotto» (piano L1 D2, da confermare sul banco); Notification e StopFailure non esistono in Codex.
func TestCorrispondenzaHookStatiCodex(t *testing.T) {
	cases := []struct{ ev, state, waiting string }{
		{"UserPromptSubmit", protocol.StateWorking, ""},
		{"PermissionRequest", protocol.StateWaiting, protocol.WaitPermission},
		{"PostToolUse", protocol.StateWorking, ""},
		{"Stop", protocol.StateFinished, ""},
		{"Interrupt", protocol.StateFinished, ""},
		{"SessionEnd", protocol.StateIdle, ""},
	}
	for _, c := range cases {
		st, w, ok := StateFor(HookMessage{Event: c.ev, Agent: protocol.AgentCodex})
		if !ok || st != c.state || w != c.waiting {
			t.Errorf("codex %s → %s/%s/%v, atteso %s/%s", c.ev, st, w, ok, c.state, c.waiting)
		}
	}
	for _, ev := range []string{"Notification", "StopFailure", "PreToolUse", "SessionStart", "PreCompact", "SubagentStop"} {
		if _, _, ok := StateFor(HookMessage{Event: ev, Agent: protocol.AgentCodex, NotificationType: "permission_prompt"}); ok {
			t.Errorf("codex %s non deve produrre uno stato", ev)
		}
	}
	// Ogni evento della tabella è fra quelli che hooks install -agent codex registra, e viceversa.
	if len(cases) != len(CodexHookEvents) {
		t.Fatalf("tabella con %d eventi, hooks install ne registra %d", len(cases), len(CodexHookEvents))
	}
	for _, c := range cases {
		found := false
		for _, e := range CodexHookEvents {
			if e == c.ev {
				found = true
			}
		}
		if !found {
			t.Errorf("%s non è installato da hooks install -agent codex", c.ev)
		}
	}
	// Un agente sconosciuto non produce stati.
	if _, _, ok := StateFor(HookMessage{Event: "Stop", Agent: "boh"}); ok {
		t.Error("agente sconosciuto con uno stato")
	}
}

// Una riga senza agente è di Claude Code (binari precedenti alla Fase 2): tabella e giornale di §1.21.
func TestHookMessageSenzaAgenteValeClaude(t *testing.T) {
	m := HookMessage{Event: "Notification", NotificationType: "permission_prompt", Session: "lavoro"}
	if m.AgentID() != protocol.AgentClaude {
		t.Fatalf("agente %q", m.AgentID())
	}
	if _, _, ok := StateFor(m); !ok {
		t.Fatal("la Notification di Claude Code deve produrre uno stato")
	}
	j := &fakeJournal{}
	tr := NewTracker(j, nil, nil)
	if err := tr.HandleHook(HookMessage{Event: "Stop", Session: "lavoro", Agent: protocol.AgentCodex}); err != nil {
		t.Fatal(err)
	}
	if err := tr.HandleHook(HookMessage{Event: "Stop", Session: "altra"}); err != nil {
		t.Fatal(err)
	}
	evs := j.all()
	if len(evs) != 2 || evs[0].Agent != protocol.AgentCodex || evs[1].Agent != protocol.AgentClaude || evs[0].Source != protocol.SourceHook {
		t.Fatalf("giornale %+v", evs)
	}
	if !IsHookAgent(protocol.AgentClaude) || !IsHookAgent(protocol.AgentCodex) || IsHookAgent(protocol.AgentGeneric) || IsHookAgent("") {
		t.Fatal("HookAgents: claude-code e codex, nient'altro")
	}
}

// openCodex simula l'hook PermissionRequest di Codex (§1.23 punto 2): action = tool_name, detail già
// ridotto dal comando hook.
func (b *bench) openCodex(t *testing.T, session, action, detail string) (net.Conn, protocol.RequestContext) {
	t.Helper()
	hook, conn := net.Pipe()
	go b.rq.HandlePermission(HookMessage{Event: "PermissionRequest", Agent: protocol.AgentCodex, Session: session, Action: action, Detail: detail}, conn)
	deadline := time.Now().Add(2 * time.Second)
	for {
		if cs := b.out.ofType(protocol.TypeRequestContext); len(cs) > 0 {
			ctx := cs[len(cs)-1].body.(protocol.RequestContext)
			if ctx.Session == session && ctx.Action == action {
				return hook, ctx
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("request.context non inviato")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// §1.23 punti 2-3 e §1.11: agent «codex» nel contesto E nello stato della stessa richiesta; deadline =
// adesso + attesa configurata, non la finestra adattiva (la sonda tmux non si consulta); SetCodexWait
// vale per le richieste successive, non per quella aperta.
func TestRichiestaCodexUsaLAttesaConfigurata(t *testing.T) {
	b := newBench(t, true)
	probed := false
	b.probe = func(string) (bool, time.Time, bool) { probed = true; return true, time.Now(), true }
	b.rq.SetCodexWait(400 * time.Millisecond)
	before := time.Now()
	hook, ctx := b.openCodex(t, "lavoro", "Bash", "rm -rf /tmp/x")
	defer hook.Close()
	if ctx.Agent != protocol.AgentCodex || ctx.Kind != protocol.KindPermission || ctx.Detail != "rm -rf /tmp/x" || !protocol.IsUUID(ctx.RequestID) {
		t.Fatalf("contesto %+v", ctx)
	}
	dl, err := time.Parse(time.RFC3339Nano, ctx.Deadline)
	if err != nil || dl.Before(before.Add(350*time.Millisecond)) || dl.After(time.Now().Add(450*time.Millisecond)) {
		t.Fatalf("deadline %q non è adesso + 400 ms: %v", ctx.Deadline, err)
	}
	if probed {
		t.Fatal("per Codex la finestra adattiva (sonda tmux) non si consulta")
	}
	evs := b.j.all()
	if len(evs) != 1 || evs[0].Agent != protocol.AgentCodex || evs[0].State != protocol.StateWaiting ||
		evs[0].WaitingFor != protocol.WaitPermission || evs[0].RequestID != ctx.RequestID || evs[0].Source != protocol.SourceHook {
		t.Fatalf("giornale %+v", evs)
	}
	// La richiesta aperta tiene la sua scadenza anche se l'attesa cambia.
	b.rq.SetCodexWait(5 * time.Second)
	d, ok := readDecision(t, hook, time.Second)
	if !ok || d.Behavior != "" {
		t.Fatalf("alla scadenza dei 400 ms: %+v %v", d, ok)
	}
	// Attesa non positiva: ignorata, resta quella di prima.
	b.rq.SetCodexWait(0)
	if b.rq.windowFor(protocol.AgentCodex, "lavoro") != 5*time.Second {
		t.Fatal("SetCodexWait(0) ha cambiato l'attesa")
	}
	// Default: 60 s senza configurazione (§1.11).
	if newBench(t, false).rq.windowFor(protocol.AgentCodex, "x") != 60*time.Second {
		t.Fatal("attesa di default diversa da 60 s")
	}
}

// §1.23 punto 3: scaduta l'attesa l'hook riceve nessuna decisione (uscirà 0 senza output: prompt locale),
// nessun request.closed, la risposta tardiva dalla card è superata; punto 4: l'EOF è annullamento.
func TestScadenzaEAnnullamentoCodex(t *testing.T) {
	b := newBench(t, true)
	b.rq.SetCodexWait(200 * time.Millisecond)
	hook, ctx := b.openCodex(t, "lavoro", "apply_patch", "*** Begin Patch")
	d, ok := readDecision(t, hook, time.Second)
	if !ok || d.Behavior != "" {
		t.Fatalf("scadenza: %+v %v", d, ok)
	}
	hook.Close()
	if r := lastResult(t, b, respond(b, ctx.RequestID, protocol.AnswerApprove, "").ID); r.Outcome != protocol.OutcomeSuperseded {
		t.Fatalf("risposta tardiva: %+v", r)
	}
	time.Sleep(50 * time.Millisecond)
	if n := len(requestsClosed(b)); n != 0 {
		t.Fatalf("request.closed alla scadenza: %d", n)
	}

	hook2, ctx2 := b.openCodex(t, "lavoro", "Bash", "ls")
	hook2.Close() // Codex ha ucciso il gruppo di processi dell'hook: EOF
	closed := waitClosed(t, b, 1)
	if closed[0] != (protocol.RequestClosed{RequestID: ctx2.RequestID, Reason: protocol.ReasonCancelled}) {
		t.Fatalf("request.closed %+v", closed[0])
	}
	if b.rq.Open() != 0 {
		t.Fatal("richiesta ancora aperta dopo l'EOF")
	}
}

// §1.23 punto 3 e §2.12: approva → allow, nega → deny col messaggio della card, testo → deny col testo:
// identico a Claude Code. §1.11: Claude Code tiene la finestra adattiva anche con l'attesa Codex impostata.
func TestDecisioniCodexEFinestraDiClaudeIntatta(t *testing.T) {
	for _, c := range []struct{ answer, text, behavior, message string }{
		{protocol.AnswerApprove, "", "allow", ""},
		{protocol.AnswerDeny, "", "deny", "Negato dalla card di MonsterTerminal."},
		{protocol.AnswerText, "Usa --dry-run", "deny", "Usa --dry-run"},
	} {
		b := newBench(t, true)
		hook, ctx := b.openCodex(t, "lavoro", "Bash", "ls")
		env := respond(b, ctx.RequestID, c.answer, c.text)
		if r := lastResult(t, b, env.ID); r.Outcome != protocol.OutcomeDelivered {
			t.Fatalf("%s: esito %+v", c.answer, r)
		}
		if d, ok := readDecision(t, hook, time.Second); !ok || d.Behavior != c.behavior || d.Message != c.message || len(d.Answers) != 0 {
			t.Fatalf("%s: decisione %+v (%v)", c.answer, d, ok)
		}
		hook.Close()
	}
	b := newBench(t, true)
	b.rq.SetCodexWait(10 * time.Second)
	b.probe = func(string) (bool, time.Time, bool) { return true, time.Now(), true }
	if w := b.rq.windowFor(protocol.AgentClaude, "lavoro"); w != 300*time.Millisecond {
		t.Fatalf("finestra di Claude Code %v, attesa la breve", w)
	}
	hook, ctx := b.open(t, "lavoro", "Bash", "ls")
	defer hook.Close()
	if ctx.Agent != protocol.AgentClaude {
		t.Fatalf("agente %q", ctx.Agent)
	}
	// Agente fuori dall'adattatore con hook: nessuna richiesta.
	hook3, conn := net.Pipe()
	defer hook3.Close()
	go b.rq.HandlePermission(HookMessage{Event: "PermissionRequest", Agent: protocol.AgentGeneric, Session: "x", Action: "Bash", Detail: "ls"}, conn)
	if _, ok := readLine(hook3, 200*time.Millisecond); ok {
		t.Fatal("riga per un agente senza adattatore")
	}
	if b.rq.Open() != 1 {
		t.Fatalf("richieste aperte %d, attesa 1 (solo quella di Claude)", b.rq.Open())
	}
}
