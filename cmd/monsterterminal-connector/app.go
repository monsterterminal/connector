package main

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/monsterterminal/connector/internal/agents"
	"github.com/monsterterminal/connector/internal/catalog"
	"github.com/monsterterminal/connector/internal/files"
	"github.com/monsterterminal/connector/internal/hostconf"
	"github.com/monsterterminal/connector/internal/hostinfo"
	"github.com/monsterterminal/connector/internal/journal"
	"github.com/monsterterminal/connector/internal/protocol"
	"github.com/monsterterminal/connector/internal/register"
	"github.com/monsterterminal/connector/internal/terminal"
	"github.com/monsterterminal/connector/internal/transport"
	"github.com/monsterterminal/connector/internal/update"
)

const (
	defaultServer    = "https://connect.monsterterminal.com"
	defaultTokenFile = "/etc/monsterterminal/host-token"
	defaultStateDir  = "/var/lib/monsterterminal"
	defaultConfig    = "/etc/monsterterminal/connector.conf"
)

// Codici di uscita (vedi il commento del package).
const (
	exitOK      = 0
	exitError   = 1
	exitUsage   = 2
	exitRevoked = 3
	// register -check (ADR 0409 A2): l'host registrato qui è di un altro spazio di lavoro, oppure il
	// servizio non sa ancora verificarlo. install.sh si ferma in entrambi i casi senza toccare nulla.
	exitOtherTenant      = 4
	exitCheckUnavailable = 5
)

// app raccoglie le dipendenze del comando, sostituibili nei test.
type app struct {
	getenv     func(string) string
	stdin      io.Reader
	stdout     io.Writer
	stderr     io.Writer
	httpClient *http.Client // nil = client di produzione con la verifica TLS di sistema
	collect    func() (hostinfo.Info, error)
	bootTime   func() (time.Time, error)
	now        func() time.Time
	// configure ritocca la configurazione del trasporto (solo test: attese più corte).
	configure func(*transport.Config)
	// tmuxSocket, se non vuoto, è il socket del server tmux (solo test: un server privato).
	tmuxSocket string
	// home e executable: cartella dell'utente e percorso del binario (per gli hook di Claude Code).
	home       func() (string, error)
	executable func() (string, error)
	// paneSession ricava la sessione tmux di un pannello (comando hook).
	paneSession func(pane string) (string, error)
	// sessionProbe legge se un client è collegato e attivo sulla sessione (finestra adattiva, §2.12);
	// nil = tmux sul socket tmuxSocket.
	sessionProbe agents.SessionProbe
	// updateHTTP scarica i binari degli aggiornamenti (ADR 0438); nil = client con la verifica TLS di
	// sistema. I test lo sostituiscono con un trasporto che riscrive l'host di GitHub.
	updateHTTP *http.Client
	// updateTuning ritocca i ritmi del gestore degli aggiornamenti (solo test).
	updateTuning func(*update.Config)
	// systemctl esegue systemctl per apply-update e rollback-check; nil = quello vero.
	systemctl update.Systemctl
	// getuid è l'utente che esegue (per la cartella dell'updater); nil = os.Getuid.
	getuid func() int
	// updateKey è la chiave con cui l'updater riverifica i manifest; nil = mt-updates-2026 incorporata
	// (solo i test la sostituiscono, con una coppia generata lì).
	updateKey ed25519.PublicKey
	// updaterDir e trustedBase: la cartella dell'updater e l'antenato fidato; vuoti = quelli di
	// produzione (<state>-updater e "/"). Solo i test li spostano in una cartella temporanea.
	updaterDir, trustedBase string
	// needrestartDir è la cartella del file di needrestart scritto da apply-update; vuota =
	// /etc/needrestart/conf.d. Solo i test la spostano in una cartella temporanea.
	needrestartDir string
	// recipeKey è la chiave con cui si verificano le ricette del catalogo; nil = mt-recipes-2026
	// incorporata (solo i test la sostituiscono).
	recipeKey ed25519.PublicKey
	// detectAgents rileva gli agenti dell'host per hello e dopo un'installazione; nil = il rilevamento
	// vero (internal/agents.Detect). lookupVersion cerca un comando per i requires; nil = quello vero.
	detectAgents  func(home string) []protocol.Agent
	lookupVersion func(home, name string) (string, bool)
}

