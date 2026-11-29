package messenger

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"

	"yukideck/internal/core/httpx"
)

const (
	PushFormatStandard = "standard"
	PushFormatFeishu   = "feishu"
	PushFormatDingTalk = "dingtalk"
	PushFormatWeCom    = "wecom"
	PushFormatDiscord  = "discord"
	PushFormatSlack    = "slack"
)

var (
	pushTitleKeys   = []string{"title", "subject"}
	pushContentKeys = []string{"content", "text", "body", "message", "msg", "description", "desp"}
)

type pushFormatAdapter struct {
	info          PushFormatInfo
	parse         func(w http.ResponseWriter, r *http.Request, maxBodyBytes int64) (Message, error)
	writeResponse func(w http.ResponseWriter, r *http.Request, deliveries []DeliveryResult)
}

var pushFormatAdapters = []pushFormatAdapter{
	{
		info: PushFormatInfo{
			Key:         PushFormatStandard,
			DisplayName: "标准格式",
			Description: "YukiDeck 原生协议，支持 GET Query 与 POST 扁平 JSON / Form / 纯文本",
			ExampleJSON: `{"title":"通知","content":"Hello from YukiDeck"}`,
			SupportsGET: true,
		},
		parse: parseStandardPushRequest,
		writeResponse: func(w http.ResponseWriter, _ *http.Request, deliveries []DeliveryResult) {
			httpx.JSON(w, http.StatusOK, map[string]any{
				"ok":         true,
				"deliveries": deliveries,
			})
		},
	},
	{
		info: PushFormatInfo{
			Key:         PushFormatFeishu,
			DisplayName: "飞书机器人",
			Description: "兼容飞书自定义机器人 Webhook v2（POST JSON：text / post / interactive，响应 code=0）",
			ExampleJSON: `{"msg_type":"text","content":{"text":"Hello from YukiDeck"}}`,
			SupportsGET: false,
		},
		parse: parseFeishuPushRequest,
		writeResponse: func(w http.ResponseWriter, _ *http.Request, _ []DeliveryResult) {
			httpx.JSON(w, http.StatusOK, map[string]any{
				"code": 0,
				"msg":  "success",
				"data": map[string]any{},
			})
		},
	},
	{
		info: PushFormatInfo{
			Key:         PushFormatDingTalk,
			DisplayName: "钉钉机器人",
			Description: "兼容钉钉自定义机器人 Webhook（POST JSON：text / markdown / link / actionCard / feedCard，响应 errcode=0）",
			ExampleJSON: `{"msgtype":"text","text":{"content":"Hello from YukiDeck"}}`,
			SupportsGET: false,
		},
		parse: parseDingTalkPushRequest,
		writeResponse: func(w http.ResponseWriter, _ *http.Request, _ []DeliveryResult) {
			httpx.JSON(w, http.StatusOK, map[string]any{
				"errcode": 0,
				"errmsg":  "ok",
			})
		},
	},
	{
		info: PushFormatInfo{
			Key:         PushFormatWeCom,
			DisplayName: "企业微信机器人",
			Description: "兼容企业微信群机器人 Webhook（POST JSON：text / markdown / markdown_v2 / news，响应 errcode=0）",
			ExampleJSON: `{"msgtype":"text","text":{"content":"Hello from YukiDeck"}}`,
			SupportsGET: false,
		},
		parse: parseWeComPushRequest,
		writeResponse: func(w http.ResponseWriter, _ *http.Request, _ []DeliveryResult) {
			httpx.JSON(w, http.StatusOK, map[string]any{
				"errcode": 0,
				"errmsg":  "ok",
			})
		},
	},
	{
		info: PushFormatInfo{
			Key:         PushFormatDiscord,
			DisplayName: "Discord Webhook",
			Description: "兼容 Discord Execute Webhook（POST JSON：content / embeds，默认响应 204，?wait=true 返回 200）",
			ExampleJSON: `{"content":"Hello from YukiDeck"}`,
			SupportsGET: false,
		},
		parse: parseDiscordPushRequest,
		writeResponse: func(w http.ResponseWriter, r *http.Request, deliveries []DeliveryResult) {
			if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("wait")), "true") {
				httpx.JSON(w, http.StatusOK, map[string]any{
					"ok":         true,
					"deliveries": deliveries,
				})
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusNoContent)
		},
	},
	{
		info: PushFormatInfo{
			Key:         PushFormatSlack,
			DisplayName: "Slack Webhook",
			Description: "兼容 Slack Incoming Webhook（POST JSON 或 payload 表单：text / attachments / blocks，响应纯文本 ok）",
			ExampleJSON: `{"text":"Hello from YukiDeck"}`,
			SupportsGET: false,
		},
		parse: parseSlackPushRequest,
		writeResponse: func(w http.ResponseWriter, _ *http.Request, _ []DeliveryResult) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		},
	},
}

