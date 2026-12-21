// Package schemas verifica la coerenza degli schemi JSON del protocollo del connettore.
// Spec monsterterminal-saas.md §1.5 (schemi chiusi), §1.6 (vocabolario chiuso), §1.18 (schemi come
// fonte unica del contratto, versionati).
package schemas

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

// Versioni degli schemi nel repository: 0.1.0 (approvata il 2026-10-12), 0.2.0 (aperta il 2026-10-16,
// spec §1.15), 0.3.0 (aperta il 2026-10-17, spec §2.12: deadline in request.context) e 0.4.0 (aperta il
// 2026-10-18, ADR 0418 D5: BILLING_REQUIRED in http/error.json), 0.5.0 (2026-10-19, ADR 0410 A2: le
// domande dell'agente) 0.6.0 (2026-10-27, ADR 0409 A1.2: i comandi del terminale unico) 0.7.0 (2026-10-27, ADR 0409 A1.5:
// DragMeHere sugli host) e 0.8.0 (2026-10-30, ADR 0409 A2: un server non passa a un altro spazio di
// lavoro; HOST_OTHER_TENANT e POST /v1/register/check) e 0.9.0 (2026-11-01, ADR 0409 A1.6: fitRows,
// le righe del client sul telefono) e 0.10.0 (2026-11-17, ADR 0438: aggiornamento automatico del
// connettore; update.check e update.none, security nel manifest, autoUpdate in host-config) e 0.11.0
// (2026-11-26, ADR 0410 A4: catalogo di ricette firmate; expiresAt, source e passo fetch nella ricetta,
// motivi chiusi di catalog.install.result), 0.12.0 (2026-11-29, ADR 0410 A5: adapter per agente e attesa
// dell'hook di Codex), 0.13.0 (2026-11-30, ADR 0410 A6: agentVersion e termsUrl nella ricetta) e 0.14.0
// (2026-12-08, ADR 0410 A7, Fase 4: l'evento agent.summary col consenso doppio, permissionMode in
// agent.state, capacità summary in hello, summary nel welcome) e 0.15.0 (2026-12-21, ADR 0410 A9: il
// messaggio space.summary, reason no-plan-tool in agent.summary, default 120 per codexHookWaitSeconds).
// Ogni test gira su ognuna.
var versions = []string{"0.1.0", "0.2.0", "0.3.0", "0.4.0", "0.5.0", "0.6.0", "0.7.0", "0.8.0", "0.9.0", "0.10.0",
	"0.11.0", "0.12.0", "0.13.0", "0.14.0", "0.15.0"}

func baseID(version string) string {
	return "https://monsterterminal.com/schemas/connector/" + version + "/"
}

// Vocabolario chiuso dei messaggi, spec §1.6; 0.2.0 aggiunge i tre messaggi di §2.9.
var wantMessages = map[string]map[string][]string{
	"0.1.0": {
		"connector-to-backend": {"catalog.install.progress", "catalog.install.result", "error", "event", "hello",
			"session.closed", "session.opened", "sessions.list.result", "update.result"},
		"backend-to-connector": {"catalog.install", "config.update", "error", "events.ack", "session.close",
			"session.config", "session.open", "session.resize", "sessions.list", "update.available", "welcome"},
	},
	"0.2.0": {
		"connector-to-backend": {"catalog.install.progress", "catalog.install.result", "error", "event", "hello",
			"request.context", "request.respond.result", "session.closed", "session.opened", "sessions.list.result",
			"update.result"},
		"backend-to-connector": {"catalog.install", "config.update", "error", "events.ack", "request.respond",
			"session.close", "session.config", "session.open", "session.resize", "sessions.list", "update.available",
			"welcome"},
	},
	// 0.3.0 (2026-10-17, spec §2.12): stesso vocabolario della 0.2.0; request.context riceve il campo
	// opzionale deadline.
	"0.3.0": {
		"connector-to-backend": {"catalog.install.progress", "catalog.install.result", "error", "event", "hello",
			"request.context", "request.respond.result", "session.closed", "session.opened", "sessions.list.result",
			"update.result"},
		"backend-to-connector": {"catalog.install", "config.update", "error", "events.ack", "request.respond",
			"session.close", "session.config", "session.open", "session.resize", "sessions.list", "update.available",
			"welcome"},
	},
	// 0.4.0 (2026-10-18, ADR 0418 D5): stesso vocabolario della 0.3.0; cambia solo l'enum di
	// http/error.json (BILLING_REQUIRED).
	"0.4.0": {
		"connector-to-backend": {"catalog.install.progress", "catalog.install.result", "error", "event", "hello",
			"request.context", "request.respond.result", "session.closed", "session.opened", "sessions.list.result",
			"update.result"},
		"backend-to-connector": {"catalog.install", "config.update", "error", "events.ack", "request.respond",
			"session.close", "session.config", "session.open", "session.resize", "sessions.list", "update.available",
			"welcome"},
	},
	// 0.5.0 (2026-10-19, ADR 0410 A2, spec §2.14): request.context riceve questions, request.respond
	// riceve answers, e nasce request.closed (il connettore chiude da sé una richiesta annullata).
	"0.5.0": {
		"connector-to-backend": {"catalog.install.progress", "catalog.install.result", "error", "event", "hello",
			"request.closed", "request.context", "request.respond.result", "session.closed", "session.opened",
			"sessions.list.result", "update.result"},
		"backend-to-connector": {"catalog.install", "config.update", "error", "events.ack", "request.respond",
			"session.close", "session.config", "session.open", "session.resize", "sessions.list", "update.available",
			"welcome"},
	},
	// 0.6.0 (2026-10-27, ADR 0409 A1.2): fitToPane in session.open e sette comandi del terminale, ognuno
	// con la sua risposta per re.
	"0.6.0": {
		"connector-to-backend": {"catalog.install.progress", "catalog.install.result", "error", "event", "hello",
			"request.closed", "request.context", "request.respond.result", "session.buffer.result",
			"session.capture.result", "session.closed", "session.interrupt.result", "session.kill.result",
			"session.opened", "session.refresh.result", "session.rename.result", "session.zoom.result",
			"sessions.list.result", "update.result"},
		"backend-to-connector": {"catalog.install", "config.update", "error", "events.ack", "request.respond",
			"session.buffer", "session.capture", "session.close", "session.config", "session.interrupt", "session.kill",
			"session.open", "session.refresh", "session.rename", "session.resize", "session.zoom", "sessions.list",
			"update.available", "welcome"},
	},
	// 0.7.0 (2026-10-27, ADR 0409 A1.5): DragMeHere sugli host, file.put e file.cancel verso ~/dragmehere
	// (decisione BOSS 2026-10-27: niente navigazione delle cartelle, quindi niente dir.list).
	"0.7.0": {
		"connector-to-backend": {"catalog.install.progress", "catalog.install.result", "error",
			"event", "file.cancel.result", "file.put.result", "hello", "request.closed", "request.context",
			"request.respond.result", "session.buffer.result", "session.capture.result", "session.closed",
			"session.interrupt.result", "session.kill.result", "session.opened", "session.refresh.result",
			"session.rename.result", "session.zoom.result", "sessions.list.result", "update.result"},
		"backend-to-connector": {"catalog.install", "config.update", "error", "events.ack", "file.cancel",
			"file.put", "request.respond", "session.buffer", "session.capture", "session.close", "session.config",
			"session.interrupt", "session.kill", "session.open", "session.refresh", "session.rename", "session.resize",
			"session.zoom", "sessions.list", "update.available", "welcome"},
	},
	// 0.8.0 (2026-10-30, ADR 0409 A2): nessun messaggio nuovo, solo HTTP.
	"0.8.0": {
		"connector-to-backend": {"catalog.install.progress", "catalog.install.result", "error",
			"event", "file.cancel.result", "file.put.result", "hello", "request.closed", "request.context",
			"request.respond.result", "session.buffer.result", "session.capture.result", "session.closed",
			"session.interrupt.result", "session.kill.result", "session.opened", "session.refresh.result",
			"session.rename.result", "session.zoom.result", "sessions.list.result", "update.result"},
		"backend-to-connector": {"catalog.install", "config.update", "error", "events.ack", "file.cancel",
			"file.put", "request.respond", "session.buffer", "session.capture", "session.close", "session.config",
			"session.interrupt", "session.kill", "session.open", "session.refresh", "session.rename", "session.resize",
			"session.zoom", "sessions.list", "update.available", "welcome"},
	},
	// 0.9.0 (2026-11-01, ADR 0409 A1.6): nessun messaggio nuovo, fitRows in session.open e session.opened.
	"0.9.0": {
		"connector-to-backend": {"catalog.install.progress", "catalog.install.result", "error",
			"event", "file.cancel.result", "file.put.result", "hello", "request.closed", "request.context",
			"request.respond.result", "session.buffer.result", "session.capture.result", "session.closed",
			"session.interrupt.result", "session.kill.result", "session.opened", "session.refresh.result",
			"session.rename.result", "session.zoom.result", "sessions.list.result", "update.result"},
		"backend-to-connector": {"catalog.install", "config.update", "error", "events.ack", "file.cancel",
			"file.put", "request.respond", "session.buffer", "session.capture", "session.close", "session.config",
			"session.interrupt", "session.kill", "session.open", "session.refresh", "session.rename", "session.resize",
			"session.zoom", "sessions.list", "update.available", "welcome"},
	},
	// 0.10.0 (2026-11-17, ADR 0438): update.check dal connettore e update.none dal backend.
	"0.10.0": {
		"connector-to-backend": {"catalog.install.progress", "catalog.install.result", "error",
			"event", "file.cancel.result", "file.put.result", "hello", "request.closed", "request.context",
			"request.respond.result", "session.buffer.result", "session.capture.result", "session.closed",
			"session.interrupt.result", "session.kill.result", "session.opened", "session.refresh.result",
			"session.rename.result", "session.zoom.result", "sessions.list.result", "update.check", "update.result"},
		"backend-to-connector": {"catalog.install", "config.update", "error", "events.ack", "file.cancel",
			"file.put", "request.respond", "session.buffer", "session.capture", "session.close", "session.config",
			"session.interrupt", "session.kill", "session.open", "session.refresh", "session.rename", "session.resize",
			"session.zoom", "sessions.list", "update.available", "update.none", "welcome"},
	},
	// 0.11.0 (2026-11-26, ADR 0410 A4): nessun messaggio nuovo; cambiano la ricetta e l'esito del catalogo.
	"0.11.0": {
		"connector-to-backend": {"catalog.install.progress", "catalog.install.result", "error",
			"event", "file.cancel.result", "file.put.result", "hello", "request.closed", "request.context",
			"request.respond.result", "session.buffer.result", "session.capture.result", "session.closed",
			"session.interrupt.result", "session.kill.result", "session.opened", "session.refresh.result",
			"session.rename.result", "session.zoom.result", "sessions.list.result", "update.check", "update.result"},
		"backend-to-connector": {"catalog.install", "config.update", "error", "events.ack", "file.cancel",
			"file.put", "request.respond", "session.buffer", "session.capture", "session.close", "session.config",
			"session.interrupt", "session.kill", "session.open", "session.refresh", "session.rename", "session.resize",
			"session.zoom", "sessions.list", "update.available", "update.none", "welcome"},
	},
	// 0.12.0 (2026-11-29, ADR 0410 A5, Fase 2): nessun messaggio nuovo; hello.agents[].adapter e
	// host-config.codexHookWaitSeconds, entrambi opzionali.
	"0.12.0": {
		"connector-to-backend": {"catalog.install.progress", "catalog.install.result", "error",
			"event", "file.cancel.result", "file.put.result", "hello", "request.closed", "request.context",
			"request.respond.result", "session.buffer.result", "session.capture.result", "session.closed",
			"session.interrupt.result", "session.kill.result", "session.opened", "session.refresh.result",
			"session.rename.result", "session.zoom.result", "sessions.list.result", "update.check", "update.result"},
		"backend-to-connector": {"catalog.install", "config.update", "error", "events.ack", "file.cancel",
			"file.put", "request.respond", "session.buffer", "session.capture", "session.close", "session.config",
			"session.interrupt", "session.kill", "session.open", "session.refresh", "session.rename", "session.resize",
			"session.zoom", "sessions.list", "update.available", "update.none", "welcome"},
	},
	// 0.13.0 (2026-11-30, ADR 0410 A6): nessun messaggio nuovo; agentVersion e termsUrl facoltativi nella
	// ricetta.
	"0.13.0": {
		"connector-to-backend": {"catalog.install.progress", "catalog.install.result", "error",
			"event", "file.cancel.result", "file.put.result", "hello", "request.closed", "request.context",
			"request.respond.result", "session.buffer.result", "session.capture.result", "session.closed",
			"session.interrupt.result", "session.kill.result", "session.opened", "session.refresh.result",
			"session.rename.result", "session.zoom.result", "sessions.list.result", "update.check", "update.result"},
		"backend-to-connector": {"catalog.install", "config.update", "error", "events.ack", "file.cancel",
			"file.put", "request.respond", "session.buffer", "session.capture", "session.close", "session.config",
			"session.interrupt", "session.kill", "session.open", "session.refresh", "session.rename", "session.resize",
			"session.zoom", "sessions.list", "update.available", "update.none", "welcome"},
	},
	// 0.14.0 (2026-12-08, ADR 0410 A7): nessun messaggio nuovo; l'evento agent.summary (kind nuovo di event),
	// permissionMode in agent.state, la capacità summary in hello e summary nel welcome.
	"0.14.0": {
		"connector-to-backend": {"catalog.install.progress", "catalog.install.result", "error",
			"event", "file.cancel.result", "file.put.result", "hello", "request.closed", "request.context",
			"request.respond.result", "session.buffer.result", "session.capture.result", "session.closed",
			"session.interrupt.result", "session.kill.result", "session.opened", "session.refresh.result",
			"session.rename.result", "session.zoom.result", "sessions.list.result", "update.check", "update.result"},
		"backend-to-connector": {"catalog.install", "config.update", "error", "events.ack", "file.cancel",
			"file.put", "request.respond", "session.buffer", "session.capture", "session.close", "session.config",
			"session.interrupt", "session.kill", "session.open", "session.refresh", "session.rename", "session.resize",
			"session.zoom", "sessions.list", "update.available", "update.none", "welcome"},
	},
	// 0.15.0 (2026-12-21, ADR 0410 A9): space.summary dal backend (il consenso dello spazio al Resoconto
	// cambiato da vivo, senza risposta); reason facoltativo in agent.summary.
	"0.15.0": {
		"connector-to-backend": {"catalog.install.progress", "catalog.install.result", "error",
			"event", "file.cancel.result", "file.put.result", "hello", "request.closed", "request.context",
			"request.respond.result", "session.buffer.result", "session.capture.result", "session.closed",
			"session.interrupt.result", "session.kill.result", "session.opened", "session.refresh.result",
			"session.rename.result", "session.zoom.result", "sessions.list.result", "update.check", "update.result"},
		"backend-to-connector": {"catalog.install", "config.update", "error", "events.ack", "file.cancel",
			"file.put", "request.respond", "session.buffer", "session.capture", "session.close", "session.config",
			"session.interrupt", "session.kill", "session.open", "session.refresh", "session.rename", "session.resize",
			"session.zoom", "sessions.list", "space.summary", "update.available", "update.none", "welcome"},
	},
}

