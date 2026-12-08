// Piano di Codex dal rollout (ADR 0410 A7 decisione 2, piano L1 D6). Fixture costruita dalle fonti
// lette l'8/12/2026: codex-rs/protocol/src/plan_tool.rs (UpdatePlanArgs, StepStatus snake_case),
// codex-rs/protocol/src/models.rs (ResponseItem::FunctionCall {name, arguments, call_id}),
// codex-rs/history/src/rollout_payload.rs (type ∈ session_meta, response_item, event_msg,
// turn_context, compacted) e le righe lette sul banco in Fase 0 §3.5. La forma vera di un rollout
// 0.172 con update_plan si confronta nel collaudo L4 su srv2062366.
package agents

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/monsterterminal/connector/internal/protocol"
)

const rolloutFixture = `{"timestamp":"2026-12-08T10:00:00.000Z","type":"session_meta","payload":{"id":"019a","timestamp":"2026-12-08T10:00:00.000Z","cwd":"/home/u/prj","originator":"codex_cli_rs","cli_version":"0.172.0"}}
{"timestamp":"2026-12-08T10:00:01.000Z","type":"turn_context","payload":{"cwd":"/home/u/prj","approval_policy":"on-request","model":"gpt-5.1-codex"}}
{"timestamp":"2026-12-08T10:00:02.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"MARCATORE-PROMPT"}]}}
{"timestamp":"2026-12-08T10:00:03.000Z","type":"response_item","payload":{"type":"function_call","name":"update_plan","arguments":"{\"explanation\":\"prima\",\"plan\":[{\"step\":\"Leggere il codice\",\"status\":\"completed\"},{\"step\":\"Scrivere il test\",\"status\":\"in_progress\"},{\"step\":\"Aprire la PR\",\"status\":\"pending\"}]}","call_id":"call_1"}}
{"timestamp":"2026-12-08T10:00:04.000Z","type":"response_item","payload":{"type":"function_call_output","call_id":"call_1","output":"Plan updated"}}
{"timestamp":"2026-12-08T10:00:05.000Z","type":"event_msg","payload":{"type":"task_started","turn_id":"t1"}}
{"timestamp":"2026-12-08T10:00:06.000Z","type":"response_item","payload":{"type":"custom_tool_call","name":"apply_patch","input":"*** Begin Patch","call_id":"call_2"}}
{"timestamp":"2026-12-08T10:00:07.000Z","type":"response_item","payload":{"type":"function_call","name":"update_plan","arguments":"{\"plan\":[{\"step\":\"Leggere il codice\",\"status\":\"completed\"},{\"step\":\"Scrivere il test\",\"status\":\"completed\"},{\"step\":\"Aprire la PR\",\"status\":\"in_progress\"},{\"step\":\"  \",\"status\":\"pending\"},{\"step\":\"Festeggiare\",\"status\":\"boh\"}]}","call_id":"call_3"}}
{"timestamp":"2026-12-08T10:00:08.000Z","type":"event_msg","payload":{"type":"token_count","info":null}}
`