func ListPushFormats() []PushFormatInfo {
	out := make([]PushFormatInfo, 0, len(pushFormatAdapters))
	for _, a := range pushFormatAdapters {
		out = append(out, a.info)
	}
	return out
}

func getPushFormatAdapter(key string) (*pushFormatAdapter, bool) {
	normalized := strings.ToLower(strings.TrimSpace(key))
	if normalized == "" {
		normalized = PushFormatStandard
	}
	for i := range pushFormatAdapters {
		if pushFormatAdapters[i].info.Key == normalized {
			return &pushFormatAdapters[i], true
		}
	}
	return nil, false
}

func normalizePushFormat(key string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(key))
	if normalized == "" {
		return PushFormatStandard, nil
	}
	if _, ok := getPushFormatAdapter(normalized); !ok {
		return "", httpx.BadRequest("不支持的兼容协议格式: " + key)
	}
	return normalized, nil
}

// --- 1. Standard (YukiDeck Native) ---

func parseStandardPushRequest(w http.ResponseWriter, r *http.Request, maxBodyBytes int64) (Message, error) {
	q := r.URL.Query()
	msg := Message{
		Title:   firstQueryValue(q, pushTitleKeys...),
		Content: firstQueryValue(q, pushContentKeys...),
	}
	if r.Method != http.MethodPost {
		return msg, nil
	}

	mediaType := parseMediaType(r.Header.Get("Content-Type"))

	if mediaType == "multipart/form-data" {
		if r.ContentLength > maxBodyBytes {
			return Message{}, httpx.PayloadTooLarge("请求体超出服务器允许大小上限")
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		if err := r.ParseMultipartForm(maxBodyBytes); err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				return Message{}, httpx.PayloadTooLarge("请求体超出服务器允许大小上限")
			}
			return Message{}, httpx.BadRequest("表单解析失败")
		}
		mergeMessage(&msg, Message{
			Title:   firstQueryValue(r.PostForm, pushTitleKeys...),
			Content: firstQueryValue(r.PostForm, pushContentKeys...),
		})
		return msg, nil
	}

	raw, err := readBoundedBody(w, r, maxBodyBytes)
	if err != nil {
		return Message{}, err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return msg, nil
	}

	switch {
	case mediaType == "" || mediaType == "application/json" || strings.HasSuffix(mediaType, "+json"):
		bodyMsg, err := parseStandardFlatJSON(trimmed)
		if err != nil {
			return Message{}, err
		}
		mergeMessage(&msg, bodyMsg)
	case mediaType == "application/x-www-form-urlencoded":
		vals, err := url.ParseQuery(string(raw))
		if err != nil {
			if trimmed[0] == '{' {
				bodyMsg, jsonErr := parseStandardFlatJSON(trimmed)
				if jsonErr == nil {
					mergeMessage(&msg, bodyMsg)
					return msg, nil
				}
			}
			return Message{}, httpx.BadRequest("表单解析失败")
		}
		formMsg := Message{
			Title:   firstQueryValue(vals, pushTitleKeys...),
			Content: firstQueryValue(vals, pushContentKeys...),
		}
		if formMsg.Title == "" && formMsg.Content == "" && trimmed[0] == '{' {
			if bodyMsg, jsonErr := parseStandardFlatJSON(trimmed); jsonErr == nil {
				mergeMessage(&msg, bodyMsg)
				return msg, nil
			}
		}
		mergeMessage(&msg, formMsg)
	case mediaType == "text/plain" || mediaType == "text/markdown":
		msg.Content = string(trimmed)
	}

	return msg, nil
}

