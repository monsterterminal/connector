# Changelog

## v0.12.1 — non datata

- **Schemi 0.15.0** (ADR 0410 A9, collaudo L4 del 21/12/2026): `space.summary` backend→connettore (consenso
  dello spazio da vivo, due direzioni), `reason: no-plan-tool` in `agent.summary`, `default: 120` in
  `host-config`. Dalla v0.12.1 il connettore **dichiara 0.15.0** (`SchemaVersion`, header
  `X-MonsterTerminal-Schema` su register e upgrade).
- **Vincolo di rilascio**: il backend con `CONNECTOR_SCHEMA_VERSION 0.15.0` deve essere in produzione
  PRIMA del tag v0.12.1, perché un connettore che dichiara 0.15.0 sia accettato. Il tag è del BOSS;
  l'import nel registro delle release segue il tag.
- **Resoconto acceso e spento da vivo** (ADR 0410 A9 punto 5, §2.17; collaudo L4 del 21/12: il cliente
  accendeva l'interruttore e non succedeva niente fino a un riavvio del connettore). Il connettore
  gestisce `space.summary {enabled}`, senza risposta come `config.update`: vale quanto `welcome.summary`
  fino al prossimo welcome. Con `false` cancella il testo in memoria e smette di emettere (log «Resoconto
  spento dallo spazio di lavoro»); con `true` riprende se ha `summary=yes` nel file dell'host (log
  «Resoconto acceso»). Un corpo fuori schema riceve `MESSAGE_INVALID` e il consenso resta com'era. Il
  banco finto ha `PushSpaceSummary` e il comando `space-summary` di `mt-fakeserver`.
- **Codex senza piano lo dice** (ADR 0410 A9 punto 7, §1.8, §2.17): quando il rollout non contiene
  `update_plan` (Codex 0.172.0 non offre lo strumento in sessione singola) il connettore emette
  `agent.summary` con `kind: plan`, `items` vuoto e `reason: no-plan-tool` invece di tacere. Solo allo
  `Stop`, non a ogni `PostToolUse`, e una volta per sessione finché non compare un piano vero (che lo
  riarma); la sessione dimenticata o il consenso spento azzerano. Il log «resoconto inviato» porta
  `motivo=no-plan-tool`.
- **Timer di inattività: il ridisegno del connettore non è attività, e dopo il silenzio resta il nome
  dell'adattatore** (ADR 0410 A9 punto 10, §1.21). Il terminale annota ogni ridisegno che chiede
  (aggancio di un canale, `session.refresh`, `session.resize`) PRIMA del comando; un campione di attività
  di tmux che cade entro 2 secondi da un ridisegno non vale e resta l'ultimo accettato, così aprire la
  sessione dal telefono non la fa più passare a «lavora». Allo scadere dei 30 minuti di silenzio di un
  adattatore la sessione non passa più al livello generico: resta col nome dell'ultimo adattatore,
  `inattivo` con `source: idle-timer` (la vista dice «silenzioso da…»), e torna a `lavora` con lo stesso
  nome quando l'output riprende; nessun campo nuovo in `agent.state`. Fa eccezione la sessione chiusa
  dall'adattatore (`SessionEnd`): l'agente è uscito e la sessione torna al livello generico come prima.
- **Timer di inattività su `window_activity`** (ADR 0410 A9 punto 10, gamba (a)): l'attività di una
  sessione è il massimo di `#{window_activity}` delle sue finestre (`list-windows -a`) invece di
  `#{session_activity}`, che tmux muove anche quando un client si aggancia o chiede un ridisegno. La
  premessa è provata con tmux vero (`internal/terminal/activity_misura_test.go`); se la misura la
  smentisse, questa voce si ritira e resta la grazia sui ridisegni annotati.
- **Log del primo welcome anche senza Resoconto** (ADR 0410 A9 punto 10): «Resoconto spento al
  collegamento: summary=no nel file dell'host» oppure «…: lo spazio di lavoro non ha acceso
  l'interruttore Resoconto», una volta per processo.
  `host-config`; il connettore dichiara ancora 0.14.0 finché il lotto v0.12.1 non gestisce `space.summary`.
- **Output del terminale accorpato: un frame ogni 20 ms o 4 KiB** (ADR 0410 A9 punto 2, collaudo L4 del
  21/12/2026): il ritardo di accorpamento passa da 5 a 20 ms e un canale con almeno 4 KiB in attesa parte
  subito, svegliando il mittente (prima partiva in anticipo solo a 64 KiB); taglio a 64 KiB e
  contropressione invariati. Quando il client tmux esce da solo il residuo in coda si spedisce prima di
  `session.closed` invece di buttarlo; alla chiusura chiesta dal backend e alla caduta si scarta come prima.
- **Finestre tmux alla misura del client più grande** (ADR 0410 A9 punto 3): a ogni `session.open`, prima
  dell'aggancio, il connettore imposta `window-size largest` sulle finestre della sessione (`set-option -w`
  per finestra, mai `-g`), così un canale piccolo non restringe la finestra per gli altri (il 21/12 la
  finestra «lavoro» è rimasta a 6 righe per 83 minuti). Una finestra con `window-size` già impostata
  dall'utente non si tocca, e nemmeno le sessioni se il valore globale nel suo `tmux.conf` non è il default
  `latest`; nel log una volta per sessione. Il telefono con `fitRows` segue il cursore per comportamento di
  tmux (riceve le righe in fondo, dove sta la riga d'inserimento dell'agente: condizione del BOSS, provata
  con tmux vero); nessun `ignore-size` sui client del PC. Il client tmux di un canale chiuso o caduto era
  già staccato: ora c'è il test.
- **`config set` e `config get`** (ADR 0410 A9 punto 4, spec §1.11 emendata): `monsterterminal-connector
  config set summary yes|no` (e `auto_update`, `catalog_install`) valida col parser di `run`, rimpiazza la
  riga della chiave conservando commenti e ordine (o la aggiunge in coda; il file assente nasce con le righe
  di commento di install.sh) e riscrive il file in modo atomico (temporaneo nella stessa cartella con
  permessi e proprietario del file, fsync, rename). Idempotente: con il valore già in vigore non scrive e lo
  dice. Non riavvia nulla: stampa `sudo systemctl restart monsterterminal-connector`. Senza i diritti per
  scrivere esce con «serve root: sudo monsterterminal-connector config set …» prima di toccare il file.
  Ripara anche il file che un `tee -a` ha lasciato con la chiave ripetuta (rifiutato dal parser, host
  fermo): le righe della chiave collassano in una. `user`, `server` e `installed_version` si leggono con
  `config get` ma `config set` non le scrive (le scrive l'installatore e `run` non le usa per decidere).
- **`hooks install -compiti`** (ADR 0410 A9 punto 6, §1.21): Claude Code 2.1.332-2.1.353 con un modello
  Claude 5 tiene spenti gli strumenti dei compiti, quindi `TaskCreated`/`TaskCompleted` non scattano e il
  riquadro «Compiti» resta vuoto. Con `-compiti` (opt-in, solo install di Claude Code) il connettore scrive
  `CLAUDE_CODE_ENABLE_TODO_TOOLS=true` nel blocco `env` di `~/.claude/settings.json`, lasciando ogni altra
  chiave, con la copia di sicurezza `settings.json.monsterterminal-<ts>.bak`; idempotente («Compiti già
  accesi»); un `env` che non è un oggetto non si tocca. Senza il flag, se la variabile manca, stampa come
  accenderli. `hooks remove` non la toglie. Due scritture di `settings.json` nello stesso secondo (gli
  hook, poi il blocco `env`) non sovrascrivono più la copia di sicurezza: resta quella del file di prima.
- **Catalogo: aiutante `catalog link <binario> <nome>`** (ADR 0410 A9 punto 9, §1.9): `catalog path-add`
  scrive solo in `~/.profile` e vale per le shell di login nuove, quindi nelle sessioni tmux già aperte
  `opencode` e `codex` non si trovano. `catalog link` crea il collegamento `~/.local/bin/<nome>` → binario
  (cartella creata 0755 se manca): bersaglio nella home anche risolti i collegamenti, file regolare
  eseguibile; nome di un solo segmento (lettere, cifre, `. _ + -`, al massimo 64 caratteri, senza punto o
  trattino in testa). Idempotente; un collegamento che punta altrove si sostituisce in modo atomico; un
  file o una cartella dell'utente con quel nome restano come sono («esiste già e non è un collegamento del
  catalogo: non lo tocco»). Ogni scrittura passa da `os.Root` sulla home, come `write-default`. Le ricette
  v4 di OpenCode e Codex che lo usano arrivano in una PR a parte, con la firma del BOSS.

