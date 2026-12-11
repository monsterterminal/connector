// Test di funzionamento dell'adattatore local-api (regola #24, asse A): dal permission.asked del
// servizio finto al request.context, dalla card alla rotta reply, la risoluzione nel terminale, la
// riconnessione senza replay, il servizio assente, la password fuori dai log.
package opencode

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/monsterterminal/connector/internal/protocol"
)

var onePane = []Pane{{Session: "lavoro", Command: "opencode", Path: "/home/u/progetto"}}

func asked(id, session string, resources ...string) Request {
	return Request{ID: id, SessionID: session, Action: "shell", Resources: resources}
}

func (b *bench) start(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go b.ad.Run(ctx)
	eventually(t, "flusso collegato", func() bool { return b.svc.connections.Load() >= 1 && b.ad.Reachable() })
}

// Scenario 1: permission.asked → request.context + agent.state attende-input/permesso.
func TestAskedApreLaRichiestaSullaCard(t *testing.T) {
	b := newBench(t, onePane)
	b.start(t)
	b.svc.setSession("ses_1", "/home/u/progetto")
	b.svc.emit("permission.asked", asked("per_1", "ses_1", "git status", "rm -rf build"))
	eventually(t, "request.context", func() bool { return len(b.contexts()) == 1 })
	c := b.contexts()[0]
	if c.Agent != protocol.AgentOpenCode || c.Kind != protocol.KindPermission || c.Session != "lavoro" ||
		c.Action != "shell" || c.Detail != "git status\nrm -rf build" || c.Deadline == "" || !protocol.IsUUID(c.RequestID) {
		t.Fatalf("contesto %+v", c)
	}
	evs := b.j.all()
	if len(evs) != 1 || evs[0].State != protocol.StateWaiting || evs[0].WaitingFor != protocol.WaitPermission ||
		evs[0].Agent != protocol.AgentOpenCode || evs[0].Source != protocol.SourceHook || evs[0].RequestID != c.RequestID {
		t.Fatalf("agent.state %+v", evs)
	}
	// Lo stesso per_ una seconda volta (catch-up o duplicato) non apre una seconda richiesta.
	b.svc.emit("permission.asked", asked("per_1", "ses_1", "git status"))
	never(t, "secondo contesto", func() bool { return len(b.contexts()) > 1 })
}

// Scenario 2: le tre risposte della card → reply con body e header esatti; mai «always».
func TestRisposteDellaCardDiventanoReply(t *testing.T) {
	cases := []struct {
		answer, text, decision, message string
	}{
		{protocol.AnswerApprove, "", "once", ""},
		{protocol.AnswerDeny, "", "reject", "Negato dalla card di MonsterTerminal."},
		{protocol.AnswerText, "usa --dry-run", "reject", "usa --dry-run"},
	}
	for i, c := range cases {
		b := newBench(t, onePane)
		b.start(t)
		b.svc.setSession("ses_1", "/home/u/progetto")
		b.svc.emit("permission.asked", asked("per_1", "ses_1", "git push"))
		eventually(t, "request.context", func() bool { return len(b.contexts()) == 1 })
		id := b.contexts()[0].RequestID
		if got := b.respond(t, id, c.answer, c.text); got != protocol.OutcomeDelivered {
			t.Fatalf("caso %d: esito %q", i, got)
		}
		rs := b.svc.repliesSeen()
		if len(rs) != 1 || rs[0].sessionID != "ses_1" || rs[0].requestID != "per_1" ||
			rs[0].body.Decision != c.decision || rs[0].body.Message != c.message ||
			rs[0].auth != Password(testPassword).authorization() {
			t.Fatalf("caso %d: reply %+v", i, rs)
		}
		if rs[0].body.Decision == "always" {
			t.Fatalf("caso %d: always non è una risposta della card", i)
		}
		// Il servizio emette permission.replied anche per la nostra risposta: l'agente lavora.
		b.svc.emit("permission.replied", map[string]string{"sessionID": "ses_1", "requestID": "per_1", "reply": c.decision})
		eventually(t, "lavora", func() bool {
			evs := b.j.all()
			return len(evs) == 2 && evs[1].State == protocol.StateWorking
		})
		// Una seconda risposta della card è superata.
		if got := b.respond(t, id, protocol.AnswerApprove, ""); got != protocol.OutcomeSuperseded {
			t.Fatalf("caso %d: seconda risposta %q", i, got)
		}
	}
}

