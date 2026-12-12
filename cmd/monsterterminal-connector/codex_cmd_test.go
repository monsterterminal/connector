// Cablaggio dell'adattatore di Codex CLI nel comando (spec monsterterminal-saas.md §1.23 e §1.11, ADR
// 0410 A5, piano L1 del 2026-11-29): `hooks install -agent codex`, il comando `hook -agent codex` fino
// alla card con la riga di risposta esatta di Codex 0.172.0, la capacità `hooks` e `agents[].adapter` in
// hello, l'attesa da config.update. Asse B: le righe stdout sono confrontate byte per byte con la forma
// che Codex accetta (hooks/src/schema.rs al tag rust-v0.172.0).
package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/monsterterminal/connector/internal/agents"
	"github.com/monsterterminal/connector/internal/protocol"
)

// conCodex prepara un host con Codex «installato» (lookup riuscito) e CODEX_HOME dentro la cartella di
// prova; restituisce il percorso di hooks.json.
func conCodex(t *testing.T, h *harness, presente bool) string {
	t.Helper()
	t.Setenv("PATH", t.TempDir())
	h.env["CODEX_HOME"] = filepath.Join(h.dir, "codex-home")
	h.codex = presente
	return agents.CodexHooksPath(filepath.Join(h.dir, "home"), h.env["CODEX_HOME"])
}

func (h *harness) appCodex() app {
	a := h.app()
	a.lookupVersion = func(_, name string) (string, bool) {
		if name == "codex" && h.codex {
			return "0.172.0", true
		}
		return "", false
	}
	return a
}

func (h *harness) hooksCodex(t *testing.T, action string, extra ...string) int {
	t.Helper()
	return h.appCodex().run(context.Background(), append([]string{"hooks", "-state-dir", h.stateDir, "-agent", "codex"}, append(extra, action)...))
}

// hookAs esegue `hook -agent <agent> <event>` come farebbe l'agente, con il contesto dato.
func (h *harness) hookAs(ctx context.Context, agent, event, pane, stdin string) (int, string) {
	if h.env["TMUX_PANE"] != pane {
		// Scrittura solo se cambia: il connettore in corsa legge l'ambiente (CODEX_HOME) a ogni hello.
		h.env["TMUX_PANE"] = pane
	}
	a := h.app()
	a.stdin = strings.NewReader(stdin)
	out := &syncBuf{}
	a.stdout = out
	code := a.run(ctx, []string{"hook", "-agent", agent, "-state-dir", h.stateDir, event})
	return code, out.String()
}

func statiDi(h *harness, id, agent string) []protocol.AgentState {
	var out []protocol.AgentState
	for _, ev := range h.s.Events(id) {
		if ev.Kind != protocol.KindAgentState {
			continue
		}
		var a protocol.AgentState
		_ = json.Unmarshal(ev.Data, &a)
		if a.Agent == agent {
			out = append(out, a)
		}
	}
	return out
}

