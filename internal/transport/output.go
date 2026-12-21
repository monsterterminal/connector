package transport

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/monsterterminal/connector/internal/agents"
	"github.com/monsterterminal/connector/internal/catalog"
	"github.com/monsterterminal/connector/internal/files"
	"github.com/monsterterminal/connector/internal/protocol"
	"github.com/monsterterminal/connector/internal/terminal"
	"github.com/monsterterminal/connector/internal/update"
)

// Ritmo e contropressione dell'output del terminale (§1.7).
const (
	DefaultOutputHighWater = 4 << 20 // oltre: i canali smettono di leggere da tmux
	DefaultOutputLowWater  = 1 << 20 // sotto: riprendono
	// DefaultOutputFlushDelay è quanto si accorpa l'output prima di spedirlo (ADR 0410 A9 punto 2: un
	// frame ogni 20 ms o 4 KiB, non uno per lettura dal pty). Prima erano 5 ms: con una TUI che ridisegna
	// e due client agganciati i frame superavano da soli i 50 messaggi al secondo del backend. 20 ms di
	// ritardo sull'eco restano sotto la soglia percepibile per chi scrive.
	DefaultOutputFlushDelay = 20 * time.Millisecond
	// DefaultOutputEarlyFlush è la partenza anticipata: con almeno 4 KiB in attesa il canale parte senza
	// aspettare il ritardo, così un fiume di output non resta fermo 20 ms a ogni giro.
	DefaultOutputEarlyFlush = 4 << 10
)

// Terminal è il gestore dei canali visto dal trasporto (implementato da *terminal.Manager).
type Terminal interface {
	Attach(out terminal.Out)
	Handle(env protocol.Envelope) bool
	Input(channel uint32, data []byte)
	Detach(shutdown bool)
	SetMaxChannels(n int)
}

// Requests gestisce le richieste dell'agente (§2.9, §2.12): request.respond in ingresso,
// request.context e request.respond.result in uscita. nil = nessuna richiesta.
type Requests interface {
	Attach(out agents.Out)
	Handle(env protocol.Envelope) bool
	Detach()
}

// Files riceve i file di DragMeHere (schemi 0.7.0, ADR 0409 A1.5): file.put e file.cancel verso ~/dragmehere.
// nil = nessun ricevitore.
type Files interface {
	Attach(out files.Out)
	Handle(env protocol.Envelope) bool
	Detach()
}

// Updates è l'aggiornamento automatico (schemi 0.10.0, ADR 0438 D3, D4): dopo welcome riporta gli
// esiti e invia update.check; tratta update.available e update.none. nil = nessun aggiornamento.
type Updates interface {
	Attach(out update.Out)
	Handle(env protocol.Envelope) bool
	Detach()
}

// Catalog esegue le ricette firmate del catalogo (schemi 0.11.0, ADR 0410 A4): tratta catalog.install
// e manda catalog.install.progress e catalog.install.result. nil = nessun catalogo (TYPE_UNKNOWN).
type Catalog interface {
	Attach(out catalog.Out)
	Handle(env protocol.Envelope) bool
	Detach()
}

var errOutputClosed = errors.New("connessione chiusa: output non più accettato")

// outQueue accoda l'output per canale. Il mittente lo spedisce in frame da al massimo 64 KiB, un canale
// alla volta a turno, dopo al più FlushDelay dal primo byte in attesa o appena un canale ha almeno
// early byte in attesa, attraverso il limitatore dei messaggi (§1.17): se i gettoni mancano, l'output
// si accumula e parte in frame più grandi.
type outQueue struct {
	mu      sync.Mutex
	cond    *sync.Cond
	pending map[uint32][]byte
	since   map[uint32]time.Time
	order   []uint32
	total   int
	paused  bool
	closed  bool
	high    int
	low     int
	early   int // partenza anticipata: con almeno tanti byte in attesa il canale non aspetta il ritardo
	now     func() time.Time
	// wake interrompe l'attesa del mittente quando un canale arriva alla partenza anticipata; nil se il
	// mittente non sta aspettando.
	wake context.CancelFunc
	// Il pezzo che il mittente ha preso dalla coda e sta scrivendo: Flush aspetta che sia scritto, così il
	// residuo di un canale non passa davanti al pezzo che lo precede.
	inflight   bool
	inflightCh uint32
}

