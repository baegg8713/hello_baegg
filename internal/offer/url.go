package offer

import (
	"net/url"
	"strings"
)

// HostAllowed 는 구매 URL 이 https 이고 등록된 판매처 도메인(또는 그 하위 도메인)에 속하는지 확인한다.
// 사용자 정보가 포함된 주소는 허용하지 않는다.
func HostAllowed(rawURL, domain string) bool {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" {
		return false
	}
	h := strings.ToLower(u.Hostname())
	d := strings.ToLower(domain)
	return d != "" && (h == d || strings.HasSuffix(h, "."+d))
}
