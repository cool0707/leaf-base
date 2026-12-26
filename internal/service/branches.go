package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/cool0707/leaf-base/internal/store"
)

// データブランチ: 本番テーブルを複製せず、変更内容だけを data_changesets に貯める。
// 読み取りでは本番の行に差分を重ねた「合成表」を作り、本番と同じ絞り込み・並べ替えをその上で行う。

const (
	actionCreate = "CREATE"
	actionUpdate = "UPDATE"
	actionDelete = "DELETE"

	statusDraft     = "draft"
	statusInReview  = "in_review"
	statusMerged    = "merged"
	statusDiscarded = "discarded"

	maxBulk = 10000
)

// source はレコードの読み取り元。本番テーブルか、ブランチの合成表のどちらか。
type source struct {
	sql     string
	args    []any
	overlay bool
}

func (s source) with(args ...any) []any { return append(slices.Clone(s.args), args...) }

func (s source) stateCols() string {
	if s.overlay {
		return "_action, _changes"
	}
	return "NULL, NULL"
}

// sources はテーブルごとの読み取り元を決める。ブランチが対象としないテーブルは本番を読む。
type sources func(*Object) source

func mainSource(o *Object) source { return source{sql: o.table()}.withFormulas(o) }

var mainSources sources = mainSource

// overlay は本番にブランチの差分を重ねた合成表。withDeleted なら削除予定の行も含める。
func overlay(o *Object, branchID string, withDeleted bool) source {
	merged, created := "", ""
	for _, f := range o.Fields {
		if f.Type == TypeFormula {
			continue
		}
		path := `'$."` + f.ID + `".new'`
		// 値が NULL への変更と「変更なし」は、キーの有無で見分ける
		merged += ", CASE WHEN json_type(c.changes," + path + ") IS NULL THEN t." + f.col() +
			" ELSE json_extract(c.changes," + path + ") END AS " + f.col()
		created += ", json_extract(c.changes," + path + ")"
	}
	where := ""
	if !withDeleted {
		where = " WHERE c.action_type IS NOT 'DELETE'"
	}
	src := source{overlay: true, args: []any{branchID, branchID}, sql: `(SELECT c.action_type AS _action, c.changes AS _changes,
		t._id AS _id, coalesce(c.version,0) AS _version, t._created_at AS _created_at, t._created_by AS _created_by,
		coalesce(c.updated_at,t._updated_at) AS _updated_at, coalesce(c.updated_by,t._updated_by) AS _updated_by` + merged + `
		FROM ` + o.table() + ` t LEFT JOIN data_changesets c ON c.branch_id = ? AND c.record_id = t._id` + where + `
		UNION ALL SELECT c.action_type, c.changes, c.record_id, c.version, c.created_at, c.created_by, c.updated_at, c.updated_by` + created + `
		FROM data_changesets c WHERE c.branch_id = ? AND c.action_type = 'CREATE')`}
	return src.withFormulas(o)
}

func branchSources(o *Object, branchID string, withDeleted bool) sources {
	return func(x *Object) source {
		if x.ID == o.ID {
			return overlay(o, branchID, withDeleted)
		}
		return mainSource(x)
	}
}

// readSources は閲覧用の読み取り元。branchID が空なら本番。
func readSources(ctx context.Context, tx *sql.Tx, o *Object, branchID string) (sources, error) {
	if branchID == "" {
		return mainSources, nil
	}
	b, err := loadBranch(ctx, tx, o, branchID)
	if err != nil {
		return nil, err
	}
	if !b.isOpen() { // 反映後の本番に古い差分を重ねても意味がない
		return nil, fail(CodeConflict, "ブランチ「%s」は完了しています", b.Name)
	}
	return branchSources(o, branchID, true), nil
}

type Branch struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Status    string  `json:"status"`
	Version   int64   `json:"version"` // 内容か状態が変わるたびに増える
	CreatedBy string  `json:"createdBy"`
	CreatedAt string  `json:"createdAt"`
	ClosedBy  *string `json:"closedBy"`
	ClosedAt  *string `json:"closedAt"`
	Creates   int     `json:"creates"`
	Updates   int     `json:"updates"`
	Deletes   int     `json:"deletes"`

	baseSeq int64
}

func (b Branch) isOpen() bool   { return b.Status == statusDraft || b.Status == statusInReview }
func (b Branch) origin() string { return "branch:" + b.ID }

func queryBranches(ctx context.Context, tx *sql.Tx, tail string, args ...any) ([]Branch, error) {
	return collect(ctx, tx, func(r *sql.Rows) (b Branch, err error) {
		err = r.Scan(&b.ID, &b.Name, &b.Status, &b.Version, &b.CreatedBy, &b.CreatedAt, &b.ClosedBy, &b.ClosedAt, &b.baseSeq,
			&b.Creates, &b.Updates, &b.Deletes)
		return
	}, `SELECT b.id, b.name, b.status, b.version, b.created_by, b.created_at, b.closed_by, b.closed_at, b.base_seq,
		count(*) FILTER (WHERE c.action_type = 'CREATE'), count(*) FILTER (WHERE c.action_type = 'UPDATE'),
		count(*) FILTER (WHERE c.action_type = 'DELETE')
		FROM data_branches b LEFT JOIN data_changesets c ON c.branch_id = b.id `+tail, args...)
}

func loadBranch(ctx context.Context, tx *sql.Tx, o *Object, id string) (Branch, error) {
	bs, err := queryBranches(ctx, tx, "WHERE b.id = ? AND b.target_table = ? GROUP BY b.id", id, o.ID)
	if err != nil {
		return Branch{}, err
	}
	if len(bs) == 0 {
		return Branch{}, notFound("ブランチ")
	}
	return bs[0], nil
}

func openBranches(ctx context.Context, tx *sql.Tx, objectID string) ([]Branch, error) {
	return queryBranches(ctx, tx, "WHERE b.target_table = ? AND b.status IN ('draft','in_review') GROUP BY b.id ORDER BY b.id DESC", objectID)
}

// branchUsing は、フィールド(choice があればその選択肢)を変更に含む未完了ブランチの名前を返す。なければ空。
func branchUsing(ctx context.Context, tx *sql.Tx, o *Object, f Field, choice *Choice) (string, error) {
	open, err := openBranches(ctx, tx, o.ID)
	if err != nil {
		return "", err
	}
	for _, b := range open {
		sets, err := loadChangesets(ctx, tx, b.ID, "")
		if err != nil {
			return "", err
		}
		for _, c := range sets {
			cell, ok := c.changes[f.ID]
			if !ok {
				continue
			}
			// 複数選択は選択肢IDのJSON配列。IDはUUIDなので部分一致で判定できる
			if s, _ := cell.New.(string); choice == nil || strings.Contains(s, choice.ID) {
				return b.Name, nil
			}
		}
	}
	return "", nil
}

