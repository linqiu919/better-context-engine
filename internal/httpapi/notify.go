package httpapi

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/identity"
	"github.com/linqiu919/better-context-engine/internal/indexer"
	"github.com/linqiu919/better-context-engine/internal/store"
)

// Push notifications: when a model service refuses a call because its account
// has no balance left, every enabled channel gets one message. Nothing is sent
// until an administrator adds a channel.

const (
	notifyChannelsKey = "notify_channels" // JSON, stored encrypted
	notifyIntervalKey = "notify_interval_hours"

	notifyChannelMax = 20
	notifyNameMax    = 40
	notifyValueMax   = 2048
	notifyTimeout    = 15 * time.Second
	// notifyRetry is the wait after an attempt that reached nobody.
	notifyRetry = 5 * time.Minute
	// notifyRecovery is how long a key must go without a refusal before an
	// answered call counts as topped up. Around a zero balance small calls
	// still pass while larger ones are refused.
	notifyRecovery = time.Hour
)

// notifyIntervals are the hours before the same key is reported again.
var notifyIntervals = []int{1, 6, 12, 24, 72, 168, 720}

const defaultNotifyInterval = 6

type notifyChannel struct {
	ID      string            `json:"id"`
	Type    string            `json:"type"`
	Name    string            `json:"name"`
	Enabled bool              `json:"enabled"`
	Fields  map[string]string `json:"fields"`
}

type notifyField struct {
	key      string
	required bool
	secret   bool // never returned to the console
	url      bool
	def      string
}

type notifyKind struct {
	fields []notifyField
	// address names the field that decides which server gets the secrets.
	address string
	send    func(ctx context.Context, f map[string]string, title, text string) error
}

var notifyKinds = map[string]notifyKind{
	"bark": {
		fields:  []notifyField{{key: "device_key", required: true, secret: true}, {key: "server", url: true, def: "https://api.day.app"}},
		address: "server", send: sendBark,
	},
	"pushplus": {
		fields: []notifyField{{key: "token", required: true, secret: true}, {key: "topic"}}, send: sendPushPlus,
	},
	"serverchan": {
		fields: []notifyField{{key: "sendkey", required: true, secret: true}}, send: sendServerChan,
	},
	"telegram": {
		fields:  []notifyField{{key: "bot_token", required: true, secret: true}, {key: "chat_id", required: true}, {key: "server", url: true, def: "https://api.telegram.org"}},
		address: "server", send: sendTelegram,
	},
	"wecom": {
		fields: []notifyField{{key: "webhook", required: true, secret: true, url: true}}, send: sendWeCom,
	},
	"dingtalk": {
		fields: []notifyField{{key: "webhook", required: true, secret: true, url: true}, {key: "secret", secret: true}}, send: sendDingTalk,
	},
	"feishu": {
		fields: []notifyField{{key: "webhook", required: true, secret: true, url: true}, {key: "secret", secret: true}}, send: sendFeishu,
	},
	"webhook": {
		fields: []notifyField{{key: "webhook", required: true, secret: true, url: true}}, send: sendWebhook,
	},
}

// value is the stored field or its default.
func (k notifyKind) value(f map[string]string, key string) string {
	for _, field := range k.fields {
		if field.key == key {
			return cmp.Or(f[key], field.def)
		}
	}
	return ""
}

func (s *Server) notifyChannels(ctx context.Context) ([]notifyChannel, int, error) {
	values, err := s.store.GetSettings(ctx)
	if err != nil {
		return nil, 0, err
	}
	hours, _ := strconv.Atoi(values[notifyIntervalKey])
	if !slices.Contains(notifyIntervals, hours) {
		hours = defaultNotifyInterval
	}
	var channels []notifyChannel
	if raw := values[notifyChannelsKey]; raw != "" {
		if err := json.Unmarshal([]byte(raw), &channels); err != nil {
			return nil, 0, fmt.Errorf("read notification channels: %w", err)
		}
	}
	return channels, hours, nil
}

