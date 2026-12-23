package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"time"

	"github.com/cool0707/leaf-base/internal/store"
)

// アプリDBと core.db は1つのトランザクションで更新できない。アプリ側の変更と同時に outbox へ書き、
// ワーカーが core.db へ反映する。途中で落ちて再送しても processed_events により二重に反映しない。

const (
	eventRecordAssigned = "record.assigned"
	maxAttempts         = 20
)

type assignedPayload struct {
	RecipientID string `json:"recipientId"`
	Title       string `json:"title"`
	Body        string `json:"body"`
	LinkURL     string `json:"linkUrl"`
}

// enqueueAssignments は、通知設定のあるユーザー型フィールドに新しく設定された人へのイベントを登録する。
func enqueueAssignments(ctx context.Context, tx *sql.Tx, a Actor, appID string, o *Object, recordID string, now, before map[string]any) error {
	for _, f := range o.Fields {
		to, _ := now[f.ID].(string)
		if f.Type != TypeUser || !f.Options.Notify || to == "" || to == a.ID || before[f.ID] == to {
			continue
		}
		title := ""
		if tf, ok := o.titleField(); ok {
			if v, ok := now[tf.ID]; ok {
				title, _ = v.(string)
			} else {
				title, _ = before[tf.ID].(string)
			}
		}
		b, err := json.Marshal(assignedPayload{to, fmt.Sprintf("%sさんがあなたを「%s」に設定しました", a.Name, f.Label),
			o.Label + " " + title, "#/apps/" + appID + "/" + o.ID + "/" + recordID})
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO outbox (event_id,event_type,payload,created_at) VALUES (?,?,?,?)",
			newID(), eventRecordAssigned, string(b), store.Now()); err != nil {
			return err
		}
	}
	return nil
}

// Wake は outbox に新しいイベントがあるかもしれないことをワーカーに知らせる。
func (s *Service) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// RunOutbox は ctx が終わるまで outbox を処理し続ける。
func (s *Service) RunOutbox(ctx context.Context) {
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		if err := s.DrainOutbox(ctx); err != nil && ctx.Err() == nil {
			slog.Error("outbox の処理に失敗しました", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-tick.C:
		}
	}
}

type outboxEvent struct {
	rowID                   int64
	eventID, eventType, raw string
}

// DrainOutbox は未反映のイベントを1回ずつ処理する。
func (s *Service) DrainOutbox(ctx context.Context) error {
	s.mu.RLock()
	apps := maps.Clone(s.apps)
	s.mu.RUnlock()
	var errs []error
	for id, db := range apps {
		if err := s.drainApp(ctx, db); err != nil {
			errs = append(errs, fmt.Errorf("app %s: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

func (s *Service) drainApp(ctx context.Context, db *store.DB) error {
	last := int64(0)
	for {
		var batch []outboxEvent
		err := db.Read(ctx, func(tx *sql.Tx) (err error) {
			batch, err = collect(ctx, tx, func(r *sql.Rows) (e outboxEvent, err error) {
				err = r.Scan(&e.rowID, &e.eventID, &e.eventType, &e.raw)
				return
			}, "SELECT id, event_id, event_type, payload FROM outbox WHERE id > ? AND attempts < ? ORDER BY id LIMIT 100", last, maxAttempts)
			return
		})
		if err != nil || len(batch) == 0 {
			return err
		}
		for _, e := range batch {
			last = e.rowID
			applyErr := s.applyEvent(ctx, e)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err := db.Write(ctx, func(tx *sql.Tx) error {
				if applyErr != nil {
					slog.Error("イベントを反映できませんでした", "event", e.eventID, "error", applyErr)
					_, err := tx.ExecContext(ctx, "UPDATE outbox SET attempts = attempts + 1, last_error = ? WHERE id = ?", applyErr.Error(), e.rowID)
					return err
				}
				_, err := tx.ExecContext(ctx, "DELETE FROM outbox WHERE id = ?", e.rowID)
				return err
			}); err != nil {
				return err
			}
		}
	}
}

func (s *Service) applyEvent(ctx context.Context, e outboxEvent) error {
	return s.core.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO processed_events VALUES (?,?)", e.eventID, store.Now())
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return err // 反映済み
		}
		switch e.eventType {
		case eventRecordAssigned:
			var p assignedPayload
			if err := json.Unmarshal([]byte(e.raw), &p); err != nil {
				return err
			}
			return insertNotification(ctx, tx, p.RecipientID, e.eventType, p.Title, p.Body, p.LinkURL)
		}
		return fmt.Errorf("unknown event type %q", e.eventType)
	})
}
