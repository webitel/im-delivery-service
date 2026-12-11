package ws

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"

	"github.com/webitel/im-delivery-service/internal/domain/event"
	"github.com/webitel/im-delivery-service/internal/domain/model"
	"github.com/webitel/im-delivery-service/internal/domain/registry"
)

// [READ_PUMP] Continuous read loop.
func (h *WSHandler) readPump(conn *websocket.Conn, uid, cid uuid.UUID, domainID int64) {
	defer func() { _ = conn.Close() }()

	conn.SetReadLimit(maxMessageSize)
	_ = conn.SetReadDeadline(time.Now().Add(pongWait))

	conn.SetPongHandler(func(string) error {
		_ = conn.SetReadDeadline(time.Now().Add(pongWait))

		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()

			_ = h.presenceManager.Heartbeat(ctx, uid, cid)
		}()

		return nil
	})

	for {
		var req struct {
			Type      string    `json:"type"`
			EID       uuid.UUID `json:"event_id"`
			MessageID uuid.UUID `json:"message_id"`
			ThreadID  uuid.UUID `json:"thread_id"`
			Seq       int64     `json:"seq"`
		}
		if err := conn.ReadJSON(&req); err != nil {
			// Surface why the read pump exits (client-initiated close vs. a
			// protocol error such as an oversized frame). Debug level: a normal
			// client disconnect lands here too.
			h.log.Debug("ws: read pump exit",
				slog.String("uid", uid.String()),
				slog.String("cid", cid.String()),
				slog.Any("err", err),
			)

			break // Loop breaks immediately if terminate() is called.
		}

		ctx := context.Background()

		switch req.Type {
		case "ack":
			// A reconnecting client acks by (thread_id + seq) from history;
			// a live client acks by envelope event_id (resolved via the 24h ref).
			switch {
			case req.ThreadID != uuid.Nil && req.Seq > 0:
				_ = h.orchestrator.AckBySeqDirect(ctx, req.ThreadID, req.Seq, uid, domainID, cid)
			default:
				_ = h.orchestrator.Ack(ctx, req.EID, cid)
			}
		case "read":
			switch {
			case req.ThreadID != uuid.Nil && req.Seq > 0:
				h.orchestrator.DismissBySeqDirect(ctx, req.ThreadID, req.Seq, uid, domainID)
			default:
				h.orchestrator.Dismiss(ctx, event.NewReadEvent(req.EID, uid))
			}
		}
	}
}

// [WRITE_PUMP] Outbound event stream.
func (h *WSHandler) writePump(ctx context.Context, c *websocket.Conn, viewer model.Viewer, sub registry.Connector, log *slog.Logger) {
	t := time.NewTicker(pingPeriod)
	defer t.Stop()

	terminated := sub.Terminated()

	for {
		select {
		case <-ctx.Done():
			return
		case <-terminated:
			// [FORCED_CLOSE] The hub asked to end this connection (e.g. the final
			// identity_linked frame could not be queued).
			code := websocket.CloseGoingAway
			if sub.TerminateReason() == model.StatusIdentityLinked {
				code = model.CloseCodeIdentityLinked
			}

			h.terminate(c, code, sub.TerminateReason())

			return
		case ev, ok := <-sub.Recv():
			if !ok {
				return
			}

			h.send(c, ev, viewer, log)

			// [IDENTITY_LINKED] The guest session was revoked: the frame above is the
			// last one, then the socket is closed with a dedicated close code.
			if ev.GetKind() == event.IdentityLinked {
				h.terminate(c, model.CloseCodeIdentityLinked, model.StatusIdentityLinked)

				return
			}
		case <-t.C:
			_ = c.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}
