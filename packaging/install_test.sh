#!/bin/sh
# Banco di prova di install.sh: carica lo script con MT_INSTALL_SOURCED=1 e prova le funzioni pure e
# il --dry-run, senza root e senza toccare la macchina. Corrispondenza (regola #26): spec §1.14 (utente
# esistente / dedicato / root con conferma; servizio systemd; token mai come argomento), §1.10 e §1.17
# (firma Ed25519 non valida ⇒ nessuna installazione), ADR 0409 D5, D6, D7.
#
#   sh packaging/install_test.sh      (anche con dash: dash packaging/install_test.sh)
#
# Le prove sono stringhe passate a eval dentro check: per shellcheck le variabili sembrano inutilizzate
# e le espansioni fra apici singoli sbagliate, ma è la forma voluta del banco.
# shellcheck disable=SC2016,SC2034,SC1091
set -eu
here=$(cd "$(dirname "$0")" && pwd)
fails=0
pass() { printf 'ok   %s\n' "$1"; }
fail() { printf 'FAIL %s\n' "$1"; fails=$((fails + 1)); }
check() { if eval "$2"; then pass "$1"; else fail "$1"; fi; }

MT_INSTALL_SOURCED=1
. "$here/install.sh"

# --- token (§1.3, connector-tokens.ts) ---
check "token valido" 'valid_install_token mti_abcdefghijklmnop0123'
check "token con prefisso sbagliato" '! valid_install_token mth_abcdefghijklmnop0123'
check "token troppo corto" '! valid_install_token mti_abc'
check "token con caratteri estranei" '! valid_install_token "mti_abcdefghijklmnop;rm -rf"'

# --- architetture (common.json#arch) ---
check "x86_64 → amd64" '[ "$(map_arch x86_64)" = amd64 ]'
check "aarch64 → arm64" '[ "$(map_arch aarch64)" = arm64 ]'
check "armv7l rifiutata" '! map_arch armv7l'

# --- tmux: si installa da solo, o ci si ferma prima di toccare il resto ---
check "tmux: debian" '[ "$(tmux_install_cmd "ubuntu debian")" = "apt-get install -y tmux" ]'
check "tmux: rhel" '[ "$(tmux_install_cmd "rocky rhel centos fedora")" = "dnf install -y tmux" ]'
check "tmux: amazon linux" '[ "$(tmux_install_cmd "amzn centos rhel fedora")" = "dnf install -y tmux" ]'
check "tmux: suse" '[ "$(tmux_install_cmd "opensuse-leap suse opensuse")" = "zypper --non-interactive install tmux" ]'
check "tmux: arch" '[ "$(tmux_install_cmd "manjaro arch")" = "pacman -S --noconfirm --needed tmux" ]'
check "tmux: alpine" '[ "$(tmux_install_cmd "alpine ")" = "apk add tmux" ]'
check "tmux: famiglia sconosciuta, nessun comando" '[ -z "$(tmux_install_cmd "gentoo ")" ]'
check "tmux 3.2 ha ignore-size" 'tmux_has_ignore_size "tmux 3.2"'
check "tmux 3.2a ha ignore-size" 'tmux_has_ignore_size "tmux 3.2a"'
check "tmux 3.10 ha ignore-size" 'tmux_has_ignore_size "tmux 3.10"'
check "tmux 4.0 ha ignore-size" 'tmux_has_ignore_size "tmux 4.0"'
check "tmux next-3.5 ha ignore-size" 'tmux_has_ignore_size "tmux next-3.5"'
check "tmux master, senza numero, ha ignore-size" 'tmux_has_ignore_size "tmux master"'
check "tmux 3.1c non ha ignore-size" '! tmux_has_ignore_size "tmux 3.1c"'
check "tmux 2.7 non ha ignore-size" '! tmux_has_ignore_size "tmux 2.7"'