// §1.23 punto 1 e «Fiducia agli hook»: consenso, hooks.json di Codex con il comando -agent codex,
// l'avviso su /hooks e l'attesa, idempotenza, il file di Claude Code intatto, remove mirato.
func TestHooksInstallCodexChiedeIlConsensoEAvvisaDellaFiducia(t *testing.T) {
	h := newHarness(t)
	path := conCodex(t, h, true)
	h.stdin = "\n"
	if code := h.hooksCodex(t, "install"); code != exitOK {
		t.Fatalf("uscita %d: %s", code, h.stderr.String())
	}
	out := h.stdout.String()
	for _, s := range []string{"Ho trovato Codex: attivo le notifiche? [S/n]", "Notifiche di Codex attivate: hook aggiunti in " + path, "/hooks", "120 secondi"} {
		if !strings.Contains(out, s) {
			t.Errorf("manca %q in %q", s, out)
		}
	}
	if !agents.InstalledFor(protocol.AgentCodex, path) {
		t.Fatal("hook di Codex non installati dopo il sì")
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), "/usr/local/bin/monsterterminal-connector hook -agent codex -state-dir "+h.stateDir+" PermissionRequest") {
		t.Fatalf("comando di hook inatteso: %s", raw)
	}
	if _, err := os.Stat(agents.SettingsPath(filepath.Join(h.dir, "home"))); !os.IsNotExist(err) {
		t.Fatal("hooks install -agent codex ha toccato ~/.claude/settings.json")
	}
	h.stdout.mu.Lock()
	h.stdout.b.Reset()
	h.stdout.mu.Unlock()
	if code := h.hooksCodex(t, "install"); code != exitOK || !strings.Contains(h.stdout.String(), "Le notifiche di Codex sono già attive.") {
		t.Fatalf("seconda volta: %d %q", code, h.stdout.String())
	}
	if code := h.hooksCodex(t, "remove"); code != exitOK || agents.InstalledFor(protocol.AgentCodex, path) {
		t.Fatalf("remove: %d", code)
	}
	// Rifiuto, nessuna risposta senza -yes, Codex assente, agente ignoto.
	h2 := newHarness(t)
	path2 := conCodex(t, h2, true)
	h2.stdin = "n\n"
	if code := h2.hooksCodex(t, "install"); code != exitOK || !strings.Contains(h2.stdout.String(), "Notifiche non attivate") {
		t.Fatalf("no: %d %q", code, h2.stdout.String())
	}
	h2.stdin = ""
	if code := h2.hooksCodex(t, "install"); code != exitError || !strings.Contains(h2.stderr.String(), "-yes") {
		t.Fatalf("senza terminale: %d %q", code, h2.stderr.String())
	}
	if code := h2.hooksCodex(t, "install", "-yes"); code != exitOK || !agents.InstalledFor(protocol.AgentCodex, path2) {
		t.Fatalf("-yes: %d", code)
	}
	h3 := newHarness(t)
	conCodex(t, h3, false)
	if code := h3.hooksCodex(t, "install", "-yes"); code != exitOK || !strings.Contains(h3.stdout.String(), "Codex non trovato su questo host") {
		t.Fatalf("senza Codex: %d %q", code, h3.stdout.String())
	}
	if code := h3.app().run(context.Background(), []string{"hooks", "-agent", "boh", "install", "-yes"}); code != exitError || !strings.Contains(h3.stderr.String(), "sconosciuto") {
		t.Fatalf("agente ignoto: %d %q", code, h3.stderr.String())
	}
}

// startCodex: hook di Codex installati, host registrato e collegato; hello con `hooks` e gli adapter.
func startCodex(t *testing.T) (*harness, string, func()) {
	t.Helper()
	h := newHarness(t)
	conCodex(t, h, true)
	conClaude(t, h, false)
	h.env["CODEX_HOME"] = filepath.Join(h.dir, "codex-home") // conClaude non lo tocca, ma esplicito
	h.env["TMUX_PANE"] = "%7"                                // prima del run: l'ambiente poi si legge soltanto
	h.panes = map[string]string{"%7": "codice"}
	h.agents = func() []protocol.Agent {
		return []protocol.Agent{{Agent: protocol.AgentClaude, Version: "2.1.0"}, {Agent: protocol.AgentCodex, Version: "0.172.0"}}
	}
	if code := h.hooksCodex(t, "install", "-yes"); code != exitOK {
		t.Fatalf("hooks install -agent codex: %d %s", code, h.stderr.String())
	}
	h.s.AddInstallToken(installTok, time.Hour)
	h.env["MONSTERTERMINAL_INSTALL_TOKEN"] = installTok
	h.register(t)
	id := hostIDFromStdout(t, h.stdout.String())
	done, stop := h.start(t)
	hl := waitHello(t, h.s)
	if len(hl.Capabilities) != 3 || hl.Capabilities[0] != "hooks" {
		t.Fatalf("capabilities con solo Codex installato: %v", hl.Capabilities)
	}
	if len(hl.Agents) != 2 || hl.Agents[0].Agent != protocol.AgentClaude || hl.Agents[0].Adapter != protocol.AdapterGeneric ||
		hl.Agents[1].Agent != protocol.AgentCodex || hl.Agents[1].Adapter != protocol.AdapterHooks {
		t.Fatalf("hello.agents: %+v", hl.Agents)
	}
	eventually(t, "socket degli hook", func() bool { _, err := os.Stat(hookSocket(h.stateDir)); return err == nil })
	return h, id, func() { stop(); waitExit(t, done) }
}