// Scenario 3: risposta data nella TUI → chiusura senza messaggio, solo il nuovo agent.state.
func TestRispostaNelTerminaleChiudeSenzaMessaggio(t *testing.T) {
	b := newBench(t, onePane)
	b.start(t)
	b.svc.setSession("ses_1", "/home/u/progetto")
	b.svc.emit("permission.asked", asked("per_1", "ses_1", "ls"))
	eventually(t, "request.context", func() bool { return len(b.contexts()) == 1 })
	id := b.contexts()[0].RequestID
	b.svc.emit("permission.replied", map[string]string{"sessionID": "ses_1", "requestID": "per_1", "reply": "once"})
	eventually(t, "lavora", func() bool {
		evs := b.j.all()
		return len(evs) == 2 && evs[1].State == protocol.StateWorking && evs[1].Agent == protocol.AgentOpenCode
	})
	if n := len(b.out.ofType(protocol.TypeRequestClosed)); n != 0 {
		t.Fatalf("request.closed inviato %d volte: la richiesta è stata risolta, non annullata", n)
	}
	if n := len(b.results()); n != 0 {
		t.Fatalf("request.respond.result senza request.respond: %d", n)
	}
	if got := b.respond(t, id, protocol.AnswerApprove, ""); got != protocol.OutcomeSuperseded {
		t.Fatalf("risposta tardiva: %q", got)
	}
	if len(b.svc.repliesSeen()) != 0 {
		t.Fatal("reply mandata per una richiesta già risolta")
	}
	if b.rq.Open() != 0 {
		t.Fatalf("richieste aperte: %d", b.rq.Open())
	}
}

// Scenario 4: reply 404 → superata; reply 500 → non-supportata e la richiesta resta aperta.
func TestEsitiHTTPDellaReply(t *testing.T) {
	b := newBench(t, onePane)
	b.start(t)
	b.svc.setSession("ses_1", "/home/u/progetto")
	b.svc.emit("permission.asked", asked("per_1", "ses_1", "ls"))
	eventually(t, "request.context", func() bool { return len(b.contexts()) == 1 })
	id := b.contexts()[0].RequestID
	b.svc.setReplyStatus(http.StatusInternalServerError)
	if got := b.respond(t, id, protocol.AnswerApprove, ""); got != protocol.OutcomeUnsupported {
		t.Fatalf("con 500: %q", got)
	}
	if b.rq.Open() != 1 {
		t.Fatalf("la richiesta doveva restare aperta, aperte: %d", b.rq.Open())
	}
	b.svc.setReplyStatus(http.StatusNoContent)
	if got := b.respond(t, id, protocol.AnswerDeny, ""); got != protocol.OutcomeDelivered {
		t.Fatalf("con 204 dopo il 500: %q", got)
	}

	b.svc.emit("permission.asked", asked("per_2", "ses_1", "ls"))
	eventually(t, "secondo contesto", func() bool { return len(b.contexts()) == 2 })
	id2 := b.contexts()[1].RequestID
	b.svc.setReplyStatus(http.StatusNotFound)
	if got := b.respond(t, id2, protocol.AnswerApprove, ""); got != protocol.OutcomeSuperseded {
		t.Fatalf("con 404: %q", got)
	}
	if b.rq.Open() != 0 {
		t.Fatalf("richieste aperte dopo il 404: %d", b.rq.Open())
	}
}

