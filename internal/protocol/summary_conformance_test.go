// Test di corrispondenza alla specifica (regola #26, asse B). Contratto verificato: ADR 0410 A7
// (decisioni 1, 2, 3, 4 e vincolo F4.4), spec monsterterminal-saas.md §1.6 (hello.capabilities,
// welcome.summary), §1.8 «Testo con consenso» (riga agent.summary, permissionMode), §1.21 «Modalità dei
// permessi», schemi 0.14.0 letti DAVVERO da schemas/0.14.0 (il repo non ha una libreria JSON-Schema:
// la conformità si prova per enumerazione di proprietà, enum e massimi, come opencode/conformance_test.go).
//   - l'oggetto agent.summary è CHIUSO: session, agent, kind, items, text, source, truncated e nient'altro;
//     nessuna proprietà somiglia a output, buffer, capture, transcript, prompt (F4.4);
//   - gli enum di kind, source, status e i massimi (50, 200, 2000) sono quelli delle costanti Go;
//   - permissionMode in agent.state ha l'insieme chiuso di PermissionModes, nello stesso ordine;
//   - la capacità summary è nell'enum di hello.capabilities; welcome.summary è un booleano facoltativo;
//   - SchemaVersion è la cartella 0.14.0 che porta questi schemi.
package protocol

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func leggiSchema(t *testing.T, rel string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "schemas", SchemaVersion, rel))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func enumDi(t *testing.T, m map[string]any) []string {
	t.Helper()
	raw, ok := m["enum"].([]any)
	if !ok {
		t.Fatalf("enum mancante in %v", m)
	}
	var out []string
	for _, v := range raw {
		out = append(out, v.(string))
	}
	return out
}

func campiJSON(v any) []string {
	var out []string
	rt := reflect.TypeOf(v)
	for i := 0; i < rt.NumField(); i++ {
		tag := rt.Field(i).Tag.Get("json")
		out = append(out, strings.Split(tag, ",")[0])
	}
	return out
}

// A7 decisione 2 e F4.4: oggetto chiuso, proprietà e massimi uguali fra schema e codice.
func TestCorrispondenzaAgentSummaryConLoSchema(t *testing.T) {
	if SchemaVersion != "0.14.0" {
		t.Fatalf("SchemaVersion %q: agent.summary è degli schemi 0.14.0", SchemaVersion)
	}
	sch := leggiSchema(t, filepath.Join("events", "agent.summary.json"))
	if sch["additionalProperties"] != false {
		t.Fatal("agent.summary deve essere un oggetto chiuso")
	}
	props := sch["properties"].(map[string]any)
	var names []string
	for k := range props {
		names = append(names, k)
	}
	want := []string{"session", "agent", "kind", "items", "text", "source", "truncated"}
	if len(names) != len(want) {
		t.Fatalf("proprietà dello schema %v, attese %v", names, want)
	}
	for _, w := range want {
		if _, ok := props[w]; !ok {
			t.Fatalf("manca %q nello schema", w)
		}
	}
	got := campiJSON(AgentSummary{})
	// reason viene dagli schemi 0.15.0 (ADR 0410 A9) ed è l'ultimo campo dello struct: qui si confrontano
	// gli schemi dichiarati (0.14.0), che non lo conoscono; la corrispondenza con la 0.15.0 sta in
	// schemas_0150_test.go. omitempty: un resoconto senza reason serializza come in 0.14.0.
	if len(got) == 0 || got[len(got)-1] != "reason" {
		t.Fatalf("campi dello struct Go %v: atteso reason in coda (schemi 0.15.0)", got)
	}
	got = got[:len(got)-1]
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("campi dello struct Go %v, attesi %v (stesso ordine dello schema)", got, want)
	}
	for _, vietato := range []string{"output", "buffer", "capture", "transcript", "prompt", "command"} {
		for k := range props {
			if strings.Contains(strings.ToLower(k), vietato) {
				t.Fatalf("proprietà %q: lo schema non ha posto per %s (F4.4)", k, vietato)
			}
		}
		for _, k := range got {
			if strings.Contains(strings.ToLower(k), vietato) {
				t.Fatalf("campo Go %q: F4.4", k)
			}
		}
	}
	req := sch["required"].([]any)
	if len(req) != 5 {
		t.Fatalf("required %v", req)
	}
	for _, r := range []string{"session", "agent", "kind", "source", "truncated"} {
		found := false
		for _, x := range req {
			if x == r {
				found = true
			}
		}
		if !found {
			t.Fatalf("%q deve essere obbligatorio", r)
		}
	}
	if got := enumDi(t, props["kind"].(map[string]any)); !reflect.DeepEqual(got, SummaryKinds) {
		t.Fatalf("kind %v ≠ %v", got, SummaryKinds)
	}
	if got := enumDi(t, props["source"].(map[string]any)); !reflect.DeepEqual(got, SummarySources) {
		t.Fatalf("source %v ≠ %v", got, SummarySources)
	}
	items := props["items"].(map[string]any)
	if items["maxItems"].(float64) != MaxSummaryItems {
		t.Fatalf("maxItems %v ≠ %d", items["maxItems"], MaxSummaryItems)
	}
	item := items["items"].(map[string]any)
	if item["additionalProperties"] != false {
		t.Fatal("la voce deve essere un oggetto chiuso")
	}
	ip := item["properties"].(map[string]any)
	if len(ip) != 2 || !reflect.DeepEqual(campiJSON(SummaryItem{}), []string{"title", "status"}) {
		t.Fatalf("voce: %v", ip)
	}
	title := ip["title"].(map[string]any)
	if title["minLength"].(float64) != 1 || title["maxLength"].(float64) != MaxSummaryTitleRunes {
		t.Fatalf("title %v", title)
	}
	if got := enumDi(t, ip["status"].(map[string]any)); !reflect.DeepEqual(got, ItemStatuses) {
		t.Fatalf("status %v ≠ %v", got, ItemStatuses)
	}
	text := props["text"].(map[string]any)
	if text["minLength"].(float64) != 1 || text["maxLength"].(float64) != MaxSummaryTextRunes {
		t.Fatalf("text %v", text)
	}
	if props["truncated"].(map[string]any)["type"] != "boolean" {
		t.Fatal("truncated deve essere booleano")
	}
	// Il kind di event.json elenca agent.summary.
	ev := leggiSchema(t, filepath.Join("messages", "connector-to-backend", "event.json"))
	kinds := enumDi(t, ev["properties"].(map[string]any)["body"].(map[string]any)["properties"].(map[string]any)["kind"].(map[string]any))
	found := false
	for _, k := range kinds {
		if k == KindAgentSummary {
			found = true
		}
	}
	if !found {
		t.Fatalf("event.kind %v senza %s", kinds, KindAgentSummary)
	}
}