// Stati dell'agente, ADR 0410 D1.
var wantStates = []string{"attende-input", "errore", "ha-finito", "inattivo", "lavora"}

func loadAll(t *testing.T, version string) map[string]map[string]any {
	t.Helper()
	root := version
	out := map[string]map[string]any{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".json") {
			return err
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Errorf("%s: JSON non valido: %v", p, err)
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		out[filepath.ToSlash(rel)] = doc
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) == 0 {
		t.Fatal("nessuno schema trovato")
	}
	return out
}

func TestIDCoerenteColPercorso(t *testing.T) {
	for _, version := range versions {
		t.Run(version, func(t *testing.T) {
			for rel, doc := range loadAll(t, version) {
				if got, want := doc["$id"], baseID(version)+rel; got != want {
					t.Errorf("%s: $id %v, atteso %s", rel, got, want)
				}
				if doc["$schema"] != "https://json-schema.org/draft/2020-12/schema" {
					t.Errorf("%s: $schema non è il draft 2020-12", rel)
				}
			}
		})
	}
}

// Ogni oggetto con properties è chiuso (spec §1.5).
func TestOggettiChiusi(t *testing.T) {
	for _, version := range versions {
		t.Run(version, func(t *testing.T) {
			var walk func(rel, path string, n any)
			walk = func(rel, path string, n any) {
				switch v := n.(type) {
				case map[string]any:
					if _, ok := v["properties"]; ok {
						if v["additionalProperties"] != false {
							t.Errorf("%s %s: oggetto con properties senza additionalProperties:false", rel, path)
						}
					}
					for k, c := range v {
						if k == "if" || k == "then" {
							continue // condizione e vincolo condizionato, non oggetti del messaggio: non vanno chiusi
						}
						walk(rel, path+"/"+k, c)
					}
				case []any:
					for i, c := range v {
						walk(rel, path+"/"+string(rune('0'+i%10)), c)
					}
				}
			}
			for rel, doc := range loadAll(t, version) {
				walk(rel, "", doc)
			}
		})
	}
}

// Ogni $ref punta a un file esistente e, se c'è un frammento, a una definizione esistente.
func TestRiferimentiRisolti(t *testing.T) {
	for _, version := range versions {
		t.Run(version, func(t *testing.T) {
			all := loadAll(t, version)
			var walk func(rel string, n any)
			walk = func(rel string, n any) {
				switch v := n.(type) {
				case map[string]any:
					if r, ok := v["$ref"].(string); ok {
						file, frag, _ := strings.Cut(r, "#")
						target := rel
						if file != "" {
							target = filepath.ToSlash(filepath.Clean(filepath.Join(filepath.Dir(rel), file)))
						}
						doc, ok := all[target]
						if !ok {
							t.Errorf("%s: $ref %q verso un file inesistente (%s)", rel, r, target)
						} else if frag != "" {
							name := strings.TrimPrefix(frag, "/$defs/")
							defs, _ := doc["$defs"].(map[string]any)
							if _, ok := defs[name]; !ok {
								t.Errorf("%s: $ref %q verso una definizione inesistente", rel, r)
							}
						}
					}
					for _, c := range v {
						walk(rel, c)
					}
				case []any:
					for _, c := range v {
						walk(rel, c)
					}
				}
			}
			for rel, doc := range all {
				walk(rel, doc)
			}
		})
	}
}

// Il vocabolario dei messaggi è esattamente quello della spec, e ogni type coincide col nome del file.
func TestVocabolarioChiuso(t *testing.T) {
	for _, version := range versions {
		t.Run(version, func(t *testing.T) {
			all := loadAll(t, version)
			for dir, want := range wantMessages[version] {
				var got []string
				for rel, doc := range all {
					prefix := "messages/" + dir + "/"
					if !strings.HasPrefix(rel, prefix) {
						continue
					}
					name := strings.TrimSuffix(strings.TrimPrefix(rel, prefix), ".json")
					got = append(got, name)
					props := doc["properties"].(map[string]any)
					typ := props["type"].(map[string]any)
					if typ["const"] != name {
						t.Errorf("%s: type const %v, atteso %s", rel, typ["const"], name)
					}
				}
				sort.Strings(got)
				if strings.Join(got, ",") != strings.Join(want, ",") {
					t.Errorf("%s: messaggi %v, attesi %v", dir, got, want)
				}
			}
		})
	}
}

