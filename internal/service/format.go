package service

import (
	"math/big"
	"strings"
	"time"
	"unicode/utf8"
)

// 表示形式。Excel の書式記号のうち、よく使うものを解釈する。
// 画面の表示は web/src/format.ts が行い、ここは数式の TEXT 関数が使う。両者は testdata/formats.json で同じ結果になることを確かめる。

type formatToken struct {
	text    string
	literal bool
}

// splitFormat は書式を ; で区切り、それぞれを記号と文字に分ける。色の指定は画面だけが使うので読み飛ばす。
func splitFormat(pattern string) [][]formatToken {
	out := [][]formatToken{{}}
	add := func(text string, literal bool) { out[len(out)-1] = append(out[len(out)-1], formatToken{text, literal}) }
	rs := []rune(pattern)
	for i := 0; i < len(rs); i++ {
		until := func(end rune) string { // rs[i] の次から end の手前まで
			from := i + 1
			for i++; i < len(rs) && rs[i] != end; i++ {
			}
			return string(rs[from:min(i, len(rs))])
		}
		switch r := rs[i]; r {
		case ';':
			out = append(out, []formatToken{})
		case '"':
			add(until('"'), true)
		case '[':
			if s, ok := strings.CutPrefix(until(']'), "$"); ok { // [$¥-411]
				s, _, _ = strings.Cut(s, "-")
				add(s, true)
			}
		case '\\', '_', '*':
			if i++; i < len(rs) && r == '\\' {
				add(string(rs[i]), true)
			} else if r == '_' {
				add(" ", true)
			}
		default:
			add(string(r), false)
		}
	}
	return out
}

func isGeneral(pattern string) bool {
	return pattern == "" || pattern == "G/標準" || pattern == "標準" || strings.EqualFold(pattern, "General")
}

// roundRat は小数 n 桁に丸める。up が 0 なら四捨五入、1 なら切り上げ、-1 なら切り捨て。いずれも絶対値に対して行う。
func roundRat(r *big.Rat, n, up int) *big.Rat {
	unit := new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(max(n, -n))), nil))
	if n < 0 {
		unit.Inv(unit)
	}
	x := new(big.Rat).Mul(new(big.Rat).Abs(r), unit)
	q, m := new(big.Int).QuoRem(x.Num(), x.Denom(), new(big.Int))
	if up > 0 && m.Sign() > 0 || up == 0 && m.Lsh(m, 1).Cmp(x.Denom()) >= 0 {
		q.Add(q, big.NewInt(1))
	}
	out := new(big.Rat).Quo(new(big.Rat).SetInt(q), unit)
	if r.Sign() < 0 {
		out.Neg(out)
	}
	return out
}

// plainNumber は小数10桁までの、余分な0のない表記。
func plainNumber(r *big.Rat) string {
	s := roundRat(r, 10, 0).FloatString(10)
	return strings.TrimSuffix(strings.TrimRight(s, "0"), ".")
}

func formatNumber(r *big.Rat, pattern string) string {
	if isGeneral(pattern) {
		return plainNumber(r)
	}
	sections := splitFormat(pattern)
	tokens, sign := sections[0], ""
	switch {
	case r.Sign() < 0 && len(sections) > 1:
		tokens = sections[1]
	case r.Sign() == 0 && len(sections) > 2:
		tokens = sections[2]
	case r.Sign() < 0:
		sign = "-"
	}
	isDigit := func(t formatToken) bool { return !t.literal && strings.Contains("0#?", t.text) }
	point, last, whole, frac, percent, grouped := len(tokens), -1, 0, 0, 0, false
	for i, t := range tokens {
		switch {
		case isDigit(t) && i > point:
			frac++
		case isDigit(t):
			whole, last = whole+1, i
		case !t.literal && t.text == "." && point == len(tokens):
			point = i
		case !t.literal && t.text == "%":
			percent++
		}
	}
	x := new(big.Rat).Abs(r)
	for i, t := range tokens { // 数字の間のコンマは桁区切り、最後の数字の後のコンマは千単位の省略
		if !t.literal && t.text == "," && i < point && whole > 0 {
			if i < last {
				grouped = true
			} else {
				x.Quo(x, big.NewRat(1000, 1))
			}
		}
	}
	for range percent {
		x.Mul(x, big.NewRat(100, 1))
	}
	x = roundRat(x, frac, 0)
	if x.Sign() == 0 {
		sign = ""
	}
	digits, decimals, _ := strings.Cut(x.FloatString(frac), ".")
	digits = strings.TrimLeft(digits, "0")

	// 整数部は右から埋め、いちばん左の記号に残りをすべて入れる
	put := make([]string, len(tokens))
	pos, left := 0, whole
	for i := min(point, len(tokens)) - 1; i >= 0; i-- {
		if !isDigit(tokens[i]) {
			continue
		}
		left--
		for first := true; first || left == 0 && digits != ""; first = false {
			d := map[string]string{"0": "0", "#": "", "?": " "}[tokens[i].text]
			if digits != "" {
				d, digits = digits[len(digits)-1:], digits[:len(digits)-1]
			}
			if grouped && pos > 0 && pos%3 == 0 && d != "" && d != " " {
				d += ","
			}
			put[i] = d + put[i]
			pos++
		}
	}
	keep := 0 // 小数部で表示する桁数
	for i, n := point+1, 0; i < len(tokens); i++ {
		if isDigit(tokens[i]) {
			if n++; tokens[i].text == "0" || strings.Trim(decimals[n-1:], "0") != "" {
				keep = n
			}
		}
	}
	var b strings.Builder
	b.WriteString(sign)
	n := 0
	for i, t := range tokens {
		switch {
		case t.literal:
			b.WriteString(t.text)
		case isDigit(t) && i < point:
			b.WriteString(put[i])
		case isDigit(t):
			if n < keep {
				b.WriteByte(decimals[n])
			}
			n++
		case i == point:
			if whole == 0 {
				b.WriteString(digits)
			}
			if keep > 0 {
				b.WriteString(".")
			}
		case t.text == "," && whole > 0:
		default:
			b.WriteString(t.text)
		}
	}
	return b.String()
}

