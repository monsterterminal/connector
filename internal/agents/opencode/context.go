package opencode

import (
	"encoding/json"
	"strings"

	"github.com/monsterterminal/connector/internal/agents"
	"github.com/monsterterminal/connector/internal/protocol"
)

// Da permission.asked a request.context (contratto di §1.24):
//   - action = l'azione di OpenCode così com'è («shell», «edit», «webfetch», «<server>_<tool>»…), al più
//     200 byte;
//   - detail = le risorse chieste, una per riga: per shell i comandi che OpenCode ha analizzato (o il
//     comando intero se non analizzabile), per edit/read i percorsi, per webfetch l'URL; senza risorse,
//     il JSON compatto di metadata; al più 16 KiB senza spezzare una runa (lo fa Requests);
//   - message e metadata.reason NON entrano: sono testo libero del modello o di OpenCode, non il
//     contenuto della richiesta;
//   - kind permesso, agent opencode, source hook (il canale è l'agente stesso), deadline = finestra
//     adattiva.
// Dalla card a reply: approva → once, nega → reject con il motivo fisso, testo → reject col testo che
// torna al modello come feedback. «always» non è una risposta della card: resta un gesto del terminale.

// Detail è il contesto della richiesta.
func Detail(r Request) string {
	if len(r.Resources) > 0 {
		return strings.Join(r.Resources, "\n")
	}
	if len(r.Metadata) == 0 {
		return ""
	}
	raw, err := json.Marshal(r.Metadata)
	if err != nil {
		return ""
	}
	return string(raw)
}

// Reply è il corpo di POST /api/session/:sessionID/permission/:requestID/reply.
type Reply struct {
	Decision string `json:"decision"`
	Message  string `json:"message,omitempty"`
}

// Decisioni di OpenCode (Permission.Reply): once | always | reject. always non è mai prodotto.
const (
	decisionOnce   = "once"
	decisionReject = "reject"
)

// replyFor traduce la decisione della card (già allow/deny col messaggio, agents.decisionFor) nella
// risposta per OpenCode. ok=false per una decisione che non ha equivalente.
func replyFor(d agents.Decision) (Reply, bool) {
	switch d.Behavior {
	case "allow":
		return Reply{Decision: decisionOnce}, true
	case "deny":
		return Reply{Decision: decisionReject, Message: d.Message}, true
	}
	return Reply{}, false
}

// agentID è l'id dell'agente nel protocollo.
const agentID = protocol.AgentOpenCode
