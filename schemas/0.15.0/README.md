# Schemi del protocollo — versione 0.15.0

Trascrizione in JSON Schema (draft 2020-12) del capitolo 1 della spec `docs/spec/monsterterminal-saas.md`
del monorepo MonsterApp, approvato il 2026-10-12, con le aggiunte aperte dal BOSS il 2026-10-16 (§1.15) e, dalla 0.3.0 (2026-10-17), il campo opzionale `deadline` di `request.context` (§2.12, finestra adattiva) e, dalla 0.4.0 (2026-10-18), il codice `BILLING_REQUIRED` con l'header `X-MonsterTerminal-Schema` (ADR 0418 D5, §1.15, §3.13) e, dalla 0.5.0 (2026-10-19, ADR 0410 A2, §2.14), le domande dell'agente: `questions` in `request.context`, `answers` in `request.respond` e il messaggio `request.closed` e, dalla 0.6.0 (2026-10-27, ADR 0409 A1.2), i comandi del terminale unico: `fitToPane` opzionale in `session.open`, i messaggi per canale `session.refresh`, `session.interrupt`, `session.buffer` e per sessione `session.kill`, `session.rename`, `session.zoom`, `session.capture`, ognuno con la risposta `<tipo>.result` per `re`. Sono verbi tmux fissi su una sessione dal nome validato: nessuno esegue un comando arbitrario (§1.6). Codici di `error` nuovi (non sono un enum): `CAPTURE_TOO_LARGE`, `SESSION_EXISTS`, `TMUX_UNAVAILABLE`. Dalla 0.7.0 (2026-10-27, ADR 0409 A1.5) DragMeHere sugli host: `file.put` (blocchi in sequenza verso `~/dragmehere/` o una sua sottocartella di un solo livello, creata se manca; scrittura in un temporaneo e rinomina atomica dopo lo sha256, mai bit di esecuzione) e `file.cancel`, ognuno con la risposta per `re`; definizioni `pathSegment`, `dragmehereDir` e `fileName` in `common.json`; codici `PATH_INVALID`, `FILE_EXISTS`, `FILE_TOO_LARGE`, `DISK_FULL`, `TRANSFER_LIMIT`, `TRANSFER_UNKNOWN`, `CHECKSUM_MISMATCH`, `PROTOCOL_ERROR`. Dalla 0.10.0 (2026-11-17, ADR 0438) l'aggiornamento automatico del connettore: `update.check` dal connettore e `update.none` dal backend, `security` opzionale nel manifest firmato, `autoUpdate` opzionale nella configurazione dell'host. Dalla 0.11.0 (2026-11-26, ADR 0410 A4) il catalogo di ricette firmate: `expiresAt` e `source` obbligatori nella ricetta, passo `fetch` accanto a `run`, `adapter.kind` `local-api`, motivi chiusi di `catalog.install.result` con `detail` e `stepIndex`. Dalla 0.12.0 (2026-11-29, ADR 0410 A5, Fase 2 «Codex e OpenCode») due campi opzionali e nessun messaggio nuovo: `adapter` (`hooks` | `local-api` | `generic`) in ogni elemento di `hello.agents`, cioè come il connettore sa consegnare le richieste di quell'agente, e `codexHookWaitSeconds` (10..600, default 60) nella configurazione dell'host: l'attesa dell'hook `PermissionRequest` di Codex prima di lasciare il prompt al terminale. I messaggi delle richieste (`request.*`, `agent.state`) sono quelli della Fase 1, intatti. Dalla 0.13.0 (2026-11-30, ADR 0410 A6, consenso del dialogo d'installazione) due campi opzionali nella ricetta e nessun messaggio nuovo: `agentVersion` (la versione dell'agente che la ricetta installa, la stessa di `source.ref`) e `termsUrl` (link https alle condizioni d'uso del produttore); dalla ricetta v2 sono obbligatori per `valida-ricetta.sh`. Dalla 0.14.0 (2026-12-08, ADR 0410 A7, Fase 4 «cruscotto degli agenti e Resoconto intelligente») un evento nuovo e tre campi facoltativi: `agent.summary` (compiti ed esito di una sessione: `kind` `tasks` | `last-message` | `plan`, `items[]` con `title` e `status`, `text` solo per `last-message`, `source`, `truncated`), l'unico evento che porta testo del cliente e solo col consenso doppio — `summary=yes` nel file dell'host E `summary: true` nel `welcome` dello spazio — e mai l'output del terminale né il prompt dell'utente; `permissionMode` in `agent.state` (la modalità dei permessi di Claude Code, §1.21); la capacità `summary` in `hello`; `summary` booleano nel `welcome`. Dalla 0.15.0 (2026-12-21, ADR 0410 A9, collaudo L4) un messaggio nuovo e un campo facoltativo: `space.summary` dal backend (il consenso dello spazio al Resoconto cambiato da vivo, nelle due direzioni, senza risposta) e `reason` (`no-plan-tool`) in `agent.summary`, solo con `kind: plan` e `items` vuoto; `codexHookWaitSeconds` annota `default: 120`. Il numero di versione di questi schemi è distinto dal
numero intero del protocollo (`/v1`): gli schemi 0.x.y descrivono il protocollo 1 mentre il contratto si
assesta. Il backend usa sempre una versione precisa degli schemi, mai «l'ultima» (spec §1.19).

| Cartella | Contenuto | Spec |
|---|---|---|
| `common.json` | tipi condivisi: UUID, istanti, canale, nome di sessione, stato dell'agente, firma | §1.5-§1.9 |
| `envelope.json` | busta comune dei frame di testo | §1.5 |
| `messages/connector-to-backend/` | un file per tipo di messaggio inviato dal connettore | §1.6 |
| `messages/backend-to-connector/` | un file per tipo di messaggio inviato dal backend | §1.6 |
| `events/` | schema del campo `data` del messaggio `event`, un file per `kind` | §1.8, §1.12 |
| `http/` | corpo e risposta di `POST /v1/register` e di `POST /v1/register/check`, corpo degli errori HTTP | §1.3, §1.4 |
| `objects/` | configurazione dell'host, ricetta del catalogo, manifest di aggiornamento | §1.9-§1.11 |

Tutti gli oggetti sono chiusi (`additionalProperties: false`): un campo sconosciuto rende il messaggio non
valido (§1.5).

## Frame binari del terminale (§1.7)

I dati dei terminali non sono JSON e non hanno uno schema. Ogni frame binario ha un'intestazione di 5 byte:

| Byte | Contenuto |
|---|---|
| 0 | tipo: `0x01` output del terminale (connettore → backend), `0x02` input dell'utente (backend → connettore) |
| 1-4 | canale, intero senza segno big-endian |
| 5… | byte grezzi del terminale, al massimo 64 KiB per frame |

## Firme

Ricette (`objects/recipe.json`) e manifest di aggiornamento (`objects/update-manifest.json`) si firmano con
Ed25519 sulla forma canonica: JSON con chiavi ordinate e senza spazi. Le chiavi sono due e separate, una per
le ricette e una per gli aggiornamenti (spec §1.19).

## Novità rispetto a 0.1.0 (2026-10-16)

Solo aggiunte, protocollo sempre `1`: un messaggio valido per 0.1.0 è valido anche per 0.2.0.

- `events/agent.state.json`: `waitingFor` e `requestId` opzionali, ammessi solo con `attende-input` (§1.8, §2.9).
- `messages/connector-to-backend/request.context.json`, `request.respond.result.json` e
  `messages/backend-to-connector/request.respond.json` (§2.9).
- `http/error.json`: `RATE_LIMITED` e `UNAVAILABLE` (§1.16).
- Tetto `maximum` 2^53 − 1 su `seq`, `lastAckedSeq` e `droppedCount` (§1.20).

## Novità rispetto a 0.3.0 (2026-10-18, ADR 0418 D5)

Solo aggiunte, protocollo sempre `1`: un messaggio valido per 0.3.0 è valido anche per 0.4.0.

- `http/error.json`: `BILLING_REQUIRED`. Il backend lo usa quando lo spazio di lavoro non ha un
  abbonamento attivo (spec §3.13), con due soglie diverse: alla REGISTRAZIONE (HTTP 402) in tutti gli
  stati che la barriera rifiuta (conto `none`, `free_expired`, `read_only`, `closed`); all'UPGRADE
  WebSocket (402) e nel giro periodico (chiusura `4402`) SOLO con conto `closed`. Con `free_expired` e
  `read_only` l'host registrato resta collegato: sessioni e input li ferma già la barriera del browser,
  e `free_expired` nasce dall'orologio senza un evento che lo accompagni. `HOST_DISABLED` (403, `4403`)
  resta per l'host fermato dal kill-switch del super o del tenant.
- Header `X-MonsterTerminal-Schema: 0.4.0` su `POST /v1/register` e sull'upgrade di `GET /v1`: dichiara
  la versione degli schemi che il connettore implementa (§1.15). Regola del backend: header assente o
  sotto 0.4.0 → la barriera del billing si presenta ancora come `HOST_DISABLED`/`4403`; da 0.4.0 →
  `BILLING_REQUIRED`/402/`4402`. Decide sempre l'header della chiamata corrente, mai un valore
  persistito.
- Comportamento del connettore davanti a `BILLING_REQUIRED`: come per `HOST_DISABLED`, nuovo tentativo
  ogni 15 minuti, così quando il tenant attiva l'abbonamento il connettore si riaggancia da solo. Alla
  registrazione il token di installazione NON è consumato.

## Novità rispetto a 0.7.0 (2026-10-30, ADR 0409 A2)

Solo aggiunte, protocollo sempre `1`. Un server registrato in uno spazio di lavoro non passa a un altro
spazio senza che lo si revochi prima (decisione BOSS 2026-10-29).

- `http/error.json`: `HOST_OTHER_TENANT` (HTTP 409). `POST /v1/register` con
  `X-MonsterTerminal-Host-Token` di un host **non revocato** di un altro spazio rispetto al token di
  installazione: nessuna revoca, nessun host nuovo e token di installazione **non** consumato. Vale per
  qualunque versione degli schemi dichiarata. La risposta non porta alcun dato dell'altro spazio. Restano
  com'erano: stesso spazio e stessa macchina → sostituzione; stesso spazio e altra macchina → host
  nuovo senza revoca; token attuale revocato o sconosciuto → host nuovo senza revoca.
- `POST /v1/register/check` (`http/register-check-request.json`, `http/register-check-response.json`):
  verifica **mai consumante**, stesso trasporto di `register` (Bearer = token di installazione,
  `X-MonsterTerminal-Host-Token` obbligatorio, corpo `{machineId}`) e stesse validazioni del token e
  dello spazio. Risposte: 200 `{result: "same-tenant", sameMachine}`, 200 `{result: "not-registered"}`,
  409 `HOST_OTHER_TENANT`, 401 `INSTALL_TOKEN_INVALID`, 403 `HOST_DISABLED`, 402 `BILLING_REQUIRED`,
  429/503 come `register`. `install.sh` la chiama prima di toccare qualunque cosa quando trova un host
  già registrato.

## Novità rispetto a 0.8.0 (2026-11-01, ADR 0409 A1.6)

Solo aggiunte, protocollo sempre `1`. Lo stesso terminale aperto da un computer e da un telefono: sul
telefono il terminale occupa le righe visibili del dispositivo, senza cambiare la finestra per il
computer (rilievo BOSS 2026-10-31).

- `session.open`: `fitRows: "client"`, ammesso solo con `fitToPane: true` e `rows` ≥ 5. Le colonne
  sono la larghezza della finestra tmux, come in `fitToPane`; le righe sono `rows`, cioè lo spazio
  visibile del client. Il client tmux si aggancia con `attach -f ignore-size` (tmux ≥ 3.2): finché la
  sessione ha altri client, quello del telefono non ne cambia la dimensione. tmux disegna la barra di
  stato in fondo alle righe del client e mostra la parte di finestra intorno al cursore. Se il client
  ha più righe della finestra, tmux riempie con «·» le righe che non esistono, e la barra resta in
  fondo (decisione BOSS 2026-11-01: il computer non cede). Rimasto solo, il client del telefono fa
  seguire la finestra alle sue righe; quando un altro client si riaggancia, la finestra torna alla
  misura di quello.
- `session.opened`: `fitRows: "client"` solo se le righe del client sono state applicate davvero.
  Senza (tmux < 3.2, oppure richiesta senza `fitRows`) le righe sono quelle della finestra, come in
  `fitToPane`. `cols` e `rows` restano le dimensioni vere del pty.
- `session.resize` su un canale con `fitRows` applicato: `rows` si applica al pty; `cols` si ignora,
  senza errore (il campo resta obbligatorio) e il connettore rilegge la larghezza della finestra. Lo
  stesso fa `session.refresh` su quei canali. Se il computer cambia la larghezza mentre il telefono è
  fermo, il telefono la riprende al suo prossimo `session.resize` o `session.refresh`. Sugli altri
  canali `session.resize` è quello di sempre.

## Novità rispetto a 0.9.0 (2026-11-17, ADR 0438)

Solo aggiunte, protocollo sempre `1`. L'aggiornamento automatico del connettore (spec §1.10 emendata,
ADR 0438): oggi una versione nuova arriva solo se il cliente reinstalla a mano.

