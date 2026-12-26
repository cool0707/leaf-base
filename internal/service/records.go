package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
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

	// データブランチで見たときの状態。変更がなければ空
	Action  string   `json:"action,omitempty"`  // CREATE, UPDATE, DELETE
	Changed []string `json:"changed,omitempty"` // UPDATE で変えたフィールドID

	raw map[string]any
}

type RecordQuery struct {
	BranchID string // 空なら本番
	Filters  []Filter
	Sort     []Sort
	Search   string
	Limit    int
	Offset   int
}

type RecordPage struct {
	Records []Record          `json:"records"`
	Total   int               `json:"total"`
	Refs    map[string]string `json:"refs"` // 参照先レコードID -> 見出し
}

const maxPageSize = 1000

func selectRecords(ctx context.Context, tx *sql.Tx, o *Object, src source, tail string, args ...any) ([]Record, error) {
	cols := src.stateCols() + ", " + "_id, _version, _created_at, _created_by, _updated_at, _updated_by"
	for _, f := range o.Fields {
		cols += ", " + f.col()
	}
	return collect(ctx, tx, func(rows *sql.Rows) (Record, error) {
		r := Record{Values: map[string]any{}, raw: map[string]any{}}
		vals := make([]any, len(o.Fields))
		var action, changes *string
		dst := []any{&action, &changes, &r.ID, &r.Version, &r.CreatedAt, &r.CreatedBy, &r.UpdatedAt, &r.UpdatedBy}
		for i := range vals {
			dst = append(dst, &vals[i])
		}
		if err := rows.Scan(dst...); err != nil {
			return r, err
		}
		for i, f := range o.Fields {
			r.raw[f.ID], r.Values[f.ID] = vals[i], f.decode(vals[i])
		}
		r.Title = o.titleOf(r.raw)
		if action != nil {
			r.Action = *action
		}
		if r.Action == actionUpdate {
			m := map[string]json.RawMessage{}
			if err := json.Unmarshal([]byte(*changes), &m); err != nil {
				return r, err
			}
			for _, id := range slices.Sorted(maps.Keys(m)) {
				if _, ok := o.field(id); ok {
					r.Changed = append(r.Changed, id)
				}
			}
		}
		return r, nil
	}, "SELECT "+cols+" FROM "+src.sql+" "+tail, src.with(args...)...)
}

func getRecord(ctx context.Context, tx *sql.Tx, o *Object, src source, id string) (Record, error) {
	rs, err := selectRecords(ctx, tx, o, src, "WHERE _id = ?", id)
	if err != nil {
		return Record{}, err
	}
	if len(rs) == 0 {
		return Record{}, notFound("レコード")
	}
	return rs[0], nil
}

// loadRefs は参照フィールドが指すレコードの見出しをまとめて引く。
func loadRefs(ctx context.Context, tx *sql.Tx, sc *Schema, o *Object, srcOf sources, rs []Record) (map[string]string, error) {
	return loadRefTitles(ctx, tx, sc, o, srcOf, func(f Field) (ids []string) {
		for _, r := range rs {
			if id, ok := r.raw[f.ID].(string); ok {
				ids = append(ids, id)
			}
		}
		return
	})
}

func loadRefTitles(ctx context.Context, tx *sql.Tx, sc *Schema, o *Object, srcOf sources, idsOf func(Field) []string) (map[string]string, error) {
	refs := map[string]string{}
	for _, f := range o.Fields {
		if f.Type != TypeRelation {
			continue
		}
		ids := idsOf(f)
		if len(ids) == 0 {
			continue
		}
		target, err := sc.object(f.Options.TargetObjectID)
		if err != nil { // 参照先のテーブルを見る権限がない
			for _, id := range ids {
				refs[id] = "(閲覧権限がありません)"
			}
			continue
		}
		title, ok := target.titleField()
		if !ok {
			continue
		}
		b, _ := json.Marshal(ids)
		src := srcOf(target)
		pairs, err := collect(ctx, tx, func(r *sql.Rows) (p [2]string, err error) { err = r.Scan(&p[0], &p[1]); return },
			"SELECT _id, coalesce("+title.col()+",'') FROM "+src.sql+" WHERE _id IN (SELECT value FROM json_each(?))", src.with(string(b))...)
		if err != nil {
			return nil, err
		}
		for _, p := range pairs {
			refs[p[0]] = p[1]
		}
	}
	return refs, nil
}

