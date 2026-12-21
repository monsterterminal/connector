package transport

import (
	"context"
	"testing"
	"time"

	"github.com/monsterterminal/connector/internal/protocol"
)

func noSleep(context.Context, time.Duration) error { return nil }

// §1.7: oltre 4 MiB in coda il canale si ferma; riparte solo sotto 1 MiB.
func TestContropressione(t *testing.T) {
	q := newOutQueue(4<<20, 1<<20, time.Now)
	big := make([]byte, 3<<20)
	if err := q.Output(1, big); err != nil {
		t.Fatal(err)
	}
	released := make(chan struct{})
	go func() {
		_ = q.Output(1, big) // 6 MiB > 4: deve bloccarsi
		close(released)
	}()
	select {
	case <-released:
		t.Fatal("Output non si è bloccato oltre il tetto")
	case <-time.After(100 * time.Millisecond):
	}
	// Si svuota a pezzi da 64 KiB: finché il totale resta sopra 1 MiB, il canale resta fermo.
	for q.Buffered() >= 1<<20+protocol.MaxOutputChunk {
		if _, _, ok := q.next(context.Background(), 0, noSleep); !ok {
			t.Fatal("coda chiusa")
		}
		select {
		case <-released:
			t.Fatalf("ripartito con %d byte in coda, sopra la soglia bassa", q.Buffered())
		default:
		}
	}
	for q.Buffered() >= 1<<20 {
		q.next(context.Background(), 0, noSleep)
	}
	select {
	case <-released:
	case <-time.After(time.Second):
		t.Fatalf("non ripartito con %d byte in coda", q.Buffered())
	}
}

// Pezzi da al massimo 64 KiB, a turno fra i canali; Discard toglie l'output di un canale chiuso;
// close sblocca chi aspetta.
func TestCodaATurnoEChiusura(t *testing.T) {
	q := newOutQueue(4<<20, 1<<20, time.Now)
	_ = q.Output(1, make([]byte, 100<<10))
	_ = q.Output(2, []byte("b"))
	_ = q.Output(3, []byte("c"))
	ch, chunk, _ := q.next(context.Background(), 0, noSleep)
	if ch != 1 || len(chunk) != protocol.MaxOutputChunk {
		t.Fatalf("primo pezzo: canale %d, %d byte", ch, len(chunk))
	}
	ch, _, _ = q.next(context.Background(), 0, noSleep)
	if ch != 2 {
		t.Fatalf("secondo pezzo dal canale %d: il resto del canale 1 doveva andare in fondo", ch)
	}
	q.Discard(3)
	ch, chunk, _ = q.next(context.Background(), 0, noSleep)
	if ch != 1 || len(chunk) != 36<<10 {
		t.Fatalf("terzo pezzo: canale %d, %d byte (il canale 3 era scartato)", ch, len(chunk))
	}
	if q.Buffered() != 0 {
		t.Fatalf("in coda %d byte", q.Buffered())
	}
	done := make(chan bool)
	go func() { _, _, ok := q.next(context.Background(), 0, noSleep); done <- ok }()
	q.close()
	if <-done {
		t.Fatal("next dopo close")
	}
	if err := q.Output(1, []byte("x")); err == nil {
		t.Fatal("Output accettato a coda chiusa")
	}
}

// L'output si accorpa: due scritture ravvicinate partono in un pezzo solo, dopo il ritardo di 20 ms
// (ADR 0410 A9 punto 2: un frame ogni 20 ms o 4 KiB).
func TestAccorpamento(t *testing.T) {
	if DefaultOutputFlushDelay != 20*time.Millisecond || DefaultOutputEarlyFlush != 4<<10 {
		t.Fatalf("ritmo %v / %d byte, attesi 20 ms / 4 KiB (A9 punto 2)", DefaultOutputFlushDelay, DefaultOutputEarlyFlush)
	}
	now := time.Date(2026, 10, 15, 0, 0, 0, 0, time.UTC)
	q := newOutQueue(4<<20, 1<<20, func() time.Time { return now })
	_ = q.Output(1, []byte("ab"))
	_ = q.Output(1, []byte("cd"))
	var slept time.Duration
	sleep := func(_ context.Context, d time.Duration) error { slept += d; now = now.Add(d); return nil }
	_, chunk, _ := q.next(context.Background(), DefaultOutputFlushDelay, sleep)
	if string(chunk) != "abcd" || slept != 20*time.Millisecond {
		t.Fatalf("pezzo %q dopo %v", chunk, slept)
	}
}

