// Misura con tmux vero (ADR 0410 A9 punto 10, D-A.5 del piano del lotto A): quali gesti muovono
// #{session_activity} e quali #{window_activity}. È la premessa della gamba (a) del punto 10
// (agents.ListActivity legge window_activity): l'aggancio di un client e il ridisegno chiesto dal
// connettore (refresh-client) NON devono muovere window_activity, l'output vero di un pannello sì. Il
// ridimensionamento si registra soltanto: muove la finestra e l'applicazione può ridisegnarsi (SIGWINCH),
// e per quello basta la gamba (b) (Tracker.NoteRedraw). Se questo test fallisce, la gamba (a) si ritira
// col revert del suo commit e resta la (b).
//
// L'attività di tmux ha la risoluzione del secondo: prima di ogni gesto si attende che l'orologio passi
// a un secondo nuovo, così un movimento si vede; dopo il gesto si attende un fatto (output sul canale,
// risposta, dimensione della finestra), mai un tempo fisso.
package terminal

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/monsterterminal/connector/internal/protocol"
)

// activity legge window_activity e session_activity della sessione, in secondi Unix.
func (r *rig) activity(name string) (window, session int64) {
	r.t.Helper()
	out, err := r.tmux("display-message", "-p", "-t", "="+name+":", "#{window_activity} #{session_activity}")
	if err != nil {
		r.t.Fatalf("display-message: %v %s", err, out)
	}
	w, s, ok := strings.Cut(out, " ")
	if !ok {
		r.t.Fatalf("attività illeggibile: %q", out)
	}
	var e1, e2 error
	window, e1 = strconv.ParseInt(w, 10, 64)
	session, e2 = strconv.ParseInt(s, 10, 64)
	if e1 != nil || e2 != nil {
		r.t.Fatalf("attività illeggibile: %q", out)
	}
	return window, session
}

// nuovoSecondo attende che l'orologio sia oltre il secondo after.
func nuovoSecondo(t *testing.T, after int64) {
	t.Helper()
	eventually(t, "un secondo nuovo", func() bool { return time.Now().Unix() > after })
}

func TestMisuraAttivitaDiTmuxDopoIGestiDelConnettore(t *testing.T) {
	r := newRig(t)
	r.newSession("misura", "-x", "100", "-y", "30")
	// Il prompt della shell è output vero: si aspetta che ci sia, prima di prendere il riferimento.
	eventually(t, "prompt della shell", func() bool {
		out, _ := r.tmux("capture-pane", "-p", "-t", "=misura:")
		return strings.TrimSpace(out) != ""
	})
	settle := func() (int64, int64) {
		w, s := r.activity("misura")
		nuovoSecondo(t, max(w, s, time.Now().Unix()))
		return w, s
	}

	// Aggancio di un client grande quanto la finestra più la barra di stato: la finestra non cambia.
	w0, s0 := settle()
	id := r.send(protocol.TypeSessionOpen, protocol.SessionOpen{Channel: 1, Session: "misura", Mode: protocol.ModeInteract, Cols: 100, Rows: 31})
	r.result(protocol.TypeSessionOpened, id, &protocol.SessionOpened{})
	eventually(t, "ridisegno dell'aggancio", func() bool { return len(r.out.out(1)) > 0 })
	if w := r.window("misura"); w != "100x30" {
		t.Fatalf("la finestra è cambiata all'aggancio: %s", w)
	}
	w1, s1 := r.activity("misura")
	t.Logf("aggancio: window_activity %d→%d, session_activity %d→%d", w0, w1, s0, s1)
	if w1 != w0 {
		t.Errorf("l'aggancio ha mosso window_activity (%d→%d): la gamba (a) non regge", w0, w1)
	}

	// session.refresh: refresh-client sul client del canale.
	w1, s1 = settle()
	before := len(r.out.out(1))
	r.result(protocol.TypeSessionRefreshResult, r.send(protocol.TypeSessionRefresh, protocol.ChannelBody{Channel: 1}), &protocol.ChannelBody{})
	eventually(t, "output del ridisegno", func() bool { return len(r.out.out(1)) > before })
	w2, s2 := r.activity("misura")
	t.Logf("ridisegno: window_activity %d→%d, session_activity %d→%d", w1, w2, s1, s2)
	if w2 != w1 {
		t.Errorf("il ridisegno ha mosso window_activity (%d→%d): la gamba (a) non regge", w1, w2)
	}

	// session.resize: si registra soltanto (vedi l'intestazione).
	w2, s2 = settle()
	r.send(protocol.TypeSessionResize, protocol.SessionResize{Channel: 1, Cols: 90, Rows: 26})
	eventually(t, "finestra a 90x25", func() bool { return r.window("misura") == "90x25" })
	w3, s3 := r.activity("misura")
	t.Logf("ridimensionamento: window_activity %d→%d, session_activity %d→%d", w2, w3, s2, s3)

	// Output vero del pannello: window_activity si muove.
	w3, _ = settle()
	r.m.Input(1, []byte("echo misura-$((6*7))\r"))
	eventually(t, "output del comando", func() bool { return strings.Contains(r.out.out(1), "misura-42") })
	eventually(t, "window_activity dopo l'output", func() bool { w, _ := r.activity("misura"); return w > w3 })
}