// Scenario 5: caduta del flusso → riconnessione, rilettura delle pendenti per ogni cartella dei
// pane, nessuna richiesta aperta due volte.
func TestRiconnessioneSenzaReplay(t *testing.T) {
	b := newBench(t, []Pane{
		{Session: "uno", Command: "opencode", Path: "/home/u/a"},
		{Session: "due", Command: "opencode", Path: "/home/u/b"},
		{Session: "altro", Command: "bash", Path: "/home/u/c"},
	})
	b.svc.setSession("ses_a", "/home/u/a")
	b.svc.setSession("ses_b", "/home/u/b")
	b.svc.setPending("/home/u/a", asked("per_a", "ses_a", "make"))
	b.start(t)
	// Al primo collegamento la pendente di /home/u/a è letta e aperta sulla sessione «uno».
	eventually(t, "pendente aperta", func() bool { return len(b.contexts()) == 1 })
	if c := b.contexts()[0]; c.Session != "uno" || c.Action != "shell" {
		t.Fatalf("contesto %+v", c)
	}
	// Durante la caduta arriva una richiesta su /home/u/b: senza replay la si legge dalle pendenti.
	b.svc.setPending("/home/u/b", asked("per_b", "ses_b", "npm test"))
	b.svc.drop()
	eventually(t, "riconnessione", func() bool { return b.svc.connections.Load() >= 2 })
	eventually(t, "seconda pendente", func() bool { return len(b.contexts()) == 2 })
	if c := b.contexts()[1]; c.Session != "due" || c.Detail != "npm test" {
		t.Fatalf("contesto %+v", c)
	}
	b.svc.mu.Lock()
	dirs := append([]string(nil), b.svc.listedDirs...)
	b.svc.mu.Unlock()
	seen := map[string]int{}
	for _, d := range dirs {
		seen[d]++
	}
	if seen["/home/u/a"] < 2 || seen["/home/u/b"] < 2 || seen["/home/u/c"] != 0 || seen[""] != 0 {
		t.Fatalf("cartelle interrogate: %v", dirs)
	}
	never(t, "duplicati", func() bool { return len(b.contexts()) > 2 })
}

// Scenario 6: servizio assente (file mancante, pid morto, /api/info rotto, url remota) → nessun
// contesto, Reachable false, adapter generic; una risposta su una nostra richiesta dopo la caduta
// del servizio → non-supportata.
func TestServizioAssenteRestaGenerico(t *testing.T) {
	t.Run("file mancante", func(t *testing.T) {
		b := newBench(t, onePane)
		if err := os.Remove(b.ad.cfg.ServicePath); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go b.ad.Run(ctx)
		never(t, "collegamento", func() bool { return b.ad.Reachable() })
		if b.ad.AdapterKind() != protocol.AdapterGeneric {
			t.Fatal("adapter non generic")
		}
		if !strings.Contains(b.logs.String(), "non disponibile") {
			t.Fatalf("log: %s", b.logs.String())
		}
	})
	t.Run("pid morto", func(t *testing.T) {
		b := newBench(t, onePane)
		writeServiceFile(t, b.dir, b.svc.srv.URL, 2147483000, testPassword)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go b.ad.Run(ctx)
		never(t, "collegamento", func() bool { return b.ad.Reachable() })
	})
	t.Run("info rotto", func(t *testing.T) {
		b := newBench(t, onePane)
		b.svc.mu.Lock()
		b.svc.infoStatus = http.StatusInternalServerError
		b.svc.mu.Unlock()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go b.ad.Run(ctx)
		never(t, "collegamento", func() bool { return b.ad.Reachable() })
	})
	t.Run("url remota", func(t *testing.T) {
		b := newBench(t, onePane)
		writeServiceFile(t, b.dir, "http://10.0.0.5:4096", os.Getpid(), testPassword)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go b.ad.Run(ctx)
		never(t, "collegamento", func() bool { return b.ad.Reachable() })
		if !strings.Contains(b.logs.String(), "non locale") {
			t.Fatalf("log: %s", b.logs.String())
		}
	})
	t.Run("servizio caduto dopo la richiesta", func(t *testing.T) {
		b := newBench(t, onePane)
		b.start(t)
		b.svc.setSession("ses_1", "/home/u/progetto")
		b.svc.emit("permission.asked", asked("per_1", "ses_1", "ls"))
		eventually(t, "request.context", func() bool { return len(b.contexts()) == 1 })
		id := b.contexts()[0].RequestID
		b.svc.setDown()
		eventually(t, "servizio dato per caduto", func() bool { return !b.ad.Reachable() })
		if got := b.respond(t, id, protocol.AnswerApprove, ""); got != protocol.OutcomeUnsupported {
			t.Fatalf("servizio caduto: %q", got)
		}
		if b.rq.Open() != 1 {
			t.Fatal("la richiesta doveva restare aperta")
		}
	})
}

