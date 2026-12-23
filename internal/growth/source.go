// Package growth 는 방문 세션·유입 경로 분석, 제휴 정산, 광고 실험, AI 노출 시험 같은
// 사업성 검증 기능을 담당한다. 비교 계산(compare)과 순위에는 영향을 주지 않는다.
package growth

import (
	"net/url"
	"strings"
)

// 유입 경로 분류. 확인할 수 없는 경우를 임의로 AI 로 분류하지 않는다.
const (
	SourceSearch    = "search"
	SourceAI        = "ai"
	SourceCommunity = "community"
	SourceDirect    = "direct"
	SourceOther     = "other"
	SourceUnknown   = "unknown"
)

var aiHosts = []string{"chatgpt.com", "chat.openai.com", "openai.com", "perplexity.ai", "gemini.google.com", "bard.google.com", "claude.ai",
	"copilot.microsoft.com", "you.com", "poe.com", "kagi.com", "phind.com", "grok.com", "meta.ai"}

var searchHosts = []string{"google.", "bing.com", "naver.com", "daum.net", "duckduckgo.com", "yahoo.", "search.brave.com", "ecosia.org", "baidu.com", "yandex."}

var communityHosts = []string{"reddit.com", "dcinside.com", "clien.net", "ppomppu.co.kr", "fmkorea.com", "theqoo.net", "cafe.naver.com", "cafe.daum.net", "news.ycombinator.com"}

func hostMatches(h string, list []string, substring bool) bool {
	for _, s := range list {
		if h == s || strings.HasSuffix(h, "."+s) || (substring && strings.Contains(h, s)) {
			return true
		}
	}
	return false
}

// classifyHost 는 호스트 이름 하나를 분류한다. 알 수 없으면 other.
func classifyHost(h string) string {
	h = strings.ToLower(strings.TrimPrefix(h, "www."))
	switch {
	case hostMatches(h, aiHosts, false):
		return SourceAI
	case hostMatches(h, communityHosts, false):
		return SourceCommunity
	case hostMatches(h, searchHosts, true):
		return SourceSearch
	}
	return SourceOther
}

// ClassifySource 는 이번 방문의 유입 경로를 정한다.
//
//   - utm_source 가 알려진 호스트(예: ChatGPT 가 붙이는 chatgpt.com)이면 그 분류를 따른다.
//   - 외부 referrer 가 있으면 referrer 호스트로 분류한다.
//   - referrer 가 없고 utm 도 없으면 직접 방문, 해석할 수 없는 referrer 는 미상이다.
//   - 사이트 내부 referrer 는 새 방문의 유입 경로가 아니므로 미상으로 둔다(세션 안의 이동은 세션 로직이 처리한다).
//
// 반환하는 두 번째 값은 기록할 referrer 호스트다(전체 URL 은 저장하지 않는다).
func ClassifySource(referer, selfHost, utmSource string) (source, referrerHost string) {
	if u := strings.ToLower(strings.TrimSpace(utmSource)); u != "" {
		host := strings.TrimPrefix(u, "www.")
		if c := classifyHost(host); c != SourceOther {
			return c, host
		}
		if !strings.Contains(host, ".") {
			// 점이 없는 이름(예: chatgpt, perplexity, google)은 서비스 이름으로 본다.
			for _, a := range aiHosts {
				if strings.HasPrefix(a, host+".") {
					return SourceAI, host
				}
			}
			for _, a := range searchHosts {
				if strings.HasPrefix(a, host+".") || strings.HasPrefix(a, host) && len(host) >= 4 {
					return SourceSearch, host
				}
			}
		}
		if referer == "" {
			return SourceOther, host
		}
	}
	if strings.TrimSpace(referer) == "" {
		return SourceDirect, ""
	}
	u, err := url.Parse(referer)
	if err != nil || u.Hostname() == "" {
		return SourceUnknown, ""
	}
	h := strings.ToLower(u.Hostname())
	if h == strings.ToLower(selfHost) || strings.TrimPrefix(h, "www.") == strings.TrimPrefix(strings.ToLower(selfHost), "www.") {
		return SourceUnknown, ""
	}
	return classifyHost(h), strings.TrimPrefix(h, "www.")
}
