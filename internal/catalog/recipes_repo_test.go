package catalog

// Test di corrispondenza (#26, asse B) sulle ricette VERE del repository, recipes/<recipeId>/<ver>.json
// (spec §1.9 riscritta il 2026-11-26, ADR 0410 A4, piano di Fase 3 §3 L4 e decisioni 6-7 come
// modificate dal BOSS il 26/11 in §7.1): ogni ricetta è valida contro objects/recipe.json 0.11.0, è nei
// byte canonici che si firmano, dichiara il canale ufficiale in `source` coerente coi passi, non porta
// «latest» né http, ha `adapter.kind` hooks solo per Claude Code (con `hooks install -yes` ultimo
// passo) e generic per gli altri, e dove esiste la firma del BOSS (`.sig`) la firma si verifica con la
// chiave mt-recipes-2026 incorporata nel binario, attraverso lo stesso ParseRecipe del connettore.

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

func recipesRoot() string { return filepath.Join("..", "..", "recipes") }

type repoRecipe struct {
	path, sigPath string
	raw           []byte
	sig           string // base64, vuota se il file .sig non c'è
	r             Recipe
}

func loadRepoRecipes(t *testing.T) []repoRecipe {
	t.Helper()
	var out []repoRecipe
	err := filepath.WalkDir(recipesRoot(), func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".json") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rr := repoRecipe{path: path, sigPath: path + ".sig", raw: raw}
		if sig, err := os.ReadFile(rr.sigPath); err == nil {
			rr.sig = strings.TrimSpace(string(sig))
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&rr.r); err != nil {
			t.Errorf("%s: %v", path, err)
			return nil
		}
		out = append(out, rr)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) == 0 {
		t.Fatal("nessuna ricetta in recipes/: il catalogo della Fase 3 ne prevede almeno tre (L4)")
	}
	return out
}

// TestRicetteDelRepositoryRispettanoLoSchema: ogni ricetta è valida contro objects/recipe.json e passa
// la stessa Validate del connettore (§1.18: una ricetta fuori schema è signature-invalid sull'host).
func TestRicetteDelRepositoryRispettanoLoSchema(t *testing.T) {
	v := newValidator(t)
	for _, rr := range loadRepoRecipes(t) {
		if err := v.validateJSON("objects/recipe.json", rr.raw); err != nil {
			t.Errorf("%s: schema: %v", rr.path, err)
		}
		if err := rr.r.Validate(rr.raw); err != nil {
			t.Errorf("%s: Validate: %v", rr.path, err)
		}
	}
}

// TestRicetteDelRepositorySonoCanonicheECoerentiColPercorso: i byte del file sono la forma canonica
// (sono quelli che il BOSS firma e che il backend manda tal quali) e recipes/<id>/<ver>.json dice il
// vero su recipeId e recipeVersion.
func TestRicetteDelRepositorySonoCanonicheECoerentiColPercorso(t *testing.T) {
	pathRE := regexp.MustCompile(`recipes/([a-z0-9][a-z0-9-]*)/([1-9][0-9]*)\.json$`)
	for _, rr := range loadRepoRecipes(t) {
		canon, err := Canonical(json.RawMessage(rr.raw))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(canon, rr.raw) {
			t.Errorf("%s: non è in forma canonica (jq -cjS .)", rr.path)
		}
		m := pathRE.FindStringSubmatch(filepath.ToSlash(rr.path))
		if m == nil {
			t.Errorf("%s: non è recipes/<recipeId>/<recipeVersion>.json", rr.path)
			continue
		}
		if m[1] != rr.r.RecipeID {
			t.Errorf("%s: recipeId %q", rr.path, rr.r.RecipeID)
		}
		if v, _ := strconv.Atoi(m[2]); v != rr.r.RecipeVersion {
			t.Errorf("%s: recipeVersion %d", rr.path, rr.r.RecipeVersion)
		}
	}
}

