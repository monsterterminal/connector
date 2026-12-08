// Test di corrispondenza alla specifica (regola #26, asse B): «NIENTE TESTO SENZA CONSENSO».
// Contratto verificato: ADR 0410 A7 decisioni 1 (consenso doppio), 5 (il prompt non si trasmette
// mai), 8 (senza consenso: nessun evento); spec §1.8 «Testo con consenso», §1.11 (summary nel file
// dell'host), §1.21 emendata l'8/12 (A7): sul socket locale il testo passa SOLO dopo il «sì» del
// connettore, che lo dà con il consenso doppio (piano L1 D1). Si prova sul socket vero (Listen) con
// la stessa sequenza di righe che il comando hook scrive.
package agents

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/monsterterminal/connector/internal/protocol"
)

const marcatorePrompt = "MARCATORE-PROMPT-7f3a"
const marcatoreTesto = "MARCATORE-TESTO-9c1d"

// syncLog è un bytes.Buffer con il lock: il connettore logga da un'altra goroutine.
type syncLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *syncLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *syncLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type socketBench struct {
	sock string
	j    *summaryJournal
	log  *syncLog
	tr   *Tracker
	sm   *Summaries
}

func startSocket(t *testing.T, host, space bool) *socketBench {
	t.Helper()
	dir := shortDir(t)
	b := &socketBench{sock: filepath.Join(dir, "hook.sock"), j: &summaryJournal{}, log: &syncLog{}}
	log := slog.New(slog.NewTextHandler(b.log, nil))
	b.tr = NewTracker(b.j, nil, log)
	b.sm = NewSummaries(SummariesConfig{Host: host, Journal: b.j, Logger: log})
	b.sm.SetSpaceConsent(space)
	b.tr.Summaries = b.sm
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Listen(ctx, b.sock, b.tr) }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(b.sock); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("socket non creato")
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Cleanup(func() { cancel(); <-done })
	return b
}

