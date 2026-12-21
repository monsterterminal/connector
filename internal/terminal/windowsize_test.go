// window-size largest e client orfani su un tmux vero (ADR 0410 A9 punto 3, collaudo L4 del 21/12/2026):
// un client piccolo non restringe la finestra per gli altri, il telefono con fitRows vede il fondo dove
// sta il cursore (condizione del BOSS), la scelta dell'utente non si tocca, e il client tmux di un canale
// chiuso o caduto non resta agganciato.
package terminal

import (
	"bytes"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/monsterterminal/connector/internal/protocol"
)

// lockedBuf raccoglie il log del gestore in modo sicuro fra goroutine.
type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func (r *rig) windowSizeOf(name string) string {
	r.t.Helper()
	out, _ := r.tmux("show-options", "-wqv", "-t", "="+name+":", "window-size")
	return out
}

func (r *rig) openPC(ch uint32, session string, create bool, cols, rows int) {
	r.t.Helper()
	id := r.send(protocol.TypeSessionOpen, protocol.SessionOpen{Channel: ch, Session: session, Create: create, Mode: protocol.ModeInteract, Cols: cols, Rows: rows})
	r.result(protocol.TypeSessionOpened, id, &protocol.SessionOpened{})
}

// Un PC piccolo senza fitRows, agganciato dopo uno grande e anche quando scrive (diventa il client più
// recente), non restringe la finestra: con window-size largest resta alla misura del più grande.
// L'opzione è per finestra, mai globale; nel log una volta per sessione.
func TestWindowSizeLargestIlPCPiccoloNonRestringe(t *testing.T) {
	r := newRig(t)
	logs := &lockedBuf{}
	r.m.cfg.Logger = slog.New(slog.NewTextHandler(logs, nil))
	r.newSession("ssh2", "-x", "150", "-y", "40")
	r.openPC(1, "ssh2", false, 150, 41)
	r.openPC(2, "ssh2", false, 80, 20)
	if c := r.client(2); !strings.HasPrefix(c, "80x20 ") {
		t.Fatalf("client del PC piccolo %q, atteso 80x20", c)
	}
	r.m.Input(2, []byte("echo piccolo-$((40+2))\r"))
	eventually(t, "output del PC piccolo", func() bool { return strings.Contains(r.out.out(2), "piccolo-42") })
	if w := r.window("ssh2"); w != "150x40" {
		t.Fatalf("finestra %s, attesa 150x40: il PC piccolo l'ha ristretta", w)
	}
	if v := r.windowSizeOf("ssh2"); v != "largest" {
		t.Fatalf("window-size della finestra %q, atteso largest", v)
	}
	if g, _ := r.tmux("show-options", "-gwv", "window-size"); g != "latest" {
		t.Fatalf("window-size globale %q: il connettore non deve toccarla (mai -g)", g)
	}
	if n := strings.Count(logs.String(), "window-size largest"); n != 1 {
		t.Fatalf("righe di log su window-size: %d, attesa 1 per sessione\n%s", n, logs.String())
	}

	// Sessione creata dal connettore: largest dalla nascita, su tutte le finestre aperte dopo al
	// prossimo session.open.
	r.openPC(3, "nuova", true, 100, 30)
	if v := r.windowSizeOf("nuova"); v != "largest" {
		t.Fatalf("window-size della sessione creata %q, atteso largest", v)
	}
	if _, err := r.tmux("new-window", "-t", "=nuova"); err != nil {
		t.Fatal(err)
	}
	r.openPC(4, "nuova", false, 100, 30)
	ids, _ := r.tmux("list-windows", "-t", "=nuova", "-F", "#{window_id}")
	for _, id := range strings.Fields(ids) {
		if v, _ := r.tmux("show-options", "-wqv", "-t", id, "window-size"); v != "largest" {
			t.Fatalf("finestra %s: window-size %q, atteso largest", id, v)
		}
	}
}