func scriviRollout(t *testing.T, root, name, body string) string {
	t.Helper()
	dir := filepath.Join(root, "2026", "12", "08")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// L'ultimo update_plan vince; i passi vuoti si saltano; uno stato ignoto diventa pending (lo schema è
// chiuso); il prompt dell'utente nel rollout non entra in nessuna voce.
func TestPianoCodexUltimoUpdatePlan(t *testing.T) {
	root := filepath.Join(t.TempDir(), "sessions")
	p := scriviRollout(t, root, "rollout-2026-12-08T10-00-00-019a.jsonl", rolloutFixture)
	items, found, err := ReadCodexPlan(p, root)
	if err != nil || !found {
		t.Fatalf("found %v err %v", found, err)
	}
	want := []protocol.SummaryItem{
		{Title: "Leggere il codice", Status: protocol.ItemCompleted},
		{Title: "Scrivere il test", Status: protocol.ItemCompleted},
		{Title: "Aprire la PR", Status: protocol.ItemInProgress},
		{Title: "Festeggiare", Status: protocol.ItemPending},
	}
	if len(items) != len(want) {
		t.Fatalf("voci %+v", items)
	}
	for i := range want {
		if items[i] != want[i] {
			t.Errorf("voce %d: %+v, attesa %+v", i, items[i], want[i])
		}
		if strings.Contains(items[i].Title, "MARCATORE") {
			t.Fatal("il prompt dell'utente nel piano")
		}
	}
	if err := (protocol.AgentSummary{Session: "s", Agent: protocol.AgentCodex, Kind: protocol.SummaryPlan, Items: items, Source: protocol.SummarySourceRollout}).Validate(); err != nil {
		t.Fatal(err)
	}
}

// event_msg plan_update (se Codex lo persiste) vale quanto il function_call: l'ultimo in ordine di file.
func TestPianoCodexEventMsgPlanUpdate(t *testing.T) {
	root := filepath.Join(t.TempDir(), "sessions")
	body := rolloutFixture + `{"timestamp":"2026-12-08T10:00:09.000Z","type":"event_msg","payload":{"type":"plan_update","explanation":null,"plan":[{"step":"Tutto fatto","status":"completed"}]}}` + "\n"
	p := scriviRollout(t, root, "r.jsonl", body)
	items, found, err := ReadCodexPlan(p, root)
	if err != nil || !found || len(items) != 1 || items[0].Title != "Tutto fatto" || items[0].Status != protocol.ItemCompleted {
		t.Fatalf("%+v %v %v", items, found, err)
	}
}

// Senza update_plan: found=false; arguments non JSON: la riga si salta; righe spezzate o non JSON non
// fermano la lettura.
func TestPianoCodexAssenteOMalformato(t *testing.T) {
	root := filepath.Join(t.TempDir(), "sessions")
	p := scriviRollout(t, root, "a.jsonl", `{"type":"session_meta","payload":{"id":"x"}}`+"\n"+`non json`+"\n"+`{"type":"response_item","payload":{"type":"function_call","name":"update_plan","arguments":"{non json","call_id":"c"}}`+"\n")
	items, found, err := ReadCodexPlan(p, root)
	if err != nil || found || items != nil {
		t.Fatalf("%+v %v %v", items, found, err)
	}
}

// La guardia del percorso (D6): fuori dalla cartella delle sessioni, o dentro per symlink verso fuori,
// si rifiuta; percorso vuoto o radice vuota idem; una cartella non è un rollout.
func TestPianoCodexGuardiaDelPercorso(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "sessions")
	fuori := filepath.Join(base, "fuori.jsonl")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fuori, []byte(rolloutFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadCodexPlan(fuori, root); err != ErrRolloutOutsideRoot {
		t.Fatalf("fuori dalla radice: %v", err)
	}
	link := filepath.Join(root, "link.jsonl")
	if err := os.Symlink(fuori, link); err != nil {
		t.Skip("symlink non disponibili:", err)
	}
	if _, _, err := ReadCodexPlan(link, root); err != ErrRolloutOutsideRoot {
		t.Fatalf("symlink verso fuori: %v", err)
	}
	if _, _, err := ReadCodexPlan("", root); err == nil {
		t.Fatal("percorso vuoto accettato")
	}
	if _, _, err := ReadCodexPlan(fuori, ""); err == nil {
		t.Fatal("radice vuota accettata")
	}
	if _, _, err := ReadCodexPlan(root, filepath.Dir(root)); err == nil {
		t.Fatal("una cartella accettata come rollout")
	}
	if _, _, err := ReadCodexPlan(filepath.Join(root, "manca.jsonl"), root); err == nil {
		t.Fatal("file assente accettato")
	}
}

// Di un rollout grande si legge solo la coda (256 KiB): il piano in fondo si trova, quello in testa no.
func TestPianoCodexSoloLaCoda(t *testing.T) {
	root := filepath.Join(t.TempDir(), "sessions")
	var b strings.Builder
	b.WriteString(`{"type":"response_item","payload":{"type":"function_call","name":"update_plan","arguments":"{\"plan\":[{\"step\":\"in testa\",\"status\":\"pending\"}]}","call_id":"c0"}}` + "\n")
	riga := `{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"` + strings.Repeat("x", 1000) + `"}]}}` + "\n"
	for b.Len() < maxRolloutTail+100_000 {
		b.WriteString(riga)
	}
	b.WriteString(`{"type":"response_item","payload":{"type":"function_call","name":"update_plan","arguments":"{\"plan\":[{\"step\":\"in coda\",\"status\":\"completed\"}]}","call_id":"c9"}}` + "\n")
	p := scriviRollout(t, root, "grande.jsonl", b.String())
	items, found, err := ReadCodexPlan(p, root)
	if err != nil || !found || len(items) != 1 || items[0].Title != "in coda" {
		t.Fatalf("%+v %v %v", items, found, err)
	}
	// Solo il piano in testa: oltre la coda, non si vede.
	p2 := scriviRollout(t, root, "testa.jsonl", strings.TrimSuffix(b.String(), `{"type":"response_item","payload":{"type":"function_call","name":"update_plan","arguments":"{\"plan\":[{\"step\":\"in coda\",\"status\":\"completed\"}]}","call_id":"c9"}}`+"\n"))
	if _, found, err := ReadCodexPlan(p2, root); err != nil || found {
		t.Fatalf("piano in testa visto oltre la coda: %v %v", found, err)
	}
}

func TestCodexSessionsRoot(t *testing.T) {
	if got := CodexSessionsRoot("/home/u", ""); got != "/home/u/.codex/sessions" {
		t.Fatal(got)
	}
	if got := CodexSessionsRoot("/home/u", "/opt/codex"); got != "/opt/codex/sessions" {
		t.Fatal(got)
	}
}