## v0.12.0 — non datata

- **Codex: l'attesa dell'hook di permesso passa da 60 a 120 secondi di default** (decisione BOSS del
  2026-12-12; TD-MT-CODEX-FINESTRA-60S, collaudo Fase 2 dell'11/12: dal telefono a schermo bloccato, fra
  push, sblocco, apertura della card e tocco, tre tentativi su tre hanno superato il minuto). Cambia il
  solo valore che vale quando il backend non manda `codexHookWaitSeconds` (`DefaultCodexHookWaitSeconds`,
  `CodexHookWait()`, l'attesa di partenza del gestore delle richieste, la deadline del contesto e la
  guida di `agents notify`); i limiti 10..600 e il valore per server dal pannello dell'host non cambiano,
  e con un backend ≥ 0.12.0 vale sempre quello che il backend manda. Gli schemi congelati 0.12.0-0.14.0
  annotano ancora `default: 60` (annotazione, non vincolo): la prossima versione degli schemi lo aggiorna.
- **Adattatore OpenCode**: dopo la scadenza della card, la risposta data nel terminale riporta la
  sessione a `lavora` (spec §1.24 punto 4; collaudo Fase 2 dell'11/12, TD-MT-OPENCODE-STATO-DOPO-SCADENZA).
  Alla scadenza l'adattatore non dimentica più l'abbinamento `per_…` → sessione tmux: lo tiene in una
  mappa delle scadute (tetto 256 voci, svuotata a ogni `server.connected` quando si rileggono le
  pendenti), così la `permission.replied` tardiva applica comunque `agent.state` `lavora` (log
  «richiesta di OpenCode risolta» con `scaduta=true`). Nulla cambia per la card: la risposta tardiva
  resta `superata`, nessun `request.closed`, nessuna reply a OpenCode dopo la scadenza. Sul banco
  srv2062366 una richiesta aperta alle 19:03:39 UTC e scaduta alle 19:05:39, risolta nel terminale
  verso le 19:07, lasciava la sessione in `attende-input/permesso` finché un'altra richiesta non la
  muoveva: app in attesa e promemoria del backend su una richiesta già risolta.
- **Catalogo: aiutante `catalog write-default` e ricette OpenCode v3 che mettono i permessi su «chiedi»**
  (TD-MT-RICETTA-OPENCODE-PERMESSI, collaudo Fase 2 dell'11/12). `monsterterminal-connector catalog
  write-default <file> <contenuto>` scrive una configurazione di partenza SOLO se il file manca (quella
  del cliente non si sovrascrive mai: «Già presente», uscita 0), dentro la home dell'utente del
  connettore (percorsi fuori e link che escono rifiutati, ogni scrittura da `os.Root`), cartelle 0700 e
  file 0600, JSON valido obbligatorio per un `.json`, tetto di 64 KiB. Le ricette
  `recipes/opencode-{amd64,arm64}/3.json` sono le v2 più un ultimo passo che scrive
  `~/.config/opencode/opencode.json` con `permission.bash` ed `edit` su `ask`: OpenCode nasce con
  entrambi su `allow`, esegue senza chiedere, non emette `permission.asked` e l'adattatore `local-api`
  non ha nulla da portare sulla card — sul banco le card sono arrivate solo dopo aver scritto quel file
  a mano. La guida all'autenticazione dice al cliente del file e di riaprire la shell (`exec bash -l`)
  per vedere il PATH. Le firme delle v3 le fa il BOSS; fino ad allora il backend non le importa.

## v0.11.0 — non datata (cruscotto degli agenti e Resoconto intelligente, ADR 0410 A7)

Fase 4 del piano «dopo il lancio»: questa voce porta per ora il solo **contratto** (lotto L0); il
connettore dichiara ancora 0.13.0 e non emette nulla di nuovo. **Vincolo di rilascio D8**: il backend che
accetta la 0.14.0 è su `main` (e in produzione) PRIMA del tag v0.11.0.

- **Schemi 0.14.0** (`schemas/0.14.0`, copia identica byte per byte a quella del backend): l'evento
  `agent.summary` (compiti ed esito di una sessione: `kind` `tasks` | `last-message` | `plan`, `items[]`
  al più 50 con `title` 1..200 e `status` `pending` | `in_progress` | `completed`, `text` 1..2000 solo
  con `last-message`, `source` `hook` | `api` | `rollout`, `truncated`), l'**unico** evento che porta
  testo del cliente e **solo col consenso doppio**: `summary=yes` nel file dell'host E `summary: true`
  nel `welcome` dello spazio. Mai l'output del terminale, mai il prompt dell'utente, nemmeno con il
  consenso. `permissionMode` facoltativo in `agent.state` (l'insieme di Claude Code 2.1.x: `default`,
  `acceptEdits`, `plan`, `bypassPermissions`, `dontAsk`, `auto`), la capacità `summary` in
  `hello.capabilities`, `summary` booleano facoltativo nel `welcome`. Ogni altro file è identico alla
  0.13.0 salvo `$id` (test `TestZeroQuattordiciEstendeZeroTredici`).
- **`summary` in `connector.conf`** (`internal/hostconf`): `yes`/`no`, **default `no`**: è l'unica chiave
  che fa lasciare testo all'host, e la scrive solo il padrone della macchina. `install.sh` non la scrive.
- **Lotto L1 — il connettore emette `agent.summary` e dichiara gli schemi 0.14.0** (`SchemaVersion =
  0.14.0`, header `X-MonsterTerminal-Schema`). Il consenso è doppio e lo verifica il connettore:
  la capacità **`summary`** in `hello` solo con `summary=yes` nel file dell'host; gli eventi solo se il
  `welcome` dello spazio porta `summary: true` (assente = falso, a ogni ricollegamento). Senza uno dei
  due: nessun evento, nessun testo in memoria, un log `info` una volta per sessione («resoconto spento:
  …» col motivo). Spegnere il consenso dello spazio cancella subito ciò che è in memoria.
- **Stretta di mano sul socket locale** (spec §1.21 emendata l'8/12 per A7): l'hook manda l'evento
  SENZA testo con `summaryOffer`, il connettore risponde `{"summary":true|false}` sulla stessa
  connessione, e solo dopo il `true` l'hook manda la seconda riga con il materiale (già tagliato a
  2000/200 caratteri, con `truncated`). Il testo non passa mai sul socket senza il consenso doppio.
- **Claude Code**: `Stop` → `last-message` con `last_assistant_message`; `TaskCreated` → compito
  `pending`, `TaskCompleted` → `completed` (lo stesso `task_id` aggiorna la voce; compiti di teammate e
  subagenti compresi, al più 50, i più recenti, con `truncated`). Claude Code non ha un hook per il
  passaggio a `in_progress`: la lista dice `pending` e `completed`. `hooks install` aggiunge i due hook
  `TaskCreated`/`TaskCompleted` (idempotente; su un host con gli hook della 0.10.0 li aggiunge e lo
  dice, `hooks remove` li toglie); la capacità `hooks` resta sui sette eventi di base, quindi un host
  aggiornato NON perde le card: `last-message` funziona subito (lo `Stop` c'è già), i compiti arrivano
  dopo un nuovo `hooks install`. Il `prompt` di `UserPromptSubmit` non si legge e non si manda, nemmeno
  col consenso (A7 decisione 5).
- **Codex**: `plan` dal rollout (`source: rollout`): a `Stop` e `PostToolUse` l'hook passa il solo
  `transcript_path`; il connettore legge la coda del file (256 KiB) **solo sotto
  `$CODEX_HOME/sessions`** (percorso reale, niente symlink verso fuori) e prende l'ultimo `update_plan`
  (`response_item` `function_call`, o `event_msg` `plan_update` se persistito). `turn/plan/updated`
  dell'app-server non è raggiungibile per le sessioni della TUI (Fase 0 §3.3).
- **OpenCode: resoconto rinviato** (lotto L1b): in 2.4.x il todo è un tool sperimentale dietro
  `experimental.todo`, spento di default in ogni build, e la rotta `GET /session/:id/todo` non è provata
  viva; OpenCode resta al solo stato (`local-api` per i permessi, come oggi).
- **Tetti**: `data` ≤ 4 KiB per evento (taglio per rune, `truncated: true`), al più un `agent.summary`
  ogni 2 s per (sessione, kind) con coalescenza, una sola lista per sessione, cancellata a `SessionEnd`
  e quando la sessione tmux sparisce. Nei log solo sessione, kind, conteggi e byte: mai il testo.
- **`permissionMode` in `agent.state`** (A7 punto 3, `TD-MT-MODALITA-PERMESSI-IN-APP`): la modalità di
  Claude Code letta dall'hook, normalizzata (`manual` → `default`, fuori enum = assente), sticky per
  sessione (un evento che non la porta non la perde); un cambio di modalità a stato uguale è una
  transizione; il livello generico non la manda.
- **`install.sh` esclude il servizio dai riavvii di `needrestart`**: scrive
  `/etc/needrestart/conf.d/monsterterminal-connector.conf` (`0644`, scrittura atomica, sempre, anche
  senza `needrestart` installato) con la sola chiave `$nrconf{override_rc}{qr(^monsterterminal-connector\.service$)} = 0`;
  `--dry-run` la mostra, `--uninstall` (anche `--purge`) la toglie. Il 9/12/2026, su un host di prova,
  `unattended-upgrades` ha installato sei pacchetti in transazioni separate e `needrestart` 3.11 ha
  riavviato il connettore dopo ciascuna: sei riavvii puliti in 39 s, ognuno con ~4 s di scollegamento,
  per un binario Go statico che non usa le librerie aggiornate. Test in `packaging/install_test.sh`
  (resa, lettura in Perl come la fa `needrestart`, dry-run, idempotenza, `--uninstall`) e nel banco.
- **Anche l'updater root lo scrive** al primo aggiornamento (`apply-update`, `internal/update`), così
  vale per gli host installati prima: stesso contenuto byte per byte di `install.sh` (il test esegue
  `render_needrestart_conf` e confronta), scrittura atomica `0644`, idempotente, dopo la rinomina del
  binario e prima del riavvio del servizio. È un file accessorio: un errore nella scrittura è solo un
  avviso nel log, non ferma l'aggiornamento e non provoca il ritorno; `rollback-check` non lo tocca.
  Test in `internal/update` e nel passo `update` del banco (file tolto prima, riscritto dall'updater).
- Banco: `mt-fakeserver -summary` mette `summary: true` nel `welcome`; lo status-file conta gli
  `agent.summary` e descrive l'ultimo (sessione, agente, kind, voci, byte, troncato), mai il testo.
- Test: `internal/protocol` (tetti, `allOf` text↔items, enum e massimi letti dagli schemi 0.14.0),
  `internal/agents` (registro, coalescenza, cancellazione, rollout di Codex, «niente testo senza
  consenso» sul socket vero, hook dei compiti nell'installer), `cmd/monsterterminal-connector`
  (sequenza reale in-process con i payload della doc degli hook dell'8/12/2026 e il fakeserver con
  `welcome.summary`). I payload veri di Claude Code 2.1.33x si confrontano nel collaudo L4.

## v0.10.0 — non datata (consenso del dialogo d'installazione, ADR 0410 A6)

Protocollo sempre 1; il connettore implementa gli schemi **0.13.0** e lo dichiara con
`X-MonsterTerminal-Schema`. **Vincolo di rilascio D8**: le ricette v2 portano due campi che un
connettore 0.9.0 rifiuta (`DisallowUnknownFields`) e il connettore dichiara 0.13.0: il backend deve
accettare la 0.13.0 in produzione PRIMA del tag v0.10.0.

- **Schemi 0.13.0**: in `objects/recipe.json` due campi facoltativi, `agentVersion` (1..64, `x.y.z` con
  suffisso facoltativo: la versione dell'agente che la ricetta installa, la stessa di `source.ref`) e
  `termsUrl` (9..512, solo `https://`: le condizioni d'uso del produttore). Il dialogo d'installazione li
  mostra nel consenso al posto del numero della ricetta e di «nella sua documentazione». Ogni altro file
  è identico alla 0.12.0 salvo `$id` (test `TestZeroTrediciEstendeZeroDodici`). `catalog.Recipe` li
  legge e `Validate` ne controlla il formato quando ci sono.
- **Ricette v2** (`recipes/<id>/2.json`, firme del BOSS da fare): le cinque ricette del catalogo con gli
  stessi artefatti delle v1 più `agentVersion` e `termsUrl`; Codex con adattatore `hooks` e ultimo passo
  `hooks install -agent codex -yes`, OpenCode con adattatore `local-api`. Le v1 restano valide e
  invariate.
- **Validatore** (`scripts/valida-ricetta.sh`, `cmd/mt-valida-ricetta`): dalla ricetta v2 `agentVersion`
  e `termsUrl` sono obbligatori e `agentVersion` deve essere la versione fissata in `source.ref` (intera,
  non un prefisso); con `adapter.kind` `hooks` l'ultimo passo è `hooks install -yes` per Claude Code e
  `hooks install -agent <agent> -yes` per gli altri.
- **Modalità dei permessi di Claude Code** (spec §1.21, amendment «modalità dei permessi»). Al collaudo
  della Fase 1 del 02/12 Claude Code era in modalità `auto` (il default integrato per le sessioni
  interattive dalla 2.1.283): in quella modalità decide da solo e non emette mai `PermissionRequest`,
  quindi nessuna richiesta, nessuna push, nessuna card, e nessuno lo diceva all'utente.
  - `hooks install` (solo Claude Code; Codex invariato) scrive anche `permissions.defaultMode =
    "default"` in `~/.claude/settings.json` quando la chiave manca o vale `auto`, `bypassPermissions` o
    `dontAsk`, lascia `acceptEdits`, `plan`, `default`, `manual` e ogni altra chiave, e lo dice con una
    riga. Con gli hook già presenti ma la modalità da correggere non risponde più «già attive».
    `hooks remove` non tocca `permissions`.
  - L'hook `UserPromptSubmit` di Claude Code, dentro tmux, con `permission_mode` `auto`,
    `bypassPermissions` o `dontAsk` esce con codice 2: il prompt è bloccato e il terminale mostra
    perché e come passare a una modalità che chiede. Al connettore non va nulla. Campo assente o altro
    valore: come prima. È l'unica eccezione a «un hook non blocca mai Claude Code».
  - La riga del socket locale porta `permissionMode`; il connettore logga un WARN, una volta per
    sessione e valore, quando Claude Code è in una modalità che non chiede. Protocollo col backend
    invariato (0.13.0); la resa in app è il debito `TD-MT-MODALITA-PERMESSI-IN-APP`.

## v0.9.0 — 2026-11-29 (Fase 2 «Codex e OpenCode», ADR 0410 A5)

Rilascio deciso dal Decisore il 2026-11-29 sera; firma del manifest e di `install.sh` del BOSS con
`scripts/firma-rilascio.sh 0.9.0`. Protocollo sempre 1; il connettore implementa gli schemi 0.12.0 e lo
dichiara con `X-MonsterTerminal-Schema`. **Vincolo di rilascio D8 soddisfatto**: `hello` porta
`agents[].adapter`, che un backend fermo alla 0.11.0 rifiuterebbe come `MESSAGE_INVALID`; il backend di
produzione accetta la 0.12.0 dal deploy `deploy-20261129T182234Z-de6b390` (lotto L3, PR #4992). Il merge su
`main` non è un rilascio: lo è il tag firmato.

- **Adattatore di Codex CLI** (spec §1.23; lotto L1). `hooks install -agent codex` (consenso,
  idempotente, copia di sicurezza) scrive `$CODEX_HOME/hooks.json` (default `~/.codex/hooks.json`) nella
  forma che Codex 0.172.0 legge, con `monsterterminal-connector hook -agent codex -state-dir … <evento>`
  per `UserPromptSubmit`, `PermissionRequest`, `PostToolUse`, `Stop`, `Interrupt`, `SessionEnd`; timeout
  660 s per il permesso e 3 s dove Codex taglia (`SessionEnd`, `Interrupt`). Stampa l'avviso sulla
  fiducia (`/hooks` nella TUI) e sull'attesa. `hooks remove -agent codex` toglie solo i nostri.
- **Richieste di Codex**: `request.context` e `agent.state` con `agent: codex`; `deadline` = adesso +
  `codexHookWaitSeconds` (host-config 0.12.0, 10..600, assente = 60; da `welcome` e `config.update`,
  valori fuori intervallo `MESSAGE_INVALID`); allo scadere l'hook esce senza decisione (prompt locale);
  approva → `allow`, nega/testo → `deny` con `message`, come Claude Code; EOF = `request.closed`
  `annullata`. Claude Code tiene la finestra adattiva 2/60 min. Niente `AskUserQuestion` per Codex.
- **hello**: capacità `hooks` se Claude Code O Codex hanno i nostri hook O il servizio di OpenCode
  risponde; `agents[].adapter` `hooks`|`local-api`|`generic`.
- La riga stdout dell'hook di permesso ha ora un ordine fisso (`hookEventName`, poi `decision`): stessa
  semantica, confrontabile byte per byte nei test.
- Test delle ricette: dalla versione 2 Codex vuole `adapter.kind` `hooks` con ultimo passo
  `hooks install -agent codex -yes`, OpenCode `local-api`; la versione 1 resta `generic` (Fase 3).
- **Adattatore local-api di OpenCode** (spec §1.24, ADR 0410 A5; `internal/agents/opencode`). Dal 2.x
  ogni client di OpenCode, TUI compresa, parla col servizio locale registrato in
  `~/.local/state/opencode/service.json` (0600, `url`, `pid`, `password`, Basic `opencode:<password>`):
  il connettore lo legge, lo sonda (`/api/info` con lo stesso pid), ascolta `permission.asked` e
  `permission.replied` sul flusso SSE `/api/event` e, dopo ogni ricollegamento (nessun replay), rilegge
  le pendenti per ogni cartella dei pane tmux con `opencode` in primo piano. La sessione OpenCode si
  abbina alla sessione tmux per cartella (`GET /api/session/:id` → `data.location.directory` contro
  `pane_current_path`, link simbolici risolti; con un solo pane opencode l'abbinamento è diretto; con
  ambiguità la richiesta resta al terminale). `request.context` con `agent: opencode`, `action` =
  l'azione di OpenCode, `detail` = le risorse una per riga (senza risorse, i metadati compatti), deadline
  = finestra adattiva; `agent.state` attende-input/permesso con `source: hook`. Risposte: approva →
  `once`, nega → `reject` «Negato dalla card di MonsterTerminal.», testo → `reject` col testo; `always`
  non è una risposta della card. Reply 204 → `consegnata`, 404 → `superata`, altro → `non-supportata`
  (la richiesta resta aperta). `permission.replied` dal terminale chiude senza messaggio (solo il nuovo
  `agent.state`). Senza servizio (standalone, `--server`, file assente, pid morto, url non locale)
  l'adattatore resta spento e OpenCode al livello generico. La password non compare mai nei log.
  Capacità `hooks` in `hello` anche col solo servizio di OpenCode raggiungibile; `adapter: local-api`
  per opencode. Solo il binario nativo della ricetta (`pane_current_command` = `opencode`): le
  installazioni npm (`node`/`bun`) non si abbinano.

## v0.8.0 — 2026-11-29

Rilascio deciso dal Decisore il 2026-11-29 (collaudo L5 della Fase 3 su questo binario); firma del
manifest e di `install.sh` del BOSS con `scripts/firma-rilascio.sh 0.8.0`. Tagliata PRIMA del lotto L1
della Fase 2 (#40, schemi 0.12.0): questo binario parla ancora 0.11.0 e il backend in produzione lo
accetta (ADR 0410 A5, vincolo D8: la 0.9.0 esce solo dopo il backend che accetta la 0.12.0). Protocollo
sempre 1; il connettore implementa gli schemi 0.11.0 (ADR 0410 A4) e lo dichiara con `X-MonsterTerminal-Schema`.
Solo aggiunte: un backend che non manda `catalog.install` non vede differenze, salvo `hello.agents`
popolato.

- **Catalogo di ricette firmate** (spec §1.9, ADR 0410 A4; `internal/catalog`). `catalog.install` porta
  la ricetta nei byte firmati: il connettore verifica, nell'ordine e fermandosi al primo rifiuto,
  `catalog_install` del file dell'host, la firma Ed25519 sui byte ricevuti con la chiave delle ricette
  `mt-recipes-2026` (mai quella degli aggiornamenti), `expiresAt`, piattaforma (sistema, architettura,
  distribuzione), root, `requires` con la versione minima, downgrade dal file di stato
  `state-dir/catalog/<recipeId>.json` e un'installazione alla volta. Poi esegue i passi con l'utente del
  connettore, senza shell, nella sua home: `run` (vettore di argomenti, `{work}` sostituito solo
  all'inizio di un argomento) e `fetch` (solo https, tetto 256 MiB, sha256 verificato, file in
  `state-dir/catalog/work/<installId>/`, rimossa a fine corsa). `catalog.install.progress` dopo ogni passo
  (da 1), `catalog.install.result` con i motivi chiusi della 0.11.0 (`stepIndex` da 0, `detail`,
  `logTail` ≤ 8 KiB); a esito `ok` file di stato aggiornato, evento `catalog.installed` nel giornale e
  rilevamento degli agenti rifatto. Un esito non consegnato per una caduta si rimanda al collegamento
  successivo.
- **Capacità `catalog-install`** in `hello.capabilities`, solo con `catalog_install=yes`.
- **Ricette del catalogo nel repository** (`recipes/`, lotto L4 della Fase 3): bozze di Claude Code
  2.1.332 (npm, `adapter: hooks`), Codex 0.172.0 e OpenCode 2.4.2 (artefatti versionati delle release
  del vendor con `sha256`, una ricetta per architettura, `adapter: generic`), `expiresAt` a 180 giorni,
  `source` dichiarato. Non ancora firmate: la firma è del BOSS con `scripts/firma-ricetta.sh` (gemello di
  `firma-rilascio.sh`, chiave `mt-recipes-2026`, `--verifica` con la chiave pubblica incorporata);
  `scripts/valida-ricetta.sh` e `cmd/mt-valida-ricetta` validano schema 0.11.0, forma canonica,
  scadenza, `source` coerente, niente `latest` né `http://`. La CI valida ogni ricetta e verifica ogni
  firma presente; `internal/catalog/recipes_repo_test.go` è il test di corrispondenza sulle ricette vere.
- **`hello.agents`**: Claude Code, Codex e OpenCode rilevati nel `PATH`, nelle cartelle aggiunte con
  `catalog path-add` e nei percorsi noti, con la versione da `--version` (tetto 5 s, in parallelo). Si
  rifà a ogni `hello`.
- **Sottocomandi delle ricette**: `catalog path-add <cartella>` (una riga idempotente in `~/.profile`) e
  `catalog extract <archivio> <cartella>` (tar.gz o zip, senza shell, nessuna voce fuori dalla
  cartella, niente symlink che escono, tetto di 1 GiB). Le cartelle relative si intendono dalla home
  dell'utente del connettore.
- `mt-fakeserver`: comando `catalog.install` e progresso, esiti ed eventi del catalogo nello status-file.

## v0.7.1 — 2026-11-23

Ottavo rilascio firmato (chiave `mt-updates-2026`). Protocollo 1 e schemi 0.10.0 invariati;
`packaging/release.json` resta `{"security": false}`. **Nessuna modifica al codice**: è il rilascio con
cui si collauda dal vero l'aggiornamento automatico di ADR 0438, da 0.7.0 a 0.7.1 allo stadio `prova`
su un host di prova, compreso il ritorno alla versione precedente quando il connettore nuovo non si
collega entro cinque minuti. Un host a 0.7.0 che lo riceve non cambia comportamento.

## v0.7.0 — 2026-11-17

Settimo rilascio firmato (chiave `mt-updates-2026`). Protocollo sempre 1; il connettore implementa gli
schemi 0.10.0 (la v0.6.1 implementava la 0.9.0) e lo dichiara con `X-MonsterTerminal-Schema`. Solo
aggiunte: un backend che non conosce `update.check` non risponde e il connettore resta com'era.

- **Aggiornamento automatico del connettore** (ADR 0438; spec §1.10 riscritta). Il connettore invia
  `update.check` subito dopo `welcome` e poi ogni 6 ore con scarto casuale di ±30 minuti; il backend
  risponde `update.available` oppure `update.none`, e spinge `update.available` da sé quando il super
  avanza lo stadio di un rilascio. Il connettore verifica la firma Ed25519 del manifest canonico con la
  chiave `mt-updates-2026` incorporata, sistema e architettura, `minProtocol`, che la versione sia
  strettamente maggiore della propria (semver 2.0, pre-release comprese) e che l'URL stia sotto
  `https://github.com/monsterterminal/connector/releases/download/`; scarica in
  `/var/lib/monsterterminal/update/` con tetto di 64 MiB e timeout, verifica lo SHA-256 e lascia
  binario, manifest, firma e `apply.request`. Ogni rifiuto è `update.result failed` con il motivo
  (`bad-signature`, `not-newer`, `wrong-platform`, `protocol-too-old`, `bad-url`, `download-failed`,
  `sha256-mismatch`, `too-large`). Mai un downgrade da manifest.
- **Updater root che non si fida** (`apply-update`, unità `monsterterminal-connector-updater.path` +
  `.service`): copia binario, manifest e firma in `/var/lib/monsterterminal-updater/` (root `0700`,
  **fuori** dall'albero dell'utente, antenati controllati; ADR 0438 A1) lavorando solo dai descrittori
  delle cartelle (`os.Root`), senza seguire symlink, senza bloccarsi su una FIFO e per contenuto;
  riverifica da sé firma, SHA-256 (anche della copia finale scritta in `.new`), piattaforma,
  `minProtocol`, versione e `auto_update` del file dell'host; conserva `monsterterminal-connector.prev`,
  installa con `rename` atomico, arma il timer di ritorno e riavvia il servizio. Un binario non firmato
  o firmato con un'altra chiave messo in `update/` dall'utente del connettore non si installa mai
  (`apply.rejected`); con `auto_update = no` nel file dell'host non si installa niente, nemmeno un
  pacchetto in regola (`skipped host-config`). Vedi `SECURITY.md`.
- **Ritorno alla versione precedente** (`rollback-check`, `monsterterminal-connector-rollback.timer`,
  5 minuti): se la versione nuova non scrive il marcatore di collegamento dopo `welcome`, il timer
  esegue il binario `.prev`, che si rimette al suo posto, scrive `rolled-back.json` e riavvia; il
  connettore riporta `update.result rolled-back` con `no-welcome`. La versione nuova scrive il marcatore
  e riporta `update.result ok` solo dopo `welcome` e 30 secondi di connessione mantenuta. Gli esiti si
  tolgono dalla cassetta solo dopo la consegna al backend. `connector.restarted` porta `update` o
  `rollback` come prima.
- **Interruttori** (ADR 0438 D6): si aggiorna solo se `auto_update` nel file dell'host E
  `autoUpdate` del backend (`welcome.config`, `config.update`, assente = acceso) sono accesi;
  altrimenti `update.result skipped` con `host-config` o `tenant-switch`, senza scaricare. Un manifest
  con `"security":true` ignora l'interruttore del backend, mai il file locale.
- `hello.capabilities` dichiara `auto-update`. Le sessioni tmux non si toccano (`KillMode=process`):
  il banco lo prova.
- `install.sh` scrive le tre unità in più (riscrivendole se esistono, con `TimeoutStartSec`,
  `-service-user` dall'`User=` del servizio e `StartLimitBurst=20` sull'updater), crea
  `update/` e `/var/lib/monsterterminal-updater`; `--uninstall` le toglie insieme a `.prev`.
  `MT_ROLLBACK_AFTER` accorcia il timer **solo nei banchi** (e solo con `MT_BANCO=1`).
- Rilasci: `packaging/release.json` (`{"security": false}`) decide `"security":true` nel manifest
  firmato (solo quando è vero; chiavi in ordine alfabetico, senza spazi); `firma-rilascio` stampa
  «MANIFEST DI SICUREZZA» prima di chiedere la passphrase.
- Banco: `banco.sh update`, `rollback`, `update-negative` (dieci negativi, fra cui il binario non
  firmato messo a mano e il symlink in `update/`), in CI.
- **Passo manuale, una volta**: gli host a v0.6.1 o precedenti non hanno l'updater. Si rilancia il
  comando di installazione con un token nuovo dello stesso spazio (aggiorna senza registrare di
  nuovo); da lì in poi è tutto automatico.

## Schemi 0.10.0 — 2026-11-17

- Solo aggiunte rispetto a 0.9.0 (protocollo sempre 1), ADR 0438: `update.check` (connettore →
  backend, corpo vuoto) e `update.none` (backend → connettore, `re` obbligatorio); `security` opzionale
  nel manifest firmato (`objects/update-manifest.json`); `autoUpdate` opzionale in `host-config`.

## v0.6.1 — 2026-11-04

Sesto rilascio firmato (chiave `mt-updates-2026`). Protocollo e schemi invariati.

- `install.sh` installa tmux se manca, senza domande, col gestore della distribuzione (apt-get, dnf,
  zypper, pacman, apk). Se non ci riesce si ferma prima di creare l'utente e di registrare l'host, dice
  il comando da provare e il token resta valido. Prima finiva l'installazione e il terminale rispondeva
  `TMUX_UNAVAILABLE`.
- Un tmux già presente non si tocca, anche sotto la 3.2: `install.sh` avvisa e prosegue. Il terminale
  funziona, sul telefono resta la vista larga del computer.
- Dopo una caduta il connettore ritenta ogni 3-5 s per i primi 2 minuti, poi da 8 a 60 s (prima da 1 a
  60 s raddoppiando). Dopo un riavvio del backend rientra pochi secondi dopo il suo ritorno. `Retry-After`
  e l'attesa minima dopo `HOST_DISABLED` restano come prima.
- Il banco di prova non ha più le due corse che rendevano rossa la CI a intermittenza.

## v0.6.0 — 2026-11-02

Quinto rilascio firmato (chiave `mt-updates-2026`). Protocollo sempre 1; il connettore implementa gli
schemi 0.9.0 (la v0.5.1 implementava la 0.7.0) e lo dichiara con `X-MonsterTerminal-Schema`. Solo
aggiunte: con un backend che non manda `fitRows` il terminale resta com'era.

- Le righe del telefono (ADR 0409 A1.6): con `fitRows: "client"` il canale prende le colonne della
  finestra tmux e le righe del dispositivo, agganciato con `attach -f ignore-size` (tmux ≥ 3.2), senza
  toccare la finestra del computer. Con un tmux più vecchio resta lo specchio largo e `session.opened`
  non dichiara `fitRows`.
- Un server non passa a un altro spazio di lavoro (ADR 0409 A2): `register -check` chiede al backend,
  senza consumare il token, se l'host registrato qui è dello stesso spazio. `install.sh` lo verifica
  prima di toccare la macchina e si ferma con un messaggio chiaro su un altro spazio, su un host revocato
  senza `--replace` o se la verifica non è disponibile.
- Correzione: rilanciando `install.sh` per aggiornare, il servizio ora si riavvia davvero. Prima il
  binario nuovo veniva scritto ma girava ancora quello vecchio fino al riavvio della macchina. Le
  sessioni tmux restano vive.
- DragMeHere lascia traccia nel log a ogni trasferimento: file in arrivo, ricevuto, rifiutato o annullato,
  anche quando cade la connessione.
- Rilasci: `scripts/firma-rilascio.sh X.Y.Z` fa ricompilazione di controllo, firma e pubblicazione con un
  comando dal PC di chi custodisce la chiave.

## Schemi 0.9.0 — 2026-11-01

- Solo aggiunte rispetto a 0.8.0 (protocollo sempre 1), ADR 0409 A1.6: `fitRows: "client"` in
  `session.open`, solo con `fitToPane` vero e `rows` ≥ 5; `session.opened` lo dichiara solo se applicato;
  `session.resize` su quei canali applica le righe e ignora le colonne.

## Schemi 0.8.0 — 2026-10-29

- Solo aggiunte rispetto a 0.7.0 (protocollo sempre 1), ADR 0409 A2: la sostituzione con il token di un
  host non revocato di un altro spazio è rifiutata con 409 `HOST_OTHER_TENANT` senza consumare il token
  di installazione; `POST /v1/register/check`, mai consumante, risponde `same-tenant` con `sameMachine`
  oppure `not-registered`.

## v0.5.1 — 2026-10-27

Quarto rilascio firmato (chiave `mt-updates-2026`). Protocollo sempre 1; il connettore implementa gli
schemi 0.7.0 e lo dichiara con `X-MonsterTerminal-Schema`. Compatibile all'indietro con un backend agli
schemi 0.5.0 o 0.6.0: ciò che il backend non conosce non lo manda.

- DragMeHere sugli host del connettore (ADR 0409 A1.5): i file trascinati nel browser arrivano sempre
  in `~/dragmehere/` sull'host (o in una sua sottocartella scritta dall'utente), a blocchi, con sha256
  verificato e rinomina atomica; i symlink non si seguono, nessun file nasce eseguibile, nessun
  messaggio esegue nulla.

## v0.5.0 — ritirata prima della firma

Taggata il 2026-10-27 con una prima forma della 0.7.0 (scelta della cartella con `dir.list`), mai
firmata né pubblicata. Il BOSS ha deciso la cartella fissa `~/dragmehere` prima del rilascio: la 0.7.0
è stata corretta sul ramo principale e il rilascio è la v0.5.1.

## Schemi 0.7.0 — 2026-10-27

- Solo aggiunte rispetto a 0.6.0 (protocollo sempre 1), ADR 0409 A1.5 (DragMeHere sugli host):
  `file.put` (blocchi in sequenza: `transferId`, `path` = sottocartella di `~/dragmehere` vuota o di un
  segmento, `filename`, `size` ≤ 50 MiB, `sha256`, `overwrite` facoltativo, `chunkIndex`, `totalChunks`,
  `data` base64 ≤ 262144 caratteri) e `file.cancel`, con le risposte per `re`; in `common.json` le
  definizioni `pathSegment`, `dragmehereDir` e `fileName`. Codici di `error` nuovi: `PATH_INVALID`,
  `FILE_EXISTS`, `FILE_TOO_LARGE`, `DISK_FULL`, `TRANSFER_LIMIT`, `TRANSFER_UNKNOWN`,
  `CHECKSUM_MISMATCH`, `PROTOCOL_ERROR`. La prima forma (taggata in v0.5.0, mai rilasciata) aveva anche
  `dir.list` e un percorso libero nella home: tolti per decisione del BOSS del 2026-10-27.

## Connettore — 2026-10-27 (non rilasciato, dopo la v0.4.0)

- DragMeHere sugli host (ADR 0409 A1.5): ricevitore `internal/files`. I file vanno sempre in
  `~/dragmehere` o in una sua sottocartella di un livello, create 0755 se mancano e aperte con `openat` e
  `O_NOFOLLOW` (un symlink o un file al loro posto è `PATH_INVALID`); temporaneo `.mt-<transferId>.part`
  aperto con `O_EXCL` e modo 0644, sha256 verificato all'ultimo blocco e rinomina atomica
  (`RENAME_NOREPLACE` senza `overwrite`, quindi `FILE_EXISTS` anche se il file compare durante il
  trasferimento), al più 4 trasferimenti, 60 secondi d'inattività, spazio libero controllato col primo
  blocco (`DISK_FULL`), annullamento alla caduta della connessione. Senza una home leggibile il
  ricevitore non parte e il backend riceve `TYPE_UNKNOWN`.
- Gli schemi dichiarati con `X-MonsterTerminal-Schema` diventano 0.7.0: il backend manda DragMeHere solo
  da 0.7.0, i comandi di sessione da 0.6.0.

## v0.4.0 — 2026-10-27

Terzo rilascio firmato (chiave `mt-updates-2026`). Protocollo sempre 1; il connettore implementa gli
schemi 0.6.0 (la v0.3.0 implementava la 0.5.0) e lo dichiara con `X-MonsterTerminal-Schema`.
Compatibile all'indietro con un backend agli schemi 0.5.0: i comandi nuovi restano inattivi finché il
backend non li manda.

- Il terminale unico sugli host del connettore (ADR 0409 A1.2): ridisegno, Ctrl+C dedicato, appunti
  dall'ultima selezione, chiusura, rinomina, zoom e cattura del testo di una sessione tmux, più
  l'apertura con le dimensioni della finestra tmux (`fitToPane`). Solo verbi tmux fissi su una sessione
  dal nome validato: il protocollo continua a non eseguire comandi arbitrari.

## Schemi 0.6.0 — 2026-10-27

- Solo aggiunte rispetto a 0.5.0 (protocollo sempre 1), ADR 0409 A1.2 (terminale unico, lotto 3):
  `fitToPane` opzionale in `session.open`; i messaggi per canale `session.refresh`, `session.interrupt`,
  `session.buffer` e per sessione `session.kill`, `session.rename`, `session.zoom` (`on` facoltativo:
  assente = inverti), `session.capture` (`range` ∈ `screen`, `view`, `last200`, `last1000`), ognuno con
  la risposta `<tipo>.result` che esige `re`. `session.buffer.result.text` è stringa o `null` (al più
  64 KiB), `session.capture.result.text` al più 256 KiB, `session.zoom.result.panes` facoltativo. Codici
  di `error` nuovi (non sono un enum): `CAPTURE_TOO_LARGE`, `SESSION_EXISTS`, `TMUX_UNAVAILABLE`.

## Connettore — 2026-10-27 (non rilasciato)

- I comandi del terminale unico (schemi 0.6.0, ADR 0409 A1.2), gli omologhi di quelli che il backend
  lancia via SSH: ridisegno del solo client tmux del canale (`refresh-client` sul suo tty, trovato per
  PID), Ctrl+C dedicato (`send-keys -X cancel` poi `C-c`; rifiutato su un canale in sola lettura),
  ultimo paste-buffer se creato da al più 15 secondi, chiusura della sessione (i canali agganciati
  ricevono `session.closed` `session-ended`), rinomina (i canali restano aperti e seguono il nome
  nuovo), zoom che imposta o inverte lo stato (`resize-pane -Z` solo con più pane), cattura per range
  col tetto di 256 KiB. Bersaglio sempre esatto (`=nome`), argomenti fissi, timeout di 5 secondi per
  comando; un tmux che non parte o non risponde è `TMUX_UNAVAILABLE`.
- `fitToPane`: il canale nasce con le dimensioni della finestra tmux più la barra di stato, così
  l'aggancio non ridimensiona la finestra; `session.opened` porta le dimensioni vere.
- Gli schemi dichiarati con `X-MonsterTerminal-Schema` diventano 0.6.0. Un backend 0.5.0 non manda i
  messaggi nuovi e accetta tutto ciò che il connettore gli manda: la compatibilità all'indietro è
  piena.

## v0.3.0 — 2026-10-25

Secondo rilascio firmato (chiave `mt-updates-2026`). Protocollo sempre 1; il connettore implementa
gli schemi 0.5.0 (la v0.2.0 implementava la 0.3.0) e lo dichiara con `X-MonsterTerminal-Schema`.
Raccoglie le voci «non rilasciato» qui sotto entrate dopo la v0.2.0:

- `install.sh` e `scripts/firma-rilascio.sh` chiedono OpenSSL 3.0 o successivo e lo sondano: con la
  1.1.1 (Ubuntu 20.04, Debian 11) la v0.2.0 si fermava con un falso «firma non valida», ora dice cosa
  serve.
- `install.sh` verifica il rilascio prima di creare l'utente; `--uninstall` dice che l'utente resta e
  come toglierlo; `--releases-url` per i banchi di prova.
- Le domande dell'agente dalla card (schemi 0.5.0: `questions`, `answers`, `request.closed`) e l'Esc
  nel terminale che chiude la richiesta.
- `BILLING_REQUIRED` (schemi 0.4.0): alla registrazione rimanda a `/admin/billing`, a `run` riprova
  ogni 15 minuti finché l'abbonamento non è attivo.
- Banco end-to-end di `install.sh` in un container systemd (`packaging/banco`).

## Schemi 0.5.0 — 2026-10-19

- Solo aggiunte rispetto a 0.4.0 (protocollo sempre 1), ADR 0410 A2, spec §2.14: `questions`
  opzionale in `request.context` (al più 4 domande da 200 caratteri, intestazione facoltativa, al più
  10 opzioni con etichetta da 200 e descrizione da 500, `multiSelect`); `answers` opzionale in
  `request.respond` (una risposta per domanda, `question` e `text` ≤ 2000, solo con `testo`); il
  messaggio nuovo `request.closed` connettore → backend (`requestId`, `reason` ∈ `annullata`).

## Fetta 3b — 2026-10-19 (non rilasciato)

- Le domande dell'agente dalla card (spec §2.14, §1.21; ADR 0410 A2). Claude Code fa le domande con
  lo strumento `AskUserQuestion` ed emette per quello lo stesso `PermissionRequest` dei permessi:
  l'adattatore lo riconosce e apre una richiesta `kind: domanda` con `action: AskUserQuestion`,
  `detail` = la prima domanda (più «(+N domande)»), le `questions` nei tetti dello schema 0.5.0
  (testi e opzioni oltre i tetti troncati con avviso nei log; nessuna domanda, più di quattro, una
  domanda senza testo o senza opzioni → `questions` assente, la card resta al testo libero), la stessa
  finestra adattiva e lo stesso `deadline`; nel giornale `attende-input`/`domanda` col `requestId`
  (riga nuova della tabella di §1.21). La `Notification permission_prompt` che segue di 6 s non chiude
  la domanda.
- La risposta: `request.respond` con `testo` e `answers` diventa `decision: {behavior: allow,
  updatedInput: tool_input + answers}` nel formato di Claude Code (`{"<domanda>": "<risposta>"}`, la
  chiave è il testo originale della domanda, le risposte si abbinano per posizione), esito
  `consegnata`. `testo` senza `answers` risponde alla sola domanda che c'è; con più domande, con
  `questions` assenti, con un numero di risposte diverso dalle domande, e con `approva`/`nega` l'esito è
  `non-supportata` e la richiesta resta aperta. Per i permessi tutto invariato.
- Annullata nel terminale: l'Esc sul prompt fa terminare l'hook (SIGTERM); l'hook esce subito
  chiudendo la connessione, e il connettore, che vede la connessione chiusa prima di una decisione e
  prima della fine della finestra, chiude la richiesta e manda `request.closed` `{requestId, reason:
  annullata}`. Vale anche per un permesso. Le chiusure del connettore stesso (decisione, finestra
  scaduta, cambio di stato, richiesta nuova sulla stessa sessione) non producono `request.closed`.
  Prima di questa fetta il comando `hook` ignorava il SIGTERM e restava in attesa.
- Il tetto della riga sul socket degli hook sale a 64 KiB per le domande nei tetti dello schema.
- `hooks install` non cambia: `PermissionRequest` senza matcher, timeout 3660 s (verificato).
- Mai il testo delle domande o delle risposte nei log e nel giornale: solo `requestId`, sessione e
  numero di domande (§1.8, §2.12).

## Connettore — 2026-10-19 (non rilasciato)

- Repository pubblico `github.com/monsterterminal/connector` (Apache 2.0): module path rinominato,
  SECURITY.md, CONTRIBUTING.md, CI.
- `packaging/install.sh` (§1.14, ADR 0409 D5-D7): utente dedicato/esistente/root con conferma, verifica
  della firma Ed25519 di `SHA256SUMS` e dello SHA-256 del binario, registrazione, servizio systemd,
  `--uninstall`, `--dry-run`; banco di prova `packaging/install_test.sh`.
- Rilasci: `release.yml` crea una bozza con build riproducibili, `SHA256SUMS`, manifest degli
  aggiornamenti e `install.sh`; `scripts/firma-rilascio.sh` ricompila, confronta, firma e pubblica dal PC
  di chi custodisce la chiave.
- Chiavi pubbliche `mt-updates-2026` e `mt-recipes-2026` (§1.17, generate il 2026-10-19 fuori dai
  server) in `internal/signing` (verifica Ed25519 grezza e lettura dei manifest di aggiornamento
  firmati, §1.10), in `packaging/install.sh` e in SECURITY.md con le impronte; un test confronta i tre
  posti. `scripts/firma-rilascio.sh` rifiuta una chiave diversa da `mt-updates-2026`. Il primo
  rilascio firmato è `v0.2.0`.
- `run -config FILE` (default `/etc/monsterterminal/connector.conf`): legge le impostazioni decise dal
  cliente sull'host (`auto_update`, `catalog_install`) e le riporta in `hello` (§1.11), che prima
  dichiarava sempre `false`. File assente = default accesi; file malformato = il servizio non parte.
- `install.sh --releases-url URL` (solo https): base da cui scaricare il rilascio al posto di GitHub,
  per i banchi di prova; la firma resta verificata con la chiave scritta nello script.
- Banco 2 (`packaging/banco`, mt3): install.sh end-to-end in un container systemd con rilascio locale
  firmato e backend finto (`cmd/mt-fakeserver`). Rilievi recepiti: il rilascio si scarica e si
  verifica prima di creare l'utente; `--uninstall` dice che l'utente resta e come toglierlo; il 401
  alla registrazione è documentato nel README.
- `install.sh` e `scripts/firma-rilascio.sh` chiedono OpenSSL 3.0 o successivo, sondando
  `pkeyutl -rawin`: la 1.1.1 (Ubuntu 20.04, Debian 11) conosce Ed25519 ma non verifica firme grezze, e
  install.sh si fermava con un falso «firma non valida». Ora dice cosa serve (Ubuntu 22.04+, Debian
  12+, RHEL/Alma/Rocky 9+). Il rilascio `v0.2.0` ha ancora il messaggio vecchio.

## Schemi 0.4.0 — 2026-10-18

- Solo aggiunte rispetto a 0.3.0 (protocollo sempre 1): `BILLING_REQUIRED` in `http/error.json`
  (ADR 0418 D5, spec §3.13): HTTP 402 alla registrazione e al rifiuto dell'upgrade, chiusura `4402`,
  per lo spazio di lavoro senza abbonamento attivo. `HOST_DISABLED` resta al solo kill-switch.
- Header `X-MonsterTerminal-Schema` su `POST /v1/register` e sull'upgrade (§1.15): il backend decide
  da lì, chiamata per chiamata, se la barriera del billing si presenta come `BILLING_REQUIRED`
  (da 0.4.0) o come `HOST_DISABLED` (connettori fino a 0.3.0).

## Schemi 0.3.0 — 2026-10-17

- Solo aggiunte rispetto a 0.2.0 (protocollo sempre 1): `deadline` opzionale in `request.context`
  (spec §2.12, finestra adattiva).

## Connettore — 2026-10-17 (non rilasciato)

- Richieste dell'agente (spec §2.9, §2.12; §1.21 «Hook di permesso»): l'hook `PermissionRequest` di
  Claude Code apre una richiesta, manda `request.context` fuori dal giornale (strumento e comando
  esatto, al più 16 KiB) e aspetta la risposta dalla card per la finestra adattiva (2 minuti con un
  client collegato e attivo sulla sessione tmux, 60 minuti altrimenti); `request.respond` diventa la
  decisione dell'hook (`approva` → allow, `nega` → deny, `testo` → deny col testo come motivo) e il
  connettore risponde `request.respond.result` (`consegnata`, `superata`). Il prompt nel terminale
  resta visibile in parallelo: una risposta data lì chiude la richiesta come superata al cambio di
  stato (`PostToolUse` → `lavora`, nuovo hook installato). Una sola richiesta aperta per sessione; il
  contesto delle richieste aperte si rimanda dopo ogni `welcome`.
- `hooks install` scrive anche `PermissionRequest` (timeout 3660 s) e `PostToolUse`.
- `run` prende un lock sulla cartella di stato: un secondo connettore sulla stessa cartella si ferma
  subito con un messaggio (TD-MT-CONNECTOR-SOCKET-LOCK).
- Schemi 0.4.0 nel codice (`protocol.SchemaVersion`), dichiarati con l'header
  `X-MonsterTerminal-Schema` a ogni registrazione e upgrade.
- `BILLING_REQUIRED` (ADR 0418 D5): alla registrazione il messaggio manda l'owner a `/admin/billing`
  e il token di installazione resta valido; a `run` il rifiuto 402 e la chiusura 4402 si trattano
  come un kill-switch (nuovo tentativo ogni 15 minuti, nessuna uscita), così quando il tenant attiva
  l'abbonamento il connettore si riaggancia da solo. Il testo di `HOST_DISABLED` torna a parlare del
  solo kill-switch.

## Schemi 0.2.0 — 2026-10-16

- Solo aggiunte rispetto a 0.1.0 (protocollo sempre 1): `waitingFor`/`requestId` in `agent.state`,
  `request.context`, `request.respond`, `request.respond.result`, `RATE_LIMITED` e `UNAVAILABLE` in
  `http/error.json`, tetto 2^53 − 1 sui contatori.

## Connettore — 2026-10-16 (non rilasciato)

- Stati degli agenti: adattatore di Claude Code con hook (`hook`, `hooks install`/`remove` col
  consenso), livello generico col timer di inattività, capacità `hooks` in `hello`.

## Connettore — 2026-10-15 (non rilasciato)

- Allineamento al gateway del backend (ADR 0409, verbale 2026-10-13): sostituzione con
  `X-MonsterTerminal-Host-Token` (`register -replace`), giornale degli eventi con `events.ack`,
  riallineamento al segnalibro del backend (`ACK_AHEAD`), `journal.truncated` nella forma coerente,
  invio dosato sotto i limiti per host, `429`/`503` con `Retry-After`, chiusura `1011`.
- Primo evento: `connector.restarted` a ogni avvio dopo il primo (update, rollback, host-reboot,
  service-restart, crash).
- `cmd/` testabile; codice di uscita `3` per host revocato.
- Terminale: canali sulle sessioni tmux (`session.open/resize/close`, `sessions.list`, frame binari,
  sola lettura, contropressione, `connector-shutdown`). Nuova dipendenza `github.com/creack/pty`.
- Versione di sviluppo `0.1.1-dev`; il giornale si azzera quando si registra un host nuovo.

## Schemi 0.1.0 — 2026-10-12

- Prima trascrizione degli schemi dal capitolo 1 della spec `monsterterminal-saas.md`, protocollo 1
  approvato dal BOSS il 2026-10-12.
