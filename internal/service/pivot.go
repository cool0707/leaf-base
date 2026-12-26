package service

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cool0707/leaf-base/internal/store"
)

// PivotAxis は行や列の見出しにする項目。
type PivotAxis struct {
	Field string `json:"field"`
	Unit  string `json:"unit,omitempty"` // 日付・日時をまとめる単位
	Step  string `json:"step,omitempty"` // 数値をまとめる幅
}

type PivotValue struct {
	Field string `json:"field,omitempty"` // count では省略でき、レコードの件数になる
	Fn    string `json:"fn"`              // count, distinct, sum, avg, min, max
}

type PivotConfig struct {
	Rows    []PivotAxis  `json:"rows"`
	Columns []PivotAxis  `json:"columns"`
	Values  []PivotValue `json:"values"`
	Show    string       `json:"show,omitempty"`  // 値の見せ方。空ならそのまま、row, column, total は合計に対する割合
	Order   string       `json:"order,omitempty"` // 見出しの並び。空なら見出し順、asc, desc は最初の値の順
	Heat    bool         `json:"heat,omitempty"`  // 値の大きさで色を付ける
}

const (
	maxPivotAxes   = 4
	maxPivotValues = 8
	maxPivotGroups = 50000
	maxPivotRows   = 5000
	maxPivotCols   = 500
	sumSplit       = 1000000 // SQLite の sum() が桁あふれしないよう、上位と下位に分けて足す
)

var (
	periodUnits = map[string]string{"year": "年", "fiscal": "年度", "quarter": "四半期", "month": "月", "week": "週", "day": "日"}
	pivotFns    = map[string]string{"count": "件数", "distinct": "種類の数", "sum": "合計", "avg": "平均", "min": "最小", "max": "最大"}
	pivotShows  = map[string]string{"": "", "row": "行の割合", "column": "列の割合", "total": "全体の割合"}
	pivotOrders = map[string]string{"": "", "asc": "値の小さい順", "desc": "値の大きい順"}
)

func init() {
	store.RegisterFunction("leaf_period", func(args []driver.Value) (driver.Value, error) {
		unit, _ := args[0].(string)
		s, ok := args[1].(string)
		if !ok {
			return nil, nil
		}
		t, err := time.Parse(time.DateOnly, s)
		if err != nil {
			if t, err = time.Parse(time.RFC3339, s); err != nil {
				return nil, err
			}
			t = t.Local()
		}
		return period(unit, t), nil
	})
}

// period は、日付が属する期間を、文字列として並べると時間の順になる形で返す。
func period(unit string, t time.Time) string {
	switch unit {
	case "year":
		return t.Format("2006")
	case "fiscal": // 4月始まり
		return t.AddDate(0, 0, 1-t.Day()).AddDate(0, -3, 0).Format("2006")
	case "quarter":
		return fmt.Sprintf("%04d-Q%d", t.Year(), (int(t.Month())+2)/3)
	case "month":
		return t.Format("2006-01")
	case "week": // その週の月曜日
		t = t.AddDate(0, 0, -(int(t.Weekday())+6)%7)
	}
	return t.Format(time.DateOnly)
}

// check は軸の指定を確かめ、まとめた値を求める式を返す。
func (x PivotAxis) check(o *Object) (f Field, expr string, args []any, err error) {
	f, ok := o.field(x.Field)
	if !ok {
		return f, "", nil, notFound("集計する項目")
	}
	f = f.value()
	bad := func() (Field, string, []any, error) {
		return f, "", nil, invalid("「%s」のまとめ方が正しくありません", f.Label)
	}
	if x.Unit != "" && (periodUnits[x.Unit] == "" || !isTimeType(f.Type)) || x.Step != "" && !isNumberType(f.Type) {
		return bad()
	}
	switch {
	case x.Unit != "":
		return f, "leaf_period(?," + f.col() + ")", []any{x.Unit}, nil
	case f.Type == TypeDateTime:
		return f, "leaf_period(?," + f.col() + ")", []any{"day"}, nil
	case f.Type == TypeBoolean:
		return f, "coalesce(" + f.col() + ",0)", nil, nil
	case x.Step != "":
		v, err := f.encode(x.Step)
		if n, ok := v.(int64); err != nil || !ok || n <= 0 {
			return bad()
		}
		return f, "(" + f.col() + " - ((" + f.col() + " % ?) + ?) % ?)", []any{v, v, v}, nil
	}
	return f, f.col(), nil, nil
}

