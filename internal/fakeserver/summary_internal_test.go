// Test interni del banco per il resoconto (ADR 0410 A7): lo status non porta mai il testo del cliente.
package fakeserver

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/monsterterminal/connector/internal/protocol"
)

// ADR 0410 A7: SetSummary vale per i welcome futuri; Summaries e SummaryStats leggono gli agent.summary
// dagli eventi dell'host, e lo status del banco non porta mai il testo (solo conteggi e byte).
func TestSummaryStatsSenzaTesto(t *testing.T) {
	s := New()
	defer s.Close()
	id, _ := s.AddHost()
	data, _ := json.Marshal(protocol.AgentSummary{Session: "lavoro", Agent: protocol.AgentClaude, Kind: protocol.SummaryLastMessage, Text: "SEGRETO", Source: protocol.SummarySourceHook, Truncated: true})
	s.mu.Lock()
	h := s.byID(id)
	h.events = append(h.events, protocol.Event{Seq: 1, Kind: protocol.KindAgentState, Data: json.RawMessage(`{}`)}, protocol.Event{Seq: 2, Kind: protocol.KindAgentSummary, Data: data})
	s.mu.Unlock()
	got := s.Summaries(id)
	if len(got) != 1 || got[0].Text != "SEGRETO" {
		t.Fatalf("%+v", got)
	}
	n, last := s.SummaryStats()
	if n != 1 || last == nil || last.Session != "lavoro" || last.Kind != protocol.SummaryLastMessage || last.TextRunes != 7 || !last.Truncated || last.Bytes != len(data) {
		t.Fatalf("%d %+v", n, last)
	}
	raw, _ := json.Marshal(last)
	if strings.Contains(string(raw), "SEGRETO") {
		t.Fatalf("testo nello status: %s", raw)
	}
	s.SetSummary(true)
	s.mu.Lock()
	on := s.summary
	s.mu.Unlock()
	if !on {
		t.Fatal("SetSummary")
	}
}