// TestRicetteDelRepositoryVersioniFissateECanaleUfficiale: §1.9 «le versioni sono fissate: niente
// latest», solo https, e `source` coerente coi passi (npm → npm install -g pacchetto@versione; release
// → un fetch dell'URL versionato del vendor con sha256), con la scadenza entro il tetto di 180 giorni
// (il «già scaduta» lo controlla la CI con scripts/valida-ricetta.sh: qui si verifica il tetto).
func TestRicetteDelRepositoryVersioniFissateECanaleUfficiale(t *testing.T) {
	latest := regexp.MustCompile(`(?i)(^|[^a-z])latest([^a-z]|$)`)
	for _, rr := range loadRepoRecipes(t) {
		if latest.Match(rr.raw) {
			t.Errorf("%s: contiene «latest»", rr.path)
		}
		if bytes.Contains(bytes.ToLower(rr.raw), []byte("http://")) {
			t.Errorf("%s: contiene http://", rr.path)
		}
		var fetched []string
		npmRef := false
		for _, s := range rr.r.Steps {
			if s.Fetch != nil {
				fetched = append(fetched, s.Fetch.URL)
			} else if filepath.Base(s.Run[0]) == "npm" && in(rr.r.Source.Ref, s.Run) {
				npmRef = true
			}
		}
		switch rr.r.Source.Channel {
		case "npm":
			if !strings.Contains(rr.r.Source.Ref, "@") || !npmRef || len(fetched) > 0 {
				t.Errorf("%s: source npm %q non coerente coi passi", rr.path, rr.r.Source.Ref)
			}
			if !hasRequire(rr.r, "node") {
				t.Errorf("%s: una ricetta npm richiede node (§1.9: node solo dove il canale è npm)", rr.path)
			}
		case "release":
			if !in(rr.r.Source.Ref, fetched) {
				t.Errorf("%s: source release %q non è scaricato da un passo fetch", rr.path, rr.r.Source.Ref)
			}
			if hasRequire(rr.r, "node") {
				t.Errorf("%s: una ricetta release non richiede node (§1.9)", rr.path)
			}
		}
		exp, err := time.Parse(time.RFC3339Nano, rr.r.ExpiresAt)
		if err != nil {
			t.Errorf("%s: expiresAt: %v", rr.path, err)
		} else if exp.After(time.Now().Add(181 * 24 * time.Hour)) {
			t.Errorf("%s: expiresAt %s oltre 180 giorni da oggi", rr.path, rr.r.ExpiresAt)
		}
	}
}

func hasRequire(r Recipe, name string) bool {
	for _, q := range r.Requires {
		if q.Name == name {
			return true
		}
	}
	return false
}

// TestRicetteDelRepositoryAdattatoreCoerente: decisione 7 del piano di Fase 3 — Claude Code `hooks`
// con `monsterterminal-connector hooks install -yes` come ultimo passo (la conferma dell'owner vale come
// consenso); adapter.id = agent. Codex e OpenCode: `generic` nella versione 1 (Fase 3), e dalla
// versione 2 (Fase 2, piano del 2026-11-29 decisione 7, ADR 0410 A4 punto 14 e A5) Codex `hooks` con
// ultimo passo `hooks install -agent codex -yes` (spec §1.23 punto 1), OpenCode `local-api` senza
// passo hook (§1.24). Le ricette di versione 2 le scrive il lotto L4: il test le aspetta.
func TestRicetteDelRepositoryAdattatoreCoerente(t *testing.T) {
	seen := map[string]bool{}
	for _, rr := range loadRepoRecipes(t) {
		seen[rr.r.Agent] = true
		if rr.r.Adapter.ID != rr.r.Agent {
			t.Errorf("%s: adapter.id %q diverso da agent %q", rr.path, rr.r.Adapter.ID, rr.r.Agent)
		}
		last := rr.r.Steps[len(rr.r.Steps)-1].Run
		lastStep := strings.Join(last, " ")
		hooksStep := lastStep == "/usr/local/bin/monsterterminal-connector hooks install -yes"
		codexHooksStep := lastStep == "/usr/local/bin/monsterterminal-connector hooks install -agent codex -yes"
		fase2 := rr.r.RecipeVersion >= 2
		switch rr.r.Agent {
		case "claude-code":
			if rr.r.Adapter.Kind != "hooks" {
				t.Errorf("%s: Claude Code vuole adapter.kind hooks, trovato %q", rr.path, rr.r.Adapter.Kind)
			}
			if !hooksStep {
				t.Errorf("%s: l'ultimo passo di Claude Code deve essere hooks install -yes, trovato %q", rr.path, last)
			}
		case "codex":
			switch {
			case fase2 && rr.r.Adapter.Kind != "hooks":
				t.Errorf("%s: Codex dalla versione 2 vuole adapter.kind hooks (§1.23), trovato %q", rr.path, rr.r.Adapter.Kind)
			case fase2 && !codexHooksStep:
				t.Errorf("%s: l'ultimo passo di Codex dalla versione 2 deve essere hooks install -agent codex -yes, trovato %q", rr.path, last)
			case !fase2 && rr.r.Adapter.Kind != "generic":
				t.Errorf("%s: Codex nella versione 1 vuole adapter.kind generic (Fase 3), trovato %q", rr.path, rr.r.Adapter.Kind)
			case !fase2 && (hooksStep || codexHooksStep):
				t.Errorf("%s: Codex nella versione 1 non installa hook", rr.path)
			}
		case "opencode":
			want := "generic"
			if fase2 {
				want = "local-api"
			}
			if rr.r.Adapter.Kind != want {
				t.Errorf("%s: OpenCode nella versione %d vuole adapter.kind %s, trovato %q", rr.path, rr.r.RecipeVersion, want, rr.r.Adapter.Kind)
			}
			if hooksStep || codexHooksStep {
				t.Errorf("%s: OpenCode non installa hook (adattatore local-api, §1.24)", rr.path)
			}
		default:
			t.Errorf("%s: agente %q fuori dai tre della Fase 3", rr.path, rr.r.Agent)
		}
	}
	for _, a := range []string{"claude-code", "codex", "opencode"} {
		if !seen[a] {
			t.Errorf("nessuna ricetta per %s", a)
		}
	}
}

