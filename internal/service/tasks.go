package service

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"time"

	"github.com/cool0707/leaf-base/internal/store"
)

type Task struct {
	ID             string  `json:"id"`
	Title          string  `json:"title"`
	Description    string  `json:"description"`
	Status         string  `json:"status"`
	Priority       string  `json:"priority"`
	DueDate        *string `json:"dueDate"`
	AssigneeID     *string `json:"assigneeId"`
	CreatedBy      string  `json:"createdBy"`
	AppID          *string `json:"appId"`
	TargetObjectID *string `json:"targetObjectId"`
	TargetRecordID *string `json:"targetRecordId"`
	CreatedAt      string  `json:"createdAt"`
}

func (t *Task) normalize() error {
	t.Title = strings.TrimSpace(t.Title)
	if t.Title == "" {
		return invalid("タスク名を入力してください")
	}
	if !slices.Contains([]string{"todo", "in_progress", "done"}, t.Status) {
		return invalid("状態の指定が正しくありません")
	}
	if !slices.Contains([]string{"low", "normal", "high"}, t.Priority) {
		return invalid("優先度の指定が正しくありません")
	}
	for _, p := range []**string{&t.DueDate, &t.AssigneeID, &t.AppID, &t.TargetObjectID, &t.TargetRecordID} {
		if *p != nil && **p == "" {
			*p = nil
		}
	}
	if t.DueDate != nil {
		if _, err := time.Parse(time.DateOnly, *t.DueDate); err != nil {
			return invalid("期日が正しくありません")
		}
	}
	return nil
}

const taskColumns = `id,title,description,status,priority,due_date,assignee_id,created_by,app_id,target_table,target_record_id,created_at`

func scanTask(r *sql.Rows) (t Task, err error) {
	err = r.Scan(&t.ID, &t.Title, &t.Description, &t.Status, &t.Priority, &t.DueDate, &t.AssigneeID, &t.CreatedBy,
		&t.AppID, &t.TargetObjectID, &t.TargetRecordID, &t.CreatedAt)
	return
}

// ListMyTasks は自分が担当または作成したタスクを返す。
func (s *Service) ListMyTasks(ctx context.Context, a Actor) (out []Task, err error) {
	err = s.core.Read(ctx, func(tx *sql.Tx) error {
		out, err = collect(ctx, tx, scanTask, "SELECT "+taskColumns+` FROM tasks WHERE assignee_id = ? OR created_by = ?
			ORDER BY status = 'done', due_date NULLS LAST, id DESC LIMIT 500`, a.ID, a.ID)
		return err
	})
	return
}

// ListRecordTasks はレコードに紐づくタスクを返す。レコードを読める人なら見られる。
func (s *Service) ListRecordTasks(ctx context.Context, a Actor, appID, objectID, recordID string) (out []Task, err error) {
	if err := a.requireIn(ActionRecordRead, appID, objectID); err != nil {
		return nil, err
	}
	err = s.core.Read(ctx, func(tx *sql.Tx) error {
		out, err = collect(ctx, tx, scanTask, "SELECT "+taskColumns+` FROM tasks
			WHERE app_id = ? AND target_table = ? AND target_record_id = ? ORDER BY id DESC LIMIT 200`, appID, objectID, recordID)
		return err
	})
	return
}

func (s *Service) CreateTask(ctx context.Context, a Actor, t Task) (string, error) {
	if t.Status == "" {
		t.Status = "todo"
	}
	if t.Priority == "" {
		t.Priority = "normal"
	}
	if err := t.normalize(); err != nil {
		return "", err
	}
	if t.AppID != nil || t.TargetObjectID != nil || t.TargetRecordID != nil {
		if t.AppID == nil || t.TargetObjectID == nil || t.TargetRecordID == nil {
			return "", invalid("紐付け先の指定が不足しています")
		}
		if _, err := s.mainApp(*t.AppID); err != nil {
			return "", err
		}
		if _, err := s.GetRecord(ctx, a, *t.AppID, *t.TargetObjectID, *t.TargetRecordID); err != nil {
			return "", err
		}
	}
	t.ID = newID()
	return t.ID, s.core.Write(ctx, func(tx *sql.Tx) error {
		if err := checkAssignee(ctx, tx, t.AssigneeID); err != nil {
			return err
		}
		now := store.Now()
		if _, err := tx.ExecContext(ctx, "INSERT INTO tasks ("+taskColumns+",updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)",
			t.ID, t.Title, t.Description, t.Status, t.Priority, t.DueDate, t.AssigneeID, a.ID,
			t.AppID, t.TargetObjectID, t.TargetRecordID, now, now); err != nil {
			return err
		}
		return notifyAssigned(ctx, tx, a, t)
	})
}