func (s *Service) ListBranches(ctx context.Context, a Actor, appID, objectID string) (out []Branch, err error) {
	err = s.readObject(ctx, a, appID, objectID, func(tx *sql.Tx, _ *Schema, o *Object) error {
		out, err = queryBranches(ctx, tx, `WHERE b.target_table = ? GROUP BY b.id
			ORDER BY b.status IN ('merged','discarded'), b.id DESC LIMIT 200`, o.ID)
		return err
	})
	return
}

func maxSeq(ctx context.Context, tx *sql.Tx) (n int64, err error) {
	err = tx.QueryRowContext(ctx, "SELECT coalesce(max(seq),0) FROM record_changes").Scan(&n)
	return
}

func (s *Service) CreateBranch(ctx context.Context, a Actor, appID, objectID, name string) (string, error) {
	id := newID()
	return id, s.writeRecords(ctx, a, ActionBranchWrite, appID, objectID, func(tx *sql.Tx, _ *Schema, o *Object) error {
		if name = strings.TrimSpace(name); name == "" {
			return invalid("ブランチ名を入力してください")
		}
		seq, err := maxSeq(ctx, tx)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO data_branches (id,name,target_table,base_seq,created_by,created_at) VALUES (?,?,?,?,?,?)",
			id, name, o.ID, seq, a.ID, store.Now())
		return err
	})
}

// --- 差分の読み書き ---

type rawCell struct {
	Old any `json:"old"`
	New any `json:"new"`
}

func (c *rawCell) UnmarshalJSON(b []byte) error {
	var v struct{ Old, New any }
	d := json.NewDecoder(strings.NewReader(string(b)))
	d.UseNumber()
	if err := d.Decode(&v); err != nil {
		return err
	}
	for _, p := range []struct {
		dst *any
		v   any
	}{{&c.Old, v.Old}, {&c.New, v.New}} {
		if n, ok := p.v.(json.Number); ok {
			i, err := n.Int64()
			if err != nil {
				return err
			}
			p.v = i
		}
		*p.dst = p.v
	}
	return nil
}

type changeset struct {
	recordID, action string
	author           string // 作成した人。変更なら最後に変更した人
	changes          map[string]rawCell
	baseSeq, version int64
}

// loadChangesets はブランチの差分を読む。recordID が空ならすべて。
func loadChangesets(ctx context.Context, tx *sql.Tx, branchID, recordID string) ([]*changeset, error) {
	return collect(ctx, tx, func(r *sql.Rows) (*changeset, error) {
		c := &changeset{}
		var raw string
		if err := r.Scan(&c.recordID, &c.action, &c.author, &raw, &c.baseSeq, &c.version); err != nil {
			return nil, err
		}
		return c, json.Unmarshal([]byte(raw), &c.changes)
	}, "SELECT record_id, action_type, iif(action_type = 'CREATE', created_by, updated_by), changes, base_seq, version FROM data_changesets WHERE branch_id = ? AND (? = '' OR record_id = ?) ORDER BY id",
		branchID, recordID, recordID)
}

// save は差分を保存する。何も変えない UPDATE になったら差分ごと取り除く。
func (c *changeset) save(ctx context.Context, tx *sql.Tx, a Actor, b Branch) error {
	if c.action == actionUpdate && len(c.changes) == 0 {
		return c.remove(ctx, tx, b)
	}
	raw, err := json.Marshal(c.changes)
	if err != nil {
		return err
	}
	now := store.Now()
	_, err = tx.ExecContext(ctx, `INSERT INTO data_changesets (id,branch_id,record_id,action_type,changes,base_seq,created_by,created_at,updated_by,updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?) ON CONFLICT (branch_id, record_id) DO UPDATE SET action_type = excluded.action_type, changes = excluded.changes,
		base_seq = excluded.base_seq, version = version + 1, updated_by = excluded.updated_by, updated_at = excluded.updated_at`,
		newID(), b.ID, c.recordID, c.action, string(raw), c.baseSeq, a.ID, now, a.ID, now)
	return err
}

func (c *changeset) remove(ctx context.Context, tx *sql.Tx, b Branch) error {
	_, err := tx.ExecContext(ctx, "DELETE FROM data_changesets WHERE branch_id = ? AND record_id = ?", b.ID, c.recordID)
	return err
}

func (f Field) sameRaw(x, y any) bool {
	if f.Type == TypeBoolean {
		return f.decode(x) == f.decode(y) // NULL は false とみなす
	}
	return x == y
}

// set は1つのセルの変更を差分に加える。main は本番の現在値。本番と同じ値に戻したら変更なしとする。
func (c *changeset) set(f Field, main, v any) {
	if f.sameRaw(main, v) {
		delete(c.changes, f.ID)
		return
	}
	cell, ok := c.changes[f.ID]
	if !ok {
		cell.Old = main
	}
	cell.New = v
	c.changes[f.ID] = cell
}

func (b Branch) newChangeset(recordID, action string) *changeset {
	return &changeset{recordID: recordID, action: action, changes: map[string]rawCell{}, baseSeq: b.baseSeq}
}

func touchBranch(ctx context.Context, tx *sql.Tx, id string) error {
	_, err := tx.ExecContext(ctx, "UPDATE data_branches SET version = version + 1 WHERE id = ?", id)
	return err
}

// editBranch は下書きのブランチを編集する。レビュー中は、承認者が見ている内容を変えないため編集できない。
func (s *Service) editBranch(ctx context.Context, a Actor, appID, objectID, branchID string, fn func(*sql.Tx, *Schema, *Object, Branch) error) error {
	return s.writeRecords(ctx, a, ActionBranchWrite, appID, objectID, func(tx *sql.Tx, sc *Schema, o *Object) error {
		b, err := loadBranch(ctx, tx, o, branchID)
		if err != nil {
			return err
		}
		if b.Status != statusDraft {
			return fail(CodeConflict, "編集できるのは下書きのブランチだけです")
		}
		if err := fn(tx, sc, o, b); err != nil {
			return err
		}
		return touchBranch(ctx, tx, b.ID)
	})
}