// readObject は、a に見える範囲に絞った定義で fn を実行する。
func (s *Service) readObject(ctx context.Context, a Actor, appID, objectID string, fn func(*sql.Tx, *Schema, *Object) error) error {
	return s.readFull(ctx, a, appID, objectID, func(tx *sql.Tx, sc *Schema, o *Object) error { return fn(tx, sc.visible(), o.visible()) })
}

// readFull は、見えない項目も含む定義で fn を実行する。結果から見えない内容を取り除くのは fn の責任。
func (s *Service) readFull(ctx context.Context, a Actor, appID, objectID string, fn func(*sql.Tx, *Schema, *Object) error) error {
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
		o, err := sc.objectFor(a, appID, objectID)
		if err != nil {
			return err
		}
		return fn(tx, sc, o)
	})
}

// objectFor は a から見た印を付けたうえでテーブルを返す。見えないテーブルは、ないものとして扱う。
func (sc *Schema) objectFor(a Actor, appID, objectID string) (*Object, error) {
	sc.restrict(a, appID)
	o, err := sc.object(objectID)
	if err == nil && o.hidden {
		return nil, notFound("テーブル")
	}
	return o, err
}

func (s *Service) ListRecords(ctx context.Context, a Actor, appID, objectID string, q RecordQuery) (page RecordPage, err error) {
	if q.Limit < 1 || q.Limit > maxPageSize {
		q.Limit = 50
	}
	q.Offset = max(q.Offset, 0)
	err = s.readObject(ctx, a, appID, objectID, func(tx *sql.Tx, sc *Schema, o *Object) error {
		srcOf, err := readSources(ctx, tx, o, q.BranchID)
		if err != nil {
			return err
		}
		src := srcOf(o)
		lk, err := s.lookup(ctx, sc, srcOf)
		if err != nil {
			return err
		}
		where, wargs, err := lk.where(o, a, q.Filters, q.Search)
		if err != nil {
			return err
		}
		order, oargs, err := buildOrder(o, q.Sort, lk)
		if err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM "+src.sql+" WHERE "+where, src.with(wargs...)...).Scan(&page.Total); err != nil {
			return err
		}
		// 先にIDだけで1ページ分を決める。全行の全列を組み立ててから並べ替えるのを避けるため
		args := append(append(slices.Clone(wargs), oargs...), q.Limit, q.Offset)
		ids, err := stringList(ctx, tx, "SELECT _id FROM "+src.sql+" WHERE "+where+" ORDER BY "+order+" LIMIT ? OFFSET ?", src.with(args...)...)
		if err != nil {
			return err
		}
		page.Records, err = selectRecords(ctx, tx, o, src, "WHERE _id IN (SELECT value FROM json_each(?))", jsonOf(ids))
		if err != nil {
			return err
		}
		slices.SortFunc(page.Records, func(x, y Record) int { return slices.Index(ids, x.ID) - slices.Index(ids, y.ID) })
		page.Refs, err = loadRefs(ctx, tx, sc, o, srcOf, page.Records)
		return err
	})
	return
}

func (s *Service) GetRecord(ctx context.Context, a Actor, appID, objectID, id string) (RecordPage, error) {
	return s.GetBranchRecord(ctx, a, appID, objectID, "", id)
}

// GetBranchRecord は branchID が空なら本番のレコードを返す。
func (s *Service) GetBranchRecord(ctx context.Context, a Actor, appID, objectID, branchID, id string) (page RecordPage, err error) {
	err = s.readObject(ctx, a, appID, objectID, func(tx *sql.Tx, sc *Schema, o *Object) error {
		srcOf, err := readSources(ctx, tx, o, branchID)
		if err != nil {
			return err
		}
		r, err := getRecord(ctx, tx, o, srcOf(o), id)
		if err != nil {
			return err
		}
		page.Records, page.Total = []Record{r}, 1
		page.Refs, err = loadRefs(ctx, tx, sc, o, srcOf, page.Records)
		return err
	})
	return
}

