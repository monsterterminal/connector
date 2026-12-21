// Package protocol contiene la busta e i messaggi del protocollo tra connettore e backend.
//
// Riferimento: spec monsterterminal-saas.md, capitolo 1 (protocollo 1), e gli schemi JSON in
// schemas/0.3.0. Ogni decodifica è rigida: un campo sconosciuto rende il messaggio non valido (§1.5).
package protocol

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"time"
)

// Version è il numero intero del protocollo (§1.15).
const Version = 1

// SchemaVersion è la versione degli schemi JSON che questo codice implementa (§1.19).
const SchemaVersion = "0.15.0"

// HeaderSchema dichiara al backend la versione degli schemi, su POST /v1/register e sull'upgrade
// di GET /v1 (§1.15, ADR 0418 D5). Il backend decide da QUESTO header, chiamata per chiamata, se la
// barriera del billing si presenta come BILLING_REQUIRED (da 0.4.0) o come HOST_DISABLED (prima).
const HeaderSchema = "X-MonsterTerminal-Schema"

// MaxFrameBytes è la dimensione massima di un frame (§1.2).
const MaxFrameBytes = 1 << 20

// Tipi di messaggio implementati in questa fetta (§1.6).
const (
	TypeHello        = "hello"
	TypeWelcome      = "welcome"
	TypeConfigUpdate = "config.update"
	TypeError        = "error"
	// TypeSpaceSummary, dagli schemi 0.15.0 (ADR 0410 A9, §2.17): il consenso dello spazio al Resoconto
	// cambiato da vivo. Il backend lo manda solo a chi dichiara schemi ≥ 0.15.0, come questo connettore
	// dalla v0.12.1; senza risposta, come config.update (transport.handleMessage).
	TypeSpaceSummary = "space.summary"
)

// Codici di errore (§1.16).
const (
	CodeMessageInvalid = "MESSAGE_INVALID"
	CodeTypeUnknown    = "TYPE_UNKNOWN"
)

