// Resoconto intelligente dal comando hook al backend (ADR 0410 A7, spec §1.8 «Testo con consenso»,
// §1.11, §1.21 emendata l'8/12 (A7), §2.17; piano L1 dell'8/12/2026). Sequenza reale in-process
// (stampo di codex_cmd_test.go): `cmdHook` vero, Tracker e Summaries veri dietro il socket, fakeserver
// vero con welcome.summary. Gli stdin sono i PAYLOAD REGISTRATI dalla documentazione ufficiale degli
// hook di Claude Code letta l'8/12/2026 (code.claude.com/docs/en/hooks: sezioni Stop, TaskCreated,
// TaskCompleted, UserPromptSubmit), campo per campo; il confronto con i payload veri 2.1.33x è del
// collaudo L4 su srv2062366 (D11).
//
// Asse B (regola #26): decisione 1 (consenso doppio: capacità `summary` solo con summary=yes, eventi
// solo con welcome.summary), 3 (permissionMode in agent.state, manual → default), 5 (il prompt non
// viaggia mai), 8 (senza consenso nessun evento); D4 (hooks install aggiunge gli hook dei compiti).
package main

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/monsterterminal/connector/internal/agents"
	"github.com/monsterterminal/connector/internal/protocol"
)

const (
	marcatorePrompt = "MARCATORE-PROMPT-4b2e"
	marcatoreEsito  = "MARCATORE-ESITO-8d1f"
	// Payload dalla doc dell'8/12/2026 (Stop: stop_hook_active, last_assistant_message, background_tasks,
	// session_crons; TaskCreated SENZA permission_mode; TaskCompleted con permission_mode).
	docUserPromptSubmit = `{"session_id":"abc123","transcript_path":"/home/u/.claude/projects/x/00893aaf-19fa-41d2-8238-13269b9b3ca0.jsonl","cwd":"/home/u/prj","permission_mode":"manual","hook_event_name":"UserPromptSubmit","prompt":"` + marcatorePrompt + `"}`
	docTaskCreated      = `{"session_id":"abc123","transcript_path":"/home/u/.claude/projects/x/00893aaf-19fa-41d2-8238-13269b9b3ca0.jsonl","cwd":"/home/u/prj","hook_event_name":"TaskCreated","task_id":"1","task_subject":"Implement user authentication","task_description":"Add login and signup endpoints","teammate_name":"implementer","team_name":"session-a1b2c3d4"}`
	docPostToolUse      = `{"session_id":"abc123","transcript_path":"/home/u/.claude/projects/x/00893aaf.jsonl","cwd":"/home/u/prj","permission_mode":"default","hook_event_name":"PostToolUse","tool_name":"Bash","tool_input":{"command":"npm test"},"tool_response":{"stdout":"ok"}}`
	docTaskCompleted    = `{"session_id":"abc123","transcript_path":"/home/u/.claude/projects/x/00893aaf-19fa-41d2-8238-13269b9b3ca0.jsonl","cwd":"/home/u/prj","permission_mode":"default","hook_event_name":"TaskCompleted","task_id":"1","task_subject":"Implement user authentication","task_description":"Add login and signup endpoints","teammate_name":"implementer","team_name":"session-a1b2c3d4"}`
	docStop             = `{"session_id":"abc123","transcript_path":"/home/u/.claude/projects/x/00893aaf-19fa-41d2-8238-13269b9b3ca0.jsonl","cwd":"/home/u/prj","permission_mode":"default","hook_event_name":"Stop","stop_hook_active":false,"last_assistant_message":"` + marcatoreEsito + ` I've completed the refactoring. Here's a summary...","background_tasks":[{"id":"task-001","type":"shell","status":"running","description":"tail logs","command":"tail -f /var/log/syslog"}],"session_crons":[]}`
	docSessionEnd       = `{"session_id":"abc123","transcript_path":"/home/u/.claude/projects/x/00893aaf.jsonl","cwd":"/home/u/prj","permission_mode":"default","hook_event_name":"SessionEnd","reason":"exit"}`
)