func (v PivotValue) check(o *Object) (f Field, err error) {
	if pivotFns[v.Fn] == "" {
		return f, invalid("不明な集計方法です: %s", v.Fn)
	}
	if v.Field == "" && v.Fn == "count" {
		return f, nil
	}
	f, ok := o.field(v.Field)
	if !ok {
		return f, notFound("集計する項目")
	}
	f = f.value()
	if number, ordered := isNumberType(f.Type), isNumberType(f.Type) || isTimeType(f.Type); (v.Fn == "sum" || v.Fn == "avg") && !number || (v.Fn == "min" || v.Fn == "max") && !ordered {
		return f, invalid("「%s」の%sは求められません", f.Label, pivotFns[v.Fn])
	}
	return f, nil
}

func (p PivotConfig) check(o *Object) error {
	if len(p.Rows) > maxPivotAxes || len(p.Columns) > maxPivotAxes || len(p.Values) > maxPivotValues {
		return invalid("行と列は%d項目まで、値は%d個までです", maxPivotAxes, maxPivotValues)
	}
	seen := map[PivotAxis]bool{}
	for _, x := range slices.Concat(p.Rows, p.Columns) {
		f, _, _, err := x.check(o)
		if err != nil {
			return err
		}
		if seen[x] {
			return invalid("「%s」を行と列に重ねて使うことはできません", f.Label)
		}
		seen[x] = true
	}
	for _, v := range p.Values {
		if _, err := v.check(o); err != nil {
			return err
		}
	}
	_, show := pivotShows[p.Show]
	_, order := pivotOrders[p.Order]
	if !show || !order {
		return invalid("集計の見せ方の指定が正しくありません")
	}
	return nil
}

// PivotResult は小計と総計を含む集計結果。Rows と Columns は見出しの値の並びで、短いものが小計、空のものが総計を表す。
// 数値は桁落ちを避けるため文字列で返す。
type PivotResult struct {
	Rows    [][]any           `json:"rows"`
	Columns [][]any           `json:"columns"`
	Cells   []PivotCell       `json:"cells"`
	Total   int64             `json:"total"`
	Refs    map[string]string `json:"refs"`
}

type PivotCell struct {
	Row    int   `json:"r"`
	Column int   `json:"c"`
	Values []any `json:"v"`
}

type pivotAcc struct {
	count, filled int64
	sum           big.Int
	min, max      any
	seen          map[any]struct{}
}

// lessRaw は DB の値(同じ項目の数値どうし、または日付どうし)を比べる。
func lessRaw(x, y any) bool {
	if a, ok := x.(int64); ok {
		b, _ := y.(int64)
		return a < b
	}
	a, _ := x.(string)
	b, _ := y.(string)
	return a < b
}

func (v PivotValue) result(f Field, a *pivotAcc) any {
	if v.Field == "" {
		return strconv.FormatInt(a.count, 10)
	}
	unit := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(f.Options.Scale)), nil)
	if f.Type != TypeDecimal {
		unit.SetInt64(1)
	}
	switch v.Fn {
	case "count":
		return strconv.FormatInt(a.filled, 10)
	case "distinct":
		return strconv.Itoa(len(a.seen))
	}
	if a.filled == 0 {
		return nil
	}
	switch v.Fn {
	case "sum":
		return new(big.Rat).SetFrac(&a.sum, unit).FloatString(len(unit.String()) - 1)
	case "avg":
		return new(big.Rat).SetFrac(&a.sum, unit.Mul(unit, big.NewInt(a.filled))).FloatString(f.avgScale())
	case "min":
		return fmt.Sprint(f.decode(a.min))
	}
	return fmt.Sprint(f.decode(a.max))
}

func (f Field) avgScale() int {
	if f.Type == TypeDecimal {
		return f.Options.Scale + 2
	}
	return 2
}

// pivotHeads は見出しの並びに番号を振る。
type pivotHeads struct {
	fields []Field
	index  map[string]int
	paths  [][]any
	ids    map[string][]string // 参照の項目ID -> 出てきたレコードID
}

// add は、総計・小計・明細の見出しの番号を短い順に返す。
func (h *pivotHeads) add(keys []any) []int {
	out := []int{}
	for n := range len(keys) + 1 {
		key := jsonOf(keys[:n])
		i, ok := h.index[key]
		if !ok {
			path := []any{}
			for j, raw := range keys[:n] {
				v := raw
				if f := h.fields[j]; raw != nil || f.Type == TypeBoolean {
					if s, isText := raw.(string); isTimeType(f.Type) && isText {
						v = s
					} else {
						v = f.decode(raw)
					}
					if s, ok := raw.(string); ok && f.Type == TypeRelation {
						h.ids[f.ID] = append(h.ids[f.ID], s)
					}
				}
				path = append(path, v)
			}
			i = len(h.paths)
			h.index[key], h.paths = i, append(h.paths, path)
		}
		out = append(out, i)
	}
	return out
}