func defaultApp() app {
	return app{
		getenv: os.Getenv, stdin: os.Stdin, stdout: os.Stdout, stderr: os.Stderr,
		collect: hostinfo.Collect, bootTime: linuxBootTime, now: time.Now,
		home: os.UserHomeDir, executable: os.Executable, paneSession: tmuxPaneSession,
	}
}

func (a app) run(ctx context.Context, args []string) int {
	log := slog.New(slog.NewTextHandler(a.stderr, nil))
	if len(args) < 1 {
		a.usage()
		return exitUsage
	}
	cmd := args[0]
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(a.stderr)
	server := fs.String("server", defaultServer, "origine https del servizio")
	tokenFile := fs.String("token-file", defaultTokenFile, "file del token dell'host")
	stateDir := fs.String("state-dir", defaultStateDir, "cartella del giornale degli eventi")
	configFile := fs.String("config", defaultConfig, "run, config: impostazioni decise dal cliente sull'host (§1.11); se manca valgono i default")
	replace := fs.Bool("replace", false, "register: sostituisce l'host registrato su questa macchina (serve il suo token attuale)")
	check := fs.Bool("check", false, "register: verifica, senza consumare il token, se l'host registrato qui è dello spazio del token di installazione")
	yes := fs.Bool("yes", false, "hooks install: risponde sì alla domanda di consenso senza terminale")
	compiti := fs.Bool("compiti", false, "hooks install: accende gli strumenti dei compiti di Claude Code (CLAUDE_CODE_ENABLE_TODO_TOOLS=true nel blocco env di settings.json)")
	agent := fs.String("agent", protocol.AgentClaude, "hook, hooks: l'agente dell'hook (claude-code oppure codex, §1.23)")
	serviceUser := fs.String("service-user", "", "apply-update, rollback-check: l'utente del servizio del connettore (User= dell'unità); la cartella di stato deve essere sua")
	if err := fs.Parse(args[1:]); err != nil {
		return exitUsage
	}
	positional := 0
	if cmd == "hook" || cmd == "hooks" {
		positional = 1 // l'evento di Claude Code, oppure install|remove
		// Il parser dei flag si ferma al primo argomento posizionale: `hooks install -yes` perderebbe
		// -yes. I flag dopo l'azione si rileggono.
		if fs.NArg() > 1 {
			action := fs.Arg(0)
			if err := fs.Parse(fs.Args()[1:]); err != nil {
				return exitUsage
			}
			if fs.NArg() > 0 {
				fmt.Fprintf(a.stderr, "argomenti non validi: %q\n", fs.Args())
				return exitUsage
			}
			_ = fs.Parse([]string{action})
		}
	}
	if cmd == "catalog" {
		// catalog path-add <cartella> | catalog extract <archivio> <cartella> | catalog write-default
		// <file> <contenuto> | catalog link <binario> <nome> (§1.9): li chiamano i passi run delle
		// ricette, senza shell.
		positional = catalogArgs(fs.Arg(0))
	}
	if cmd == "hook" {
		// Chiamato da Claude Code o da Codex: non deve mai bloccarli né sporcare la loro uscita (spec
		// §1.21, §1.23). Unica eccezione il codice 2 di UserPromptSubmit in una modalità dei permessi che
		// non chiede (§1.21, 02/12/2026), deciso da cmdHook.
		if fs.NArg() == 1 {
			return a.cmdHook(ctx, fs.Arg(0), *stateDir, *agent)
		}
		return exitOK
	}
	if cmd == "config" {
		// config set CHIAVE VALORE | config get [CHIAVE] (§1.11, ADR 0410 A9 punto 4): il numero degli
		// argomenti dipende dall'azione, i codici d'uscita li decide cmdConfig.
		return a.cmdConfig(fs.Args(), *configFile)
	}
	if fs.NArg() != positional {
		fmt.Fprintf(a.stderr, "argomenti non validi: %q\n", fs.Args())
		return exitUsage
	}

	var err error
	switch cmd {
	case "register":
		if *check {
			if *replace {
				fmt.Fprintln(a.stderr, "register: -check e -replace non vanno insieme")
				return exitUsage
			}
			err = a.cmdRegisterCheck(ctx, *server, *tokenFile)
		} else {
			err = a.cmdRegister(ctx, *server, *tokenFile, *stateDir, *replace)
		}
	case "run":
		err = a.cmdRun(ctx, log, *server, *tokenFile, *stateDir, *configFile)
	case "version":
		fmt.Fprintln(a.stdout, version)
	case "hooks":
		err = a.cmdHooks(fs.Arg(0), *stateDir, *yes, *compiti, *agent)
	case "catalog":
		err = a.cmdCatalog(fs.Args())
	case "apply-update":
		err = a.cmdApplyUpdate(log, *stateDir, *configFile, *serviceUser)
	case "rollback-check":
		err = a.cmdRollbackCheck(log, *stateDir, *configFile, *serviceUser)
	default:
		a.usage()
		return exitUsage
	}
	var apiErr *register.APIError
	switch {
	case err == nil, errors.Is(err, context.Canceled):
		return exitOK
	case errors.As(err, &apiErr) && apiErr.Code == "HOST_OTHER_TENANT":
		log.Error("terminato con errore", "errore", err.Error())
		return exitOtherTenant
	case errors.Is(err, register.ErrCheckUnavailable):
		log.Error("terminato con errore", "errore", err.Error())
		return exitCheckUnavailable
	case errors.Is(err, transport.ErrRevoked), errors.Is(err, transport.ErrTokenInvalid):
		log.Error("collegamento terminato: serve una nuova registrazione", "motivo", err.Error())
		return exitRevoked
	default:
		log.Error("terminato con errore", "errore", err.Error())
		return exitError
	}
}