// startResoconto prepara un host con Claude Code e gli hook installati, il file dell'host con
// summary=<host> e il fakeserver con welcome.summary=<space>; restituisce harness, hostId e lo stop.
func startResoconto(t *testing.T, host, space bool) (*harness, string, func()) {
	t.Helper()
	h := newHarness(t)
	conClaude(t, h, true)
	h.panes = map[string]string{"%3": "lavoro"}
	h.env["TMUX_PANE"] = "%3"
	if code := h.hooks(t, "install", "-yes"); code != exitOK {
		t.Fatalf("hooks install: %d %s", code, h.stderr.String())
	}
	conf := "auto_update=yes\ncatalog_install=yes\nsummary=no\n"
	if host {
		conf = "auto_update=yes\ncatalog_install=yes\nsummary=yes\n"
	}
	if err := os.MkdirAll(h.dir+"/etc", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.confFile, []byte(conf), 0o644); err != nil {
		t.Fatal(err)
	}
	h.s.SetSummary(space)
	h.s.AddInstallToken(installTok, time.Hour)
	h.env["MONSTERTERMINAL_INSTALL_TOKEN"] = installTok
	if code := h.register(t); code != exitOK {
		t.Fatalf("register: %d %s", code, h.stderr.String())
	}
	id := hostIDFromStdout(t, h.stdout.String())
	done, stop := h.start(t)
	hl := waitHello(t, h.s)
	hasSummary := false
	for _, c := range hl.Capabilities {
		if c == protocol.CapabilitySummary {
			hasSummary = true
		}
	}
	if hasSummary != host {
		t.Fatalf("capacità summary %v con summary=%v nel file: %v", hasSummary, host, hl.Capabilities)
	}
	if hl.Capabilities[0] != "hooks" || hl.Capabilities[len(hl.Capabilities)-1] != "auto-update" {
		t.Fatalf("ordine delle capacità: %v", hl.Capabilities)
	}
	eventually(t, "socket degli hook", func() bool { _, err := os.Stat(hookSocket(h.stateDir)); return err == nil })
	return h, id, func() { stop(); waitExit(t, done) }
}

func nessunMarcatore(t *testing.T, h *harness, id string, marcatori ...string) {
	t.Helper()
	for _, ev := range h.s.Events(id) {
		for _, m := range marcatori {
			if strings.Contains(string(ev.Data), m) {
				t.Fatalf("%q in un evento %s: %s", m, ev.Kind, ev.Data)
			}
		}
	}
}

