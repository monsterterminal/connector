package opencode

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// sprintAll rende un valore in tutte le forme con cui potrebbe finire in un log o in un file.
func sprintAll(v any) string {
	raw, _ := json.Marshal(v)
	return fmt.Sprintf("%v %+v %#v %s", v, v, v, raw)
}

func TestServicePath(t *testing.T) {
	if got := ServicePath("/home/u", ""); got != "/home/u/.local/state/opencode/service.json" {
		t.Fatal(got)
	}
	if got := ServicePath("/home/u", "/stato"); got != "/stato/opencode/service.json" {
		t.Fatal(got)
	}
}

func TestReadService(t *testing.T) {
	dir := t.TempDir()
	p := writeServiceFile(t, dir, "http://127.0.0.1:4096/", 4242, "pw")
	svc, loose, err := ReadService(p)
	if err != nil || loose || svc.URL != "http://127.0.0.1:4096" || svc.PID != 4242 || svc.Version != "2.4.2" || svc.Password != "pw" {
		t.Fatalf("%+v %v %v", svc, loose, err)
	}
	if svc.Password.authorization() != "Basic b3BlbmNvZGU6cHc=" {
		t.Fatalf("authorization %q", svc.Password.authorization())
	}
	if s := sprintAll(svc); strings.Contains(s, `"pw"`) || strings.Contains(s, " pw ") || strings.Contains(s, ":pw") {
		t.Fatalf("la password è visibile: %s", s)
	}
	// Senza password: nessun header.
	p2 := writeServiceFile(t, filepath.Join(dir, "senza"), "http://localhost:1", 1, "")
	svc2, _, err := ReadService(p2)
	if err != nil || svc2.Password.authorization() != "" {
		t.Fatalf("%+v %v", svc2, err)
	}
	// File leggibile da altri: segnalato.
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, loose, err := ReadService(p); err != nil || !loose {
		t.Fatalf("permessi larghi non segnalati: %v %v", loose, err)
	}
	// Assente.
	if _, _, err := ReadService(filepath.Join(dir, "no.json")); err != ErrNoService {
		t.Fatalf("file assente: %v", err)
	}
	// Non locale, senza pid, non JSON.
	bad := []string{
		`{"url":"http://10.0.0.5:4096","pid":1}`,
		`{"url":"https://opencode.example","pid":1}`,
		`{"url":"http://127.0.0.1:4096"}`,
		`{"url":"ftp://127.0.0.1:4096","pid":1}`,
		`non json`,
	}
	for i, raw := range bad {
		q := filepath.Join(dir, fmt.Sprintf("bad%d.json", i))
		if err := os.WriteFile(q, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := ReadService(q); err == nil {
			t.Errorf("caso %d accettato: %s", i, raw)
		} else if strings.Contains(err.Error(), "10.0.0.5") && i == 0 {
			// L'host non locale può comparire: non è un segreto. Ma mai la password.
		}
	}
	// IPv6 loopback ammesso.
	q := filepath.Join(dir, "v6.json")
	_ = os.WriteFile(q, []byte(`{"url":"http://[::1]:4096","pid":1}`), 0o600)
	if _, _, err := ReadService(q); err != nil {
		t.Fatalf("::1 rifiutato: %v", err)
	}
}

func TestAlive(t *testing.T) {
	if !Alive(os.Getpid()) {
		t.Fatal("il processo corrente è vivo")
	}
	if Alive(0) || Alive(-1) || Alive(2147483000) {
		t.Fatal("pid inesistenti dati per vivi")
	}
}

func TestBackoff(t *testing.T) {
	b := &backoff{min: 1, max: 8, rnd: func() float64 { return 0.5 }}
	var got []int
	for range 6 {
		got = append(got, int(b.next()))
	}
	if fmt.Sprint(got) != "[1 2 4 8 8 8]" {
		t.Fatal(got)
	}
	b.reset()
	if b.next() != 1 {
		t.Fatal("reset")
	}
}

func TestEventsURL(t *testing.T) {
	if got := eventsURL("http://127.0.0.1:1"); got != "http://127.0.0.1:1/api/event?types=permission.asked&types=permission.replied" {
		t.Fatal(got)
	}
}