- `update.check` (connettore → backend, corpo vuoto): il connettore lo invia subito dopo `welcome` e
  poi ogni 6 ore con scarto casuale. Versione, sistema e architettura sono quelli di `hello`.
- `update.none` (backend → connettore, `re` obbligatorio): risposta a `update.check` quando non c'è
  niente da installare per questo host: nessuna versione più recente per sistema e architettura,
  oppure l'host non è nella coorte dello stadio di rilascio (ADR 0438 D5). L'altra risposta possibile è
  `update.available`, invariato, con `re`; il backend lo invia anche senza richiesta quando il super
  avanza lo stadio del rilascio.
- `objects/update-manifest.json`: `security` opzionale. È dentro il manifest firmato, quindi lo decide
  chi firma con `mt-updates-2026` (ADR 0438 D2): `true` ignora l'interruttore `autoUpdate` del backend,
  mai il file locale dell'host (`auto_update = false` resta assoluto, ADR 0409 D6). Il manifest canonico
  firmato è il JSON con chiavi ordinate senza spazi, come lo scrive `release.yml`: `security` entra
  nella forma canonica solo quando è presente.
- `objects/host-config.json`: `autoUpdate` opzionale in `welcome` e `config.update` (ADR 0438 D6):
  l'interruttore scelto dal cliente nella pagina Server; assente = acceso. Il connettore aggiorna solo
  se l'interruttore del backend E il file locale sono accesi, salvo `security`.