func parseStandardFlatJSON(raw []byte) (Message, error) {
	obj, err := decodeJSONObject(raw)
	if err != nil {
		return Message{}, err
	}
	var msg Message
	for _, k := range pushTitleKeys {
		if v, ok := lookupKey(obj, k); ok {
			if s, err := strictScalarString(k, v); err != nil {
				return Message{}, err
			} else if s != "" {
				msg.Title = s
				break
			}
		}
	}
	for _, k := range pushContentKeys {
		if v, ok := lookupKey(obj, k); ok {
			if s, err := strictScalarString(k, v); err != nil {
				return Message{}, err
			} else if s != "" {
				msg.Content = s
				break
			}
		}
	}
	return msg, nil
}

// --- 2. Feishu Custom Bot Webhook (v2) ---

func parseFeishuPushRequest(w http.ResponseWriter, r *http.Request, maxBodyBytes int64) (Message, error) {
	if err := requirePOST(r, "飞书机器人"); err != nil {
		return Message{}, err
	}
	obj, err := readJSONObjectBody(w, r, maxBodyBytes)
	if err != nil {
		return Message{}, err
	}
	msgType := stringField(obj, "msg_type")
	switch msgType {
	case "text":
		contentObj := mapField(obj, "content")
		if contentObj == nil {
			return Message{}, httpx.BadRequest("飞书 text 消息缺少 content 对象")
		}
		return Message{Content: stringField(contentObj, "text")}, nil
	case "post":
		contentObj := mapField(obj, "content")
		if contentObj == nil {
			return Message{}, httpx.BadRequest("飞书 post 消息缺少 content 对象")
		}
		postObj := mapField(contentObj, "post")
		if postObj == nil {
			return Message{}, httpx.BadRequest("飞书 post 消息缺少 content.post 对象")
		}
		return extractFeishuPost(postObj), nil
	case "interactive":
		cardObj := mapField(obj, "card")
		if cardObj == nil {
			return Message{}, httpx.BadRequest("飞书 interactive 消息缺少 card 对象")
		}
		return extractFeishuCard(cardObj), nil
	default:
		return Message{}, httpx.BadRequest("飞书协议需要有效的 msg_type（支持 text、post、interactive）")
	}
}

func extractFeishuPost(postObj map[string]any) Message {
	var localeObj map[string]any
	for _, preferred := range []string{"zh_cn", "en_us", "ja_jp"} {
		if m := mapField(postObj, preferred); m != nil {
			localeObj = m
			break
		}
	}
	if localeObj == nil {
		for _, v := range postObj {
			if m, ok := v.(map[string]any); ok {
				localeObj = m
				break
			}
		}
	}
	if localeObj == nil {
		return Message{}
	}

	out := Message{Title: stringField(localeObj, "title")}
	if paragraphs, ok := localeObj["content"].([]any); ok {
		var lines []string
		for _, p := range paragraphs {
			elems, ok := p.([]any)
			if !ok {
				continue
			}
			var sb strings.Builder
			for _, elem := range elems {
				em, ok := elem.(map[string]any)
				if !ok {
					continue
				}
				tag := stringField(em, "tag")
				text, _ := em["text"].(string)
				href := stringField(em, "href")
				switch {
				case tag == "at":
					name := stringField(em, "user_name")
					if name == "" {
						name = stringField(em, "user_id")
					}
					if name != "" {
						sb.WriteString("@")
						sb.WriteString(name)
					}
				case strings.TrimSpace(text) != "" && href != "":
					sb.WriteString(text)
					sb.WriteString(" (")
					sb.WriteString(href)
					sb.WriteString(")")
				case text != "":
					sb.WriteString(text)
				case href != "":
					sb.WriteString(href)
				}
			}
			if line := strings.TrimSpace(sb.String()); line != "" {
				lines = append(lines, line)
			}
		}
		out.Content = strings.Join(lines, "\n")
	}
	return out
}