// Consenso doppio: UserPromptSubmit → TaskCreated → PostToolUse → TaskCompleted → Stop. Arrivano gli
// agent.state di sempre (con permissionMode, manual → default) e TRE agent.summary: tasks/pending
// subito, last-message subito (altro kind), tasks/completed alla fine della finestra di 2 s; il
// prompt non compare in alcun evento; SessionEnd cancella la lista e il compito dopo riparte da zero.
func TestResocontoFinoAlBackendConConsensoDoppio(t *testing.T) {
	h, id, stop := startResoconto(t, true, true)
	defer stop()
	for _, step := range []struct{ event, stdin string }{
		{"UserPromptSubmit", docUserPromptSubmit}, {"TaskCreated", docTaskCreated}, {"PostToolUse", docPostToolUse},
		{"TaskCompleted", docTaskCompleted}, {"Stop", docStop},
	} {
		if code, out := h.hook(step.event, "%3", step.stdin); code != exitOK || out != "" {
			t.Fatalf("%s: %d %q", step.event, code, out)
		}
	}
	eventually(t, "tasks e last-message subito", func() bool { return len(h.s.Summaries(id)) >= 2 })
	got := h.s.Summaries(id)
	if got[0].Kind != protocol.SummaryTasks || got[0].Agent != protocol.AgentClaude || got[0].Source != protocol.SummarySourceHook ||
		len(got[0].Items) != 1 || got[0].Items[0] != (protocol.SummaryItem{Title: "Implement user authentication", Status: protocol.ItemPending}) || got[0].Truncated {
		t.Fatalf("tasks %+v", got[0])
	}
	if got[1].Kind != protocol.SummaryLastMessage || !strings.HasPrefix(got[1].Text, marcatoreEsito) || got[1].Items != nil || got[1].Session != "lavoro" {
		t.Fatalf("last-message %+v", got[1])
	}
	eventually(t, "tasks/completed dopo la finestra", func() bool { return len(h.s.Summaries(id)) >= 3 })
	got = h.s.Summaries(id)
	if len(got) != 3 || got[2].Kind != protocol.SummaryTasks || len(got[2].Items) != 1 || got[2].Items[0].Status != protocol.ItemCompleted {
		t.Fatalf("completato %+v", got)
	}
	// Gli stati di sempre, con la modalità (manual → default), tutti di claude-code.
	eventually(t, "ha-finito", func() bool {
		st := statiDi(h, id, protocol.AgentClaude)
		return len(st) >= 2 && st[len(st)-1].State == protocol.StateFinished
	})
	// lavora (UserPromptSubmit; PostToolUse non cambia nulla), ha-finito (Stop): due transizioni.
	if st := statiDi(h, id, protocol.AgentClaude); len(st) != 2 || st[0].State != protocol.StateWorking {
		t.Fatalf("stati %+v", st)
	}
	for _, st := range statiDi(h, id, protocol.AgentClaude) {
		if st.PermissionMode != protocol.ModeDefault {
			t.Fatalf("permissionMode %q in %+v", st.PermissionMode, st)
		}
	}
	nessunMarcatore(t, h, id, marcatorePrompt)
	if strings.Contains(h.stderr.String(), marcatorePrompt) || strings.Contains(h.stderr.String(), marcatoreEsito) {
		t.Fatal("testo nel log del connettore")
	}
	// Ogni agent.summary rispetta lo schema (chiavi ammesse, allOf) e il tetto.
	for _, ev := range h.s.Events(id) {
		if ev.Kind != protocol.KindAgentSummary {
			continue
		}
		var m map[string]any
		_ = json.Unmarshal(ev.Data, &m)
		for k := range m {
			switch k {
			case "session", "agent", "kind", "items", "text", "source", "truncated":
			default:
				t.Fatalf("campo %q fuori dallo schema: %s", k, ev.Data)
			}
		}
		if len(ev.Data) > protocol.MaxEventDataBytes {
			t.Fatalf("data di %d byte", len(ev.Data))
		}
	}
	// SessionEnd cancella la lista: il compito successivo riparte da una voce.
	if code, _ := h.hook("SessionEnd", "%3", docSessionEnd); code != exitOK {
		t.Fatal(code)
	}
	time.Sleep(50 * time.Millisecond)
	if code, _ := h.hook("TaskCreated", "%3", strings.ReplaceAll(docTaskCreated, `"task_id":"1"`, `"task_id":"7"`)); code != exitOK {
		t.Fatal(code)
	}
	eventually(t, "lista nuova", func() bool { return len(h.s.Summaries(id)) >= 4 })
	if last := h.s.Summaries(id)[3]; len(last.Items) != 1 || last.Items[0].Status != protocol.ItemPending {
		t.Fatalf("dopo SessionEnd: %+v", last)
	}
	// Il segnalibro avanza anche sugli agent.summary: nessun buco nei seq.
	evs := h.s.Events(id)
	for i := 1; i < len(evs); i++ {
		if evs[i].Seq != evs[i-1].Seq+1 {
			t.Fatalf("seq %d dopo %d", evs[i].Seq, evs[i-1].Seq)
		}
	}
}

// Senza consenso: (a) summary=no nel file → hello SENZA la capacità e nessun agent.summary anche con lo
// spazio consenziente; (b) summary=yes ma welcome senza summary → capacità sì, eventi no. In entrambi
// i casi il testo non arriva al backend, il log dice il motivo UNA volta per sessione, gli stati arrivano.
func TestResocontoSpentoSenzaConsenso(t *testing.T) {
	for _, c := range []struct {
		name        string
		host, space bool
		why         string
	}{
		{"summary=no nel file dell'host", false, true, "resoconto spento: summary=no nel file dell'host"},
		{"welcome senza summary", true, false, "resoconto spento: lo spazio di lavoro non ha acceso l'interruttore Resoconto"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, id, stop := startResoconto(t, c.host, c.space)
			defer stop()
			for _, step := range []struct{ event, stdin string }{
				{"UserPromptSubmit", docUserPromptSubmit}, {"TaskCreated", docTaskCreated}, {"Stop", docStop}, {"Stop", docStop},
			} {
				if code, out := h.hook(step.event, "%3", step.stdin); code != exitOK || out != "" {
					t.Fatalf("%s: %d %q", step.event, code, out)
				}
			}
			eventually(t, "ha-finito", func() bool {
				st := statiDi(h, id, protocol.AgentClaude)
				return len(st) == 2 && st[1].State == protocol.StateFinished
			})
			time.Sleep(200 * time.Millisecond)
			if n := len(h.s.Summaries(id)); n != 0 {
				t.Fatalf("%d agent.summary senza consenso", n)
			}
			nessunMarcatore(t, h, id, marcatorePrompt, marcatoreEsito)
			if n := strings.Count(h.stderr.String(), c.why); n != 1 {
				t.Fatalf("log «spento» %d volte:\n%s", n, h.stderr.String())
			}
			if strings.Contains(h.stderr.String(), marcatoreEsito) {
				t.Fatal("testo nel log")
			}
		})
	}
}

