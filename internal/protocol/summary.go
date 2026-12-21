package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"
)

// CutRunes è TruncateRunes che dice anche se ha tagliato (cut): serve a tenere Truncated coerente.
func CutRunes(s string, n int) (out string, cut bool) {
	if n <= 0 {
		return "", s != ""
	}
	out = TruncateRunes(s, n)
	return out, out != s
}

// FitSummary porta un agent.summary nei limiti dello schema e nel tetto di 4 KiB del data (§1.8, ADR
// 0410 A7 punto 1: «il tetto di 4 KiB prevale sui massimi dei singoli campi»). Nell'ordine: items
// solo con tasks/plan e text solo con last-message; titoli a 200 rune e testo a 2000; al più 50 voci,
// tenute le ULTIME (le più recenti); poi, finché il JSON serializzato supera MaxEventDataBytes, si
// accorcia il testo (a metà, per rune) oppure si scarta la voce più vecchia. Truncated resta vero se
// lo era in ingresso o se qui si è tagliato qualcosa: il connettore sa sempre se ha tagliato.
func FitSummary(s AgentSummary) AgentSummary {
	if s.Kind == SummaryLastMessage {
		if s.Items != nil {
			s.Items = nil
		}
	} else {
		if s.Text != "" {
			s.Text = ""
		}
		if s.Items == nil {
			s.Items = []SummaryItem{}
		}
	}
	var cut bool
	if s.Text, cut = CutRunes(s.Text, MaxSummaryTextRunes); cut {
		s.Truncated = true
	}
	for i := range s.Items {
		if s.Items[i].Title, cut = CutRunes(s.Items[i].Title, MaxSummaryTitleRunes); cut {
			s.Truncated = true
		}
	}
	if len(s.Items) > MaxSummaryItems {
		s.Items = append([]SummaryItem(nil), s.Items[len(s.Items)-MaxSummaryItems:]...)
		s.Truncated = true
	}
	for size(s) > MaxEventDataBytes {
		switch {
		case s.Kind == SummaryLastMessage:
			n := utf8.RuneCountInString(s.Text)
			if n <= 1 {
				s.Text = ""
				return s // vuoto: fuori schema, chi emette lo scarta (Validate)
			}
			s.Text, _ = CutRunes(s.Text, n/2)
		case len(s.Items) > 0:
			s.Items = append([]SummaryItem(nil), s.Items[1:]...)
		default:
			return s
		}
		s.Truncated = true
	}
	return s
}

func size(s AgentSummary) int {
	raw, err := json.Marshal(s)
	if err != nil {
		return MaxEventDataBytes + 1
	}
	return len(raw)
}

func inSet(v string, set []string) bool {
	for _, s := range set {
		if s == v {
			return true
		}
	}
	return false
}

// Validate controlla il data contro events/agent.summary.json (0.14.0): enum, massimi, items↔text per
// kind, tetto dei 4 KiB. Un errore qui è un evento che il backend rifiuterebbe (MESSAGE_INVALID).
func (s AgentSummary) Validate() error {
	if !IsSessionName(s.Session) {
		return errors.New("agent.summary: sessione fuori regola")
	}
	if s.Agent == "" {
		return errors.New("agent.summary: agente mancante")
	}
	if !inSet(s.Kind, SummaryKinds) {
		return fmt.Errorf("agent.summary: kind %q fuori dall'enum", s.Kind)
	}
	if !inSet(s.Source, SummarySources) {
		return fmt.Errorf("agent.summary: source %q fuori dall'enum", s.Source)
	}
	if s.Kind == SummaryLastMessage {
		if s.Items != nil {
			return errors.New("agent.summary: items con last-message")
		}
		if n := utf8.RuneCountInString(s.Text); n < 1 || n > MaxSummaryTextRunes {
			return fmt.Errorf("agent.summary: text di %d rune (1..%d)", n, MaxSummaryTextRunes)
		}
	} else {
		if s.Text != "" {
			return errors.New("agent.summary: text con " + s.Kind)
		}
		if s.Items == nil {
			return errors.New("agent.summary: items mancante")
		}
		if len(s.Items) > MaxSummaryItems {
			return fmt.Errorf("agent.summary: %d voci (al più %d)", len(s.Items), MaxSummaryItems)
		}
		for _, it := range s.Items {
			if n := utf8.RuneCountInString(it.Title); n < 1 || n > MaxSummaryTitleRunes {
				return fmt.Errorf("agent.summary: titolo di %d rune (1..%d)", n, MaxSummaryTitleRunes)
			}
			if !inSet(it.Status, ItemStatuses) {
				return fmt.Errorf("agent.summary: status %q fuori dall'enum", it.Status)
			}
		}
	}
	// reason (schemi 0.15.0, ADR 0410 A9): solo no-plan-tool, solo con kind plan e items vuoto (allOf).
	if s.Reason != "" {
		if !inSet(s.Reason, SummaryReasons) {
			return fmt.Errorf("agent.summary: reason %q fuori dall'enum", s.Reason)
		}
		if s.Kind != SummaryPlan || len(s.Items) > 0 {
			return errors.New("agent.summary: reason solo con kind plan e items vuoto")
		}
	}
	if size(s) > MaxEventDataBytes {
		return fmt.Errorf("agent.summary: data di %d byte oltre il tetto di %d", size(s), MaxEventDataBytes)
	}
	return nil
}