type cellChange struct {
	Old any `json:"old"`
	New any `json:"new"`
}

func logChange(ctx context.Context, tx *sql.Tx, a Actor, o *Object, recordID, action, origin string, changes map[string]cellChange) error {
	b, err := json.Marshal(changes)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO record_changes (table_id,record_id,action_type,changes,actor_id,source,created_at)
		VALUES (?,?,?,?,?,?,?)`, o.ID, recordID, action, string(b), a.ID, origin, store.Now())
	return err
}

const originUI = "ui"

// writeRecords は定義の読み込み・検証・更新・変更ログ・イベント登録を1トランザクションで行う。
// fn に渡す定義には見えない項目も含む。検証や変更ログには全項目が要るため。
func (s *Service) writeRecords(ctx context.Context, a Actor, action, appID, objectID string, fn func(*sql.Tx, *Schema, *Object) error) error {
	if err := a.require(action, appID); err != nil {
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
		o, err := sc.objectFor(a, appID, objectID)
		if err != nil {
			return err
		}
		if err := a.requireIn(action, appID, objectID); err != nil {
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
// creating なら、渡されなかった項目に初期値を入れる。自動で入れる値は autoValues で別に求め、数式で書かれた入力規則は checkConditions で別に確かめる。
func (s *Service) encodeValues(ctx context.Context, tx *sql.Tx, sc *Schema, o *Object, srcOf sources, a Actor, recordID string, in map[string]any, creating bool) (map[string]any, error) {
	out, bad := map[string]any{}, map[string]string{}
	for id := range in {
		if f, ok := o.field(id); !ok || f.hidden {
			return nil, invalid("不明なフィールドです: %s", id)
		}
	}
	for _, f := range o.Fields {
		v, given := in[f.ID]
		if f.Type == TypeFormula {
			if given {
				bad[f.ID] = "数式の項目には入力できません"
			}
			continue
		}
		if f.Options.Auto != nil {
			if given {
				bad[f.ID] = "自動で値が入る項目には入力できません"
			}
			continue
		}
		if given && f.ReadOnly {
			bad[f.ID] = "この項目を編集する権限がありません"
			continue
		}
		if !given {
			if !creating {
				continue
			}
			v = f.defaultValue(a)
		}
		enc, err := f.encode(v)
		if err != nil {
			bad[f.ID] = err.Error()
			continue
		}
		if enc == nil {
			if f.Required {
				bad[f.ID] = "必須項目です"
				if f.ReadOnly {
					bad[f.ID] = "必須項目ですが、入力する権限がありません。アプリの管理者に確認してください"
				}
			}
			out[f.ID] = nil
			continue
		}
		if why := f.violation(enc); why != "" {
			bad[f.ID] = why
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
			src := srcOf(target)
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM "+src.sql+" WHERE _id = ?)", src.with(enc)...).Scan(&exists); err != nil {
				return nil, err
			}
			if !exists {
				bad[f.ID] = "参照先のレコードが見つかりません"
			}
		}
		if f.Unique {
			var dup bool
			src := srcOf(o)
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM "+src.sql+" WHERE "+f.col()+" = ? AND _id <> ?)", src.with(enc, recordID)...).Scan(&dup); err != nil {
				return nil, err
			}
			if dup {
				bad[f.ID] = "同じ値が既に登録されています"
			}
		}
		out[f.ID] = enc
	}
	if err := o.invalidFields(bad); err != nil {
		return nil, err
	}
	return out, nil
}

func everyField(string) bool { return true }

// overlaid は raw に変更 enc を重ねたもの。
func overlaid(raw, enc map[string]any) map[string]any {
	out := map[string]any{}
	maps.Copy(out, raw)
	maps.Copy(out, enc)
	return out
}

func (s *Service) CreateRecord(ctx context.Context, a Actor, appID, objectID string, values map[string]any) (string, error) {
	id := newID()
	return id, s.writeRecords(ctx, a, ActionRecordWrite, appID, objectID, func(tx *sql.Tx, sc *Schema, o *Object) error {
		enc, err := s.encodeValues(ctx, tx, sc, o, mainSources, a, id, values, true)
		if err != nil {
			return err
		}
		by, now := stampNow(a)
		auto, err := s.autoValues(ctx, tx, o, id, enc, by, true, true)
		if err != nil {
			return err
		}
		maps.Copy(enc, auto)
		if err := o.checkConditions(enc, everyField); err != nil {
			return err
		}
		cols, marks := "_id,_version,_created_at,_created_by,_updated_at,_updated_by", "?,1,?,?,?,?"
		args := []any{id, now, a.ID, now, a.ID}
		changes := map[string]cellChange{}
		for _, f := range o.Fields {
			if f.Type == TypeFormula {
				continue
			}
			cols, marks, args = cols+","+f.col(), marks+",?", append(args, enc[f.ID])
			if enc[f.ID] != nil {
				changes[f.ID] = cellChange{nil, f.decode(enc[f.ID])}
			}
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO "+o.table()+" ("+cols+") VALUES ("+marks+")", args...); err != nil {
			return err
		}
		if err := logChange(ctx, tx, a, o, id, actionCreate, originUI, changes); err != nil {
			return err
		}
		return s.enqueueAssignments(ctx, tx, a, appID, o, id, enc, nil)
	})
}

// UpdateRecord は渡されたフィールドだけを更新する。version が現在と違えば conflict を返す。
func (s *Service) UpdateRecord(ctx context.Context, a Actor, appID, objectID, id string, version int64, values map[string]any) error {
	return s.writeRecords(ctx, a, ActionRecordWrite, appID, objectID, func(tx *sql.Tx, sc *Schema, o *Object) error {
		cur, err := getRecord(ctx, tx, o, mainSource(o), id)
		if err != nil {
			return err
		}
		if cur.Version != version {
			return fail(CodeConflict, "他の人がこのレコードを更新しました。最新の内容を確認してください")
		}
		enc, err := s.encodeValues(ctx, tx, sc, o, mainSources, a, id, values, false)
		if err != nil {
			return err
		}
		same := func(f Field) bool {
			v, ok := enc[f.ID]
			return !ok || reflect.DeepEqual(cur.Values[f.ID], f.decode(v))
		}
		if !slices.ContainsFunc(o.Fields, func(f Field) bool { return !same(f) }) {
			return nil
		}
		by, now := stampNow(a)
		auto, err := s.autoValues(ctx, tx, o, id, overlaid(cur.raw, enc), by, false, true)
		if err != nil {
			return err
		}
		maps.Copy(enc, auto)
		var sets []string
		var args []any
		changes := map[string]cellChange{}
		for _, f := range o.Fields {
			if same(f) {
				continue
			}
			v := enc[f.ID]
			sets, args = append(sets, f.col()+" = ?"), append(args, v)
			changes[f.ID] = cellChange{cur.Values[f.ID], f.decode(v)}
		}
		if err := o.checkConditions(overlaid(cur.raw, enc), func(id string) bool { _, ok := changes[id]; return ok }); err != nil {
			return err
		}
		args = append(args, now, a.ID, id)
		if _, err := tx.ExecContext(ctx, "UPDATE "+o.table()+" SET "+strings.Join(sets, ", ")+
			", _version = _version + 1, _updated_at = ?, _updated_by = ? WHERE _id = ?", args...); err != nil {
			return err
		}
		if err := logChange(ctx, tx, a, o, id, actionUpdate, originUI, changes); err != nil {
			return err
		}
		return s.enqueueAssignments(ctx, tx, a, appID, o, id, enc, cur.raw)
	})
}

func (s *Service) DeleteRecord(ctx context.Context, a Actor, appID, objectID, id string, version int64) error {
	return s.writeRecords(ctx, a, ActionRecordWrite, appID, objectID, func(tx *sql.Tx, sc *Schema, o *Object) error {
		cur, err := getRecord(ctx, tx, o, mainSource(o), id)
		if err != nil {
			return err
		}
		if cur.Version != version {
			return fail(CodeConflict, "他の人がこのレコードを更新しました。最新の内容を確認してください")
		}
		if err := checkUnreferenced(ctx, tx, sc, o, mainSources, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+o.table()+" WHERE _id = ?", id); err != nil {
			return err
		}
		changes := map[string]cellChange{}
		for _, f := range o.Fields {
			if cur.raw[f.ID] != nil && f.Type != TypeFormula {
				changes[f.ID] = cellChange{cur.Values[f.ID], nil}
			}
		}
		return logChange(ctx, tx, a, o, id, actionDelete, originUI, changes)
	})
}

// checkUnreferenced は、他のレコードから参照されていれば conflict を返す。
func checkUnreferenced(ctx context.Context, tx *sql.Tx, sc *Schema, o *Object, srcOf sources, id string) error {
	for _, other := range sc.Objects {
		for _, f := range other.Fields {
			if f.Options.TargetObjectID != o.ID {
				continue
			}
			var n int
			src := srcOf(other)
			if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM "+src.sql+" WHERE "+f.col()+" = ? AND NOT (? AND _id = ?)",
				src.with(id, other.ID == o.ID, id)...).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				return fail(CodeConflict, "%sの%d件のレコードから参照されているため削除できません", other.publicName(), n)
			}
		}
	}
	return nil
}

// publicName は、操作している人に見せてよいテーブル名。
func (o *Object) publicName() string {
	if o.hidden {
		return "閲覧権限のないテーブル"
	}
	return "「" + o.Label + "」"
}

type Change struct {
	Seq       int64           `json:"seq"`
	Action    string          `json:"action"`
	Changes   json.RawMessage `json:"changes"`
	ActorID   string          `json:"actorId"`
	Branch    string          `json:"branch,omitempty"` // データブランチの反映による変更なら、その名前
	CreatedAt string          `json:"createdAt"`

	hidden bool // 見えない項目だけの変更
}

// History は新しい順に最大200件の変更履歴を返す。削除済みのフィールドと、見る権限のないフィールドの値は含めない。
func (s *Service) History(ctx context.Context, a Actor, appID, objectID, recordID string) (out []Change, err error) {
	err = s.readFull(ctx, a, appID, objectID, func(tx *sql.Tx, _ *Schema, o *Object) error {
		former, err := loadFormerFields(ctx, tx)
		if err != nil {
			return err
		}
		out, err = collect(ctx, tx, func(r *sql.Rows) (c Change, err error) {
			var raw string
			if err = r.Scan(&c.Seq, &c.Action, &raw, &c.ActorID, &c.CreatedAt, &c.Branch); err != nil {
				return
			}
			m := map[string]json.RawMessage{}
			if err = json.Unmarshal([]byte(raw), &m); err != nil {
				return
			}
			for id, change := range m {
				if f, ok := o.field(id); !ok || f.hidden {
					delete(m, id)
					c.hidden = c.hidden || f.hidden
				} else if f, ok := former.at(id, c.Seq); ok {
					if m[id], err = f.formerChange(change); err != nil {
						return
					}
				}
			}
			c.hidden = c.hidden && len(m) == 0 && c.Action == actionUpdate
			c.Changes, err = json.Marshal(m)
			return
		}, `SELECT seq, action_type, changes, actor_id, created_at,
				coalesce((SELECT name FROM data_branches b WHERE source = 'branch:' || b.id), '') FROM record_changes
			WHERE table_id = ? AND record_id = ? ORDER BY seq DESC LIMIT 200`, o.ID, recordID)
		out = slices.DeleteFunc(out, func(c Change) bool { return c.hidden })
		return err
	})
	return
}