// strettaDiMano scrive la riga dell'evento con summaryOffer e legge la risposta del connettore; con
// «true» scrive la seconda riga. Restituisce la risposta e se la seconda riga è partita: è il lato
// hook di Offer, scomposto per osservarlo.
func (b *socketBench) strettaDiMano(t *testing.T, m HookMessage, h HookSummary) (reply string, sent bool) {
	t.Helper()
	c, err := net.DialTimeout("unix", b.sock, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	m.SummaryOffer = true
	raw, _ := json.Marshal(m)
	if _, err := c.Write(append(raw, '\n')); err != nil {
		t.Fatal(err)
	}
	line, ok := readLine(c, time.Second)
	if !ok {
		return "", false
	}
	var r SummaryReply
	if err := protocol.DecodeStrict([]byte(line), &r); err != nil {
		t.Fatalf("risposta %q: %v", line, err)
	}
	if !r.Summary {
		return line, false
	}
	second, _ := json.Marshal(h)
	if _, err := c.Write(append(second, '\n')); err != nil {
		t.Fatal(err)
	}
	return line, true
}

func (b *socketBench) attendi(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for len(b.j.summaries()) < n {
		if time.Now().After(deadline) {
			t.Fatalf("attesi %d agent.summary, trovati %d", n, len(b.j.summaries()))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A7 decisioni 1 e 8, §1.8, §1.11: (a) summary=no nel file dell'host → «no» anche con lo spazio
// consenziente; (b) summary=yes ma welcome senza summary → «no»; in entrambi i casi zero
// agent.summary, il testo non passa sul socket, un solo log «resoconto spento» per sessione con il
// motivo giusto, e gli stati di sempre arrivano; (c) consenso doppio → «sì», seconda riga, evento.
func TestNienteTestoSenzaConsenso(t *testing.T) {
	cases := []struct {
		name        string
		host, space bool
		want        bool
		why         string
	}{
		{"summary=no nel file dell'host", false, true, false, "summary=no nel file dell'host"},
		{"welcome senza summary", true, false, false, "lo spazio di lavoro non ha acceso l'interruttore Resoconto"},
		{"nessuno dei due", false, false, false, "summary=no nel file dell'host"},
		{"consenso doppio", true, true, true, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := startSocket(t, c.host, c.space)
			m := HookMessage{Event: "Stop", Session: "lavoro", PermissionMode: "default"}
			reply, sent := b.strettaDiMano(t, m, HookSummary{Text: marcatoreTesto})
			if sent != c.want || (c.want && reply != `{"summary":true}`) || (!c.want && reply != `{"summary":false}`) {
				t.Fatalf("risposta %q, seconda riga %v, atteso %v", reply, sent, c.want)
			}
			// Una seconda offerta sulla stessa sessione: il log «spento» resta uno.
			b.strettaDiMano(t, HookMessage{Event: "TaskCreated", Session: "lavoro"}, HookSummary{TaskID: "1", TaskSubject: marcatoreTesto + "-compito"})
			if c.want {
				b.attendi(t, 2)
				got := b.j.summaries()
				if got[0].Text != marcatoreTesto || got[1].Items[0].Title != marcatoreTesto+"-compito" {
					t.Fatalf("%+v", got)
				}
			} else {
				time.Sleep(150 * time.Millisecond)
				if n := len(b.j.summaries()); n != 0 {
					t.Fatalf("%d agent.summary senza consenso", n)
				}
				if b.j.contains(marcatoreTesto) {
					t.Fatal("testo nel giornale senza consenso")
				}
				if n := strings.Count(b.log.String(), "resoconto spento: "+c.why); n != 1 {
					t.Fatalf("log «spento» %d volte:\n%s", n, b.log.String())
				}
			}
			// Gli stati di sempre arrivano in ogni caso (ha-finito dallo Stop).
			deadline := time.Now().Add(2 * time.Second)
			for {
				b.j.mu.Lock()
				n := len(b.j.states)
				b.j.mu.Unlock()
				if n >= 1 || time.Now().After(deadline) {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			b.j.mu.Lock()
			defer b.j.mu.Unlock()
			if len(b.j.states) < 1 || b.j.states[0].State != protocol.StateFinished || b.j.states[0].PermissionMode != protocol.ModeDefault {
				t.Fatalf("stati %+v", b.j.states)
			}
		})
	}
}

// A7 decisione 5: il prompt dell'utente non compare mai in alcun evento, nemmeno con il consenso
// doppio: la riga di UserPromptSubmit non ha un campo per il testo (una riga che lo porta è scartata
// dalla decodifica stretta), un'offerta su UserPromptSubmit riceve «no», e il giornale non contiene il
// marcatore dopo l'intera sequenza con consenso.
func TestIlPromptNonViaggiaMai(t *testing.T) {
	b := startSocket(t, true, true)
	if err := sendRaw(b.sock, `{"event":"UserPromptSubmit","session":"lavoro","prompt":"`+marcatorePrompt+`"}`); err != nil {
		t.Fatal(err)
	}
	reply, sent := b.strettaDiMano(t, HookMessage{Event: "UserPromptSubmit", Session: "lavoro"}, HookSummary{Text: marcatorePrompt})
	if reply != `{"summary":false}` || sent {
		t.Fatalf("UserPromptSubmit offerto: %q %v", reply, sent)
	}
	b.strettaDiMano(t, HookMessage{Event: "TaskCreated", Session: "lavoro"}, HookSummary{TaskID: "1", TaskSubject: "compito"})
	b.strettaDiMano(t, HookMessage{Event: "Stop", Session: "lavoro"}, HookSummary{Text: "esito"})
	b.attendi(t, 2)
	if b.j.contains(marcatorePrompt) || strings.Contains(b.log.String(), marcatorePrompt) {
		t.Fatal("il prompt è uscito")
	}
	for _, s := range b.j.summaries() {
		if err := s.Validate(); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(s)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		for k := range m {
			switch k {
			case "session", "agent", "kind", "items", "text", "source", "truncated":
			default:
				t.Fatalf("campo %q fuori dallo schema", k)
			}
		}
	}
}

// Offer (lato hook) contro il socket vero: con consenso l'evento arriva; senza connettore l'errore è
// quello di Send e il testo resta nel processo; hs nil = Send di sempre.
func TestOfferLatoHook(t *testing.T) {
	b := startSocket(t, true, true)
	if err := Offer(b.sock, HookMessage{Event: "Stop", Session: "lavoro"}, &HookSummary{Text: "fine"}, time.Second); err != nil {
		t.Fatal(err)
	}
	b.attendi(t, 1)
	if err := Offer(b.sock, HookMessage{Event: "UserPromptSubmit", Session: "lavoro"}, nil, time.Second); err != nil {
		t.Fatal(err)
	}
	if err := Offer(filepath.Join(shortDir(t), "nessuno.sock"), HookMessage{Event: "Stop", Session: "x"}, &HookSummary{Text: "y"}, 200*time.Millisecond); err == nil {
		t.Fatal("Offer senza connettore riuscito")
	}
}
