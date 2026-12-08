// Capability `hooks` e hello.agents[].adapter con l'adattatore local-api di OpenCode (ADR 0410 A5,
// §1.24, schemi 0.12.0): la capability vale se almeno un adattatore sa consegnare alla card.
package main

import (
	"errors"
	"testing"

	"github.com/monsterterminal/connector/internal/agents/opencode"
	"github.com/monsterterminal/connector/internal/protocol"
)

func TestCapabilityHooksConSoloOpenCode(t *testing.T) {
	a := app{home: func() (string, error) { return t.TempDir(), nil }, getenv: func(string) string { return "" }} // nessun hook installato
	if got := a.capabilities(false, false, false); len(got) != 1 || got[0] != "auto-update" {
		t.Fatalf("senza adattatori: %v", got)
	}
	if got := a.capabilities(true, true, false); len(got) != 3 || got[0] != "hooks" || got[1] != protocol.CapabilityCatalogInstall || got[2] != "auto-update" {
		t.Fatalf("con OpenCode raggiungibile: %v", got)
	}
	a.home = func() (string, error) { return "", errors.New("niente home") }
	if got := a.capabilities(false, true, false); len(got) != 2 || got[0] != "hooks" {
		t.Fatalf("senza home ma con OpenCode: %v", got)
	}
}

func TestAgentsWithAdapterInHello(t *testing.T) {
	list := []protocol.Agent{{Agent: protocol.AgentClaude, Version: "2"}, {Agent: protocol.AgentCodex}, {Agent: protocol.AgentOpenCode, Version: "2.4.2"}}
	a := app{
		home:         func() (string, error) { return t.TempDir(), nil },
		getenv:       func(string) string { return "" },
		detectAgents: func(string) []protocol.Agent { return list },
	}
	oc := opencode.New(opencode.Config{Home: t.TempDir()}) // mai avviato: non raggiungibile
	got := a.agentsWithAdapter("/home/u", oc)
	if len(got) != 3 || got[0].Adapter != protocol.AdapterGeneric || got[1].Adapter != protocol.AdapterGeneric || got[2].Adapter != protocol.AdapterGeneric || got[2].Version != "2.4.2" {
		t.Fatalf("%+v", got)
	}
	if got := a.agentsWithAdapter("/home/u", nil); got[2].Adapter != protocol.AdapterGeneric {
		t.Fatalf("senza adattatore: %+v", got)
	}
	for _, g := range got {
		if g.Adapter != protocol.AdapterHooks && g.Adapter != protocol.AdapterLocalAPI && g.Adapter != protocol.AdapterGeneric {
			t.Fatalf("adapter fuori dall'enum: %q", g.Adapter)
		}
	}
}
