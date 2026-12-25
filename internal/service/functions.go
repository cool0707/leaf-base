package service

import (
	"cmp"
	"fmt"
	"math/big"
	"strings"
	"time"
	"unicode/utf8"
)

// 数式の演算と関数。一覧は web/src/Formula.tsx の説明とそろえる。

func constant(v any) func(*calcEnv) (any, error) {
	return func(*calcEnv) (any, error) { return v, nil }
}

func number(r *big.Rat) expr { return expr{kind: kindNumber, eval: constant(r)} }

func isDateKind(k kind) bool { return k == kindDate || k == kindDateTime }

// ratOf は数値を取り出す。空は 0。
func ratOf(env *calcEnv, e expr) (*big.Rat, error) {
	v, err := e.eval(env)
	if r, ok := v.(*big.Rat); ok {
		return r, err
	}
	return new(big.Rat), err
}

func fits(r *big.Rat) (any, error) {
	if r.Num().BitLen()+r.Denom().BitLen() > maxFormulaBits {
		return nil, errCalc
	}
	return r, nil
}

func intOf(env *calcEnv, e expr) (int, error) {
	r, err := ratOf(env, e)
	if err != nil {
		return 0, err
	}
	n := new(big.Int).Quo(r.Num(), r.Denom()) // 小数は切り捨てる
	if !n.IsInt64() || n.Int64() > 1e8 || n.Int64() < -1e8 {
		return 0, errCalc
	}
	return int(n.Int64()), nil
}

func need(e expr, ks ...kind) error {
	names := ""
	for _, k := range ks {
		if e.kind == k {
			return nil
		}
		if names != "" {
			names += "か"
		}
		names += kindNames[k]
	}
	return fmt.Errorf("%sが必要なところに%sがあります", names, kindNames[e.kind])
}

func needAll(es []expr, ks ...kind) error {
	for _, e := range es {
		if err := need(e, ks...); err != nil {
			return err
		}
	}
	return nil
}

func validTime(t time.Time) (any, error) {
	if y := t.Year(); y < 1 || y > 9999 {
		return nil, errCalc
	}
	return t, nil
}

// civil は t の年月日を、日付の値(UTCの0時)にする。
func civil(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// asDate は日付・日時の式を日付にそろえる。日時はサーバーの時刻帯での年月日にする。
func asDate(e expr) expr {
	if e.kind != kindDateTime {
		return e
	}
	return expr{kind: kindDate, eval: func(env *calcEnv) (any, error) {
		v, err := e.eval(env)
		if t, ok := v.(time.Time); ok {
			return civil(t.In(env.now.Location())), err
		}
		return nil, err
	}}
}

func asDateTime(e expr) expr {
	if e.kind != kindDate {
		return e
	}
	return expr{kind: kindDateTime, eval: func(env *calcEnv) (any, error) {
		v, err := e.eval(env)
		if t, ok := v.(time.Time); ok {
			return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, env.now.Location()), err
		}
		return nil, err
	}}
}

// timeExpr は、日付が空なら空になる式を作る。
func timeExpr(k kind, e expr, fn func(*calcEnv, time.Time) (any, error)) expr {
	return expr{kind: k, eval: func(env *calcEnv) (any, error) {
		v, err := e.eval(env)
		t, ok := v.(time.Time)
		if err != nil || !ok {
			return nil, err
		}
		return fn(env, t)
	}}
}

const dayMillis = 24 * 60 * 60 * 1000

