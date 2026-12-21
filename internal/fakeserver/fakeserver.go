// Package fakeserver è un backend finto che parla il protocollo 0.1.0, SOLO per i test.
//
// Segue il gateway vero (monsterapp, ADR 0409, verbale 2026-10-13) dove il connettore se ne
// accorge: registrazione col token di installazione monouso, NON consumato se il corpo non è
// valido o la macchina è ferma (§1.3); sostituzione solo col token attuale nell'header
// X-MonsterTerminal-Host-Token, stessa macchina, e mai verso un altro spazio di lavoro (409
// HOST_OTHER_TENANT, verifica non consumante POST /v1/register/check: ADR 0409 A2); kill-switch per macchina, 403 HOST_DISABLED
// anche alla registrazione; autenticazione dell'upgrade (§1.4), hello/welcome, ping (§1.2), una
// connessione per host (4409), revoca (4401), kill-switch (4403); giornale col segnalibro che fa
// fede (§1.12: ACK_AHEAD, SEQ_GAP, TRUNCATION_INCOHERENT, troncamento coerente); 50 messaggi al
// secondo per host (§1.17, 4429); rifiuti dell'upgrade 429 con Retry-After e 503; chiusura 1011;
// aggiornamento automatico (schemi 0.10.0, ADR 0438 D4, D6): update.check → update.available (se c'è
// un'offerta) o update.none, update.available spinto, autoUpdate in welcome e config.update,
// update.result registrati per host.
// Non va mai importato dal codice di produzione.
package fakeserver

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"

	"github.com/monsterterminal/connector/internal/protocol"
	"github.com/monsterterminal/connector/internal/register"
)

// HeaderCurrentHostToken è l'header con cui il connettore prova il possesso dell'host da sostituire.
const HeaderCurrentHostToken = "X-MonsterTerminal-Host-Token"

// RateLimit è il limite di messaggi al secondo per host del backend (§1.17).
const RateLimit = 50

type host struct {
	id        string
	machineID string
	tenant    string // spazio di lavoro, quello del token di installazione (ADR 0409 A2)
	revoked   bool
	disabled  bool
	schema    string // X-MonsterTerminal-Schema dichiarato all'ultimo upgrade
	conn      *websocket.Conn
	bookmark  int64
	events    []protocol.Event
	hits      []time.Time
	// terminale (§1.7)
	output    map[uint32][]byte
	frames    []int // dimensione di ogni frame di output ricevuto
	replies   map[string]protocol.Envelope
	closed    []protocol.SessionClosed
	contexts  []protocol.RequestContext
	reqClosed []protocol.RequestClosed
	// aggiornamento automatico (ADR 0438)
	updateResults []protocol.UpdateResult
	updateChecks  int
	// catalogo (ADR 0410 A4)
	catalogProgress []protocol.CatalogInstallProgress
	catalogResults  []protocol.CatalogInstallResult
}

// Offer è un update.available pronto da mandare: il manifest e la sua firma in base64.
type Offer struct {
	Manifest  protocol.UpdateManifest
	Signature string
}

// Rejection è un rifiuto dell'upgrade preparato da un test.
type Rejection struct {
	Status     int
	Code       string
	RetryAfter string // header Retry-After, vuoto = assente
}

// Server è il backend finto.
type Server struct {
	// TLS è il server di prova avviato da New; è nil per un server nato con NewDetached.
	TLS *httptest.Server
	mux *http.ServeMux

	// Notify, se impostata, è chiamata fuori dal lock a ogni evento osservabile ("register",
	// "upgrade", "connect", "hello"): il banco la usa per riscrivere lo stato senza fare polling.
	Notify func(event string)

	// PingInterval è l'intervallo dei ping dell'heartbeat; zero = nessun ping.
	PingInterval time.Duration
	// HelloTimeout: senza hello entro questo tempo il server chiude con 4408.
	HelloTimeout time.Duration
	// ExtraRegisterField aggiunge un campo sconosciuto alla risposta di registrazione.
	ExtraRegisterField bool
	// MinConnectorVersion, se impostata, rifiuta con 426 CONNECTOR_TOO_OLD le registrazioni sotto
	// questa versione secondo CompareVersion (§1.15); il token non si consuma.
	MinConnectorVersion string
	CompareVersion      func(a, b string) int
	// MaxChannels è maxChannels della configurazione mandata in welcome; zero = 12.
	MaxChannels int
	// NoRegisterCheck simula un servizio (nginx o backend) che non conosce POST /v1/register/check:
	// 404 con una pagina HTML, come nginx.
	NoRegisterCheck bool
	// AckDelay rallenta l'elaborazione di ogni evento accettato prima dell'ack, come un DB lento:
	// gli eventi successivi restano in volo.
	AckDelay time.Duration

	mu              sync.Mutex
	installTokens   map[string]time.Time // token -> scadenza
	tokenTenant     map[string]string    // token -> spazio di lavoro; assente = DefaultTenant
	checks          int                  // chiamate a POST /v1/register/check
	hosts           map[string]*host     // sha256(token dell'host) -> host
	disabledMachine map[string]bool
	billingRequired bool
	schemas         []string // X-MonsterTerminal-Schema di ogni register e upgrade, in ordine
	registrations   []register.Info
	replaceHeaders  []string
	hellos          chan protocol.Hello
	connects        int
	upgrades        int
	silent          bool
	rejections      []Rejection
	closeAfterEvent map[int64]websocket.StatusCode
	// aggiornamento automatico (ADR 0438)
	offer       *Offer // risposta a update.check; nil = update.none
	autoUpdate  *bool  // autoUpdate di host-config in welcome e config.update; nil = assente
	codexWait   *int   // codexHookWaitSeconds di host-config (0.12.0); nil = assente (120 s)
	summary     bool   // welcome.summary (0.14.0, ADR 0410 A7): il consenso dello spazio al resoconto
	updateNones int
}