func (a app) usage() {
	fmt.Fprintln(a.stderr, "uso: monsterterminal-connector register [-replace|-check]|run [-config FILE]|version|hooks install [-agent codex] [-yes] [-compiti]|hooks remove [-agent codex]|catalog path-add CARTELLA|catalog extract ARCHIVIO CARTELLA|catalog write-default FILE CONTENUTO|catalog link BINARIO NOME|config set CHIAVE VALORE|config get [CHIAVE]|apply-update|rollback-check [-server URL] [-token-file PERCORSO] [-state-dir CARTELLA]")
}

func (a app) client(timeout time.Duration) *http.Client {
	if a.httpClient != nil {
		return a.httpClient
	}
	return &http.Client{Timeout: timeout}
}

func (a app) readInstallToken() (string, error) {
	if t := a.getenv("MONSTERTERMINAL_INSTALL_TOKEN"); t != "" {
		return t, nil
	}
	line, err := bufio.NewReader(a.stdin).ReadString('\n')
	if err != nil && line == "" {
		return "", errors.New("token di installazione mancante: impostare MONSTERTERMINAL_INSTALL_TOKEN o passarlo sullo standard input")
	}
	return strings.TrimSpace(line), nil
}

func (a app) cmdRegister(ctx context.Context, server, tokenFile, stateDir string, replace bool) error {
	current := ""
	switch exists := register.TokenExists(tokenFile); {
	case exists && !replace:
		return fmt.Errorf("l'host risulta già registrato (%s esiste): per sostituirlo usare register -replace", tokenFile)
	case !exists && replace:
		return fmt.Errorf("-replace: nessun host da sostituire (%s non esiste)", tokenFile)
	case replace:
		// Prova di possesso (§1.3): il token attuale va al backend, che revoca il vecchio host.
		t, err := register.LoadToken(tokenFile)
		if err != nil {
			return err
		}
		current = t
	}
	tok, err := a.readInstallToken()
	if err != nil {
		return err
	}
	hi, err := a.collect()
	if err != nil {
		return err
	}
	c := register.Client{BaseURL: server, HTTPClient: a.client(30 * time.Second)}
	resp, err := c.Replace(ctx, tok, current, register.Info{
		MachineID: hi.MachineID, Hostname: hi.Hostname, OS: "linux", Distro: hi.Distro,
		DistroVersion: hi.DistroVersion, Arch: hi.Arch, ConnectorVersion: version,
		RunAsUser: hi.User, RunAsRoot: hi.Root,
	})
	if err != nil {
		return err
	}
	if err := register.SaveToken(tokenFile, resp.HostToken); err != nil {
		return err
	}
	// Host nuovo, giornale nuovo: il segnalibro del backend per lui è 0. Prima il token, poi il
	// giornale: con l'ordine inverso un errore sul token lascerebbe il VECCHIO host con un giornale
	// ripartito da 1, i cui eventi il backend scarterebbe come già ricevuti.
	j, err := journal.Open(filepath.Join(stateDir, "journal"), journal.Options{Now: a.now})
	if err != nil {
		return fmt.Errorf("host registrato, ma il giornale degli eventi non si apre (%w): svuotare %s prima di run", err, stateDir)
	}
	lost, err := j.Reset()
	if err != nil {
		return fmt.Errorf("host registrato, ma il giornale degli eventi non si azzera (%w): svuotare %s prima di run", err, stateDir)
	}
	if lost > 0 {
		fmt.Fprintf(a.stderr, "Giornale azzerato per il nuovo host: %d eventi del precedente non consegnati.\n", lost)
	}
	if current != "" {
		fmt.Fprintf(a.stdout, "Host sostituito per %s (nuovo id %s); il precedente è revocato.\n", resp.TenantLabel, resp.HostID)
	} else {
		fmt.Fprintf(a.stdout, "Host registrato per %s (id %s).\n", resp.TenantLabel, resp.HostID)
	}
	return nil
}

