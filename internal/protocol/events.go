package protocol

import (
	"encoding/json"
	"regexp"
)

// Tipi di messaggio degli eventi (§1.6, §1.8, §1.12).
const (
	TypeEvent     = "event"
	TypeEventsAck = "events.ack"
)

// Kind degli eventi implementati (§1.8; schemi events/*.json).
const (
	KindConnectorRestarted = "connector.restarted"
	KindJournalTruncated   = "journal.truncated"
)

// Codici di errore del giornale lato backend (§1.12, §1.16, emendamento 2026-10-14).
const (
	// CodeAckAhead: il lastAckedSeq di hello è oltre il segnalibro del backend.
	CodeAckAhead = "ACK_AHEAD"
	// CodeSeqGap: un evento oltre il segnalibro del backend senza un troncamento coerente.
	CodeSeqGap = "SEQ_GAP"
	// CodeTruncationIncoherent: journal.truncated non coerente con il segnalibro del backend.
	CodeTruncationIncoherent = "TRUNCATION_INCOHERENT"
)

// MaxCounter è il tetto dei contatori (seq, lastAckedSeq, firstKeptSeq, droppedCount): 2^53 − 1 (§1.20).
const MaxCounter = 1<<53 - 1

// MaxEventDataBytes è il limite del campo data di un evento serializzato (§1.8).
const MaxEventDataBytes = 4096

// Event è il corpo del messaggio event (§1.8).
type Event struct {
	Seq  int64           `json:"seq"`
	Kind string          `json:"kind"`
	At   string          `json:"at"`
	Data json.RawMessage `json:"data"`
}

// EventsAck è il corpo di events.ack (§1.12): il backend ha ricevuto tutto fino a UpToSeq.
type EventsAck struct {
	UpToSeq int64 `json:"upToSeq"`
}

// DecodeEventsAck decodifica e valida events.ack.
func DecodeEventsAck(body []byte) (EventsAck, error) {
	var a EventsAck
	if err := DecodeStrict(body, &a); err != nil {
		return a, err
	}
	if a.UpToSeq < 1 || a.UpToSeq > MaxCounter {
		return a, invalid("upToSeq fuori intervallo")
	}
	return a, nil
}

// ConnectorRestarted è il data di connector.restarted (§1.8, §1.20).
type ConnectorRestarted struct {
	PreviousVersion string `json:"previousVersion"`
	Version         string `json:"version"`
	Reason          string `json:"reason"`
}

// Motivi del riavvio (§1.20).
var RestartReasons = []string{"update", "rollback", "host-reboot", "service-restart", "crash"}

// JournalTruncated è il data di journal.truncated (§1.12, forma coerente dell'emendamento 2026-10-14):
// il troncamento prende il seq dell'ULTIMO evento scartato; DroppedCount = seq − segnalibro del
// backend; FirstKeptSeq = seq + 1; OldestDroppedAt <= NewestDroppedAt.
type JournalTruncated struct {
	DroppedCount    int64  `json:"droppedCount"`
	FirstKeptSeq    int64  `json:"firstKeptSeq"`
	OldestDroppedAt string `json:"oldestDroppedAt"`
	NewestDroppedAt string `json:"newestDroppedAt"`
}

