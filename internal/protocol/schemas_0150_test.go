// Test di corrispondenza alla specifica (regola #26, asse B). Contratto verificato: ADR 0410 Amendment A9
// (2026-12-21, collaudo L4 della Fase 4) e A8 punto 3, spec monsterterminal-saas.md §2.17 (consenso dello
// spazio al Resoconto), §1.11 (configurazione dell'host). Gli schemi 0.15.0 e 0.14.0 sono letti DAVVERO dal
// repository (niente libreria JSON-Schema: si confrontano proprietà, enum e annotazioni, come in
// summary_conformance_test.go):
//   - la 0.15.0 è la 0.14.0 più UN file, messages/backend-to-connector/space.summary.json; ogni altro file
//     resta uguale salvo $id, tranne events/agent.summary.json e objects/host-config.json;
//   - ogni $id della 0.15.0 porta /0.15.0/ e nessuno /0.14.0/;
//   - space.summary ha corpo chiuso { enabled: boolean } obbligatorio, e lo struct Go lo rispecchia;
//   - agent.summary 0.15.0 ha reason (enum no-plan-tool) solo con kind plan e items vuoto, la 0.14.0 no;
//   - host-config annota default 120 per codexHookWaitSeconds (la 0.14.0 ancora 60);
//   - SchemaVersion è 0.15.0 dalla v0.12.1 del connettore, che gestisce davvero space.summary
//     (transport.handleMessage) ed emette reason no-plan-tool (agents.Summaries).
package protocol

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

const (
	s0150SpaceSummary = "messages/backend-to-connector/space.summary.json"
	s0150AgentSummary = "events/agent.summary.json"
	s0150HostConfig   = "objects/host-config.json"
)

// s0150File elenca i file di una versione degli schemi, per percorso relativo con le barre in avanti.
func s0150File(t *testing.T, version string) map[string][]byte {
	t.Helper()
	root := filepath.Join("..", "..", "schemas", version)
	out := map[string][]byte{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = raw
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) == 0 {
		t.Fatalf("nessun file in schemas/%s", version)
	}
	return out
}

func s0150JSON(t *testing.T, rel string, raw []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("%s: JSON non valido: %v", rel, err)
	}
	return m
}

func s0150Schema(t *testing.T, version, rel string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "schemas", version, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return s0150JSON(t, version+"/"+rel, raw)
}

func s0150Props(t *testing.T, m map[string]any) map[string]any {
	t.Helper()
	p, ok := m["properties"].(map[string]any)
	if !ok {
		t.Fatalf("properties mancante in %v", m)
	}
	return p
}

// (a) La 0.15.0 è la 0.14.0 più space.summary.json; (b) gli $id portano /0.15.0/. Ogni altro schema resta
// uguale alla 0.14.0 salvo $id, tranne agent.summary e host-config.
func TestSchemi0150EstendonoLa0140(t *testing.T) {
	old, cur := s0150File(t, "0.14.0"), s0150File(t, "0.15.0")
	for rel := range old {
		if _, ok := cur[rel]; !ok {
			t.Errorf("%s: c'è nella 0.14.0 e manca nella 0.15.0", rel)
		}
	}
	var extra []string
	for rel := range cur {
		if _, ok := old[rel]; !ok {
			extra = append(extra, rel)
		}
	}
	sort.Strings(extra)
	if !reflect.DeepEqual(extra, []string{s0150SpaceSummary}) {
		t.Errorf("file nuovi nella 0.15.0 %v, atteso solo %s", extra, s0150SpaceSummary)
	}

	changed := map[string]bool{s0150AgentSummary: true, s0150HostConfig: true}
	for rel, raw := range cur {
		if !strings.HasSuffix(rel, ".json") {
			continue
		}
		doc := s0150JSON(t, rel, raw)
		id, _ := doc["$id"].(string)
		if strings.Contains(id, "/0.14.0/") || !strings.Contains(id, "/0.15.0/") {
			t.Errorf("%s: $id %q, atteso sotto /0.15.0/", rel, id)
		}
		if want := "https://monsterterminal.com/schemas/connector/0.15.0/" + rel; id != want {
			t.Errorf("%s: $id %q, atteso %q", rel, id, want)
		}
		o, ok := old[rel]
		if !ok || changed[rel] {
			continue
		}
		od := s0150JSON(t, rel, o)
		delete(od, "$id")
		delete(doc, "$id")
		a, _ := json.Marshal(od)
		b, _ := json.Marshal(doc)
		if string(a) != string(b) {
			t.Errorf("%s: la 0.15.0 cambia uno schema che doveva restare uguale alla 0.14.0 (salvo $id)", rel)
		}
	}
}