# corsa_tmux ESITO_GESTORE [TMUX_DOPO] : ensure_tmux con un gestore finto, una os-release finta e una
# PATH senza il tmux vero. Il gestore scrive cosa ha ricevuto; se TMUX_DOPO=si crea un tmux finto.
banco=$(mktemp -d)
corsa_tmux() {
	rm -rf "${banco:?}/bin" "${banco:?}/log"
	mkdir -p "$banco/bin"
	ln -s "$(command -v sed)" "$banco/bin/sed"
	cat >"$banco/bin/${GESTORE:-apt-get}" <<FINTO
#!/bin/sh
printf '%s stdin=%s deb=%s\n' "\$*" "\$(/bin/cat | /usr/bin/wc -c)" "\${DEBIAN_FRONTEND:-}" >>"$banco/log"
case "\$*" in *update*) exit 0 ;; esac
if [ -n "${SOLO_DOPO_UPDATE:-}" ] && ! /bin/grep -q update "$banco/log"; then exit 100; fi
[ "$1" = 0 ] || exit "$1"
if [ "${2:-}" = si ]; then printf '#!/bin/sh\necho "tmux 3.4"\n' >"$banco/bin/tmux"; /bin/chmod +x "$banco/bin/tmux"; fi
FINTO
	chmod +x "$banco/bin/${GESTORE:-apt-get}"
	printf 'ID=%s\nID_LIKE="%s"\n' "${DISTRO:-ubuntu}" "${DISTRO_LIKE-debian}" >"$banco/os-release"
	esito=0
	uscita=$(sh -c '
		MT_INSTALL_SOURCED=1; . "$1"
		PATH=$2/bin; MT_OS_RELEASE=$2/os-release; MT_DRY_RUN=${3:-no}
		ensure_tmux
		echo arrivato-in-fondo
	' sh "$here/install.sh" "$banco" "${SECCO:-no}" 2>&1 </dev/null) || esito=$?
}
corsa_tmux 0 si
check "manca tmux: lo installa e prosegue" '[ "$esito" = 0 ] && printf "%s" "$uscita" | grep -q arrivato-in-fondo && printf "%s" "$uscita" | grep -q "Installato: tmux 3.4"'
check "il gestore gira senza domande" 'grep -q "install -y tmux" "$banco/log" && grep -q "deb=noninteractive" "$banco/log"'
check "il gestore non legge lo script dallo stdin" 'grep -q "stdin=0 " "$banco/log"'
check "basta un tentativo se riesce: niente update" '! grep -q update "$banco/log"'
SOLO_DOPO_UPDATE=1 corsa_tmux 0 si
check "elenco dei pacchetti vuoto: aggiorna e riprova" '[ "$esito" = 0 ] && [ "$(grep -c "install -y tmux" "$banco/log")" = 2 ] && grep -q update "$banco/log"'
SOLO_DOPO_UPDATE=
corsa_tmux 100
check "il gestore fallisce: si ferma e dice il comando" '[ "$esito" = 1 ] && ! printf "%s" "$uscita" | grep -q arrivato-in-fondo && printf "%s" "$uscita" | grep -q "apt-get install -y tmux" && printf "%s" "$uscita" | grep -q "token non consumato"'
corsa_tmux 0
check "il gestore dice ok ma tmux non c'\''è: si ferma" '[ "$esito" = 1 ] && printf "%s" "$uscita" | grep -q "tmux non si trova"'
GESTORE=zypper DISTRO=opensuse-leap DISTRO_LIKE="suse opensuse" corsa_tmux 0 si
check "suse: passa da zypper" '[ "$esito" = 0 ] && grep -q "non-interactive install tmux" "$banco/log"'
GESTORE=pacman DISTRO=arch DISTRO_LIKE='' corsa_tmux 0 si
check "arch: passa da pacman" '[ "$esito" = 0 ] && grep -q -- "-S --noconfirm --needed tmux" "$banco/log"'
GESTORE=apk DISTRO=alpine DISTRO_LIKE='' corsa_tmux 0 si
check "alpine: passa da apk" '[ "$esito" = 0 ] && grep -q "add tmux" "$banco/log"'
GESTORE=emerge DISTRO=gentoo DISTRO_LIKE='' corsa_tmux 0 si
check "distribuzione sconosciuta: si ferma senza lanciare nulla" '[ "$esito" = 1 ] && [ ! -e "$banco/log" ] && printf "%s" "$uscita" | grep -q "Nessuna modifica fatta"'
SECCO=yes corsa_tmux 0 si
check "dry-run: dice il comando e non lo lancia" '[ "$esito" = 0 ] && [ ! -e "$banco/log" ] && printf "%s" "$uscita" | grep -q "\[dry-run\] apt-get install -y tmux"'
SECCO=no
corsa_tmux 0
rm -f "$banco/log"
printf '#!/bin/sh\necho "tmux 3.1c"\n' >"$banco/bin/tmux"; chmod +x "$banco/bin/tmux"
uscita=$(sh -c 'MT_INSTALL_SOURCED=1; . "$1"; PATH=$2/bin; MT_OS_RELEASE=$2/os-release; ensure_tmux; echo arrivato-in-fondo' sh "$here/install.sh" "$banco" 2>&1 </dev/null)
check "tmux vecchio: non lo tocca, avvisa e prosegue" '[ ! -e "$banco/log" ] && printf "%s" "$uscita" | grep -q "più vecchio della 3.2" && printf "%s" "$uscita" | grep -q arrivato-in-fondo'
printf '#!/bin/sh\necho "tmux 3.4"\n' >"$banco/bin/tmux"
uscita=$(sh -c 'MT_INSTALL_SOURCED=1; . "$1"; PATH=$2/bin; MT_OS_RELEASE=$2/os-release; ensure_tmux; echo arrivato-in-fondo' sh "$here/install.sh" "$banco" 2>&1 </dev/null)
check "tmux recente: nessun avviso" '! printf "%s" "$uscita" | grep -q "più vecchio" && printf "%s" "$uscita" | grep -q arrivato-in-fondo'

