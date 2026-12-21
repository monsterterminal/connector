// Gamba (a) di ADR 0410 A9 punto 10: l'attività di una sessione è il massimo di window_activity delle sue
// finestre (list-windows -a). Qui un tmux finto stampa righe fisse: si prova il comando chiesto e
// l'aggregazione; la misura con tmux vero sta in internal/terminal/activity_misura_test.go.
package agents

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestListActivityMassimoDelleFinestre(t *testing.T) {
	dir := shortDir(t)
	args := filepath.Join(dir, "args")
	fake := filepath.Join(dir, "tmux")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" > '" + args + "'\n" +
		"printf 'lavoro\\t100\\nlavoro\\t250\\naltra\\t50\\nlavoro\\t200\\nnome:rotto\\t9\\nnumero\\tabc\\nsenza-tab\\n'\n"
	if err := os.WriteFile(fake, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	got := ListActivity(context.Background(), fake, "/tmp/sock")
	want := []SessionActivity{{Name: "lavoro", Activity: time.Unix(250, 0)}, {Name: "altra", Activity: time.Unix(50, 0)}}
	if len(got) != len(want) {
		t.Fatalf("sessioni %+v, attese %+v", got, want)
	}
	for i := range want {
		if got[i].Name != want[i].Name || !got[i].Activity.Equal(want[i].Activity) {
			t.Fatalf("sessione %d: %+v, attesa %+v", i, got[i], want[i])
		}
	}
	raw, err := os.ReadFile(args)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "-S /tmp/sock list-windows -a -F #{session_name}\t#{window_activity}\n" {
		t.Fatalf("argomenti di tmux %q", raw)
	}
	// tmux che non risponde: nil, diverso da «nessuna sessione».
	if got := ListActivity(context.Background(), filepath.Join(dir, "manca"), ""); got != nil {
		t.Fatalf("tmux assente: %+v, atteso nil", got)
	}
}
