// Test di corrispondenza alla specifica (regola #26, asse B). Contratto verificato: spec
// monsterterminal-saas.md §1.24 «Adattatore OpenCode (local-api)», ADR 0410 A5 (local-api come terzo
// tipo di adattatore di D2), piano Fase 2 del 2026-11-29 decisioni 3, 4 e 6:
//   - i messaggi delle richieste e i loro enum (schemi 0.11.0/0.12.0) NON cambiano: agent, kind,
//     source e waitingFor emessi dall'adattatore stanno negli insiemi dello schema;
//   - action = l'azione di OpenCode (≤200), detail = resources una per riga, senza resources il JSON
//     compatto di metadata; message e reason esclusi; ≤16 KiB senza spezzare una runa;
//   - approva → once, nega → reject col motivo fisso, testo → reject col testo; always mai;
//   - hello.agents[].adapter per opencode ∈ {local-api, generic}.
package opencode

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/monsterterminal/connector/internal/agents"
	"github.com/monsterterminal/connector/internal/protocol"
)

// §1.24: resa di action e detail.
func TestCorrispondenzaActionDetail(t *testing.T) {
	cases := []struct {
		name string
		req  Request
		want string
	}{
		{"shell analizzato: un comando per riga", Request{Action: "shell", Resources: []string{"git status", "git diff"}}, "git status\ngit diff"},
		{"shell non analizzabile: comando intero, reason esclusa", Request{Action: "shell", Resources: []string{"eval $X"}, Metadata: map[string]any{"reason": "dynamic"}}, "eval $X"},
		{"edit: i percorsi", Request{Action: "edit", Resources: []string{"/p/a.go", "/p/b.go"}}, "/p/a.go\n/p/b.go"},
		{"webfetch: l'URL", Request{Action: "webfetch", Resources: []string{"https://esempio.test/x"}}, "https://esempio.test/x"},
		{"senza risorse: metadata compatta", Request{Action: "question", Metadata: map[string]any{"k": "v"}}, `{"k":"v"}`},
		{"senza nulla: vuoto", Request{Action: "skill"}, ""},
	}
	for _, c := range cases {
		if got := Detail(c.req); got != c.want {
			t.Errorf("%s: %q, atteso %q", c.name, got, c.want)
		}
	}
}

// §1.24 e §2.9 punto 2: il contesto che arriva al backend rispetta i tetti dello schema, anche con
// una runa a cavallo del limite.
func TestCorrispondenzaTettiDelContesto(t *testing.T) {
	b := newBench(t, onePane)
	b.start(t)
	b.svc.setSession("ses_1", "/home/u/progetto")
	long := strings.Repeat("è", protocol.MaxRequestDetail) // 2 byte a runa: oltre il tetto
	b.svc.emit("permission.asked", Request{ID: "per_1", SessionID: "ses_1", Action: strings.Repeat("a", 300), Resources: []string{long}})
	eventually(t, "request.context", func() bool { return len(b.contexts()) == 1 })
	c := b.contexts()[0]
	if len(c.Detail) > protocol.MaxRequestDetail || !utf8.ValidString(c.Detail) || len(c.Detail) < protocol.MaxRequestDetail-1 {
		t.Fatalf("detail: %d byte, utf8 %v", len(c.Detail), utf8.ValidString(c.Detail))
	}
	if len(c.Action) != protocol.MaxRequestAction {
		t.Fatalf("action: %d byte", len(c.Action))
	}
	if strings.Contains(b.logs.String(), "èèèè") {
		t.Fatal("il contesto è nei log")
	}
}

// Schemi 0.12.0: i valori emessi stanno negli enum di agent.state e request.context; adapter nell'enum di hello.
func TestCorrispondenzaEnumDegliSchemi(t *testing.T) {
	root := filepath.Join("..", "..", "..", "schemas", "0.12.0")
	var state struct {
		Properties struct {
			Source struct {
				Enum []string `json:"enum"`
			} `json:"source"`
			WaitingFor struct {
				Enum []string `json:"enum"`
			} `json:"waitingFor"`
		} `json:"properties"`
	}
	readJSON(t, filepath.Join(root, "events", "agent.state.json"), &state)
	if !contains(state.Properties.Source.Enum, protocol.SourceHook) || !contains(state.Properties.WaitingFor.Enum, protocol.WaitPermission) {
		t.Fatalf("enum di agent.state: %+v", state.Properties)
	}
	var common struct {
		Defs struct {
			AgentID struct {
				Pattern string `json:"pattern"`
			} `json:"agentId"`
		} `json:"$defs"`
	}
	readJSON(t, filepath.Join(root, "common.json"), &common)
	if common.Defs.AgentID.Pattern == "" || !protocol.IsSessionName(agentID) /* stesso alfabeto [a-z0-9-] */ {
		t.Fatalf("agentId %q fuori dal pattern %q", agentID, common.Defs.AgentID.Pattern)
	}
	var hello struct {
		Properties struct {
			Body struct {
				Properties struct {
					Agents struct {
						Items struct {
							Properties struct {
								Adapter struct {
									Enum []string `json:"enum"`
								} `json:"adapter"`
							} `json:"properties"`
						} `json:"items"`
					} `json:"agents"`
				} `json:"properties"`
			} `json:"body"`
		} `json:"properties"`
	}
	readJSON(t, filepath.Join(root, "messages", "connector-to-backend", "hello.json"), &hello)
	enum := hello.Properties.Body.Properties.Agents.Items.Properties.Adapter.Enum
	for _, k := range []string{protocol.AdapterLocalAPI, protocol.AdapterGeneric} {
		if !contains(enum, k) {
			t.Fatalf("adapter %q fuori dall'enum %v", k, enum)
		}
	}
	ad := New(Config{Home: t.TempDir()})
	if ad.AdapterKind() != protocol.AdapterGeneric {
		t.Fatal("senza servizio l'adapter è generic")
	}
}

// §1.24: la traduzione delle decisioni della card; «always» non esiste per la card.
func TestCorrispondenzaDecisioni(t *testing.T) {
	cases := []struct {
		d        agents.Decision
		decision string
		ok       bool
	}{
		{agents.Decision{Behavior: "allow"}, "once", true},
		{agents.Decision{Behavior: "deny", Message: "Negato dalla card di MonsterTerminal."}, "reject", true},
		{agents.Decision{Behavior: "deny", Message: "usa --dry-run"}, "reject", true},
		{agents.Decision{}, "", false},
		{agents.Decision{Behavior: "always"}, "", false},
	}
	for i, c := range cases {
		r, ok := replyFor(c.d)
		if ok != c.ok || r.Decision != c.decision || r.Message != c.d.Message {
			t.Errorf("caso %d: %+v %v", i, r, ok)
		}
		if r.Decision == "always" {
			t.Errorf("caso %d: always", i)
		}
	}
	raw, _ := json.Marshal(Reply{Decision: "once"})
	if string(raw) != `{"decision":"once"}` {
		t.Fatalf("body di reply: %s", raw)
	}
}

func readJSON(t *testing.T, path string, v any) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatal(err)
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