# --- opzioni (§1.14, D5-D7) ---
MT_VERSION=0.2.0
parse_args
check "default: utente dedicato" '[ "$MT_USER" = monsterterminal ]'
check "default: aggiornamenti e catalogo accesi" '[ "$MT_AUTO_UPDATE" = yes ] && [ "$MT_CATALOG" = yes ]'
parse_args --user mario --no-auto-update --no-catalog --replace --server https://prova.example
check "--user esistente" '[ "$MT_USER" = mario ]'
check "--no-auto-update (D6)" '[ "$MT_AUTO_UPDATE" = no ]'
check "--no-catalog (D7)" '[ "$MT_CATALOG" = no ]'
check "--replace" '[ "$MT_REPLACE" = yes ]'
check "--server" '[ "$MT_SERVER" = https://prova.example ]'
check "--server http rifiutato" '! (parse_args --server http://prova.example) 2>/dev/null'
check "senza --releases-url resta GitHub" '[ "$MT_RELEASES" = https://github.com/monsterterminal/connector/releases/download ]'
parse_args --releases-url https://banco.example/rilasci/
check "--releases-url, senza la barra finale" '[ "$MT_RELEASES" = https://banco.example/rilasci ]'
check "--releases-url http rifiutato" '! (parse_args --releases-url http://banco.example) 2>/dev/null'
MT_RELEASES=$MT_DEFAULT_RELEASES
check "utente con caratteri estranei rifiutato" '! (parse_args --user "ma rio") 2>/dev/null'
check "opzione sconosciuta ⇒ uscita 2" '(parse_args --boh) 2>/dev/null; [ $? = 2 ]'
MT_VERSION="@VERSION@"
check "script non rilasciato senza --version rifiutato" '! (parse_args) 2>/dev/null'
check "script non rilasciato con --version accettato" '(parse_args --version 0.2.0) 2>/dev/null'
MT_VERSION=0.2.0

# --- un server, uno spazio di lavoro (ADR 0409 A2) ---
MT_USER_SET=no
parse_args
check "senza --user l'utente non è esplicito" '[ "$MT_USER_SET" = no ]'
parse_args --user=mario
check "--user=NOME è esplicito" '[ "$MT_USER_SET" = yes ] && [ "$MT_USER" = mario ]'
MT_USER=monsterterminal MT_USER_SET=no
check "check: stesso spazio, senza --replace → aggiorna" '[ "$(check_action 0 "same-tenant same-machine" no)" = update ]'
check "check: stesso spazio, altra macchina, senza --replace → aggiorna" '[ "$(check_action 0 "same-tenant other-machine" no)" = update ]'
check "check: stesso spazio e macchina con --replace → sostituisce" '[ "$(check_action 0 "same-tenant same-machine" yes)" = replace ]'
check "check: stesso spazio, altra macchina con --replace → host nuovo" '[ "$(check_action 0 "same-tenant other-machine" yes)" = replace-new ]'
check "check: host revocato con --replace → host nuovo" '[ "$(check_action 0 not-registered yes)" = replace-new ]'
check "check: host revocato senza --replace → si ferma" '[ "$(check_action 0 not-registered no)" = stop-not-registered ]'
check "check: altro spazio (uscita 4) → si ferma, anche con --replace" '[ "$(check_action 4 "" no)" = stop-other-tenant ] && [ "$(check_action 4 "" yes)" = stop-other-tenant ]'
check "check: verifica non disponibile (uscita 5) → si ferma" '[ "$(check_action 5 "" yes)" = stop-unavailable ]'
check "check: uscita 0 con un esito sconosciuto → si ferma" '[ "$(check_action 0 "boh" no)" = stop-error ]'
check "check: errore generico → si ferma" '[ "$(check_action 1 "" no)" = stop-error ]'

