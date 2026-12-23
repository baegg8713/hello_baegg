package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func clientIP(r *http.Request) string {
	h := r.RemoteAddr
	if i := strings.LastIndex(h, ":"); i > 0 {
		h = h[:i]
	}
	return h
}

// priceReport 는 가격 오류 신고를 받는다. 요청 빈도를 제한하고 같은 사용자의 같은 판매 조건 중복 신고는 한 건으로 합친다.
func (s *Server) priceReport(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	var offerID int64
	var msg string
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var in struct {
			OfferID int64  `json:"offer_id"`
			Message string `json:"message"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			jsonErr(w, http.StatusBadRequest, "잘못된 요청입니다")
			return
		}
		offerID, msg = in.OfferID, in.Message
	} else {
		if err := r.ParseForm(); err != nil {
			jsonErr(w, http.StatusBadRequest, "잘못된 요청입니다")
			return
		}
		offerID, _ = strconv.ParseInt(r.PostForm.Get("offer_id"), 10, 64)
		msg = r.PostForm.Get("message")
	}
	if len([]rune(msg)) > 500 {
		msg = string([]rune(msg)[:500])
	}
	now := s.now()
	ip := clientIP(r)
	if !s.lim.allow("report:"+ip, 10, time.Hour, now) {
		w.Header().Set("Retry-After", "3600")
		jsonErr(w, http.StatusTooManyRequests, "요청이 너무 많습니다")
		return
	}
	var exists int
	if offerID <= 0 || s.DB.GetContext(r.Context(), &exists, `SELECT count(*) FROM offers WHERE id = $1`, offerID) != nil || exists == 0 {
		jsonErr(w, http.StatusNotFound, "판매 조건을 찾을 수 없습니다")
		return
	}
	reporter := hashString(ip + "|" + r.UserAgent())
	res, err := s.DB.ExecContext(r.Context(), `INSERT INTO price_reports (offer_id, reporter, message, created_at) VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING`,
		offerID, reporter, msg, now)
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	n, _ := res.RowsAffected()
	w.Header().Set("Content-Type", "application/json")
	if n == 0 {
		fmt.Fprint(w, `{"status":"duplicate","message":"이미 접수된 신고입니다"}`)
		return
	}
	w.WriteHeader(http.StatusAccepted)
	fmt.Fprint(w, `{"status":"accepted","message":"신고가 접수되었습니다. 확인 후 반영하겠습니다"}`)
}
