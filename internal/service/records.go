package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"reflect"
	"slices"
	"strings"

	"github.com/cool0707/leaf-base/internal/store"
)

type Record struct {
	ID        string         `json:"id"`
	Version   int64          `json:"version"`
	Title     string         `json:"title"`
	CreatedAt string         `json:"createdAt"`
	CreatedBy string         `json:"createdBy"`
	UpdatedAt string         `json:"updatedAt"`
	UpdatedBy string         `json:"updatedBy"`
	Values    map[string]any `json:"values"` // フィールドID -> 値

	raw map[string]any
}

type RecordQuery struct {
	Filters []Filter
	Sort    []Sort
	Search  string
	Limit   int
	Offset  int
}

type RecordPage struct {
	Records []Record          `json:"records"`
	Total   int               `json:"total"`
	Refs    map[string]string `json:"refs"` // 参照先レコードID -> 見出し
}

const maxPageSize = 200

func selectRecords(ctx context.Context, tx *sql.Tx, o *Object, tail string, args ...any) ([]Record, error) {
	cols := "_id, _version, _created_at, _created_by, _updated_at, _updated_by"
	for _, f := range o.Fields {
		cols += ", " + f.col()
	}
	title, hasTitle := o.titleField()
	return collect(ctx, tx, func(rows *sql.Rows) (Record, error) {
		r := Record{Values: map[string]any{}, raw: map[string]any{}}
		vals := make([]any, len(o.Fields))
		dst := []any{&r.ID, &r.Version, &r.CreatedAt, &r.CreatedBy, &r.UpdatedAt, &r.UpdatedBy}
		for i := range vals {
			dst = append(dst, &vals[i])
		}
		if err := rows.Scan(dst...); err != nil {
			return r, err
		}
		for i, f := range o.Fields {
			r.raw[f.ID], r.Values[f.ID] = vals[i], f.decode(vals[i])
		}
		if hasTitle {
			r.Title, _ = r.raw[title.ID].(string)
		}
		return r, nil
	}, "SELECT "+cols+" FROM "+o.table()+" "+tail, args...)
}

func getRecord(ctx context.Context, tx *sql.Tx, o *Object, id string) (Record, error) {
	rs, err := selectRecords(ctx, tx, o, "WHERE _id = ?", id)
	if err != nil {
		return Record{}, err
	}
	if len(rs) == 0 {
		return Record{}, notFound("レコード")
	}
	return rs[0], nil
}

// loadRefs は参照フィールドが指すレコードの見出しをまとめて引く。
func loadRefs(ctx context.Context, tx *sql.Tx, sc *Schema, o *Object, rs []Record) (map[string]string, error) {
	refs := map[string]string{}
	for _, f := range o.Fields {
		if f.Type != TypeRelation {
			continue
		}
		target, err := sc.object(f.Options.TargetObjectID)
		if err != nil {
			return nil, err
		}
		title, ok := target.titleField()
		if !ok {
			continue
		}
		ids := []string{}
		for _, r := range rs {
			if id, ok := r.raw[f.ID].(string); ok {
				ids = append(ids, id)
			}
		}
		b, _ := json.Marshal(ids)
		pairs, err := collect(ctx, tx, func(r *sql.Rows) (p [2]string, err error) { err = r.Scan(&p[0], &p[1]); return },
			"SELECT _id, coalesce("+title.col()+",'') FROM "+target.table()+" WHERE _id IN (SELECT value FROM json_each(?))", string(b))
		if err != nil {
			return nil, err
		}
		for _, p := range pairs {
			refs[p[0]] = p[1]
		}
	}
	return refs, nil
}

func (s *Service) readObject(ctx context.Context, a Actor, appID, objectID string, fn func(*sql.Tx, *Schema, *Object) error) error {
	if err := a.require(ActionRecordRead, appID); err != nil {
		return err
	}
	db, err := s.app(appID)
	if err != nil {
		return err
	}
	return db.Read(ctx, func(tx *sql.Tx) error {
		sc, err := loadSchema(ctx, tx)
		if err != nil {
			return err
		}
		o, err := sc.object(objectID)
		if err != nil {
			return err
		}
		return fn(tx, sc, o)
	})
}

func (s *Service) ListRecords(ctx context.Context, a Actor, appID, objectID string, q RecordQuery) (page RecordPage, err error) {
	if q.Limit < 1 || q.Limit > maxPageSize {
		q.Limit = 50
	}
	q.Offset = max(q.Offset, 0)
	err = s.readObject(ctx, a, appID, objectID, func(tx *sql.Tx, sc *Schema, o *Object) error {
		where, wargs, err := buildWhere(o, a, q.Filters, q.Search)
		if err != nil {
			return err
		}
		order, oargs, err := buildOrder(o, q.Sort)
		if err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM "+o.table()+" WHERE "+where, wargs...).Scan(&page.Total); err != nil {
			return err
		}
		args := append(append(slices.Clone(wargs), oargs...), q.Limit, q.Offset)
		page.Records, err = selectRecords(ctx, tx, o, "WHERE "+where+" ORDER BY "+order+" LIMIT ? OFFSET ?", args...)
		if err != nil {
			return err
		}
		page.Refs, err = loadRefs(ctx, tx, sc, o, page.Records)
		return err
	})
	return
}