# --- root: conferma esplicita (D5) ---
MT_USER=root MT_ACCEPT_ROOT=no
check "root senza terminale e senza flag rifiutato" '! (confirm_root </dev/null) 2>/dev/null'
MT_ACCEPT_ROOT=yes
check "root con --i-accept-root accettato" 'confirm_root'
MT_USER=monsterterminal MT_ACCEPT_ROOT=no

# --- unit systemd (§1.14: servizio systemd; token mai nell'ambiente) ---
unit=$(render_unit mario /home/mario https://connect.monsterterminal.com)
check "unit: User e Group" 'printf "%s" "$unit" | grep -q "^User=mario$" && printf "%s" "$unit" | grep -q "^Group=mario$"'
check "unit: ExecStart con token-file e state-dir" 'printf "%s" "$unit" | grep -q "^ExecStart=/usr/local/bin/monsterterminal-connector run -server https://connect.monsterterminal.com -token-file /var/lib/monsterterminal/host-token -state-dir /var/lib/monsterterminal$"'
check "unit: nessun token nell’ambiente" '! printf "%s" "$unit" | grep -qi "token=\|mti_"'
check "unit: uscita 3 non riavvia (host revocato)" 'printf "%s" "$unit" | grep -q "^RestartPreventExitStatus=3$"'
check "unit: le sessioni tmux sopravvivono (KillMode=process, D4)" 'printf "%s" "$unit" | grep -q "^KillMode=process$"'
check "unit: niente PrivateTmp (socket tmux condiviso)" '! printf "%s" "$unit" | grep -q "PrivateTmp"'
unitroot=$(render_unit root /root https://connect.monsterterminal.com)
check "unit root: senza User=" '! printf "%s" "$unitroot" | grep -q "^User="'
uf=$(mktemp)
printf '%s\n' "$unit" >"$uf"
check "utente dell'installazione esistente dalla unit" '[ "$(unit_user "$uf")" = mario ]'
printf '%s\n' "$unitroot" >"$uf"
check "unit senza User= → root" '[ "$(unit_user "$uf")" = root ]'
check "nessuna unit → nessun utente" '[ -z "$(unit_user /nessuna/unit)" ]'
rm -f "$uf"

# --- unità dell'aggiornamento automatico (ADR 0438 D3; spec §1.10 punti 5 e 6) ---
up=$(render_updater_path)
check "path: osserva apply.request nella cartella del connettore" 'printf "%s" "$up" | grep -q "^PathExists=/var/lib/monsterterminal/update/apply.request$"'
check "path: avvia l’unità updater" 'printf "%s" "$up" | grep -q "^Unit=monsterterminal-connector-updater.service$"'
us=$(render_updater_service mario)
check "updater: oneshot, root (senza User=), apply-update col binario INSTALLATO e il file dell’host" 'printf "%s" "$us" | grep -q "^Type=oneshot$" && ! printf "%s" "$us" | grep -q "^User=" && printf "%s" "$us" | grep -q "^ExecStart=/usr/local/bin/monsterterminal-connector apply-update -state-dir /var/lib/monsterterminal -config /etc/monsterterminal/connector.conf -service-user mario$"'
check "updater e ritorno: un tempo massimo (una FIFO non li tiene appesi)" 'printf "%s" "$us" | grep -q "^TimeoutStartSec=10min$" && render_rollback_service mario | grep -q "^TimeoutStartSec=2min$"'
check "updater: limite di avvio (niente ciclo dell’unità path se apply.request resta)" 'printf "%s" "$us" | grep -q "^StartLimitIntervalSec=10min$" && printf "%s" "$us" | grep -q "^StartLimitBurst=20$"'
check "servizio come root (--user root): l’updater riceve -service-user root" 'render_updater_service root | grep -q -- "-service-user root$" && render_rollback_service root | grep -q -- "-service-user root$"'
rt=$(render_rollback_timer "$MT_ROLLBACK_AFTER")
check "timer: 5 minuti di default (§1.10 punto 6)" 'printf "%s" "$rt" | grep -q "^OnActiveSec=5min$"'
check "timer: non resta caricato dopo lo scadere (si riarma a ogni aggiornamento)" 'printf "%s" "$rt" | grep -q "^RemainAfterElapse=no$" && printf "%s" "$rt" | grep -q "^Unit=monsterterminal-connector-rollback.service$"'
check "timer: MT_ROLLBACK_AFTER lo accorcia (solo banchi)" 'render_rollback_timer 20s | grep -q "^OnActiveSec=20s$"'
check "MT_ROLLBACK_AFTER dall’ambiente, default 5min" '[ "$(MT_ROLLBACK_AFTER=20s sh -c "MT_INSTALL_SOURCED=1; . \"\$1\"; printf %s \"\$MT_ROLLBACK_AFTER\"" sh "$here/install.sh")" = 20s ] && [ "$(env -u MT_ROLLBACK_AFTER sh -c "MT_INSTALL_SOURCED=1; . \"\$1\"; printf %s \"\$MT_ROLLBACK_AFTER\"" sh "$here/install.sh")" = 5min ]'
check "MT_ROLLBACK_AFTER senza MT_BANCO=1: lo script si ferma" '! (MT_ROLLBACK_AFTER=20s MT_BANCO= sh -c "MT_INSTALL_SOURCED=1; . \"\$1\"; MT_VERSION=0.2.0; parse_args" sh "$here/install.sh") 2>/dev/null'
check "MT_ROLLBACK_AFTER con MT_BANCO=1: accettato" '(MT_ROLLBACK_AFTER=20s MT_BANCO=1 sh -c "MT_INSTALL_SOURCED=1; . \"\$1\"; MT_VERSION=0.2.0; parse_args" sh "$here/install.sh") 2>/dev/null'
check "la cartella dell’updater sta accanto a quella di stato, non sotto (ADR 0438 A1)" '[ "$MT_UPDATER_DIR" = /var/lib/monsterterminal-updater ]'
check "install_files crea la cartella dell’updater root 0700" 'grep -q "install -d -m 0700 -o root -g root \"\$MT_UPDATER_DIR\"" "$here/install.sh"'
check "install_service ripulisce pending.json e applied.json a una reinstallazione" 'grep -q "rm -f \"\$MT_BIN.prev\" \"\$MT_UPDATER_DIR/pending.json\" \"\$MT_STATE/update/applied.json\"" "$here/install.sh"'
rs=$(render_rollback_service mario)
check "ritorno: oneshot, root, rollback-check col binario .prev" 'printf "%s" "$rs" | grep -q "^Type=oneshot$" && ! printf "%s" "$rs" | grep -q "^User=" && printf "%s" "$rs" | grep -q "^ExecStart=/usr/local/bin/monsterterminal-connector.prev rollback-check -state-dir /var/lib/monsterterminal -config /etc/monsterterminal/connector.conf -service-user mario$"'
check "nessuna unità dell’aggiornamento porta token o segreti" '! printf "%s%s%s%s" "$up" "$us" "$rt" "$rs" | grep -qi "token"'
check "uninstall: toglie path, timer, le due unità, .prev, .new e la cartella dell’updater" 'grep -q "MT_UPDATER_PATH.*MT_ROLLBACK_TIMER.*MT_UPDATER_SERVICE.*MT_ROLLBACK_SERVICE" "$here/install.sh" && grep -q "rm -f \"\$MT_BIN\" \"\$MT_BIN.prev\" \"\$MT_BIN.new\"" "$here/install.sh" && grep -q "rm -rf \"\$MT_ETC\" \"\$MT_UPDATER_DIR\"" "$here/install.sh"'
check "install_files crea la cassetta update/ del connettore (0700, sua)" 'grep -q "install -d -m 0700 -o \"\$MT_USER\" -g \"\$MT_USER\" \"\$MT_STATE/update\"" "$here/install.sh"'
check "install_service abilita l’unità path e riscrive le unità anche se esistono" 'grep -q "systemctl enable --now \"\$MT_UPDATER_PATH\"" "$here/install.sh" && grep -q "render_updater_path | write_unit" "$here/install.sh"'

conf=$(render_conf mario no yes https://connect.monsterterminal.com 0.2.0)
check "conf: auto_update e catalog_install (§1.11)" 'printf "%s" "$conf" | grep -q "^auto_update=no$" && printf "%s" "$conf" | grep -q "^catalog_install=yes$"'

# --- firma Ed25519 con OpenSSL (§1.10, §1.17): una coppia generata qui, mai una chiave vera ---
tmp=$(mktemp -d)
trap 'rm -rf "$tmp" "$banco"' EXIT
openssl genpkey -algorithm ed25519 -out "$tmp/k.pem" 2>/dev/null
openssl pkey -in "$tmp/k.pem" -pubout -out "$tmp/k.pub" 2>/dev/null
printf 'ciao\n' >"$tmp/bin"
(cd "$tmp" && sha256sum bin >SHA256SUMS)
openssl pkeyutl -sign -inkey "$tmp/k.pem" -rawin -in "$tmp/SHA256SUMS" -out "$tmp/SHA256SUMS.sig" 2>/dev/null
check "firma valida verificata" 'verify_signature "$tmp/k.pub" "$tmp/SHA256SUMS" "$tmp/SHA256SUMS.sig"'
printf 'x' >>"$tmp/SHA256SUMS"
check "SHA256SUMS alterato ⇒ firma non valida" '! verify_signature "$tmp/k.pub" "$tmp/SHA256SUMS" "$tmp/SHA256SUMS.sig"'
(cd "$tmp" && sha256sum bin >SHA256SUMS)
# Il quarto byte si CAMBIA sempre: scriverci uno zero lasciava la firma intatta quando il byte valeva
# già zero (una volta su 256, con la chiave nuova a ogni giro), e il test falliva a caso.
b=$(od -An -tu1 -j3 -N1 "$tmp/SHA256SUMS.sig" | tr -d ' ')
if [ "$b" = 0 ]; then v='\001'; else v='\0'; fi
printf '%b' "$v" | dd of="$tmp/SHA256SUMS.sig" bs=1 seek=3 count=1 conv=notrunc 2>/dev/null
check "firma corrotta: il byte è cambiato" '[ "$(od -An -tu1 -j3 -N1 "$tmp/SHA256SUMS.sig" | tr -d " ")" != "$b" ]'
check "firma corrotta ⇒ non valida" '! verify_signature "$tmp/k.pub" "$tmp/SHA256SUMS" "$tmp/SHA256SUMS.sig"'
openssl genpkey -algorithm ed25519 -out "$tmp/k2.pem" 2>/dev/null
openssl pkey -in "$tmp/k2.pem" -pubout -out "$tmp/k2.pub" 2>/dev/null
openssl pkeyutl -sign -inkey "$tmp/k.pem" -rawin -in "$tmp/SHA256SUMS" -out "$tmp/SHA256SUMS.sig" 2>/dev/null
check "firma di un'altra chiave ⇒ non valida" '! verify_signature "$tmp/k2.pub" "$tmp/SHA256SUMS" "$tmp/SHA256SUMS.sig"'
: >"$tmp/vuota.pub"
check "chiave pubblica assente ⇒ non valida" '! verify_signature "$tmp/vuota.pub" "$tmp/SHA256SUMS" "$tmp/SHA256SUMS.sig"'

# --- SHA-256 del binario ---
check "sha256 corretto" 'verify_sha256 "$tmp/SHA256SUMS" "$tmp" bin'
printf 'altro' >"$tmp/bin"
check "binario alterato ⇒ sha256 non corrisponde" '! verify_sha256 "$tmp/SHA256SUMS" "$tmp" bin'
check "asset assente da SHA256SUMS rifiutato" '! verify_sha256 "$tmp/SHA256SUMS" "$tmp" altro'

# --- la chiave scritta nello script è mt-updates-2026 (§1.17), la stessa di SECURITY.md ---
check "chiave pubblica nello script = impronta dichiarata" '[ "$(printf "%s\n" "$MT_UPDATES_PUBKEY_PEM" | openssl pkey -pubin -outform DER | sha256sum | cut -d" " -f1)" = "$MT_UPDATES_PUBKEY_FINGERPRINT" ]'
check "impronta dichiarata = 90efb21f2321…" '[ "$MT_UPDATES_PUBKEY_FINGERPRINT" = 90efb21f2321b1a530efff3973b5d8f4f354675af509958f3f08422cd1c43b0d ]'

# --- OpenSSL 1.1.1 (Ubuntu 20.04, Debian 11): niente -rawin, check_tools deve dirlo, non «firma non valida» ---
mkdir -p "$tmp/vecchio"
cat >"$tmp/vecchio/openssl" <<'OSSL'
#!/bin/sh
# openssl 1.1.1 finto: conosce pkeyutl ma non -rawin.
case "$1 $2" in
version*) echo "OpenSSL 1.1.1f  31 Mar 2020" ;;
"pkeyutl -help") printf '%s\n' "Usage: pkeyutl [options]" " -in infile" " -sigfile file" >&2 ;;
*) exec "$REAL_OPENSSL" "$@" ;;
esac
OSSL
chmod +x "$tmp/vecchio/openssl"
check "openssl vero: -rawin riconosciuto" 'openssl_rawin_ok'
REAL_OPENSSL=$(command -v openssl); export REAL_OPENSSL
check "openssl 1.1.1: -rawin non riconosciuto" '! (PATH="$tmp/vecchio:$PATH"; openssl_rawin_ok)'
MT_SKIP_SIGNATURE=no
oldmsg=$( (PATH="$tmp/vecchio:$PATH"; check_tools) 2>&1) || true
check "openssl 1.1.1: check_tools si ferma chiedendo OpenSSL 3" 'printf "%s" "$oldmsg" | grep -q "serve OpenSSL 3.0 o successivo"'

