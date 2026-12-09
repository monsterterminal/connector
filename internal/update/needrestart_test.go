// Corrispondenza (asse B) fra le due scritture del file di needrestart: ADR 0438 (updater root),
// PR #50 (render_needrestart_conf di packaging/install.sh), verbale 9/12/2026. La resa del Go deve
// essere BYTE PER BYTE quella dello script, che qui si esegue davvero; poi la scrittura in una
// cartella temporanea: modo 0644, contenuto, idempotenza, niente .new rimasto, cartella creata.
package update

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestRenderNeedrestartConfComeInstallSh(t *testing.T) {
	cmd := exec.Command("sh", "-c", `. "$1" && render_needrestart_conf`, "sh", "../../packaging/install.sh")
	cmd.Env = append(os.Environ(), "MT_INSTALL_SOURCED=1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	want, err := cmd.Output()
	if err != nil {
		t.Fatalf("render_needrestart_conf di install.sh: %v\n%s", err, stderr.String())
	}
	got := RenderNeedrestartConf(ServiceName)
	if !bytes.Equal(got, want) {
		t.Fatalf("resa diversa da install.sh\nGo:\n%q\ninstall.sh:\n%q", got, want)
	}
	// La regola è quella dell'unità esatta, ancorata, con valore 0: e una sola.
	rule := `$nrconf{override_rc}{qr(^monsterterminal-connector\.service$)} = 0;` + "\n"
	if !bytes.HasSuffix(got, []byte(rule)) || bytes.Count(got, []byte("$nrconf")) != 2 {
		t.Fatalf("regola attesa %q come unica assegnazione in:\n%s", rule, got)
	}
}

func TestWriteNeedrestartConf(t *testing.T) {
	old := syscall.Umask(0o077) // come l'unità dell'updater (UMask=0077)
	t.Cleanup(func() { syscall.Umask(old) })
	base := t.TempDir()
	dir := filepath.Join(base, "needrestart", "conf.d") // nessuna delle due esiste
	f := filepath.Join(dir, "monsterterminal-connector.conf")

	changed, err := WriteNeedrestartConf(dir, ServiceName)
	if err != nil || !changed {
		t.Fatalf("prima scrittura: changed=%v err=%v", changed, err)
	}
	for _, d := range []string{filepath.Dir(dir), dir} {
		if st, err := os.Stat(d); err != nil || st.Mode().Perm() != 0o755 {
			t.Fatalf("cartella %s: %v %v, attesa 0755", d, st, err)
		}
	}
	st, err := os.Lstat(f)
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0o644 {
		t.Fatalf("file %s: %v %v, atteso regolare 0644", f, st, err)
	}
	got, _ := os.ReadFile(f)
	if !bytes.Equal(got, RenderNeedrestartConf(ServiceName)) {
		t.Fatalf("contenuto %q", got)
	}
	noNew := func() {
		t.Helper()
		if _, err := os.Lstat(f + NewSuffix); !os.IsNotExist(err) {
			t.Fatal(".new rimasto dopo la scrittura")
		}
	}
	noNew()
	before := st.ModTime()

	// Seconda chiamata: identico, nessuna riscrittura.
	changed, err = WriteNeedrestartConf(dir, ServiceName)
	if err != nil || changed {
		t.Fatalf("seconda scrittura: changed=%v err=%v", changed, err)
	}
	if st2, _ := os.Lstat(f); !os.SameFile(st, st2) || !st2.ModTime().Equal(before) {
		t.Fatal("file riscritto anche se identico")
	}
	noNew()

	// Contenuto diverso o modo diverso: si riscrive.
	if err := os.WriteFile(f, []byte("# a mano\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if changed, err := WriteNeedrestartConf(dir, ServiceName); err != nil || !changed {
		t.Fatalf("contenuto diverso: changed=%v err=%v", changed, err)
	}
	if err := os.Chmod(f, 0o600); err != nil {
		t.Fatal(err)
	}
	if changed, err := WriteNeedrestartConf(dir, ServiceName); err != nil || !changed {
		t.Fatalf("modo 0600: changed=%v err=%v", changed, err)
	}
	if st, _ := os.Lstat(f); st.Mode().Perm() != 0o644 {
		t.Fatalf("modo dopo la riscrittura %v", st.Mode().Perm())
	}

	// Un symlink al posto del file si sostituisce, non si segue.
	victim := filepath.Join(base, "vittima")
	if err := os.WriteFile(victim, []byte("intatto"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(f)
	if err := os.Symlink(victim, f); err != nil {
		t.Fatal(err)
	}
	if changed, err := WriteNeedrestartConf(dir, ServiceName); err != nil || !changed {
		t.Fatalf("symlink: changed=%v err=%v", changed, err)
	}
	if v, _ := os.ReadFile(victim); string(v) != "intatto" {
		t.Fatalf("il symlink è stato seguito: %q", v)
	}
	if st, _ := os.Lstat(f); !st.Mode().IsRegular() {
		t.Fatal("il symlink non è stato sostituito da un file regolare")
	}
	noNew()
}

func TestWriteNeedrestartConfErrori(t *testing.T) {
	base := t.TempDir()
	// La cartella è un file.
	asFile := filepath.Join(base, "conf.d")
	if err := os.WriteFile(asFile, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteNeedrestartConf(asFile, ServiceName); err == nil || !strings.Contains(err.Error(), "non è una cartella") {
		t.Fatalf("cartella che è un file: %v", err)
	}
	// Un antenato è un file.
	if _, err := WriteNeedrestartConf(filepath.Join(asFile, "sotto"), ServiceName); err == nil {
		t.Fatal("antenato che è un file: nessun errore")
	}
}
