package service

import (
	"crypto/sha256"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/cool0707/leaf-base/internal/store"
)

// 数式。Excel に似た式を、同じレコードの項目の値から計算する。
//
// 結果は列に保存せず、読むたびに計算する。TODAY() のように日によって変わる式があるためと、
// 元の値と食い違うことがないようにするため。SQLite の関数として登録し、絞り込みや並べ替えにも使えるようにする。
//
//   - 数値は誤差のない有理数で計算し、結果を項目の小数桁数で四捨五入する。
//   - 空の数値は 0、空の文字列は "" とみなす。空の日付を使った計算の結果は空になる。
//   - 0での割り算などのエラーは、結果を空にする。
//   - 項目の型から式の型を決め、合わない組み合わせは保存時にエラーにする。

type kind int

const (
	kindNumber kind = iota
	kindText
	kindBool
	kindDate
	kindDateTime
)

var kindNames = map[kind]string{kindNumber: "数値", kindText: "文字列", kindBool: "真偽値", kindDate: "日付", kindDateTime: "日時"}

const (
	maxFormula     = 2000
	maxFormulaText = 10000
	maxFormulaBits = 8192 // 有理数の大きさの上限
	maxFormulaRefs = 100  // SQLite の関数に渡せる引数の数による
)

// expr は型の決まった式。値は *big.Rat, string, bool, time.Time のいずれか。空は nil。
// 日付はUTCの0時、日時はその瞬間を表す。
type expr struct {
	kind  kind
	blank bool // "" と書かれたもの。どの型とも比べられ、IF の結果にも使える
	eval  func(*calcEnv) (any, error)
	group func(*calcEnv) string // 項目をそのまま書いたもの。連番の区分に使うときの、名前を変えても変わらない値
}

type calcEnv struct {
	now  time.Time
	raw  func(int) any // refs の番号の項目の値
	memo []any         // 他の数式の結果
	done []bool

	// 自動で入れる式でだけ使う
	user func() (string, error)
	seq  func(group string) (int64, error)
}

var (
	errCalc = errValue("計算できません")
	errDiv  = errValue("0で割ることはできません")
)

// --- 字句 ---

type calcToken struct {
	kind     byte   // 'n' 数値, 's' 文字列, 'r' 項目, 'i' 名前, 'o' 演算子, 0 終わり
	text     string // r は項目名か {ID}
	from, to int
}

var fullwidth = strings.NewReplacer("×", "*", "÷", "/", "≧", ">=", "≦", "<=", "≠", "<>", "“", `"`, "”", `"`, "　", " ", "−", "-")

// half は1文字を半角にそろえる。日本語入力のまま式を書けるようにするため。
func half(r rune) string {
	if r >= '！' && r <= '～' {
		return string(r - 0xFEE0)
	}
	return fullwidth.Replace(string(r))
}

func tokenize(src string) ([]calcToken, error) {
	var out []calcToken
	type char struct {
		s  string
		at int
	}
	var cs []char
	for i, r := range src {
		cs = append(cs, char{half(r), i})
	}
	cs = append(cs, char{"", len(src)})
	isWord := func(s string) bool {
		r, _ := utf8.DecodeRuneInString(s)
		return s != "" && (unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) || r == '_')
	}
	isDigit := func(s string) bool { return len(s) == 1 && s[0] >= '0' && s[0] <= '9' }
	for i := 0; i < len(cs)-1; {
		start := cs[i].at
		add := func(kind byte, text string) { out = append(out, calcToken{kind, text, start, cs[i].at}) }
		switch c := cs[i].s; {
		case strings.TrimSpace(c) == "":
			i++
		case c == `"`:
			var b strings.Builder
			for i++; ; i++ {
				if i >= len(cs)-1 {
					return nil, errValue(`文字列を閉じる " がありません`)
				}
				if cs[i].s == `"` { // 2つ続けば " という文字
					if i++; cs[i].s != `"` {
						break
					}
				}
				b.WriteString(src[cs[i].at:cs[i+1].at])
			}
			add('s', b.String())
		case c == "[" || c == "{":
			end := map[string]string{"[": "]", "{": "}"}[c]
			var b strings.Builder
			for i++; ; i++ {
				if i >= len(cs)-1 {
					return nil, errValue("項目名を閉じる " + end + " がありません")
				}
				if cs[i].s == end {
					if i++; c == "{" || cs[i].s != end {
						break
					}
				}
				b.WriteString(src[cs[i].at:cs[i+1].at])
			}
			if c == "{" {
				add('r', "{"+b.String()+"}")
			} else {
				add('r', b.String())
			}
		case isDigit(c) || c == "." && isDigit(cs[i+1].s):
			s, dot := "", false
			for ; isDigit(cs[i].s) || cs[i].s == "." && !dot; i++ {
				dot = dot || cs[i].s == "."
				s += cs[i].s
			}
			if isWord(cs[i].s) { // 数字で始まる項目名
				return nil, fmt.Errorf("数字で始まる項目名は [ ] で囲んでください")
			}
			add('n', s)
		case isWord(c):
			for ; isWord(cs[i].s); i++ {
			}
			add('i', src[start:cs[i].at])
		default:
			op := c
			if next := cs[i+1].s; c == "<" && (next == "=" || next == ">") || c == ">" && next == "=" {
				op += next
				i++
			}
			i++
			if !slices.Contains([]string{"+", "-", "*", "/", "^", "%", "&", "=", "<", ">", "<=", ">=", "<>", "(", ")", ","}, op) {
				return nil, fmt.Errorf("使えない文字です: %s", op)
			}
			add('o', op)
		}
	}
	return append(out, calcToken{from: len(src), to: len(src)}), nil
}

