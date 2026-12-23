package service

import "strings"

// 式に埋め込むのはメタデータに登録済みの物理名だけ。値は必ずバインドする。

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

var compareOps = map[string]string{"eq": "IS", "ne": "IS NOT", "gt": ">", "gte": ">=", "lt": "<", "lte": "<="}

func buildWhere(o *Object, a Actor, filters []Filter, search string) (string, []any, error) {
	conds, args := []string{"1"}, []any{}
	for _, flt := range filters {
		f, ok := o.field(flt.Field)
		if !ok {
			return "", nil, notFound("絞り込み対象のフィールド")
		}
		col := f.col()
		if f.Type == TypeBoolean {
			col = "coalesce(" + col + ",0)"
		}
		bad := func(why string) error {
			return invalid("「%s」の絞り込み条件が正しくありません(%s)", f.Label, why)
		}
		isText := f.Type == TypeText || f.Type == TypeLongText
		isOrdered := f.Type == TypeInteger || f.Type == TypeDecimal || f.Type == TypeDate || f.Type == TypeDateTime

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
				pat := likeEscaper.Replace(s) + "%"
				if flt.Op == "contains" {
					pat = "%" + pat
				}
				conds, args = append(conds, col+` LIKE ? ESCAPE '\'`), append(args, pat)
			default:
				return "", nil, bad("使えない演算子")
			}
			continue
		}
		op, ok := compareOps[flt.Op]
		isEquality := flt.Op == "eq" || flt.Op == "ne"
		if !ok || f.Type == TypeMultiSelect || (!isEquality && !isOrdered) {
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
	if search = strings.TrimSpace(search); search != "" {
		pat := "%" + likeEscaper.Replace(search) + "%"
		or := []string{"0"}
		for _, f := range o.Fields {
			if f.Type == TypeText || f.Type == TypeLongText {
				or, args = append(or, f.col()+` LIKE ? ESCAPE '\'`), append(args, pat)
			}
		}
		conds = append(conds, "("+strings.Join(or, " OR ")+")")
	}
	return strings.Join(conds, " AND "), args, nil
}

func buildOrder(o *Object, sorts []Sort) (string, []any, error) {
	var terms []string
	var args []any
	for _, s := range sorts {
		var expr string
		switch s.Field {
		case "createdAt":
			expr = "_created_at"
		case "updatedAt":
			expr = "_updated_at"
		default:
			f, ok := o.field(s.Field)
			if !ok {
				return "", nil, notFound("並べ替え対象のフィールド")
			}
			switch f.Type {
			case TypeUser, TypeRelation, TypeMultiSelect:
				return "", nil, invalid("「%s」では並べ替えできません", f.Label)
			case TypeBoolean:
				expr = "coalesce(" + f.col() + ",0)"
			case TypeSelect: // 選択肢の定義順
				expr = "CASE " + f.col()
				for i, c := range f.Options.Choices {
					expr += " WHEN ? THEN ?"
					args = append(args, c.ID, i)
				}
				expr += " END"
			default:
				expr = f.col()
			}
		}
		if s.Desc {
			expr += " DESC"
		}
		terms = append(terms, expr+" NULLS LAST")
	}
	// IDは時系列順なので、既定は新しい順。並びを一意に決めるため必ず末尾に付ける
	return strings.Join(append(terms, "_id DESC"), ", "), args, nil
}
