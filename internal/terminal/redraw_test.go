// I ridisegni chiesti dal connettore si annotano PRIMA del comando (ADR 0410 A9 punto 10): aggancio di un
// canale, session.refresh, session.resize chiamano Config.OnRedraw col nome della sessione, così il timer
// di inattività non li conta come attività dell'agente.
package terminal

import (
	"sync"
	"testing"

	"github.com/monsterterminal/connector/internal/protocol"
)

func TestOnRedrawAdAgganciRidisegniERidimensionamenti(t *testing.T) {
	r := newRig(t)
	var mu sync.Mutex
	var got []string
	r.m.cfg.OnRedraw = func(session string) {
		mu.Lock()
		got = append(got, session)
		mu.Unlock()
	}
	calls := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), got...)
	}
	r.newSession("ridisegno", "-x", "100", "-y", "30")
	id := r.open(1, "ridisegno", false, protocol.ModeInteract)
	r.result(protocol.TypeSessionOpened, id, &protocol.SessionOpened{})
	if c := calls(); len(c) != 1 || c[0] != "ridisegno" {
		t.Fatalf("dopo l'aggancio OnRedraw %v, atteso [ridisegno]", c)
	}
	r.result(protocol.TypeSessionRefreshResult, r.send(protocol.TypeSessionRefresh, protocol.ChannelBody{Channel: 1}), &protocol.ChannelBody{})
	if c := calls(); len(c) != 2 || c[1] != "ridisegno" {
		t.Fatalf("dopo session.refresh OnRedraw %v", c)
	}
	r.send(protocol.TypeSessionResize, protocol.SessionResize{Channel: 1, Cols: 90, Rows: 25})
	if c := calls(); len(c) != 3 || c[2] != "ridisegno" {
		t.Fatalf("dopo session.resize OnRedraw %v", c)
	}
	// Un resize per un canale che non c'è non annota nulla.
	r.send(protocol.TypeSessionResize, protocol.SessionResize{Channel: 9, Cols: 90, Rows: 25})
	if c := calls(); len(c) != 3 {
		t.Fatalf("resize su un canale sconosciuto ha annotato %v", c)
	}
}