// Gli stati dell'agente sono l'insieme chiuso di ADR 0410 D1, e ogni kind di evento ha il suo schema.
func TestStatiEKindDegliEventi(t *testing.T) {
	for _, version := range versions {
		t.Run(version, func(t *testing.T) {
			all := loadAll(t, version)
			defs := all["common.json"]["$defs"].(map[string]any)
			var states []string
			for _, s := range defs["agentState"].(map[string]any)["enum"].([]any) {
				states = append(states, s.(string))
			}
			sort.Strings(states)
			if strings.Join(states, ",") != strings.Join(wantStates, ",") {
				t.Errorf("stati %v, attesi %v", states, wantStates)
			}
			event := all["messages/connector-to-backend/event.json"]["properties"].(map[string]any)["body"].(map[string]any)
			kinds := event["properties"].(map[string]any)["kind"].(map[string]any)["enum"].([]any)
			for _, k := range kinds {
				if _, ok := all["events/"+k.(string)+".json"]; !ok {
					t.Errorf("kind %s senza schema in events/", k)
				}
			}
		})
	}
}

// 0.2.0 solo aggiunge (spec §1.15): ogni schema di 0.1.0 c'è ancora, nessuna proprietà sparisce e
// nessuna diventa obbligatoria. Un messaggio valido per 0.1.0 resta valido.
func TestZeroDueEstendeZeroUno(t *testing.T) {
	old, cur := loadAll(t, "0.1.0"), loadAll(t, "0.2.0")
	var props func(n any) map[string]any
	props = func(n any) map[string]any {
		m, _ := n.(map[string]any)
		p, _ := m["properties"].(map[string]any)
		return p
	}
	req := func(n any) []string {
		m, _ := n.(map[string]any)
		var out []string
		for _, r := range m["required"].([]any) {
			out = append(out, r.(string))
		}
		sort.Strings(out)
		return out
	}
	for rel, o := range old {
		c, ok := cur[rel]
		if !ok {
			t.Errorf("%s: sparito in 0.2.0", rel)
			continue
		}
		check := func(where string, on, cn any) {
			op, cp := props(on), props(cn)
			for k := range op {
				if _, ok := cp[k]; !ok {
					t.Errorf("%s%s: proprietà %s sparita", rel, where, k)
				}
			}
			if on.(map[string]any)["required"] != nil && strings.Join(req(on), ",") != strings.Join(req(cn), ",") {
				t.Errorf("%s%s: required cambiato: %v → %v", rel, where, req(on), req(cn))
			}
		}
		check("", o, c)
		if ob, ok := props(o)["body"]; ok {
			check(" body", ob, props(c)["body"])
		}
	}
	// Le aggiunte di 0.2.0 attese dal contratto.
	as := props(cur["events/agent.state.json"])
	if _, ok := as["waitingFor"]; !ok {
		t.Error("agent.state senza waitingFor")
	}
	if _, ok := as["requestId"]; !ok {
		t.Error("agent.state senza requestId")
	}
	codes := props(cur["http/error.json"])["code"].(map[string]any)["enum"].([]any)
	joined := ""
	for _, c := range codes {
		joined += c.(string) + ","
	}
	if !strings.Contains(joined, "RATE_LIMITED,") || !strings.Contains(joined, "UNAVAILABLE,") {
		t.Errorf("http/error.json senza RATE_LIMITED o UNAVAILABLE: %v", codes)
	}
	if cur["common.json"]["$defs"].(map[string]any)["seq"].(map[string]any)["maximum"] != float64(9007199254740991) {
		t.Error("seq senza il tetto 2^53-1")
	}
}

// TestZeroTreEstendeZeroDue: la 0.3.0 non toglie nulla alla 0.2.0 e aggiunge il solo campo opzionale
// deadline a request.context (spec §2.12, §1.15: tipi e campi opzionali nuovi non cambiano il protocollo).
func TestZeroTreEstendeZeroDue(t *testing.T) {
	old, cur := loadAll(t, "0.2.0"), loadAll(t, "0.3.0")
	props := func(n any) map[string]any {
		m, _ := n.(map[string]any)
		p, _ := m["properties"].(map[string]any)
		return p
	}
	for rel, o := range old {
		c, ok := cur[rel]
		if !ok {
			t.Errorf("%s: sparito in 0.3.0", rel)
			continue
		}
		for k := range props(o) {
			if _, ok := props(c)[k]; !ok {
				t.Errorf("%s: proprietà %s sparita", rel, k)
			}
		}
		if ob, ok := props(o)["body"]; ok {
			for k := range props(ob) {
				if _, ok := props(props(c)["body"])[k]; !ok {
					t.Errorf("%s body: proprietà %s sparita", rel, k)
				}
			}
		}
	}
	body := props(props(cur["messages/connector-to-backend/request.context.json"])["body"])
	if _, ok := body["deadline"]; !ok {
		t.Error("request.context 0.3.0 senza deadline")
	}
	rc := props(cur["messages/connector-to-backend/request.context.json"])["body"].(map[string]any)
	for _, r := range rc["required"].([]any) {
		if r == "deadline" {
			t.Error("deadline deve restare opzionale: un connettore 0.2.0 non lo manda")
		}
	}
	if _, ok := props(props(old["messages/connector-to-backend/request.context.json"])["body"])["deadline"]; ok {
		t.Error("deadline non deve esistere in 0.2.0")
	}
}

// TestZeroQuattroEstendeZeroTre: la 0.4.0 non toglie nulla alla 0.3.0 (file, proprietà, codici di
// errore) e aggiunge il solo codice BILLING_REQUIRED a http/error.json (ADR 0418 D5, spec §3.13:
// la barriera del billing smette di presentarsi come HOST_DISABLED ai connettori che dichiarano
// X-MonsterTerminal-Schema ≥ 0.4.0).
func TestZeroQuattroEstendeZeroTre(t *testing.T) {
	old, cur := loadAll(t, "0.3.0"), loadAll(t, "0.4.0")
	props := func(n any) map[string]any {
		m, _ := n.(map[string]any)
		p, _ := m["properties"].(map[string]any)
		return p
	}
	codes := func(all map[string]map[string]any) map[string]bool {
		out := map[string]bool{}
		for _, c := range props(all["http/error.json"])["code"].(map[string]any)["enum"].([]any) {
			out[c.(string)] = true
		}
		return out
	}
	for rel, o := range old {
		c, ok := cur[rel]
		if !ok {
			t.Errorf("%s: sparito in 0.4.0", rel)
			continue
		}
		for k := range props(o) {
			if _, ok := props(c)[k]; !ok {
				t.Errorf("%s: proprietà %s sparita", rel, k)
			}
		}
		if rel == "http/error.json" {
			continue
		}
		if string(mustJSON(t, o)) != string(mustJSON(t, c)) {
			t.Errorf("%s: 0.4.0 cambia un file che doveva restare uguale alla 0.3.0", rel)
		}
	}
	oldCodes, curCodes := codes(old), codes(cur)
	for c := range oldCodes {
		if !curCodes[c] {
			t.Errorf("codice %s sparito in 0.4.0", c)
		}
	}
	if !curCodes["BILLING_REQUIRED"] {
		t.Error("http/error.json 0.4.0 senza BILLING_REQUIRED")
	}
	if oldCodes["BILLING_REQUIRED"] {
		t.Error("BILLING_REQUIRED non deve esistere in 0.3.0: i connettori 0.3.0 ricevono HOST_DISABLED")
	}
	if len(curCodes) != len(oldCodes)+1 {
		t.Errorf("0.4.0 aggiunge %d codici, atteso 1", len(curCodes)-len(oldCodes))
	}
}

// TestZeroCinqueEstendeZeroQuattro: la 0.5.0 non toglie nulla alla 0.4.0 (file, proprietà) e aggiunge
// solo ciò che §2.14 prevede: questions (opzionale) in request.context, answers (opzionale) in
// request.respond, il messaggio request.closed. Tutto il resto resta byte per byte uguale (ADR 0410 A2).
func TestZeroCinqueEstendeZeroQuattro(t *testing.T) {
	old, cur := loadAll(t, "0.4.0"), loadAll(t, "0.5.0")
	props := func(n any) map[string]any {
		m, _ := n.(map[string]any)
		p, _ := m["properties"].(map[string]any)
		return p
	}
	bodyProps := func(doc map[string]any) map[string]any { return props(props(doc)["body"]) }
	required := func(doc map[string]any) map[string]bool {
		out := map[string]bool{}
		b, _ := props(doc)["body"].(map[string]any)
		r, _ := b["required"].([]any)
		for _, k := range r {
			out[k.(string)] = true
		}
		return out
	}
	changed := map[string]bool{
		"messages/connector-to-backend/request.context.json": true,
		"messages/backend-to-connector/request.respond.json": true,
	}
	for rel, o := range old {
		c, ok := cur[rel]
		if !ok {
			t.Errorf("%s: sparito in 0.5.0", rel)
			continue
		}
		for k := range props(o) {
			if _, ok := props(c)[k]; !ok {
				t.Errorf("%s: proprietà %s sparita", rel, k)
			}
		}
		if changed[rel] {
			for k := range bodyProps(o) {
				if _, ok := bodyProps(c)[k]; !ok {
					t.Errorf("%s: campo %s del corpo sparito", rel, k)
				}
			}
			if string(mustJSON(t, map[string]any{"r": required(o)})) != string(mustJSON(t, map[string]any{"r": required(c)})) {
				t.Errorf("%s: 0.5.0 cambia i campi obbligatori del corpo", rel)
			}
			continue
		}
		if string(mustJSON(t, o)) != string(mustJSON(t, c)) {
			t.Errorf("%s: 0.5.0 cambia un file che doveva restare uguale alla 0.4.0", rel)
		}
	}
	ctx := bodyProps(cur["messages/connector-to-backend/request.context.json"])
	if _, ok := ctx["questions"]; !ok {
		t.Error("request.context 0.5.0 senza questions")
	}
	if _, ok := bodyProps(old["messages/connector-to-backend/request.context.json"])["questions"]; ok {
		t.Error("questions non deve esistere in 0.4.0")
	}
	resp := bodyProps(cur["messages/backend-to-connector/request.respond.json"])
	if _, ok := resp["answers"]; !ok {
		t.Error("request.respond 0.5.0 senza answers")
	}
	if _, ok := cur["messages/connector-to-backend/request.closed.json"]; !ok {
		t.Error("request.closed manca in 0.5.0")
	}
	if _, ok := old["messages/connector-to-backend/request.closed.json"]; ok {
		t.Error("request.closed non deve esistere in 0.4.0")
	}
	if len(cur) != len(old)+1 {
		t.Errorf("0.5.0 aggiunge %d file, atteso 1", len(cur)-len(old))
	}
}