func arithmetic(op string, a, b expr) (expr, error) {
	switch {
	case isDateKind(a.kind) && isDateKind(b.kind) && op == "-":
		if a.kind != b.kind {
			a, b = asDateTime(a), asDateTime(b)
		}
		return timeExpr(kindNumber, a, func(env *calcEnv, x time.Time) (any, error) {
			v, err := b.eval(env)
			if y, ok := v.(time.Time); ok {
				return big.NewRat(x.UnixMilli()-y.UnixMilli(), dayMillis), err
			}
			return nil, err
		}), nil
	case isDateKind(b.kind) && a.kind == kindNumber && op == "+":
		a, b = b, a
		fallthrough
	case isDateKind(a.kind) && b.kind == kindNumber && (op == "+" || op == "-"):
		return timeExpr(a.kind, a, func(env *calcEnv, t time.Time) (any, error) {
			r, err := ratOf(env, b)
			if err != nil {
				return nil, err
			}
			if op == "-" {
				r = new(big.Rat).Neg(r)
			}
			if a.kind == kindDate {
				n, err := intOf(env, number(roundRat(r, 0, -1)))
				if err != nil {
					return nil, err
				}
				return validTime(t.AddDate(0, 0, n))
			}
			ms := roundRat(new(big.Rat).Mul(r, big.NewRat(dayMillis, 1)), 0, 0).Num()
			if ms.BitLen() > 50 {
				return nil, errCalc
			}
			return validTime(time.UnixMilli(t.UnixMilli() + ms.Int64()))
		}), nil
	}
	for _, e := range []expr{a, b} {
		if e.kind != kindNumber {
			return expr{}, fmt.Errorf("%sは %s で計算できません", kindNames[e.kind], op)
		}
	}
	return expr{kind: kindNumber, eval: func(env *calcEnv) (any, error) {
		x, err := ratOf(env, a)
		if err != nil {
			return nil, err
		}
		y, err := ratOf(env, b)
		if err != nil {
			return nil, err
		}
		out := new(big.Rat)
		switch op {
		case "+":
			out.Add(x, y)
		case "-":
			out.Sub(x, y)
		case "*":
			out.Mul(x, y)
		case "/":
			if y.Sign() == 0 {
				return nil, errDiv
			}
			out.Quo(x, y)
		case "^":
			if !y.IsInt() || !y.Num().IsInt64() {
				return nil, errCalc
			}
			n := y.Num().Int64()
			if n < 0 {
				if x.Sign() == 0 {
					return nil, errDiv
				}
				x, n = new(big.Rat).Inv(x), -n
			}
			if n > maxFormulaBits || int64(x.Num().BitLen()+x.Denom().BitLen())*n > maxFormulaBits {
				return nil, errCalc
			}
			e := big.NewInt(n)
			out.SetFrac(new(big.Int).Exp(x.Num(), e, nil), new(big.Int).Exp(x.Denom(), e, nil))
		}
		return fits(out)
	}}, nil
}

func isBlank(v any) bool { return v == nil || v == "" }

func compareExpr(op string, a, b expr) (expr, error) {
	equality := op == "=" || op == "<>"
	if equality && (a.blank || b.blank) {
		if a.blank {
			a = b
		}
		return expr{kind: kindBool, eval: func(env *calcEnv) (any, error) {
			v, err := a.eval(env)
			return isBlank(v) == (op == "="), err
		}}, nil
	}
	if isDateKind(a.kind) && isDateKind(b.kind) && a.kind != b.kind {
		a, b = asDateTime(a), asDateTime(b)
	}
	if a.kind != b.kind {
		return expr{}, fmt.Errorf("%sと%sは比べられません", kindNames[a.kind], kindNames[b.kind])
	}
	if a.kind == kindBool && !equality {
		return expr{}, errValue("真偽値の大小は比べられません")
	}
	return expr{kind: kindBool, eval: func(env *calcEnv) (any, error) {
		x, err := a.eval(env)
		if err != nil {
			return nil, err
		}
		y, err := b.eval(env)
		if err != nil {
			return nil, err
		}
		c := 0
		switch a.kind {
		case kindNumber:
			p, _ := x.(*big.Rat)
			q, _ := y.(*big.Rat)
			if p == nil {
				p = new(big.Rat)
			}
			if q == nil {
				q = new(big.Rat)
			}
			c = p.Cmp(q)
		case kindText:
			p, _ := x.(string)
			q, _ := y.(string)
			c = strings.Compare(p, q)
		case kindBool:
			if x != y {
				c = 1
			}
		default:
			p, ok1 := x.(time.Time)
			q, ok2 := y.(time.Time)
			if !ok1 || !ok2 {
				return nil, nil
			}
			c = p.Compare(q)
		}
		switch op {
		case "=":
			return c == 0, nil
		case "<>":
			return c != 0, nil
		case "<":
			return c < 0, nil
		case "<=":
			return c <= 0, nil
		case ">":
			return c > 0, nil
		}
		return c >= 0, nil
	}}, nil
}