// notifyView is a channel without its secrets.
type notifyView struct {
	ID      string            `json:"id"`
	Type    string            `json:"type"`
	Name    string            `json:"name"`
	Enabled bool              `json:"enabled"`
	Fields  map[string]string `json:"fields"`
	Secrets []string          `json:"secrets_set"`
	Target  string            `json:"target"` // tells channels of one type apart
}

func viewChannel(c notifyChannel) notifyView {
	v := notifyView{ID: c.ID, Type: c.Type, Name: c.Name, Enabled: c.Enabled, Fields: map[string]string{}, Secrets: []string{}}
	for _, field := range notifyKinds[c.Type].fields {
		value := c.Fields[field.key]
		if !field.secret {
			v.Fields[field.key] = value
		} else if value != "" {
			v.Secrets = append(v.Secrets, field.key)
		}
		if v.Target != "" || !field.required {
			continue
		}
		if u, err := url.Parse(value); field.url && err == nil {
			v.Target = u.Host
		} else if !field.secret {
			v.Target = value
		} else if c.Type != "telegram" { // its chat ID says more
			v.Target = maskAPIKey(value)
		}
	}
	return v
}

func (s *Server) getNotifySettings(w http.ResponseWriter, r *http.Request) {
	channels, hours, err := s.notifyChannels(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	views := make([]notifyView, len(channels))
	for i, c := range channels {
		views[i] = viewChannel(c)
	}
	writeJSON(w, http.StatusOK, map[string]any{"interval_hours": hours, "channels": views})
}

func (s *Server) updateNotifySettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IntervalHours int `json:"interval_hours"`
	}
	if !decode(w, r, &req) {
		return
	}
	if !slices.Contains(notifyIntervals, req.IntervalHours) {
		writeError(w, http.StatusBadRequest, "interval_hours must be one of 1, 6, 12, 24, 72, 168, 720")
		return
	}
	if err := s.store.SetSettings(r.Context(), map[string]string{notifyIntervalKey: strconv.Itoa(req.IntervalHours)}); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// The new interval counts from the next refusal, not after the old one.
	s.notifyMu.Lock()
	clear(s.notifyQuiet)
	s.notifyMu.Unlock()
	s.audit(r.Context(), currentUser(r), "system_settings.update", "system", "notifications", "success", map[string]any{"interval_hours": req.IntervalHours})
	s.getNotifySettings(w, r)
}

type notifyChannelRequest struct {
	ID      string            `json:"id"` // tests only: the channel whose secrets to use
	Type    string            `json:"type"`
	Name    *string           `json:"name"`
	Enabled *bool             `json:"enabled"`
	Fields  map[string]string `json:"fields"`
}

// apply edits a channel. Secrets are write-only: one left empty keeps the
// stored value, unless the channel now points to another server.
func (req notifyChannelRequest) apply(c *notifyChannel) error {
	kind, ok := notifyKinds[c.Type]
	if !ok {
		return errors.New("unknown notification channel type")
	}
	if req.Name != nil {
		c.Name = strings.Join(strings.Fields(*req.Name), " ")
		if utf8.RuneCountInString(c.Name) > notifyNameMax {
			return errors.New("the channel name can have at most 40 characters")
		}
	}
	if req.Enabled != nil {
		c.Enabled = *req.Enabled
	}
	if req.Fields == nil {
		return nil
	}
	fields := map[string]string{}
	kept := false
	for _, field := range kind.fields {
		value := strings.TrimSpace(req.Fields[field.key])
		if value == "" && field.secret && c.Fields[field.key] != "" {
			value, kept = c.Fields[field.key], true
		}
		if value == "" {
			if field.required {
				return errors.New("fill in the required fields of the channel")
			}
			continue
		}
		if len(value) > notifyValueMax || strings.ContainsFunc(value, unicode.IsControl) {
			return errors.New("a channel field is too long or contains characters that are not allowed")
		}
		if field.url {
			if value, ok = webURL(value); !ok {
				return errors.New("links must be complete http:// or https:// addresses")
			}
			if err := indexer.CheckServiceURL(value); err != nil {
				return err
			}
		}
		fields[field.key] = value
	}
	if kept && kind.address != "" && !indexer.SameServiceOrigin(kind.value(c.Fields, kind.address), kind.value(fields, kind.address)) {
		return errors.New("the server address changed; enter the key of this channel again")
	}
	c.Fields = fields
	return nil
}