func (s *Service) CreateBranchRecord(ctx context.Context, a Actor, appID, objectID, branchID string, values map[string]any) (string, error) {
	id := newID()
	return id, s.editBranch(ctx, a, appID, objectID, branchID, func(tx *sql.Tx, sc *Schema, o *Object, b Branch) error {
		enc, err := s.encodeValues(ctx, tx, sc, o, branchSources(o, b.ID, false), a, id, values, true)
		if err != nil {
			return err
		}
		by, _ := stampNow(a)
		auto, err := s.autoValues(ctx, tx, o, id, enc, by, true, false) // 条件を調べるためだけに使う
		if err != nil {
			return err
		}
		if err := o.checkConditions(overlaid(enc, auto), everyField); err != nil {
			return err
		}
		c := b.newChangeset(id, actionCreate)
		for _, f := range o.Fields {
			c.set(f, nil, enc[f.ID])
		}
		return c.save(ctx, tx, a, b)
	})
}

// branchRecord は編集対象の合成後のレコードと差分を読み、版を確かめる。
func branchRecord(ctx context.Context, tx *sql.Tx, o *Object, b Branch, id string, version int64) (Record, *changeset, error) {
	cur, err := getRecord(ctx, tx, o, overlay(o, b.ID, true), id)
	if err != nil {
		return cur, nil, err
	}
	if cur.Version != version {
		return cur, nil, fail(CodeConflict, "他の人がこのレコードを更新しました。最新の内容を確認してください")
	}
	if cur.Action == "" {
		return cur, b.newChangeset(id, actionUpdate), nil
	}
	sets, err := loadChangesets(ctx, tx, b.ID, id)
	if err != nil {
		return cur, nil, err
	}
	return cur, sets[0], nil
}

func (s *Service) UpdateBranchRecord(ctx context.Context, a Actor, appID, objectID, branchID, id string, version int64, values map[string]any) error {
	return s.editBranch(ctx, a, appID, objectID, branchID, func(tx *sql.Tx, sc *Schema, o *Object, b Branch) error {
		cur, c, err := branchRecord(ctx, tx, o, b, id, version)
		if err != nil {
			return err
		}
		if c.action == actionDelete {
			return fail(CodeConflict, "このレコードは削除予定です。編集するには変更を取り消してください")
		}
		enc, err := s.encodeValues(ctx, tx, sc, o, branchSources(o, b.ID, false), a, id, values, false)
		if err != nil {
			return err
		}
		by, _ := stampNow(a)
		auto, err := s.autoValues(ctx, tx, o, id, overlaid(cur.raw, enc), by, c.action == actionCreate, false)
		if err != nil {
			return err
		}
		next := overlaid(enc, auto)
		if err := o.checkConditions(overlaid(cur.raw, next), func(id string) bool {
			f, _ := o.field(id)
			v, ok := next[id]
			return ok && !f.sameRaw(cur.raw[id], v)
		}); err != nil {
			return err
		}
		var main Record // 新規作成の行なら空のまま
		if c.action == actionUpdate {
			if main, err = getRecord(ctx, tx, o, mainSource(o), id); err != nil {
				return err
			}
		}
		for _, f := range o.Fields {
			if v, ok := enc[f.ID]; ok {
				c.set(f, main.raw[f.ID], v)
			}
		}
		return c.save(ctx, tx, a, b)
	})
}

func (s *Service) DeleteBranchRecord(ctx context.Context, a Actor, appID, objectID, branchID, id string, version int64) error {
	return s.editBranch(ctx, a, appID, objectID, branchID, func(tx *sql.Tx, sc *Schema, o *Object, b Branch) error {
		_, c, err := branchRecord(ctx, tx, o, b, id, version)
		if err != nil {
			return err
		}
		if err := checkUnreferenced(ctx, tx, sc, o, branchSources(o, b.ID, false), id); err != nil {
			return err
		}
		if c.action == actionCreate { // ブランチ内で作った行は、なかったことにする
			return c.remove(ctx, tx, b)
		}
		c.action, c.changes = actionDelete, map[string]rawCell{}
		return c.save(ctx, tx, a, b)
	})
}

// RevertBranchRecord はレコードへの変更を取り消し、本番の内容に戻す。
func (s *Service) RevertBranchRecord(ctx context.Context, a Actor, appID, objectID, branchID, id string) error {
	return s.editBranch(ctx, a, appID, objectID, branchID, func(tx *sql.Tx, _ *Schema, o *Object, b Branch) error {
		sets, err := loadChangesets(ctx, tx, b.ID, id)
		if err != nil {
			return err
		}
		for _, c := range sets {
			for id := range c.changes {
				if f, _ := o.field(id); c.action == actionUpdate && (f.hidden || f.ReadOnly) {
					return fail(CodeForbidden, "編集する権限のない項目の変更が含まれているため、取り消せません")
				}
			}
		}
		return (&changeset{recordID: id}).remove(ctx, tx, b)
	})
}

type BulkEdit struct {
	Filters []Filter `json:"filters"`
	Search  string   `json:"search"`
	FieldID string   `json:"fieldId"`
	Op      string   `json:"op"` // set: 値を入れる, add: 加算, percent: 割合で増減
	Value   any      `json:"value"`
}