// textOf は値を文字列にする。
func textOf(env *calcEnv, e expr) (string, error) {
	v, err := e.eval(env)
	if err != nil {
		return "", err
	}
	switch x := v.(type) {
	case string:
		return x, nil
	case *big.Rat:
		return plainNumber(x), nil
	case bool:
		return map[bool]string{true: "はい", false: "いいえ"}[x], nil
	case time.Time:
		if e.kind == kindDate {
			return x.Format(time.DateOnly), nil
		}
		return x.In(env.now.Location()).Format("2006/01/02 15:04"), nil
	}
	return "", nil
}

// textExpr は、文字列にした引数から文字列を作る式。
func textExpr(fn func([]string) (string, error), args ...expr) expr {
	return expr{kind: kindText, eval: func(env *calcEnv) (any, error) {
		in, size := make([]string, len(args)), 0
		for i, a := range args {
			var err error
			if in[i], err = textOf(env, a); err != nil {
				return nil, err
			}
			size += len(in[i])
		}
		if size > maxFormulaText*4 {
			return nil, errCalc
		}
		return fn(in)
	}}
}

// unify は IF などの結果の候補を、同じ型にそろえる。
func unify(es []expr) ([]expr, kind, error) {
	k, found, mixed := kindText, false, false
	for _, e := range es {
		switch {
		case e.blank:
		case !found:
			k, found = e.kind, true
		case isDateKind(k) && isDateKind(e.kind):
			mixed = mixed || k != e.kind
		case e.kind != k:
			return nil, k, fmt.Errorf("結果の型が、%sと%sで異なります", kindNames[k], kindNames[e.kind])
		}
	}
	out := make([]expr, len(es))
	for i, e := range es {
		switch {
		case e.blank:
			e = expr{kind: k, eval: constant(nil)}
		case mixed:
			e = asDateTime(e)
		}
		out[i] = e
	}
	if mixed {
		k = kindDateTime
	}
	return out, k, nil
}

// choose は、条件と結果の組を順に調べ、最初に成り立った結果を返す式。どれも成り立たなければ rest。
func choose(conds, results []expr, rest expr) (expr, error) {
	if err := needAll(conds, kindBool); err != nil {
		return expr{}, err
	}
	all, k, err := unify(append(append([]expr{}, results...), rest))
	if err != nil {
		return expr{}, err
	}
	return expr{kind: k, eval: func(env *calcEnv) (any, error) {
		for i, c := range conds {
			v, err := c.eval(env)
			if err != nil {
				return nil, err
			}
			if v == true {
				return all[i].eval(env)
			}
		}
		return all[len(conds)].eval(env)
	}}, nil
}

var blankExpr = expr{kind: kindText, blank: true, eval: constant("")}

type function struct {
	min, max int // max が負なら制限なし
	build    func([]expr) (expr, error)
}

// numeric は、数値だけを受け取って数値を返す関数を作る。
func numeric(min, max int, fn func([]*big.Rat) (*big.Rat, error)) function {
	return function{min, max, func(args []expr) (expr, error) {
		if err := needAll(args, kindNumber); err != nil {
			return expr{}, err
		}
		return expr{kind: kindNumber, eval: func(env *calcEnv) (any, error) {
			in := make([]*big.Rat, len(args))
			for i, a := range args {
				var err error
				if in[i], err = ratOf(env, a); err != nil {
					return nil, err
				}
			}
			r, err := fn(in)
			if err != nil {
				return nil, err
			}
			return fits(r)
		}}, nil
	}}
}