// TestZeroSeiEstendeZeroCinque: la 0.6.0 non toglie nulla alla 0.5.0 e aggiunge solo ciò che ADR 0409
// A1.2 prevede: fitToPane (opzionale) in session.open e i sette comandi del terminale con le risposte.
// Ogni altro file resta byte per byte uguale; ogni richiesta ha la sua risposta che esige re; i messaggi
// per canale portano channel, quelli per sessione session col nome della regola (§1.7).
func TestZeroSeiEstendeZeroCinque(t *testing.T) {
	old, cur := loadAll(t, "0.5.0"), loadAll(t, "0.6.0")
	props := func(n any) map[string]any {
		m, _ := n.(map[string]any)
		p, _ := m["properties"].(map[string]any)
		return p
	}
	bodyOf := func(doc map[string]any) map[string]any { b, _ := props(doc)["body"].(map[string]any); return b }
	list := func(n any) []string {
		var out []string
		r, _ := n.([]any)
		for _, k := range r {
			out = append(out, k.(string))
		}
		sort.Strings(out)
		return out
	}
	const open = "messages/backend-to-connector/session.open.json"
	for rel, o := range old {
		c, ok := cur[rel]
		if !ok {
			t.Errorf("%s: sparito in 0.6.0", rel)
			continue
		}
		if rel == open {
			continue
		}
		if string(mustJSON(t, o)) != string(mustJSON(t, c)) {
			t.Errorf("%s: 0.6.0 cambia un file che doveva restare uguale alla 0.5.0", rel)
		}
	}
	ob, cb := bodyOf(old[open]), bodyOf(cur[open])
	if fmt.Sprint(list(ob["required"])) != fmt.Sprint(list(cb["required"])) {
		t.Error("session.open: 0.6.0 cambia i campi obbligatori")
	}
	for k := range props(ob) {
		if _, ok := props(cb)[k]; !ok {
			t.Errorf("session.open: campo %s sparito", k)
		}
	}
	if f, _ := props(cb)["fitToPane"].(map[string]any); f == nil || f["type"] != "boolean" || len(props(cb)) != len(props(ob))+1 {
		t.Errorf("session.open 0.6.0: atteso il solo campo nuovo fitToPane booleano, trovato %v", props(cb))
	}
	perCanale := map[string]bool{"refresh": true, "interrupt": true, "buffer": true}
	cmds := []string{"buffer", "capture", "interrupt", "kill", "refresh", "rename", "zoom"}
	for _, cmd := range cmds {
		req := cur["messages/backend-to-connector/session."+cmd+".json"]
		res := cur["messages/connector-to-backend/session."+cmd+".result.json"]
		if req == nil || res == nil {
			t.Errorf("session.%s: manca la richiesta o la risposta", cmd)
			continue
		}
		key := "session"
		if perCanale[cmd] {
			key = "channel"
		}
		want := "../../common.json#/$defs/sessionName"
		if key == "channel" {
			want = "../../common.json#/$defs/channel"
		}
		for _, doc := range []map[string]any{req, res} {
			f, _ := props(bodyOf(doc))[key].(map[string]any)
			if f == nil || f["$ref"] != want || !slices.Contains(list(bodyOf(doc)["required"]), key) {
				t.Errorf("session.%s: %s obbligatorio con %s", cmd, key, want)
			}
		}
		if !slices.Contains(list(res["required"]), "re") || slices.Contains(list(req["required"]), "re") {
			t.Errorf("session.%s: re obbligatorio nella sola risposta", cmd)
		}
	}
	rng, _ := props(bodyOf(cur["messages/backend-to-connector/session.capture.json"]))["range"].(map[string]any)
	if fmt.Sprint(rng["enum"]) != "[screen view last200 last1000]" {
		t.Errorf("session.capture range: %v, atteso l'enum di parseCaptureRange (screen view last200 last1000)", rng["enum"])
	}
	txt, _ := props(bodyOf(cur["messages/connector-to-backend/session.capture.result.json"]))["text"].(map[string]any)
	if txt["maxLength"] != float64(256<<10) {
		t.Errorf("session.capture.result text: maxLength %v, atteso 256 KiB", txt["maxLength"])
	}
	buf, _ := props(bodyOf(cur["messages/connector-to-backend/session.buffer.result.json"]))["text"].(map[string]any)
	if fmt.Sprint(buf["type"]) != "[string null]" || buf["maxLength"] != float64(64<<10) {
		t.Errorf("session.buffer.result text: %v, atteso string|null al più 64 KiB", buf)
	}
	zoom := bodyOf(cur["messages/backend-to-connector/session.zoom.json"])
	if fmt.Sprint(list(zoom["required"])) != "[session]" {
		t.Errorf("session.zoom: on è facoltativo (assente = inverti), required %v", zoom["required"])
	}
	if len(cur) != len(old)+2*len(cmds) {
		t.Errorf("0.6.0 aggiunge %d file, attesi %d", len(cur)-len(old), 2*len(cmds))
	}
}

// TestZeroSetteEstendeZeroSei: la 0.7.0 non toglie nulla alla 0.6.0 e aggiunge solo ciò che ADR 0409
// A1.5 prevede: le definizioni pathSegment, dragmehereDir e fileName in common.json e i messaggi file.put
// e file.cancel con le risposte; niente dir.list (decisione BOSS 2026-10-27). Ogni altro file resta byte
// per byte uguale.
func TestZeroSetteEstendeZeroSei(t *testing.T) {
	old, cur := loadAll(t, "0.6.0"), loadAll(t, "0.7.0")
	props := func(n any) map[string]any {
		m, _ := n.(map[string]any)
		p, _ := m["properties"].(map[string]any)
		return p
	}
	bodyOf := func(doc map[string]any) map[string]any { b, _ := props(doc)["body"].(map[string]any); return b }
	for rel, o := range old {
		c, ok := cur[rel]
		if !ok {
			t.Errorf("%s: sparito in 0.7.0", rel)
			continue
		}
		if rel == "common.json" {
			od, _ := o["$defs"].(map[string]any)
			cd, _ := c["$defs"].(map[string]any)
			for k, v := range od {
				if string(mustJSON(t, map[string]any{"v": v})) != string(mustJSON(t, map[string]any{"v": cd[k]})) {
					t.Errorf("common.json: definizione %s cambiata", k)
				}
			}
			for _, k := range []string{"dragmehereDir", "fileName", "pathSegment"} {
				if cd[k] == nil {
					t.Errorf("common.json 0.7.0 senza %s", k)
				}
			}
			if len(cd) != len(od)+3 {
				t.Errorf("common.json: %d definizioni nuove, attese 3", len(cd)-len(od))
			}
			continue
		}
		if string(mustJSON(t, o)) != string(mustJSON(t, c)) {
			t.Errorf("%s: 0.7.0 cambia un file che doveva restare uguale alla 0.6.0", rel)
		}
	}
	required := func(doc map[string]any) []string {
		var out []string
		r, _ := doc["required"].([]any)
		for _, k := range r {
			out = append(out, k.(string))
		}
		sort.Strings(out)
		return out
	}
	for _, cmd := range []string{"file.put", "file.cancel"} {
		req := cur["messages/backend-to-connector/"+cmd+".json"]
		res := cur["messages/connector-to-backend/"+cmd+".result.json"]
		if req == nil || res == nil {
			t.Errorf("%s: manca la richiesta o la risposta", cmd)
			continue
		}
		if !slices.Contains(required(res), "re") || slices.Contains(required(req), "re") {
			t.Errorf("%s: re obbligatorio nella sola risposta", cmd)
		}
	}
	put := props(bodyOf(cur["messages/backend-to-connector/file.put.json"]))
	if put["size"].(map[string]any)["maximum"] != float64(50<<20) {
		t.Errorf("file.put size: tetto %v, atteso 50 MiB", put["size"])
	}
	if put["data"].(map[string]any)["maxLength"] != float64(262144) {
		t.Errorf("file.put data: %v, atteso al più 262144 caratteri base64 (192 KiB)", put["data"])
	}
	if slices.Contains(required(bodyOf(cur["messages/backend-to-connector/file.put.json"])), "overwrite") {
		t.Error("file.put overwrite è facoltativo (assente = false)")
	}
	for _, f := range []string{"path"} {
		if put[f].(map[string]any)["$ref"] != "../../common.json#/$defs/dragmehereDir" {
			t.Errorf("file.put %s non usa dragmehereDir", f)
		}
	}
	if _, ok := cur["messages/backend-to-connector/dir.list.json"]; ok {
		t.Error("dir.list non fa parte della 0.7.0 (decisione BOSS 2026-10-27)")
	}
	if len(cur) != len(old)+4 {
		t.Errorf("0.7.0 aggiunge %d file, attesi 4", len(cur)-len(old))
	}
}

