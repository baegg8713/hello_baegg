package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"searchproxy/internal/core"
)

const adminCookie = "admin_sid"

type adminCtxKey struct{}

func adminFrom(r *http.Request) core.Admin {
	a, _ := r.Context().Value(adminCtxKey{}).(core.Admin)
	return a
}

func wantsJSON(r *http.Request) bool {
	return strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.Header.Get("Content-Type"), "application/json")
}

// requireAdmin 은 로그인 세션을 확인하고, 상태를 바꾸는 요청에는 CSRF 토큰을 요구한다.
func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		c, err := r.Cookie(adminCookie)
		var a core.Admin
		if err == nil {
			a, err = core.SessionAdmin(r.Context(), s.DB, c.Value, s.now())
		}
		if err != nil {
			if wantsJSON(r) {
				jsonErr(w, http.StatusUnauthorized, "로그인이 필요합니다")
				return
			}
			http.Redirect(w, r, "/admin/login", http.StatusSeeOther)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			limit := int64(256 << 10)
			if strings.HasSuffix(r.URL.Path, "/import") || strings.HasSuffix(r.URL.Path, "/batches") || strings.HasSuffix(r.URL.Path, "/csv") || strings.HasSuffix(r.URL.Path, "/upload") {
				limit = 5 << 20 // 정산·시험 결과 CSV 가져오기
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
			tok := r.Header.Get("X-CSRF-Token")
			if tok == "" && !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
				tok = r.PostFormValue("csrf")
			}
			if err := a.CheckCSRF(tok); err != nil {
				if wantsJSON(r) {
					jsonErr(w, http.StatusForbidden, err.Error())
				} else {
					s.errorPage(w, r, http.StatusForbidden, err.Error())
				}
				return
			}
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), adminCtxKey{}, a)))
	})
}

func (s *Server) requireWrite(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !adminFrom(r).CanWrite {
			if wantsJSON(r) {
				jsonErr(w, http.StatusForbidden, core.ErrReadOnly.Error())
			} else {
				s.errorPage(w, r, http.StatusForbidden, core.ErrReadOnly.Error())
			}
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) loginForm(w http.ResponseWriter, r *http.Request) {
	s.render(w, http.StatusOK, "admin_login.html", pageData{Title: "운영자 로그인", NoIndex: true})
}

func (s *Server) loginSubmit(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	now := s.now()
	if !s.lim.allow("login:"+clientIP(r), 10, 15*time.Minute, now) {
		s.render(w, http.StatusTooManyRequests, "admin_login.html", pageData{Title: "운영자 로그인", NoIndex: true, Flash: "시도 횟수가 많습니다. 잠시 뒤 다시 시도해 주세요."})
		return
	}
	token, err := core.Login(r.Context(), s.DB, r.PostFormValue("username"), r.PostFormValue("password"), now)
	if errors.Is(err, core.ErrBadCredentials) {
		s.render(w, http.StatusUnauthorized, "admin_login.html", pageData{Title: "운영자 로그인", NoIndex: true, Flash: err.Error()})
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: adminCookie, Value: token, Path: "/", MaxAge: int(core.SessionTTL.Seconds()), HttpOnly: true, Secure: s.Cfg.CookieSecure, SameSite: http.SameSiteStrictMode})
	http.Redirect(w, r, "/admin", http.StatusSeeOther)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(adminCookie); err == nil {
		core.Logout(r.Context(), s.DB, c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: adminCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true})
	http.Redirect(w, r, "/admin/login", http.StatusSeeOther)
}

func (s *Server) adminRender(w http.ResponseWriter, r *http.Request, status int, name, title string, data any) {
	a := adminFrom(r)
	s.render(w, status, name, pageData{Title: title, NoIndex: true, Admin: &a, Flash: r.URL.Query().Get("msg"), Data: data})
}

// flash 는 처리 결과 메시지와 함께 목록·상세 화면으로 되돌린다.
func flash(w http.ResponseWriter, r *http.Request, to, msg string) {
	sep := "?"
	if strings.Contains(to, "?") {
		sep = "&"
	}
	http.Redirect(w, r, to+sep+"msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

// formResult 는 폼 처리 결과를 메시지로 바꿔 돌아간다. 사용자 입력 오류와 충돌은 안내하고, 그 밖의 오류는 서버 오류로 처리한다.
func (s *Server) formResult(w http.ResponseWriter, r *http.Request, back, ok string, err error) {
	if err == nil {
		s.cache.Invalidate()
		flash(w, r, back, ok)
		return
	}
	status, msg := s.statusOf(r, err)
	if status >= 500 {
		s.errorPage(w, r, status, msg)
		return
	}
	flash(w, r, back, "처리하지 못했습니다: "+msg)
}

// 경로·폼 값 해석 도우미 ----------------------------------------------------

func pathID(r *http.Request, name string) (int64, error) {
	id, err := strconv.ParseInt(chi.URLParam(r, name), 10, 64)
	if err != nil || id <= 0 {
		return 0, core.ErrNotFound
	}
	return id, nil
}

func formInt(r *http.Request, key string) int64 {
	n, _ := strconv.ParseInt(strings.TrimSpace(r.FormValue(key)), 10, 64)
	return n
}

// formOptInt 는 빈 값이면 nil(미확인), 숫자가 아니면 오류를 반환한다.
func formOptInt(r *http.Request, key string) (*int64, error) {
	v := strings.TrimSpace(r.FormValue(key))
	if v == "" {
		return nil, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return nil, core.Invalid("%s 값은 0 이상의 정수여야 합니다", key)
	}
	return &n, nil
}

func formBool(r *http.Request, key string) bool {
	v := r.FormValue(key)
	return v == "on" || v == "1" || v == "true"
}

func pageReq(r *http.Request) core.PageReq {
	p, _ := strconv.Atoi(r.URL.Query().Get("page"))
	pp, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
	return core.PageReq{Page: p, PerPage: pp}.Normalize()
}

func qInt(r *http.Request, key string) int64 {
	n, _ := strconv.ParseInt(r.URL.Query().Get(key), 10, 64)
	return n
}