// Consenso dello spazio da vivo, nelle due direzioni (schemi 0.15.0, ADR 0410 A9 punto 5, §2.17): l'host ha
// summary=yes, il welcome dice spento. space.summary true accende senza ricollegarsi (log «Resoconto
// acceso», lo Stop arriva come agent.summary); space.summary false spegne (log «spento dallo spazio»,
// TaskCreated non produce nulla). L'assenza di risposta a space.summary la prova il trasporto
// (transport/space_summary_test.go).
func TestResocontoAccesoDaVivoNelleDueDirezioni(t *testing.T) {
	h, id, stop := startResoconto(t, true, false)
	defer stop()
	waitLog := func(what string) {
		t.Helper()
		eventually(t, what, func() bool { return strings.Contains(h.stderr.String(), what) })
	}
	if n := h.s.PushSpaceSummary(true); n != 1 {
		t.Fatalf("space.summary mandato a %d host, atteso 1", n)
	}
	waitLog("Resoconto acceso")
	if code, out := h.hook("Stop", "%3", docStop); code != exitOK || out != "" {
		t.Fatalf("Stop: %d %q", code, out)
	}
	eventually(t, "agent.summary dopo l'accensione da vivo", func() bool { return len(h.s.Summaries(id)) == 1 })
	if got := h.s.Summaries(id)[0]; got.Kind != protocol.SummaryLastMessage || !strings.HasPrefix(got.Text, marcatoreEsito) {
		t.Fatalf("resoconto %+v", got)
	}

	if n := h.s.PushSpaceSummary(false); n != 1 {
		t.Fatalf("space.summary mandato a %d host, atteso 1", n)
	}
	waitLog("Resoconto spento dallo spazio di lavoro")
	for _, step := range []struct{ event, stdin string }{
		{"TaskCreated", docTaskCreated}, {"UserPromptSubmit", docUserPromptSubmit},
	} {
		if code, out := h.hook(step.event, "%3", step.stdin); code != exitOK || out != "" {
			t.Fatalf("%s: %d %q", step.event, code, out)
		}
	}
	eventually(t, "lavora dopo lo spegnimento", func() bool {
		st := statiDi(h, id, protocol.AgentClaude)
		return len(st) > 0 && st[len(st)-1].State == protocol.StateWorking
	})
	time.Sleep(200 * time.Millisecond)
	if n := len(h.s.Summaries(id)); n != 1 {
		t.Fatalf("%d agent.summary dopo lo spegnimento da vivo, atteso ancora 1", n)
	}
}