// Lo stdin reale di Codex 0.172.0 per un comando (hooks/src/schema.rs PermissionRequestCommandInput).
const codexBashInput = `{"session_id":"019a","turn_id":"t1","transcript_path":null,"cwd":"/home/u/prj","hook_event_name":"PermissionRequest","model":"gpt-5.1-codex","permission_mode":"default","tool_name":"Bash","tool_input":{"command":"rm -rf /tmp/segreto","description":"pulisce la cartella"}}`

// §1.23 punti 2-3 e sequenza reale (UserPromptSubmit → PermissionRequest → decisione → PostToolUse →
// Stop): contesto con agent codex e deadline a 120 s, stato col requestId, nessun testo nel giornale, la
// riga stdout ESATTA che Codex accetta per allow e per deny, una sola richiesta, nessun request.closed.
func TestHookDiPermessoCodexFinoAllaCard(t *testing.T) {
	h, id, stop := startCodex(t)
	defer stop()
	if code, out := h.hookAs(context.Background(), "codex", "UserPromptSubmit", "%7", `{"session_id":"019a","prompt":"segreto"}`); code != exitOK || out != "" {
		t.Fatalf("UserPromptSubmit: %d %q", code, out)
	}
	type res struct {
		code int
		out  string
	}
	for i, c := range []struct {
		answer, text, want string
	}{
		{protocol.AnswerApprove, "", `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow"}}}` + "\n"},
		{protocol.AnswerDeny, "", `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny","message":"Negato dalla card di MonsterTerminal."}}}` + "\n"},
		{protocol.AnswerText, "Usa --dry-run", `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny","message":"Usa --dry-run"}}}` + "\n"},
	} {
		got := make(chan res, 1)
		before := time.Now()
		go func() {
			code, out := h.hookAs(context.Background(), "codex", "PermissionRequest", "%7", codexBashInput)
			got <- res{code, out}
		}()
		eventually(t, "request.context al backend", func() bool { return len(h.s.Contexts(id)) == i+1 })
		ctx := h.s.Contexts(id)[i]
		if ctx.Agent != protocol.AgentCodex || ctx.Action != "Bash" || ctx.Detail != "rm -rf /tmp/segreto" || ctx.Kind != protocol.KindPermission || ctx.Session != "codice" {
			t.Fatalf("contesto %+v", ctx)
		}
		dl, err := time.Parse(time.RFC3339Nano, ctx.Deadline)
		if err != nil || dl.Before(before.Add(115*time.Second)) || dl.After(before.Add(125*time.Second)) {
			t.Fatalf("deadline %q non è adesso + 120 s (default di §1.11)", ctx.Deadline)
		}
		eventually(t, "agent.state col requestId", func() bool {
			st := statiDi(h, id, protocol.AgentCodex)
			return len(st) > 0 && st[len(st)-1].RequestID == ctx.RequestID && st[len(st)-1].WaitingFor == protocol.WaitPermission
		})
		select {
		case r := <-got:
			t.Fatalf("l'hook è uscito prima della risposta: %+v", r)
		case <-time.After(200 * time.Millisecond):
		}
		rid, err := h.s.SendControl(id, protocol.TypeRequestRespond, protocol.RequestRespond{RequestID: ctx.RequestID, Answer: c.answer, Text: c.text})
		if err != nil {
			t.Fatal(err)
		}
		eventually(t, "request.respond.result", func() bool { _, ok := h.s.Reply(id, rid); return ok })
		reply, _ := h.s.Reply(id, rid)
		var result protocol.RequestRespondResult
		_ = json.Unmarshal(reply.Body, &result)
		if reply.Type != protocol.TypeRequestRespondResult || result.Outcome != protocol.OutcomeDelivered {
			t.Fatalf("esito %s %+v", reply.Type, result)
		}
		select {
		case r := <-got:
			if r.code != exitOK || r.out != c.want {
				t.Fatalf("%s: uscita %d, stdout %q, attesa %q", c.answer, r.code, r.out, c.want)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("l'hook non è uscito dopo la risposta")
		}
		if code, out := h.hookAs(context.Background(), "codex", "PostToolUse", "%7", `{"session_id":"019a","tool_name":"Bash","tool_response":"segreto"}`); code != exitOK || out != "" {
			t.Fatalf("PostToolUse: %d %q", code, out)
		}
	}
	if code, out := h.hookAs(context.Background(), "codex", "Stop", "%7", `{"session_id":"019a","last_assistant_message":"segreto"}`); code != exitOK || out != "" {
		t.Fatalf("Stop: %d %q", code, out)
	}
	// lavora, (attende, lavora) ×3, ha-finito: solo transizioni, tutte di codex, senza testo.
	eventually(t, "ha-finito nel giornale", func() bool {
		st := statiDi(h, id, protocol.AgentCodex)
		return len(st) == 8 && st[7].State == protocol.StateFinished
	})
	st := statiDi(h, id, protocol.AgentCodex)
	if st[0].State != protocol.StateWorking || st[1].State != protocol.StateWaiting || st[2].State != protocol.StateWorking || st[0].Source != protocol.SourceHook {
		t.Fatalf("stati %+v", st)
	}
	if len(statiDi(h, id, protocol.AgentClaude)) != 0 {
		t.Fatal("stati attribuiti a Claude Code")
	}
	for _, ev := range h.s.Events(id) {
		if strings.Contains(string(ev.Data), "segreto") {
			t.Fatalf("testo dell'agente nel giornale: %s", ev.Data)
		}
	}
	if n := len(h.s.RequestsClosed(id)); n != 0 {
		t.Fatalf("request.closed: %d, nessuno atteso", n)
	}
}

// §1.23 punto 4 e piano L1 D2: Codex uccide l'hook (qui la fine del contesto) → EOF → request.closed
// annullata; l'Interrupt che segue dà ha-finito e non chiude niente una seconda volta.
func TestHookCodexAnnullatoEInterrupt(t *testing.T) {
	h, id, stop := startCodex(t)
	defer stop()
	hctx, kill := context.WithCancel(context.Background())
	defer kill()
	type res struct {
		code int
		out  string
	}
	got := make(chan res, 1)
	go func() {
		code, out := h.hookAs(hctx, "codex", "PermissionRequest", "%7", codexBashInput)
		got <- res{code, out}
	}()
	eventually(t, "request.context al backend", func() bool { return len(h.s.Contexts(id)) == 1 })
	ctx := h.s.Contexts(id)[0]
	kill()
	select {
	case r := <-got:
		if r.code != exitOK || r.out != "" {
			t.Fatalf("hook ucciso: uscita %d, stdout %q", r.code, r.out)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("l'hook non è uscito")
	}
	eventually(t, "request.closed al backend", func() bool { return len(h.s.RequestsClosed(id)) == 1 })
	if c := h.s.RequestsClosed(id)[0]; c.RequestID != ctx.RequestID || c.Reason != protocol.ReasonCancelled {
		t.Fatalf("request.closed %+v", c)
	}
	if code, out := h.hookAs(context.Background(), "codex", "Interrupt", "%7", `{"session_id":"019a"}`); code != exitOK || out != "" {
		t.Fatalf("Interrupt: %d %q", code, out)
	}
	eventually(t, "ha-finito", func() bool {
		st := statiDi(h, id, protocol.AgentCodex)
		return len(st) == 2 && st[1].State == protocol.StateFinished
	})
	time.Sleep(100 * time.Millisecond)
	if n := len(h.s.RequestsClosed(id)); n != 1 {
		t.Fatalf("request.closed %d, atteso 1", n)
	}
	rid, _ := h.s.SendControl(id, protocol.TypeRequestRespond, protocol.RequestRespond{RequestID: ctx.RequestID, Answer: protocol.AnswerApprove})
	eventually(t, "esito", func() bool { _, ok := h.s.Reply(id, rid); return ok })
	reply, _ := h.s.Reply(id, rid)
	var result protocol.RequestRespondResult
	_ = json.Unmarshal(reply.Body, &result)
	if result.Outcome != protocol.OutcomeSuperseded {
		t.Fatalf("risposta dopo l'annullata: %+v", result)
	}
}

// §1.23 punto 2: detail per apply_patch (la patch in command), per un tool MCP (JSON compatto) e per
// write_stdin; il secondo permesso sulla stessa sessione chiude il primo senza decisione. Un agente
// ignoto o un evento che Codex non ha (Notification) escono muti.
func TestHookCodexApplyPatchMCPEAgenteIgnoto(t *testing.T) {
	h, id, stop := startCodex(t)
	defer stop()
	type res struct {
		code int
		out  string
	}
	patch := "*** Begin Patch\n*** Update File: a.go\n@@\n-x\n+y\n*** End Patch"
	inputs := []struct{ stdin, action, detail string }{
		{`{"session_id":"019a","tool_name":"apply_patch","tool_input":{"command":` + mustJSON(patch) + `}}`, "apply_patch", patch},
		{`{"session_id":"019a","tool_name":"mcp__db__query","tool_input":{"sql": "select 1", "limit":  5}}`, "mcp__db__query", `{"sql":"select 1","limit":5}`},
		{`{"session_id":"019a","tool_name":"write_stdin","tool_input":{"session_id":7,"chars":"y\n"}}`, "write_stdin", `{"session_id":7,"chars":"y\n"}`},
	}
	var prev chan res
	for i, in := range inputs {
		got := make(chan res, 1)
		go func() {
			code, out := h.hookAs(context.Background(), "codex", "PermissionRequest", "%7", in.stdin)
			got <- res{code, out}
		}()
		eventually(t, "request.context", func() bool { return len(h.s.Contexts(id)) == i+1 })
		ctx := h.s.Contexts(id)[i]
		if ctx.Action != in.action || ctx.Detail != in.detail || ctx.Agent != protocol.AgentCodex {
			t.Fatalf("%s: contesto %+v", in.action, ctx)
		}
		if prev != nil {
			select {
			case r := <-prev:
				if r.code != exitOK || r.out != "" {
					t.Fatalf("hook precedente: %d %q", r.code, r.out)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("il permesso precedente non si è chiuso al nuovo permesso")
			}
		}
		prev = got
	}
	if code, out := h.hookAs(context.Background(), "boh", "Stop", "%7", `{}`); code != exitOK || out != "" {
		t.Fatalf("agente ignoto: %d %q", code, out)
	}
	if code, out := h.hookAs(context.Background(), "codex", "Notification", "%7", `{"notification_type":"permission_prompt"}`); code != exitOK || out != "" {
		t.Fatalf("Notification per codex: %d %q", code, out)
	}
	time.Sleep(100 * time.Millisecond)
	if st := statiDi(h, id, protocol.AgentCodex); len(st) != 3 {
		t.Fatalf("stati %+v: attesi i soli tre attende-input (uno per richiesta)", st)
	}
	if n := len(h.s.RequestsClosed(id)); n != 0 {
		t.Fatalf("request.closed %d", n)
	}
}

func mustJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// §1.11: codexHookWaitSeconds arriva con welcome e config.update alle richieste successive; un valore
// fuori da 10..600 è MESSAGE_INVALID e la configurazione precedente resta.
func TestConfigUpdateCodexHookWaitArrivaAlleRichieste(t *testing.T) {
	h, id, stop := startCodex(t)
	defer stop()
	ten := 10
	h.s.SetCodexHookWait(&ten)
	time.Sleep(150 * time.Millisecond) // il config.update non ha risposta: si lascia arrivare
	type res struct {
		code int
		out  string
	}
	got := make(chan res, 1)
	before := time.Now()
	go func() {
		code, out := h.hookAs(context.Background(), "codex", "PermissionRequest", "%7", codexBashInput)
		got <- res{code, out}
	}()
	eventually(t, "request.context", func() bool { return len(h.s.Contexts(id)) == 1 })
	ctx := h.s.Contexts(id)[0]
	dl, err := time.Parse(time.RFC3339Nano, ctx.Deadline)
	if err != nil || dl.Before(before.Add(8*time.Second)) || dl.After(before.Add(12*time.Second)) {
		t.Fatalf("deadline %q non è adesso + 10 s", ctx.Deadline)
	}
	for _, bad := range []int{9, 601} {
		rid, err := h.s.SendControl(id, protocol.TypeConfigUpdate, protocol.ConfigUpdate{Config: protocol.HostConfig{
			DefaultIdleThresholdSeconds: 300, SessionIdleThresholds: map[string]int{}, MaxChannels: 12, CodexHookWaitSeconds: &bad}})
		if err != nil {
			t.Fatal(err)
		}
		eventually(t, "error al config.update", func() bool { _, ok := h.s.Reply(id, rid); return ok })
		reply, _ := h.s.Reply(id, rid)
		var e protocol.ErrorBody
		_ = json.Unmarshal(reply.Body, &e)
		if reply.Type != protocol.TypeError || e.Code != protocol.CodeMessageInvalid || !strings.Contains(e.Message, "codexHookWaitSeconds") {
			t.Fatalf("%d: %s %+v", bad, reply.Type, e)
		}
	}
	// Risposta dalla card: la richiesta è ancora viva (10 s) e l'attesa è rimasta quella valida.
	rid, _ := h.s.SendControl(id, protocol.TypeRequestRespond, protocol.RequestRespond{RequestID: ctx.RequestID, Answer: protocol.AnswerApprove})
	eventually(t, "esito", func() bool { _, ok := h.s.Reply(id, rid); return ok })
	select {
	case r := <-got:
		if !strings.Contains(r.out, `"behavior":"allow"`) {
			t.Fatalf("hook: %+v", r)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("l'hook non è uscito")
	}
	// Welcome porta lo stesso valore: dopo una riconnessione l'attesa resta 10 s (hostConfig del banco).
	h.s.Drop(id)
	eventually(t, "secondo hello", func() bool { return h.s.Connects() >= 2 })
	eventually(t, "socket degli hook", func() bool { _, err := os.Stat(hookSocket(h.stateDir)); return err == nil })
	before = time.Now()
	go func() {
		code, out := h.hookAs(context.Background(), "codex", "PermissionRequest", "%7", codexBashInput)
		got <- res{code, out}
	}()
	eventually(t, "request.context dopo welcome", func() bool { return len(h.s.Contexts(id)) >= 2 })
	cs := h.s.Contexts(id)
	dl, _ = time.Parse(time.RFC3339Nano, cs[len(cs)-1].Deadline)
	if dl.Before(before.Add(8*time.Second)) || dl.After(before.Add(12*time.Second)) {
		t.Fatalf("deadline dopo welcome %q non è adesso + 10 s", cs[len(cs)-1].Deadline)
	}
}
