package web

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"searchproxy/internal/core"
)

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func jsonErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// apiFail 은 도메인 오류를 JSON 오류 응답으로 바꾼다.
func (s *Server) apiFail(w http.ResponseWriter, r *http.Request, err error) {
	status, msg := s.statusOf(r, err)
	jsonErr(w, status, msg)
}

// decodeJSON 은 요청 본문(최대 256KB)을 읽는다. 알 수 없는 필드는 오류로 처리해 오타로 값이 무시되지 않게 한다.
func decodeJSON(w http.ResponseWriter, r *http.Request, v any) error {
	return decodeJSONLimit(w, r, v, 256<<10)
}

// decodeJSONLimit 은 본문 크기 상한을 지정해 읽는다(피드 배치처럼 큰 요청용).
func decodeJSONLimit(w http.ResponseWriter, r *http.Request, v any, limit int64) error {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		if errors.Is(err, io.EOF) {
			return errBadJSON("본문이 비어 있습니다")
		}
		return errBadJSON("JSON 형식이 올바르지 않습니다: " + err.Error())
	}
	return nil
}

// errBadJSON 은 요청 본문 오류를 core.ErrInvalid(400)로 매핑한다.
func errBadJSON(msg string) error { return core.Invalid("%s", msg) }