// (c) A9: space.summary dal backend, busta come config.update, corpo chiuso { enabled: boolean }.
func TestSchemi0150SpaceSummary(t *testing.T) {
	sch := s0150Schema(t, "0.15.0", s0150SpaceSummary)
	if sch["additionalProperties"] != false {
		t.Error("space.summary: la busta deve essere chiusa")
	}
	props := s0150Props(t, sch)
	typ, _ := props["type"].(map[string]any)
	if typ["const"] != TypeSpaceSummary || TypeSpaceSummary != "space.summary" {
		t.Errorf("space.summary: type.const %v, atteso %q (TypeSpaceSummary)", typ["const"], TypeSpaceSummary)
	}
	var req []string
	for _, r := range sch["required"].([]any) {
		req = append(req, r.(string))
	}
	if !reflect.DeepEqual(req, []string{"type", "id", "ts", "body"}) {
		t.Errorf("space.summary: required della busta %v", req)
	}
	body, ok := props["body"].(map[string]any)
	if !ok {
		t.Fatal("space.summary: body mancante")
	}
	if body["additionalProperties"] != false {
		t.Error("space.summary: body deve essere chiuso")
	}
	if r, _ := body["required"].([]any); len(r) != 1 || r[0] != "enabled" {
		t.Errorf("space.summary: body.required %v, atteso [enabled]", body["required"])
	}
	bp := s0150Props(t, body)
	if len(bp) != 1 {
		t.Errorf("space.summary: body con %d proprietà, attesa solo enabled", len(bp))
	}
	if en, _ := bp["enabled"].(map[string]any); en["type"] != "boolean" {
		t.Errorf("space.summary: body.enabled %v, atteso booleano", bp["enabled"])
	}

	// Lo struct Go rispecchia il corpo e la decodifica rigida rifiuta campi in più.
	if got := campiJSON(SpaceSummary{}); !reflect.DeepEqual(got, []string{"enabled"}) {
		t.Errorf("SpaceSummary: campi %v, atteso [enabled]", got)
	}
	for _, enabled := range []bool{true, false} {
		raw, err := json.Marshal(SpaceSummary{Enabled: enabled})
		if err != nil {
			t.Fatal(err)
		}
		var back SpaceSummary
		if err := DecodeStrict(raw, &back); err != nil || back.Enabled != enabled {
			t.Errorf("SpaceSummary %v: andata e ritorno %s → %+v, %v", enabled, raw, back, err)
		}
		if !strings.Contains(string(raw), `"enabled":`) {
			t.Errorf("SpaceSummary %v: enabled è obbligatorio anche falso, serializzato %s", enabled, raw)
		}
	}
	var s SpaceSummary
	if err := DecodeStrict([]byte(`{"enabled":true,"extra":1}`), &s); err == nil {
		t.Error("SpaceSummary: un campo sconosciuto deve rendere il corpo non valido (§1.5)")
	}
}