// Scenario 7: abbinamento sessione OpenCode ↔ pane tmux.
func TestAbbinamentoPaneSessione(t *testing.T) {
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skip("symlink non disponibile")
	}
	cases := []struct {
		name    string
		panes   []Pane
		dir     string
		session string
		ok      bool
	}{
		{"un solo pane, stessa cartella", onePane, "/home/u/progetto", "lavoro", true},
		{"un solo pane, sessione non leggibile", onePane, "", "lavoro", true},
		{"un solo pane, cartella diversa: abbinamento diretto", onePane, "/altro", "lavoro", true},
		{"due pane, una cartella uguale", []Pane{{"a", "opencode", "/x"}, {"b", "opencode", "/y"}}, "/y", "b", true},
		{"due pane stessa cartella: ambiguo", []Pane{{"a", "opencode", "/x"}, {"b", "opencode", "/x"}}, "/x", "", false},
		{"due pane, nessuna cartella uguale", []Pane{{"a", "opencode", "/x"}, {"b", "opencode", "/y"}}, "/z", "", false},
		{"due pane, sessione non leggibile", []Pane{{"a", "opencode", "/x"}, {"b", "opencode", "/y"}}, "", "", false},
		{"nessun pane opencode (npm: node)", []Pane{{"a", "node", "/x"}, {"b", "bash", "/x"}}, "/x", "", false},
		{"link simbolico risolto", []Pane{{"a", "opencode", link}, {"b", "opencode", "/y"}}, real, "a", true},
		{"nome di sessione fuori regola scartato", []Pane{{"non valido!", "opencode", "/x"}, {"b", "opencode", "/x"}}, "/x", "b", true},
	}
	for _, c := range cases {
		s, _, ok := matchSession(c.panes, c.dir)
		if ok != c.ok || s != c.session {
			t.Errorf("%s: %q %v, attesi %q %v", c.name, s, ok, c.session, c.ok)
		}
	}
	// Dal vivo: con due pane e la sessione che non si abbina, nessun contesto e un log orientante.
	b := newBench(t, []Pane{{"a", "opencode", "/x"}, {"b", "opencode", "/x"}})
	b.start(t)
	b.svc.setSession("ses_1", "/x")
	b.svc.emit("permission.asked", asked("per_1", "ses_1", "ls"))
	never(t, "contesto con abbinamento ambiguo", func() bool { return len(b.contexts()) > 0 })
	if !strings.Contains(b.logs.String(), "non abbinabile") {
		t.Fatalf("log: %s", b.logs.String())
	}
}