// normalizeFormula は、項目名で書かれた参照をIDに直す。項目の名前を変えても式が壊れないようにするため。
func normalizeFormula(o *Object, src string) (string, error) {
	src = strings.TrimSpace(src)
	if r, n := utf8.DecodeRuneInString(src); n > 0 && half(r) == "=" {
		src = strings.TrimSpace(src[n:])
	}
	if src == "" {
		return "", errValue("式を入力してください")
	}
	if utf8.RuneCountInString(src) > maxFormula {
		return "", fmt.Errorf("式は%d文字以内で入力してください", maxFormula)
	}
	tokens, err := tokenize(src)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	at := 0
	for i, t := range tokens {
		if t.kind != 'r' && t.kind != 'i' {
			continue
		}
		if t.kind == 'i' && (tokens[i+1].text == "(" && tokens[i+1].kind == 'o' || isTrueFalse(t.text)) {
			continue
		}
		f, err := o.formulaField(t)
		if err != nil {
			return "", err
		}
		b.WriteString(src[at:t.from] + "{" + f.ID + "}")
		at = t.to
	}
	return b.String() + src[at:], nil
}

func isTrueFalse(s string) bool { return strings.EqualFold(s, "TRUE") || strings.EqualFold(s, "FALSE") }

func (o *Object) formulaField(t calcToken) (Field, error) {
	if id, ok := strings.CutPrefix(t.text, "{"); ok && t.kind == 'r' {
		f, ok := o.field(strings.TrimSuffix(id, "}"))
		if !ok {
			return f, errValue("式で使っている項目がありません")
		}
		return f, nil
	}
	var found []Field
	for _, f := range o.Fields {
		if f.Label == strings.TrimSpace(t.text) {
			found = append(found, f)
		}
	}
	switch len(found) {
	case 0:
		return Field{}, fmt.Errorf("「%s」という項目はありません", t.text)
	case 1:
		return found[0], nil
	}
	return Field{}, fmt.Errorf("「%s」という項目が複数あります。名前を変えてください", t.text)
}

// showFormula はIDで書かれた参照を項目名に直す。
func showFormula(src string, label func(id string) string) string {
	tokens, err := tokenize(src)
	if err != nil {
		return src
	}
	out, at := "", 0
	for _, t := range tokens {
		if id, ok := strings.CutPrefix(t.text, "{"); ok && t.kind == 'r' {
			out += src[at:t.from] + "[" + strings.ReplaceAll(label(strings.TrimSuffix(id, "}")), "]", "]]") + "]"
			at = t.to
		}
	}
	return out + src[at:]
}

// --- 構文 ---

// program は式を計算できる形にしたもの。
type program struct {
	expr
	key    string   // 同じ計算をする式は同じ値になる
	fields []Field  // 値を渡す項目
	uses   []string // 直接・間接に使う項目のID
	memos  int
}

type compiler struct {
	o      *Object
	prog   *program
	slots  map[string]expr // 項目ID -> 値を取り出す式
	stack  []string        // 計算中の数式。循環を見つけるため
	key    strings.Builder
	tokens []calcToken
	at     int
	auto   bool // 自動で入れる式。連番などを使える
	inSeq  int  // SEQ の引数の中。同じ値かどうかだけを見るので、ユーザーと参照も使える
}