var (
	uuidRE      = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	errorCodeRE = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,63}$`)
)

// ErrInvalid segnala un messaggio che non rispetta lo schema.
var ErrInvalid = errors.New("messaggio non valido")

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// Envelope è la busta comune dei frame di testo (§1.5, schemas/0.3.0/envelope.json).
type Envelope struct {
	Type string          `json:"type"`
	ID   string          `json:"id"`
	Re   string          `json:"re,omitempty"`
	TS   string          `json:"ts"`
	Body json.RawMessage `json:"body"`
}

// NewUUID genera un UUID v4 in minuscolo.
func NewUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("protocol: crypto/rand non disponibile: " + err.Error())
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// Timestamp formatta un istante in RFC 3339 UTC con suffisso Z (§1.20).
func Timestamp(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

// Encode costruisce un frame di testo con busta nuova. re è facoltativo.
func Encode(typ, re string, body any, now time.Time) ([]byte, string, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, "", err
	}
	env := Envelope{Type: typ, ID: NewUUID(), Re: re, TS: Timestamp(now), Body: raw}
	out, err := json.Marshal(env)
	return out, env.ID, err
}

// DecodeStrict decodifica JSON rifiutando campi sconosciuti e dati in coda.
func DecodeStrict(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return invalid("%v", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return invalid("dati in coda dopo l'oggetto JSON")
	}
	return nil
}

// DecodeEnvelope decodifica e valida la busta (§1.5).
func DecodeEnvelope(data []byte) (Envelope, error) {
	var env Envelope
	if err := DecodeStrict(data, &env); err != nil {
		return env, err
	}
	switch {
	case env.Type == "":
		return env, invalid("type mancante")
	case !uuidRE.MatchString(env.ID):
		return env, invalid("id non è un UUID v4")
	case env.Re != "" && !uuidRE.MatchString(env.Re):
		return env, invalid("re non è un UUID v4")
	case len(env.Body) == 0 || env.Body[0] != '{':
		return env, invalid("body mancante o non oggetto")
	}
	if err := validTimestamp(env.TS); err != nil {
		return env, err
	}
	return env, nil
}

func validTimestamp(s string) error {
	if len(s) == 0 || s[len(s)-1] != 'Z' {
		return invalid("ts non è RFC 3339 in UTC")
	}
	if _, err := time.Parse(time.RFC3339Nano, s); err != nil {
		return invalid("ts non è RFC 3339: %v", err)
	}
	return nil
}

// IsUUID dice se s è un UUID v4 in minuscolo.
func IsUUID(s string) bool { return uuidRE.MatchString(s) }

// Agent è un agente rilevato sull'host (§1.20). Adapter (dalla 0.12.0, ADR 0410 A5) dice come il
// connettore sa consegnare le richieste di quell'agente: AdapterHooks, AdapterLocalAPI o
// AdapterGeneric; vuoto = non dichiarato (schemi precedenti) e vale generic per chi legge.
type Agent struct {
	Agent   string `json:"agent"`
	Version string `json:"version"`
	Adapter string `json:"adapter,omitempty"`
}

// Hello è il corpo del primo messaggio del connettore (§1.4, §1.6).
type Hello struct {
	ConnectorVersion      string   `json:"connectorVersion"`
	Protocol              int      `json:"protocol"`
	OS                    string   `json:"os"`
	Arch                  string   `json:"arch"`
	RunAsUser             string   `json:"runAsUser"`
	RunAsRoot             bool     `json:"runAsRoot"`
	Capabilities          []string `json:"capabilities"`
	AutoUpdateEnabled     bool     `json:"autoUpdateEnabled"`
	CatalogInstallEnabled bool     `json:"catalogInstallEnabled"`
	LastAckedSeq          int64    `json:"lastAckedSeq"`
	Agents                []Agent  `json:"agents"`
}

// Recording è la configurazione della registrazione per il replay (§1.11).
type Recording struct {
	Enabled       bool `json:"enabled"`
	RetentionDays *int `json:"retentionDays,omitempty"`
}

// HostConfig è la configurazione decisa dal backend (§1.11).
type HostConfig struct {
	DefaultIdleThresholdSeconds int            `json:"defaultIdleThresholdSeconds"`
	SessionIdleThresholds       map[string]int `json:"sessionIdleThresholds"`
	Recording                   Recording      `json:"recording"`
	MaxChannels                 int            `json:"maxChannels"`
	// AutoUpdate, dalla 0.10.0 (ADR 0438 D6): l'interruttore degli aggiornamenti scelto dal cliente
	// nella pagina Server; assente = acceso. Un manifest con security ignora questo interruttore, mai
	// il file locale dell'host.
	AutoUpdate *bool `json:"autoUpdate,omitempty"`
	// CodexHookWaitSeconds, dalla 0.12.0 (ADR 0410 A5, spec §1.11, §1.23): quanti secondi l'hook
	// PermissionRequest di Codex aspetta la decisione dalla card prima di uscire senza decisione e
	// lasciare il prompt al terminale; 10..600, assente = 120 (decisione BOSS 2026-12-12 dopo il collaudo
	// dal telefono dell'11/12; era 60 dal 2026-11-29). Gli schemi congelati 0.12.0-0.14.0 annotano ancora
	// `default: 60`: è un'annotazione, non un vincolo, e la prossima versione la aggiorna. Non riguarda
	// Claude Code, che tiene la finestra adattiva di §2.12.
	CodexHookWaitSeconds *int `json:"codexHookWaitSeconds,omitempty"`
}

// Limiti e default di codexHookWaitSeconds (objects/host-config.json 0.12.0).
const (
	MinCodexHookWaitSeconds     = 10
	MaxCodexHookWaitSeconds     = 600
	DefaultCodexHookWaitSeconds = 120
)

// AutoUpdateOn legge l'interruttore del backend: assente vale acceso.
func (c HostConfig) AutoUpdateOn() bool { return c.AutoUpdate == nil || *c.AutoUpdate }

// CodexHookWait è l'attesa dell'hook di Codex: assente vale 120 secondi (§1.11; 60 fino al 2026-12-12).
func (c HostConfig) CodexHookWait() time.Duration {
	if c.CodexHookWaitSeconds == nil {
		return DefaultCodexHookWaitSeconds * time.Second
	}
	return time.Duration(*c.CodexHookWaitSeconds) * time.Second
}

// Validate controlla i vincoli di objects/host-config.json.
func (c HostConfig) Validate() error {
	inRange := func(v int) bool { return v >= 60 && v <= 86400 }
	if !inRange(c.DefaultIdleThresholdSeconds) {
		return invalid("defaultIdleThresholdSeconds fuori intervallo")
	}
	for _, v := range c.SessionIdleThresholds {
		if !inRange(v) {
			return invalid("soglia di sessione fuori intervallo")
		}
	}
	if c.SessionIdleThresholds == nil {
		return invalid("sessionIdleThresholds mancante")
	}
	if c.Recording.Enabled {
		if r := c.Recording.RetentionDays; r == nil || *r < 1 || *r > 365 {
			return invalid("recording.retentionDays mancante o fuori intervallo")
		}
	} else if c.Recording.RetentionDays != nil {
		return invalid("recording.retentionDays presente con registrazione spenta")
	}
	if c.MaxChannels < 1 {
		return invalid("maxChannels deve essere almeno 1")
	}
	if w := c.CodexHookWaitSeconds; w != nil && (*w < MinCodexHookWaitSeconds || *w > MaxCodexHookWaitSeconds) {
		return invalid("codexHookWaitSeconds fuori intervallo (%d..%d)", MinCodexHookWaitSeconds, MaxCodexHookWaitSeconds)
	}
	return nil
}

// Welcome è la risposta del backend a hello (§1.4). Summary (dalla 0.14.0, ADR 0410 A7, §1.8 «Testo con
// consenso», §2.17) è il consenso dello spazio di lavoro al «Resoconto intelligente»: il backend lo
// mette a true solo con il flag acceso, l'interruttore dell'owner acceso e la capacità summary
// dichiarata in hello; assente vale falso. È il secondo dei due cancelli (il primo è summary=yes nel
// file dell'host): senza entrambi il connettore non emette agent.summary.
type Welcome struct {
	HostID     string     `json:"hostId"`
	Protocol   int        `json:"protocol"`
	ServerTime string     `json:"serverTime"`
	Config     HostConfig `json:"config"`
	Summary    bool       `json:"summary,omitempty"`
}

// CapabilitySummary è la capacità dichiarata in hello (schemi 0.14.0, ADR 0410 A7 punto 4, §1.11) dal
// connettore che sa emettere agent.summary E ha summary=yes nel file dell'host: senza, il backend non
// manda mai summary: true nel welcome.
const CapabilitySummary = "summary"

// Modalità dei permessi di Claude Code 2.1.x come viaggiano in agent.state (schemi 0.14.0, ADR 0410 A7
// punto 3, §1.21 «Modalità dei permessi»): insieme chiuso. `manual` è un alias di default nel file
// delle impostazioni, non un valore del protocollo.
const (
	ModeDefault           = "default"
	ModeAcceptEdits       = "acceptEdits"
	ModePlan              = "plan"
	ModeBypassPermissions = "bypassPermissions"
	ModeDontAsk           = "dontAsk"
	ModeAuto              = "auto"
)

// PermissionModes è l'enum di events/agent.state.json#permissionMode, nello stesso ordine.
var PermissionModes = []string{ModeDefault, ModeAcceptEdits, ModePlan, ModeBypassPermissions, ModeDontAsk, ModeAuto}

// NormalizePermissionMode porta il permission_mode letto dall'hook nel protocollo: manual → default;
// un valore dell'insieme passa com'è; qualunque altro (vuoto, sconosciuto, troppo lungo) diventa
// vuoto, cioè campo assente, perché lo schema è chiuso.
func NormalizePermissionMode(mode string) string {
	if mode == "manual" {
		return ModeDefault
	}
	for _, m := range PermissionModes {
		if m == mode {
			return m
		}
	}
	return ""
}

// DecodeWelcome decodifica e valida il corpo di welcome.
func DecodeWelcome(body []byte) (Welcome, error) {
	var w Welcome
	if err := DecodeStrict(body, &w); err != nil {
		return w, err
	}
	if !uuidRE.MatchString(w.HostID) {
		return w, invalid("hostId non è un UUID v4")
	}
	if w.Protocol < 1 {
		return w, invalid("protocol mancante")
	}
	if err := validTimestamp(w.ServerTime); err != nil {
		return w, err
	}
	return w, w.Config.Validate()
}

// ConfigUpdate è il corpo di config.update (§1.11).
type ConfigUpdate struct {
	Config HostConfig `json:"config"`
}

// SpaceSummary è il corpo di space.summary (schemi 0.15.0, ADR 0410 A9, §2.17): il backend lo manda a
// ogni connettore collegato dello spazio quando l'owner accende o spegne l'interruttore «Resoconto», nelle
// due direzioni, senza risposta (come config.update). Vale quanto Welcome.Summary e lo sostituisce fino al
// prossimo welcome: con Enabled falso il connettore cancella il testo in memoria e smette di emettere
// agent.summary; con Enabled vero riprende, se summary=yes nel file dell'host.
type SpaceSummary struct {
	Enabled bool `json:"enabled"`
}

// DecodeSpaceSummary decodifica space.summary: corpo chiuso, enabled obbligatorio (schemi 0.15.0). Un
// corpo senza enabled non vale «spento»: è un messaggio fuori schema.
func DecodeSpaceSummary(body []byte) (SpaceSummary, error) {
	var raw struct {
		Enabled *bool `json:"enabled"`
	}
	if err := DecodeStrict(body, &raw); err != nil {
		return SpaceSummary{}, err
	}
	if raw.Enabled == nil {
		return SpaceSummary{}, invalid("space.summary: enabled mancante")
	}
	return SpaceSummary{Enabled: *raw.Enabled}, nil
}

// ErrorBody è il corpo di error (§1.5).
type ErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// DecodeError decodifica e valida il corpo di error.
func DecodeError(body []byte) (ErrorBody, error) {
	var e ErrorBody
	if err := DecodeStrict(body, &e); err != nil {
		return e, err
	}
	if !errorCodeRE.MatchString(e.Code) || len(e.Message) > 2000 {
		return e, invalid("error.code o error.message non validi")
	}
	return e, nil
}