// TestRicetteDelRepositoryFirmate: dove c'è <ver>.json.sig la firma è di mt-recipes-2026 sui byte esatti
// del file, verificata con lo stesso ParseRecipe del connettore (chiave nil = quella incorporata).
// Senza .sig la ricetta è una bozza in attesa della firma del BOSS: il test lo dice e non fallisce.
func TestRicetteDelRepositoryFirmate(t *testing.T) {
	for _, rr := range loadRepoRecipes(t) {
		if rr.sig == "" {
			t.Logf("%s: senza firma (bozza in attesa della firma del BOSS)", rr.path)
			continue
		}
		r, err := ParseRecipe(rr.raw, rr.sig, nil)
		if err != nil {
			t.Errorf("%s: firma %s non valida con mt-recipes-2026: %v", rr.path, rr.sigPath, err)
			continue
		}
		if r.RecipeID != rr.r.RecipeID {
			t.Errorf("%s: ParseRecipe legge %q", rr.path, r.RecipeID)
		}
		// Un byte in più e la stessa firma non vale più: si firma il file, non il suo significato.
		if _, err := ParseRecipe(append(append([]byte{}, rr.raw...), '\n'), rr.sig, nil); err == nil {
			t.Errorf("%s: la firma vale anche con un a capo in più", rr.path)
		}
	}
}

// TestRicetteDelRepositoryV2 — [#26 asse B] ADR 0410 A6 (schemi 0.13.0): ogni ricetta v2 del repository
// porta agentVersion, che è la versione fissata in source.ref (delimitata, non un prefisso), e termsUrl
// https; l'adattatore è quello dell'agente (Claude Code e Codex hooks, OpenCode local-api). Le cinque
// ricette del catalogo hanno tutte la loro v2. Nelle v1 i due campi restano facoltativi.
func TestRicetteDelRepositoryV2(t *testing.T) {
	wantKind := map[string]string{"claude-code": "hooks", "codex": "hooks", "opencode": "local-api"}
	seen := map[string]bool{}
	for _, rr := range loadRepoRecipes(t) {
		if rr.r.RecipeVersion < 2 {
			continue
		}
		seen[rr.r.RecipeID] = true
		if got, want := rr.r.Adapter.Kind, wantKind[rr.r.Agent]; got != want {
			t.Errorf("%s: adapter.kind %q, atteso %q per %s", rr.path, got, want, rr.r.Agent)
		}
		v := rr.r.AgentVersion
		if v == "" {
			t.Errorf("%s: agentVersion assente in una ricetta v2", rr.path)
		} else if !regexp.MustCompile(`(^|[^0-9.])` + regexp.QuoteMeta(v) + `($|[^0-9A-Za-z.+-])`).MatchString(rr.r.Source.Ref) {
			t.Errorf("%s: agentVersion %q non è la versione di source.ref %q", rr.path, v, rr.r.Source.Ref)
		}
		if !strings.HasPrefix(rr.r.TermsURL, "https://") {
			t.Errorf("%s: termsUrl %q non https", rr.path, rr.r.TermsURL)
		}
	}
	for _, id := range []string{"claude-code", "codex-amd64", "codex-arm64", "opencode-amd64", "opencode-arm64"} {
		if !seen[id] {
			t.Errorf("nessuna ricetta v2 per %s", id)
		}
	}
}

