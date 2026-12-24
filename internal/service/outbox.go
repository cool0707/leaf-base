package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"strings"
	"time"

	"github.com/cool0707/leaf-base/internal/store"
)

// アプリDBと core.db は1つのトランザクションで更新できない。アプリ側の変更と同時に outbox へ書き、
// ワーカーが core.db へ反映する。途中で落ちて再送しても processed_events により二重に反映しない。

const (
	eventRecordAssigned  = "record.assigned"
	eventBranchSubmitted = "branch.submitted"
	eventBranchReturned  = "branch.returned"
	eventBranchMerged    = "branch.merged"
	maxAttempts          = 20
)

// eventPayload は通知の内容。宛先は RecipientID か、ApproversOf のアプリでブランチを承認できる全員。
type eventPayload struct {
	RecipientID string `json:"recipientId,omitempty"`
	ApproversOf string `json:"approversOf,omitempty"`
	ObjectID    string `json:"objectId,omitempty"` // 承認の対象のテーブル
	ActorID     string `json:"actorId,omitempty"`  // 承認者全員に送るとき、本人を除くために使う
	Title       string `json:"title"`
	Body        string `json:"body"`
	LinkURL     string `json:"linkUrl"`
}

// enqueueAssignments は、通知設定のあるユーザー型フィールドに新しく設定された人へのイベントを登録する。
// 本文には、受け取る人に見える内容だけを入れる。
func (s *Service) enqueueAssignments(ctx context.Context, tx *sql.Tx, a Actor, appID string, o *Object, recordID string, now, before map[string]any) error {
	for _, f := range o.Fields {
		to, _ := now[f.ID].(string)
		if f.Type != TypeUser || !f.Options.Notify || to == "" || to == a.ID || before[f.ID] == to {
			continue
		}
		seen, err := s.seenBy(ctx, to, appID, o)
		if err != nil {
			return err
		}
		if seen == nil {
			continue
		}
		if _, ok := seen.field(f.ID); !ok { // 見えない項目のことは知らせない
			continue
		}
		title := seen.titleOf(overlaid(before, now))
		if err := enqueue(ctx, tx, eventRecordAssigned, eventPayload{RecipientID: to,
			Title:   fmt.Sprintf("%sさんがあなたを「%s」に設定しました", a.Name, f.Label),
			Body:    o.Label + " " + title,
			LinkURL: "#/apps/" + appID + "/" + o.ID + "/" + recordID}); err != nil {
			return err
		}
	}
	return nil
}

func enqueue(ctx context.Context, tx *sql.Tx, event string, p eventPayload) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO outbox (event_id,event_type,payload,created_at) VALUES (?,?,?,?)",
		newID(), event, string(b), store.Now())
	return err
}

// approvers は objectID のブランチを承認できる有効なユーザー。
func approvers(ctx context.Context, tx *sql.Tx, appID, objectID, except string) ([]string, error) {
	ids, err := stringList(ctx, tx, `SELECT DISTINCT u.id FROM users u JOIN user_roles r ON r.user_id = u.id
		JOIN permissions p ON p.role_id = r.role_id
		WHERE u.status = 'active' AND u.id <> ? AND p.app_id IN ('*', ?) AND p.action IN (?,?,?)`,
		except, appID, ActionSystemAdmin, ActionAppManage, ActionBranchMerge)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, id := range ids {
		a, err := loadActor(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		if a.canIn(ActionBranchMerge, appID, objectID) {
			out = append(out, id)
		}
	}
	return out, nil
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
		if strings.Contains(id, "@") { // 開発ブランチでの操作は、利用者に通知しない
			continue
		}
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
		case eventRecordAssigned, eventBranchSubmitted, eventBranchReturned, eventBranchMerged:
			var p eventPayload
			if err := json.Unmarshal([]byte(e.raw), &p); err != nil {
				return err
			}
			to := []string{p.RecipientID}
			if p.ApproversOf != "" {
				if to, err = approvers(ctx, tx, p.ApproversOf, p.ObjectID, p.ActorID); err != nil {
					return err
				}
			}
			for _, id := range to {
				if err := insertNotification(ctx, tx, id, e.eventType, p.Title, p.Body, p.LinkURL); err != nil {
					return err
				}
			}
			return nil
		}
		return fmt.Errorf("unknown event type %q", e.eventType)
	})
}