// TestZeroOttoEstendeZeroSette: la 0.8.0 (ADR 0409 A2, decisione BOSS 2026-10-29) non toglie nulla alla
// 0.7.0 e aggiunge solo il codice HOST_OTHER_TENANT a http/error.json e la verifica non consumante
// POST /v1/register/check: corpo {machineId}; risposta same-tenant con sameMachine oppure not-registered,
// in due oggetti chiusi. Ogni altro file resta byte per byte uguale.
func TestZeroOttoEstendeZeroSette(t *testing.T) {
	old, cur := loadAll(t, "0.7.0"), loadAll(t, "0.8.0")
	props := func(n any) map[string]any {
		m, _ := n.(map[string]any)
		p, _ := m["properties"].(map[string]any)
		return p
	}
	codes := func(doc map[string]any) []string {
		var out []string
		for _, c := range props(doc)["code"].(map[string]any)["enum"].([]any) {
			out = append(out, c.(string))
		}
		return out
	}
	for rel, o := range old {
		c, ok := cur[rel]
		if !ok {
			t.Errorf("%s: sparito in 0.8.0", rel)
			continue
		}
		if rel == "http/error.json" {
			oc, cc := codes(o), codes(c)
			for _, k := range oc {
				if !slices.Contains(cc, k) {
					t.Errorf("http/error.json: codice %s sparito", k)
				}
			}
			if !slices.Contains(cc, "HOST_OTHER_TENANT") || len(cc) != len(oc)+1 {
				t.Errorf("http/error.json 0.8.0: atteso il solo HOST_OTHER_TENANT in più, trovati %v", cc)
			}
			continue
		}
		if string(mustJSON(t, o)) != string(mustJSON(t, c)) {
			t.Errorf("%s: 0.8.0 cambia un file che doveva restare uguale alla 0.7.0", rel)
		}
	}
	req := cur["http/register-check-request.json"]
	if req == nil {
		t.Fatal("manca http/register-check-request.json")
	}
	if r, _ := req["required"].([]any); len(r) != 1 || r[0] != "machineId" || len(props(req)) != 1 {
		t.Errorf("register-check: il corpo è il solo machineId, trovato %v", props(req))
	}
	if props(req)["machineId"].(map[string]any)["pattern"] != props(cur["http/register-request.json"])["machineId"].(map[string]any)["pattern"] {
		t.Error("register-check: machineId con una regola diversa da register")
	}
	res := cur["http/register-check-response.json"]
	if res == nil {
		t.Fatal("manca http/register-check-response.json")
	}
	alts, _ := res["oneOf"].([]any)
	got := map[string][]string{}
	for _, a := range alts {
		m := a.(map[string]any)
		if m["additionalProperties"] != false {
			t.Error("register-check: risposta non chiusa")
		}
		res := props(m)["result"].(map[string]any)["const"].(string)
		var req []string
		for _, k := range m["required"].([]any) {
			req = append(req, k.(string))
		}
		sort.Strings(req)
		got[res] = req
	}
	if len(got) != 2 || !slices.Equal(got["same-tenant"], []string{"result", "sameMachine"}) ||
		!slices.Equal(got["not-registered"], []string{"result"}) {
		t.Errorf("register-check: risposte %v, attese same-tenant{result,sameMachine} e not-registered{result}", got)
	}
	if len(cur) != len(old)+2 {
		t.Errorf("0.8.0 aggiunge %d file, attesi 2", len(cur)-len(old))
	}
}

// TestZeroNoveEstendeZeroOtto: la 0.9.0 (ADR 0409 A1.6, rilievo BOSS 2026-10-31) non toglie nulla alla
// 0.8.0 e aggiunge solo fitRows "client": in session.open, ammesso con fitToPane true e rows ≥ 5; in
// session.opened, facoltativo. session.resize cambia solo la descrizione. Ogni altro file resta uguale.
func TestZeroNoveEstendeZeroOtto(t *testing.T) {
	old, cur := loadAll(t, "0.8.0"), loadAll(t, "0.9.0")
	body := func(doc map[string]any) map[string]any {
		p, _ := doc["properties"].(map[string]any)
		b, _ := p["body"].(map[string]any)
		return b
	}
	props := func(n map[string]any) map[string]any { p, _ := n["properties"].(map[string]any); return p }
	open, opened, resize := "messages/backend-to-connector/session.open.json",
		"messages/connector-to-backend/session.opened.json", "messages/backend-to-connector/session.resize.json"
	if len(cur) != len(old) {
		t.Errorf("0.9.0 ha %d file, la 0.8.0 %d: nessun file nuovo atteso", len(cur), len(old))
	}
	for rel, o := range old {
		c, ok := cur[rel]
		if !ok {
			t.Errorf("%s: sparito in 0.9.0", rel)
			continue
		}
		switch rel {
		case open, opened:
			ob, cb := props(body(o)), props(body(c))
			for k, v := range ob {
				if string(mustJSON(t, map[string]any{"v": v})) != string(mustJSON(t, map[string]any{"v": cb[k]})) {
					t.Errorf("%s: campo %s cambiato", rel, k)
				}
			}
			if len(cb) != len(ob)+1 {
				t.Errorf("%s: attesi solo i campi di 0.8.0 più fitRows", rel)
			}
			fr, _ := cb["fitRows"].(map[string]any)
			if e, _ := fr["enum"].([]any); len(e) != 1 || e[0] != "client" {
				t.Errorf("%s: fitRows deve essere l'enum [\"client\"], trovato %v", rel, cb["fitRows"])
			}
			if r, _ := body(c)["required"].([]any); len(r) != len(body(o)["required"].([]any)) {
				t.Errorf("%s: fitRows non deve diventare obbligatorio", rel)
			}
		case resize:
			if string(mustJSON(t, map[string]any{"b": body(o)})) != string(mustJSON(t, map[string]any{"b": body(c)})) {
				t.Errorf("%s: il corpo non deve cambiare", rel)
			}
		default:
			if string(mustJSON(t, o)) != string(mustJSON(t, c)) {
				t.Errorf("%s: 0.9.0 cambia un file che doveva restare uguale alla 0.8.0", rel)
			}
		}
	}
	then, _ := body(cur[open])["then"].(map[string]any)
	tp := props(then)
	cond, _ := body(cur[open])["if"].(map[string]any)
	if r, _ := cond["required"].([]any); len(r) != 1 || r[0] != "fitRows" {
		t.Errorf("session.open: la condizione deve scattare con fitRows, trovata %v", cond)
	}
	if fp, _ := tp["fitToPane"].(map[string]any); fp["const"] != true {
		t.Error("session.open: fitRows vale solo con fitToPane true")
	}
	if rp, _ := tp["rows"].(map[string]any); rp["minimum"] != float64(5) {
		t.Error("session.open: con fitRows rows ≥ 5")
	}
	if r, _ := then["required"].([]any); len(r) != 1 || r[0] != "fitToPane" {
		t.Error("session.open: con fitRows fitToPane è obbligatorio")
	}
}