func checkAssignee(ctx context.Context, tx *sql.Tx, id *string) error {
	if id == nil {
		return nil
	}
	var ok bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM users WHERE id = ? AND status = 'active')", *id).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return invalid("担当者が見つからないか、無効になっています")
	}
	return nil
}

func notifyAssigned(ctx context.Context, tx *sql.Tx, a Actor, t Task) error {
	if t.AssigneeID == nil || *t.AssigneeID == a.ID {
		return nil
	}
	return insertNotification(ctx, tx, *t.AssigneeID, "task.assigned", a.Name+"さんがタスクを割り当てました", t.Title, "#/tasks")
}

// UpdateTask は担当者・作成者・システム管理者だけが行える。紐付け先は変えられない。
func (s *Service) UpdateTask(ctx context.Context, a Actor, id string, in Task) error {
	if err := in.normalize(); err != nil {
		return err
	}
	return s.core.Write(ctx, func(tx *sql.Tx) error {
		old, err := getOwnTask(ctx, tx, a, id)
		if err != nil {
			return err
		}
		reassigned := in.AssigneeID != nil && (old.AssigneeID == nil || *old.AssigneeID != *in.AssigneeID)
		if reassigned {
			if err := checkAssignee(ctx, tx, in.AssigneeID); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE tasks SET title=?, description=?, status=?, priority=?, due_date=?, assignee_id=?, updated_at=? WHERE id=?`,
			in.Title, in.Description, in.Status, in.Priority, in.DueDate, in.AssigneeID, store.Now(), id); err != nil {
			return err
		}
		if reassigned {
			return notifyAssigned(ctx, tx, a, in)
		}
		return nil
	})
}

func (s *Service) DeleteTask(ctx context.Context, a Actor, id string) error {
	return s.core.Write(ctx, func(tx *sql.Tx) error {
		if _, err := getOwnTask(ctx, tx, a, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM tasks WHERE id = ?", id)
		return err
	})
}

func getOwnTask(ctx context.Context, tx *sql.Tx, a Actor, id string) (Task, error) {
	ts, err := collect(ctx, tx, scanTask, "SELECT "+taskColumns+" FROM tasks WHERE id = ?", id)
	if err != nil {
		return Task{}, err
	}
	if len(ts) == 0 {
		return Task{}, notFound("タスク")
	}
	t := ts[0]
	if t.CreatedBy != a.ID && (t.AssigneeID == nil || *t.AssigneeID != a.ID) && !a.IsAdmin() {
		return Task{}, fail(CodeForbidden, "このタスクを変更できるのは担当者と作成者だけです")
	}
	return t, nil
}

type Notification struct {
	ID        string `json:"id"`
	EventType string `json:"eventType"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	LinkURL   string `json:"linkUrl"`
	IsRead    bool   `json:"isRead"`
	CreatedAt string `json:"createdAt"`
}

func insertNotification(ctx context.Context, tx *sql.Tx, recipient, event, title, body, link string) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO notifications (id,recipient_id,event_type,title,body,link_url,created_at) VALUES (?,?,?,?,?,?,?)",
		newID(), recipient, event, title, body, link, store.Now())
	return err
}

// ListNotifications は新しい順に最大100件と、未読の総数を返す。
func (s *Service) ListNotifications(ctx context.Context, a Actor) (out []Notification, unread int, err error) {
	err = s.core.Read(ctx, func(tx *sql.Tx) error {
		out, err = collect(ctx, tx, func(r *sql.Rows) (n Notification, err error) {
			err = r.Scan(&n.ID, &n.EventType, &n.Title, &n.Body, &n.LinkURL, &n.IsRead, &n.CreatedAt)
			return
		}, `SELECT id,event_type,title,body,link_url,is_read,created_at FROM notifications
			WHERE recipient_id = ? ORDER BY created_at DESC, id DESC LIMIT 100`, a.ID)
		if err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, "SELECT count(*) FROM notifications WHERE recipient_id = ? AND is_read = 0", a.ID).Scan(&unread)
	})
	return
}

// MarkRead は通知を既読にする。id が空ならすべて。
func (s *Service) MarkRead(ctx context.Context, a Actor, id string) error {
	return s.core.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE notifications SET is_read = 1, read_at = ?
			WHERE recipient_id = ? AND is_read = 0 AND (? = '' OR id = ?)`, store.Now(), a.ID, id, id)
		return err
	})
}