// TestRicetteDelRepositoryOpenCodeV3 — [#26 asse B] TD-MT-RICETTA-OPENCODE-PERMESSI (collaudo Fase 2
// dell'11/12/2026): OpenCode nasce con permission.bash ed edit su allow, esegue senza chiedere, non emette
// permission.asked e l'adattatore local-api non ha nulla da portare sulla card. Dalla v3 le ricette
// OpenCode chiudono con `catalog write-default .config/opencode/opencode.json <json>` (timeout 30), con i
// permessi bash ed edit su «ask» e lo $schema di OpenCode, e la guida all'autenticazione dice al cliente
// del file e di riaprire la shell. Entrambe le architetture hanno la v3. Il passo nuovo non sostituisce
// extract e path-add: la v3 è la v2 più quel passo.
func TestRicetteDelRepositoryOpenCodeV3(t *testing.T) {
	seen := map[string]bool{}
	for _, rr := range loadRepoRecipes(t) {
		if rr.r.Agent != "opencode" || rr.r.RecipeVersion < 3 {
			continue
		}
		seen[rr.r.RecipeID] = true
		last := rr.r.Steps[len(rr.r.Steps)-1]
		if len(last.Run) != 5 || strings.Join(last.Run[:4], " ") != "/usr/local/bin/monsterterminal-connector catalog write-default .config/opencode/opencode.json" {
			t.Errorf("%s: l'ultimo passo non è catalog write-default di ~/.config/opencode/opencode.json: %q", rr.path, last.Run)
			continue
		}
		if last.TimeoutSeconds != 30 {
			t.Errorf("%s: timeoutSeconds %d, atteso 30", rr.path, last.TimeoutSeconds)
		}
		var cfg struct {
			Schema     string            `json:"$schema"`
			Permission map[string]string `json:"permission"`
		}
		dec := json.NewDecoder(strings.NewReader(last.Run[4]))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&cfg); err != nil {
			t.Errorf("%s: il contenuto non è il JSON atteso: %v", rr.path, err)
		}
		if cfg.Schema != "https://opencode.ai/config.json" || cfg.Permission["bash"] != "ask" || cfg.Permission["edit"] != "ask" || len(cfg.Permission) != 2 {
			t.Errorf("%s: permessi %v, attesi bash ed edit su ask", rr.path, cfg.Permission)
		}
		var extract, pathAdd bool
		for _, s := range rr.r.Steps[:len(rr.r.Steps)-1] {
			if len(s.Run) > 2 && s.Run[1] == "catalog" {
				extract = extract || s.Run[2] == "extract"
				pathAdd = pathAdd || s.Run[2] == "path-add"
			}
		}
		if !extract || !pathAdd {
			t.Errorf("%s: la v3 deve tenere extract e path-add della v2", rr.path)
		}
		for _, want := range []string{"~/.config/opencode/opencode.json", "exec bash -l", "ask"} {
			if !strings.Contains(rr.r.Auth.Instructions, want) {
				t.Errorf("%s: auth.instructions senza %q", rr.path, want)
			}
		}
	}
	for _, id := range []string{"opencode-amd64", "opencode-arm64"} {
		if !seen[id] {
			t.Errorf("nessuna ricetta v3 per %s", id)
		}
	}
}