// compile は f の数式を組み立てる。
func (o *Object) compile(f Field) (*program, error) {
	return o.compileSource(f.ID, f.Options.Formula)
}

func (o *Object) compileSource(id, src string) (*program, error) {
	return o.compileWith(&compiler{stack: []string{id}}, src)
}

func (o *Object) compileWith(c *compiler, src string) (*program, error) {
	c.o, c.prog, c.slots = o, &program{}, map[string]expr{}
	e, err := c.parse(src)
	if err != nil {
		return nil, err
	}
	if len(c.prog.fields) > maxFormulaRefs {
		return nil, fmt.Errorf("1つの式から使える項目は%d個までです", maxFormulaRefs)
	}
	h := sha256.Sum256([]byte(c.key.String()))
	c.prog.expr, c.prog.key = e, hex.EncodeToString(h[:16])
	return c.prog, nil
}

func (c *compiler) parse(src string) (e expr, err error) {
	tokens, at := c.tokens, c.at
	defer func() { c.tokens, c.at = tokens, at }()
	if c.tokens, err = tokenize(src); err != nil {
		return
	}
	c.at = 0
	fmt.Fprintf(&c.key, "%q", src)
	if e, err = c.binary(0); err != nil {
		return
	}
	if t := c.peek(); t.kind != 0 {
		return e, fmt.Errorf("「%s」の前に演算子か , が必要です", src[t.from:t.to])
	}
	return
}

func (c *compiler) peek() calcToken { return c.tokens[c.at] }

func (c *compiler) op(ops ...string) (string, bool) {
	if t := c.peek(); t.kind == 'o' && slices.Contains(ops, t.text) {
		c.at++
		return t.text, true
	}
	return "", false
}

var precedence = [][]string{{"=", "<>", "<", "<=", ">", ">="}, {"&"}, {"+", "-"}, {"*", "/"}, {"^"}}

func (c *compiler) binary(level int) (expr, error) {
	if level == len(precedence) {
		return c.unary()
	}
	left, err := c.binary(level + 1)
	for err == nil {
		op, ok := c.op(precedence[level]...)
		if !ok {
			break
		}
		var right expr
		if right, err = c.binary(level + 1); err != nil {
			break
		}
		switch level {
		case 0:
			left, err = compareExpr(op, left, right)
		case 1:
			left = textExpr(func(s []string) (string, error) { return s[0] + s[1], nil }, left, right)
		default:
			left, err = arithmetic(op, left, right)
		}
	}
	return left, err
}

func (c *compiler) unary() (expr, error) {
	if op, ok := c.op("-", "+"); ok {
		e, err := c.unary()
		if err == nil && op == "-" {
			return arithmetic("-", number(new(big.Rat)), e)
		}
		return e, err
	}
	e, err := c.primary()
	for err == nil {
		if _, ok := c.op("%"); !ok {
			break
		}
		e, err = arithmetic("/", e, number(big.NewRat(100, 1)))
	}
	return e, err
}

func (c *compiler) primary() (expr, error) {
	t := c.peek()
	c.at++
	switch t.kind {
	case 'n':
		r, ok := new(big.Rat).SetString(t.text)
		if !ok || len(t.text) > 40 {
			return expr{}, fmt.Errorf("数値が正しくありません: %s", t.text)
		}
		return number(r), nil
	case 's':
		return expr{kind: kindText, blank: t.text == "", eval: constant(t.text)}, nil
	case 'r':
		return c.ref(t)
	case 'i':
		if _, ok := c.op("("); ok {
			return c.call(functionName(t.text))
		}
		if isTrueFalse(t.text) {
			return expr{kind: kindBool, eval: constant(strings.EqualFold(t.text, "TRUE"))}, nil
		}
		return c.ref(t)
	case 'o':
		if t.text == "(" {
			e, err := c.binary(0)
			if err != nil {
				return e, err
			}
			if _, ok := c.op(")"); !ok {
				return e, errValue("閉じる ) がありません")
			}
			return e, nil
		}
		return expr{}, fmt.Errorf("「%s」の位置が正しくありません", t.text)
	}
	return expr{}, errValue("式が途中で終わっています")
}

func functionName(s string) string {
	return strings.ToUpper(strings.Map(func(r rune) rune { h, _ := utf8.DecodeRuneInString(half(r)); return h }, s))
}