var eras = []struct{ from, name string }{{"2019-05-01", "令和"}, {"1989-01-08", "平成"}, {"1926-12-25", "昭和"}, {"1912-07-30", "大正"}, {"1868-01-25", "明治"}}

var eraLetters = map[string]string{"令和": "R", "平成": "H", "昭和": "S", "大正": "T", "明治": "M"}

func formatTime(t time.Time, pattern string) string {
	type part struct {
		text string
		code byte // 0 なら文字
	}
	var parts []part
	section, half := splitFormat(pattern)[0], false
	for i := 0; i < len(section); i++ {
		if section[i].literal {
			parts = append(parts, part{section[i].text, 0})
			continue
		}
		rest := ""
		for _, x := range section[i:min(i+5, len(section))] {
			if x.literal {
				break
			}
			rest += x.text
		}
		if strings.EqualFold(rest, "AM/PM") {
			parts, half = append(parts, part{"", 'p'}), true
			i += 4
			continue
		}
		c := strings.ToLower(section[i].text)
		if !strings.Contains("yemdahsg", c) {
			parts = append(parts, part{section[i].text, 0})
			continue
		}
		n := 1
		for ; i+1 < len(section) && !section[i+1].literal && strings.ToLower(section[i+1].text) == c; i++ {
			n++
		}
		parts = append(parts, part{strings.Repeat(c, n), c[0]})
	}
	code := func(i, step int) byte { // 隣の記号。文字は飛ばす
		for j := i + step; j >= 0 && j < len(parts); j += step {
			if parts[j].code != 0 {
				return parts[j].code
			}
		}
		return 0
	}
	day, era, year := t.Format(time.DateOnly), "", t.Year()
	for _, e := range eras {
		if day >= e.from {
			from, _ := time.Parse(time.DateOnly, e.from)
			era, year = e.name, t.Year()-from.Year()+1
			break
		}
	}
	two := func(n, width int) string {
		s := big.NewInt(int64(n)).String()
		return strings.Repeat("0", max(0, min(width, 2)-len(s))) + s
	}
	week := string([]rune("日月火水木金土")[t.Weekday()])
	var b strings.Builder
	for i, p := range parts {
		n := len(p.text)
		switch p.code {
		case 0:
			b.WriteString(p.text)
		case 'y':
			if n <= 2 {
				b.WriteString(two(t.Year()%100, 2))
			} else {
				b.WriteString(t.Format("2006"))
			}
		case 'e':
			b.WriteString(two(year, n))
		case 'g':
			switch {
			case n >= 3:
				b.WriteString(era)
			case n == 2 && era != "":
				b.WriteString(string([]rune(era)[0]))
			default:
				b.WriteString(eraLetters[era])
			}
		case 'm':
			if code(i, -1) == 'h' || code(i, 1) == 's' {
				b.WriteString(two(t.Minute(), n))
			} else {
				b.WriteString(two(int(t.Month()), n))
			}
		case 'd':
			switch {
			case n >= 4:
				b.WriteString(t.Weekday().String())
			case n == 3:
				b.WriteString(t.Weekday().String()[:3])
			default:
				b.WriteString(two(t.Day(), n))
			}
		case 'a':
			if b.WriteString(week); n >= 4 {
				b.WriteString("曜日")
			}
		case 'h':
			h := t.Hour()
			if half {
				h = (h+11)%12 + 1
			}
			b.WriteString(two(h, n))
		case 's':
			b.WriteString(two(t.Second(), n))
		case 'p':
			b.WriteString(t.Format("PM"))
		}
	}
	return b.String()
}

const maxFormat = 100

func checkFormat(s string) error {
	if utf8.RuneCountInString(s) > maxFormat || strings.ContainsFunc(s, func(r rune) bool { return r < ' ' }) {
		return invalid("表示形式は%d文字以内で指定してください", maxFormat)
	}
	return nil
}