func extractFeishuCard(card map[string]any) Message {
	var out Message
	if headerObj := mapField(card, "header"); headerObj != nil {
		if titleObj := mapField(headerObj, "title"); titleObj != nil {
			out.Title = stringField(titleObj, "content")
		} else {
			out.Title = stringField(headerObj, "title")
		}
	}

	var parts []string
	if elems, ok := card["elements"].([]any); ok {
		for _, elem := range elems {
			em, ok := elem.(map[string]any)
			if !ok {
				continue
			}
			if s := stringField(em, "content"); s != "" {
				parts = append(parts, s)
			}
			if textObj := mapField(em, "text"); textObj != nil {
				if s := stringField(textObj, "content"); s != "" {
					parts = append(parts, s)
				}
			}
			if fields, ok := em["fields"].([]any); ok {
				for _, f := range fields {
					fm, ok := f.(map[string]any)
					if !ok {
						continue
					}
					if textObj := mapField(fm, "text"); textObj != nil {
						if s := stringField(textObj, "content"); s != "" {
							parts = append(parts, s)
						}
					}
				}
			}
		}
	}
	out.Content = strings.Join(parts, "\n")
	return out
}

// --- 3. DingTalk Custom Bot Webhook ---

func parseDingTalkPushRequest(w http.ResponseWriter, r *http.Request, maxBodyBytes int64) (Message, error) {
	if err := requirePOST(r, "钉钉机器人"); err != nil {
		return Message{}, err
	}
	obj, err := readJSONObjectBody(w, r, maxBodyBytes)
	if err != nil {
		return Message{}, err
	}
	msgType := stringField(obj, "msgtype")
	switch msgType {
	case "text":
		sub := mapField(obj, "text")
		if sub == nil {
			return Message{}, httpx.BadRequest("钉钉 text 消息缺少 text 对象")
		}
		return Message{Content: stringField(sub, "content")}, nil
	case "markdown":
		sub := mapField(obj, "markdown")
		if sub == nil {
			return Message{}, httpx.BadRequest("钉钉 markdown 消息缺少 markdown 对象")
		}
		return Message{
			Title:   stringField(sub, "title"),
			Content: stringField(sub, "text"),
		}, nil
	case "link":
		sub := mapField(obj, "link")
		if sub == nil {
			return Message{}, httpx.BadRequest("钉钉 link 消息缺少 link 对象")
		}
		content := stringField(sub, "text")
		if u := stringField(sub, "messageUrl"); u != "" {
			if content != "" {
				content += "\n" + u
			} else {
				content = u
			}
		}
		return Message{
			Title:   stringField(sub, "title"),
			Content: content,
		}, nil
	case "actionCard":
		sub := mapField(obj, "actionCard")
		if sub == nil {
			return Message{}, httpx.BadRequest("钉钉 actionCard 消息缺少 actionCard 对象")
		}
		content := stringField(sub, "text")
		if u := stringField(sub, "singleURL"); u != "" {
			if content != "" {
				content += "\n" + u
			} else {
				content = u
			}
		}
		return Message{
			Title:   stringField(sub, "title"),
			Content: content,
		}, nil
	case "feedCard":
		sub := mapField(obj, "feedCard")
		if sub == nil {
			return Message{}, httpx.BadRequest("钉钉 feedCard 消息缺少 feedCard 对象")
		}
		links, _ := sub["links"].([]any)
		var blocks []string
		for _, item := range links {
			lm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			m := Message{
				Title:   stringField(lm, "title"),
				Content: stringField(lm, "messageURL"),
			}
			if b := formatMessageBlock(m); b != "" {
				blocks = append(blocks, b)
			}
		}
		return Message{Content: strings.Join(blocks, "\n\n")}, nil
	default:
		return Message{}, httpx.BadRequest("钉钉协议需要有效的 msgtype（支持 text、markdown、link、actionCard、feedCard）")
	}
}

// --- 4. WeCom Group Bot Webhook ---