func (c *compiler) call(name string) (expr, error) {
	fn, ok := functions[name]
	if special, found := autoFunctions[name]; found {
		if !c.auto {
			return expr{}, fmt.Errorf("%s は、自動で入れる項目の式でだけ使えます", name)
		}
		fn, ok = special, true
	}
	if !ok {
		return expr{}, fmt.Errorf("%s という関数はありません", name)
	}
	if name == "SEQ" {
		c.inSeq++
		defer func() { c.inSeq-- }()
	}
	var args []expr
	if _, ok := c.op(")"); !ok {
		for {
			e, err := c.binary(0)
			if err != nil {
				return e, err
			}
			args = append(args, e)
			if _, ok := c.op(","); ok {
				continue
			}
			if _, ok := c.op(")"); ok {
				break
			}
			return expr{}, fmt.Errorf("%s( を閉じる ) がありません", name)
		}
	}
	if len(args) < fn.min || (fn.max >= 0 && len(args) > fn.max) {
		return expr{}, fmt.Errorf("%s の引数の数が正しくありません", name)
	}
	e, err := fn.build(args)
	if err != nil {
		return e, fmt.Errorf("%s: %w", name, err)
	}
	return e, nil
}

// ref は項目の値を取り出す式を作る。数式の項目は、その中身も組み立てる。
func (c *compiler) ref(t calcToken) (expr, error) {
	f, err := c.o.formulaField(t)
	if err != nil {
		return expr{}, err
	}
	if (f.Type == TypeUser || f.Type == TypeRelation) && c.inSeq == 0 {
		return expr{}, fmt.Errorf("%s の項目「%s」は式に使えません", typeNames[f.Type], f.Label)
	}
	if e, ok := c.slots[f.ID]; ok {
		fmt.Fprintf(&c.key, "@%s", f.ID)
		return e, nil
	}
	if slices.Contains(c.stack, f.ID) {
		return expr{}, fmt.Errorf("「%s」の計算に自分自身の結果が必要になっています", f.Label)
	}
	var e expr
	switch f.Type {
	case TypeFormula:
		c.stack = append(c.stack, f.ID)
		inner, err := c.parse(f.Options.Formula)
		if err != nil {
			return e, fmt.Errorf("「%s」の式: %w", f.Label, err)
		}
		c.stack = c.stack[:len(c.stack)-1]
		fmt.Fprintf(&c.key, "/%d", f.Options.Scale)
		slot := c.prog.memos
		c.prog.memos++
		e = expr{kind: inner.kind, eval: func(env *calcEnv) (any, error) {
			if !env.done[slot] {
				v, err := inner.eval(env)
				if err == nil {
					v, err = settle(v, f.Options.Scale)
				}
				if err != nil { // 列として見えている値(空)をそのまま使う
					v = nil
				}
				env.memo[slot], env.done[slot] = v, true
			}
			return env.memo[slot], nil
		}}
	default:
		slot := len(c.prog.fields)
		c.prog.fields = append(c.prog.fields, f)
		fmt.Fprintf(&c.key, "%s%d%s", f.Type, f.Options.Scale, jsonOf(f.Options.Choices))
		read := f.reader()
		e = expr{kind: f.kind(), eval: func(env *calcEnv) (any, error) { return read(env.raw(slot)) }}
		if f.Type == TypeSelect || f.Type == TypeMultiSelect {
			e.group = func(env *calcEnv) string {
				s, _ := env.raw(slot).(string)
				if f.Type == TypeMultiSelect && s != "" {
					ids := choiceIDs(s)
					slices.Sort(ids) // 選択肢を並べ替えても同じ区分になるようにする
					s = strings.Join(ids, ",")
				}
				return s
			}
		}
	}
	c.slots[f.ID] = e
	c.prog.uses = append(c.prog.uses, f.ID)
	return e, nil
}

func (f Field) kind() kind {
	switch f.Type {
	case TypeInteger, TypeDecimal:
		return kindNumber
	case TypeBoolean:
		return kindBool
	case TypeDate:
		return kindDate
	case TypeDateTime:
		return kindDateTime
	}
	return kindText
}