// cmdRegisterCheck stampa su una riga l'esito della verifica non consumante (ADR 0409 A2), per
// install.sh: «same-tenant same-machine», «same-tenant other-machine» o «not-registered». Un host di
// un altro spazio esce con exitOtherTenant, un servizio che non sa verificare con exitCheckUnavailable.
func (a app) cmdRegisterCheck(ctx context.Context, server, tokenFile string) error {
	if !register.TokenExists(tokenFile) {
		return fmt.Errorf("-check: nessun host registrato su questa macchina (%s non esiste)", tokenFile)
	}
	current, err := register.LoadToken(tokenFile)
	if err != nil {
		return err
	}
	tok, err := a.readInstallToken()
	if err != nil {
		return err
	}
	hi, err := a.collect()
	if err != nil {
		return err
	}
	c := register.Client{BaseURL: server, HTTPClient: a.client(30 * time.Second)}
	res, err := c.Check(ctx, tok, current, hi.MachineID)
	if err != nil {
		return err
	}
	switch {
	case res.Result == register.CheckNotRegistered:
		fmt.Fprintln(a.stdout, register.CheckNotRegistered)
	case *res.SameMachine:
		fmt.Fprintln(a.stdout, register.CheckSameTenant+" same-machine")
	default:
		fmt.Fprintln(a.stdout, register.CheckSameTenant+" other-machine")
	}
	return nil
}