# --- check_tools: senza chiave pubblica nello script non si installa (§1.17) ---
MT_SKIP_SIGNATURE=no
check "con la chiave vera check_tools passa" '(check_tools) 2>/dev/null'
MT_UPDATES_PUBKEY_PEM=$(cat "$tmp/k.pub")
check "chiave diversa dall'impronta dichiarata ⇒ lo script si ferma" '! (check_tools) 2>/dev/null'
MT_UPDATES_PUBKEY_PEM=""
check "senza chiave pubblica lo script si ferma" '! (check_tools) 2>/dev/null'

# --- ordine dei passi: il rilascio si scarica e si verifica PRIMA di creare l'utente (banco 2) ---
check "main: la verifica del rilascio precede tmux, tmux precede l'\''utente" '[ "$(grep -n "^	download_release$" "$here/install.sh" | cut -d: -f1)" -lt "$(grep -n "^	ensure_tmux$" "$here/install.sh" | cut -d: -f1)" ] && [ "$(grep -n "^	ensure_tmux$" "$here/install.sh" | cut -d: -f1)" -lt "$(grep -n "^	ensure_user$" "$here/install.sh" | cut -d: -f1)" ]'
check "main: download_release precede ensure_user" '[ "$(grep -n "^	download_release$" "$here/install.sh" | cut -d: -f1)" -lt "$(grep -n "^	ensure_user$" "$here/install.sh" | cut -d: -f1)" ]'