func (s *Service) GetRecord(ctx context.Context, a Actor, appID, objectID, id string) (page RecordPage, err error) {
	err = s.readObject(ctx, a, appID, objectID, func(tx *sql.Tx, sc *Schema, o *Object) error {
		r, err := getRecord(ctx, tx, o, id)
		if err != nil {
			return err
		}
		page.Records, page.Total = []Record{r}, 1
		page.Refs, err = loadRefs(ctx, tx, sc, o, page.Records)
		return err
	})
	return
}

type cellChange struct {
	Old any `json:"old"`
	New any `json:"new"`
}

func logChange(ctx context.Context, tx *sql.Tx, a Actor, o *Object, recordID, action string, changes map[string]cellChange) error {
	b, err := json.Marshal(changes)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO record_changes (table_id,record_id,action_type,changes,actor_id,source,created_at)
		VALUES (?,?,?,?,?,'ui',?)`, o.ID, recordID, action, string(b), a.ID, store.Now())
	return err
}

// writeRecords は定義の読み込み・検証・更新・変更ログ・イベント登録を1トランザクションで行う。
func (s *Service) writeRecords(ctx context.Context, a Actor, appID, objectID string, fn func(*sql.Tx, *Schema, *Object) error) error {
	if err := a.require(ActionRecordWrite, appID); err != nil {
		return err
	}
	db, err := s.app(appID)
	if err != nil {
		return err
	}
	err = db.Write(ctx, func(tx *sql.Tx) error {
		sc, err := loadSchema(ctx, tx)
		if err != nil {
			return err
		}
		o, err := sc.object(objectID)
		if err != nil {
			return err
		}
		return fn(tx, sc, o)
	})
	if err == nil {
		s.Wake()
	}
	return err
}

// encodeValues は入力値を検証する。問題があれば全フィールド分をまとめて返す。
func (s *Service) encodeValues(ctx context.Context, tx *sql.Tx, sc *Schema, o *Object, recordID string, in map[string]any, creating bool) (map[string]any, error) {
	out, bad := map[string]any{}, map[string]string{}
	for id := range in {
		if _, ok := o.field(id); !ok {
			return nil, invalid("不明なフィールドです: %s", id)
		}
	}
	for _, f := range o.Fields {
		v, given := in[f.ID]
		if !given && !creating {
			continue
		}
		enc, err := f.encode(v)
		if err != nil {
			bad[f.ID] = err.Error()
			continue
		}
		if enc == nil {
			if f.Required {
				bad[f.ID] = "必須項目です"
			}
			out[f.ID] = nil
			continue
		}
		var exists bool
		switch f.Type {
		case TypeUser:
			if err := s.core.Read(ctx, func(ctxTx *sql.Tx) error {
				return ctxTx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM users WHERE id = ?)", enc).Scan(&exists)
			}); err != nil {
				return nil, err
			}
			if !exists {
				bad[f.ID] = "ユーザーが見つかりません"
			}
		case TypeRelation:
			target, err := sc.object(f.Options.TargetObjectID)
			if err != nil {
				return nil, err
			}
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM "+target.table()+" WHERE _id = ?)", enc).Scan(&exists); err != nil {
				return nil, err
			}
			if !exists {
				bad[f.ID] = "参照先のレコードが見つかりません"
			}
		}
		if f.Unique {
			var dup bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM "+o.table()+" WHERE "+f.col()+" = ? AND _id <> ?)", enc, recordID).Scan(&dup); err != nil {
				return nil, err
			}
			if dup {
				bad[f.ID] = "同じ値が既に登録されています"
			}
		}
		out[f.ID] = enc
	}
	if len(bad) > 0 {
		return nil, &Error{Code: CodeInvalid, Message: "入力内容を確認してください", Fields: bad}
	}
	return out, nil
}

func (s *Service) CreateRecord(ctx context.Context, a Actor, appID, objectID string, values map[string]any) (string, error) {
	id := newID()
	return id, s.writeRecords(ctx, a, appID, objectID, func(tx *sql.Tx, sc *Schema, o *Object) error {
		enc, err := s.encodeValues(ctx, tx, sc, o, id, values, true)
		if err != nil {
			return err
		}
		now := store.Now()
		cols, marks := "_id,_version,_created_at,_created_by,_updated_at,_updated_by", "?,1,?,?,?,?"
		args := []any{id, now, a.ID, now, a.ID}
		changes := map[string]cellChange{}
		for _, f := range o.Fields {
			cols, marks, args = cols+","+f.col(), marks+",?", append(args, enc[f.ID])
			if enc[f.ID] != nil {
				changes[f.ID] = cellChange{nil, f.decode(enc[f.ID])}
			}
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO "+o.table()+" ("+cols+") VALUES ("+marks+")", args...); err != nil {
			return err
		}
		if err := logChange(ctx, tx, a, o, id, "CREATE", changes); err != nil {
			return err
		}
		return enqueueAssignments(ctx, tx, a, appID, o, id, enc, nil)
	})
}

// UpdateRecord は渡されたフィールドだけを更新する。version が現在と違えば conflict を返す。
func (s *Service) UpdateRecord(ctx context.Context, a Actor, appID, objectID, id string, version int64, values map[string]any) error {
	return s.writeRecords(ctx, a, appID, objectID, func(tx *sql.Tx, sc *Schema, o *Object) error {
		cur, err := getRecord(ctx, tx, o, id)
		if err != nil {
			return err
		}
		if cur.Version != version {
			return fail(CodeConflict, "他の人がこのレコードを更新しました。最新の内容を確認してください")
		}
		enc, err := s.encodeValues(ctx, tx, sc, o, id, values, false)
		if err != nil {
			return err
		}
		var sets []string
		var args []any
		changes := map[string]cellChange{}
		for _, f := range o.Fields {
			v, ok := enc[f.ID]
			if !ok || reflect.DeepEqual(cur.Values[f.ID], f.decode(v)) {
				continue
			}
			sets, args = append(sets, f.col()+" = ?"), append(args, v)
			changes[f.ID] = cellChange{cur.Values[f.ID], f.decode(v)}
		}
		if len(changes) == 0 {
			return nil
		}
		args = append(args, store.Now(), a.ID, id)
		if _, err := tx.ExecContext(ctx, "UPDATE "+o.table()+" SET "+strings.Join(sets, ", ")+
			", _version = _version + 1, _updated_at = ?, _updated_by = ? WHERE _id = ?", args...); err != nil {
			return err
		}
		if err := logChange(ctx, tx, a, o, id, "UPDATE", changes); err != nil {
			return err
		}
		return enqueueAssignments(ctx, tx, a, appID, o, id, enc, cur.raw)
	})
}

func (s *Service) DeleteRecord(ctx context.Context, a Actor, appID, objectID, id string, version int64) error {
	return s.writeRecords(ctx, a, appID, objectID, func(tx *sql.Tx, sc *Schema, o *Object) error {
		cur, err := getRecord(ctx, tx, o, id)
		if err != nil {
			return err
		}
		if cur.Version != version {
			return fail(CodeConflict, "他の人がこのレコードを更新しました。最新の内容を確認してください")
		}
		for _, other := range sc.Objects {
			for _, f := range other.Fields {
				if f.Options.TargetObjectID != o.ID {
					continue
				}
				var n int
				if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM "+other.table()+" WHERE "+f.col()+" = ? AND NOT (? AND _id = ?)",
					id, other.ID == o.ID, id).Scan(&n); err != nil {
					return err
				}
				if n > 0 {
					return fail(CodeConflict, "「%s」の%d件のレコードから参照されているため削除できません", other.Label, n)
				}
			}
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+o.table()+" WHERE _id = ?", id); err != nil {
			return err
		}
		changes := map[string]cellChange{}
		for _, f := range o.Fields {
			if cur.raw[f.ID] != nil {
				changes[f.ID] = cellChange{cur.Values[f.ID], nil}
			}
		}
		return logChange(ctx, tx, a, o, id, "DELETE", changes)
	})
}

type Change struct {
	Seq       int64           `json:"seq"`
	Action    string          `json:"action"`
	Changes   json.RawMessage `json:"changes"`
	ActorID   string          `json:"actorId"`
	CreatedAt string          `json:"createdAt"`
}

// History は新しい順に最大200件の変更履歴を返す。削除済みのフィールドの値は含めない。
func (s *Service) History(ctx context.Context, a Actor, appID, objectID, recordID string) (out []Change, err error) {
	err = s.readObject(ctx, a, appID, objectID, func(tx *sql.Tx, _ *Schema, o *Object) error {
		out, err = collect(ctx, tx, func(r *sql.Rows) (c Change, err error) {
			var raw string
			if err = r.Scan(&c.Seq, &c.Action, &raw, &c.ActorID, &c.CreatedAt); err != nil {
				return
			}
			m := map[string]json.RawMessage{}
			if err = json.Unmarshal([]byte(raw), &m); err != nil {
				return
			}
			for id := range m {
				if _, ok := o.field(id); !ok {
					delete(m, id)
				}
			}
			c.Changes, err = json.Marshal(m)
			return
		}, `SELECT seq, action_type, changes, actor_id, created_at FROM record_changes
			WHERE table_id = ? AND record_id = ? ORDER BY seq DESC LIMIT 200`, o.ID, recordID)
		return err
	})
	return
}