// New avvia il server su TLS con certificato autofirmato (httptest): è la forma dei test.
func New() *Server {
	s := NewDetached()
	s.TLS = httptest.NewTLSServer(s.Handler())
	return s
}

// NewDetached costruisce il server senza ascoltare: chi lo usa lo monta con Handler o Serve su un
// listener proprio (il banco di prova in packaging/banco, con il certificato della sua CA). BaseURL,
// WSURL e Client valgono solo per un server nato con New.
func NewDetached() *Server {
	s := &Server{
		installTokens:   map[string]time.Time{},
		tokenTenant:     map[string]string{},
		hosts:           map[string]*host{},
		disabledMachine: map[string]bool{},
		closeAfterEvent: map[int64]websocket.StatusCode{},
		hellos:          make(chan protocol.Hello, 64),
		HelloTimeout:    10 * time.Second,
	}
	s.mux = http.NewServeMux()
	s.mux.HandleFunc("POST /v1/register", s.handleRegister)
	s.mux.HandleFunc("POST /v1/register/check", s.handleRegisterCheck)
	s.mux.HandleFunc("GET /v1", s.handleWS)
	return s
}

// Handler è il backend finto come http.Handler: POST /v1/register e l'upgrade GET /v1.
func (s *Server) Handler() http.Handler { return s.mux }

// Serve serve il backend finto sul listener dato (già TLS, se serve) finché il listener non si
// chiude; restituisce l'errore di http.Server.Serve, http.ErrServerClosed compreso.
func (s *Server) Serve(ln net.Listener) error {
	srv := &http.Server{Handler: s.mux, ReadHeaderTimeout: 10 * time.Second}
	return srv.Serve(ln)
}

// Close spegne il server e chiude di colpo le connessioni WebSocket aperte, come una caduta.
func (s *Server) Close() {
	s.mu.Lock()
	var open []*websocket.Conn
	for _, h := range s.hosts {
		if h.conn != nil {
			open = append(open, h.conn)
		}
	}
	s.mu.Unlock()
	for _, c := range open {
		c.CloseNow()
	}
	if s.TLS != nil {
		s.TLS.Close()
	}
}

func (s *Server) notify(event string) {
	if s.Notify != nil {
		s.Notify(event)
	}
}

// BaseURL è l'origine https del server.
func (s *Server) BaseURL() string { return s.TLS.URL }

// WSURL è l'indirizzo wss del collegamento.
func (s *Server) WSURL() string { return "wss://" + strings.TrimPrefix(s.TLS.URL, "https://") + "/v1" }

// Client è un client HTTP che si fida SOLO del certificato di questo server.
func (s *Server) Client() *http.Client { return s.TLS.Client() }

// AddInstallToken registra un token di installazione valido per ttl.
func (s *Server) AddInstallToken(tok string, ttl time.Duration) {
	s.AddInstallTokenFor(tok, ttl, DefaultTenant)
}

// DefaultTenant è lo spazio di lavoro dei token aggiunti con AddInstallToken.
const DefaultTenant = "acme"

// AddInstallTokenFor registra un token di installazione di uno spazio di lavoro preciso (ADR 0409 A2).
func (s *Server) AddInstallTokenFor(tok string, ttl time.Duration, tenant string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.installTokens[tok] = time.Now().Add(ttl)
	s.tokenTenant[tok] = tenant
}

// Checks conta le chiamate a POST /v1/register/check.
func (s *Server) Checks() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.checks
}

// HostTenant restituisce lo spazio di lavoro dell'host (vuoto se sconosciuto).
func (s *Server) HostTenant(hostID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h := s.byID(hostID); h != nil {
		return h.tenant
	}
	return ""
}

// InstallTokenUsable dice se il token di installazione è ancora utilizzabile (non consumato).
func (s *Server) InstallTokenUsable(tok string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	exp, ok := s.installTokens[tok]
	return ok && time.Now().Before(exp)
}

// Registrations restituisce i corpi di registrazione accettati.
func (s *Server) Registrations() []register.Info {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]register.Info(nil), s.registrations...)
}

// ReplaceHeaders restituisce l'header della sostituzione di ogni registrazione ("" se assente).
func (s *Server) ReplaceHeaders() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.replaceHeaders...)
}

// Hellos riceve ogni hello valido. Il canale ha 64 posti: chi tiene il server a lungo lo svuota.
func (s *Server) Hellos() <-chan protocol.Hello { return s.hellos }

// Connects conta gli upgrade autenticati.
func (s *Server) Connects() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.connects
}

// Upgrades conta i tentativi di upgrade, rifiutati compresi.
func (s *Server) Upgrades() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.upgrades
}

// AddHost crea un host già registrato e ne restituisce il token.
func (s *Server) AddHost() (hostID, token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addHostLocked("", DefaultTenant)
}

func (s *Server) addHostLocked(machineID, tenant string) (string, string) {
	var b [32]byte
	_, _ = rand.Read(b[:])
	token := "mth_" + base64.RawURLEncoding.EncodeToString(b[:])
	id := protocol.NewUUID()
	s.hosts[hashToken(token)] = &host{id: id, machineID: machineID, tenant: tenant, output: map[uint32][]byte{}, replies: map[string]protocol.Envelope{}}
	return id, token
}

func hashToken(t string) string { h := sha256.Sum256([]byte(t)); return hex.EncodeToString(h[:]) }

func (s *Server) byID(id string) *host {
	for _, h := range s.hosts {
		if h.id == id {
			return h
		}
	}
	return nil
}