// editNotifyChannels changes the stored list; edit returns the audit details.
func (s *Server) editNotifyChannels(w http.ResponseWriter, r *http.Request, action string, edit func([]notifyChannel) ([]notifyChannel, notifyChannel, error)) {
	s.notifyEdit.Lock()
	defer s.notifyEdit.Unlock()
	channels, _, err := s.notifyChannels(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	channels, changed, err := edit(channels)
	if errors.Is(err, errNoChannel) {
		writeError(w, http.StatusNotFound, err.Error())
		return
	} else if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	raw, err := json.Marshal(channels)
	if err == nil {
		err = s.store.SetSettings(r.Context(), map[string]string{notifyChannelsKey: string(raw)})
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r.Context(), currentUser(r), action, "notify_channel", changed.ID, "success", map[string]any{"type": changed.Type, "name": changed.Name, "enabled": changed.Enabled})
	s.getNotifySettings(w, r)
}

var errNoChannel = errors.New("notification channel not found")

func (s *Server) createNotifyChannel(w http.ResponseWriter, r *http.Request) {
	var req notifyChannelRequest
	if !decode(w, r, &req) {
		return
	}
	s.editNotifyChannels(w, r, "notify_channel.create", func(channels []notifyChannel) ([]notifyChannel, notifyChannel, error) {
		c := notifyChannel{ID: identity.NewID("ntf"), Type: req.Type, Enabled: true}
		if len(channels) >= notifyChannelMax {
			return nil, c, errors.New("at most 20 notification channels can be added")
		}
		if req.Fields == nil {
			req.Fields = map[string]string{}
		}
		err := req.apply(&c)
		return append(channels, c), c, err
	})
}

func (s *Server) updateNotifyChannel(w http.ResponseWriter, r *http.Request) {
	var req notifyChannelRequest
	if !decode(w, r, &req) {
		return
	}
	s.editNotifyChannels(w, r, "notify_channel.update", func(channels []notifyChannel) ([]notifyChannel, notifyChannel, error) {
		i := slices.IndexFunc(channels, func(c notifyChannel) bool { return c.ID == r.PathValue("id") })
		if i < 0 {
			return nil, notifyChannel{}, errNoChannel
		}
		err := req.apply(&channels[i])
		return channels, channels[i], err
	})
}

func (s *Server) deleteNotifyChannel(w http.ResponseWriter, r *http.Request) {
	s.editNotifyChannels(w, r, "notify_channel.delete", func(channels []notifyChannel) ([]notifyChannel, notifyChannel, error) {
		i := slices.IndexFunc(channels, func(c notifyChannel) bool { return c.ID == r.PathValue("id") })
		if i < 0 {
			return nil, notifyChannel{}, errNoChannel
		}
		gone := channels[i]
		return slices.Delete(channels, i, i+1), gone, nil
	})
}

// testNotifyChannel sends a message with the form's values before they are
// saved; id names the stored channel they edit.
func (s *Server) testNotifyChannel(w http.ResponseWriter, r *http.Request) {
	var req notifyChannelRequest
	if !decode(w, r, &req) {
		return
	}
	c := notifyChannel{Type: req.Type}
	if req.ID != "" {
		channels, _, err := s.notifyChannels(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		i := slices.IndexFunc(channels, func(c notifyChannel) bool { return c.ID == req.ID })
		if i < 0 {
			writeError(w, http.StatusNotFound, errNoChannel.Error())
			return
		}
		c = channels[i]
	} else if req.Fields == nil {
		req.Fields = map[string]string{}
	}
	if err := req.apply(&c); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	out := map[string]any{"ok": true}
	if err := c.push(r.Context(), "BCE 测试通知", "推送渠道配置正确。模型服务余额不足时，将通过此渠道发送通知。"); err != nil {
		out = map[string]any{"ok": false, "detail": err.Error()}
	}
	writeJSON(w, http.StatusOK, out)
}

// notifyState is a key that was refused for lack of balance.
type notifyState struct {
	next     time.Time // when it may be reported again
	refused  time.Time // the last refusal
	model    string    // the model of that refusal; free ones may still answer
	redisKey string
}

// lowBalance runs on the request that called the model, so it only decides
// whether the key was reported recently and leaves the rest to the background.
func (s *Server) lowBalance(a indexer.BalanceAlert) {
	s.notifyMu.Lock()
	defer s.notifyMu.Unlock()
	if s.stopCtx.Err() != nil || a.Served && len(s.notifyQuiet) == 0 {
		return
	}
	// Models that share a service and key share the balance.
	host := a.URL
	if u, err := url.Parse(a.URL); err == nil && u.Host != "" {
		host = strings.ToLower(u.Host)
	}
	id := s.apiKeyID(host + "\x00" + a.Key)
	state, now, model := s.notifyQuiet[id], time.Now(), a.Kind+" "+a.Model
	if a.Served {
		if state == nil || state.model != model || now.Sub(state.refused) < notifyRecovery {
			return
		}
		delete(s.notifyQuiet, id)
		if state.redisKey != "" {
			s.bgWG.Add(1)
			go func() {
				defer s.bgWG.Done()
				s.forgetNotified(s.stopCtx, state.redisKey)
			}()
		}
		return
	}
	if state == nil {
		state = &notifyState{}
		s.notifyQuiet[id] = state
	}
	state.refused, state.model = now, model
	if now.Before(state.next) {
		return
	}
	state.next = now.Add(notifyRetry)
	s.bgWG.Add(1)
	go func() {
		defer s.bgWG.Done()
		wait, redisKey := s.reportLowBalance(s.stopCtx, id, host, a)
		s.notifyMu.Lock()
		defer s.notifyMu.Unlock()
		state.redisKey = redisKey
		if wait > 0 {
			state.next = time.Now().Add(wait)
		}
	}()
}

func (s *Server) forgetNotified(ctx context.Context, redisKey string) {
	if !s.redisUsable() {
		return
	}
	rctx, cancel := redisCtx(ctx)
	defer cancel()
	if err := s.redis.Del(rctx, redisKey).Err(); err != nil {
		s.noteRedisError(ctx, "notify", err)
	}
}

// reportLowBalance sends the alert to every enabled channel and returns how
// long to stay quiet about this key, where 0 keeps the short retry, and the
// Redis key that keeps the other instances quiet.
func (s *Server) reportLowBalance(ctx context.Context, id, host string, a indexer.BalanceAlert) (time.Duration, string) {
	s.logger.Warn("model service is out of balance", "service", host, "kind", a.Kind, "model", a.Model, "detail", a.Detail)
	channels, hours, err := s.notifyChannels(ctx)
	if err != nil {
		s.logger.Warn("notification settings lookup failed", "error", err)
		return 0, ""
	}
	channels = slices.DeleteFunc(channels, func(c notifyChannel) bool { return !c.Enabled })
	if len(channels) == 0 {
		return 0, ""
	}
	interval := time.Duration(hours) * time.Hour
	// With Redis the other instances, and this one after a restart, stay
	// quiet too.
	redisKey := ""
	if s.redisUsable() {
		key := fmt.Sprintf("%snotify:%d:%s", redisKeyPrefix, hours, id)
		rctx, cancel := redisCtx(ctx)
		first, err := s.redis.SetNX(rctx, key, "1", interval).Result()
		cancel()
		if err != nil {
			s.noteRedisError(ctx, "notify", err)
		} else if !first {
			return 0, key
		} else {
			redisKey = key
		}
	}

	kind := map[string]string{"embedding": "嵌入模型", "reranker": "重排模型", "language": "语言模型", "organizer": "整理模型"}[a.Kind]
	again := fmt.Sprintf("%d 小时", hours)
	if hours >= 24 {
		again = fmt.Sprintf("%d 天", hours/24)
	}
	lines := []string{"服务：" + host + "（" + kind + "）", "模型：" + a.Model}
	if a.Key != "" {
		lines = append(lines, "密钥："+maskAPIKey(a.Key))
	}
	lines = append(lines,
		"返回："+a.Detail,
		"时间："+time.Now().In(store.QuotaZone).Format("2006-01-02 15:04:05"),
		"请充值或更换密钥。问题未解决时，"+again+"后再次提醒。")
	text := strings.Join(lines, "\n")

	var wg sync.WaitGroup
	failures := make([]error, len(channels))
	for i, c := range channels {
		wg.Add(1)
		go func() {
			defer wg.Done()
			failures[i] = c.push(ctx, "BCE 模型服务余额不足", text)
		}()
	}
	wg.Wait()
	sent := 0
	for i, c := range channels {
		result, details := "success", map[string]any{"type": c.Type, "name": c.Name, "service": host, "model": a.Model}
		if err := failures[i]; err != nil {
			s.logger.Warn("notification failed", "channel", c.ID, "type", c.Type, "error", err)
			result, details["error"] = "failure", err.Error()
		} else {
			sent++
		}
		s.audit(ctx, domain.User{Username: "system"}, "notify_channel.send", "notify_channel", c.ID, result, details)
	}
	if sent > 0 {
		return interval, redisKey
	}
	if redisKey != "" {
		s.forgetNotified(ctx, redisKey)
	}
	return 0, ""
}

func (c notifyChannel) push(ctx context.Context, title, text string) error {
	kind, ok := notifyKinds[c.Type]
	if !ok {
		return errors.New("unknown notification channel type")
	}
	f := map[string]string{}
	for _, field := range kind.fields {
		f[field.key] = kind.value(c.Fields, field.key)
	}
	ctx, cancel := context.WithTimeout(ctx, notifyTimeout)
	defer cancel()
	return kind.send(ctx, f, title, text)
}

func sendBark(ctx context.Context, f map[string]string, title, text string) error {
	return postNotify(ctx, strings.TrimRight(f["server"], "/")+"/push", map[string]any{"device_key": f["device_key"], "title": title, "body": text, "group": "BCE"}, "code", "200")
}

func sendPushPlus(ctx context.Context, f map[string]string, title, text string) error {
	body := map[string]any{"token": f["token"], "title": title, "content": text, "template": "txt"}
	if f["topic"] != "" {
		body["topic"] = f["topic"]
	}
	return postNotify(ctx, "https://www.pushplus.plus/send", body, "code", "200")
}

var (
	serverChan3RE   = regexp.MustCompile(`^sctp(\d+)t`)
	serverChanMaxRE = regexp.MustCompile(`^scx-([0-9A-Za-z]+)-`)
)

// sendServerChan picks the address by the SendKey, whose prefix names the
// product (Turbo, 3 or Max).
func sendServerChan(ctx context.Context, f map[string]string, title, text string) error {
	key := f["sendkey"]
	address := "https://sctapi.ftqq.com/"
	if m := serverChan3RE.FindStringSubmatch(key); m != nil {
		address = "https://" + m[1] + ".push.ft07.com/send/"
	} else if m := serverChanMaxRE.FindStringSubmatch(key); m != nil {
		address = "https://" + m[1] + ".max.ft07.com/"
	}
	// The text is Markdown there: a line break takes an empty line.
	return postNotify(ctx, address+url.PathEscape(key)+".send", map[string]any{"title": title, "desp": strings.ReplaceAll(text, "\n", "\n\n")}, "code", "0")
}

func sendTelegram(ctx context.Context, f map[string]string, title, text string) error {
	return postNotify(ctx, strings.TrimRight(f["server"], "/")+"/bot"+url.PathEscape(f["bot_token"])+"/sendMessage", map[string]any{"chat_id": f["chat_id"], "text": title + "\n\n" + text}, "ok", "true")
}

func sendWeCom(ctx context.Context, f map[string]string, title, text string) error {
	return postNotify(ctx, f["webhook"], map[string]any{"msgtype": "text", "text": map[string]string{"content": title + "\n\n" + text}}, "errcode", "0")
}

func sendDingTalk(ctx context.Context, f map[string]string, title, text string) error {
	address := f["webhook"]
	if secret := f["secret"]; secret != "" {
		u, err := url.Parse(address)
		if err != nil {
			return errors.New("invalid webhook address")
		}
		stamp := strconv.FormatInt(time.Now().UnixMilli(), 10)
		q := u.Query()
		q.Set("timestamp", stamp)
		q.Set("sign", hmacBase64(secret, stamp+"\n"+secret))
		u.RawQuery = q.Encode()
		address = u.String()
	}
	return postNotify(ctx, address, map[string]any{"msgtype": "text", "text": map[string]string{"content": title + "\n\n" + text}}, "errcode", "0")
}

func sendFeishu(ctx context.Context, f map[string]string, title, text string) error {
	body := map[string]any{"msg_type": "text", "content": map[string]string{"text": title + "\n\n" + text}}
	if secret := f["secret"]; secret != "" {
		// Unlike DingTalk: seconds, and the text to sign is the HMAC key.
		stamp := strconv.FormatInt(time.Now().Unix(), 10)
		body["timestamp"], body["sign"] = stamp, hmacBase64(stamp+"\n"+secret, "")
	}
	return postNotify(ctx, f["webhook"], body, "code", "0")
}

func sendWebhook(ctx context.Context, f map[string]string, title, text string) error {
	return postNotify(ctx, f["webhook"], map[string]any{"title": title, "content": text}, "", "")
}

func hmacBase64(key, text string) string {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(text))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// postNotify sends one message. These services answer 200 for most failures,
// so the answer's field must hold want; an empty field accepts any 2xx.
func postNotify(ctx context.Context, address string, body any, field, want string) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(raw))
	if err != nil {
		return errors.New("invalid channel address")
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := indexer.ServiceHTTP().Do(req)
	if err != nil {
		// The error text of net/http has the address, which holds the key.
		var withURL *url.Error
		if errors.As(err, &withURL) {
			err = withURL.Err
		}
		return err
	}
	defer resp.Body.Close()
	accepted := resp.StatusCode >= 200 && resp.StatusCode < 300
	if field == "" && accepted {
		return nil
	}
	var out map[string]any
	dec := json.NewDecoder(io.LimitReader(resp.Body, 64<<10))
	dec.UseNumber()
	_ = dec.Decode(&out)
	if field != "" && accepted && infoField(out, field) == want {
		return nil
	}
	reason := ""
	for _, key := range []string{"description", "errmsg", "message", "msg", "error", "info"} {
		if reason = infoField(out, key); reason != "" {
			break
		}
	}
	// PushPlus keeps the actual reason in data.
	if data := infoField(out, "data"); data != "" {
		reason = strings.TrimSpace(reason + " " + data)
	}
	if r := []rune(reason); len(r) > 200 {
		reason = string(r[:200]) + "…"
	}
	return errors.New(strings.TrimSpace(fmt.Sprintf("HTTP %d %s", resp.StatusCode, reason)))
}