var semverRE = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(-[0-9A-Za-z.-]+)?$`)

// IsSemver dice se s è una versione semver (§1.20).
func IsSemver(s string) bool { return semverRE.MatchString(s) }

// Evento agent.state (§1.8, ADR 0410 D1; waitingFor e requestId dagli schemi 0.2.0, §2.9).
const KindAgentState = "agent.state"

// Stati dell'agente: insieme chiuso di ADR 0410 D1.
const (
	StateWorking   = "lavora"
	StateWaiting   = "attende-input"
	StateFinished  = "ha-finito"
	StateError     = "errore"
	StateIdle      = "inattivo"
	SourceHook     = "hook"
	SourceIdle     = "idle-timer"
	WaitPermission = "permesso"
	WaitQuestion   = "domanda"
	WaitUnknown    = "sconosciuto"
	AgentClaude    = "claude-code"
	AgentCodex     = "codex"    // Fase 2 (ADR 0410 A5): hook PermissionRequest di Codex CLI
	AgentOpenCode  = "opencode" // Fase 2 (ADR 0410 A5): servizio locale di OpenCode (local-api)
	AgentGeneric   = "generic"

	// Adattatori con cui il connettore sa consegnare le richieste di un agente: hello.agents[].adapter
	// (schemi 0.12.0, ADR 0410 A5). Assente = AdapterGeneric.
	AdapterHooks    = "hooks"
	AdapterLocalAPI = "local-api"
	AdapterGeneric  = "generic"
)

// AgentStates e WaitingFor sono gli enum dello schema, nello stesso ordine.
var (
	AgentStates   = []string{StateWorking, StateWaiting, StateFinished, StateError, StateIdle}
	AgentSources  = []string{SourceHook, "output-pattern", SourceIdle}
	WaitingForAll = []string{WaitPermission, WaitQuestion, WaitUnknown}
)

// AgentState è il data di agent.state. WaitingFor e RequestID solo con attende-input. PermissionMode
// (dalla 0.14.0, ADR 0410 A7 punto 3) è la modalità dei permessi di Claude Code letta dall'hook, già
// normalizzata (NormalizePermissionMode); il livello generico non la manda.
type AgentState struct {
	Session        string `json:"session"`
	Agent          string `json:"agent"`
	State          string `json:"state"`
	Source         string `json:"source"`
	WaitingFor     string `json:"waitingFor,omitempty"`
	RequestID      string `json:"requestId,omitempty"`
	PermissionMode string `json:"permissionMode,omitempty"`
}

// Evento agent.summary (schemi 0.14.0, ADR 0410 A7, §1.8 «Testo con consenso», §2.17): compiti ed
// esito di una sessione. È l'UNICO evento che porta testo del cliente, e il connettore lo emette solo
// con summary=yes nel file dell'host E summary: true nel welcome dello spazio. L'oggetto è chiuso:
// session, agent, kind, items, text, source, truncated. Nessun posto per l'output del terminale né per
// il prompt dell'utente (vincolo F4.4).
const KindAgentSummary = "agent.summary"

// Kind del resoconto: lista dei compiti (Claude Code TaskCreated/TaskCompleted), ultimo messaggio
// dell'agente (Claude Code Stop), piano (Codex update_plan).
const (
	SummaryTasks       = "tasks"
	SummaryLastMessage = "last-message"
	SummaryPlan        = "plan"
)

// Da dove viene il resoconto: hook dell'agente, API locale (OpenCode, lotto L1b), file di rollout (Codex).
const (
	SummarySourceHook    = "hook"
	SummarySourceAPI     = "api"
	SummarySourceRollout = "rollout"
)

// Stato di un compito o di un passo del piano.
const (
	ItemPending    = "pending"
	ItemInProgress = "in_progress"
	ItemCompleted  = "completed"
)

// SummaryReasonNoPlanTool è il solo valore di reason (schemi 0.15.0, ADR 0410 A9): ammesso solo con kind
// plan e items vuoto, dice che l'agente non espone il piano (Codex senza lo strumento update_plan, collaudo
// L4 del 21/12/2026), così la vista lo dice invece di tacere. Non esiste negli schemi 0.14.0: il connettore
// lo emette dalla v0.12.1, che dichiara gli schemi 0.15.0 (Summaries.emit, solo allo Stop di Codex).
const SummaryReasonNoPlanTool = "no-plan-tool"

// Enum dello schema events/agent.summary.json, nello stesso ordine.
var (
	SummaryKinds   = []string{SummaryTasks, SummaryLastMessage, SummaryPlan}
	SummarySources = []string{SummarySourceHook, SummarySourceAPI, SummarySourceRollout}
	ItemStatuses   = []string{ItemPending, ItemInProgress, ItemCompleted}
	// SummaryReasons è l'enum di reason, dagli schemi 0.15.0.
	SummaryReasons = []string{SummaryReasonNoPlanTool}
)

// Massimi dei campi di agent.summary (events/agent.summary.json). Il tetto di 4 KiB sul data
// serializzato (MaxEventDataBytes) prevale su questi: FitSummary taglia e lo dice con Truncated.
const (
	MaxSummaryItems      = 50
	MaxSummaryTitleRunes = 200
	MaxSummaryTextRunes  = 2000
)

// SummaryItem è un compito (tasks) o un passo del piano (plan).
type SummaryItem struct {
	Title  string `json:"title"`
	Status string `json:"status"`
}

// AgentSummary è il data di agent.summary. Items solo con tasks e plan (anche vuoto: lo schema lo
// vuole), Text solo con last-message; Truncated è sempre presente: il connettore sa sempre se ha
// tagliato. La serializzazione segue il kind (MarshalJSON): mai items e text insieme.
type AgentSummary struct {
	Session   string        `json:"session"`
	Agent     string        `json:"agent"`
	Kind      string        `json:"kind"`
	Items     []SummaryItem `json:"items"`
	Text      string        `json:"text"`
	Source    string        `json:"source"`
	Truncated bool          `json:"truncated"`
	// Reason, dagli schemi 0.15.0 (ADR 0410 A9): SummaryReasonNoPlanTool, solo con kind plan e items
	// vuoto; vuoto = assente (gli schemi 0.14.0 non lo conoscono).
	Reason string `json:"reason,omitempty"`
}

// MarshalJSON scrive text con last-message e items (array, anche vuoto) con tasks e plan, come
// l'allOf di events/agent.summary.json.
func (s AgentSummary) MarshalJSON() ([]byte, error) {
	if s.Kind == SummaryLastMessage {
		return json.Marshal(struct {
			Session   string `json:"session"`
			Agent     string `json:"agent"`
			Kind      string `json:"kind"`
			Text      string `json:"text"`
			Source    string `json:"source"`
			Truncated bool   `json:"truncated"`
		}{s.Session, s.Agent, s.Kind, s.Text, s.Source, s.Truncated})
	}
	items := s.Items
	if items == nil {
		items = []SummaryItem{}
	}
	return json.Marshal(struct {
		Session   string        `json:"session"`
		Agent     string        `json:"agent"`
		Kind      string        `json:"kind"`
		Items     []SummaryItem `json:"items"`
		Source    string        `json:"source"`
		Truncated bool          `json:"truncated"`
		Reason    string        `json:"reason,omitempty"`
	}{s.Session, s.Agent, s.Kind, items, s.Source, s.Truncated, s.Reason})
}
