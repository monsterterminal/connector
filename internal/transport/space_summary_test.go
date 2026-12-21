// space.summary visto dal trasporto (schemi 0.15.0, ADR 0410 A9 punto 5, spec §2.17): il consenso dello
// spazio al Resoconto cambiato da vivo arriva a OnSpaceSummary nelle due direzioni, senza risposta; un
// corpo fuori schema riceve MESSAGE_INVALID con re = id del messaggio e non tocca il consenso.
package transport_test

import (
	"strings"
	"sync"
	"testing"

	"github.com/monsterterminal/connector/internal/fakeserver"
	"github.com/monsterterminal/connector/internal/protocol"
	"github.com/monsterterminal/connector/internal/transport"
)

func TestSpaceSummaryArrivaAOnSpaceSummary(t *testing.T) {
	s := fakeserver.New()
	defer s.Close()
	id, tok := s.AddHost()
	var mu sync.Mutex
	var got []bool
	r := start(t, s, tok, func(c *transport.Config) {
		c.OnSpaceSummary = func(on bool) {
			mu.Lock()
			got = append(got, on)
			mu.Unlock()
		}
	})
	t.Cleanup(r.cancel)
	waitHello(t, s)
	waitWelcome(t, r)
	seen := func() []bool {
		mu.Lock()
		defer mu.Unlock()
		return append([]bool(nil), got...)
	}

	on, err := s.SendControl(id, protocol.TypeSpaceSummary, protocol.SpaceSummary{Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "space.summary acceso", func() bool { return len(seen()) == 1 })
	off, err := s.SendControl(id, protocol.TypeSpaceSummary, protocol.SpaceSummary{Enabled: false})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "space.summary spento", func() bool { return len(seen()) == 2 })
	if g := seen(); !g[0] || g[1] {
		t.Fatalf("OnSpaceSummary ha visto %v, atteso [true false]", g)
	}

	// Corpi fuori schema: enabled non booleano, enabled mancante, campo in più.
	for _, body := range []any{
		map[string]any{"enabled": "si"},
		map[string]any{},
		map[string]any{"enabled": true, "altro": 1},
	} {
		bad, err := s.SendControl(id, protocol.TypeSpaceSummary, body)
		if err != nil {
			t.Fatal(err)
		}
		eventually(t, "MESSAGE_INVALID", func() bool { _, ok := s.Reply(id, bad); return ok })
		env, _ := s.Reply(id, bad)
		if env.Type != protocol.TypeError || env.Re != bad || !strings.Contains(string(env.Body), protocol.CodeMessageInvalid) {
			t.Fatalf("risposta al corpo %v: %s re=%s %s", body, env.Type, env.Re, env.Body)
		}
	}
	if g := seen(); len(g) != 2 {
		t.Fatalf("un corpo fuori schema ha cambiato il consenso: %v", g)
	}
	// I messaggi validi non hanno risposta: le risposte ai fuori schema sono già arrivate, e il
	// connettore elabora i messaggi in ordine, quindi una risposta ai validi ci sarebbe già.
	for _, m := range []string{on, off} {
		if env, ok := s.Reply(id, m); ok {
			t.Fatalf("space.summary valido con risposta: %s %s", env.Type, env.Body)
		}
	}
}