// BulkEditBranch は条件に合うレコードの1項目をまとめて変更し、値が変わった件数を返す。
func (s *Service) BulkEditBranch(ctx context.Context, a Actor, appID, objectID, branchID string, in BulkEdit) (changed int, err error) {
	err = s.editBranch(ctx, a, appID, objectID, branchID, func(tx *sql.Tx, sc *Schema, o *Object, b Branch) error {
		f, ok := o.field(in.FieldID)
		if !ok || f.hidden {
			return notFound("フィールド")
		}
		if f.ReadOnly {
			return fail(CodeForbidden, "この項目を編集する権限がありません")
		}
		if f.Unique {
			return invalid("重複禁止の項目は一括で変更できません")
		}
		if f.Type == TypeFormula {
			return invalid("数式の項目は変更できません")
		}
		if f.Options.Auto != nil {
			return invalid("自動で値が入る項目は変更できません")
		}
		rules, err := o.conditions()
		if err != nil {
			return err
		}
		shown := o.visible()
		srcOf := branchSources(o, b.ID, false)
		next, err := s.bulkFunc(ctx, tx, sc, o, srcOf, a, f, in)
		if err != nil {
			return err
		}
		lk, err := s.lookup(ctx, sc.visible(), srcOf)
		if err != nil {
			return err
		}
		where, args, err := lk.where(shown, a, in.Filters, in.Search)
		if err != nil {
			return err
		}
		targets, err := selectRecords(ctx, tx, o, srcOf(o), "WHERE "+where+" LIMIT ?", append(args, maxBulk+1)...)
		if err != nil {
			return err
		}
		if len(targets) > maxBulk {
			return invalid("対象が%d件を超えています。条件を絞って分けて実行してください", maxBulk)
		}
		sets, err := loadChangesets(ctx, tx, b.ID, "")
		if err != nil {
			return err
		}
		byID := map[string]*changeset{}
		ids := []string{}
		for _, c := range sets {
			byID[c.recordID] = c
			ids = append(ids, c.recordID)
		}
		main, err := recordsByID(ctx, tx, o, ids)
		if err != nil {
			return err
		}
		for _, r := range targets {
			r.Title = shown.titleOf(r.raw)
			v, err := next(r.raw[f.ID])
			if err != nil {
				return invalid("「%s」: %s", r.Title, err.Error())
			}
			if f.sameRaw(r.raw[f.ID], v) {
				continue
			}
			if why := f.violation(v); why != "" {
				return invalid("「%s」: %s", r.Title, why)
			}
			for id, why := range rules.check(overlaid(r.raw, map[string]any{f.ID: v}), func(id string) bool { return id == f.ID }) {
				if x, _ := o.field(id); x.hidden {
					return invalid("「%s」: 閲覧権限のない項目の入力規則に合いません", r.Title)
				}
				return invalid("「%s」の「%s」: %s", r.Title, o.label(id), why)
			}
			c := byID[r.ID]
			mainValue := r.raw[f.ID]
			if c == nil {
				c = b.newChangeset(r.ID, actionUpdate)
			} else {
				mainValue = main[r.ID].raw[f.ID]
			}
			c.set(f, mainValue, v)
			if err := c.save(ctx, tx, a, b); err != nil {
				return err
			}
			changed++
		}
		return nil
	})
	return
}

func recordsByID(ctx context.Context, tx *sql.Tx, o *Object, ids []string) (map[string]Record, error) {
	b, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rs, err := selectRecords(ctx, tx, o, mainSource(o), "WHERE _id IN (SELECT value FROM json_each(?))", string(b))
	out := make(map[string]Record, len(rs))
	for _, r := range rs {
		out[r.ID] = r
	}
	return out, err
}

// bulkFunc は現在値から新しい値を求める関数を返す。空の値は加算・割合の対象にしない。
func (s *Service) bulkFunc(ctx context.Context, tx *sql.Tx, sc *Schema, o *Object, srcOf sources, a Actor, f Field, in BulkEdit) (func(any) (any, error), error) {
	if in.Op == "set" {
		enc, err := s.encodeValues(ctx, tx, sc, o, srcOf, a, "", map[string]any{f.ID: in.Value}, false)
		return func(any) (any, error) { return enc[f.ID], nil }, err
	}
	if f.Type != TypeInteger && f.Type != TypeDecimal {
		return nil, invalid("数値以外の項目は計算できません")
	}
	const percentScale = 4
	operand := f
	switch in.Op {
	case "add":
	case "percent":
		operand = Field{Type: TypeDecimal, Options: FieldOptions{Scale: percentScale}}
	default:
		return nil, invalid("不明な操作です")
	}
	enc, err := operand.encode(in.Value)
	if err != nil {
		return nil, invalid("変更する値が正しくありません: %s", err.Error())
	}
	n, ok := enc.(int64)
	if !ok {
		return nil, invalid("変更する値を入力してください")
	}
	return func(v any) (any, error) {
		cur, ok := v.(int64)
		if !ok {
			return v, nil
		}
		out := big.NewInt(cur)
		if in.Op == "add" {
			out.Add(out, big.NewInt(n))
		} else { // cur * (100 + n) / 100 を、項目の桁数で四捨五入(0から遠い方へ)する
			unit := big.NewInt(100 * 10000)
			out.Mul(out, new(big.Int).Add(unit, big.NewInt(n)))
			half := big.NewInt(unit.Int64() / 2)
			if out.Sign() < 0 {
				half.Neg(half)
			}
			out.Quo(out.Add(out, half), unit)
		}
		if !out.IsInt64() || (f.Type == TypeInteger && (out.Int64() > maxSafeInteger || out.Int64() < -maxSafeInteger)) {
			return nil, errValue("計算結果が大きすぎます")
		}
		return out.Int64(), nil
	}, nil
}

// --- 差分の比較(3-way) ---

type DiffCell struct {
	FieldID  string `json:"fieldId"`
	Base     any    `json:"base"`   // 基準時点の本番の値
	Main     any    `json:"main"`   // 現在の本番の値
	Branch   any    `json:"branch"` // ブランチの値
	Conflict bool   `json:"conflict,omitempty"`
	Problem  string `json:"problem,omitempty"` // このままでは本番に入れられない理由
}

const (
	conflictCells   = "cells"   // 同じセルを両方が別の値に変えた
	conflictDeleted = "deleted" // ブランチで更新したレコードが本番で削除された
	conflictChanged = "changed" // ブランチで削除したレコードが本番で更新された
)

type DiffEntry struct {
	RecordID string     `json:"recordId"`
	Title    string     `json:"title"`
	Action   string     `json:"action"`
	Conflict string     `json:"conflict,omitempty"`
	Problem  string     `json:"problem,omitempty"`
	Cells    []DiffCell `json:"cells"`
	Hidden   bool       `json:"hidden,omitempty"` // 見る権限のない項目の変更も含む
	Locked   bool       `json:"locked,omitempty"` // 権限のない項目が競合していて、解消できない

	set  *changeset
	main *Record
	auto map[string]any // 反映するときに自動で入れる値
}

func (e *DiffEntry) hasProblem() bool {
	return e.Problem != "" || slices.ContainsFunc(e.Cells, func(c DiffCell) bool { return c.Problem != "" })
}

type Diff struct {
	Branch    Branch            `json:"branch"`
	Seq       int64             `json:"seq"` // この比較が見ている本番の変更ログの位置
	Total     int               `json:"total"`
	Conflicts int               `json:"conflicts"`
	Problems  int               `json:"problems"`
	Hidden    int               `json:"hidden"` // 見る権限のない項目の変更を含む件数。あれば承認できない
	Entries   []*DiffEntry      `json:"entries"`
	Refs      map[string]string `json:"refs"`

	at   time.Time
	auto *autoRun
}

