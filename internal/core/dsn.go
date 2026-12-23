package core

import (
	"database/sql"
	"errors"
	"net/url"
)

// replaceDB 는 접속 문자열의 데이터베이스 이름만 바꾼다.
func replaceDB(dsn, name string) string {
	u, err := url.Parse(dsn)
	if err != nil {
		return dsn
	}
	u.Path = "/" + name
	return u.String()
}

func isNoRows(err error) bool { return errors.Is(err, sql.ErrNoRows) }
