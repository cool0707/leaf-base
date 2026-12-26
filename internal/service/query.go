package service

import "strings"

// 式に埋め込むのはメタデータに登録済みの物理名だけ。値は必ずバインドする。

const maxInItems = 1000

var compareOps = map[string]string{"eq": "IS", "ne": "IS NOT", "gt": ">", "gte": ">=", "lt": "<", "lte": "<="}

func buildWhere(o *Object, a Actor, filters []Filter) (string, []any, error) {
	conds, args := []string{"1"}, []any{}
	for _, flt := range filters {
		f, ok := o.field(flt.Field)
		if !ok {
			return "", nil, notFound("絞り込み対象のフィールド")
		}
		f = f.value()
		col := f.col()
		if f.Type == TypeBoolean {
			col = "coalesce(" + col + ",0)"
		}
		bad := func(why string) error {
			return invalid("「%s」の絞り込み条件が正しくありません(%s)", f.Label, why)
		}
		isText := isTextType(f.Type)
		isOrdered := isNumberType(f.Type) || isTimeType(f.Type)

		switch flt.Op {
		case "empty":
			conds = append(conds, col+" IS NULL")
			continue
		case "not_empty":
			conds = append(conds, col+" IS NOT NULL")
			continue
		case "contains", "starts":
			s, ok := flt.Value.(string)
			if !ok || s == "" {
				return "", nil, bad("値がありません")
			}
			switch {
			case f.Type == TypeMultiSelect && flt.Op == "contains":
				conds, args = append(conds, "EXISTS (SELECT 1 FROM json_each("+col+") WHERE value = ?)"), append(args, s)
			case isText:
				conds, args = append(conds, "leaf_"+flt.Op+"(?,"+col+")"), append(args, fold(s))
			default:
				return "", nil, bad("使えない演算子")
			}
			continue
		case "in": // どれかに当てはまる。空の要素は「値が空」を表す
			items, ok := flt.Value.([]any)
			if !ok || len(items) == 0 || len(items) > maxInItems {
				return "", nil, bad("値の一覧を指定してください")
			}
			list, or := []any{}, []string{}
			for _, v := range items {
				if f.Type == TypeMultiSelect && v != nil {
					v = []any{v}
				}
				if f.Type == TypeUser && v == "@me" {
					v = a.ID
				}
				enc, err := f.encode(v)
				if err != nil {
					return "", nil, bad(err.Error())
				}
				if enc == nil {
					or = []string{col + " IS NULL"}
					continue
				}
				if f.Type == TypeMultiSelect {
					enc = v.([]any)[0]
				}
				list = append(list, enc)
			}
			if len(list) > 0 {
				cond := col + " IN (SELECT value FROM json_each(?))"
				if f.Type == TypeMultiSelect {
					cond = "EXISTS (SELECT 1 FROM json_each(" + col + ") WHERE value IN (SELECT value FROM json_each(?)))"
				}
				or, args = append(or, cond), append(args, jsonOf(list))
			}
			conds = append(conds, "("+strings.Join(or, " OR ")+")")
			continue
		}
		op, ok := compareOps[flt.Op]
		isEquality := flt.Op == "eq" || flt.Op == "ne"
		if !ok || (!isEquality && !isOrdered) {
			return "", nil, bad("使えない演算子")
		}
		val := flt.Value
		if f.Type == TypeUser && val == "@me" {
			val = a.ID
		}
		enc, err := f.encode(val)
		if err != nil {
			return "", nil, bad(err.Error())
		}
		if enc == nil {
			return "", nil, bad("値がありません")
		}
		conds, args = append(conds, col+" "+op+" ?"), append(args, enc)
	}
	return strings.Join(conds, " AND "), args, nil
}

// buildOrder は ORDER BY の式を作る。lk が nil なら、並べ替えの指定が正しいかを確かめるだけで、実行はできない。
func buildOrder(o *Object, sorts []Sort, lk *lookup) (string, []any, error) {
	var terms []string
	var args []any
	for _, s := range sorts {
		expr := map[string]string{"createdAt": "_created_at", "updatedAt": "_updated_at"}[s.Field]
		if expr == "" {
			f, ok := o.field(s.Field)
			if !ok {
				return "", nil, notFound("並べ替え対象のフィールド")
			}
			if f.value().Type == TypeMultiSelect {
				return "", nil, invalid("「%s」では並べ替えできません", f.Label)
			}
			var vals []any
			expr, vals = orderExpr(f, lk)
			args = append(args, vals...)
		}
		if s.Desc {
			expr += " DESC"
		}
		terms = append(terms, expr+" NULLS LAST")
	}
	// IDは時系列順なので、既定は新しい順。並びを一意に決めるため必ず末尾に付ける
	return strings.Join(append(terms, "_id DESC"), ", "), args, nil
}

// orderExpr は、画面に見える順序(選択肢は定義順、ユーザーと参照は名前順)になる式を返す。
func orderExpr(f Field, lk *lookup) (string, []any) {
	cases := func(ids []string) (string, []any) {
		if len(ids) == 0 {
			return "NULL", nil
		}
		expr, args := "CASE "+f.col(), []any{}
		for i, id := range ids {
			expr += " WHEN ? THEN ?"
			args = append(args, id, i)
		}
		return expr + " END", args
	}
	switch f.value().Type {
	case TypeBoolean:
		return "coalesce(" + f.col() + ",0)", nil
	case TypeSelect:
		return cases(idsOf(f.Options.Choices, choiceID))
	case TypeUser:
		if lk == nil {
			return "NULL", nil
		}
		return cases(lk.userIDs(func(UserRef) bool { return true }))
	case TypeRelation:
		if src, title, ok := lk.target(f); ok { // 自分のテーブルを参照していても、外側の列を指すように別名を付ける
			return "(SELECT _title FROM (SELECT _id AS _ref, " + title + " AS _title FROM " + src.sql + ") WHERE _ref = " + f.col() + ")", src.args
		}
		return "NULL", nil
	}
	return f.col(), nil
}