// redact は、見る権限のない内容を比較の結果から取り除く。o は印の付いた元の定義。
func (d *Diff) redact(o *Object) {
	shown := o.visible()
	for _, e := range d.Entries {
		for id := range e.set.changes {
			f, _ := o.field(id)
			e.Hidden = e.Hidden || f.hidden && f.Options.Auto == nil // 自動で入る値は、人の判断を必要としない
		}
		why := ""
		e.Cells = slices.DeleteFunc(e.Cells, func(c DiffCell) bool {
			f, _ := o.field(c.FieldID)
			if c.Conflict && (f.hidden || f.ReadOnly && d.Branch.Status == statusDraft) {
				e.Locked, why = true, "編集する権限のない項目が競合しているため、解消できません"
			}
			if f.hidden && c.Problem != "" && why == "" {
				why = "閲覧権限のない項目に、反映できない理由があります"
			}
			return f.hidden
		})
		if e.Problem == "" {
			e.Problem = why
		}
		if e.Hidden {
			d.Hidden++
		}
		e.Title = e.titleIn(shown)
	}
}

// titleIn はレコードの見出し。ブランチで見出しを変えていれば、変えた後のもの。
func (e *DiffEntry) titleIn(o *Object) string {
	f, _ := o.titleField()
	if cell, ok := e.set.changes[f.ID]; ok && e.Action != actionDelete {
		title, _ := cell.New.(string)
		return title
	}
	if e.main == nil {
		return ""
	}
	return o.titleOf(e.main.raw)
}

