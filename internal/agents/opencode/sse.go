package opencode

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// Eventi del servizio (OpenCode 2.4.2, packages/schema/src/permission.ts e protocol/groups/event.ts):
// GET /api/event?types=…&types=… risponde text/event-stream con frame `data: {id, type, data, …}`,
// il primo è server.connected, poi un commento `: heartbeat` ogni 15 s. Nessun replay: ciò che è
// successo durante una caduta si rilegge da GET /api/permission/request.
const (
	eventConnected = "server.connected"
	eventAsked     = "permission.asked"
	eventReplied   = "permission.replied"
)

// maxFrame è il tetto di un frame SSE: una richiesta porta risorse e metadati, mai l'output.
const maxFrame = 1 << 20

// frame è la busta di un evento.
type frame struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

// Request è una richiesta di permesso di OpenCode (Permission.Request): decodifica tollerante, il
// servizio può aggiungere campi.
type Request struct {
	ID        string         `json:"id"`
	SessionID string         `json:"sessionID"`
	Action    string         `json:"action"`
	Resources []string       `json:"resources"`
	Metadata  map[string]any `json:"metadata"`
}

// replied è il payload di permission.replied.
type replied struct {
	SessionID string `json:"sessionID"`
	RequestID string `json:"requestID"`
	Reply     string `json:"reply"`
}

// eventsURL è la sottoscrizione ai soli eventi dei permessi: il parametro types è un array
// (ArrayEnsure), quindi chiavi ripetute, non una lista con la virgola.
func eventsURL(base string) string {
	q := url.Values{}
	q.Add("types", eventAsked)
	q.Add("types", eventReplied)
	return base + "/api/event?" + q.Encode()
}

// stream apre il flusso e chiama onFrame per ogni evento finché il flusso cade, il servizio tace
// oltre quiet (tre heartbeat) o ctx finisce. onConnected scatta a server.connected.
func stream(ctx context.Context, client *http.Client, svc Service, quiet time.Duration, onConnected func(), onFrame func(frame)) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, eventsURL(svc.URL), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Cache-Control", "no-cache")
	if h := svc.Password.authorization(); h != "" {
		req.Header.Set("Authorization", h)
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("flusso degli eventi: %w", redactErr(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("flusso degli eventi: HTTP %d", resp.StatusCode)
	}
	// Guardia del silenzio: ogni riga (anche il commento dell'heartbeat) la rimanda avanti; oltre
	// quiet il flusso è considerato caduto e la lettura si sblocca annullando la richiesta.
	alive := make(chan struct{}, 1)
	go func() {
		t := time.NewTimer(quiet)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-alive:
				if !t.Stop() {
					<-t.C
				}
				t.Reset(quiet)
			case <-t.C:
				cancel(errQuiet)
				return
			}
		}
	}()
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), maxFrame)
	var data bytes.Buffer
	for sc.Scan() {
		select {
		case alive <- struct{}{}:
		default:
		}
		line := sc.Bytes()
		switch {
		case len(line) == 0:
			if data.Len() > 0 {
				var f frame
				if json.Unmarshal(data.Bytes(), &f) == nil && f.Type != "" {
					if f.Type == eventConnected && onConnected != nil {
						onConnected()
					}
					onFrame(f)
				}
				data.Reset()
			}
		case line[0] == ':':
			// commento (heartbeat)
		case bytes.HasPrefix(line, []byte("data:")):
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.Write(bytes.TrimPrefix(bytes.TrimPrefix(line, []byte("data:")), []byte(" ")))
		}
	}
	if errors.Is(context.Cause(ctx), errQuiet) {
		return errQuiet
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("flusso degli eventi interrotto: %w", redactErr(err))
	}
	return errors.New("flusso degli eventi chiuso dal servizio")
}

// errQuiet: il servizio ha taciuto oltre il tempo di tre heartbeat.
var errQuiet = errors.New("flusso degli eventi: nessun segnale dal servizio entro il tempo dell'heartbeat")