// HostRevoked dice se l'host è revocato.
func (s *Server) HostRevoked(hostID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.byID(hostID)
	return h != nil && h.revoked
}

// Bookmark è il segnalibro del backend per l'host: l'ultimo seq accettato.
func (s *Server) Bookmark(hostID string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h := s.byID(hostID); h != nil {
		return h.bookmark
	}
	return -1
}

// SetBookmark impone il segnalibro (per simulare un backend indietro, ACK_AHEAD).
func (s *Server) SetBookmark(hostID string, n int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h := s.byID(hostID); h != nil {
		h.bookmark = n
	}
}

// Events restituisce gli eventi accettati per l'host, in ordine.
func (s *Server) Events(hostID string) []protocol.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h := s.byID(hostID); h != nil {
		return append([]protocol.Event(nil), h.events...)
	}
	return nil
}

// RejectUpgrades fa rifiutare i prossimi tentativi di upgrade, uno per elemento, nell'ordine.
func (s *Server) RejectUpgrades(r ...Rejection) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rejections = append(s.rejections, r...)
}

// CloseAfterEvent chiude la connessione con code dopo aver ACCETTATO l'evento seq, prima dell'ack:
// l'evento è nel segnalibro ma il connettore non lo sa (caduta fra scrittura e conferma).
func (s *Server) CloseAfterEvent(seq int64, code websocket.StatusCode) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeAfterEvent[seq] = code
}

// DisableMachine ferma la macchina col kill-switch: chiude i suoi host con 4403 e rifiuta anche le
// registrazioni da quella macchina con 403 HOST_DISABLED.
func (s *Server) DisableMachine(machineID string) {
	s.mu.Lock()
	s.disabledMachine[machineID] = true
	var ids []string
	for _, h := range s.hosts {
		if h.machineID == machineID {
			ids = append(ids, h.id)
		}
	}
	s.mu.Unlock()
	for _, id := range ids {
		s.Disable(id)
	}
}

// Drop chiude di colpo la connessione dell'host, senza codice: simula una caduta di rete.
func (s *Server) Drop(hostID string) {
	s.mu.Lock()
	h := s.byID(hostID)
	var c *websocket.Conn
	if h != nil {
		c = h.conn
	}
	s.mu.Unlock()
	if c != nil {
		c.CloseNow()
	}
}

// CloseWith chiude la connessione dell'host con un codice qualsiasi (1011, 4429...).
func (s *Server) CloseWith(hostID string, code websocket.StatusCode) {
	s.closeWith(hostID, code, func(*host) {})
}

// Revoke revoca l'host: chiude con 4401 e rifiuta i tentativi successivi con 401 HOST_REVOKED.
func (s *Server) Revoke(hostID string) { s.closeWith(hostID, 4401, func(h *host) { h.revoked = true }) }

// Disable ferma l'host col kill-switch: chiude con 4403 e rifiuta con 403 HOST_DISABLED.
func (s *Server) Disable(hostID string) {
	s.closeWith(hostID, 4403, func(h *host) { h.disabled = true })
}

// RequireBilling mette lo spazio di lavoro senza abbonamento attivo (ADR 0418 D5, §3.13): gli host
// collegati si chiudono con 4402 (o 4403 se all'upgrade avevano dichiarato schemi sotto 0.4.0) e
// registrazioni e upgrade successivi si rifiutano con 402 BILLING_REQUIRED (o 403 HOST_DISABLED per
// i connettori vecchi). AllowBilling toglie la barriera, come un tenant che paga.
func (s *Server) RequireBilling() {
	s.mu.Lock()
	s.billingRequired = true
	type victim struct {
		conn *websocket.Conn
		code websocket.StatusCode
	}
	var victims []victim
	for _, h := range s.hosts {
		if h.conn == nil {
			continue
		}
		code := websocket.StatusCode(4403)
		if schemaAtLeast040(h.schema) {
			code = 4402
		}
		victims = append(victims, victim{h.conn, code})
	}
	s.mu.Unlock()
	for _, v := range victims {
		_ = v.conn.Close(v.code, "")
	}
}

// AllowBilling toglie la barriera del billing: il prossimo tentativo del connettore riesce.
func (s *Server) AllowBilling() { s.mu.Lock(); s.billingRequired = false; s.mu.Unlock() }

// DeclaredSchemas è l'header X-MonsterTerminal-Schema di ogni register e upgrade ricevuti, in
// ordine; stringa vuota = header assente.
func (s *Server) DeclaredSchemas() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.schemas...)
}

// rejectForBilling è la regola del backend (ADR 0418 D5): decide l'header della chiamata corrente.
func rejectForBilling(w http.ResponseWriter, r *http.Request) {
	if schemaAtLeast040(r.Header.Get(protocol.HeaderSchema)) {
		writeJSON(w, http.StatusPaymentRequired, map[string]string{"code": "BILLING_REQUIRED"})
		return
	}
	writeJSON(w, http.StatusForbidden, map[string]string{"code": "HOST_DISABLED"})
}

// schemaAtLeast040 confronta la sola parte numerica di una versione degli schemi con 0.4.0;
// vuoto o illeggibile = vecchio.
func schemaAtLeast040(v string) bool {
	parts := strings.SplitN(strings.SplitN(v, "-", 2)[0], ".", 3)
	if len(parts) != 3 {
		return false
	}
	var n [3]int
	for i, p := range parts {
		x, err := strconv.Atoi(p)
		if err != nil || x < 0 {
			return false
		}
		n[i] = x
	}
	return n[0] > 0 || n[1] >= 4
}