func parseWeComPushRequest(w http.ResponseWriter, r *http.Request, maxBodyBytes int64) (Message, error) {
	if err := requirePOST(r, "企业微信机器人"); err != nil {
		return Message{}, err
	}
	obj, err := readJSONObjectBody(w, r, maxBodyBytes)
	if err != nil {
		return Message{}, err
	}
	msgType := stringField(obj, "msgtype")
	switch msgType {
	case "text":
		sub := mapField(obj, "text")
		if sub == nil {
			return Message{}, httpx.BadRequest("企业微信 text 消息缺少 text 对象")
		}
		return Message{Content: stringField(sub, "content")}, nil
	case "markdown":
		sub := mapField(obj, "markdown")
		if sub == nil {
			return Message{}, httpx.BadRequest("企业微信 markdown 消息缺少 markdown 对象")
		}
		return Message{Content: stringField(sub, "content")}, nil
	case "markdown_v2":
		sub := mapField(obj, "markdown_v2")
		if sub == nil {
			return Message{}, httpx.BadRequest("企业微信 markdown_v2 消息缺少 markdown_v2 对象")
		}
		return Message{Content: stringField(sub, "content")}, nil
	case "news":
		sub := mapField(obj, "news")
		if sub == nil {
			return Message{}, httpx.BadRequest("企业微信 news 消息缺少 news 对象")
		}
		return extractWeComNews(sub), nil
	default:
		return Message{}, httpx.BadRequest("企业微信协议需要有效的 msgtype（支持 text、markdown、markdown_v2、news）")
	}
}

func extractWeComNews(news map[string]any) Message {
	arts, ok := news["articles"].([]any)
	if !ok || len(arts) == 0 {
		return Message{}
	}
	var parsed []Message
	for _, item := range arts {
		am, ok := item.(map[string]any)
		if !ok {
			continue
		}
		content := stringField(am, "description")
		if u := stringField(am, "url"); u != "" {
			if content != "" {
				content += "\n" + u
			} else {
				content = u
			}
		}
		m := Message{
			Title:   stringField(am, "title"),
			Content: content,
		}
		if m.Title != "" || m.Content != "" {
			parsed = append(parsed, m)
		}
	}
	if len(parsed) == 0 {
		return Message{}
	}
	if len(parsed) == 1 {
		return parsed[0]
	}
	blocks := make([]string, 0, len(parsed))
	for _, m := range parsed {
		blocks = append(blocks, formatMessageBlock(m))
	}
	return Message{Content: strings.Join(blocks, "\n\n")}
}

// --- 5. Discord Execute Webhook ---

func parseDiscordPushRequest(w http.ResponseWriter, r *http.Request, maxBodyBytes int64) (Message, error) {
	if err := requirePOST(r, "Discord Webhook"); err != nil {
		return Message{}, err
	}
	obj, err := readJSONObjectBody(w, r, maxBodyBytes)
	if err != nil {
		return Message{}, err
	}

	msg := Message{Content: stringField(obj, "content")}
	if embeds, ok := obj["embeds"].([]any); ok {
		appendRichSection(&msg, extractDiscordEmbeds(embeds))
	}
	return msg, nil
}

func extractDiscordEmbeds(embeds []any) Message {
	var parsed []Message
	for _, item := range embeds {
		em, ok := item.(map[string]any)
		if !ok {
			continue
		}
		var m Message
		m.Title = stringField(em, "title")
		var lines []string
		if s := stringField(em, "description"); s != "" {
			lines = append(lines, s)
		}
		if fields, ok := em["fields"].([]any); ok {
			for _, f := range fields {
				fm, ok := f.(map[string]any)
				if !ok {
					continue
				}
				name := stringField(fm, "name")
				val := stringField(fm, "value")
				switch {
				case name != "" && val != "":
					lines = append(lines, name+": "+val)
				case val != "":
					lines = append(lines, val)
				case name != "":
					lines = append(lines, name)
				}
			}
		}
		if u := stringField(em, "url"); u != "" {
			lines = append(lines, u)
		}
		m.Content = strings.Join(lines, "\n")
		if m.Title != "" || m.Content != "" {
			parsed = append(parsed, m)
		}
	}
	if len(parsed) == 0 {
		return Message{}
	}
	if len(parsed) == 1 {
		return parsed[0]
	}
	blocks := make([]string, 0, len(parsed))
	for _, m := range parsed {
		blocks = append(blocks, formatMessageBlock(m))
	}
	return Message{Content: strings.Join(blocks, "\n\n")}
}