// Ogni combinazione valida di FitSummary rispetta l'allOf dello schema (text↔last-message, items↔tasks/plan).
func TestCorrispondenzaAllOfTextItems(t *testing.T) {
	for _, k := range SummaryKinds {
		s := FitSummary(AgentSummary{Session: "s", Agent: AgentClaude, Kind: k, Text: "t", Items: []SummaryItem{{Title: "x", Status: ItemPending}}, Source: SummarySourceHook})
		if err := s.Validate(); err != nil {
			t.Fatalf("%s: %v", k, err)
		}
		if k == SummaryLastMessage && (s.Items != nil || s.Text == "") {
			t.Fatalf("%s: %+v", k, s)
		}
		if k != SummaryLastMessage && (s.Items == nil || s.Text != "") {
			t.Fatalf("%s: %+v", k, s)
		}
	}
}

// A7 decisione 3, §1.21 «Modalità dei permessi»: insieme chiuso, stesso ordine, facoltativo.
func TestCorrispondenzaPermissionModeConLoSchema(t *testing.T) {
	sch := leggiSchema(t, filepath.Join("events", "agent.state.json"))
	props := sch["properties"].(map[string]any)
	if got := enumDi(t, props["permissionMode"].(map[string]any)); !reflect.DeepEqual(got, PermissionModes) {
		t.Fatalf("permissionMode %v ≠ %v", got, PermissionModes)
	}
	for _, r := range sch["required"].([]any) {
		if r == "permissionMode" {
			t.Fatal("permissionMode deve essere facoltativo")
		}
	}
	if got := campiJSON(AgentState{}); got[len(got)-1] != "permissionMode" {
		t.Fatalf("AgentState senza permissionMode: %v", got)
	}
	if NormalizePermissionMode("manual") != ModeDefault {
		t.Fatal("manual non è un valore del protocollo: va normalizzato a default")
	}
	raw, _ := json.Marshal(AgentState{Session: "s", Agent: AgentGeneric, State: StateWaiting, Source: SourceIdle})
	if strings.Contains(string(raw), "permissionMode") {
		t.Fatalf("il livello generico non manda permissionMode: %s", raw)
	}
}

// A7 decisione 4, §1.6, §1.11: capacità summary in hello, summary booleano facoltativo nel welcome.
func TestCorrispondenzaHelloEWelcomeSummary(t *testing.T) {
	hello := leggiSchema(t, filepath.Join("messages", "connector-to-backend", "hello.json"))
	caps := hello["properties"].(map[string]any)["body"].(map[string]any)["properties"].(map[string]any)["capabilities"].(map[string]any)
	found := false
	for _, c := range enumDi(t, caps["items"].(map[string]any)) {
		if c == CapabilitySummary {
			found = true
		}
	}
	if !found {
		t.Fatalf("hello.capabilities senza %q", CapabilitySummary)
	}
	welcome := leggiSchema(t, filepath.Join("messages", "backend-to-connector", "welcome.json"))
	body := welcome["properties"].(map[string]any)["body"].(map[string]any)
	sum, ok := body["properties"].(map[string]any)["summary"].(map[string]any)
	if !ok || sum["type"] != "boolean" {
		t.Fatalf("welcome.summary %v", sum)
	}
	for _, r := range body["required"].([]any) {
		if r == "summary" {
			t.Fatal("welcome.summary deve essere facoltativo (il backend di oggi non lo manda)")
		}
	}
	raw, _ := json.Marshal(Welcome{})
	if strings.Contains(string(raw), "summary") {
		t.Fatalf("welcome senza consenso non serializza summary: %s", raw)
	}
}