// Partenza anticipata (A9 punto 2): 4 KiB in attesa partono senza aspettare il ritardo, anche se il
// mittente sta già dormendo per un canale con poco output; sotto i 4 KiB si aspetta.
func TestQuattroKiBPartonoSubito(t *testing.T) {
	never := func(context.Context, time.Duration) error { t.Fatal("ha aspettato con 4 KiB in coda"); return nil }
	q := newOutQueue(4<<20, 1<<20, time.Now)
	_ = q.Output(1, make([]byte, 4<<10))
	if ch, chunk, ok := q.next(context.Background(), time.Hour, never); !ok || ch != 1 || len(chunk) != 4<<10 {
		t.Fatalf("canale %d, %d byte, ok=%v", ch, len(chunk), ok)
	}
	q.delivered()

	// Il mittente dorme (un'ora) per il canale 1 con due byte; il canale 2 arriva a 4 KiB a pezzi e lo
	// sveglia: parte il canale 2, intero, prima del canale 1.
	asleep := make(chan struct{}, 4)
	block := func(ctx context.Context, _ time.Duration) error { asleep <- struct{}{}; <-ctx.Done(); return ctx.Err() }
	_ = q.Output(1, []byte("ab"))
	type got struct {
		ch    uint32
		chunk []byte
		ok    bool
	}
	res := make(chan got, 1)
	go func() { ch, chunk, ok := q.next(context.Background(), time.Hour, block); res <- got{ch, chunk, ok} }()
	<-asleep
	_ = q.Output(2, make([]byte, 3<<10)) // sotto la soglia: il mittente continua a dormire
	select {
	case g := <-res:
		t.Fatalf("partito con 3 KiB: canale %d, %d byte", g.ch, len(g.chunk))
	default:
	}
	_ = q.Output(2, make([]byte, 1<<10))
	select {
	case g := <-res:
		if !g.ok || g.ch != 2 || len(g.chunk) != 4<<10 {
			t.Fatalf("canale %d, %d byte, ok=%v: atteso il canale 2 con 4 KiB", g.ch, len(g.chunk), g.ok)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("4 KiB in coda non hanno svegliato il mittente")
	}
	if q.Buffered() != 2 {
		t.Fatalf("in coda %d byte, attesi i 2 del canale 1", q.Buffered())
	}
	// close sveglia anche un mittente che dorme.
	go func() { _, _, ok := q.next(context.Background(), time.Hour, block); res <- got{ok: ok} }()
	<-asleep
	q.close()
	select {
	case g := <-res:
		if g.ok {
			t.Fatal("next dopo close")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("close non ha svegliato il mittente")
	}
}

// take (il Flush alla chiusura) aspetta che il pezzo dello stesso canale in scrittura sia scritto, poi
// restituisce il resto: le ultime righe non passano davanti a quelle prima.
func TestTakeAspettaIlPezzoInScrittura(t *testing.T) {
	q := newOutQueue(4<<20, 1<<20, time.Now)
	_ = q.Output(1, make([]byte, 100<<10))
	if _, chunk, _ := q.next(context.Background(), 0, noSleep); len(chunk) != protocol.MaxOutputChunk {
		t.Fatalf("primo pezzo %d byte", len(chunk))
	}
	taken := make(chan []byte, 1)
	go func() { taken <- q.take(1) }()
	select {
	case b := <-taken:
		t.Fatalf("take tornato con %d byte mentre il primo pezzo era in scrittura", len(b))
	case <-time.After(100 * time.Millisecond):
	}
	q.delivered()
	select {
	case b := <-taken:
		if len(b) != 36<<10 {
			t.Fatalf("resto %d byte, attesi 36 KiB", len(b))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("take non tornato dopo la scrittura")
	}
	if q.Buffered() != 0 {
		t.Fatalf("in coda %d byte dopo take", q.Buffered())
	}
	if b := q.take(1); b != nil {
		t.Fatalf("secondo take: %d byte", len(b))
	}
	// Un canale diverso da quello in scrittura non aspetta.
	_ = q.Output(2, make([]byte, 100<<10))
	_, _, _ = q.next(context.Background(), 0, noSleep)
	_ = q.Output(3, []byte("c"))
	if b := q.take(3); string(b) != "c" {
		t.Fatalf("take del canale 3: %q", b)
	}
}