# --- --dry-run: nessun effetto, e il token non compare mai nell'uscita ---
# Lo script sorgente porta la chiave vera; `|| true` perché un die nel sottoshell deve far fallire le
# prove qui sotto a voce alta, non uscire dalla suite in silenzio (set -e).
out=$(MONSTERTERMINAL_INSTALL_TOKEN=mti_abcdefghijklmnop0123 MT_NEEDRESTART_DIR="$tmp/nr-secco" sh -c '
	MT_INSTALL_SOURCED=1; . "$1"; MT_VERSION=0.2.0
	parse_args --dry-run --user "$(id -un)"
	id() { echo 0; }
	check_tools 2>/dev/null || true
	read_token; confirm_root; ensure_user
	MT_ASSET=finto; MT_TMP=$2
	install_files; register_host; install_service; summary
' sh "$here/install.sh" "$tmp" 2>&1) || true
check "dry-run elenca i passi" 'printf "%s" "$out" | grep -q "\[dry-run\] install -d" && printf "%s" "$out" | grep -q "\[dry-run\] runuser"'
check "dry-run mostra anche le unità dell’aggiornamento" 'printf "%s" "$out" | grep -q "\[dry-run\] PathExists=/var/lib/monsterterminal/update/apply.request" && printf "%s" "$out" | grep -q "\[dry-run\] OnActiveSec=5min"'
check "dry-run non stampa il token" '! printf "%s" "$out" | grep -q "mti_"'
check "dry-run non scrive il binario" '[ ! -e /usr/local/bin/monsterterminal-connector.new ]'

# --- needrestart: il servizio escluso dai riavvii automatici. Corrispondenza: ADR 0409 D5 (il servizio
# systemd lo scrive install.sh), README § «Installazione», verbale del 9/12/2026 (su un host di prova
# unattended-upgrades + needrestart hanno riavviato il connettore sei volte in 39 s). Sintassi:
# $nrconf{override_rc} di needrestart.conf (liske/needrestart 3.x), regex sull'unità ⇒ 0 = non riavviare.
nr=$(render_needrestart_conf)
nr_regola='$nrconf{override_rc}{qr(^monsterterminal-connector\.service$)} = 0;'
check "needrestart: una sola regola, sull'unità esatta (regex ancorata), valore 0" '[ "$(printf "%s\n" "$nr" | grep -v "^#")" = "$nr_regola" ]'
check "needrestart: aggiunge una chiave, non riassegna l'hash (restano le eccezioni del pacchetto)" '! printf "%s" "$nr" | grep -q "override_rc} *="'
check "needrestart: il commento dice fonte, perché e «non modificare»" 'printf "%s" "$nr" | grep -q "liske/needrestart" && printf "%s" "$nr" | grep -q "Go statico" && printf "%s" "$nr" | grep -q "^# Scritto da install.sh di MonsterTerminal: non modificare, --uninstall lo rimuove.$"'
# Il file letto come lo legge needrestart: eval Perl dopo needrestart.conf, poi la stessa scelta di
# needrestart (prima regex che combacia, in ordine lessicale). Perl è essenziale su Debian/Ubuntu.
printf '%s\n' "$nr" >"$tmp/nr.conf"
nr_perl=$(perl -e '
	my %nrconf = (override_rc => { qr(^dbus) => 0, qr(^docker) => 0 });
	eval do { local (@ARGV, $/) = $ARGV[0]; <> };
	die "conf non valida: $@" if $@;
	for my $rc (qw(monsterterminal-connector.service monsterterminal-connector-updater.service
			monsterterminal-connector-rollback.service altro-monsterterminal-connector.service
			dbus.service nginx.service)) {
		my $r = 1;
		for my $re (sort keys %{$nrconf{override_rc}}) { next unless $rc =~ /$re/; $r = $nrconf{override_rc}{$re}; last }
		print "$rc=$r ";
	}
	print scalar(keys %{$nrconf{override_rc}}), "\n";
' "$tmp/nr.conf" 2>&1) || true
check "needrestart (Perl): solo il connettore a 0; updater, ritorno e altri invariati; eccezioni del pacchetto intatte" '[ "$nr_perl" = "monsterterminal-connector.service=0 monsterterminal-connector-updater.service=1 monsterterminal-connector-rollback.service=1 altro-monsterterminal-connector.service=1 dbus.service=0 nginx.service=1 3" ]'
check "needrestart: il dry-run mostra il file e la regola" 'printf "%s" "$out" | grep -q "\[dry-run\] $tmp/nr-secco/monsterterminal-connector.conf (0644):" && printf "%s" "$out" | grep -qF "[dry-run] $nr_regola"'
check "needrestart: il dry-run non scrive nulla" '[ ! -e "$tmp/nr-secco" ]'
nrdir=$tmp/nr/conf.d
(MT_NEEDRESTART_DIR=$nrdir; MT_DRY_RUN=no; install_needrestart_conf) 2>/dev/null
check "needrestart: scritto anche senza la cartella (needrestart installato dopo), 0644, col contenuto reso" '[ "$(stat -c %a "$nrdir/monsterterminal-connector.conf")" = 644 ] && [ "$(cat "$nrdir/monsterterminal-connector.conf")" = "$nr" ]'
nr_prima=$(cksum <"$nrdir/monsterterminal-connector.conf")
(MT_NEEDRESTART_DIR=$nrdir; MT_DRY_RUN=no; install_needrestart_conf) 2>/dev/null
check "needrestart: la reinstallazione lo lascia identico, senza .new" '[ "$(cksum <"$nrdir/monsterterminal-connector.conf")" = "$nr_prima" ] && [ ! -e "$nrdir/monsterterminal-connector.conf.new" ] && [ "$(ls "$nrdir")" = monsterterminal-connector.conf ]'
check "install_service scrive il file di needrestart" 'sed -n "/^install_service() {/,/^}/p" "$here/install.sh" | grep -q "^	install_needrestart_conf$"'
# --uninstall con systemctl, root e percorsi finti: tocca solo $tmp.
corsa_uninstall() {
	sh -c '
		MT_INSTALL_SOURCED=1; . "$1"
		require_root() { :; }; systemctl() { :; }; getent() { return 1; }
		f=$2/finto; MT_UNIT_DIR=$f/unit; MT_UNIT=$f/unit/x.service; MT_BIN=$f/bin/mt
		MT_ETC=$f/etc; MT_UPDATER_DIR=$f/upd; MT_STATE=$f/state; MT_NEEDRESTART_DIR=$3
		shift 3; parse_args --uninstall "$@"; uninstall
	' sh "$here/install.sh" "$tmp" "$nrdir" "$@" 2>&1
}
nr_out=$(corsa_uninstall --dry-run) || true
check "needrestart: --uninstall --dry-run dice che lo toglie e non lo toglie" 'printf "%s" "$nr_out" | grep -qF "[dry-run] rm -f $nrdir/monsterterminal-connector.conf" && [ -e "$nrdir/monsterterminal-connector.conf" ]'
nr_out=$(corsa_uninstall) || true
check "needrestart: --uninstall lo rimuove" '[ ! -e "$nrdir/monsterterminal-connector.conf" ]'
(MT_NEEDRESTART_DIR=$nrdir; MT_DRY_RUN=no; install_needrestart_conf) 2>/dev/null
nr_out=$(corsa_uninstall --purge) || true
check "needrestart: --uninstall --purge lo rimuove" '[ ! -e "$nrdir/monsterterminal-connector.conf" ]'

printf '\n%s prove, %s fallite\n' "$(grep -c '^check ' "$0")" "$fails"
[ "$fails" = 0 ]