// mustJSON serializza un documento senza $id, per confrontare due versioni dello stesso file.
func mustJSON(t *testing.T, doc map[string]any) []byte {
	t.Helper()
	cp := map[string]any{}
	for k, v := range doc {
		if k != "$id" {
			cp[k] = v
		}
	}
	b, err := json.Marshal(cp)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestZeroDieciEstendeZeroNove: la 0.10.0 (ADR 0438, aggiornamento automatico del connettore) non toglie
// nulla alla 0.9.0. Aggiunge due messaggi a corpo vuoto, update.check (connettore → backend) e
// update.none (backend → connettore, re obbligatorio), il campo opzionale security nel manifest firmato
// e il campo opzionale autoUpdate nella configurazione dell'host. Ogni altro file resta byte per byte
// uguale; nessun campo nuovo è obbligatorio.
func TestZeroDieciEstendeZeroNove(t *testing.T) {
	old, cur := loadAll(t, "0.9.0"), loadAll(t, "0.10.0")
	props := func(n map[string]any) map[string]any { p, _ := n["properties"].(map[string]any); return p }
	required := func(doc map[string]any) []string {
		var out []string
		r, _ := doc["required"].([]any)
		for _, k := range r {
			out = append(out, k.(string))
		}
		sort.Strings(out)
		return out
	}
	manifest, hostConfig := "objects/update-manifest.json", "objects/host-config.json"
	if len(cur) != len(old)+2 {
		t.Errorf("0.10.0 aggiunge %d file, attesi 2 (update.check, update.none)", len(cur)-len(old))
	}
	for rel, o := range old {
		c, ok := cur[rel]
		if !ok {
			t.Errorf("%s: sparito in 0.10.0", rel)
			continue
		}
		switch rel {
		case manifest, hostConfig:
			campo := map[string]string{manifest: "security", hostConfig: "autoUpdate"}[rel]
			op, cp := props(o), props(c)
			for k, v := range op {
				if string(mustJSON(t, map[string]any{"v": v})) != string(mustJSON(t, map[string]any{"v": cp[k]})) {
					t.Errorf("%s: campo %s cambiato", rel, k)
				}
			}
			if len(cp) != len(op)+1 {
				t.Errorf("%s: attesi solo i campi di 0.9.0 più %s", rel, campo)
			}
			if f, _ := cp[campo].(map[string]any); f["type"] != "boolean" {
				t.Errorf("%s: %s deve essere un boolean, trovato %v", rel, campo, cp[campo])
			}
			if !slices.Equal(required(o), required(c)) {
				t.Errorf("%s: %s non deve diventare obbligatorio (required %v → %v)", rel, campo, required(o), required(c))
			}
			if c["additionalProperties"] != false {
				t.Errorf("%s: resta un oggetto chiuso", rel)
			}
		default:
			if string(mustJSON(t, o)) != string(mustJSON(t, c)) {
				t.Errorf("%s: 0.10.0 cambia un file che doveva restare uguale alla 0.9.0", rel)
			}
		}
	}
	check := cur["messages/connector-to-backend/update.check.json"]
	none := cur["messages/backend-to-connector/update.none.json"]
	if check == nil || none == nil {
		t.Fatal("update.check o update.none mancano")
	}
	for rel, doc := range map[string]map[string]any{"update.check": check, "update.none": none} {
		body, _ := props(doc)["body"].(map[string]any)
		if body == nil || len(props(body)) != 0 || body["additionalProperties"] != false {
			t.Errorf("%s: il corpo deve essere un oggetto chiuso e vuoto, trovato %v", rel, body)
		}
	}
	if slices.Contains(required(check), "re") {
		t.Error("update.check: re non è obbligatorio (è una richiesta)")
	}
	if !slices.Contains(required(none), "re") {
		t.Error("update.none: re obbligatorio (risponde a update.check)")
	}
	if slices.Contains(required(cur["messages/backend-to-connector/update.available.json"]), "re") {
		t.Error("update.available: re resta facoltativo, il backend lo manda anche senza richiesta (ADR 0438 D4)")
	}
}

// Motivi di catalog.install.result, ADR 0410 A4 (decisione 4 con la modifica del BOSS del 2026-11-26,
// checksum-mismatch), spec §1.9. L'ordine è quello del contratto.
var wantCatalogReasons = []string{"disabled-on-host", "signature-invalid", "expired", "platform-mismatch",
	"requires-failed", "downgrade", "root-not-allowed", "checksum-mismatch", "step-failed", "timeout", "busy"}

// TestZeroUndiciEstendeZeroDieci: la 0.11.0 (ADR 0410 A4, catalogo di ricette firmate) non toglie nulla
// alla 0.10.0 e non aggiunge file. Cambiano due file soli:
//
//   - objects/recipe.json: expiresAt e source nuovi e OBBLIGATORI, ogni passo diventa oneOf run|fetch,
//     maxItems 32 sui passi, adapter.kind con local-api;
//   - catalog.install.result.json: reason da stringa libera a enum chiuso, detail e stepIndex opzionali.
//
// expiresAt/source obbligatori e l'enum di reason sono le sole STRETTE della storia degli schemi, e sono
// ammesse perché nessuna ricetta e nessun esito esistono in produzione: il backend non ha mai inviato un
// catalog.install e nessun connettore ha mai risposto con un catalog.install.result (README della 0.11.0).
// Ogni altro file resta uguale alla 0.10.0, salvo $id.
func TestZeroUndiciEstendeZeroDieci(t *testing.T) {
	old, cur := loadAll(t, "0.10.0"), loadAll(t, "0.11.0")
	props := func(n map[string]any) map[string]any { p, _ := n["properties"].(map[string]any); return p }
	same := func(a, b any) bool {
		return string(mustJSON(t, map[string]any{"v": a})) == string(mustJSON(t, map[string]any{"v": b}))
	}
	required := func(doc map[string]any) []string {
		var out []string
		r, _ := doc["required"].([]any)
		for _, k := range r {
			out = append(out, k.(string))
		}
		sort.Strings(out)
		return out
	}
	recipe, result := "objects/recipe.json", "messages/connector-to-backend/catalog.install.result.json"
	if len(cur) != len(old) {
		t.Errorf("0.11.0 ha %d file, la 0.10.0 %d: nessun file nuovo atteso", len(cur), len(old))
	}
	for rel, o := range old {
		c, ok := cur[rel]
		if !ok {
			t.Errorf("%s: sparito in 0.11.0", rel)
			continue
		}
		if rel == recipe || rel == result {
			continue
		}
		if string(mustJSON(t, o)) != string(mustJSON(t, c)) {
			t.Errorf("%s: 0.11.0 cambia un file che doveva restare uguale alla 0.10.0", rel)
		}
	}

	// Ricetta.
	or, cr := old[recipe], cur[recipe]
	if cr["additionalProperties"] != false {
		t.Error("recipe: resta un oggetto chiuso")
	}
	op, cp := props(or), props(cr)
	for k, v := range op {
		switch k {
		case "steps", "adapter":
			continue // controllati sotto
		}
		if !same(v, cp[k]) {
			t.Errorf("recipe: campo %s cambiato", k)
		}
	}
	if len(cp) != len(op)+2 {
		t.Errorf("recipe: attesi i campi della 0.10.0 più expiresAt e source, trovati %d", len(cp))
	}
	wantReq := append(required(or), "expiresAt", "source")
	sort.Strings(wantReq)
	if got := required(cr); !slices.Equal(got, wantReq) {
		t.Errorf("recipe: required %v, attesi %v (eccezione dichiarata: expiresAt e source obbligatori)", got, wantReq)
	}
	if e, _ := cp["expiresAt"].(map[string]any); e["$ref"] != "../common.json#/$defs/timestamp" {
		t.Errorf("recipe: expiresAt deve essere un timestamp di common.json, trovato %v", cp["expiresAt"])
	}
	src, _ := cp["source"].(map[string]any)
	if src["additionalProperties"] != false || !slices.Equal(required(src), []string{"channel", "ref"}) {
		t.Errorf("recipe: source chiuso con channel e ref obbligatori, trovato %v", src)
	}
	if ch, _ := props(src)["channel"].(map[string]any); !same(ch["enum"], []any{"npm", "release"}) {
		t.Errorf("recipe: source.channel deve essere [npm release], trovato %v", ch)
	}
	if ref, _ := props(src)["ref"].(map[string]any); ref["minLength"] != float64(1) || ref["maxLength"] != float64(512) {
		t.Errorf("recipe: source.ref 1..512, trovato %v", ref)
	}
	ok := func(name string, re *regexp.Regexp, s string, want bool) {
		if re.MatchString(s) != want {
			t.Errorf("recipe: %s %q atteso valido=%v", name, s, want)
		}
	}
	steps, _ := cp["steps"].(map[string]any)
	if steps["maxItems"] != float64(32) || steps["minItems"] != float64(1) {
		t.Errorf("recipe: passi 1..32, trovato %v..%v", steps["minItems"], steps["maxItems"])
	}
	items, _ := steps["items"].(map[string]any)
	branches, _ := items["oneOf"].([]any)
	if len(branches) != 2 {
		t.Fatalf("recipe: ogni passo è oneOf di due forme (run, fetch), trovato %v", items)
	}
	runStep, fetchStep := branches[0].(map[string]any), branches[1].(map[string]any)
	oldStep, _ := op["steps"].(map[string]any)["items"].(map[string]any)
	if !same(props(oldStep), props(runStep)) || !same(oldStep["required"], runStep["required"]) {
		t.Error("recipe: il passo run deve restare quello della 0.10.0")
	}
	for i, b := range []map[string]any{runStep, fetchStep} {
		if b["additionalProperties"] != false {
			t.Errorf("recipe: forma %d del passo non chiusa: un passo con run E fetch sarebbe valido", i)
		}
	}
	if !slices.Equal(required(fetchStep), []string{"fetch", "timeoutSeconds"}) {
		t.Errorf("recipe: passo fetch con fetch e timeoutSeconds obbligatori, trovato %v", required(fetchStep))
	}
	if !same(props(fetchStep)["timeoutSeconds"], props(runStep)["timeoutSeconds"]) {
		t.Error("recipe: timeoutSeconds uguale nelle due forme")
	}
	fetch, _ := props(fetchStep)["fetch"].(map[string]any)
	if fetch["additionalProperties"] != false || !slices.Equal(required(fetch), []string{"dest", "sha256", "url"}) {
		t.Errorf("recipe: fetch chiuso con url, sha256 e dest obbligatori, trovato %v", fetch)
	}
	fp := props(fetch)
	if len(fp) != 4 {
		t.Errorf("recipe: fetch ha url, sha256, dest, executable; trovati %d campi", len(fp))
	}
	if e, _ := fp["executable"].(map[string]any); e["type"] != "boolean" {
		t.Error("recipe: fetch.executable è un boolean")
	}
	pattern := func(field string) *regexp.Regexp {
		f, _ := fp[field].(map[string]any)
		s, _ := f["pattern"].(string)
		return regexp.MustCompile(s)
	}
	url, sha, dest := pattern("url"), pattern("sha256"), pattern("dest")
	ok("url", url, "https://registry.npmjs.org/x/-/x-1.0.0.tgz", true)
	ok("url", url, "http://example.com/x-1.0.0", false)
	ok("url", url, "file:///etc/passwd", false)
	ok("sha256", sha, strings.Repeat("a", 64), true)
	ok("sha256", sha, strings.Repeat("A", 64), false)
	ok("sha256", sha, strings.Repeat("a", 63), false)
	ok("dest", dest, "opencode-linux-x64.tar.gz", true)
	ok("dest", dest, "a/b", false)
	ok("dest", dest, "..", false)
	ok("dest", dest, ".profile", false)
	ok("dest", dest, "../x", false)
	ok("dest", dest, "", false)
	oa, ca := props(op["adapter"].(map[string]any)), props(cp["adapter"].(map[string]any))
	if !same(oa["id"], ca["id"]) {
		t.Error("recipe: adapter.id cambiato")
	}
	if k, _ := ca["kind"].(map[string]any); !same(k["enum"], []any{"hooks", "output-patterns", "generic", "local-api"}) {
		t.Errorf("recipe: adapter.kind = 0.10.0 + local-api, trovato %v", k)
	}

	// Esito.
	ob, cb := props(props(old[result])["body"].(map[string]any)), props(props(cur[result])["body"].(map[string]any))
	for k, v := range ob {
		if k == "reason" {
			continue
		}
		if !same(v, cb[k]) {
			t.Errorf("catalog.install.result: campo %s cambiato", k)
		}
	}
	if len(cb) != len(ob)+2 {
		t.Errorf("catalog.install.result: attesi i campi della 0.10.0 più detail e stepIndex")
	}
	if !slices.Equal(required(props(old[result])["body"].(map[string]any)),
		required(props(cur[result])["body"].(map[string]any))) {
		t.Error("catalog.install.result: nessun campo nuovo obbligatorio")
	}
	if d, _ := cb["detail"].(map[string]any); d["type"] != "string" || d["maxLength"] != float64(512) {
		t.Errorf("catalog.install.result: detail stringa ≤ 512, trovato %v", d)
	}
	if s, _ := cb["stepIndex"].(map[string]any); s["type"] != "integer" || s["minimum"] != float64(0) {
		t.Errorf("catalog.install.result: stepIndex intero ≥ 0, trovato %v", s)
	}
	if l, _ := cb["logTail"].(map[string]any); l["maxLength"] != float64(8192) {
		t.Error("catalog.install.result: logTail resta ≤ 8192")
	}
}

// TestMotiviDelCatalogoChiusi — [#26 asse B] ADR 0410 A4, spec §1.9: l'enum di reason in
// catalog.install.result 0.11.0 è ESATTAMENTE l'elenco del contratto, nello stesso ordine. Un motivo in
// più o in meno qui deve passare da un amendment, non da una modifica allo schema.
func TestMotiviDelCatalogoChiusi(t *testing.T) {
	cur := loadAll(t, "0.11.0")
	body := cur["messages/connector-to-backend/catalog.install.result.json"]["properties"].(map[string]any)["body"].(map[string]any)
	reason, _ := body["properties"].(map[string]any)["reason"].(map[string]any)
	enum, _ := reason["enum"].([]any)
	var got []string
	for _, r := range enum {
		got = append(got, r.(string))
	}
	if !slices.Equal(got, wantCatalogReasons) {
		t.Errorf("reason %v, attesi %v", got, wantCatalogReasons)
	}
	if _, free := reason["type"]; free {
		t.Error("reason non deve restare una stringa libera accanto all'enum")
	}
}

// TestZeroDodiciEstendeZeroUndici: la 0.12.0 (2026-11-29, ADR 0410 A5, Fase 2 «Codex e OpenCode») non toglie
// nulla alla 0.11.0 e aggiunge SOLO due campi opzionali, fuori dai messaggi delle richieste (che restano il
// contratto della Fase 1, intatto): `adapter` negli elementi di `hello.body.agents` (enum hooks | local-api
// | generic: come il connettore consegna le richieste di quell'agente) e `codexHookWaitSeconds` in
// objects/host-config.json (10..600, default 60: l'attesa dell'hook PermissionRequest di Codex, decisione
// BOSS 2026-11-29). Ogni altro file è identico alla 0.11.0 salvo $id e README.
func TestZeroDodiciEstendeZeroUndici(t *testing.T) {
	old, cur := loadAll(t, "0.11.0"), loadAll(t, "0.12.0")
	props := func(n map[string]any) map[string]any { p, _ := n["properties"].(map[string]any); return p }
	same := func(a, b any) bool {
		return string(mustJSON(t, map[string]any{"v": a})) == string(mustJSON(t, map[string]any{"v": b}))
	}
	hello, hostConfig := "messages/connector-to-backend/hello.json", "objects/host-config.json"
	if len(cur) != len(old) {
		t.Errorf("0.12.0 ha %d file, la 0.11.0 %d: nessun file nuovo atteso", len(cur), len(old))
	}
	for rel, o := range old {
		c, ok := cur[rel]
		if !ok {
			t.Errorf("%s: sparito in 0.12.0", rel)
			continue
		}
		if rel == hello || rel == hostConfig {
			continue
		}
		if string(mustJSON(t, o)) != string(mustJSON(t, c)) {
			t.Errorf("%s: 0.12.0 cambia un file che doveva restare uguale alla 0.11.0", rel)
		}
	}

	// hello: identico salvo agents.items.properties.adapter, opzionale.
	oh, ch := props(props(old[hello])["body"].(map[string]any)), props(props(cur[hello])["body"].(map[string]any))
	for k, v := range oh {
		if k == "agents" {
			continue
		}
		if !same(v, ch[k]) {
			t.Errorf("hello: campo %s cambiato", k)
		}
	}
	if len(ch) != len(oh) {
		t.Errorf("hello: nessun campo nuovo nel body atteso, trovati %d contro %d", len(ch), len(oh))
	}
	oItems, _ := oh["agents"].(map[string]any)["items"].(map[string]any)
	cItems, _ := ch["agents"].(map[string]any)["items"].(map[string]any)
	if !same(oItems["required"], cItems["required"]) || cItems["additionalProperties"] != false {
		t.Errorf("hello.agents.items: required e additionalProperties devono restare quelli della 0.11.0")
	}
	op, cp := props(oItems), props(cItems)
	if len(cp) != len(op)+1 {
		t.Errorf("hello.agents.items: atteso il solo campo nuovo adapter, trovati %d campi contro %d", len(cp), len(op))
	}
	for k, v := range op {
		if !same(v, cp[k]) {
			t.Errorf("hello.agents.items: campo %s cambiato", k)
		}
	}
	if ad, _ := cp["adapter"].(map[string]any); !same(ad["enum"], []any{"hooks", "local-api", "generic"}) {
		t.Errorf("hello.agents.items.adapter: enum [hooks local-api generic], trovato %v", cp["adapter"])
	}

	// host-config: identico salvo codexHookWaitSeconds, opzionale, 10..600, default 60.
	ohc, chc := old[hostConfig], cur[hostConfig]
	if !same(ohc["required"], chc["required"]) || chc["additionalProperties"] != false {
		t.Errorf("host-config: required e additionalProperties devono restare quelli della 0.11.0")
	}
	ohp, chp := props(ohc), props(chc)
	if len(chp) != len(ohp)+1 {
		t.Errorf("host-config: atteso il solo campo nuovo codexHookWaitSeconds, trovati %d contro %d", len(chp), len(ohp))
	}
	for k, v := range ohp {
		if !same(v, chp[k]) {
			t.Errorf("host-config: campo %s cambiato", k)
		}
	}
	w, _ := chp["codexHookWaitSeconds"].(map[string]any)
	if w["type"] != "integer" || w["minimum"] != float64(10) || w["maximum"] != float64(600) || w["default"] != float64(60) {
		t.Errorf("host-config.codexHookWaitSeconds: integer 10..600 default 60, trovato %v", w)
	}
}

// TestZeroTrediciEstendeZeroDodici: la 0.13.0 (2026-11-30, ADR 0410 A6, consenso del dialogo
// d'installazione) non toglie nulla alla 0.12.0 e aggiunge SOLO due campi facoltativi a
// objects/recipe.json: `agentVersion` (1..64, x.y.z con suffisso facoltativo: la versione dell'agente che
// la ricetta installa, la stessa di source.ref) e `termsUrl` (9..512, solo https: le condizioni d'uso del
// produttore). Nessun campo nuovo obbligatorio: le ricette v1 restano valide. Ogni altro file è
// identico alla 0.12.0 salvo $id e README.
func TestZeroTrediciEstendeZeroDodici(t *testing.T) {
	old, cur := loadAll(t, "0.12.0"), loadAll(t, "0.13.0")
	props := func(n map[string]any) map[string]any { p, _ := n["properties"].(map[string]any); return p }
	same := func(a, b any) bool {
		return string(mustJSON(t, map[string]any{"v": a})) == string(mustJSON(t, map[string]any{"v": b}))
	}
	recipe := "objects/recipe.json"
	if len(cur) != len(old) {
		t.Errorf("0.13.0 ha %d file, la 0.12.0 %d: nessun file nuovo atteso", len(cur), len(old))
	}
	for rel, o := range old {
		c, ok := cur[rel]
		if !ok {
			t.Errorf("%s: sparito in 0.13.0", rel)
			continue
		}
		if rel == recipe {
			continue
		}
		if string(mustJSON(t, o)) != string(mustJSON(t, c)) {
			t.Errorf("%s: 0.13.0 cambia un file che doveva restare uguale alla 0.12.0", rel)
		}
	}

	or, cr := old[recipe], cur[recipe]
	if !same(or["required"], cr["required"]) || cr["additionalProperties"] != false {
		t.Errorf("recipe: required e additionalProperties devono restare quelli della 0.12.0")
	}
	op, cp := props(or), props(cr)
	if len(cp) != len(op)+2 {
		t.Errorf("recipe: attesi i soli campi nuovi agentVersion e termsUrl, trovati %d campi contro %d", len(cp), len(op))
	}
	for k, v := range op {
		if !same(v, cp[k]) {
			t.Errorf("recipe: campo %s cambiato", k)
		}
	}
	field := func(name string) (map[string]any, *regexp.Regexp) {
		f, _ := cp[name].(map[string]any)
		s, _ := f["pattern"].(string)
		return f, regexp.MustCompile(s)
	}
	ok := func(name string, re *regexp.Regexp, v string, want bool) {
		if re.MatchString(v) != want {
			t.Errorf("recipe.%s: %q accettato=%v, atteso %v", name, v, !want, want)
		}
	}
	av, avRE := field("agentVersion")
	if av["type"] != "string" || av["minLength"] != float64(1) || av["maxLength"] != float64(64) {
		t.Errorf("recipe.agentVersion: stringa 1..64, trovato %v", av)
	}
	ok("agentVersion", avRE, "2.1.332", true)
	ok("agentVersion", avRE, "0.172.0", true)
	ok("agentVersion", avRE, "1.0.0-beta.1", true)
	ok("agentVersion", avRE, "1.0.0+build.7", true)
	ok("agentVersion", avRE, "v2.4.2", false)
	ok("agentVersion", avRE, "2.4", false)
	ok("agentVersion", avRE, "latest", false)
	tu, tuRE := field("termsUrl")
	if tu["type"] != "string" || tu["minLength"] != float64(9) || tu["maxLength"] != float64(512) {
		t.Errorf("recipe.termsUrl: stringa 9..512, trovato %v", tu)
	}
	ok("termsUrl", tuRE, "https://www.anthropic.com/legal/consumer-terms", true)
	ok("termsUrl", tuRE, "http://example.com/terms", false)
	ok("termsUrl", tuRE, "javascript:alert(1)", false)
}

// TestZeroQuattordiciEstendeZeroTredici — [#26 asse B] ADR 0410 A7, spec §1.8 «Testo con consenso», §1.6,
// §1.11, §2.17: la 0.14.0 non toglie nulla alla 0.13.0 e aggiunge solo ciò che l'amendment prevede: il file
// nuovo events/agent.summary.json (e il suo kind in event.json), permissionMode facoltativo in agent.state,
// la capacità summary in hello.capabilities, summary booleano facoltativo nel welcome. Ogni altro file resta
// byte per byte uguale (salvo $id). Vincolo F4.4 (decisione BOSS 2026-12-08): agent.summary è chiuso e
// nessuna sua proprietà porta l'output del terminale né il prompt dell'utente.
func TestZeroQuattordiciEstendeZeroTredici(t *testing.T) {
	old, cur := loadAll(t, "0.13.0"), loadAll(t, "0.14.0")
	props := func(n map[string]any) map[string]any { p, _ := n["properties"].(map[string]any); return p }
	bodyOf := func(doc map[string]any) map[string]any { b, _ := props(doc)["body"].(map[string]any); return b }
	same := func(a, b any) bool {
		return string(mustJSON(t, map[string]any{"v": a})) == string(mustJSON(t, map[string]any{"v": b}))
	}
	list := func(n any) []string {
		var out []string
		r, _ := n.([]any)
		for _, k := range r {
			out = append(out, k.(string))
		}
		sort.Strings(out)
		return out
	}
	const (
		summary = "events/agent.summary.json"
		state   = "events/agent.state.json"
		event   = "messages/connector-to-backend/event.json"
		hello   = "messages/connector-to-backend/hello.json"
		welcome = "messages/backend-to-connector/welcome.json"
	)
	changed := map[string]bool{state: true, event: true, hello: true, welcome: true}
	if len(cur) != len(old)+1 {
		t.Errorf("0.14.0 ha %d file, la 0.13.0 %d: atteso un solo file nuovo (%s)", len(cur), len(old), summary)
	}
	if _, ok := cur[summary]; !ok {
		t.Fatalf("%s manca in 0.14.0", summary)
	}
	if _, ok := old[summary]; ok {
		t.Errorf("%s non deve esistere in 0.13.0", summary)
	}
	for rel, o := range old {
		c, ok := cur[rel]
		if !ok {
			t.Errorf("%s: sparito in 0.14.0", rel)
			continue
		}
		if changed[rel] {
			continue
		}
		if string(mustJSON(t, o)) != string(mustJSON(t, c)) {
			t.Errorf("%s: 0.14.0 cambia un file che doveva restare uguale alla 0.13.0", rel)
		}
	}

	// agent.state: il solo campo nuovo è permissionMode, facoltativo, con l'insieme di Claude Code 2.1.x.
	os, cs := old[state], cur[state]
	if !same(os["required"], cs["required"]) || !same(os["allOf"], cs["allOf"]) || cs["additionalProperties"] != false {
		t.Error("agent.state: required, allOf e additionalProperties devono restare quelli della 0.13.0")
	}
	if len(props(cs)) != len(props(os))+1 {
		t.Errorf("agent.state: atteso il solo campo nuovo permissionMode, trovati %d campi contro %d", len(props(cs)), len(props(os)))
	}
	for k, v := range props(os) {
		if !same(v, props(cs)[k]) {
			t.Errorf("agent.state: campo %s cambiato", k)
		}
	}
	pm, _ := props(cs)["permissionMode"].(map[string]any)
	if fmt.Sprint(list(pm["enum"])) != "[acceptEdits auto bypassPermissions default dontAsk plan]" {
		t.Errorf("agent.state.permissionMode: enum %v, atteso l'insieme di Claude Code 2.1.x (§1.21)", pm["enum"])
	}

	// La lista ordinata della 0.13.0 più un valore, per confrontarla con quella della 0.14.0.
	plus := func(n any, extra string) string {
		l := append(list(n), extra)
		sort.Strings(l)
		return fmt.Sprint(l)
	}

	// event: il solo cambiamento è il kind agent.summary in più.
	oldKind, curKind := props(bodyOf(old[event]))["kind"].(map[string]any), props(bodyOf(cur[event]))["kind"].(map[string]any)
	if fmt.Sprint(list(curKind["enum"])) != plus(oldKind["enum"], "agent.summary") {
		t.Errorf("event.kind: %v, atteso quello della 0.13.0 più agent.summary", curKind["enum"])
	}
	if !same(bodyOf(old[event])["required"], bodyOf(cur[event])["required"]) {
		t.Error("event: 0.14.0 cambia i campi obbligatori del corpo")
	}
	for k, v := range props(bodyOf(old[event])) {
		if k != "kind" && !same(v, props(bodyOf(cur[event]))[k]) {
			t.Errorf("event body: campo %s cambiato", k)
		}
	}

	// hello: la sola capacità nuova è summary.
	oc, cc := props(bodyOf(old[hello]))["capabilities"].(map[string]any), props(bodyOf(cur[hello]))["capabilities"].(map[string]any)
	oi, ci := oc["items"].(map[string]any), cc["items"].(map[string]any)
	if fmt.Sprint(list(ci["enum"])) != plus(oi["enum"], "summary") {
		t.Errorf("hello.capabilities: %v, atteso quello della 0.13.0 più summary", ci["enum"])
	}
	if !same(bodyOf(old[hello])["required"], bodyOf(cur[hello])["required"]) || len(props(bodyOf(cur[hello]))) != len(props(bodyOf(old[hello]))) {
		t.Error("hello: 0.14.0 cambia i campi del corpo oltre all'enum delle capacità")
	}
	for k, v := range props(bodyOf(old[hello])) {
		if k != "capabilities" && !same(v, props(bodyOf(cur[hello]))[k]) {
			t.Errorf("hello body: campo %s cambiato", k)
		}
	}

	// welcome: il solo campo nuovo è summary, booleano, facoltativo.
	ow, cw := bodyOf(old[welcome]), bodyOf(cur[welcome])
	if !same(ow["required"], cw["required"]) || len(props(cw)) != len(props(ow))+1 {
		t.Errorf("welcome: atteso il solo campo nuovo summary, facoltativo; trovati %d campi contro %d, required %v", len(props(cw)), len(props(ow)), cw["required"])
	}
	for k, v := range props(ow) {
		if !same(v, props(cw)[k]) {
			t.Errorf("welcome body: campo %s cambiato", k)
		}
	}
	if sm, _ := props(cw)["summary"].(map[string]any); sm == nil || sm["type"] != "boolean" {
		t.Errorf("welcome.summary: atteso booleano, trovato %v", props(cw)["summary"])
	}

	// agent.summary: chiuso, coi limiti dell'amendment; nessuna proprietà per l'output del terminale né per
	// il prompt (vincolo F4.4).
	as := cur[summary]
	if as["additionalProperties"] != false {
		t.Error("agent.summary deve essere chiuso")
	}
	ap := props(as)
	if fmt.Sprint(list(as["required"])) != "[agent kind session source truncated]" {
		t.Errorf("agent.summary.required: %v", as["required"])
	}
	wantProps := []string{"agent", "items", "kind", "session", "source", "text", "truncated"}
	var gotProps []string
	for k := range ap {
		gotProps = append(gotProps, k)
	}
	sort.Strings(gotProps)
	if fmt.Sprint(gotProps) != fmt.Sprint(wantProps) {
		t.Errorf("agent.summary.properties: %v, attese %v (elenco chiuso, vincolo F4.4)", gotProps, wantProps)
	}
	for _, vietata := range []string{"output", "buffer", "capture", "transcript", "prompt"} {
		if _, ok := ap[vietata]; ok {
			t.Errorf("agent.summary porta %q: l'output del terminale e il prompt non viaggiano (F4.4)", vietata)
		}
	}
	if fmt.Sprint(list(ap["kind"].(map[string]any)["enum"])) != "[last-message plan tasks]" {
		t.Errorf("agent.summary.kind: %v", ap["kind"])
	}
	if fmt.Sprint(list(ap["source"].(map[string]any)["enum"])) != "[api hook rollout]" {
		t.Errorf("agent.summary.source: %v", ap["source"])
	}
	items := ap["items"].(map[string]any)
	if items["maxItems"] != float64(50) {
		t.Errorf("agent.summary.items: maxItems %v, atteso 50", items["maxItems"])
	}
	item := items["items"].(map[string]any)
	if item["additionalProperties"] != false || fmt.Sprint(list(item["required"])) != "[status title]" {
		t.Errorf("agent.summary.items[]: chiuso con title e status obbligatori, trovato %v", item)
	}
	title := props(item)["title"].(map[string]any)
	if title["maxLength"] != float64(200) || title["minLength"] != float64(1) {
		t.Errorf("agent.summary.items[].title: 1..200, trovato %v", title)
	}
	if fmt.Sprint(list(props(item)["status"].(map[string]any)["enum"])) != "[completed in_progress pending]" {
		t.Errorf("agent.summary.items[].status: %v", props(item)["status"])
	}
	text := ap["text"].(map[string]any)
	if text["maxLength"] != float64(2000) || text["minLength"] != float64(1) {
		t.Errorf("agent.summary.text: 1..2000, trovato %v", text)
	}
	if ap["truncated"].(map[string]any)["type"] != "boolean" {
		t.Errorf("agent.summary.truncated: booleano, trovato %v", ap["truncated"])
	}
	// text solo con last-message, items con gli altri: la regola sta nell'allOf (if/then/else).
	allOf, _ := as["allOf"].([]any)
	if len(allOf) != 1 {
		t.Fatalf("agent.summary.allOf: attesa una regola, trovate %d", len(allOf))
	}
	rule := allOf[0].(map[string]any)
	cond := props(rule["if"].(map[string]any))["kind"].(map[string]any)
	then, els := rule["then"].(map[string]any), rule["else"].(map[string]any)
	if cond["const"] != "last-message" || fmt.Sprint(list(then["required"])) != "[text]" || fmt.Sprint(list(els["required"])) != "[items]" {
		t.Errorf("agent.summary: text solo con last-message e items con gli altri kind, trovato if=%v then=%v else=%v", cond, then, els)
	}
}
