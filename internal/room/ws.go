package room

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/coder/websocket"
)

// Tiempos del WebSocket.
var (
	WriteTimeout = 10 * time.Second
	PingInterval = 30 * time.Second
	PingTimeout  = 10 * time.Second
)

// MaxMessageSize es el tamaño máximo de un mensaje del cliente.
const MaxMessageSize = 64 << 10

// ServeWS hace el upgrade y atiende la conexión hasta que se corta. El
// llamador ya autenticó al usuario. coder/websocket rechaza (403) un Origin
// distinto del Host del pedido, así otra página no puede abrir el socket
// con la cookie del usuario.
func (r *Room) ServeWS(w http.ResponseWriter, req *http.Request, u User) {
	conn, err := websocket.Accept(w, req, nil)
	if err != nil {
		return // Accept ya respondió el error
	}
	conn.SetReadLimit(MaxMessageSize)
	c := NewClient(u)
	ctx, cancel := context.WithCancel(context.WithoutCancel(req.Context()))
	defer cancel()

	r.Join(c)
	defer r.Leave(c)

	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		defer cancel()
		ping := time.NewTicker(PingInterval)
		defer ping.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-c.Done():
				// Cliente echado (cola llena) o sala cerrada.
				_ = conn.Close(websocket.StatusPolicyViolation, "conexión demasiado lenta")
				return
			case b := <-c.Outbox():
				wctx, wcancel := context.WithTimeout(ctx, WriteTimeout)
				err := conn.Write(wctx, websocket.MessageText, b)
				wcancel()
				if err != nil {
					return
				}
			case <-ping.C:
				pctx, pcancel := context.WithTimeout(ctx, PingTimeout)
				err := conn.Ping(pctx)
				pcancel()
				if err != nil {
					return
				}
			}
		}
	}()

	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			var ce websocket.CloseError
			if !errors.As(err, &ce) && ctx.Err() == nil {
				r.cfg.Logger.Debug("ws read", "err", err, "user", u.ID)
			}
			break
		}
		if typ != websocket.MessageText {
			continue
		}
		r.Handle(ctx, c, data)
	}
	cancel()
	<-writerDone
	_ = conn.Close(websocket.StatusNormalClosure, "")
}
