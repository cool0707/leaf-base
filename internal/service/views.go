package service

import (
	"slices"
	"strconv"
	"strings"
)

// 一覧の見せ方。空は表。
const (
	viewCard  = "card"
	viewWBS   = "wbs"
	viewPivot = "pivot"
)

var viewModes = map[string]string{"": "表", viewCard: "カード", viewWBS: "WBS", viewPivot: "ピボット"}

type ViewConfig struct {
	Columns []string `json:"columns"` // 空なら全フィールド
	Filters []Filter `json:"filters"`
	Sort    []Sort   `json:"sort"`

	Mode   string         `json:"mode,omitempty"`
	Pinned []string       `json:"pinned,omitempty"` // 左端に固定する列
	Widths map[string]int `json:"widths,omitempty"` // 列の幅(px)
	Card   *CardConfig    `json:"card,omitempty"`
	WBS    *WBSConfig     `json:"wbs,omitempty"`
	Pivot  *PivotConfig   `json:"pivot,omitempty"`
}

type CardConfig struct {
	Group string `json:"group,omitempty"` // 列に分ける項目。空なら分けない
}

type WBSConfig struct {
	Start    string `json:"start,omitempty"`
	End      string `json:"end,omitempty"`
	Progress string `json:"progress,omitempty"`
	Tree     string `json:"tree,omitempty"`    // 自分のテーブルへの参照なら親の作業、それ以外なら見出しにまとめる項目
	Depends  string `json:"depends,omitempty"` // 先行作業への参照
	Scale    string `json:"scale,omitempty"`   // day, week, month
	Line     bool   `json:"line,omitempty"`    // 進捗線(イナズマ線)
}

const (
	minColumnWidth = 40
	maxColumnWidth = 2000
)

func canGroupCards(t FieldType) bool {
	return t == TypeSelect || t == TypeUser || t == TypeBoolean
}

// check は、絞り込みと並べ替えを除く見せ方の設定を確かめる。
func (c ViewConfig) check(o *Object) error {
	if _, ok := viewModes[c.Mode]; !ok {
		return invalid("不明な表示方法です: %s", c.Mode)
	}
	for _, id := range slices.Concat(c.Columns, c.Pinned) {
		if _, ok := o.field(id); !ok {
			return notFound("ビューのフィールド")
		}
	}
	for id, w := range c.Widths {
		if _, ok := o.field(id); !ok {
			return notFound("ビューのフィールド")
		}
		if w < minColumnWidth || w > maxColumnWidth {
			return invalid("列の幅は%d〜%dで指定してください", minColumnWidth, maxColumnWidth)
		}
	}
	if c.Card != nil && c.Card.Group != "" && !c.Card.valid(o) {
		return invalid("カードを分ける項目が正しくありません")
	}
	if c.WBS != nil && c.WBS.clean(o) != *c.WBS {
		return invalid("WBSに使う項目が正しくありません")
	}
	if c.Pivot != nil {
		return c.Pivot.check(o)
	}
	return nil
}

func (c CardConfig) valid(o *Object) bool {
	f, ok := o.field(c.Group)
	return ok && canGroupCards(f.value().Type)
}

// clean は、使えなくなった項目の指定を外す。
func (c WBSConfig) clean(o *Object) WBSConfig {
	keep := func(id *string, ok func(Field) bool) {
		if f, found := o.field(*id); !found || !ok(f.value()) {
			*id = ""
		}
	}
	isTime := func(f Field) bool { return isTimeType(f.Type) }
	keep(&c.Start, isTime)
	keep(&c.End, isTime)
	keep(&c.Progress, func(f Field) bool { return isNumberType(f.Type) })
	keep(&c.Tree, func(f Field) bool { return f.Type != TypeMultiSelect && f.Type != TypeLongText })
	keep(&c.Depends, func(f Field) bool { return f.Type == TypeRelation && f.Options.TargetObjectID == o.ID })
	if !slices.Contains([]string{"", "day", "week", "month"}, c.Scale) {
		c.Scale = ""
	}
	return c
}