// --- 6. Slack Incoming Webhook ---

func parseSlackPushRequest(w http.ResponseWriter, r *http.Request, maxBodyBytes int64) (Message, error) {
	if err := requirePOST(r, "Slack Webhook"); err != nil {
		return Message{}, err
	}
	raw, err := readBoundedBody(w, r, maxBodyBytes)
	if err != nil {
		return Message{}, err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return Message{}, httpx.BadRequest("请求体不能为空")
	}

	mediaType := parseMediaType(r.Header.Get("Content-Type"))
	jsonBytes := trimmed
	if mediaType == "application/x-www-form-urlencoded" {
		vals, err := url.ParseQuery(string(raw))
		if err != nil {
			return Message{}, httpx.BadRequest("Slack 表单解析失败")
		}
		payloadStr := strings.TrimSpace(vals.Get("payload"))
		if payloadStr == "" {
			return Message{}, httpx.BadRequest("Slack 表单缺少 payload 字段")
		}
		jsonBytes = []byte(payloadStr)
	}

	obj, err := decodeJSONObject(jsonBytes)
	if err != nil {
		return Message{}, err
	}

	msg := Message{Content: stringField(obj, "text")}
	if atts, ok := obj["attachments"].([]any); ok {
		appendRichSection(&msg, extractSlackAttachments(atts))
	}
	if msg.Title == "" && msg.Content == "" {
		if blocks, ok := obj["blocks"].([]any); ok {
			mergeMessage(&msg, extractSlackBlocks(blocks))
		}
	}
	return msg, nil
}

func extractSlackAttachments(atts []any) Message {
	var parsed []Message
	for _, item := range atts {
		am, ok := item.(map[string]any)
		if !ok {
			continue
		}
		m := Message{Title: stringField(am, "title")}
		var lines []string
		text := stringField(am, "text")
		if text == "" {
			text = stringField(am, "fallback")
		}
		if text != "" {
			lines = append(lines, text)
		}
		if fields, ok := am["fields"].([]any); ok {
			for _, f := range fields {
				fm, ok := f.(map[string]any)
				if !ok {
					continue
				}
				ft := stringField(fm, "title")
				val := stringField(fm, "value")
				switch {
				case ft != "" && val != "":
					lines = append(lines, ft+": "+val)
				case val != "":
					lines = append(lines, val)
				case ft != "":
					lines = append(lines, ft)
				}
			}
		}
		m.Content = strings.Join(lines, "\n")
		if m.Title != "" || m.Content != "" {
			parsed = append(parsed, m)
		}
	}
	if len(parsed) == 0 {
		return Message{}
	}
	if len(parsed) == 1 {
		return parsed[0]
	}
	blocks := make([]string, 0, len(parsed))
	for _, m := range parsed {
		blocks = append(blocks, formatMessageBlock(m))
	}
	return Message{Content: strings.Join(blocks, "\n\n")}
}

func extractSlackBlocks(blocks []any) Message {
	var out Message
	var lines []string
	for _, b := range blocks {
		bm, ok := b.(map[string]any)
		if !ok {
			continue
		}
		blockType := strings.ToLower(stringField(bm, "type"))
		if textObj := mapField(bm, "text"); textObj != nil {
			if s := stringField(textObj, "text"); s != "" {
				if blockType == "header" && out.Title == "" {
					out.Title = s
				} else {
					lines = append(lines, s)
				}
			}
		}
		if fields, ok := bm["fields"].([]any); ok {
			for _, f := range fields {
				if fm, ok := f.(map[string]any); ok {
					if s := stringField(fm, "text"); s != "" {
						lines = append(lines, s)
					}
				}
			}
		}
	}
	out.Content = strings.Join(lines, "\n")
	return out
}