func newOutQueue(high, low int, now func() time.Time) *outQueue {
	q := &outQueue{pending: map[uint32][]byte{}, since: map[uint32]time.Time{}, high: high, low: low, early: DefaultOutputEarlyFlush, now: now}
	q.cond = sync.NewCond(&q.mu)
	return q
}

// setEarly fissa la partenza anticipata; fuori da 1..64 KiB vale il massimo di un frame.
func (q *outQueue) setEarly(n int) {
	if n <= 0 || n > protocol.MaxOutputChunk {
		n = protocol.MaxOutputChunk
	}
	q.mu.Lock()
	q.early = n
	q.mu.Unlock()
}

// Output accoda e, se la coda ha superato il tetto, attende che scenda sotto la soglia bassa: il
// canale intanto non legge da tmux, che conserva tutto nella sessione.
func (q *outQueue) Output(ch uint32, data []byte) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return errOutputClosed
	}
	if _, ok := q.pending[ch]; !ok {
		q.order = append(q.order, ch)
		q.since[ch] = q.now()
	}
	q.pending[ch] = append(q.pending[ch], data...)
	q.total += len(data)
	if q.wake != nil && len(q.pending[ch]) >= q.early {
		q.wake()
		q.wake = nil
	}
	if q.total > q.high {
		q.paused = true
	}
	q.cond.Broadcast()
	for q.paused && !q.closed {
		q.cond.Wait()
	}
	if q.closed {
		return errOutputClosed
	}
	return nil
}

// Discard toglie l'output in attesa di un canale chiuso.
func (q *outQueue) Discard(ch uint32) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.removeLocked(ch)
}

// take toglie e restituisce l'output in attesa del canale, dopo che il pezzo dello stesso canale
// eventualmente in scrittura è stato scritto: chi lo spedisce a mano lo spedisce in ordine.
func (q *outQueue) take(ch uint32) []byte {
	q.mu.Lock()
	defer q.mu.Unlock()
	for q.inflight && q.inflightCh == ch && !q.closed {
		q.cond.Wait()
	}
	return q.removeLocked(ch)
}

func (q *outQueue) removeLocked(ch uint32) []byte {
	buf, ok := q.pending[ch]
	if !ok {
		return nil
	}
	q.total -= len(buf)
	delete(q.pending, ch)
	delete(q.since, ch)
	for i, c := range q.order {
		if c == ch {
			q.order = append(q.order[:i], q.order[i+1:]...)
			break
		}
	}
	q.unpauseLocked()
	return buf
}

// delivered: il pezzo preso da next è stato scritto (o la scrittura è fallita).
func (q *outQueue) delivered() {
	q.mu.Lock()
	q.inflight = false
	q.cond.Broadcast()
	q.mu.Unlock()
}

func (q *outQueue) unpauseLocked() {
	if q.paused && q.total < q.low {
		q.paused = false
		q.cond.Broadcast()
	}
}

func (q *outQueue) close() {
	q.mu.Lock()
	q.closed = true
	if q.wake != nil {
		q.wake()
		q.wake = nil
	}
	q.cond.Broadcast()
	q.mu.Unlock()
}

// Buffered è il totale in attesa (per i test).
func (q *outQueue) Buffered() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.total
}