// Scenario 8: la password non compare nei log, in fmt né in JSON; il giornale non porta il contesto.
func TestPasswordMaiNeiLog(t *testing.T) {
	b := newBench(t, onePane)
	b.start(t)
	b.svc.setSession("ses_1", "/home/u/progetto")
	b.svc.emit("permission.asked", asked("per_1", "ses_1", "curl https://esempio.test/segreto"))
	eventually(t, "request.context", func() bool { return len(b.contexts()) == 1 })
	id := b.contexts()[0].RequestID
	b.svc.mu.Lock()
	b.svc.unauth = true // 401 su tutto: anche l'errore non deve portare la password
	b.svc.mu.Unlock()
	if got := b.respond(t, id, protocol.AnswerApprove, ""); got != protocol.OutcomeUnsupported {
		t.Fatalf("con 401: %q", got)
	}
	b.svc.drop()
	eventually(t, "tentativo di riconnessione fallito nel log", func() bool { return strings.Contains(b.logs.String(), "HTTP 401") })
	logs := b.logs.String()
	if strings.Contains(logs, testPassword) {
		t.Fatal("la password è nei log")
	}
	if strings.Contains(logs, "esempio.test") {
		t.Fatal("il contesto della richiesta è nei log")
	}
	svc, _, err := ReadService(b.ad.cfg.ServicePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{svc.Password.String(), svc.Password.LogValue().String()} {
		if strings.Contains(s, testPassword) {
			t.Fatal("la password passa da String/LogValue")
		}
	}
	if s := sprintAll(svc); strings.Contains(s, testPassword) {
		t.Fatalf("la password passa da fmt/json: %s", s)
	}
	for _, ev := range b.j.all() {
		if ev.RequestID == "" && ev.State == protocol.StateWaiting {
			t.Fatalf("stato senza requestId %+v", ev)
		}
	}
}

// Scenario 9: finestra scaduta → le mappe delle vive si dimenticano, la card tardiva riceve superata,
// nessun request.closed, nessuna reply a OpenCode; MA la risposta data poi nel terminale riporta la
// sessione a «lavora» (spec §1.24 punto 4, valido anche per le scadute). Caso del banco srv2062366,
// collaudo Fase 2 dell'11/12/2026 (TD-MT-OPENCODE-STATO-DOPO-SCADENZA): richiesta aperta alle 19:03:39
// UTC, scaduta alle 19:05:39, risposta nel terminale verso le 19:07 ed eseguita da OpenCode, sessione
// rimasta «attende-input/permesso» finché un'altra richiesta non l'ha mossa.
func TestFinestraScaduta(t *testing.T) {
	b := newBench(t, onePane)
	b.start(t)
	b.svc.setSession("ses_1", "/home/u/progetto")
	b.svc.emit("permission.asked", asked("per_1", "ses_1", "ls"))
	eventually(t, "request.context", func() bool { return len(b.contexts()) == 1 })
	id := b.contexts()[0].RequestID
	eventually(t, "scadenza (finestra lunga del banco 2 s)", func() bool { return b.rq.Open() == 0 })
	if got := b.respond(t, id, protocol.AnswerApprove, ""); got != protocol.OutcomeSuperseded {
		t.Fatalf("dopo la scadenza: %q", got)
	}
	if n := len(b.out.ofType(protocol.TypeRequestClosed)); n != 0 {
		t.Fatalf("request.closed alla scadenza: %d", n)
	}
	if len(b.svc.repliesSeen()) != 0 {
		t.Fatal("reply dopo la scadenza")
	}
	if n := len(b.j.all()); n != 1 {
		t.Fatalf("la scadenza da sola non muove lo stato: eventi %d", n)
	}
	// La risposta nel terminale, dopo la scadenza: lo stato va a «lavora» lo stesso.
	b.svc.emit("permission.replied", map[string]string{"sessionID": "ses_1", "requestID": "per_1", "reply": "once"})
	eventually(t, "lavora dopo la scadenza", func() bool {
		evs := b.j.all()
		return len(evs) == 2 && evs[1].State == protocol.StateWorking && evs[1].Agent == protocol.AgentOpenCode
	})
	if n := len(b.out.ofType(protocol.TypeRequestClosed)); n != 0 {
		t.Fatalf("request.closed dopo la risposta tardiva: %d", n)
	}
	if len(b.svc.repliesSeen()) != 0 {
		t.Fatal("reply a OpenCode dopo la risposta nel terminale")
	}
	if !strings.Contains(b.logs.String(), "scaduta=true") {
		t.Fatalf("il log non dice che la richiesta era scaduta: %s", b.logs.String())
	}
	// Una seconda replied sullo stesso per_ non trova più nulla: la voce è stata consumata.
	b.svc.emit("permission.replied", map[string]string{"sessionID": "ses_1", "requestID": "per_1", "reply": "once"})
	never(t, "terzo evento", func() bool { return len(b.j.all()) > 2 })
}

// Scenario 9b: una permission.replied per un per_… mai visto (né vivo né scaduto) non muove nulla.
func TestRepliedSconosciutaNonMuoveNulla(t *testing.T) {
	b := newBench(t, onePane)
	b.start(t)
	b.svc.setSession("ses_1", "/home/u/progetto")
	b.svc.emit("permission.replied", map[string]string{"sessionID": "ses_1", "requestID": "per_mai_vista", "reply": "once"})
	never(t, "stato per una richiesta sconosciuta", func() bool { return len(b.j.all()) > 0 })
	if !strings.Contains(b.logs.String(), "flusso") && !b.ad.Reachable() {
		t.Fatal("banco non collegato")
	}
}

// Scenario 9c: tetto della mappa delle scadute (maxExpired): oltre, cade la più vecchia e la sua
// replied non muove più nulla; la seconda resta e muove lo stato.
func TestTettoDelleScadute(t *testing.T) {
	b := newBench(t, onePane)
	a := b.ad
	a.mu.Lock()
	for i := 0; i <= maxExpired; i++ {
		a.rememberExpiredLocked(expiredEntry{per: fmt.Sprintf("per_%d", i), id: fmt.Sprintf("id_%d", i), session: "lavoro"})
	}
	n := len(a.expired)
	first, second := a.expired[0].per, a.expired[1].per
	a.mu.Unlock()
	if n != maxExpired || first != "per_1" || second != "per_2" {
		t.Fatalf("scadute %d, prime %q %q", n, first, second)
	}
	a.onReplied(replied{SessionID: "ses_1", RequestID: "per_0", Reply: "once"})
	if len(b.j.all()) != 0 {
		t.Fatal("la scaduta caduta per il tetto ha mosso lo stato")
	}
	a.onReplied(replied{SessionID: "ses_1", RequestID: "per_1", Reply: "once"})
	evs := b.j.all()
	if len(evs) != 1 || evs[0].State != protocol.StateWorking || evs[0].Agent != protocol.AgentOpenCode || evs[0].Session != "lavoro" {
		t.Fatalf("agent.state %+v", evs)
	}
	a.mu.Lock()
	n = len(a.expired)
	a.mu.Unlock()
	if n != maxExpired-1 {
		t.Fatalf("la voce consumata doveva uscire: scadute %d", n)
	}
	// Lo stesso per_ ricordato due volte conta una voce sola.
	a.mu.Lock()
	a.rememberExpiredLocked(expiredEntry{per: "per_2", id: "id_2b", session: "lavoro"})
	n = len(a.expired)
	last := a.expired[len(a.expired)-1]
	a.mu.Unlock()
	if n != maxExpired-1 || last.per != "per_2" || last.id != "id_2b" {
		t.Fatalf("duplicato: scadute %d, ultima %+v", n, last)
	}
}

// Scenario 9d: la riconnessione (server.connected → rilettura delle pendenti) svuota le scadute: una
// richiesta non più pendente in OpenCode non arriverà mai come replied.
func TestRiconnessioneSvuotaLeScadute(t *testing.T) {
	b := newBench(t, onePane)
	b.start(t)
	b.svc.setSession("ses_1", "/home/u/progetto")
	b.svc.emit("permission.asked", asked("per_1", "ses_1", "ls"))
	eventually(t, "request.context", func() bool { return len(b.contexts()) == 1 })
	eventually(t, "scadenza", func() bool { return b.rq.Open() == 0 })
	expired := func() int {
		b.ad.mu.Lock()
		defer b.ad.mu.Unlock()
		return len(b.ad.expired)
	}
	if expired() != 1 {
		t.Fatalf("scadute dopo la scadenza: %d", expired())
	}
	b.svc.drop()
	eventually(t, "riconnessione", func() bool { return b.svc.connections.Load() >= 2 })
	eventually(t, "scadute svuotate", func() bool { return expired() == 0 })
	b.svc.emit("permission.replied", map[string]string{"sessionID": "ses_1", "requestID": "per_1", "reply": "once"})
	never(t, "stato dopo la riconnessione", func() bool { return len(b.j.all()) > 1 })
	if len(b.contexts()) != 1 {
		t.Fatalf("contesti: %d", len(b.contexts()))
	}
}