// D4: hooks install su un file della 0.10.0 (i sette di base) aggiunge solo i due hook dei compiti e lo
// dice; prima non diceva «già attive»; dopo sì. Il file di Codex non prende eventi dei compiti.
func TestHooksInstallAggiungeGliHookDeiCompiti(t *testing.T) {
	h := newHarness(t)
	settings := conClaude(t, h, true)
	bin := "/usr/local/bin/monsterterminal-connector"
	hm := map[string]any{}
	for _, ev := range agents.HookEvents[:7] {
		cmd, _ := agents.HookCommand(bin, h.stateDir, ev)
		hm[ev] = []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": cmd, "timeout": agents.HookTimeout(ev)}}}}
	}
	raw, _ := json.Marshal(map[string]any{"hooks": hm, "permissions": map[string]any{"defaultMode": "default"}})
	if err := os.MkdirAll(settings[:strings.LastIndex(settings, "/")], 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if !agents.Installed(settings) || agents.SummaryHooksInstalled(settings) {
		t.Fatal("precondizione: sette di base, niente compiti")
	}
	if code := h.hooks(t, "install", "-yes"); code != exitOK {
		t.Fatalf("install: %d %s", code, h.stderr.String())
	}
	out := h.stdout.String()
	if strings.Contains(out, "già attive") || !strings.Contains(out, summaryHooksAdded) || !strings.Contains(out, "Notifiche di Claude Code attivate") {
		t.Fatalf("stdout: %q", out)
	}
	if !agents.SummaryHooksInstalled(settings) {
		t.Fatal("hook dei compiti non installati")
	}
	h.stdout.mu.Lock()
	h.stdout.b.Reset()
	h.stdout.mu.Unlock()
	if code := h.hooks(t, "install", "-yes"); code != exitOK || !strings.Contains(h.stdout.String(), "già attive") || strings.Contains(h.stdout.String(), summaryHooksAdded) {
		t.Fatalf("seconda install: %d %q", code, h.stdout.String())
	}
	// Un comando hook per TaskCreated fuori da tmux o senza connettore esce 0 e muto.
	h.env["TMUX_PANE"] = ""
	a := h.app()
	a.stdin = strings.NewReader(docTaskCreated)
	out2 := &syncBuf{}
	a.stdout = out2
	if code := a.run(context.Background(), []string{"hook", "-state-dir", h.stateDir, "TaskCreated"}); code != exitOK || out2.String() != "" {
		t.Fatalf("fuori da tmux: %d %q", code, out2.String())
	}
	h.panes = map[string]string{"%3": "lavoro"}
	if code, out := h.hook("TaskCompleted", "%3", docTaskCompleted); code != exitOK || out != "" {
		t.Fatalf("senza connettore: %d %q", code, out)
	}
}

// [#26 asse B] ADR 0410 A9 punto 6 (§1.21): senza -compiti hooks install non tocca il blocco env e dice
// come accendere i compiti; con -compiti scrive CLAUDE_CODE_ENABLE_TODO_TOOLS=true con la copia di
// sicurezza, lascia le altre chiavi, e la seconda volta dice «già accesi». Opt-in: mai senza il flag.
func TestHooksInstallCompiti(t *testing.T) {
	h := newHarness(t)
	settings := conClaude(t, h, true)
	user := `{"model":"opus","env":{"FOO":"bar"}}`
	if err := os.MkdirAll(settings[:strings.LastIndex(settings, "/")], 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte(user), 0o600); err != nil {
		t.Fatal(err)
	}
	reset := func() {
		h.stdout.mu.Lock()
		h.stdout.b.Reset()
		h.stdout.mu.Unlock()
	}
	// Senza flag: hook installati, env intatto, la riga che spiega il caso.
	if code := h.hooks(t, "install", "-yes"); code != exitOK {
		t.Fatalf("install: %d %s", code, h.stderr.String())
	}
	if !strings.Contains(h.stdout.String(), todoToolsHint) || agents.TodoToolsEnabled(settings) {
		t.Fatalf("senza -compiti: %q", h.stdout.String())
	}
	var m map[string]any
	raw, _ := os.ReadFile(settings)
	_ = json.Unmarshal(raw, &m)
	if env := m["env"].(map[string]any); len(env) != 1 || env["FOO"] != "bar" {
		t.Fatalf("env toccato senza -compiti: %v", env)
	}
	if todoToolsHint != "Coi modelli Claude 5 Claude Code tiene spenti gli strumenti dei compiti (TaskCreated/TaskCompleted non scattano, il riquadro «Compiti» resta vuoto). Per accenderli: monsterterminal-connector hooks install -compiti" {
		t.Fatal("riga dei compiti cambiata")
	}
	// Con -compiti sugli hook già attivi: scrive, copia, altre chiavi intatte.
	reset()
	if code := h.hooks(t, "install", "-yes", "-compiti"); code != exitOK {
		t.Fatalf("install -compiti: %d %s", code, h.stderr.String())
	}
	out := h.stdout.String()
	if !strings.Contains(out, "già attive") || !strings.Contains(out, "Compiti accesi: CLAUDE_CODE_ENABLE_TODO_TOOLS=true nel blocco env di "+settings+" (copia di prima: ") || strings.Contains(out, todoToolsHint) {
		t.Fatalf("stdout: %q", out)
	}
	if !agents.TodoToolsEnabled(settings) {
		t.Fatal("variabile non scritta")
	}
	m = nil
	raw, _ = os.ReadFile(settings)
	_ = json.Unmarshal(raw, &m)
	if env := m["env"].(map[string]any); env["FOO"] != "bar" || m["model"] != "opus" || !agents.Installed(settings) {
		t.Fatalf("file dopo: %s", raw)
	}
	backup := out[strings.Index(out, "(copia di prima: ")+len("(copia di prima: "):]
	backup = backup[:strings.Index(backup, ")")]
	// La copia è il file di prima: senza la variabile (se install e -compiti cadono nello stesso secondo
	// è quella del file dell'utente, presa dalla prima scrittura, e resta quella).
	if b, err := os.ReadFile(backup); err != nil || !strings.Contains(string(b), `"FOO"`) || strings.Contains(string(b), agents.TodoToolsEnv) {
		t.Fatalf("copia di sicurezza %s: %s %v", backup, b, err)
	}
	// Seconda volta: già accesi, nessuna scrittura; e senza flag nessuna riga sui compiti.
	reset()
	if code := h.hooks(t, "install", "-yes", "-compiti"); code != exitOK || !strings.Contains(h.stdout.String(), "Compiti già accesi") {
		t.Fatalf("seconda volta: %d %q", code, h.stdout.String())
	}
	reset()
	if code := h.hooks(t, "install", "-yes"); code != exitOK || strings.Contains(h.stdout.String(), todoToolsHint) {
		t.Fatalf("accesi, senza flag: %d %q", code, h.stdout.String())
	}
	// -compiti vale solo con install di Claude Code.
	if code := h.hooks(t, "remove", "-compiti"); code != exitError {
		t.Fatalf("remove -compiti: %d", code)
	}
	if code := h.hooks(t, "install", "-agent", "codex", "-compiti"); code != exitError {
		t.Fatalf("codex -compiti: %d", code)
	}
	if !agents.Installed(settings) || !agents.TodoToolsEnabled(settings) {
		t.Fatal("un -compiti rifiutato ha toccato il file")
	}
}

// summaryMaterial: Stop → testo tagliato a 2000 rune con l'avviso; TaskCreated/TaskCompleted → titolo a
// 200 rune, stato; Codex → solo il percorso del rollout; UserPromptSubmit e il resto → nulla.
func TestSummaryMaterial(t *testing.T) {
	long := strings.Repeat("é", 2500)
	hs := summaryMaterial(protocol.AgentClaude, "Stop", hookInput{LastAssistantMessage: long})
	if hs == nil || !hs.Truncated || len([]rune(hs.Text)) != 2000 {
		t.Fatalf("%+v", hs)
	}
	if hs := summaryMaterial(protocol.AgentClaude, "Stop", hookInput{}); hs != nil {
		t.Fatal("Stop senza last_assistant_message")
	}
	hs = summaryMaterial(protocol.AgentClaude, "TaskCreated", hookInput{TaskID: "1", TaskSubject: strings.Repeat("x", 250)})
	if hs == nil || hs.TaskStatus != protocol.ItemPending || len(hs.TaskSubject) != 200 || !hs.Truncated || hs.TaskID != "1" {
		t.Fatalf("%+v", hs)
	}
	if hs := summaryMaterial(protocol.AgentClaude, "TaskCompleted", hookInput{TaskID: "1", TaskSubject: "t"}); hs == nil || hs.TaskStatus != protocol.ItemCompleted {
		t.Fatalf("%+v", hs)
	}
	if hs := summaryMaterial(protocol.AgentCodex, "Stop", hookInput{TranscriptPath: "/home/u/.codex/sessions/r.jsonl", LastAssistantMessage: "x"}); hs == nil || hs.TranscriptPath == "" || hs.Text != "" {
		t.Fatalf("%+v", hs)
	}
	for _, c := range []struct{ agent, event string }{{protocol.AgentClaude, "UserPromptSubmit"}, {protocol.AgentClaude, "PostToolUse"}, {protocol.AgentCodex, "UserPromptSubmit"}, {protocol.AgentOpenCode, "Stop"}} {
		if hs := summaryMaterial(c.agent, c.event, hookInput{LastAssistantMessage: "x", TaskSubject: "y", TranscriptPath: "/z"}); hs != nil {
			t.Fatalf("%s/%s: %+v", c.agent, c.event, hs)
		}
	}
	// hookInput non ha un campo per il prompt (A7 decisione 5).
	raw, _ := json.Marshal(hookInput{})
	if strings.Contains(string(raw), "prompt") {
		t.Fatalf("hookInput: %s", raw)
	}
}