// (d) A9: reason no-plan-tool in agent.summary, solo con kind plan e items vuoto; la 0.14.0 non lo ha.
func TestSchemi0150AgentSummaryReason(t *testing.T) {
	oldSch, curSch := s0150Schema(t, "0.14.0", s0150AgentSummary), s0150Schema(t, "0.15.0", s0150AgentSummary)
	if _, ok := s0150Props(t, oldSch)["reason"]; ok {
		t.Error("agent.summary 0.14.0: reason non deve esserci")
	}
	if curSch["additionalProperties"] != false {
		t.Fatal("agent.summary 0.15.0 deve restare chiuso")
	}
	props := s0150Props(t, curSch)
	var names []string
	for k := range props {
		names = append(names, k)
	}
	sort.Strings(names)
	if want := []string{"agent", "items", "kind", "reason", "session", "source", "text", "truncated"}; !reflect.DeepEqual(names, want) {
		t.Errorf("agent.summary 0.15.0: proprietà %v, attese %v (elenco chiuso, vincolo F4.4)", names, want)
	}
	if !reflect.DeepEqual(oldSch["required"], curSch["required"]) {
		t.Errorf("agent.summary: required cambiato %v → %v (reason è facoltativo)", oldSch["required"], curSch["required"])
	}
	reason, _ := props["reason"].(map[string]any)
	if reason == nil {
		t.Fatal("agent.summary 0.15.0: reason mancante")
	}
	if got := enumDi(t, reason); !reflect.DeepEqual(got, []string{"no-plan-tool"}) || !reflect.DeepEqual(got, SummaryReasons) {
		t.Errorf("agent.summary.reason: enum %v, atteso [no-plan-tool] = SummaryReasons %v", got, SummaryReasons)
	}
	// Le altre proprietà sono quelle della 0.14.0.
	for k, v := range s0150Props(t, oldSch) {
		if !reflect.DeepEqual(v, props[k]) {
			t.Errorf("agent.summary: proprietà %s cambiata dalla 0.14.0", k)
		}
	}
	// allOf: la regola della 0.14.0 intatta in testa, poi if required[reason] then kind plan e items vuoto.
	oldAll, _ := oldSch["allOf"].([]any)
	curAll, _ := curSch["allOf"].([]any)
	if len(oldAll) != 1 || len(curAll) != 2 || !reflect.DeepEqual(oldAll[0], curAll[0]) {
		t.Fatalf("agent.summary.allOf: attesa la regola della 0.14.0 più una, trovato %v", curAll)
	}
	rule := curAll[1].(map[string]any)
	cond, _ := rule["if"].(map[string]any)
	if r, _ := cond["required"].([]any); len(r) != 1 || r[0] != "reason" {
		t.Errorf("agent.summary.allOf[1].if: %v, atteso required [reason]", cond)
	}
	then, _ := rule["then"].(map[string]any)
	tp := s0150Props(t, then)
	if k, _ := tp["kind"].(map[string]any); k["const"] != SummaryPlan {
		t.Errorf("agent.summary.allOf[1].then.kind: %v, atteso const plan", tp["kind"])
	}
	if it, _ := tp["items"].(map[string]any); it["maxItems"] != float64(0) {
		t.Errorf("agent.summary.allOf[1].then.items: %v, atteso maxItems 0", tp["items"])
	}

	// Il codice rispecchia la regola: Validate e MarshalJSON.
	base := AgentSummary{Session: "s", Agent: AgentCodex, Kind: SummaryPlan, Items: []SummaryItem{}, Source: SummarySourceRollout}
	conReason := base
	conReason.Reason = SummaryReasonNoPlanTool
	if err := conReason.Validate(); err != nil {
		t.Errorf("plan vuoto con no-plan-tool: %v", err)
	}
	raw, err := json.Marshal(conReason)
	if err != nil || !strings.Contains(string(raw), `"reason":"no-plan-tool"`) || !strings.Contains(string(raw), `"items":[]`) {
		t.Errorf("plan vuoto con no-plan-tool serializzato %s (%v)", raw, err)
	}
	raw, _ = json.Marshal(base)
	if strings.Contains(string(raw), "reason") {
		t.Errorf("senza reason il data resta quello della 0.14.0: %s", raw)
	}
	cases := map[string]AgentSummary{
		"plan con voci": {Session: "s", Agent: AgentCodex, Kind: SummaryPlan, Items: []SummaryItem{{Title: "x", Status: ItemPending}}, Source: SummarySourceRollout, Reason: SummaryReasonNoPlanTool},
		"tasks vuoto":   {Session: "s", Agent: AgentClaude, Kind: SummaryTasks, Items: []SummaryItem{}, Source: SummarySourceHook, Reason: SummaryReasonNoPlanTool},
		"last-message":  {Session: "s", Agent: AgentClaude, Kind: SummaryLastMessage, Text: "fatto", Source: SummarySourceHook, Reason: SummaryReasonNoPlanTool},
		"fuori enum":    {Session: "s", Agent: AgentCodex, Kind: SummaryPlan, Items: []SummaryItem{}, Source: SummarySourceRollout, Reason: "altro"},
	}
	for name, c := range cases {
		if err := c.Validate(); err == nil {
			t.Errorf("%s: reason deve essere rifiutato", name)
		}
	}
	// Con last-message reason non viaggia mai, nemmeno se impostato per errore.
	raw, _ = json.Marshal(cases["last-message"])
	if strings.Contains(string(raw), "reason") {
		t.Errorf("last-message serializza reason: %s", raw)
	}
}