func (a app) cmdRun(ctx context.Context, log *slog.Logger, server, tokenFile, stateDir, configFile string) error {
	if !strings.HasPrefix(server, "https://") {
		return errors.New("il servizio deve essere https")
	}
	// Le impostazioni del cliente (§1.11) si leggono una volta all'avvio: chi le cambia riavvia il
	// servizio. Un file malformato ferma l'avvio, non lo lascia partire con i default.
	hc, found, err := hostconf.Load(configFile)
	if err != nil {
		return fmt.Errorf("configurazione dell'host: %w", err)
	}
	log.Info("configurazione dell'host", "file", configFile, "presente", found,
		"aggiornamentiAutomatici", hc.AutoUpdate, "installazioneDalCatalogo", hc.CatalogInstall, "resoconto", hc.Summary)
	tok, err := register.LoadToken(tokenFile)
	if err != nil {
		return err
	}
	hi, err := a.collect()
	if err != nil {
		return err
	}
	lock, err := lockStateDir(stateDir)
	if err != nil {
		return err
	}
	defer lock.Close()
	j, err := journal.Open(filepath.Join(stateDir, "journal"), journal.Options{Now: a.now})
	if err != nil {
		return fmt.Errorf("giornale degli eventi: %w", err)
	}
	if err := a.recordStart(log, j, stateDir); err != nil {
		return err
	}
	// Stati degli agenti (spec §1.21): socket degli hook di Claude Code, timer di inattività e
	// richieste di permesso (§2.12).
	tracker, thresholds, requests, oc, summaries := a.startAgents(ctx, log, j, stateDir, hc.Summary)
	// DragMeHere (ADR 0409 A1.5): i file arrivano solo in ~/dragmehere dell'utente di servizio. Senza home
	// leggibile il ricevitore non c'è e il backend riceve TYPE_UNKNOWN.
	var recv transport.Files
	home, herr := a.home()
	if herr == nil && home != "" {
		recv = files.New(files.Config{Home: home, Logger: log})
	} else {
		home = ""
		log.Warn("home dell'utente non trovata: DragMeHere spento su questo host", "errore", fmt.Sprint(herr))
	}
	// Catalogo di ricette firmate (§1.9, ADR 0410 A4): verifica con la chiave delle ricette, esegue
	// con l'utente del connettore, riporta progresso ed esito. Con catalog_install=no rifiuta ogni
	// ricetta con disabled-on-host e non dichiara la capacità.
	ccfg := catalog.Config{
		StateDir: stateDir, Home: home, CatalogInstall: hc.CatalogInstall, Key: a.recipeKey,
		Platform: catalog.HostPlatform{OS: "linux", Arch: hi.Arch, Distro: hi.Distro}, Root: hi.Root,
		Journal: j, Detect: func() []protocol.Agent { return a.detect(home) },
		LookupVersion: func(name string) (string, bool) { return a.lookup(home, name) },
		Env:           func() []string { return catalogEnv(home) }, Logger: log, Now: a.now,
	}
	cat := catalog.New(ccfg)
	// Aggiornamento automatico (ADR 0438 D3, D4): il gestore chiede, verifica e prepara nella sua
	// cartella <state>/update; l'unità root applica. Il file locale è assoluto (D6).
	ucfg := update.Config{
		Dir: filepath.Join(stateDir, update.UpdateSubdir), Version: version, HostAutoUpdate: hc.AutoUpdate,
		HTTPClient: a.updateClient(), Logger: log, Now: a.now,
	}
	if a.updateTuning != nil {
		a.updateTuning(&ucfg)
	}
	upd, err := update.New(ucfg)
	if err != nil {
		return fmt.Errorf("aggiornamenti: %w", err)
	}
	cfg := transport.Config{
		URL:        "wss://" + strings.TrimPrefix(server, "https://") + "/v1",
		Token:      tok,
		HTTPClient: a.client(0), // il WebSocket resta aperto: niente timeout complessivo
		Logger:     log,
		Events:     j,
		Terminal:   terminal.New(terminal.Config{Socket: a.tmuxSocket, Logger: log, OnRedraw: tracker.NoteRedraw}),
		Requests:   requests,
		Files:      recv,
		Updates:    upd,
		Catalog:    cat,
		Now:        a.now,
		Hello: func() protocol.Hello {
			// Gli agenti si rilevano a ogni hello (§1.11): al più un tetto di --version, in parallelo.
			return protocol.Hello{
				ConnectorVersion: version, Protocol: protocol.Version, OS: "linux", Arch: hi.Arch,
				RunAsUser: hi.User, RunAsRoot: hi.Root, Capabilities: a.capabilities(hc.CatalogInstall, oc.Reachable(), hc.Summary),
				AutoUpdateEnabled: hc.AutoUpdate, CatalogInstallEnabled: hc.CatalogInstall,
				Agents: a.agentsWithAdapter(home, oc),
			}
		},
	}
	// Le soglie di inattività, l'interruttore degli aggiornamenti e l'attesa dell'hook di Codex vengono
	// dalla configurazione dell'host (§1.11, ADR 0438 D6, ADR 0410 A5).
	cfg.OnWelcome = func(w protocol.Welcome) {
		thresholds.Set(w.Config)
		upd.SetBackendAutoUpdate(w.Config.AutoUpdate)
		requests.SetCodexWait(w.Config.CodexHookWait())
		// Il secondo cancello del resoconto (ADR 0410 A7): assente vale falso, a ogni welcome.
		summaries.SetSpaceConsent(w.Summary)
	}
	cfg.OnConfig = func(c protocol.HostConfig) {
		thresholds.Set(c)
		upd.SetBackendAutoUpdate(c.AutoUpdate)
		requests.SetCodexWait(c.CodexHookWait())
	}
	// Il consenso dello spazio cambiato da vivo (schemi 0.15.0, ADR 0410 A9 punto 5): vale quanto
	// welcome.summary fino al prossimo welcome. Spento cancella il testo in memoria; acceso riprende solo
	// con summary=yes nel file dell'host.
	cfg.OnSpaceSummary = func(on bool) { summaries.SetSpaceConsent(on) }
	if a.configure != nil {
		a.configure(&cfg)
	}
	if bancoBrokenHello != "" {
		// Solo i banchi di prova (packaging/banco, scenario «rollback»): un binario che registra il
		// proprio avvio ma non arriva mai a welcome, per provare il ritorno alla versione precedente.
		return errors.New("binario di banco: hello volutamente rotto (bancoBrokenHello), non mi collego")
	}
	err = transport.Run(ctx, cfg)
	// Uscita regolare (segnale): la prossima partenza non è un crash.
	if errors.Is(err, context.Canceled) || errors.Is(err, transport.ErrRevoked) || errors.Is(err, transport.ErrTokenInvalid) {
		if merr := markStopped(stateDir); merr != nil {
			log.Warn("stato di arresto non scritto", "errore", merr.Error())
		}
	}
	return err
}