// next aspetta il prossimo pezzo da spedire. ok=false a coda chiusa. Parte il primo canale, nell'ordine
// dei turni, che ha almeno early byte in attesa o che aspetta da delay; se nessuno è pronto il mittente
// dorme fino alla scadenza più vicina, e si sveglia prima se un canale arriva a early byte.
func (q *outQueue) next(ctx context.Context, delay time.Duration, sleep func(context.Context, time.Duration) error) (ch uint32, chunk []byte, ok bool) {
	for {
		q.mu.Lock()
		for len(q.order) == 0 && !q.closed {
			q.cond.Wait()
		}
		if q.closed {
			q.mu.Unlock()
			return 0, nil, false
		}
		now := q.now()
		idx := -1
		var wait time.Duration
		for i, c := range q.order {
			w := q.since[c].Add(delay).Sub(now)
			if len(q.pending[c]) >= q.early || w <= 0 {
				idx = i
				break
			}
			if i == 0 || w < wait {
				wait = w
			}
		}
		if idx < 0 {
			wctx, cancel := context.WithCancel(ctx)
			q.wake = cancel
			q.mu.Unlock()
			err := sleep(wctx, wait)
			woken := wctx.Err() != nil && ctx.Err() == nil
			cancel()
			q.mu.Lock()
			q.wake = nil
			q.mu.Unlock()
			if err != nil && !woken {
				return 0, nil, false
			}
			continue
		}
		ch = q.order[idx]
		buf := q.pending[ch]
		n := len(buf)
		if n > protocol.MaxOutputChunk {
			n = protocol.MaxOutputChunk
		}
		chunk = buf[:n:n]
		q.order = append(q.order[:idx], q.order[idx+1:]...)
		if n == len(buf) {
			delete(q.pending, ch)
			delete(q.since, ch)
		} else {
			// Il resto torna in fondo al turno: un canale che produce molto non affama gli altri.
			q.pending[ch] = append([]byte(nil), buf[n:]...)
			q.order = append(q.order, ch)
		}
		q.total -= n
		q.inflight, q.inflightCh = true, ch
		q.unpauseLocked()
		q.mu.Unlock()
		return ch, chunk, true
	}
}

// flushOutput spedisce l'output finché la coda non si chiude o la scrittura fallisce.
func flushOutput(ctx context.Context, cfg *Config, w *writer, q *outQueue) {
	for {
		ch, chunk, ok := q.next(ctx, cfg.OutputFlushDelay, cfg.Sleep)
		if !ok {
			return
		}
		err := w.writeType(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.FrameOutput, ch, chunk))
		q.delivered()
		if err != nil {
			q.close()
			return
		}
	}
}

// termOut è la connessione vista dai canali.
type termOut struct {
	ctx context.Context
	cfg *Config
	w   *writer
	q   *outQueue
}

func (o *termOut) Control(typ, re string, body any) error {
	frame, _, err := protocol.Encode(typ, re, body, o.cfg.Now())
	if err != nil {
		return err
	}
	// Anche a connessione in chiusura (session.closed «connector-shutdown»), ma mai per più di 5 s.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(o.ctx), 5*time.Second)
	defer cancel()
	return o.w.write(ctx, frame)
}

func (o *termOut) Output(ch uint32, data []byte) error { return o.q.Output(ch, data) }
func (o *termOut) Discard(ch uint32)                   { o.q.Discard(ch) }

// Flush spedisce subito, prima di tornare, l'output ancora in coda del canale, in frame da al massimo
// 64 KiB e dopo il pezzo che il mittente sta eventualmente scrivendo (ADR 0410 A9 punto 2): il client
// tmux è uscito da solo e session.closed non deve passare davanti alle ultime righe. Anche a
// connessione in chiusura, ma mai per più di 5 s, come Control.
func (o *termOut) Flush(ch uint32) {
	if o.q == nil {
		return
	}
	buf := o.q.take(ch)
	if len(buf) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(o.ctx), 5*time.Second)
	defer cancel()
	for len(buf) > 0 {
		n := min(len(buf), protocol.MaxOutputChunk)
		if err := o.w.writeType(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.FrameOutput, ch, buf[:n])); err != nil {
			return
		}
		buf = buf[n:]
	}
}
