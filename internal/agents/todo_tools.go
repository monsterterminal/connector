package agents

import (
	"errors"
	"time"
)

// ADR 0410 A9 punto 6 (§1.21): Claude Code 2.1.332-2.1.353 abilita gli strumenti dei compiti solo per i
// modelli 3.x/4.x, Bedrock, cloud, opt-in desktop o con CLAUDE_CODE_ENABLE_TODO_TOOLS=true; con un modello
// Claude 5 gli hook TaskCreated/TaskCompleted non scattano e il riquadro «Compiti» resta vuoto. `hooks
// install -compiti` (opt-in) scrive la variabile nel blocco `env` di ~/.claude/settings.json.

// TodoToolsEnv è la variabile d'ambiente di Claude Code che accende gli strumenti dei compiti.
const TodoToolsEnv = "CLAUDE_CODE_ENABLE_TODO_TOOLS"

// todoToolsOn è il valore che EnableTodoTools scrive (stringa: il blocco env di Claude Code porta stringhe).
const todoToolsOn = "true"

func envMap(m map[string]any) (map[string]any, error) {
	e, ok := m["env"]
	if !ok {
		return map[string]any{}, nil
	}
	em, ok := e.(map[string]any)
	if !ok {
		return nil, errors.New(`"env" nelle impostazioni non è un oggetto: non lo modifico`)
	}
	return em, nil
}

// TodoToolsEnabled dice se il blocco env di settings.json porta già CLAUDE_CODE_ENABLE_TODO_TOOLS=true.
// File assente, illeggibile o malformato: false.
func TodoToolsEnabled(path string) bool {
	m, _, err := readSettings(path)
	if err != nil {
		return false
	}
	em, err := envMap(m)
	if err != nil {
		return false
	}
	v, _ := em[TodoToolsEnv].(string)
	return v == todoToolsOn
}

// EnableTodoTools scrive CLAUDE_CODE_ENABLE_TODO_TOOLS=true nel blocco env di settings.json, lasciando
// ogni altra chiave del file e del blocco. Idempotente: se c'è già non scrive (changed=false). La copia
// di sicurezza è quella di writeSettings (settings.json.monsterterminal-<ts>.bak), presa solo se il file
// esisteva. Un `env` che non è un oggetto, o un file che non è JSON, è un errore e il file non si tocca.
// `hooks remove` non toglie la variabile: è una scelta dell'utente, come la modalità dei permessi.
func EnableTodoTools(path string, now time.Time) (changed bool, backup string, err error) {
	m, mode, err := readSettings(path)
	if err != nil {
		return false, "", err
	}
	em, err := envMap(m)
	if err != nil {
		return false, "", err
	}
	if v, _ := em[TodoToolsEnv].(string); v == todoToolsOn {
		return false, "", nil
	}
	em[TodoToolsEnv] = todoToolsOn
	m["env"] = em
	backup, err = writeSettings(path, m, mode, now)
	if err != nil {
		return false, backup, err
	}
	return true, backup, nil
}