// --- Common Helpers ---

func requirePOST(r *http.Request, label string) error {
	if r.Method != http.MethodPost {
		return &httpx.AppError{
			Status:  http.StatusMethodNotAllowed,
			Code:    "method_not_allowed",
			Message: fmt.Sprintf("%s 协议仅支持 POST 请求", label),
		}
	}
	return nil
}

func parseMediaType(contentType string) string {
	ct := strings.TrimSpace(contentType)
	if ct == "" {
		return ""
	}
	if mt, _, err := mime.ParseMediaType(ct); err == nil {
		return strings.ToLower(mt)
	}
	return strings.ToLower(ct)
}

func readBoundedBody(w http.ResponseWriter, r *http.Request, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = 1 << 20
	}
	if r.ContentLength > maxBytes {
		return nil, httpx.PayloadTooLarge("请求体超出服务器允许大小上限")
	}
	if r.Body == nil {
		return nil, nil
	}
	reader := http.MaxBytesReader(w, r.Body, maxBytes)
	raw, err := io.ReadAll(reader)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return nil, httpx.PayloadTooLarge("请求体超出服务器允许大小上限")
		}
		return nil, httpx.BadRequest("读取请求体失败")
	}
	return raw, nil
}

func readJSONObjectBody(w http.ResponseWriter, r *http.Request, maxBodyBytes int64) (map[string]any, error) {
	raw, err := readBoundedBody(w, r, maxBodyBytes)
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, httpx.BadRequest("请求体不能为空")
	}
	return decodeJSONObject(trimmed)
}

func decodeJSONObject(raw []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var root any
	if err := dec.Decode(&root); err != nil {
		return nil, httpx.BadRequest("JSON 格式无效: " + err.Error())
	}
	obj, ok := root.(map[string]any)
	if !ok {
		return nil, httpx.BadRequest("JSON 格式无效: 请求体必须为 JSON 对象")
	}
	return obj, nil
}

func strictScalarString(field string, v any) (string, error) {
	if v == nil {
		return "", nil
	}
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x), nil
	case json.Number:
		return strings.TrimSpace(x.String()), nil
	case bool:
		return fmt.Sprint(x), nil
	default:
		return "", httpx.BadRequest(fmt.Sprintf("JSON 字段 %s 必须为字符串或标量（如需飞书/钉钉/企业微信等嵌套协议，请在终结点中开启对应的兼容性配置）", field))
	}
}

func stringField(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case json.Number:
		return strings.TrimSpace(x.String())
	case bool:
		return fmt.Sprint(x)
	default:
		return ""
	}
}

func mapField(m map[string]any, key string) map[string]any {
	v, ok := m[key]
	if !ok {
		return nil
	}
	sub, _ := v.(map[string]any)
	return sub
}

func lookupKey(m map[string]any, key string) (any, bool) {
	if v, ok := m[key]; ok {
		return v, true
	}
	for k, v := range m {
		if strings.EqualFold(k, key) {
			return v, true
		}
	}
	return nil, false
}

func firstQueryValue(vals url.Values, keys ...string) string {
	for _, k := range keys {
		if s := strings.TrimSpace(vals.Get(k)); s != "" {
			return s
		}
	}
	return ""
}

func mergeMessage(dst *Message, src Message) {
	if src.Title != "" {
		dst.Title = src.Title
	}
	if src.Content != "" {
		dst.Content = src.Content
	}
}

func appendRichSection(dst *Message, rich Message) {
	if rich.Title == "" && rich.Content == "" {
		return
	}
	if dst.Title == "" && rich.Title != "" {
		dst.Title = rich.Title
		rich.Title = ""
	}
	section := formatMessageBlock(rich)
	if section == "" {
		return
	}
	if dst.Content == "" {
		dst.Content = section
	} else {
		dst.Content += "\n\n" + section
	}
}

func formatMessageBlock(m Message) string {
	switch {
	case m.Title != "" && m.Content != "":
		return m.Title + "\n" + m.Content
	case m.Title != "":
		return m.Title
	default:
		return m.Content
	}
}
