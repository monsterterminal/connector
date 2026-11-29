// Test di OpenExternal/CloseExternal (adattatore local-api, ADR 0410 A5, §1.24): le stesse regole
// di §2.12 — requestId UUID v4, una sola richiesta aperta per sessione, contesto fuori dal giornale
// e rimandato dopo welcome, esiti di request.respond dall'esito della consegna — con la consegna
// fatta da Reply fuori dal lock.
package agents

import (
	"context"
	"encoding/json"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/monsterterminal/connector/internal/protocol"
)

func respondExternal(t *testing.T, b *bench, id, answer string) string {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"requestId": id, "answer": answer})
	n := len(b.out.ofType(protocol.TypeRequestRespondResult))
	b.rq.Handle(protocol.Envelope{Type: protocol.TypeRequestRespond, ID: protocol.NewUUID(), Body: raw})
	rs := b.out.ofType(protocol.TypeRequestRespondResult)
	if len(rs) != n+1 {
		t.Fatalf("esiti %d", len(rs))
	}
	return rs[n].body.(protocol.RequestRespondResult).Outcome
}

func TestOpenExternalApreComeUnHook(t *testing.T) {
	b := newBench(t, true)
	var got atomic.Pointer[Decision]
	id, deadline, ok := b.rq.OpenExternal(ExternalRequest{
		Session: "lavoro", Agent: protocol.AgentOpenCode, Action: "shell", Detail: "ls",
		Reply: func(_ context.Context, d Decision) string { got.Store(&d); return protocol.OutcomeDelivered },
	})
	if !ok || !protocol.IsUUID(id) || deadline.Before(time.Now()) {
		t.Fatalf("%q %v %v", id, deadline, ok)
	}
	cs := b.out.ofType(protocol.TypeRequestContext)
	if len(cs) != 1 {
		t.Fatalf("contesti %d", len(cs))
	}
	c := cs[0].body.(protocol.RequestContext)
	if c.RequestID != id || c.Agent != protocol.AgentOpenCode || c.Kind != protocol.KindPermission || c.Action != "shell" || c.Detail != "ls" || c.Deadline != protocol.Deadline(deadline) {
		t.Fatalf("%+v", c)
	}
	evs := b.j.all()
	if len(evs) != 1 || evs[0].Agent != protocol.AgentOpenCode || evs[0].Source != protocol.SourceHook || evs[0].RequestID != id || evs[0].WaitingFor != protocol.WaitPermission {
		t.Fatalf("%+v", evs)
	}
	// Dopo welcome il contesto si rimanda.
	out2 := &fakeOut{}
	b.rq.Attach(out2)
	if len(out2.ofType(protocol.TypeRequestContext)) != 1 {
		t.Fatal("contesto non rimandato")
	}
	b.rq.Attach(b.out)
	if got := respondExternal(t, b, id, protocol.AnswerDeny); got != protocol.OutcomeDelivered {
		t.Fatal(got)
	}
	if d := got.Load(); d == nil || d.Behavior != "deny" || d.Message != "Negato dalla card di MonsterTerminal." {
		t.Fatalf("%+v", d)
	}
	if b.rq.Open() != 0 {
		t.Fatal("la richiesta consegnata doveva chiudersi")
	}
	if got := respondExternal(t, b, id, protocol.AnswerApprove); got != protocol.OutcomeSuperseded {
		t.Fatal(got)
	}
}

func TestOpenExternalEsitiDellaConsegna(t *testing.T) {
	b := newBench(t, true)
	outcome := protocol.OutcomeUnsupported
	calls := 0
	id, _, _ := b.rq.OpenExternal(ExternalRequest{
		Session: "lavoro", Agent: protocol.AgentOpenCode, Action: "edit", Detail: "/f",
		Reply: func(context.Context, Decision) string { calls++; return outcome },
	})
	if got := respondExternal(t, b, id, protocol.AnswerApprove); got != protocol.OutcomeUnsupported || b.rq.Open() != 1 {
		t.Fatalf("%q aperte %d", got, b.rq.Open())
	}
	outcome = "qualcosa di strano"
	if got := respondExternal(t, b, id, protocol.AnswerApprove); got != protocol.OutcomeUnsupported || b.rq.Open() != 1 {
		t.Fatalf("esito ignoto → non-supportata: %q", got)
	}
	outcome = protocol.OutcomeSuperseded
	if got := respondExternal(t, b, id, protocol.AnswerApprove); got != protocol.OutcomeSuperseded || b.rq.Open() != 0 {
		t.Fatalf("%q aperte %d", got, b.rq.Open())
	}
	if calls != 3 {
		t.Fatalf("consegne %d", calls)
	}
	// Risposta «testo» senza text è rifiutata prima della consegna (schema): nessuna chiamata.
	id2, _, _ := b.rq.OpenExternal(ExternalRequest{Session: "lavoro", Agent: protocol.AgentOpenCode, Action: "edit", Detail: "/f",
		Reply: func(context.Context, Decision) string { calls++; return protocol.OutcomeDelivered }})
	raw, _ := json.Marshal(map[string]any{"requestId": id2, "answer": protocol.AnswerText})
	b.rq.Handle(protocol.Envelope{Type: protocol.TypeRequestRespond, ID: protocol.NewUUID(), Body: raw})
	if calls != 3 {
		t.Fatal("consegna con risposta invalida")
	}
}