// aggregate は、空でない引数を集計する関数を作る。
func aggregate(kinds []kind, fn func([]any) (any, error)) function {
	return function{1, -1, func(args []expr) (expr, error) {
		if err := need(args[0], kinds...); err != nil {
			return expr{}, err
		}
		args, k, err := unify(args)
		if err != nil {
			return expr{}, err
		}
		return expr{kind: k, eval: func(env *calcEnv) (any, error) {
			var in []any
			for _, a := range args {
				v, err := a.eval(env)
				if err != nil {
					return nil, err
				}
				if v != nil {
					in = append(in, v)
				}
			}
			return fn(in)
		}}, nil
	}}
}

func compareValues(x, y any) int {
	if t, ok := x.(time.Time); ok {
		return t.Compare(y.(time.Time))
	}
	return x.(*big.Rat).Cmp(y.(*big.Rat))
}

func extreme(sign int) function {
	return aggregate([]kind{kindNumber, kindDate, kindDateTime}, func(in []any) (out any, _ error) {
		for _, v := range in {
			if out == nil || compareValues(v, out)*sign > 0 {
				out = v
			}
		}
		return
	})
}

func sum(in []any) *big.Rat {
	out := new(big.Rat)
	for _, v := range in {
		out.Add(out, v.(*big.Rat))
	}
	return out
}

func rounding(up int) function {
	return numeric(1, 2, func(in []*big.Rat) (*big.Rat, error) {
		n := int64(0)
		if len(in) > 1 {
			if !in[1].Num().IsInt64() {
				return nil, errCalc
			}
			n = new(big.Int).Quo(in[1].Num(), in[1].Denom()).Int64()
		}
		if n < -20 || n > 20 {
			return nil, errCalc
		}
		return roundRat(in[0], int(n), up), nil
	})
}

func floor(r *big.Rat) *big.Rat {
	return new(big.Rat).SetInt(new(big.Int).Div(r.Num(), r.Denom())) // 分母は常に正なので、負の無限大の方へ丸まる
}

func texts(min, max int, fn func([]string) (string, error)) function {
	return function{min, max, func(args []expr) (expr, error) { return textExpr(fn, args...), nil }}
}

// slice は文字列の一部を取り出す関数を作る。span は文字数と引数から範囲を決める。
func slice(least, most int, span func(size int, n []int) (int, int)) function {
	return function{least, most, func(args []expr) (expr, error) {
		if err := needAll(args[1:], kindNumber); err != nil {
			return expr{}, err
		}
		return expr{kind: kindText, eval: func(env *calcEnv) (any, error) {
			s, err := textOf(env, args[0])
			if err != nil {
				return nil, err
			}
			n := []int{}
			for _, a := range args[1:] {
				v, err := intOf(env, a)
				if err != nil {
					return nil, err
				}
				if v < 0 {
					return nil, errCalc
				}
				n = append(n, v)
			}
			rs := []rune(s)
			from, to := span(len(rs), n)
			from = max(0, min(from, len(rs)))
			return string(rs[from:max(from, min(to, len(rs)))]), nil
		}}, nil
	}}
}

func datePart(needTime bool, fn func(time.Time) int) function {
	return function{1, 1, func(args []expr) (expr, error) {
		e := asDate(args[0])
		if needTime {
			e = args[0]
			if err := need(e, kindDateTime); err != nil {
				return expr{}, err
			}
		} else if err := need(args[0], kindDate, kindDateTime); err != nil {
			return expr{}, err
		}
		return timeExpr(kindNumber, e, func(env *calcEnv, t time.Time) (any, error) {
			if needTime {
				t = t.In(env.now.Location())
			}
			return new(big.Rat).SetInt64(int64(fn(t))), nil
		}), nil
	}}
}

// addMonths は n か月後の同じ日を返す。その日がなければ月末にする。
func addMonths(t time.Time, n int) time.Time {
	first := time.Date(t.Year(), t.Month()+time.Month(n), 1, 0, 0, 0, 0, time.UTC)
	return first.AddDate(0, 0, min(t.Day(), first.AddDate(0, 1, -1).Day())-1)
}

