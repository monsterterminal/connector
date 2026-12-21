package agents

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/monsterterminal/connector/internal/protocol"
)

// Livello generico (ADR 0410 D3, spec §1.21): una sessione senza adattatore da AdapterQuiet passa in
// attende-input («sconosciuto») quando l'output resta fermo oltre la soglia, e torna a lavora quando
// riprende. L'attività si legge da tmux, mai l'output.
//
// Dagli emendamenti di ADR 0410 A9 punto 10 (collaudo L4 del 21/12/2026):
//   - il ridisegno chiesto dal connettore (aggancio, session.refresh, session.resize: NoteRedraw) non
//     conta come attività: un campione che cade entro RedrawGrace da un ridisegno non vale, si tiene
//     l'ultimo accettato;
//   - una sessione che un adattatore ha seguito non passa al livello generico allo scadere di
//     AdapterQuiet: resta col nome dell'ultimo adattatore, «inattivo» (la vista dice «silenzioso da…»),
//     e torna a «lavora» con lo stesso nome quando l'output riprende, sempre con source idle-timer.
//     Fa eccezione la sessione chiusa dall'adattatore stesso (SessionEnd → inattivo): l'agente è uscito
//     e la sessione torna al livello generico come prima.
type IdleConfig struct {
	Tmux         string        // eseguibile di tmux; vuoto = "tmux"
	Socket       string        // socket del server tmux (-S); vuoto = quello di default
	Interval     time.Duration // ogni quanto si guarda; zero = 30 s
	AdapterQuiet time.Duration // da quanto un adattatore deve tacere; zero = 30 min
}

// Thresholds sono le soglie della configurazione dell'host (§1.11), aggiornabili.
type Thresholds struct {
	mu         sync.Mutex
	def        time.Duration
	perSession map[string]time.Duration
}

// NewThresholds parte dalla soglia di default della spec, 5 minuti.
func NewThresholds() *Thresholds {
	return &Thresholds{def: 5 * time.Minute, perSession: map[string]time.Duration{}}
}

// Set applica la configurazione dell'host.
func (th *Thresholds) Set(c protocol.HostConfig) {
	th.mu.Lock()
	defer th.mu.Unlock()
	if c.DefaultIdleThresholdSeconds > 0 {
		th.def = time.Duration(c.DefaultIdleThresholdSeconds) * time.Second
	}
	th.perSession = map[string]time.Duration{}
	for s, v := range c.SessionIdleThresholds {
		th.perSession[s] = time.Duration(v) * time.Second
	}
}

// For è la soglia della sessione.
func (th *Thresholds) For(session string) time.Duration {
	th.mu.Lock()
	defer th.mu.Unlock()
	if d, ok := th.perSession[session]; ok {
		return d
	}
	return th.def
}

// RedrawGrace è la finestra dopo un ridisegno chiesto dal connettore in cui l'attività di tmux non conta.
const RedrawGrace = 2 * time.Second

// NoteRedraw annota che il connettore sta per far ridisegnare la sessione (aggancio di un canale,
// session.refresh, session.resize): l'attività che tmux segna in quell'istante non è dell'agente.
// Va chiamata PRIMA del comando, così il ridisegno cade nella finestra [secondo dell'annotazione,
// annotazione + RedrawGrace].
func (t *Tracker) NoteRedraw(session string) {
	if !protocol.IsSessionName(session) {
		return
	}
	t.mu.Lock()
	t.redraws[session] = t.now()
	t.mu.Unlock()
}

// acceptActivity filtra un campione di attività: un campione più recente dell'ultimo accettato che cade
// nella finestra di un ridisegno del connettore non vale, e resta l'ultimo accettato; ogni altro
// campione vale così com'è. Una sessione senza campioni accettati prende il primo (è appena nata o
// appena vista: è il comportamento di prima).
func (t *Tracker) acceptActivity(session string, at time.Time) time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	prev, hasPrev := t.activity[session]
	if r, ok := t.redraws[session]; ok && hasPrev && at.After(prev) &&
		!at.Before(r.Truncate(time.Second)) && !at.After(r.Add(RedrawGrace)) {
		return prev
	}
	t.activity[session] = at
	return at
}

func (t *Tracker) isQuiet(session string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.quiet[session]
}

func (t *Tracker) setQuiet(session string, on bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if on {
		t.quiet[session] = true
	} else {
		delete(t.quiet, session)
	}
}

// SessionActivity è una sessione tmux con l'istante dell'ultima attività.
type SessionActivity struct {
	Name     string
	Activity time.Time
}

// ListActivity legge le sessioni dal server tmux. Senza server l'elenco è vuoto.
func ListActivity(ctx context.Context, tmux, socket string) []SessionActivity {
	return listWindowActivity(ctx, tmux, socket)
}