func jsonOf(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// mainHistory は、基準時点より後に本番で変わったセルの「基準時点での値」を求める。
type mainHistory map[string][]struct {
	seq     int64
	changes map[string]struct{ Old json.RawMessage }
}

func loadMainHistory(ctx context.Context, tx *sql.Tx, o *Object, b Branch, former formerFields) (mainHistory, error) {
	h := mainHistory{}
	_, err := collect(ctx, tx, func(r *sql.Rows) (struct{}, error) {
		var id, raw string
		var e struct {
			seq     int64
			changes map[string]struct{ Old json.RawMessage }
		}
		err := r.Scan(&id, &e.seq, &raw)
		if err == nil {
			err = json.Unmarshal([]byte(raw), &e.changes)
		}
		for f := range e.changes {
			// 型を変える前のログとは値を比べられない。使用中の項目の型は変えられないので、
			// ブランチでの編集は必ず型の変更より後であり、それより前の変更は編集した人が見ている
			if _, ok := former.at(f, e.seq); ok {
				delete(e.changes, f)
			}
		}
		h[id] = append(h[id], e)
		return struct{}{}, err
	}, `SELECT record_id, seq, changes FROM record_changes WHERE table_id = ? AND seq > ?
		AND record_id IN (SELECT record_id FROM data_changesets WHERE branch_id = ?) ORDER BY seq`, o.ID, b.baseSeq, b.ID)
	return h, err
}

// base は基準時点の値を返す。その後変わっていなければ現在値 now がそのまま基準時点の値になる。
func (h mainHistory) base(recordID, fieldID string, since int64, now any) any {
	for _, e := range h[recordID] {
		if c, ok := e.changes[fieldID]; ok && e.seq > since {
			if c.Old == nil {
				return nil
			}
			return c.Old
		}
	}
	return now
}

func (s *Service) computeDiff(ctx context.Context, tx *sql.Tx, sc *Schema, o *Object, b Branch) (*Diff, error) {
	d := &Diff{Branch: b, Entries: []*DiffEntry{}, at: time.Now()}
	sets, err := loadChangesets(ctx, tx, b.ID, "")
	if err != nil {
		return nil, err
	}
	if d.Seq, err = maxSeq(ctx, tx); err != nil {
		return nil, err
	}
	ids := []string{}
	for _, c := range sets {
		ids = append(ids, c.recordID)
	}
	main, err := recordsByID(ctx, tx, o, ids)
	if err != nil {
		return nil, err
	}
	former, err := loadFormerFields(ctx, tx)
	if err != nil {
		return nil, err
	}
	history, err := loadMainHistory(ctx, tx, o, b, former)
	if err != nil {
		return nil, err
	}
	for _, c := range sets {
		e := &DiffEntry{RecordID: c.recordID, Action: c.action, Cells: []DiffCell{}, set: c}
		if m, ok := main[c.recordID]; ok {
			e.main = &m
		}
		for _, f := range o.Fields {
			var now any
			if e.main != nil {
				now = e.main.Values[f.ID]
			}
			cell, touched := c.changes[f.ID]
			switch {
			case !b.isOpen(): // 完了したブランチは、記録した変更前後の値をそのまま見せる
				if touched {
					show := f.decode
					if was, ok := former.before(f.ID, *b.ClosedAt); ok {
						show = was.former
					}
					old := show(cell.Old)
					e.Cells = append(e.Cells, DiffCell{FieldID: f.ID, Base: old, Main: old, Branch: show(cell.New)})
				}
			case c.action == actionDelete:
				if e.main == nil {
					continue
				}
				if base := history.base(c.recordID, f.ID, c.baseSeq, now); jsonOf(base) != jsonOf(now) {
					e.Conflict = conflictChanged
					e.Cells = append(e.Cells, DiffCell{FieldID: f.ID, Base: base, Main: now})
				}
			case touched && c.action == actionUpdate && e.main == nil:
				e.Conflict = conflictDeleted
				old := f.decode(cell.Old)
				e.Cells = append(e.Cells, DiffCell{FieldID: f.ID, Base: old, Branch: f.decode(cell.New)})
			case touched:
				dc := DiffCell{FieldID: f.ID, Main: now, Branch: f.decode(cell.New)}
				if e.main != nil {
					dc.Base = history.base(c.recordID, f.ID, c.baseSeq, now)
					dc.Conflict = jsonOf(dc.Base) != jsonOf(now) && !f.sameRaw(e.main.raw[f.ID], cell.New)
				}
				if dc.Conflict {
					e.Conflict = conflictCells
				}
				e.Cells = append(e.Cells, dc)
			}
		}
		e.Title = e.titleIn(o)
		d.Entries = append(d.Entries, e)
	}
	if b.isOpen() {
		if d.auto, err = s.newAutoRun(ctx, tx, o); err != nil {
			return nil, err
		}
		if err := d.validate(ctx, tx, sc, o); err != nil {
			return nil, err
		}
	}
	d.Total = len(d.Entries)
	for _, e := range d.Entries {
		if e.Conflict != "" {
			d.Conflicts++
		}
		if e.hasProblem() {
			d.Problems++
		}
	}
	return d, nil
}

// validate は、ブランチの作成後に本番の定義や他のレコードが変わって入れられなくなった変更を見つける。自動で入れる値もここで決める。
func (d *Diff) validate(ctx context.Context, tx *sql.Tx, sc *Schema, o *Object) error {
	b, entries := d.Branch, d.Entries
	mark := func(e *DiffEntry, f Field, why string) {
		i := slices.IndexFunc(e.Cells, func(c DiffCell) bool { return c.FieldID == f.ID })
		if i < 0 {
			c := DiffCell{FieldID: f.ID}
			if e.main != nil { // ブランチでは変えていない項目
				v := e.main.Values[f.ID]
				c = DiffCell{FieldID: f.ID, Base: v, Main: v, Branch: v}
			}
			e.Cells = append(e.Cells, c)
			i = len(e.Cells) - 1
		}
		e.Cells[i].Problem = why
	}
	rules, err := o.conditions()
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Action == actionDelete || e.Conflict == conflictDeleted {
			continue
		}
		raw := map[string]any{}
		if e.main != nil {
			raw = maps.Clone(e.main.raw)
		}
		changed := map[string]bool{}
		for id, c := range e.set.changes {
			f, ok := o.field(id)
			changed[id] = ok && !f.sameRaw(raw[id], c.New)
			raw[id] = c.New
			if ok {
				if why := f.violation(c.New); why != "" {
					mark(e, f, why)
				}
			}
		}
		if e.Action == actionCreate || slices.Contains(slices.Collect(maps.Values(changed)), true) {
			var bad map[string]string
			if e.auto, bad, err = d.auto.forSave(e.RecordID, raw, stamp{d.at, e.set.author}, e.Action == actionCreate); err != nil {
				return err
			}
			for id, why := range bad {
				f, _ := o.field(id)
				mark(e, f, why)
			}
		}
		touched := func(id string) bool {
			_, set := e.set.changes[id]
			v, auto := e.auto[id]
			f, _ := o.field(id)
			return set || auto && !f.sameRaw(raw[id], v)
		}
		for id, why := range rules.check(overlaid(raw, e.auto), touched) {
			f, _ := o.field(id)
			mark(e, f, why)
		}
	}
	srcOf := branchSources(o, b.ID, false)
	src := srcOf(o)
	for _, f := range o.Fields {
		touched := map[any][]*DiffEntry{} // 新しい値 -> 変更
		for _, e := range entries {
			if e.Action == actionDelete || e.Conflict == conflictDeleted {
				continue
			}
			cell, ok := e.set.changes[f.ID]
			if f.Required && f.Type != TypeBoolean && cell.New == nil && (ok || e.Action == actionCreate) {
				mark(e, f, "必須項目です")
			}
			if cell.New != nil {
				touched[cell.New] = append(touched[cell.New], e)
			}
		}
		if len(touched) == 0 {
			continue
		}
		if f.Unique {
			dups, err := collect(ctx, tx, func(r *sql.Rows) (v any, err error) { err = r.Scan(&v); return },
				"SELECT "+f.col()+" FROM "+src.sql+" WHERE "+f.col()+" IS NOT NULL GROUP BY 1 HAVING count(*) > 1", src.args...)
			if err != nil {
				return err
			}
			for _, v := range dups {
				for _, e := range touched[v] {
					mark(e, f, "同じ値のレコードがあります")
				}
			}
		}
		if f.Type == TypeRelation {
			target, err := sc.object(f.Options.TargetObjectID)
			if err != nil {
				return err
			}
			ids := []string{}
			for v := range touched {
				ids = append(ids, v.(string))
			}
			tsrc := srcOf(target)
			found, err := stringList(ctx, tx, "SELECT _id FROM "+tsrc.sql+" WHERE _id IN (SELECT value FROM json_each(?))", tsrc.with(jsonOf(ids))...)
			if err != nil {
				return err
			}
			for _, id := range found {
				delete(touched, id)
			}
			for _, es := range touched {
				for _, e := range es {
					mark(e, f, "参照先のレコードが見つかりません")
				}
			}
		}
	}
	// 削除するレコードが、残るレコードから参照されていないか
	deleted := map[string]*DiffEntry{}
	ids := []string{}
	for _, e := range entries {
		if e.Action == actionDelete {
			deleted[e.RecordID] = e
			ids = append(ids, e.RecordID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	for _, other := range sc.Objects {
		for _, f := range other.Fields {
			if f.Options.TargetObjectID != o.ID {
				continue
			}
			osrc := srcOf(other)
			used, err := stringList(ctx, tx, "SELECT DISTINCT "+f.col()+" FROM "+osrc.sql+" WHERE "+f.col()+" IN (SELECT value FROM json_each(?))", osrc.with(jsonOf(ids))...)
			if err != nil {
				return err
			}
			for _, id := range used {
				deleted[id].Problem = other.publicName() + "のレコードから参照されています"
			}
		}
	}
	return nil
}

// BranchDiff は変更の一覧を返す。競合と問題のある変更を先に並べる。
func (s *Service) BranchDiff(ctx context.Context, a Actor, appID, objectID, branchID string, limit, offset int) (d *Diff, err error) {
	if limit < 1 || limit > maxPageSize {
		limit = 100
	}
	err = s.readFull(ctx, a, appID, objectID, func(tx *sql.Tx, sc *Schema, o *Object) error {
		b, err := loadBranch(ctx, tx, o, branchID)
		if err != nil {
			return err
		}
		// 件数や競合は、見えない項目も含めて数える。そうしないと、反映できない理由が分からなくなる
		if d, err = s.computeDiff(ctx, tx, sc, o, b); err != nil {
			return err
		}
		d.redact(o)
		sc, o = sc.visible(), o.visible()
		rank := func(e *DiffEntry) int {
			switch {
			case e.Conflict != "":
				return 0
			case e.hasProblem():
				return 1
			}
			return 2
		}
		slices.SortStableFunc(d.Entries, func(x, y *DiffEntry) int { return rank(x) - rank(y) })
		from := min(max(offset, 0), len(d.Entries))
		d.Entries = d.Entries[from:min(from+limit, len(d.Entries))]
		srcOf := mainSources
		if b.isOpen() {
			srcOf = branchSources(o, b.ID, true)
		}
		d.Refs, err = loadRefTitles(ctx, tx, sc, o, srcOf, func(f Field) (ids []string) {
			for _, e := range d.Entries {
				for _, c := range e.Cells {
					if c.FieldID != f.ID {
						continue
					}
					for _, v := range []any{c.Base, c.Main, c.Branch} {
						var id string
						if json.Unmarshal([]byte(jsonOf(v)), &id) == nil && id != "" {
							ids = append(ids, id)
						}
					}
				}
			}
			return
		})
		return err
	})
	return
}

type Resolution struct {
	RecordID string `json:"recordId"`
	// 競合の種類が cells ならフィールドID、それ以外は "" に対して "main" か "branch"
	Take map[string]string `json:"take"`
}

// ResolveBranch は競合の解消方法を記録する。seq は利用者が見た比較の位置で、その後に本番が変われば再び競合になる。
func (s *Service) ResolveBranch(ctx context.Context, a Actor, appID, objectID, branchID string, seq int64, in []Resolution) error {
	return s.writeRecords(ctx, a, ActionRecordRead, appID, objectID, func(tx *sql.Tx, sc *Schema, o *Object) error {
		b, err := loadBranch(ctx, tx, o, branchID)
		if err != nil {
			return err
		}
		need := map[string]string{statusDraft: ActionBranchWrite, statusInReview: ActionBranchMerge}[b.Status]
		if need == "" {
			return fail(CodeConflict, "ブランチ「%s」は完了しています", b.Name)
		}
		if err := a.requireIn(need, appID, o.ID); err != nil {
			return err
		}
		d, err := s.computeDiff(ctx, tx, sc, o, b)
		if err != nil {
			return err
		}
		d.redact(o)
		if seq > d.Seq {
			return invalid("比較の位置が正しくありません")
		}
		for _, r := range in {
			i := slices.IndexFunc(d.Entries, func(e *DiffEntry) bool { return e.RecordID == r.RecordID })
			if i < 0 || d.Entries[i].Conflict == "" {
				continue // 既に解消されている
			}
			e := d.Entries[i]
			if e.Locked {
				return fail(CodeForbidden, "「%s」で、編集する権限のない項目が競合しています。編集できる人が解消してください", e.Title)
			}
			if seq < e.set.baseSeq {
				return fail(CodeConflict, "本番の内容が変わっています。再読み込みしてください")
			}
			pick := func(key string) (string, error) {
				if t := r.Take[key]; t == "main" || t == "branch" {
					return t, nil
				}
				return "", fail(CodeConflict, "「%s」に未選択の競合があります。再読み込みして選び直してください", e.Title)
			}
			if e.Conflict != conflictCells {
				take, err := pick("")
				if err != nil {
					return err
				}
				if take == "main" {
					if err := e.set.remove(ctx, tx, b); err != nil {
						return err
					}
					continue
				}
				if e.Conflict == conflictDeleted {
					return invalid("本番で削除されたレコードは更新できません。変更を取り下げてください")
				}
			}
			for _, c := range e.Cells {
				if !c.Conflict {
					continue
				}
				take, err := pick(c.FieldID)
				if err != nil {
					return err
				}
				if take == "main" {
					delete(e.set.changes, c.FieldID)
				}
			}
			e.set.baseSeq = seq
			if err := e.set.save(ctx, tx, a, b); err != nil {
				return err
			}
		}
		return touchBranch(ctx, tx, b.ID)
	})
}

func branchLink(appID string, o *Object, b Branch) string {
	return "#/apps/" + appID + "/" + o.ID + "~" + b.ID + "/review"
}

func checkVersion(b Branch, version int64) error {
	if b.Version != version {
		return fail(CodeConflict, "ブランチの内容が変わっています。再読み込みして確認してください")
	}
	return nil
}

// SetBranchStatus はレビュー依頼・差し戻し・破棄を行う。本番反映は MergeBranch で行う。
func (s *Service) SetBranchStatus(ctx context.Context, a Actor, appID, objectID, branchID, status string, version int64) error {
	return s.writeRecords(ctx, a, ActionRecordRead, appID, objectID, func(tx *sql.Tx, _ *Schema, o *Object) error {
		b, err := loadBranch(ctx, tx, o, branchID)
		if err != nil {
			return err
		}
		if err := checkVersion(b, version); err != nil {
			return err
		}
		canMerge := a.canIn(ActionBranchMerge, appID, o.ID)
		note := eventPayload{ActorID: a.ID, ObjectID: o.ID, Body: o.Label + " " + b.Name, LinkURL: branchLink(appID, o, b)}
		event := ""
		switch {
		case status == statusInReview && b.Status == statusDraft:
			if err := a.requireIn(ActionBranchWrite, appID, o.ID); err != nil {
				return err
			}
			if b.Creates+b.Updates+b.Deletes == 0 {
				return invalid("変更がないため、レビューを依頼できません")
			}
			event, note.ApproversOf, note.Title = eventBranchSubmitted, appID, a.Name+"さんがレビューを依頼しました"
		case status == statusDraft && b.Status == statusInReview:
			if !canMerge {
				if err := a.requireIn(ActionBranchWrite, appID, o.ID); err != nil {
					return err
				}
			}
			if b.CreatedBy != a.ID {
				event, note.RecipientID, note.Title = eventBranchReturned, b.CreatedBy, a.Name+"さんがブランチを下書きに戻しました"
			}
		case status == statusDiscarded && b.isOpen():
			if !canMerge && (b.CreatedBy != a.ID || !a.canIn(ActionBranchWrite, appID, o.ID)) {
				return fail(CodeForbidden, "破棄できるのは作成者と承認者だけです")
			}
			return closeBranch(ctx, tx, a, b, status)
		default:
			return fail(CodeConflict, "この状態には変更できません")
		}
		if _, err := tx.ExecContext(ctx, "UPDATE data_branches SET status = ?, version = version + 1 WHERE id = ?", status, b.ID); err != nil {
			return err
		}
		if event == "" {
			return nil
		}
		return enqueue(ctx, tx, event, note)
	})
}

func closeBranch(ctx context.Context, tx *sql.Tx, a Actor, b Branch, status string) error {
	_, err := tx.ExecContext(ctx, "UPDATE data_branches SET status = ?, version = version + 1, closed_by = ?, closed_at = ? WHERE id = ?",
		status, a.ID, store.Now(), b.ID)
	return err
}

// MergeBranch はレビュー中のブランチを本番へ反映する。version は承認者が確認した版。
// 競合検知・検証・反映・変更ログを同じトランザクションで行い、1件でも問題があれば何も反映しない。
func (s *Service) MergeBranch(ctx context.Context, a Actor, appID, objectID, branchID string, version int64) error {
	return s.writeRecords(ctx, a, ActionBranchMerge, appID, objectID, func(tx *sql.Tx, sc *Schema, o *Object) error {
		b, err := loadBranch(ctx, tx, o, branchID)
		if err != nil {
			return err
		}
		if b.Status != statusInReview {
			return fail(CodeConflict, "反映できるのはレビュー中のブランチだけです")
		}
		if err := checkVersion(b, version); err != nil {
			return err
		}
		d, err := s.computeDiff(ctx, tx, sc, o, b)
		if err != nil {
			return err
		}
		if d.Conflicts > 0 {
			return fail(CodeConflict, "%d件の競合があります。解消してから反映してください", d.Conflicts)
		}
		if d.Problems > 0 {
			return fail(CodeConflict, "本番に反映できない変更が%d件あります。内容を確認してください", d.Problems)
		}
		if d.redact(o); d.Hidden > 0 {
			return fail(CodeForbidden, "閲覧権限のない項目の変更が%d件に含まれているため、反映できません。すべての項目を見られる人が反映してください", d.Hidden)
		}
		if err := applyDiff(ctx, tx, a, o, d); err != nil {
			return err
		}
		if err := s.enqueueMerged(ctx, tx, a, appID, o, b, d.Entries); err != nil {
			return err
		}
		return closeBranch(ctx, tx, a, b, statusMerged)
	})
}

func applyDiff(ctx context.Context, tx *sql.Tx, a Actor, o *Object, d *Diff) error {
	b, entries := d.Branch, d.Entries
	// 同じブランチ内のレコード同士の参照を、反映する順序に関係なく扱えるようにする
	if _, err := tx.ExecContext(ctx, "PRAGMA defer_foreign_keys = ON"); err != nil {
		return err
	}
	for _, f := range o.Fields { // 重複禁止の値を入れ替える変更が途中で制約に触れないよう、先に空ける
		if !f.Unique {
			continue
		}
		ids := []string{}
		for _, e := range entries {
			if _, ok := e.set.changes[f.ID]; ok && e.Action == actionUpdate {
				ids = append(ids, e.RecordID)
			}
		}
		if _, err := tx.ExecContext(ctx, "UPDATE "+o.table()+" SET "+f.col()+" = NULL WHERE _id IN (SELECT value FROM json_each(?))", jsonOf(ids)); err != nil {
			return err
		}
	}
	now := store.Time(d.at)
	for _, action := range []string{actionDelete, actionUpdate, actionCreate} {
		for _, e := range entries {
			if e.Action != action || (action == actionDelete && e.main == nil) { // 本番でも削除済み
				continue
			}
			log := map[string]cellChange{}
			var cols []string
			var args []any
			for _, f := range o.Fields {
				if f.Type == TypeFormula {
					continue
				}
				var old any
				if e.main != nil {
					old = e.main.raw[f.ID]
				}
				if action == actionDelete {
					if old != nil {
						log[f.ID] = cellChange{f.decode(old), nil}
						e.set.changes[f.ID] = rawCell{old, nil}
					}
					continue
				}
				cell, ok := e.set.changes[f.ID]
				if v, auto := e.auto[f.ID]; auto {
					cell.New, ok = v, !f.sameRaw(old, v)
				}
				if !ok {
					continue
				}
				cols, args = append(cols, f.col()), append(args, cell.New)
				if !f.sameRaw(old, cell.New) {
					log[f.ID] = cellChange{f.decode(old), f.decode(cell.New)}
				}
				e.set.changes[f.ID] = rawCell{old, cell.New} // 反映した時点の変更前の値を残す
			}
			var err error
			switch action {
			case actionDelete:
				_, err = tx.ExecContext(ctx, "DELETE FROM "+o.table()+" WHERE _id = ?", e.RecordID)
			case actionUpdate:
				_, err = tx.ExecContext(ctx, "UPDATE "+o.table()+" SET "+strings.Join(cols, " = ?, ")+
					" = ?, _version = _version + 1, _updated_at = ?, _updated_by = ? WHERE _id = ?", append(args, now, a.ID, e.RecordID)...)
			case actionCreate:
				cols = append(cols, "_id", "_version", "_created_at", "_created_by", "_updated_at", "_updated_by")
				_, err = tx.ExecContext(ctx, "INSERT INTO "+o.table()+" ("+strings.Join(cols, ",")+") VALUES (?"+strings.Repeat(",?", len(cols)-1)+")",
					append(args, e.RecordID, 1, now, a.ID, now, a.ID)...)
			}
			if err != nil {
				return fmt.Errorf("merge %s %s: %w", action, e.RecordID, err)
			}
			if len(log) > 0 || action != actionUpdate {
				if err := logChange(ctx, tx, a, o, e.RecordID, action, b.origin(), log); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, "UPDATE data_changesets SET changes = ? WHERE branch_id = ? AND record_id = ?", jsonOf(e.set.changes), b.ID, e.RecordID); err != nil {
				return err
			}
		}
	}
	return d.auto.save()
}

// enqueueMerged は反映の通知を登録する。担当者への通知は、一括変更で大量に届かないよう1人1項目につき1通にまとめる。
func (s *Service) enqueueMerged(ctx context.Context, tx *sql.Tx, a Actor, appID string, o *Object, b Branch, entries []*DiffEntry) error {
	for _, f := range o.Fields {
		if f.Type != TypeUser || !f.Options.Notify {
			continue
		}
		counts := map[string]int{}
		for _, e := range entries {
			cell, ok := e.set.changes[f.ID]
			if to, _ := cell.New.(string); ok && to != "" && to != a.ID && cell.Old != cell.New {
				counts[to]++
			}
		}
		for to, n := range counts {
			seen, err := s.seenBy(ctx, to, appID, o)
			if err != nil {
				return err
			}
			if seen == nil {
				continue
			}
			if _, ok := seen.field(f.ID); !ok {
				continue
			}
			if err := enqueue(ctx, tx, eventRecordAssigned, eventPayload{RecipientID: to,
				Title: fmt.Sprintf("%d件のレコードであなたが「%s」に設定されました", n, f.Label),
				Body:  o.Label + " " + b.Name, LinkURL: branchLink(appID, o, b)}); err != nil {
				return err
			}
		}
	}
	if b.CreatedBy == a.ID {
		return nil
	}
	return enqueue(ctx, tx, eventBranchMerged, eventPayload{RecipientID: b.CreatedBy,
		Title: a.Name + "さんがブランチを本番に反映しました", Body: o.Label + " " + b.Name, LinkURL: branchLink(appID, o, b)})
}