// reader は DB の値を式の値にする関数を返す。
func (f Field) reader() func(any) (any, error) {
	unit := new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(f.Options.Scale)), nil))
	layout := map[FieldType]string{TypeDate: time.DateOnly, TypeDateTime: time.RFC3339}[f.Type]
	return func(raw any) (any, error) {
		if f.Type == TypeBoolean {
			n, _ := raw.(int64)
			return n != 0, nil
		}
		switch v := raw.(type) {
		case int64:
			r := new(big.Rat).SetInt64(v)
			if f.Type == TypeDecimal {
				r.Quo(r, unit)
			}
			return r, nil
		case string:
			if layout != "" {
				t, err := time.Parse(layout, v)
				return t, err
			}
			if f.Type == TypeSelect || f.Type == TypeMultiSelect {
				return f.text(v), nil
			}
			return v, nil
		}
		return nil, nil
	}
}

// settle は計算結果を、項目の値として保存できる形にそろえる。
func settle(v any, scale int) (any, error) {
	switch x := v.(type) {
	case *big.Rat:
		return roundRat(x, scale, 0), nil
	case string:
		if x == "" {
			return nil, nil
		}
		if utf8.RuneCountInString(x) > maxFormulaText {
			return nil, errCalc
		}
	}
	return v, nil
}

func (p *program) env(now time.Time, raw func(int) any) *calcEnv {
	return &calcEnv{now: now, raw: raw, memo: make([]any, p.memos), done: make([]bool, p.memos)}
}

func (p *program) run(now time.Time, raw func(int) any) (any, error) { return p.eval(p.env(now, raw)) }

// result は計算結果を、結果の型の DB の値で返す。計算できなければ空。
func (p *program) result(now time.Time, scale int, raw func(int) any) any {
	return p.resultIn(p.env(now, raw), scale)
}

func (p *program) resultIn(env *calcEnv, scale int) any {
	v, err := p.eval(env)
	if err == nil {
		v, err = settle(v, scale)
	}
	if err != nil {
		return nil
	}
	switch x := v.(type) {
	case *big.Rat:
		n := new(big.Rat).Mul(x, new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(scale)), nil))).Num()
		if !n.IsInt64() || scale == 0 && (n.Int64() > maxSafeInteger || n.Int64() < -maxSafeInteger) {
			return nil
		}
		return n.Int64()
	case bool:
		if x {
			return int64(1)
		}
		return int64(0)
	case time.Time:
		if p.kind == kindDate {
			return x.Format(time.DateOnly)
		}
		return store.Time(x)
	}
	return v
}

// resultType は、scale 桁の数式の列をどの型として扱うかを返す。
func (p *program) resultType(scale int) FieldType {
	switch p.kind {
	case kindNumber:
		if scale == 0 {
			return TypeInteger
		}
		return TypeDecimal
	case kindBool:
		return TypeBoolean
	case kindDate:
		return TypeDate
	case kindDateTime:
		return TypeDateTime
	}
	return TypeText
}

// --- SQL からの呼び出し ---

type registered struct {
	*program
	scale int
}

// programs は SQL からキーで呼び出す式。定義を変えるたびに増えるが、数は構造変更の回数までなので消さない。
var programs sync.Map

func init() {
	store.RegisterFunction("leaf_calc", func(args []driver.Value) (driver.Value, error) {
		p, ok := programs.Load(args[0])
		now, isTime := args[1].(int64)
		if !ok || !isTime {
			return nil, errors.New("leaf_calc: unknown formula")
		}
		r := p.(registered)
		return r.result(time.UnixMilli(now), r.scale, func(i int) any { return args[i+2] }), nil
	})
}

// call は式を計算する SQL と、それに渡す値を返す。
func (p *program) call(scale int) (string, []any) {
	key := fmt.Sprintf("%s/%d", p.key, scale)
	programs.LoadOrStore(key, registered{p, scale})
	q := "leaf_calc(?,?"
	for _, f := range p.fields {
		q += "," + f.col()
	}
	return q + ")", []any{key, time.Now().UnixMilli()}
}

// withFormulas は、数式の列を加えた読み取り元を返す。
func (s source) withFormulas(o *Object) source {
	cols, args := "", []any{}
	for _, f := range o.Fields {
		if f.Type != TypeFormula {
			continue
		}
		p, err := o.compile(f)
		if err != nil { // 保存時に確かめているので、通常は起きない
			cols += ", NULL AS " + f.col()
			continue
		}
		call, vals := p.call(f.Options.Scale)
		cols, args = cols+", "+call+" AS "+f.col(), append(args, vals...)
	}
	if cols == "" {
		return s
	}
	s.sql, s.args = "(SELECT *"+cols+" FROM "+s.sql+")", append(args, s.args...)
	return s
}