// listWindowActivity è la gamba (a) di ADR 0410 A9 punto 10 (D-A.5 del piano del lotto A): l'attività
// di una sessione è il massimo di window_activity delle sue finestre, non session_activity. L'attesa:
// tmux muove session_activity anche quando un client si aggancia o chiede un ridisegno (refresh-client),
// cioè per i gesti del connettore, mentre window_activity si muove solo con l'output dei pannelli. La
// misura con tmux vero sta in internal/terminal/activity_misura_test.go: se smentisse l'attesa, questa
// funzione si ritira col revert del suo commit e resta la sola gamba (b) (Tracker.NoteRedraw).
func listWindowActivity(ctx context.Context, tmux, socket string) []SessionActivity {
	if tmux == "" {
		tmux = "tmux"
	}
	args := []string{"list-windows", "-a", "-F", "#{session_name}\t#{window_activity}"}
	if socket != "" {
		args = append([]string{"-S", socket}, args...)
	}
	out, err := exec.CommandContext(ctx, tmux, args...).Output()
	if err != nil {
		return nil
	}
	res := []SessionActivity{} // non nil: «letto, nessuna sessione» è diverso da «tmux non risponde»
	index := map[string]int{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		name, at, ok := strings.Cut(line, "\t")
		if !ok || !protocol.IsSessionName(name) {
			continue
		}
		sec, err := strconv.ParseInt(at, 10, 64)
		if err != nil {
			continue
		}
		when := time.Unix(sec, 0)
		if i, seen := index[name]; seen {
			if when.After(res[i].Activity) {
				res[i].Activity = when
			}
			continue
		}
		index[name] = len(res)
		res = append(res, SessionActivity{Name: name, Activity: when})
	}
	return res
}

// CheckIdle applica una lettura dell'attività: la logica del timer, senza tmux né attese. Con una
// lettura riuscita (sessions non nil) le sessioni che non ci sono più si dimenticano: stato, modalità
// e resoconto (ADR 0410 A7: la lista dei compiti si cancella con la sessione). Con nil (tmux non ha
// risposto) non si dimentica nulla.
func (t *Tracker) CheckIdle(sessions []SessionActivity, th *Thresholds, adapterQuiet time.Duration) error {
	now := t.now()
	if sessions != nil {
		alive := map[string]bool{}
		for _, s := range sessions {
			alive[s.Name] = true
		}
		var gone []string
		t.mu.Lock()
		for name := range t.last {
			if !alive[name] {
				gone = append(gone, name)
				delete(t.last, name)
				delete(t.adapterSeen, name)
				delete(t.modes, name)
				delete(t.redraws, name)
				delete(t.activity, name)
				delete(t.quiet, name)
			}
		}
		t.mu.Unlock()
		if t.Summaries != nil {
			for _, name := range gone {
				t.Summaries.Forget(name)
			}
		}
	}
	for _, s := range sessions {
		activity := t.acceptActivity(s.Name, s.Activity)
		if t.adapterActiveSince(s.Name, now.Add(-adapterQuiet)) {
			continue // la sessione la segue un adattatore
		}
		idle := now.Sub(activity) >= th.For(s.Name)
		last, ok := t.lastState(s.Name)
		quiet := t.isQuiet(s.Name)
		if ok && last.agent != protocol.AgentGeneric && (quiet || last.state != protocol.StateIdle) {
			// L'adattatore tace da AdapterQuiet: resta il suo nome (A9 punto 10), nessun campo nuovo.
			switch {
			case idle && !quiet:
				if _, err := t.Apply(s.Name, last.agent, protocol.StateIdle, protocol.SourceIdle, ""); err != nil {
					return err
				}
				t.setQuiet(s.Name, true)
			case !idle && quiet:
				if _, err := t.Apply(s.Name, last.agent, protocol.StateWorking, protocol.SourceIdle, ""); err != nil {
					return err
				}
				t.setQuiet(s.Name, false)
			}
			continue
		}
		genericWaiting := ok && last.agent == protocol.AgentGeneric && last.state == protocol.StateWaiting
		switch {
		case idle && !genericWaiting:
			if _, err := t.Apply(s.Name, protocol.AgentGeneric, protocol.StateWaiting, protocol.SourceIdle, protocol.WaitUnknown); err != nil {
				return err
			}
		case !idle && genericWaiting:
			if _, err := t.Apply(s.Name, protocol.AgentGeneric, protocol.StateWorking, protocol.SourceIdle, ""); err != nil {
				return err
			}
		}
	}
	return nil
}

// WatchIdle guarda le sessioni finché ctx non termina.
func (t *Tracker) WatchIdle(ctx context.Context, cfg IdleConfig, th *Thresholds) {
	if cfg.Interval <= 0 {
		cfg.Interval = 30 * time.Second
	}
	if cfg.AdapterQuiet <= 0 {
		cfg.AdapterQuiet = 30 * time.Minute
	}
	tick := time.NewTicker(cfg.Interval)
	defer tick.Stop()
	for {
		lctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		sessions := ListActivity(lctx, cfg.Tmux, cfg.Socket)
		cancel()
		if err := t.CheckIdle(sessions, th, cfg.AdapterQuiet); err != nil {
			t.log.Warn("timer di inattività", "errore", err.Error())
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