// Silence smette di mandare ping e messaggi: simula un backend muto.
func (s *Server) Silence() { s.mu.Lock(); s.silent = true; s.mu.Unlock() }

func (s *Server) closeWith(hostID string, code websocket.StatusCode, mark func(*host)) {
	s.mu.Lock()
	h := s.byID(hostID)
	var c *websocket.Conn
	if h != nil {
		mark(h)
		c = h.conn
	}
	s.mu.Unlock()
	if c != nil {
		_ = c.Close(code, "")
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	s.mu.Lock()
	s.schemas = append(s.schemas, r.Header.Get(protocol.HeaderSchema))
	s.mu.Unlock()
	// Il token prima del corpo, e NON si consuma finché la registrazione non riesce.
	if !s.InstallTokenUsable(tok) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"code": "INSTALL_TOKEN_INVALID"})
		return
	}
	var info register.Info
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&info); err != nil || info.MachineID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"code": "BODY_INVALID"})
		return
	}
	if s.MinConnectorVersion != "" && s.CompareVersion != nil && s.CompareVersion(info.ConnectorVersion, s.MinConnectorVersion) < 0 {
		writeJSON(w, http.StatusUpgradeRequired, map[string]string{"code": "CONNECTOR_TOO_OLD"})
		return
	}
	current := r.Header.Get(HeaderCurrentHostToken)
	s.mu.Lock()
	if s.disabledMachine[info.MachineID] {
		s.mu.Unlock()
		writeJSON(w, http.StatusForbidden, map[string]string{"code": "HOST_DISABLED"})
		return
	}
	if s.billingRequired {
		s.mu.Unlock()
		rejectForBilling(w, r)
		return
	}
	tenant := s.tenantLocked(tok)
	// ADR 0409 A2: il token attuale di un host vivo di un ALTRO spazio ferma tutto, prima di
	// consumare il token di installazione.
	if current != "" {
		if old := s.hosts[hashToken(current)]; old != nil && !old.revoked && old.tenant != tenant {
			s.mu.Unlock()
			writeJSON(w, http.StatusConflict, map[string]string{"code": "HOST_OTHER_TENANT"})
			return
		}
	}
	if !s.consumeLocked(tok) {
		s.mu.Unlock()
		writeJSON(w, http.StatusUnauthorized, map[string]string{"code": "INSTALL_TOKEN_INVALID"})
		return
	}
	s.registrations = append(s.registrations, info)
	s.replaceHeaders = append(s.replaceHeaders, current)
	// Sostituzione (§1.3): solo col token attuale di un host vivo della stessa macchina. Senza
	// prova, o con una prova che non torna, l'host nuovo nasce accanto al vecchio.
	var replaced *host
	if current != "" {
		if old := s.hosts[hashToken(current)]; old != nil && !old.revoked && old.machineID == info.MachineID {
			old.revoked = true
			replaced = old
		}
	}
	id, token := s.addHostLocked(info.MachineID, tenant)
	extra := s.ExtraRegisterField
	var oldConn *websocket.Conn
	if replaced != nil {
		oldConn = replaced.conn
	}
	s.mu.Unlock()
	if oldConn != nil {
		_ = oldConn.Close(4401, "")
	}
	s.notify("register")
	resp := map[string]any{"hostId": id, "hostToken": token, "tenantLabel": "Acme", "protocol": protocol.Version}
	if extra {
		resp["tenantId"] = "da-non-accettare"
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (s *Server) tenantLocked(tok string) string {
	if t, ok := s.tokenTenant[tok]; ok {
		return t
	}
	return DefaultTenant
}

// handleRegisterCheck è POST /v1/register/check (schemi 0.8.0, ADR 0409 A2): mai consumante.
func (s *Server) handleRegisterCheck(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.checks++
	off := s.NoRegisterCheck
	s.mu.Unlock()
	if off {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, "<html><body><h1>404 Not Found</h1></body></html>")
		return
	}
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !s.InstallTokenUsable(tok) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"code": "INSTALL_TOKEN_INVALID"})
		return
	}
	var body struct {
		MachineID string `json:"machineId"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	current := r.Header.Get(HeaderCurrentHostToken)
	if err := dec.Decode(&body); err != nil || body.MachineID == "" || current == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"code": "BODY_INVALID"})
		return
	}
	s.mu.Lock()
	tenant := s.tenantLocked(tok)
	old := s.hosts[hashToken(current)]
	var resp map[string]any
	switch {
	case old == nil || old.revoked:
		resp = map[string]any{"result": "not-registered"}
	case old.tenant != tenant:
		s.mu.Unlock()
		writeJSON(w, http.StatusConflict, map[string]string{"code": "HOST_OTHER_TENANT"})
		return
	default:
		resp = map[string]any{"result": "same-tenant", "sameMachine": old.machineID == body.MachineID}
	}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) consumeLocked(tok string) bool {
	exp, ok := s.installTokens[tok]
	if !ok || time.Now().After(exp) {
		return false
	}
	delete(s.installTokens, tok)
	return true
}

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	s.notify("upgrade")
	s.mu.Lock()
	s.upgrades++
	s.schemas = append(s.schemas, r.Header.Get(protocol.HeaderSchema))
	if len(s.rejections) > 0 {
		rej := s.rejections[0]
		s.rejections = s.rejections[1:]
		s.mu.Unlock()
		if rej.RetryAfter != "" {
			w.Header().Set("Retry-After", rej.RetryAfter)
		}
		writeJSON(w, rej.Status, map[string]string{"code": rej.Code})
		return
	}
	h := s.hosts[hashToken(tok)]
	switch {
	case h == nil:
		s.mu.Unlock()
		writeJSON(w, http.StatusUnauthorized, map[string]string{"code": "HOST_TOKEN_INVALID"})
		return
	case h.revoked:
		s.mu.Unlock()
		writeJSON(w, http.StatusUnauthorized, map[string]string{"code": "HOST_REVOKED"})
		return
	case h.disabled:
		s.mu.Unlock()
		writeJSON(w, http.StatusForbidden, map[string]string{"code": "HOST_DISABLED"})
		return
	case s.billingRequired:
		s.mu.Unlock()
		rejectForBilling(w, r)
		return
	}
	h.schema = r.Header.Get(protocol.HeaderSchema)
	s.mu.Unlock()

	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(protocol.MaxFrameBytes)

	s.mu.Lock()
	s.connects++
	old := h.conn
	h.conn = conn
	s.mu.Unlock()
	s.notify("connect")
	if old != nil {
		_ = old.Close(4409, "")
	}
	defer func() {
		s.mu.Lock()
		if h.conn == conn {
			h.conn = nil
		}
		s.mu.Unlock()
	}()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	hctx, hcancel := context.WithTimeout(ctx, s.HelloTimeout)
	typ, data, err := conn.Read(hctx)
	hcancel()
	if err != nil {
		_ = conn.Close(4408, "")
		return
	}
	if !s.hit(h) {
		_ = conn.Close(4429, "")
		return
	}
	env, err := protocol.DecodeEnvelope(data)
	var hello protocol.Hello
	if err == nil && typ == websocket.MessageText && env.Type == protocol.TypeHello {
		err = protocol.DecodeStrict(env.Body, &hello)
	} else if err == nil {
		err = protocol.ErrInvalid
	}
	if err != nil {
		_ = conn.Close(websocket.StatusPolicyViolation, "hello non valido")
		return
	}
	s.mu.Lock()
	summaryOn := s.summary
	s.mu.Unlock()
	welcome := protocol.Welcome{
		HostID: h.id, Protocol: protocol.Version, ServerTime: protocol.Timestamp(time.Now()),
		Config: s.hostConfig(), Summary: summaryOn,
	}
	send := func(typ, re string, body any) error {
		frame, _, _ := protocol.Encode(typ, re, body, time.Now())
		return conn.Write(ctx, websocket.MessageText, frame)
	}
	if err := send(protocol.TypeWelcome, env.ID, welcome); err != nil {
		return
	}
	// Dopo welcome, come il backend: chi aspetta hello può mandare subito un comando, e il connettore
	// ignora tutto ciò che arriva prima di welcome.
	s.hellos <- hello
	s.notify("hello")
	// Fa fede il backend (§1.12), come onHello del gateway: ACK_AHEAD se il connettore è avanti,
	// events.ack col segnalibro se differisce e non è zero.
	s.mu.Lock()
	bookmark := h.bookmark
	s.mu.Unlock()
	if hello.LastAckedSeq > bookmark {
		_ = send(protocol.TypeError, env.ID, protocol.ErrorBody{Code: protocol.CodeAckAhead, Message: "lastAckedSeq oltre il segnalibro del backend"})
	}
	if hello.LastAckedSeq != bookmark && bookmark >= 1 {
		_ = send(protocol.TypeEventsAck, "", protocol.EventsAck{UpToSeq: bookmark})
	}

	if s.PingInterval > 0 {
		go func() {
			t := time.NewTicker(s.PingInterval)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					s.mu.Lock()
					silent := s.silent
					s.mu.Unlock()
					if silent {
						continue
					}
					pctx, pc := context.WithTimeout(ctx, s.PingInterval)
					_ = conn.Ping(pctx)
					pc()
				}
			}
		}()
	}
	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		if !s.hit(h) {
			_ = conn.Close(4429, "")
			return
		}
		if typ != websocket.MessageText {
			if ft, ch, payload, ferr := protocol.DecodeFrame(data); ferr == nil && ft == protocol.FrameOutput {
				s.mu.Lock()
				h.output[ch] = append(h.output[ch], payload...)
				h.frames = append(h.frames, len(data))
				s.mu.Unlock()
			}
			continue
		}
		env, err := protocol.DecodeEnvelope(data)
		if err != nil {
			continue
		}
		if env.Type == protocol.TypeUpdateCheck {
			// ADR 0438 D4: con un'offerta risponde update.available, altrimenti update.none, con re.
			s.mu.Lock()
			h.updateChecks++
			offer := s.offer
			if offer == nil {
				s.updateNones++
			}
			s.mu.Unlock()
			if offer != nil {
				_ = send(protocol.TypeUpdateAvailable, env.ID, protocol.UpdateAvailable{Version: offer.Manifest.Version, Manifest: offer.Manifest, Signature: offer.Signature})
			} else {
				_ = send(protocol.TypeUpdateNone, env.ID, struct{}{})
			}
			s.notify("update.check")
			continue
		}
		if env.Type == protocol.TypeUpdateResult {
			var r protocol.UpdateResult
			if json.Unmarshal(env.Body, &r) == nil {
				s.mu.Lock()
				h.updateResults = append(h.updateResults, r)
				s.mu.Unlock()
				s.notify("update.result")
			}
			continue
		}
		if env.Type == protocol.TypeCatalogInstallProgress || env.Type == protocol.TypeCatalogInstallResult {
			// Catalogo (ADR 0410 A4): progresso ed esito decodificati in modo rigido, come il backend.
			s.mu.Lock()
			if env.Re != "" {
				h.replies[env.Re] = env
			}
			if env.Type == protocol.TypeCatalogInstallProgress {
				var p protocol.CatalogInstallProgress
				if protocol.DecodeStrict(env.Body, &p) == nil {
					h.catalogProgress = append(h.catalogProgress, p)
				}
			} else {
				var r protocol.CatalogInstallResult
				if protocol.DecodeStrict(env.Body, &r) == nil {
					h.catalogResults = append(h.catalogResults, r)
				}
			}
			s.mu.Unlock()
			s.notify(env.Type)
			continue
		}
		if env.Type != protocol.TypeEvent {
			s.mu.Lock()
			if env.Re != "" {
				h.replies[env.Re] = env
			}
			if env.Type == protocol.TypeSessionClosed {
				var c protocol.SessionClosed
				if json.Unmarshal(env.Body, &c) == nil {
					h.closed = append(h.closed, c)
				}
			}
			if env.Type == protocol.TypeRequestContext {
				var c protocol.RequestContext
				if json.Unmarshal(env.Body, &c) == nil {
					h.contexts = append(h.contexts, c)
				}
			}
			if env.Type == protocol.TypeRequestClosed {
				var c protocol.RequestClosed
				if json.Unmarshal(env.Body, &c) == nil {
					h.reqClosed = append(h.reqClosed, c)
				}
			}
			s.mu.Unlock()
			continue
		}
		var ev protocol.Event
		if err := protocol.DecodeStrict(env.Body, &ev); err != nil {
			_ = send(protocol.TypeError, env.ID, protocol.ErrorBody{Code: protocol.CodeMessageInvalid, Message: err.Error()})
			continue
		}
		code, upTo := s.ingest(h, ev)
		if code != "" {
			_ = send(protocol.TypeError, env.ID, protocol.ErrorBody{Code: code, Message: "evento rifiutato"})
			continue
		}
		s.mu.Lock()
		closeCode, closeNow := s.closeAfterEvent[ev.Seq]
		delete(s.closeAfterEvent, ev.Seq)
		s.mu.Unlock()
		if closeNow {
			_ = conn.Close(closeCode, "")
			return
		}
		if s.AckDelay > 0 {
			time.Sleep(s.AckDelay)
		}
		if upTo >= 1 {
			_ = send(protocol.TypeEventsAck, env.ID, protocol.EventsAck{UpToSeq: upTo})
		}
		s.notify("event")
	}
}

func (s *Server) maxChannels() int {
	if s.MaxChannels > 0 {
		return s.MaxChannels
	}
	return 12
}

// hostConfig è la configurazione dell'host mandata in welcome e config.update (§1.11).
func (s *Server) hostConfig() protocol.HostConfig {
	s.mu.Lock()
	au := s.autoUpdate
	cw := s.codexWait
	s.mu.Unlock()
	return protocol.HostConfig{DefaultIdleThresholdSeconds: 300, SessionIdleThresholds: map[string]int{}, MaxChannels: s.maxChannels(), AutoUpdate: au, CodexHookWaitSeconds: cw}
}

// SetSummary imposta welcome.summary (0.14.0, ADR 0410 A7): il consenso dello spazio al resoconto, per
// i welcome futuri (il backend lo dice solo nel welcome; chi lo cambia fa ricollegare l'host).
func (s *Server) SetSummary(on bool) {
	s.mu.Lock()
	s.summary = on
	s.mu.Unlock()
}

// PushSpaceSummary cambia il consenso dello spazio da vivo (schemi 0.15.0, ADR 0410 A9 punto 5): lo tiene
// per i welcome futuri, come SetSummary, e manda subito space.summary {enabled} a ogni host collegato,
// senza attendere risposta. Restituisce a quanti host l'ha mandato. Il backend vero lo manda solo a chi
// dichiara schemi ≥ 0.15.0; il banco lo manda a tutti, così si prova anche il TYPE_UNKNOWN dei vecchi.
func (s *Server) PushSpaceSummary(on bool) int {
	s.mu.Lock()
	s.summary = on
	var conns []*websocket.Conn
	for _, h := range s.hosts {
		if h.conn != nil {
			conns = append(conns, h.conn)
		}
	}
	s.mu.Unlock()
	sent := 0
	for _, c := range conns {
		frame, _, err := protocol.Encode(protocol.TypeSpaceSummary, "", protocol.SpaceSummary{Enabled: on}, time.Now())
		if err != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if c.Write(ctx, websocket.MessageText, frame) == nil {
			sent++
		}
		cancel()
	}
	return sent
}

// SummaryMeta è ciò che il banco tiene di un agent.summary: MAI items né text (il banco non è il DB
// del backend e il testo del cliente non deve finire nello status-file).
type SummaryMeta struct {
	Session   string `json:"session"`
	Agent     string `json:"agent"`
	Kind      string `json:"kind"`
	Items     int    `json:"items"`
	TextRunes int    `json:"textRunes"`
	Bytes     int    `json:"bytes"`
	Truncated bool   `json:"truncated"`
}

// Summaries sono gli agent.summary ricevuti dall'host, decodificati.
func (s *Server) Summaries(hostID string) []protocol.AgentSummary {
	var out []protocol.AgentSummary
	for _, ev := range s.Events(hostID) {
		if ev.Kind != protocol.KindAgentSummary {
			continue
		}
		var a protocol.AgentSummary
		if json.Unmarshal(ev.Data, &a) == nil {
			out = append(out, a)
		}
	}
	return out
}

// SummaryStats conta gli agent.summary di tutti gli host e descrive l'ultimo, senza testo.
func (s *Server) SummaryStats() (count int, last *SummaryMeta) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, h := range s.hosts {
		for _, ev := range h.events {
			if ev.Kind != protocol.KindAgentSummary {
				continue
			}
			count++
			var a protocol.AgentSummary
			if json.Unmarshal(ev.Data, &a) != nil {
				continue
			}
			last = &SummaryMeta{Session: a.Session, Agent: a.Agent, Kind: a.Kind, Items: len(a.Items), TextRunes: utf8.RuneCountInString(a.Text), Bytes: len(ev.Data), Truncated: a.Truncated}
		}
	}
	return count, last
}

// SetCodexHookWait imposta codexHookWaitSeconds (0.12.0, §1.11) per i welcome futuri e lo manda subito
// con config.update agli host collegati, anche fuori dai limiti dello schema: il banco prova così il
// rifiuto del connettore. nil = campo assente (60 s).
func (s *Server) SetCodexHookWait(v *int) {
	s.mu.Lock()
	s.codexWait = v
	s.mu.Unlock()
	s.pushConfig()
}

// SetAutoUpdate imposta l'interruttore del backend (ADR 0438 D6) per i welcome futuri e lo manda
// subito con config.update agli host collegati; nil = campo assente (acceso).
func (s *Server) SetAutoUpdate(v *bool) {
	s.mu.Lock()
	s.autoUpdate = v
	s.mu.Unlock()
	s.pushConfig()
}

// pushConfig manda la configurazione corrente con config.update a tutti gli host collegati.
func (s *Server) pushConfig() {
	s.mu.Lock()
	var conns []*websocket.Conn
	for _, h := range s.hosts {
		if h.conn != nil {
			conns = append(conns, h.conn)
		}
	}
	s.mu.Unlock()
	cfg := protocol.ConfigUpdate{Config: s.hostConfig()}
	for _, c := range conns {
		frame, _, _ := protocol.Encode(protocol.TypeConfigUpdate, "", cfg, time.Now())
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = c.Write(ctx, websocket.MessageText, frame)
		cancel()
	}
}

// SetOffer imposta la risposta ai prossimi update.check: update.available con questo manifest; nil
// torna a update.none.
func (s *Server) SetOffer(o *Offer) {
	s.mu.Lock()
	s.offer = o
	s.mu.Unlock()
}

// PushUpdate manda update.available senza richiesta a tutti gli host collegati (ADR 0438 D4: il
// super avanza lo stadio); restituisce quanti lo hanno ricevuto.
func (s *Server) PushUpdate(o Offer) int {
	s.mu.Lock()
	var conns []*websocket.Conn
	for _, h := range s.hosts {
		if h.conn != nil {
			conns = append(conns, h.conn)
		}
	}
	s.mu.Unlock()
	n := 0
	body := protocol.UpdateAvailable{Version: o.Manifest.Version, Manifest: o.Manifest, Signature: o.Signature}
	for _, c := range conns {
		frame, _, _ := protocol.Encode(protocol.TypeUpdateAvailable, "", body, time.Now())
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if c.Write(ctx, websocket.MessageText, frame) == nil {
			n++
		}
		cancel()
	}
	return n
}

// OpenSessionAll apre (o crea) una sessione tmux su tutti gli host collegati con session.open
// (canale 1, interattiva, 80x24): il banco se ne serve per provare che una sessione aperta DAL
// connettore sopravvive al riavvio dell'aggiornamento (ADR 0438 D3 punto 5).
func (s *Server) OpenSessionAll(name string) int {
	s.mu.Lock()
	var ids []string
	for _, h := range s.hosts {
		if h.conn != nil {
			ids = append(ids, h.id)
		}
	}
	s.mu.Unlock()
	n := 0
	for _, id := range ids {
		if _, err := s.SendControl(id, protocol.TypeSessionOpen, protocol.SessionOpen{Channel: 1, Session: name, Create: true, Mode: protocol.ModeInteract, Cols: 80, Rows: 24}); err == nil {
			n++
		}
	}
	return n
}

// UpdateResults sono gli update.result ricevuti dall'host, in ordine.
func (s *Server) UpdateResults(hostID string) []protocol.UpdateResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h := s.byID(hostID); h != nil {
		return append([]protocol.UpdateResult(nil), h.updateResults...)
	}
	return nil
}

// AllUpdateResults sono gli update.result di tutti gli host (il banco ne ha uno, ma sostituito).
func (s *Server) AllUpdateResults() []protocol.UpdateResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []protocol.UpdateResult
	for _, h := range s.hosts {
		out = append(out, h.updateResults...)
	}
	return out
}

// UpdateChecks conta gli update.check ricevuti da tutti gli host; UpdateNones gli update.none mandati.
func (s *Server) UpdateChecks() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, h := range s.hosts {
		n += h.updateChecks
	}
	return n
}

func (s *Server) UpdateNones() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.updateNones
}

// Restarts sono i connector.restarted ricevuti da tutti gli host, in ordine di arrivo per host.
func (s *Server) Restarts() []protocol.ConnectorRestarted {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []protocol.ConnectorRestarted
	for _, h := range s.hosts {
		for _, ev := range h.events {
			if ev.Kind == protocol.KindConnectorRestarted {
				var d protocol.ConnectorRestarted
				if json.Unmarshal(ev.Data, &d) == nil {
					out = append(out, d)
				}
			}
		}
	}
	return out
}

// CatalogInstalled sono gli eventi catalog.installed ricevuti da tutti gli host (ADR 0410 A4).
func (s *Server) CatalogInstalled() []protocol.CatalogInstalled {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []protocol.CatalogInstalled
	for _, h := range s.hosts {
		for _, ev := range h.events {
			if ev.Kind == protocol.KindCatalogInstalled {
				var d protocol.CatalogInstalled
				if protocol.DecodeStrict(ev.Data, &d) == nil {
					out = append(out, d)
				}
			}
		}
	}
	return out
}

func (s *Server) conn(hostID string) *websocket.Conn {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h := s.byID(hostID); h != nil {
		return h.conn
	}
	return nil
}

// SendControl manda un messaggio di controllo all'host collegato e ne restituisce l'id.
func (s *Server) SendControl(hostID, typ string, body any) (string, error) {
	c := s.conn(hostID)
	if c == nil {
		return "", errors.New("host non collegato")
	}
	frame, id, err := protocol.Encode(typ, "", body, time.Now())
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return id, c.Write(ctx, websocket.MessageText, frame)
}

// CatalogInstallAll manda catalog.install a tutti gli host collegati, con la ricetta nei byte dati
// (quelli firmati: encoding/json li ricopia tal quali se sono già compatti e senza <, >, &) e la
// firma in base64; restituisce quanti lo hanno ricevuto.
func (s *Server) CatalogInstallAll(installID string, recipe json.RawMessage, signature string) int {
	s.mu.Lock()
	var ids []string
	for _, h := range s.hosts {
		if h.conn != nil {
			ids = append(ids, h.id)
		}
	}
	s.mu.Unlock()
	n := 0
	for _, id := range ids {
		body := protocol.CatalogInstall{InstallID: installID, Recipe: recipe, Signature: signature,
			ApprovedBy: "6f1c2a7e-3b4d-4e5f-8a9b-0c1d2e3f4a5b", ApprovedAt: protocol.Timestamp(time.Now())}
		if _, err := s.SendControl(id, protocol.TypeCatalogInstall, body); err == nil {
			n++
		}
	}
	return n
}

// CatalogProgress e CatalogResults sono i catalog.install.progress e catalog.install.result di tutti
// gli host, in ordine di arrivo per host.
func (s *Server) CatalogProgress() []protocol.CatalogInstallProgress {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []protocol.CatalogInstallProgress
	for _, h := range s.hosts {
		out = append(out, h.catalogProgress...)
	}
	return out
}

func (s *Server) CatalogResults() []protocol.CatalogInstallResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []protocol.CatalogInstallResult
	for _, h := range s.hosts {
		out = append(out, h.catalogResults...)
	}
	return out
}

// SendInput manda un frame di input (0x02) al canale.
func (s *Server) SendInput(hostID string, ch uint32, data []byte) error {
	c := s.conn(hostID)
	if c == nil {
		return errors.New("host non collegato")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return c.Write(ctx, websocket.MessageBinary, protocol.EncodeFrame(protocol.FrameInput, ch, data))
}

// Contexts sono i request.context ricevuti dall'host (§2.9 punto 2), nell'ordine di arrivo.
func (s *Server) Contexts(hostID string) []protocol.RequestContext {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h := s.byID(hostID); h != nil {
		return append([]protocol.RequestContext(nil), h.contexts...)
	}
	return nil
}

// RequestsClosed sono i request.closed ricevuti dall'host (§2.14), nell'ordine di arrivo.
func (s *Server) RequestsClosed(hostID string) []protocol.RequestClosed {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h := s.byID(hostID); h != nil {
		return append([]protocol.RequestClosed(nil), h.reqClosed...)
	}
	return nil
}

// Reply restituisce la risposta del connettore al messaggio id, se è arrivata.
func (s *Server) Reply(hostID, id string) (protocol.Envelope, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h := s.byID(hostID); h != nil {
		e, ok := h.replies[id]
		return e, ok
	}
	return protocol.Envelope{}, false
}

// Output è l'output ricevuto finora sul canale.
func (s *Server) Output(hostID string, ch uint32) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h := s.byID(hostID); h != nil {
		return append([]byte(nil), h.output[ch]...)
	}
	return nil
}

// OutputFrames sono le dimensioni dei frame di output ricevuti, intestazione compresa.
func (s *Server) OutputFrames(hostID string) []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h := s.byID(hostID); h != nil {
		return append([]int(nil), h.frames...)
	}
	return nil
}

// Closed sono i session.closed ricevuti dall'host.
func (s *Server) Closed(hostID string) []protocol.SessionClosed {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h := s.byID(hostID); h != nil {
		return append([]protocol.SessionClosed(nil), h.closed...)
	}
	return nil
}

// hit applica il limite di 50 messaggi al secondo in finestra scorrevole (§1.17).
func (s *Server) hit(h *host) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	cut := now.Add(-time.Second)
	i := 0
	for i < len(h.hits) && h.hits[i].Before(cut) {
		i++
	}
	h.hits = append(h.hits[i:], now)
	return len(h.hits) <= RateLimit
}

// ingest è classifyEvent del backend: codice di rifiuto ("" = accettato o duplicato) e segnalibro.
func (s *Server) ingest(h *host, ev protocol.Event) (string, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	last := h.bookmark
	if ev.Seq <= last {
		return "", last
	}
	if ev.Kind == protocol.KindJournalTruncated {
		var d protocol.JournalTruncated
		if err := json.Unmarshal(ev.Data, &d); err != nil {
			return protocol.CodeTruncationIncoherent, last
		}
		o, err1 := time.Parse(time.RFC3339Nano, d.OldestDroppedAt)
		n, err2 := time.Parse(time.RFC3339Nano, d.NewestDroppedAt)
		if err1 != nil || err2 != nil || d.DroppedCount != ev.Seq-last || d.FirstKeptSeq != ev.Seq+1 || o.After(n) {
			return protocol.CodeTruncationIncoherent, last
		}
	} else if ev.Seq != last+1 {
		return protocol.CodeSeqGap, last
	}
	h.bookmark = ev.Seq
	h.events = append(h.events, ev)
	return "", ev.Seq
}

// RetryAfter formatta i secondi per Rejection.RetryAfter.
func RetryAfter(d time.Duration) string { return strconv.Itoa(int(d / time.Second)) }