// Condizione del BOSS (A9 punto 3): il telefono con fitRows di 20 righe su una finestra 150x40 segue il
// cursore, cioè riceve le righe in fondo dove sta la riga d'inserimento dell'agente. tmux disegna a un
// client più basso della finestra solo la porzione visibile, che segue il cursore: se il telefono
// restasse sulle prime righe, l'ultima riga prodotta (alla riga 39) non gli arriverebbe.
func TestIlTelefonoVedeIlFondo(t *testing.T) {
	r := newRig(t)
	if !r.m.ignoreSize() {
		t.Skip("tmux senza ignore-size (< 3.2)")
	}
	r.newSession("ssh2", "-x", "150", "-y", "40")
	r.openPC(1, "ssh2", false, 150, 41)
	if op := r.phone(2, "ssh2", 20); op.Cols != 150 || op.Rows != 20 || op.FitRows != protocol.FitRowsClient {
		t.Fatalf("session.opened del telefono %+v, atteso 150x20 con fitRows client", op)
	}
	if v := r.windowSizeOf("ssh2"); v != "largest" {
		t.Fatalf("window-size %q, atteso largest", v)
	}
	// «riga-100» e «fondo-42» compaiono solo nell'output del comando, non nella riga digitata.
	r.m.Input(1, []byte("seq 1 100 | sed 's/^/riga-/'; echo fondo-$((6*7))\r"))
	eventually(t, "l'ultima riga prodotta sul computer", func() bool { return strings.Contains(r.out.out(1), "fondo-42") })
	eventually(t, "l'ultima riga prodotta sul telefono", func() bool {
		o := r.out.out(2)
		return strings.Contains(o, "riga-100") && strings.Contains(o, "fondo-42")
	})
	// Il fondo è davvero fuori dalle prime 19 righe che il telefono vedrebbe senza seguire il cursore.
	cy, _ := r.tmux("display-message", "-p", "-t", "=ssh2:", "#{cursor_y}")
	if y, err := strconv.Atoi(cy); err != nil || y < 20 {
		t.Fatalf("cursore alla riga %q: la prova richiede il cursore sotto la porzione iniziale del telefono", cy)
	}
	if w := r.window("ssh2"); w != "150x40" {
		t.Fatalf("finestra %s, attesa 150x40", w)
	}
}

// La scelta dell'utente non si tocca: window-size impostata a mano sulla finestra resta; con un valore
// globale diverso dal default nel suo tmux.conf le finestre non si toccano affatto.
func TestOpzioneDellUtenteRispettata(t *testing.T) {
	r := newRig(t)
	r.newSession("mia", "-x", "150", "-y", "40")
	if _, err := r.tmux("set-option", "-w", "-t", "=mia:", "window-size", "smallest"); err != nil {
		t.Fatal(err)
	}
	r.openPC(1, "mia", false, 150, 41)
	if v := r.windowSizeOf("mia"); v != "smallest" {
		t.Fatalf("window-size %q: la scelta dell'utente (smallest) è stata cambiata", v)
	}

	// Un globale diverso dal default (qui smallest: con manual tmux 3.4 in CI esce «server exited
	// unexpectedly» alla new-session, è un difetto di tmux, non del connettore).
	if _, err := r.tmux("set-option", "-gw", "window-size", "smallest"); err != nil {
		t.Fatal(err)
	}
	r.openPC(2, "altra", true, 100, 30)
	if v := r.windowSizeOf("altra"); v != "" {
		t.Fatalf("window-size della finestra %q: con il globale dell'utente (smallest) non va impostata", v)
	}
	if g, _ := r.tmux("show-options", "-gwv", "window-size"); g != "smallest" {
		t.Fatalf("window-size globale %q, atteso smallest", g)
	}
}

// Client orfano (A9 punto 3): chiuso il canale dal backend o caduta la connessione, il client tmux del
// canale non resta agganciato a tenere la misura della finestra; la sessione resta viva.
func TestClientOrfanoChiuso(t *testing.T) {
	r := newRig(t)
	clients := func() string { out, _ := r.tmux("list-clients", "-t", "=orfano"); return out }
	r.openPC(1, "orfano", true, 100, 30)
	r.client(1)
	r.send(protocol.TypeSessionClose, protocol.SessionClose{Channel: 1})
	eventually(t, "client staccato dopo session.close", func() bool { return clients() == "" })

	r.openPC(2, "orfano", false, 80, 10)
	r.openPC(3, "orfano", false, 120, 30)
	r.client(2)
	r.client(3)
	r.m.Detach(false)
	eventually(t, "client staccati dopo la caduta", func() bool { return clients() == "" })
	if _, err := r.tmux("has-session", "-t", "=orfano"); err != nil {
		t.Fatal("la sessione non è sopravvissuta")
	}
}
