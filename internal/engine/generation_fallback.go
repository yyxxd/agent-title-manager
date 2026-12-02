package engine

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

const reasoningFallbackReason = "服务不支持所选思考强度，已改用默认值重试"

func fallbackReason(source *EffortSource) string {
	if source != nil && *source == effortFallback {
		return reasoningFallbackReason
	}
	return ""
}

// 仅用于无工具调用的纯命名生成；拒绝后的重试不会写入标题或创建 API 响应记录。
func generateAPI(ctx context.Context, request func(bool) (*http.Request, error), protocol, effort string, sentReasoning bool, start func() error) modelResult {
	req, err := request(sentReasoning)
	if err != nil {
		return modelResult{status: "failed", message: "无法构造 API 请求"}
	}
	if err := start(); err != nil {
		return modelResult{status: "interrupted"}
	}
	result, rejected := sendGeneration(req, protocol, sentReasoning)
	if !sentReasoning {
		return result
	}
	result.attemptEffort = effortOutcome(effort, effortCatalog)
	if !rejected || ctx.Err() != nil {
		return result
	}
	retry, err := request(false)
	if err != nil {
		return result
	}
	result, _ = sendGeneration(retry, protocol, false)
	result.attemptEffort = effortOutcome("", effortFallback)
	return result
}

func sendGeneration(req *http.Request, protocol string, checkReasoning bool) (modelResult, bool) {
	res, err := apiClient.Do(req)
	if err != nil {
		if ctxErr := req.Context().Err(); ctxErr != nil {
			return modelResult{status: "interrupted", message: "API 请求超时或已取消", failure: contextFailure(ctxErr)}, false
		}
		return modelResult{status: "failed", message: "自定义 API 请求失败，请检查地址与网络", failure: apiTransportFailure(err)}, false
	}
	defer res.Body.Close()
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		return parseAPI(protocol, res.Body), false
	}
	result := modelResult{status: "failed", message: "自定义 API 返回 HTTP " + strconv.Itoa(res.StatusCode), failure: requestFailure(res.StatusCode)}
	if !checkReasoning || (res.StatusCode != 400 && res.StatusCode != 422) {
		return result, false
	}
	const limit = 16 << 10
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	return result, err == nil && len(raw) <= limit && rejectsReasoning(protocol, raw)
}

var (
	rejectedParameter = regexp.MustCompile(`(?i)\b(?:unknown|unrecognized|unsupported|unexpected|invalid|extra)\s+(?:(?:request|input|body)\s+)?(?:parameter|argument|field|key|value)\s*[:=]?\s*['"\x60]?([a-z][a-z0-9_.]*)\b`)
	parameterRejected = regexp.MustCompile(`(?i)(?:^|[^a-z0-9_])([a-z][a-z0-9_.]*)['"\x60]?\s+(?:(?:parameter|argument|field)\s+)?(?:(?:is|are)\s+)?(?:not (?:supported|allowed|permitted|recognized|accepted)|unsupported|unknown|unrecognized|unexpected)\b`)
	unknownJSONField  = regexp.MustCompile(`(?i)\b(?:unknown|unrecognized)\s+(?:name|field)\s*['"\x60]([a-z][a-z0-9_.]*)['"\x60]`)
)

type generationError struct {
	Param   string `json:"param"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func rejectsReasoning(protocol string, raw []byte) bool {
	var body struct {
		Error   generationError `json:"error"`
		Message string          `json:"message"`
		Detail  []struct {
			Location []json.RawMessage `json:"loc"`
			Type     string            `json:"type"`
		} `json:"detail"`
	}
	if json.Unmarshal(raw, &body) != nil {
		// 一个无关的 JSON 对象或 HTML 错误页不能作为参数拒绝证据。
		if json.Valid(raw) || strings.HasPrefix(strings.TrimSpace(string(raw)), "<") {
			return false
		}
		return reasoningErrorMessage(protocol, string(raw))
	}
	if body.Error.Param != "" {
		if !reasoningParameter(protocol, body.Error.Param) {
			return false
		}
		switch body.Error.Code {
		case "unknown_parameter", "unsupported_parameter", "unrecognized_parameter", "invalid_parameter", "invalid_value", "unsupported_value":
			return true
		}
	}
	if len(body.Detail) > 0 {
		for _, detail := range body.Detail {
			var name string
			if len(detail.Location) < 2 || string(detail.Location[0]) != `"body"` || json.Unmarshal(detail.Location[1], &name) != nil || !reasoningParameter(protocol, name) {
				return false
			}
			switch detail.Type {
			case "extra_forbidden", "value_error.extra", "literal_error", "enum", "value_error.const":
			default:
				return false
			}
		}
		return true
	}
	return reasoningErrorMessage(protocol, body.Error.Message) || reasoningErrorMessage(protocol, body.Message)
}

func reasoningErrorMessage(protocol, message string) bool {
	for _, pattern := range []*regexp.Regexp{rejectedParameter, parameterRejected, unknownJSONField} {
		for _, match := range pattern.FindAllStringSubmatch(message, -1) {
			if reasoningParameter(protocol, match[1]) {
				return true
			}
		}
	}
	return false
}

func reasoningParameter(protocol, name string) bool {
	name = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(name)), "body.")
	field, _, _ := strings.Cut(name, ".")
	if field == "effort" {
		return protocol != protocolGemini
	}
	switch protocol {
	case protocolChat:
		return field == "reasoning_effort" || field == "reasoning"
	case protocolResponses:
		return field == "reasoning" || field == "reasoning_effort"
	case protocolAnthropic:
		return field == "output_config" || field == "thinking"
	case protocolGemini:
		return field == "thinkingconfig" || field == "thinkinglevel" || field == "thinking" ||
			name == "generationconfig.thinkingconfig" || name == "generationconfig.thinkingconfig.thinkinglevel"
	}
	return false
}
