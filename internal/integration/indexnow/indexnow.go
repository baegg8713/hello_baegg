// Package indexnow 는 검색엔진에 변경된 주소를 알리는 IndexNow 클라이언트다. 실제 호출은 키와 공개 주소가 설정된 경우에만 만든다.
package indexnow

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// Endpoint 는 IndexNow 공용 엔드포인트다.
const Endpoint = "https://api.indexnow.org/indexnow"

// Sender 는 주소 목록을 전송하는 함수다. 전송이 실패하면 오류를 반환해 작업이 재시도되게 한다.
type Sender func(ctx context.Context, urls []string) error

// New 는 baseURL 의 사이트용 전송 함수를 만든다. client 가 nil 이면 10초 제한 클라이언트를 쓴다.
func New(baseURL, key string, client *http.Client) Sender {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	u, _ := url.Parse(baseURL)
	return func(ctx context.Context, urls []string) error {
		body, err := json.Marshal(map[string]any{"host": u.Host, "key": key, "keyLocation": baseURL + "/" + key + ".txt", "urlList": urls})
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, Endpoint, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 300 {
			return fmt.Errorf("IndexNow 응답 %d", resp.StatusCode)
		}
		return nil
	}
}