- `update.result` resta com'è: `ok` dopo il primo `welcome` della versione nuova, `rolled-back` dal
  binario precedente ripristinato, `skipped` con `reason` quando un interruttore è spento, `failed`
  con `reason` per firma, hash, download o installazione. Mai un downgrade da manifest: una versione
  non maggiore di quella in esecuzione è `failed` con `reason: "not-newer"`.

## Novità rispetto a 0.10.0 (2026-11-26, ADR 0410 A4)

Protocollo sempre `1`. Il catalogo di ricette firmate della Fase 3 (spec §1.9 riscritta, §2.16): fino a
qui il contratto della ricetta esisteva ma nessuna ricetta era mai stata inviata da un backend né
eseguita da un connettore. Per questo la 0.11.0 **stringe** la ricetta e l'esito invece di limitarsi ad
aggiungere: è l'unica eccezione alla regola «solo aggiunte», ammessa perché non esiste in produzione un
solo messaggio `catalog.install` né un solo `catalog.install.result` che la stretta possa rendere non
valido. Tutti gli altri file restano uguali alla 0.10.0, salvo `$id`.

- `objects/recipe.json` (firmata con `mt-recipes-2026`, chiave distinta da quella degli aggiornamenti):
  - `expiresAt` **obbligatorio** (istante RFC 3339 in UTC): oltre la scadenza il connettore rifiuta con
    `expired`. Tetto di 180 giorni dalla firma, deciso da chi firma. Con il rifiuto del downgrade (stato
    in `state-dir/catalog/<recipeId>.json`) è l'anti-replay della ricetta.
  - `source` **obbligatorio**: `{channel: "npm" | "release", ref}`, il canale ufficiale dell'agente
    (pacchetto@versione o URL dell'artefatto versionato), dentro la firma, così il dialogo di conferma
    mostra da dove viene l'agente.
  - `steps[]`: ogni passo è `run` (com'era) **oppure** `fetch`, mai entrambi (`oneOf`), al massimo 32.
    `fetch = {url, sha256, dest, executable?}`: `url` solo `https://` con la versione nel percorso,
    `sha256` dell'artefatto (dentro la firma), `dest` un nome di file senza `/` e senza punto iniziale,
    salvato in `state-dir/catalog/work/<installId>/`, tetto 256 MiB. Un `run` raggiunge la cartella di
    lavoro col segnaposto `{work}` all'inizio di un argomento, sempre senza shell.
  - `adapter.kind`: `local-api` in più (OpenCode, Fase 2).
- `messages/connector-to-backend/catalog.install.result.json`: `reason` diventa un **enum chiuso**
  (`disabled-on-host`, `signature-invalid`, `expired`, `platform-mismatch`, `requires-failed`,
  `downgrade`, `root-not-allowed`, `checksum-mismatch`, `step-failed`, `timeout`, `busy`); nuovi
  `detail` (≤ 512) e `stepIndex` (indice da 0 in `steps[]`, mentre `progress.step` conta da 1), entrambi
  opzionali. `logTail` resta ≤ 8 KiB.
- `hello` è invariato: `agents[]` e la capacità `catalog-install` c'erano già; dalla Fase 3 il
  connettore li popola davvero.

## Novità rispetto a 0.13.0 (2026-12-08, ADR 0410 A7)

Solo aggiunte, protocollo sempre `1`: un messaggio valido per 0.13.0 è valido anche per 0.14.0. Fase 4 del
piano «dopo il lancio» (spec §1.8 «Testo con consenso», §2.17): il cruscotto degli agenti con il «Resoconto
intelligente».

- `events/agent.summary.json` (nuovo, `kind` `agent.summary` in `event`): compiti ed esito di una sessione.
  `kind` ∈ `tasks` | `last-message` | `plan`; `items[]` (al più 50, ciascuno `title` 1..200 e `status` ∈
  `pending` | `in_progress` | `completed`) solo con `tasks` e `plan`; `text` (1..2000) solo con
  `last-message`; `source` ∈ `hook` | `api` | `rollout`; `truncated` obbligatorio. È l'**unico** evento che
  porta testo del cliente e il connettore lo emette **solo** con `summary=yes` nel proprio file (default
  `no`) **e** `summary: true` nel `welcome` dello spazio: un backend che non lo chiede non lo riceve mai.
  Nessuna proprietà porta l'output del terminale né il prompt dell'utente (`UserPromptSubmit`), nemmeno
  con il consenso. Il tetto di 4 KiB sul `data` (§1.8) resta e prevale sui massimi dei campi. Non entra nel
  giornale degli eventi dell'host: il backend lo tiene in una riga per sessione, sovrascritta, cancellata
  24 ore dopo `session.ended` e subito alla revoca del consenso.
- `events/agent.state.json`: `permissionMode` facoltativo, enum `default` | `acceptEdits` | `plan` |
  `bypassPermissions` | `dontAsk` | `auto` (l'insieme di Claude Code 2.1.x; il livello generico non lo
  manda). Chiude il buco di `TD-MT-MODALITA-PERMESSI-IN-APP`: l'app può dire che in `auto` le richieste non
  arriveranno sulla card.
- `hello.capabilities`: `summary`, dichiarata solo dal connettore che sa emettere `agent.summary` e solo
  con `summary=yes` nel file dell'host (come `catalog-install` con `catalog_install=yes`).
- `welcome.summary` (booleano, facoltativo, assente = falso): il consenso dello spazio di lavoro, acceso
  dall'owner nelle impostazioni di MonsterTerminal, dietro il flag `monsterterminal.summary_ui`.

## Novità rispetto a 0.14.0 (2026-12-21, ADR 0410 A9)

Solo aggiunte, protocollo sempre `1`: un messaggio valido per 0.14.0 è valido anche per 0.15.0. Nascono dal
collaudo L4 del 21/12/2026 della Fase 4 («Resoconto intelligente», spec §2.17).

- `messages/backend-to-connector/space.summary.json` (nuovo): il consenso dello spazio al Resoconto cambiato
  da vivo. Corpo `{ "enabled": boolean }`, obbligatorio. Il backend lo manda a ogni connettore collegato
  dello spazio quando l'owner accende o spegne l'interruttore «Resoconto» (col flag
  `monsterterminal.summary_ui` acceso), **nelle due direzioni**; vale quanto `welcome.summary` e lo
  sostituisce fino al prossimo `welcome`. **Senza risposta**, come `config.update`. Il backend lo manda
  **solo** ai connettori che dichiarano schemi ≥ 0.15.0 (header `X-MonsterTerminal-Schema`): a un connettore
  0.14.0 sarebbe un `TYPE_UNKNOWN`. Con `enabled: false` il connettore cancella il testo in memoria e smette
  di emettere `agent.summary`; con `enabled: true` riprende, se ha `summary=yes` nel proprio file.
- `events/agent.summary.json`: `reason` facoltativo, enum `no-plan-tool`, ammesso **solo** con `kind: plan`
  e `items` vuoto (regola nell'`allOf`). Dice che l'agente non espone il piano (Codex senza lo strumento
  `update_plan`), così la vista lo dice invece di tacere. L'oggetto resta chiuso: `session`, `agent`,
  `kind`, `items`, `text`, `source`, `truncated`, `reason`, nessun campo per l'output del terminale né per il
  prompt (vincolo F4.4).
- `objects/host-config.json`: `default: 120` per `codexHookWaitSeconds` (era 60; decisione BOSS del
  2026-12-12, ADR 0410 A8 punto 3). È un'annotazione, non un vincolo: i limiti 10..600 non cambiano.
- Regole del backend che **non** toccano gli schemi ma fanno parte del contratto 0.15.0:
  - i frame binari (output del terminale, §1.7) non contano più nel limite di 50 messaggi al secondo per
    host; restano la coda di 64 messaggi e 4 MiB per connessione e il tetto in byte (§1.17 emendata);
  - una `request.respond` arrivata mentre l'host era scollegato viene **riconsegnata** al ricollegamento se
    la `deadline` non è passata. Il connettore la tratta come oggi: `consegnata` se la richiesta è ancora
    aperta, `superata` altrimenti (§2.12 emendata).