// (e) A8 punto 3: l'annotazione default di codexHookWaitSeconds passa a 120 nella 0.15.0 (0.14.0: 60) e
// coincide con DefaultCodexHookWaitSeconds; i limiti 10..600 non cambiano.
func TestSchemi0150CodexHookWaitDefault(t *testing.T) {
	for version, want := range map[string]float64{"0.14.0": 60, "0.15.0": 120} {
		w, _ := s0150Props(t, s0150Schema(t, version, s0150HostConfig))["codexHookWaitSeconds"].(map[string]any)
		if w["default"] != want || w["minimum"] != float64(MinCodexHookWaitSeconds) || w["maximum"] != float64(MaxCodexHookWaitSeconds) {
			t.Errorf("%s host-config.codexHookWaitSeconds: %v, atteso default %v e limiti %d..%d", version, w, want, MinCodexHookWaitSeconds, MaxCodexHookWaitSeconds)
		}
	}
	w, _ := s0150Props(t, s0150Schema(t, "0.15.0", s0150HostConfig))["codexHookWaitSeconds"].(map[string]any)
	if w["default"] != float64(DefaultCodexHookWaitSeconds) {
		t.Errorf("default dello schema 0.15.0 %v ≠ DefaultCodexHookWaitSeconds %d", w["default"], DefaultCodexHookWaitSeconds)
	}
	if d, _ := w["description"].(string); !strings.Contains(d, "Assente = 120") {
		t.Errorf("host-config 0.15.0: la descrizione dice ancora un altro default: %q", d)
	}
}

// (f) Dalla v0.12.1 il connettore dichiara gli schemi 0.15.0 (ADR 0410 A9): gestisce space.summary, che il
// backend manda solo a chi dichiara ≥ 0.15.0, e lo decodifica a corpo chiuso con enabled obbligatorio.
func TestSchemi0150SchemaVersione(t *testing.T) {
	if SchemaVersion != "0.15.0" {
		t.Fatalf("SchemaVersion %q: la v0.12.1 dichiara gli schemi 0.15.0", SchemaVersion)
	}
	for _, tc := range []struct {
		body string
		want bool
		ok   bool
	}{
		{`{"enabled":true}`, true, true},
		{`{"enabled":false}`, false, true},
		{`{}`, false, false},
		{`{"enabled":null}`, false, false},
		{`{"enabled":"yes"}`, false, false},
		{`{"enabled":true,"altro":1}`, false, false},
	} {
		got, err := DecodeSpaceSummary([]byte(tc.body))
		if (err == nil) != tc.ok || (tc.ok && got.Enabled != tc.want) {
			t.Errorf("DecodeSpaceSummary(%s) = %+v, %v", tc.body, got, err)
		}
	}
}