// Pivot は条件に合うレコードを集計する。データブランチでは、削除予定のレコードを数えない。
func (s *Service) Pivot(ctx context.Context, a Actor, appID, objectID string, q RecordQuery, p PivotConfig) (out PivotResult, err error) {
	if len(p.Values) == 0 {
		p.Values = []PivotValue{{Fn: "count"}}
	}
	err = s.readObject(ctx, a, appID, objectID, func(tx *sql.Tx, sc *Schema, o *Object) error {
		if err := p.check(o); err != nil {
			return err
		}
		srcOf, err := readSources(ctx, tx, o, q.BranchID)
		if err != nil {
			return err
		}
		if q.BranchID != "" {
			srcOf = branchSources(o, q.BranchID, false)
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

		rows, cols := &pivotHeads{index: map[string]int{}, ids: map[string][]string{}}, &pivotHeads{index: map[string]int{}, ids: map[string][]string{}}
		keys, group, kargs := []string{}, []string{}, []any{}
		for i, x := range slices.Concat(p.Rows, p.Columns) {
			f, expr, vals, err := x.check(o)
			if err != nil {
				return err
			}
			if i < len(p.Rows) {
				rows.fields = append(rows.fields, f)
			} else {
				cols.fields = append(cols.fields, f)
			}
			keys, group, kargs = append(keys, expr), append(group, strconv.Itoa(i+1)), append(kargs, vals...)
		}
		rows.add([]any{}) // 当てはまるレコードがなくても、総計の見出しは返す
		cols.add([]any{})
		accs := map[[2]int][]pivotAcc{}
		// each は、1行分の見出しが属するすべての小計について fn を呼ぶ
		each := func(vals []any, fn func([]pivotAcc)) error {
			rs, cs := rows.add(vals[:len(p.Rows)]), cols.add(vals[len(p.Rows):])
			if len(rows.paths) > maxPivotRows || len(cols.paths) > maxPivotCols {
				return invalid("集計結果が大きすぎます(行は%d、列は%dまで)。項目を減らすか、条件で絞り込んでください", maxPivotRows, maxPivotCols)
			}
			for _, r := range rs {
				for _, c := range cs {
					acc := accs[[2]int{r, c}]
					if acc == nil {
						acc = make([]pivotAcc, len(p.Values))
						accs[[2]int{r, c}] = acc
					}
					fn(acc)
				}
			}
			return nil
		}
		query := func(sel []string, tail string, scan func([]any) error) error {
			all := slices.Concat(keys, sel)
			args := append(slices.Clone(kargs), src.with(wargs...)...)
			rs, err := tx.QueryContext(ctx, "SELECT "+strings.Join(all, ", ")+" FROM "+src.sql+" WHERE "+where+tail+" LIMIT "+strconv.Itoa(maxPivotGroups+1), args...)
			if err != nil {
				return err
			}
			defer rs.Close()
			for n := 0; rs.Next(); n++ {
				if n >= maxPivotGroups {
					return invalid("集計する組み合わせが多すぎます。項目を減らすか、条件で絞り込んでください")
				}
				vals := make([]any, len(all))
				dst := make([]any, len(all))
				for i := range vals {
					dst[i] = &vals[i]
				}
				if err := rs.Scan(dst...); err != nil {
					return err
				}
				if err := scan(vals); err != nil {
					return err
				}
			}
			return rs.Err()
		}

		sel, fields := []string{"count(*)"}, []Field{}
		for _, v := range p.Values {
			f, err := v.check(o)
			if err != nil {
				return err
			}
			fields = append(fields, f)
			filled, hi, lo, least, most := "0", "0", "0", "NULL", "NULL"
			if v.Field != "" && v.Fn != "distinct" {
				filled = "count(" + f.col() + ")"
			}
			switch v.Fn {
			case "sum", "avg":
				hi, lo = fmt.Sprintf("sum(%s / %d)", f.col(), sumSplit), fmt.Sprintf("sum(%s %% %d)", f.col(), sumSplit)
			case "min", "max":
				least, most = "min("+f.col()+")", "max("+f.col()+")"
			}
			sel = append(sel, filled, hi, lo, least, most)
		}
		tail := ""
		if len(group) > 0 {
			tail = " GROUP BY " + strings.Join(group, ",")
		}
		err = query(sel, tail, func(vals []any) error {
			got := vals[len(keys):]
			n, _ := got[0].(int64)
			if n == 0 {
				return nil
			}
			out.Total += n
			return each(vals[:len(keys)], func(acc []pivotAcc) {
				for i := range acc {
					x, v := &acc[i], got[1+i*5:]
					x.count += n
					filled, _ := v[0].(int64)
					hi, _ := v[1].(int64)
					lo, _ := v[2].(int64)
					x.filled += filled
					part := new(big.Int).Mul(big.NewInt(hi), big.NewInt(sumSplit))
					x.sum.Add(&x.sum, part.Add(part, big.NewInt(lo)))
					if v[3] != nil && (x.min == nil || lessRaw(v[3], x.min)) {
						x.min = v[3]
					}
					if v[4] != nil && (x.max == nil || lessRaw(x.max, v[4])) {
						x.max = v[4]
					}
				}
			})
		})
		if err != nil {
			return err
		}
		for i, v := range p.Values { // 種類の数は小計どうしを足せないので、値そのものを集める
			if v.Fn != "distinct" {
				continue
			}
			by := append(slices.Clone(group), strconv.Itoa(len(group)+1))
			err := query([]string{storedExpr(fields[i])}, " GROUP BY "+strings.Join(by, ","), func(vals []any) error {
				raw := vals[len(keys)]
				if raw == nil {
					return nil
				}
				return each(vals[:len(keys)], func(acc []pivotAcc) {
					if acc[i].seen == nil {
						acc[i].seen = map[any]struct{}{}
					}
					acc[i].seen[raw] = struct{}{}
				})
			})
			if err != nil {
				return err
			}
		}

		out.Rows, out.Columns, out.Cells = rows.paths, cols.paths, []PivotCell{}
		for at, acc := range accs {
			c := PivotCell{Row: at[0], Column: at[1]}
			for i := range acc {
				c.Values = append(c.Values, p.Values[i].result(fields[i], &acc[i]))
			}
			out.Cells = append(out.Cells, c)
		}
		slices.SortFunc(out.Cells, func(x, y PivotCell) int {
			if x.Row != y.Row {
				return x.Row - y.Row
			}
			return x.Column - y.Column
		})
		out.Refs, err = loadRefTitles(ctx, tx, sc, o, srcOf, func(f Field) []string { return append(rows.ids[f.ID], cols.ids[f.ID]...) })
		return err
	})
	return
}

// FieldValue は項目に入っている値と、その件数。
type FieldValue struct {
	Value any `json:"value"`
	Count int `json:"count"`
}

type FieldValues struct {
	Values []FieldValue      `json:"values"`
	More   bool              `json:"more"` // 上限を超えたため、続きがある
	Refs   map[string]string `json:"refs"`
}

const maxFieldValues = 200

// FieldValues は、条件に合うレコードの1項目に入っている値を種類ごとに数える。一覧の列ごとの絞り込みに使う。
func (s *Service) FieldValues(ctx context.Context, a Actor, appID, objectID, fieldID, contains string, q RecordQuery) (out FieldValues, err error) {
	err = s.readObject(ctx, a, appID, objectID, func(tx *sql.Tx, sc *Schema, o *Object) error {
		f, ok := o.field(fieldID)
		if !ok {
			return notFound("フィールド")
		}
		f = f.value()
		srcOf, err := readSources(ctx, tx, o, q.BranchID)
		if err != nil {
			return err
		}
		lk, err := s.lookup(ctx, sc, srcOf)
		if err != nil {
			return err
		}
		where, args, err := lk.where(o, a, q.Filters, q.Search)
		if err != nil {
			return err
		}
		found, vals := lk.search([]Field{f}, contains)
		args = append(args, vals...)
		src := srcOf(o)
		value, from, order := storedExpr(f), src.sql, ""
		if f.Type == TypeMultiSelect { // 選択肢ごとに数える
			value, from = "j.value", src.sql+" LEFT JOIN json_each("+f.col()+") j"
			order = "count(*) DESC"
		} else {
			var oargs []any
			order, oargs = orderExpr(f, lk)
			order += " NULLS LAST"
			args = append(args, oargs...)
		}
		found = where + " AND " + found
		var raws []any
		out.Values, err = collect(ctx, tx, func(r *sql.Rows) (v FieldValue, err error) {
			var raw any
			if err = r.Scan(&raw, &v.Count); err != nil {
				return
			}
			raws = append(raws, raw)
			switch {
			case f.Type == TypeMultiSelect || raw == nil:
				v.Value = raw
			default:
				v.Value = f.decode(raw)
			}
			return
		}, "SELECT "+value+" AS v, count(*) FROM "+from+" WHERE "+found+" GROUP BY 1 ORDER BY "+order+", 1 LIMIT ?", src.with(append(args, maxFieldValues+1)...)...)
		if err != nil {
			return err
		}
		if out.More = len(out.Values) > maxFieldValues; out.More {
			out.Values = out.Values[:maxFieldValues]
		}
		out.Refs, err = loadRefTitles(ctx, tx, sc, o, srcOf, func(x Field) (ids []string) {
			for _, raw := range raws {
				if id, ok := raw.(string); ok && x.ID == f.ID {
					ids = append(ids, id)
				}
			}
			return
		})
		return err
	})
	return
}
