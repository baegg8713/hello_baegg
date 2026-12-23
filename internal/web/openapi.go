package web

import "net/http"

// openAPIDoc 은 공개 비교 API 의 OpenAPI 3.0 문서다. 테스트가 실제 응답과 이 스키마의 일치를 검사한다.
func openAPIDoc() map[string]any {
	str := map[string]any{"type": "string"}
	integer := map[string]any{"type": "integer"}
	dt := map[string]any{"type": "string", "format": "date-time"}
	ref := func(n string) map[string]any { return map[string]any{"$ref": "#/components/schemas/" + n} }
	arr := func(items any) map[string]any { return map[string]any{"type": "array", "items": items} }
	obj := func(required []string, props map[string]any) map[string]any {
		return map[string]any{"type": "object", "required": required, "properties": props}
	}
	nullable := func(m map[string]any) map[string]any {
		c := map[string]any{}
		for k, v := range m {
			c[k] = v
		}
		c["nullable"] = true
		return c
	}
	errSchema := obj([]string{"error"}, map[string]any{"error": str})
	return map[string]any{
		"openapi": "3.0.3",
		"info": map[string]any{
			"title": "결제 총액 비교 API", "version": "1.0.0",
			"description": "배송비와 필수 비용을 포함한 결제 총액으로 판매 조건을 비교한다. HTML 비교 페이지와 같은 계산 결과를 돌려준다.",
		},
		"paths": map[string]any{
			"/api/compare/{category}/{question}": map[string]any{
				"get": map[string]any{
					"summary": "질문의 비교 결과",
					"parameters": []any{
						map[string]any{"name": "category", "in": "path", "required": true, "schema": str},
						map[string]any{"name": "question", "in": "path", "required": true, "schema": str},
						map[string]any{"name": "(질문별 조건)", "in": "query", "required": false, "schema": str,
							"description": "질문 설정에 정의된 조건 매개변수(예: min_l, max_won, bottles, budget_won, region). 정의되지 않은 매개변수는 무시한다."},
					},
					"responses": map[string]any{
						"200": map[string]any{"description": "비교 결과", "content": map[string]any{"application/json": map[string]any{"schema": ref("Compare")}}},
						"400": map[string]any{"description": "조건 오류", "content": map[string]any{"application/json": map[string]any{"schema": ref("Error")}}},
						"404": map[string]any{"description": "없거나 비공개인 질문", "content": map[string]any{"application/json": map[string]any{"schema": ref("Error")}}},
						"422": map[string]any{"description": "조건이 너무 넓어 계산할 수 없음", "content": map[string]any{"application/json": map[string]any{"schema": ref("Error")}}},
					},
				},
			},
		},
		"components": map[string]any{"schemas": map[string]any{
			"Error":  errSchema,
			"Cost":   obj([]string{"kind", "basis", "amount_won"}, map[string]any{"kind": str, "basis": str, "amount_won": integer}),
			"Policy": obj([]string{"id", "version"}, map[string]any{"id": integer, "version": integer}),
			"Line": obj([]string{"offer_id", "name", "units", "goods_won", "costs", "cost_total_won", "verified_at", "valid_until", "buy_url"}, map[string]any{
				"offer_id": integer, "name": str, "units": integer, "goods_won": integer, "costs": arr(ref("Cost")), "cost_total_won": integer,
				"verified_at": dt, "valid_until": dt, "buy_url": str}),
			"Order": obj([]string{"seller", "group_key", "lines", "goods_won", "shipping_won", "surcharge_won", "cost_total_won", "total_won", "shipping_policy"}, map[string]any{
				"seller": str, "group_key": str, "lines": arr(ref("Line")), "goods_won": integer, "shipping_won": integer, "surcharge_won": integer,
				"cost_total_won": integer, "total_won": integer, "shipping_policy": nullable(ref("Policy"))}),
			"Combo": obj([]string{"rank", "total_won", "goods_won", "shipping_won", "cost_total_won", "total_metric", "unit_price_won", "seller_count", "oldest_verified_at", "orders"}, map[string]any{
				"rank": integer, "total_won": integer, "goods_won": integer, "shipping_won": integer, "cost_total_won": integer, "total_metric": integer,
				"unit_price_won": integer, "seller_count": integer, "oldest_verified_at": dt, "orders": arr(ref("Order"))}),
			"Excluded": obj([]string{"offer_id", "seller", "name", "reason"}, map[string]any{"offer_id": integer, "seller": str, "name": str, "reason": str}),
			"Compare": obj([]string{"question", "title", "path", "page_url", "calculator", "input", "computed_at", "result_version", "next_expiry", "currency", "metric_unit", "ranked", "excluded", "sources", "truncated"}, map[string]any{
				"question": str, "title": str, "path": str, "page_url": str, "calculator": str,
				"input": map[string]any{"type": "object", "additionalProperties": str}, "computed_at": dt, "result_version": integer,
				"next_expiry": nullable(dt), "currency": str, "metric_unit": str, "ranked": arr(ref("Combo")), "excluded": arr(ref("Excluded")),
				"sources": arr(str), "truncated": map[string]any{"type": "boolean"}}),
		}},
	}
}

func (s *Server) openAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "public, max-age=3600")
	writeJSON(w, http.StatusOK, openAPIDoc())
}