func monthShift(fn func(time.Time, int) time.Time) function {
	return function{2, 2, func(args []expr) (expr, error) {
		if err := cmp.Or(need(args[0], kindDate, kindDateTime), need(args[1], kindNumber)); err != nil {
			return expr{}, err
		}
		return timeExpr(kindDate, asDate(args[0]), func(env *calcEnv, t time.Time) (any, error) {
			n, err := intOf(env, args[1])
			if err != nil || max(n, -n) > 120000 {
				return nil, cmp.Or(err, errCalc)
			}
			return validTime(fn(t, n))
		}), nil
	}}
}

func dateDiff(a, b time.Time, unit string) (int, error) {
	if a.After(b) {
		return 0, errCalc
	}
	months := (b.Year()-a.Year())*12 + int(b.Month()-a.Month())
	if b.Day() < a.Day() {
		months--
	}
	days := func(from time.Time) int { return int(b.Sub(from).Hours()) / 24 }
	switch strings.ToUpper(unit) {
	case "D":
		return days(a), nil
	case "M":
		return months, nil
	case "Y":
		return months / 12, nil
	case "YM":
		return months % 12, nil
	case "MD":
		return days(addMonths(a, months)), nil
	}
	return 0, errCalc
}

var functions map[string]function

func init() { // compiler から functions を参照するため、初期化の循環を避けてここで作る
	logic := func(stop bool) function {
		return function{1, -1, func(args []expr) (expr, error) {
			return expr{kind: kindBool, eval: func(env *calcEnv) (any, error) {
				var out any = !stop
				for _, a := range args {
					v, err := a.eval(env)
					if err != nil || v == stop {
						return v, err
					}
					if v == nil {
						out = nil
					}
				}
				return out, nil
			}}, needAll(args, kindBool)
		}}
	}
	functions = map[string]function{
		"IF": {2, 3, func(args []expr) (expr, error) {
			return choose(args[:1], args[1:2], append(args, blankExpr)[2])
		}},
		"IFS": {2, -1, func(args []expr) (expr, error) {
			var conds, results []expr
			for i := 0; i+1 < len(args); i += 2 {
				conds, results = append(conds, args[i]), append(results, args[i+1])
			}
			if len(args)%2 != 0 {
				return expr{}, errValue("条件と結果を組で指定してください")
			}
			return choose(conds, results, blankExpr)
		}},
		"SWITCH": {3, -1, func(args []expr) (expr, error) {
			var conds, results []expr
			rest, pairs := blankExpr, args[1:]
			if len(pairs)%2 != 0 {
				rest, pairs = pairs[len(pairs)-1], pairs[:len(pairs)-1]
			}
			for i := 0; i < len(pairs); i += 2 {
				c, err := compareExpr("=", args[0], pairs[i])
				if err != nil {
					return c, err
				}
				conds, results = append(conds, c), append(results, pairs[i+1])
			}
			return choose(conds, results, rest)
		}},
		"IFERROR": {2, 2, func(args []expr) (expr, error) {
			args, k, err := unify(args)
			return expr{kind: k, eval: func(env *calcEnv) (any, error) {
				if v, err := args[0].eval(env); err == nil {
					return v, nil
				}
				return args[1].eval(env)
			}}, err
		}},
		"AND": logic(false),
		"OR":  logic(true),
		"NOT": {1, 1, func(args []expr) (expr, error) {
			return expr{kind: kindBool, eval: func(env *calcEnv) (any, error) {
				v, err := args[0].eval(env)
				if b, ok := v.(bool); ok {
					return !b, err
				}
				return nil, err
			}}, need(args[0], kindBool)
		}},
		"ISBLANK": {1, 1, func(args []expr) (expr, error) { return compareExpr("=", args[0], blankExpr) }},

		"SUM": aggregate([]kind{kindNumber}, func(in []any) (any, error) { return fits(sum(in)) }),
		"AVERAGE": aggregate([]kind{kindNumber}, func(in []any) (any, error) {
			if len(in) == 0 {
				return nil, nil
			}
			return fits(new(big.Rat).Quo(sum(in), big.NewRat(int64(len(in)), 1)))
		}),
		"MIN":       extreme(-1),
		"MAX":       extreme(1),
		"ROUND":     rounding(0),
		"ROUNDUP":   rounding(1),
		"ROUNDDOWN": rounding(-1),
		"INT":       numeric(1, 1, func(in []*big.Rat) (*big.Rat, error) { return floor(in[0]), nil }),
		"ABS":       numeric(1, 1, func(in []*big.Rat) (*big.Rat, error) { return new(big.Rat).Abs(in[0]), nil }),
		"MOD": numeric(2, 2, func(in []*big.Rat) (*big.Rat, error) {
			if in[1].Sign() == 0 {
				return nil, errDiv
			}
			q := floor(new(big.Rat).Quo(in[0], in[1]))
			return new(big.Rat).Sub(in[0], q.Mul(q, in[1])), nil
		}),

		"CONCAT": texts(1, -1, func(s []string) (string, error) { return strings.Join(s, ""), nil }),
		"LEFT":   slice(1, 2, func(_ int, n []int) (int, int) { return 0, append(n, 1)[0] }),
		"RIGHT":  slice(1, 2, func(size int, n []int) (int, int) { return size - append(n, 1)[0], size }),
		"MID":    slice(3, 3, func(_ int, n []int) (int, int) { return n[0] - 1, n[0] - 1 + n[1] }),
		"TRIM":   texts(1, 1, func(s []string) (string, error) { return strings.TrimSpace(s[0]), nil }),
		"UPPER":  texts(1, 1, func(s []string) (string, error) { return strings.ToUpper(s[0]), nil }),
		"LOWER":  texts(1, 1, func(s []string) (string, error) { return strings.ToLower(s[0]), nil }),
		"SUBSTITUTE": texts(3, 3, func(s []string) (string, error) {
			if s[1] == "" {
				return s[0], nil
			}
			if len(s[0])+strings.Count(s[0], s[1])*len(s[2]) > maxFormulaText*4 {
				return "", errCalc
			}
			return strings.ReplaceAll(s[0], s[1], s[2]), nil
		}),
		"LEN": {1, 1, func(args []expr) (expr, error) {
			return expr{kind: kindNumber, eval: func(env *calcEnv) (any, error) {
				s, err := textOf(env, args[0])
				return big.NewRat(int64(utf8.RuneCountInString(s)), 1), err
			}}, nil
		}},
		"FIND": {2, 2, func(args []expr) (expr, error) {
			return expr{kind: kindNumber, eval: func(env *calcEnv) (any, error) {
				what, err := textOf(env, args[0])
				if err != nil {
					return nil, err
				}
				s, err := textOf(env, args[1])
				if err != nil {
					return nil, err
				}
				i := strings.Index(s, what)
				if i < 0 {
					return nil, errValue("見つかりません")
				}
				return big.NewRat(int64(utf8.RuneCountInString(s[:i])+1), 1), nil
			}}, nil
		}},
		"CONTAINS": {2, 2, func(args []expr) (expr, error) {
			return expr{kind: kindBool, eval: func(env *calcEnv) (any, error) {
				s, err := textOf(env, args[0])
				if err != nil {
					return nil, err
				}
				what, err := textOf(env, args[1])
				return strings.Contains(s, what), err
			}}, nil
		}},
		"VALUE": {1, 1, func(args []expr) (expr, error) {
			return expr{kind: kindNumber, eval: func(env *calcEnv) (any, error) {
				s, err := textOf(env, args[0])
				if s = strings.ReplaceAll(strings.TrimSpace(s), ",", ""); err != nil || s == "" {
					return nil, err
				}
				if len(s) > 40 || strings.Trim(s, "0123456789.-") != "" {
					return nil, errCalc
				}
				r, ok := new(big.Rat).SetString(s)
				if !ok {
					return nil, errCalc
				}
				return r, nil
			}}, need(args[0], kindText, kindNumber)
		}},
		"TEXT": {2, 2, func(args []expr) (expr, error) {
			return expr{kind: kindText, eval: func(env *calcEnv) (any, error) {
				v, err := args[0].eval(env)
				if err != nil || v == nil {
					return nil, err
				}
				pattern, err := textOf(env, args[1])
				if err != nil || utf8.RuneCountInString(pattern) > maxFormat {
					return nil, cmp.Or(err, errCalc)
				}
				switch x := v.(type) {
				case *big.Rat:
					return formatNumber(x, pattern), nil
				case time.Time:
					if args[0].kind == kindDateTime {
						x = x.In(env.now.Location())
					}
					return formatTime(x, pattern), nil
				}
				return nil, errCalc
			}}, cmp.Or(need(args[0], kindNumber, kindDate, kindDateTime), need(args[1], kindText))
		}},

		"TODAY": {0, 0, func([]expr) (expr, error) {
			return expr{kind: kindDate, eval: func(env *calcEnv) (any, error) { return civil(env.now), nil }}, nil
		}},
		"NOW": {0, 0, func([]expr) (expr, error) {
			return expr{kind: kindDateTime, eval: func(env *calcEnv) (any, error) { return env.now, nil }}, nil
		}},
		"DATE": {3, 3, func(args []expr) (expr, error) {
			return expr{kind: kindDate, eval: func(env *calcEnv) (any, error) {
				var n [3]int
				for i, a := range args {
					var err error
					if n[i], err = intOf(env, a); err != nil {
						return nil, err
					}
				}
				return validTime(time.Date(n[0], time.Month(n[1]), n[2], 0, 0, 0, 0, time.UTC))
			}}, needAll(args, kindNumber)
		}},
		"YEAR": datePart(false, time.Time.Year),
		"FISCALYEAR": {1, 2, func(args []expr) (expr, error) { // 始まりの月を省くと4月
			first := append(args, number(big.NewRat(4, 1)))[1]
			return timeExpr(kindNumber, asDate(args[0]), func(env *calcEnv, t time.Time) (any, error) {
				n, err := intOf(env, first)
				if err != nil || n < 1 || n > 12 {
					return nil, cmp.Or(err, errCalc)
				}
				y := t.Year()
				if int(t.Month()) < n {
					y--
				}
				return new(big.Rat).SetInt64(int64(y)), nil
			}), cmp.Or(need(args[0], kindDate, kindDateTime), need(first, kindNumber))
		}},
		"MONTH":   datePart(false, func(t time.Time) int { return int(t.Month()) }),
		"DAY":     datePart(false, time.Time.Day),
		"WEEKDAY": datePart(false, func(t time.Time) int { return int(t.Weekday()) + 1 }), // 1 が日曜
		"HOUR":    datePart(true, time.Time.Hour),
		"MINUTE":  datePart(true, time.Time.Minute),
		"EDATE":   monthShift(addMonths),
		"EOMONTH": monthShift(func(t time.Time, n int) time.Time {
			return time.Date(t.Year(), t.Month()+time.Month(n)+1, 0, 0, 0, 0, 0, time.UTC)
		}),
		"DATEDIF": {3, 3, func(args []expr) (expr, error) {
			from, to := asDate(args[0]), asDate(args[1])
			return timeExpr(kindNumber, from, func(env *calcEnv, a time.Time) (any, error) {
				v, err := to.eval(env)
				b, ok := v.(time.Time)
				if err != nil || !ok {
					return nil, err
				}
				unit, err := textOf(env, args[2])
				if err != nil {
					return nil, err
				}
				n, err := dateDiff(a, b, unit)
				return new(big.Rat).SetInt64(int64(n)), err
			}), cmp.Or(needAll(args[:2], kindDate, kindDateTime), need(args[2], kindText))
		}},
	}
}
