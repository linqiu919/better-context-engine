package indexer

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Model providers have no common code for an account that ran out of money:
// DeepSeek, Jina and OpenRouter answer 402, OpenAI, Moonshot and Zhipu 429,
// SiliconFlow, Volcengine and one-api gateways 403, Anthropic and DashScope
// 400, MiniMax 200 with an error inside. So besides 402 the wording of the
// error decides, wherever the provider put it.

// BalanceAlert is a call refused because the provider account has no balance,
// or, with Served set, one that was answered.
type BalanceAlert struct {
	Served bool
	Kind   string // "embedding", "reranker", "language" or "organizer"
	URL    string // the service address
	Model  string
	Key    string // the API key that was used, in plain text
	Detail string // what the provider answered
}

// balanceHook is nil for trials and connection tests, which show the error to
// the administrator running them.
type balanceHook func(BalanceAlert)

// OnLowBalance registers fn for calls refused for lack of balance, and for
// answered ones, which show that the balance is back. fn runs on the calling
// request, once per call, and must not block.
func (s *Service) OnLowBalance(fn func(BalanceAlert)) {
	hook := balanceHook(fn)
	s.lowBalance.Store(&hook)
}

func (s *Service) balanceHook(ctx context.Context) balanceHook {
	if hook := s.lowBalance.Load(); hook != nil && !isTrial(ctx) {
		return *hook
	}
	return nil
}

func (h balanceHook) check(err error, kind, url, model, key string) {
	if h == nil {
		return
	}
	if err == nil {
		h(BalanceAlert{Served: true, Kind: kind, URL: url, Model: model, Key: key})
		return
	}
	if detail, ok := balanceExhausted(err); ok {
		if key != "" {
			detail = strings.ReplaceAll(detail, key, "***")
		}
		h(BalanceAlert{Kind: kind, URL: url, Model: model, Key: key, Detail: detail})
	}
}

var (
	// Only the fields that describe an error: some providers repeat the
	// request next to them, and indexed code may talk about balances too.
	errorTextRE = regexp.MustCompile(`(?i)"(message|msg|error|detail|status_msg|error_msg|errorMessage|reason|code|error_code|type|name|status)"\s*:\s*("(?:[^"\\]|\\.)*")`)
	camelRE     = regexp.MustCompile(`([a-z])([A-Z])`)
	separatorRE = regexp.MustCompile(`[\s_.:-]+`)

	// Matched against lower-case words with single spaces, so error codes such
	// as insufficient_quota or AccountOverdueError read like text. A plain
	// "exceeded your current quota" is left out: Gemini says it for rate limits.
	balanceRE = regexp.MustCompile(strings.Join([]string{
		`\binsufficient (\w+ ){0,3}(balance|quota|credits?|funds?)\b`,
		`\b(balance|credits?|funds?)( \w+){0,3} (insufficient|not enough|exhausted|depleted|too low|used up|overdue)\b`,
		`\bquota (is )?(insufficient|not enough)\b`,
		`\bnot enough (\w+ ){0,2}(balance|credits?|funds?)\b`,
		`\b(out of|used up|exhausted) (\w+ ){0,3}(balance|credits?|funds?)\b`,
		`\b(requires?|needs?) more credits\b`,
		`\bexceeded current quota error\b`,
		`\barrear(s|age)?\b`,
		`\b(account|service|payment|bill) (is )?overdue\b`,
		`\boverdue (balance|payment|bill)\b`,
		`\bunpaid (fees?|bills?|invoices?)\b`,
		`\bpayment required\b`,
		`\brecharge\b`,
		`欠费`,
		`请[^，。]{0,6}充值`,
		`(余额|额度|资源包)[^，。]{0,6}(不足|不够|用完|用尽|耗尽)`,
	}, "|"))
)

const balanceDetailRunes = 200

// balanceExhausted reports whether err says that the account is out of
// balance, and in which words.
func balanceExhausted(err error) (detail string, ok bool) {
	var status *modelHTTPError
	if !errors.As(err, &status) {
		return "", false
	}
	texts, message := errorTexts(status.Body)
	if status.StatusCode != http.StatusPaymentRequired && !saysNoBalance(texts) {
		return "", false
	}
	message = strings.Join(strings.Fields(message), " ")
	if utf8.RuneCountInString(message) > balanceDetailRunes {
		message = string([]rune(message)[:balanceDetailRunes]) + "…"
	}
	return strings.TrimSpace(status.Status + " " + message), true
}

func saysNoBalance(texts string) bool {
	return balanceRE.MatchString(separatorRE.ReplaceAllString(strings.ToLower(camelRE.ReplaceAllString(texts, "$1 $2")), " "))
}

// errorTexts returns every error text in a response body, and the one to show.
func errorTexts(body string) (all, message string) {
	if !strings.HasPrefix(body, "{") && !strings.HasPrefix(body, "[") {
		return body, body
	}
	var texts []string
	for _, m := range errorTextRE.FindAllStringSubmatch(body, -1) {
		var text string
		if json.Unmarshal([]byte(m[2]), &text) != nil || text == "" {
			continue
		}
		texts = append(texts, text)
		switch strings.ToLower(m[1]) {
		case "code", "error_code", "type", "name", "status":
		default:
			if len(text) > len(message) {
				message = text
			}
		}
	}
	all = strings.Join(texts, " | ")
	return all, cmp.Or(message, all)
}

// bodyHead keeps the start of a response while it is decoded.
type bodyHead struct {
	buf  []byte
	size int
}

const errorBodyBytes = 2048

func (h *bodyHead) Write(p []byte) (int, error) {
	h.buf = append(h.buf, p[:min(len(p), errorBodyBytes-len(h.buf))]...)
	h.size += len(p)
	return len(p), nil
}

// refusal is the error inside a 200 answer that says the balance is gone, nil
// for every other answer.
func (h *bodyHead) refusal(res *http.Response) error {
	if h.size > errorBodyBytes {
		return nil // a result, not an error message
	}
	body := strings.TrimSpace(string(h.buf))
	if texts, _ := errorTexts(body); !saysNoBalance(texts) {
		return nil
	}
	return &modelHTTPError{StatusCode: res.StatusCode, Status: res.Status, Body: body}
}