// runState è il segno lasciato da ogni avvio: quando è partito e se è ancora in corsa. Un avvio
// che trova running=true sa che il precedente non è uscito in modo regolare.
type runState struct {
	StartedAt string `json:"startedAt"`
	Running   bool   `json:"running"`
}

func runStatePath(stateDir string) string { return filepath.Join(stateDir, "run.json") }

// recordStart scrive connector.restarted (§1.8) se c'è stato un avvio precedente, e segna questo.
func (a app) recordStart(log *slog.Logger, j *journal.Journal, stateDir string) error {
	now := a.now()
	var prev runState
	hadPrev := false
	if raw, err := os.ReadFile(runStatePath(stateDir)); err == nil {
		hadPrev = json.Unmarshal(raw, &prev) == nil
	}
	prevVersion := j.LastVersion()
	if prevVersion != "" && protocol.IsSemver(prevVersion) && protocol.IsSemver(version) {
		rebooted := false
		if hadPrev && a.bootTime != nil {
			if boot, err := a.bootTime(); err == nil {
				if started, err := time.Parse(time.RFC3339Nano, prev.StartedAt); err == nil {
					rebooted = boot.After(started)
				}
			}
		}
		reason := restartReason(prevVersion, version, rebooted, hadPrev && prev.Running)
		if _, err := j.Append(protocol.KindConnectorRestarted, protocol.ConnectorRestarted{
			PreviousVersion: prevVersion, Version: version, Reason: reason,
		}); err != nil {
			return fmt.Errorf("connector.restarted: %w", err)
		}
		log.Info("riavvio registrato", "motivo", reason, "versionePrecedente", prevVersion)
	}
	if err := j.SetLastVersion(version); err != nil {
		return err
	}
	return writeRunState(stateDir, runState{StartedAt: protocol.Timestamp(now), Running: true})
}

func markStopped(stateDir string) error {
	var st runState
	if raw, err := os.ReadFile(runStatePath(stateDir)); err == nil {
		_ = json.Unmarshal(raw, &st)
	}
	st.Running = false
	return writeRunState(stateDir, st)
}

func writeRunState(stateDir string, st runState) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	tmp := runStatePath(stateDir) + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, runStatePath(stateDir))
}

// restartReason sceglie il motivo di connector.restarted (enum dello schema 0.1.0): il cambio di
// versione prima di tutto, poi il riavvio della macchina, poi l'uscita irregolare.
func restartReason(prevVersion, curVersion string, hostRebooted, unclean bool) string {
	switch c := protocol.CompareSemver(curVersion, prevVersion); {
	case c > 0:
		return "update"
	case c < 0:
		return "rollback"
	}
	switch {
	case hostRebooted:
		return "host-reboot"
	case unclean:
		return "crash"
	default:
		return "service-restart"
	}
}

// linuxBootTime legge l'istante di avvio della macchina da /proc/stat (btime).
func linuxBootTime() (time.Time, error) {
	f, err := os.Open("/proc/stat")
	if err != nil {
		return time.Time{}, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "btime "); ok {
			n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			if err != nil {
				return time.Time{}, err
			}
			return time.Unix(n, 0), nil
		}
	}
	return time.Time{}, errors.New("btime assente in /proc/stat")
}
