package growth

import "testing"

func TestClassifySource(t *testing.T) {
	cases := []struct {
		name, referer, self, utm string
		want, host               string
	}{
		{"일반 검색(구글)", "https://www.google.com/search?q=x", "site.test", "", SourceSearch, "google.com"},
		{"일반 검색(네이버)", "https://search.naver.com/search.naver?query=x", "site.test", "", SourceSearch, "search.naver.com"},
		{"AI(ChatGPT referrer)", "https://chatgpt.com/", "site.test", "", SourceAI, "chatgpt.com"},
		{"AI(utm_source=chatgpt.com, referrer 없음)", "", "site.test", "chatgpt.com", SourceAI, "chatgpt.com"},
		{"AI(Perplexity)", "https://www.perplexity.ai/search/abc", "site.test", "", SourceAI, "perplexity.ai"},
		{"AI(claude.ai)", "https://claude.ai/chat/1", "site.test", "", SourceAI, "claude.ai"},
		{"커뮤니티(디시)", "https://gall.dcinside.com/board/view", "site.test", "", SourceCommunity, "gall.dcinside.com"},
		{"커뮤니티(네이버 카페)", "https://cafe.naver.com/x", "site.test", "", SourceCommunity, "cafe.naver.com"},
		{"기타(블로그)", "https://myblog.example.org/post", "site.test", "", SourceOther, "myblog.example.org"},
		{"직접 방문(referrer·utm 없음)은 AI 로 추정하지 않는다", "", "site.test", "", SourceDirect, ""},
		{"미상(해석 불가 referrer)", "::::", "site.test", "", SourceUnknown, ""},
		{"내부 referrer 는 새 유입이 아님", "https://site.test/compare/x", "site.test", "", SourceUnknown, ""},
		{"포트가 붙은 내부 호스트", "http://site.test:8080/a", "site.test", "", SourceUnknown, ""},
		{"알 수 없는 utm_source 는 기타", "", "site.test", "newsletter", SourceOther, "newsletter"},
		{"서비스 이름 utm(점 없음)", "", "site.test", "chatgpt", SourceAI, "chatgpt"},
		{"AI 와 비슷한 이름의 일반 사이트는 AI 가 아니다", "https://notchatgpt.com.evil.example/", "site.test", "", SourceOther, "notchatgpt.com.evil.example"},
	}
	for _, c := range cases {
		got, host := ClassifySource(c.referer, stripPort(c.self), c.utm)
		if got != c.want || host != c.host {
			t.Errorf("%s: got (%s, %s) want (%s, %s)", c.name, got, host, c.want, c.host)
		}
	}
}