func (p PivotConfig) clean(o *Object) PivotConfig {
	axes := func(list []PivotAxis) []PivotAxis {
		out := []PivotAxis{}
		for _, x := range list {
			if _, _, _, err := x.check(o); err == nil {
				out = append(out, x)
			}
		}
		return out
	}
	p.Rows, p.Columns = axes(p.Rows), axes(p.Columns)
	p.Values = slices.DeleteFunc(slices.Clone(p.Values), func(v PivotValue) bool { _, err := v.check(o); return err != nil })
	return p
}

// clean は、項目の削除や型の変更で使えなくなった設定を取り除く。
func (c ViewConfig) clean(o *Object) ViewConfig {
	exists := func(ids []string) []string {
		return slices.DeleteFunc(slices.Clone(ids), func(id string) bool { _, ok := o.field(id); return !ok })
	}
	out := c
	out.Columns, out.Filters, out.Sort = append([]string{}, exists(c.Columns)...), []Filter{}, []Sort{}
	for _, x := range c.Filters {
		if _, _, err := buildWhere(o, Actor{ID: "me"}, []Filter{x}); err == nil {
			out.Filters = append(out.Filters, x)
		}
	}
	for _, x := range c.Sort {
		if _, _, err := buildOrder(o, []Sort{x}, nil); err == nil {
			out.Sort = append(out.Sort, x)
		}
	}
	out.Pinned = exists(c.Pinned)
	if c.Widths != nil {
		out.Widths = map[string]int{}
		for id, w := range c.Widths {
			if _, ok := o.field(id); ok {
				out.Widths[id] = w
			}
		}
	}
	if c.Card != nil && !c.Card.valid(o) {
		out.Card = &CardConfig{}
	}
	if c.WBS != nil {
		w := c.WBS.clean(o)
		out.WBS = &w
	}
	if c.Pivot != nil {
		p := c.Pivot.clean(o)
		out.Pivot = &p
	}
	return out
}

// describeLook は、表示方法ごとの設定を人が読む文にする。構造の差分を見比べるために使う。
func (c ViewConfig) describeLook(o *Object) (parts []string) {
	label := func(id string) string {
		if id == "" {
			return "なし"
		}
		f, _ := o.field(id)
		return f.Label
	}
	if c.Mode != "" {
		parts = append(parts, "表示: "+viewModes[c.Mode])
	}
	if len(c.Pinned) > 0 {
		parts = append(parts, "固定: "+strings.Join(mapped(c.Pinned, label), "、"))
	}
	widths := []string{}
	for _, f := range o.Fields {
		if w := c.Widths[f.ID]; w > 0 {
			widths = append(widths, f.Label+" "+strconv.Itoa(w))
		}
	}
	if len(widths) > 0 {
		parts = append(parts, "列の幅: "+strings.Join(widths, "、"))
	}
	if c.Card != nil && c.Card.Group != "" {
		parts = append(parts, "カードの列: "+label(c.Card.Group))
	}
	if w := c.WBS; w != nil {
		scale := map[string]string{"": "週", "day": "日", "week": "週", "month": "月"}[w.Scale]
		text := "WBS: 開始 " + label(w.Start) + "、終了 " + label(w.End) + "、進捗 " + label(w.Progress) + "、階層 " + label(w.Tree) + "、先行作業 " + label(w.Depends) + "、目盛り " + scale
		if w.Line {
			text += "、進捗線あり"
		}
		parts = append(parts, text)
	}
	if p := c.Pivot; p != nil {
		axes := func(list []PivotAxis) string {
			if len(list) == 0 {
				return "なし"
			}
			return strings.Join(mapped(list, func(x PivotAxis) string {
				switch {
				case x.Unit != "":
					return label(x.Field) + "(" + periodUnits[x.Unit] + ")"
				case x.Step != "":
					return label(x.Field) + "(" + x.Step + "ごと)"
				}
				return label(x.Field)
			}), "、")
		}
		values := mapped(p.Values, func(v PivotValue) string {
			if v.Field == "" {
				return "レコード数"
			}
			return label(v.Field) + "の" + pivotFns[v.Fn]
		})
		text := "集計: 行 " + axes(p.Rows) + "、列 " + axes(p.Columns) + "、値 " + strings.Join(values, "・")
		for _, s := range []string{pivotShows[p.Show], pivotOrders[p.Order], map[bool]string{true: "色分け"}[p.Heat]} {
			if s != "" {
				text += "、" + s
			}
		}
		parts = append(parts, text)
	}
	return
}
