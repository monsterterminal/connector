// Test di funzionamento (regola #24, asse A) di agent.summary e di permissionMode nel protocollo
// (ADR 0410 A7, spec §1.8 «Testo con consenso», §1.21 «Modalità dei permessi», schemi 0.14.0).
package protocol

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestCutRunes(t *testing.T) {
	cases := []struct {
		in   string
		n    int
		want string
		cut  bool
	}{
		{"abc", 3, "abc", false},
		{"abcd", 3, "abc", true},
		{"èèèè", 2, "èè", true}, // rune da 2 byte: mai a metà
		{"", 5, "", false},
		{"x", 0, "", true},
	}
	for _, c := range cases {
		got, cut := CutRunes(c.in, c.n)
		if got != c.want || cut != c.cut || !utf8.ValidString(got) {
			t.Errorf("CutRunes(%q,%d) = %q,%v; atteso %q,%v", c.in, c.n, got, cut, c.want, c.cut)
		}
	}
}

func TestFitSummaryMassimiDeiCampi(t *testing.T) {
	// Titolo di 201 rune → 200 e truncated; 51 voci → le 50 più recenti.
	var items []SummaryItem
	for i := 0; i < 51; i++ {
		items = append(items, SummaryItem{Title: fmt.Sprintf("compito %d", i), Status: ItemPending})
	}
	items[0].Title = "la più vecchia"
	items[1].Title = strings.Repeat("a", 201)
	items[50].Title = "la più recente"
	s := FitSummary(AgentSummary{Session: "s", Agent: AgentClaude, Kind: SummaryTasks, Items: items, Source: SummarySourceHook})
	if len(s.Items) != 50 || !s.Truncated || s.Items[49].Title != "la più recente" || s.Items[0].Title == "la più vecchia" {
		t.Fatalf("voci %d, truncated %v, prima %q, ultima %q", len(s.Items), s.Truncated, s.Items[0].Title, s.Items[49].Title)
	}
	if utf8.RuneCountInString(s.Items[0].Title) != 200 {
		t.Fatalf("titolo di %d rune", utf8.RuneCountInString(s.Items[0].Title))
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	// Testo di 2001 rune → 2000 e truncated; items spariscono con last-message.
	s = FitSummary(AgentSummary{Session: "s", Agent: AgentClaude, Kind: SummaryLastMessage, Text: strings.Repeat("b", 2001), Items: []SummaryItem{{Title: "x", Status: ItemPending}}, Source: SummarySourceHook})
	if utf8.RuneCountInString(s.Text) != 2000 || !s.Truncated || s.Items != nil {
		t.Fatalf("testo %d rune, truncated %v, items %v", utf8.RuneCountInString(s.Text), s.Truncated, s.Items)
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	// Entro i massimi: niente tagli, truncated resta falso; text sparisce con tasks e items vuoto resta un array.
	s = FitSummary(AgentSummary{Session: "s", Agent: AgentClaude, Kind: SummaryTasks, Text: "via", Items: nil, Source: SummarySourceHook})
	if s.Truncated || s.Text != "" || s.Items == nil || len(s.Items) != 0 {
		t.Fatalf("%+v", s)
	}
	raw, _ := json.Marshal(s)
	if !strings.Contains(string(raw), `"items":[]`) || strings.Contains(string(raw), `"text"`) {
		t.Fatalf("serializzazione: %s", raw)
	}
}

// §1.8: il tetto di 4 KiB sul data serializzato prevale sui massimi dei campi: 2000 rune multibyte
// sono più di 4096 byte e vanno ridotte a rune intere; 50 titoli da 200 rune idem, scartando le voci
// più vecchie.
func TestFitSummaryTettoDeiQuattroKiB(t *testing.T) {
	s := FitSummary(AgentSummary{Session: "s", Agent: AgentClaude, Kind: SummaryLastMessage, Text: strings.Repeat("è", 2000), Source: SummarySourceHook})
	raw, _ := json.Marshal(s)
	if len(raw) > MaxEventDataBytes || !s.Truncated || !utf8.ValidString(s.Text) || utf8.RuneCountInString(s.Text) < 500 {
		t.Fatalf("byte %d, truncated %v, rune %d", len(raw), s.Truncated, utf8.RuneCountInString(s.Text))
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	var items []SummaryItem
	for i := 0; i < 50; i++ {
		items = append(items, SummaryItem{Title: strings.Repeat("ü", 200), Status: ItemInProgress})
	}
	items[49].Title = "ultima"
	s = FitSummary(AgentSummary{Session: "s", Agent: AgentCodex, Kind: SummaryPlan, Items: items, Source: SummarySourceRollout})
	raw, _ = json.Marshal(s)
	if len(raw) > MaxEventDataBytes || !s.Truncated || len(s.Items) == 0 || s.Items[len(s.Items)-1].Title != "ultima" {
		t.Fatalf("byte %d, truncated %v, voci %d", len(raw), s.Truncated, len(s.Items))
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
}

// reason no-plan-tool (schemi 0.15.0, ADR 0410 A9 punto 7): FitSummary lo conserva, con items vuoto (anche
// partito nil) e source rollout; il risultato è valido e serializza reason.
func TestFitSummaryConservaReason(t *testing.T) {
	s := FitSummary(AgentSummary{Session: "codice", Agent: AgentCodex, Kind: SummaryPlan, Source: SummarySourceRollout, Reason: SummaryReasonNoPlanTool})
	if s.Reason != SummaryReasonNoPlanTool || s.Items == nil || len(s.Items) != 0 || s.Truncated {
		t.Fatalf("FitSummary %+v", s)
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(s)
	if !strings.Contains(string(raw), `"reason":"no-plan-tool"`) {
		t.Fatalf("serializzato %s", raw)
	}
}

func TestValidateAgentSummary(t *testing.T) {
	ok := AgentSummary{Session: "lavoro", Agent: AgentClaude, Kind: SummaryTasks, Items: []SummaryItem{{Title: "t", Status: ItemPending}}, Source: SummarySourceHook}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := []AgentSummary{
		{Session: "lavoro", Agent: AgentClaude, Kind: SummaryTasks, Items: []SummaryItem{{Title: "t", Status: ItemPending}}, Text: "no", Source: SummarySourceHook},
		{Session: "lavoro", Agent: AgentClaude, Kind: SummaryLastMessage, Text: "x", Items: []SummaryItem{}, Source: SummarySourceHook},
		{Session: "lavoro", Agent: AgentClaude, Kind: SummaryLastMessage, Text: "", Source: SummarySourceHook},
		{Session: "lavoro", Agent: AgentClaude, Kind: SummaryTasks, Source: SummarySourceHook},
		{Session: "lavoro", Agent: AgentClaude, Kind: "todo", Items: []SummaryItem{}, Source: SummarySourceHook},
		{Session: "lavoro", Agent: AgentClaude, Kind: SummaryTasks, Items: []SummaryItem{}, Source: "file"},
		{Session: "lavoro", Agent: AgentClaude, Kind: SummaryTasks, Items: []SummaryItem{{Title: "t", Status: "cancelled"}}, Source: SummarySourceHook},
		{Session: "lavoro", Agent: AgentClaude, Kind: SummaryTasks, Items: []SummaryItem{{Title: "", Status: ItemPending}}, Source: SummarySourceHook},
		{Session: "", Agent: AgentClaude, Kind: SummaryTasks, Items: []SummaryItem{}, Source: SummarySourceHook},
		{Session: "lavoro", Agent: "", Kind: SummaryTasks, Items: []SummaryItem{}, Source: SummarySourceHook},
	}
	for i, b := range bad {
		if err := b.Validate(); err == nil {
			t.Errorf("caso %d accettato: %+v", i, b)
		}
	}
}

func TestNormalizePermissionMode(t *testing.T) {
	if got := NormalizePermissionMode("manual"); got != ModeDefault {
		t.Fatalf("manual → %q", got)
	}
	for _, m := range PermissionModes {
		if NormalizePermissionMode(m) != m {
			t.Fatalf("%q non passa", m)
		}
	}
	for _, m := range []string{"", "foo", "Default", "AUTO", strings.Repeat("a", 100)} {
		if got := NormalizePermissionMode(m); got != "" {
			t.Fatalf("%q → %q, atteso vuoto", m, got)
		}
	}
}

// §1.6: welcome.summary booleano facoltativo; assente = falso; un tipo diverso è un welcome non valido.
func TestDecodeWelcomeSummary(t *testing.T) {
	base := `"hostId":"6f1d2c3a-1b2c-4d5e-8f90-1234567890ab","protocol":1,"serverTime":"` + Timestamp(time.Now()) + `","config":{"defaultIdleThresholdSeconds":300,"sessionIdleThresholds":{},"recording":{"enabled":false},"maxChannels":2}`
	for _, c := range []struct {
		extra string
		want  bool
		ok    bool
	}{
		{``, false, true},
		{`,"summary":true`, true, true},
		{`,"summary":false`, false, true},
		{`,"summary":"yes"`, false, false},
		{`,"summary":1`, false, false},
	} {
		w, err := DecodeWelcome([]byte("{" + base + c.extra + "}"))
		if (err == nil) != c.ok || (c.ok && w.Summary != c.want) {
			t.Errorf("welcome %q: summary %v, err %v", c.extra, w.Summary, err)
		}
	}
}
