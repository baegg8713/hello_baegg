package web

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html/template"
	"log"
	"strconv"
	"strings"
	"time"
)

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func comma(n int64) string {
	neg := n < 0
	if neg {
		n = -n
	}
	s := strconv.FormatInt(n, 10)
	var out []byte
	for i, c := range []byte(s) {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, c)
	}
	if neg {
		return "-" + string(out)
	}
	return string(out)
}

func won(n int64) string { return comma(n) + "원" }

// liters 는 mL 를 L 단위 문자열로 바꾼다(예: 24000 → 24L, 500 → 0.5L).
func liters(ml int64) string {
	if ml%1000 == 0 {
		return comma(ml/1000) + "L"
	}
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.3f", float64(ml)/1000), "0"), ".") + "L"
}

func kst(t time.Time) string { return t.In(KST).Format("2006-01-02 15:04") + " (KST)" }

func kstDate(t time.Time) string { return t.In(KST).Format("2006-01-02") }

func loadTemplates() (map[string]*template.Template, error) {
	funcs := template.FuncMap{"won": won, "comma": comma, "liters": liters, "kst": kst, "kstDate": kstDate,
		"add": func(a, b int) int { return a + b }}
	pages := []string{"home.html", "category.html", "compare.html", "method.html", "privacy.html", "error.html", "gone.html",
		"admin_login.html", "admin_dashboard.html", "admin_queue.html", "admin_report.html", "admin_offer.html"}
	out := map[string]*template.Template{}
	for _, p := range pages {
		t, err := template.New("").Funcs(funcs).ParseFS(assets, "templates/layout.html", "templates/"+p)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		out[p] = t
	}
	return out, nil
}

func hashString(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:16])
}

func logf(format string, a ...any) { log.Printf(format, a...) }
