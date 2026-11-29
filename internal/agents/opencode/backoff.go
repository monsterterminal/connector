package opencode

import (
	"math/rand/v2"
	"time"
)

// backoff è l'attesa fra due tentativi verso il servizio locale: da min a max raddoppiando, con una
// variazione casuale del ±20%. Copia minima di transport.Backoff (decisione del Decisore 29/11:
// niente refactor di transport per questo lotto).
type backoff struct {
	min, max time.Duration
	attempt  int
	rnd      func() float64 // in [0,1); sostituibile nei test
}

func (b *backoff) next() time.Duration {
	d := b.min
	for i := 0; i < b.attempt && d < b.max; i++ {
		d *= 2
	}
	if d > b.max {
		d = b.max
	}
	b.attempt++
	r := rand.Float64
	if b.rnd != nil {
		r = b.rnd
	}
	return time.Duration(float64(d) * (1 + 0.2*(2*r()-1)))
}

func (b *backoff) reset() { b.attempt = 0 }
