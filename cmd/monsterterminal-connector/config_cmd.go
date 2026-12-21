package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/monsterterminal/connector/internal/hostconf"
)

// unitName è il nome dell'unità systemd del connettore (packaging/install.sh, MT_UNIT_NAME): config set
// lo cita nel comando di riavvio, senza eseguirlo.
const unitName = "monsterterminal-connector"

// cmdConfig è `config set CHIAVE VALORE` e `config get [CHIAVE]` sul file dell'host (spec §1.11, ADR 0410
// A9 punto 4). set valida con lo stesso parser di run, riscrive il file in modo atomico ed è
// idempotente; non riavvia nulla: stampa il comando che lo fa. Senza i diritti per scrivere dice «serve
// root» prima di toccare il file.
func (a app) cmdConfig(args []string, configFile string) int {
	if len(args) == 0 {
		a.configUsage()
		return exitUsage
	}
	switch args[0] {
	case "get":
		if len(args) > 2 {
			a.configUsage()
			return exitUsage
		}
		return a.configGet(args[1:], configFile)
	case "set":
		if len(args) != 3 {
			a.configUsage()
			return exitUsage
		}
		return a.configSet(args[1], args[2], configFile)
	}
	a.configUsage()
	return exitUsage
}

func (a app) configUsage() {
	fmt.Fprintf(a.stderr, "uso: monsterterminal-connector config [-config FILE] set CHIAVE VALORE | get [CHIAVE]\n"+
		"chiavi che set scrive: %s (yes oppure no)\n", strings.Join(hostconf.SettableKeys(), ", "))
}

func (a app) configGet(args []string, configFile string) int {
	cfg, found, err := hostconf.Load(configFile)
	if err != nil {
		fmt.Fprintf(a.stderr, "config get: %v\n", err)
		return exitError
	}
	keys := hostconf.Keys()
	if len(args) == 1 {
		keys = args
	}
	for _, k := range keys {
		v, err := hostconf.Value(cfg, k)
		if err != nil {
			fmt.Fprintf(a.stderr, "config get: %v (chiavi: %s)\n", err, strings.Join(hostconf.Keys(), ", "))
			return exitUsage
		}
		fmt.Fprintf(a.stdout, "%s=%s\n", k, v)
	}
	if !found {
		fmt.Fprintf(a.stderr, "%s non esiste: valori di default\n", configFile)
	}
	return exitOK
}

func (a app) configSet(key, value, configFile string) int {
	changed, err := hostconf.Set(configFile, key, value)
	switch {
	case errors.Is(err, hostconf.ErrUnknownKey), errors.Is(err, hostconf.ErrInformativeKey):
		fmt.Fprintf(a.stderr, "config set: %v\n", err)
		a.configUsage()
		return exitUsage
	case errors.Is(err, hostconf.ErrNeedRoot):
		cmd := "sudo monsterterminal-connector config"
		if configFile != defaultConfig {
			cmd += " -config " + configFile
		}
		fmt.Fprintf(a.stderr, "serve root: %s set %s %s\n", cmd, key, value)
		return exitError
	case err != nil:
		fmt.Fprintf(a.stderr, "config set: %v\n", err)
		return exitError
	}
	canon, _ := hostconf.CanonicalValue(key, value)
	if !changed {
		fmt.Fprintf(a.stdout, "Già %s=%s in %s: nessuna modifica.\n", key, canon, configFile)
		return exitOK
	}
	fmt.Fprintf(a.stdout, "Scritto %s: %s=%s. Non riavvio nulla: per applicarlo sudo systemctl restart %s\n", configFile, key, canon, unitName)
	return exitOK
}