func TestOpenExternalUnaPerSessioneEChiusura(t *testing.T) {
	b := newBench(t, true)
	reply := func(context.Context, Decision) string { return protocol.OutcomeDelivered }
	id1, _, _ := b.rq.OpenExternal(ExternalRequest{Session: "lavoro", Agent: protocol.AgentOpenCode, Action: "a", Reply: reply})
	id2, _, _ := b.rq.OpenExternal(ExternalRequest{Session: "lavoro", Agent: protocol.AgentOpenCode, Action: "b", Reply: reply})
	if b.rq.Open() != 1 {
		t.Fatalf("aperte %d", b.rq.Open())
	}
	if got := respondExternal(t, b, id1, protocol.AnswerApprove); got != protocol.OutcomeSuperseded {
		t.Fatal(got)
	}
	// Un hook sulla stessa sessione chiude la richiesta esterna, e viceversa.
	hook, conn := net.Pipe()
	go b.rq.HandlePermission(HookMessage{Event: "PermissionRequest", Session: "lavoro", Action: "Bash", Detail: "ls"}, conn)
	eventuallyTrue(t, func() bool { return len(b.out.ofType(protocol.TypeRequestContext)) == 3 })
	if got := respondExternal(t, b, id2, protocol.AnswerApprove); got != protocol.OutcomeSuperseded {
		t.Fatal(got)
	}
	hook.Close()
	// CloseExternal: senza messaggio, poi superata.
	eventuallyTrue(t, func() bool { return b.rq.Open() == 0 })
	id3, _, _ := b.rq.OpenExternal(ExternalRequest{Session: "lavoro", Agent: protocol.AgentOpenCode, Action: "c", Reply: reply})
	n := len(b.out.all())
	b.rq.CloseExternal(id3)
	b.rq.CloseExternal("sconosciuta")
	if len(b.out.all()) != n || b.rq.Open() != 0 {
		t.Fatal("CloseExternal ha mandato un messaggio o lasciato la richiesta")
	}
	if got := respondExternal(t, b, id3, protocol.AnswerApprove); got != protocol.OutcomeSuperseded {
		t.Fatal(got)
	}
	// Cambio di stato (risposta nel terminale) chiude senza messaggio.
	id4, _, _ := b.rq.OpenExternal(ExternalRequest{Session: "lavoro", Agent: protocol.AgentOpenCode, Action: "d", Reply: reply})
	n = len(b.out.all())
	if _, err := b.tr.Apply("lavoro", protocol.AgentOpenCode, protocol.StateWorking, protocol.SourceHook, ""); err != nil {
		t.Fatal(err)
	}
	if len(b.out.all()) != n || b.rq.Open() != 0 {
		t.Fatal("la transizione doveva chiudere senza messaggi")
	}
	if got := respondExternal(t, b, id4, protocol.AnswerApprove); got != protocol.OutcomeSuperseded {
		t.Fatal(got)
	}
	// Input fuori regola.
	if _, _, ok := b.rq.OpenExternal(ExternalRequest{Session: "non valido!", Agent: "x", Action: "a", Reply: reply}); ok {
		t.Fatal("sessione fuori regola accettata")
	}
	if _, _, ok := b.rq.OpenExternal(ExternalRequest{Session: "ok", Agent: "x", Action: "", Reply: reply}); ok {
		t.Fatal("azione vuota accettata")
	}
	if _, _, ok := b.rq.OpenExternal(ExternalRequest{Session: "ok", Agent: "x", Action: "a"}); ok {
		t.Fatal("senza Reply accettata")
	}
}

func eventuallyTrue(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condizione non raggiunta")
}
