package messenger

import (
	"bytes"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"yukideck/internal/core/httpx"
)

func TestPushFormatAdapters_Parse(t *testing.T) {
	tests := []struct {
		name        string
		format      string
		method      string
		url         string
		contentType string
		body        string
		want        Message
		wantStatus  int
	}{
		// --- standard ---
		{
			name:        "standard flat json",
			format:      PushFormatStandard,
			method:      http.MethodPost,
			url:         "/push",
			contentType: "application/json",
			body:        `{"title":"服务器告警","content":"CPU 占用 95%"}`,
			want:        Message{Title: "服务器告警", Content: "CPU 占用 95%"},
		},
		{
			name:        "standard aliases subject and message",
			format:      PushFormatStandard,
			method:      http.MethodPost,
			url:         "/push",
			contentType: "application/json; charset=utf-8",
			body:        `{"subject":"Backup","message":"Done"}`,
			want:        Message{Title: "Backup", Content: "Done"},
		},
		{
			name:        "standard scalar numeric content",
			format:      PushFormatStandard,
			method:      http.MethodPost,
			url:         "/push",
			contentType: "application/json",
			body:        `{"title":"Code","content":404}`,
			want:        Message{Title: "Code", Content: "404"},
		},
		{
			name:        "standard rejects nested object instead of guessing",
			format:      PushFormatStandard,
			method:      http.MethodPost,
			url:         "/push",
			contentType: "application/json",
			body:        `{"msg_type":"text","content":{"text":"任务完成"}}`,
			wantStatus:  http.StatusBadRequest,
		},
		{
			name:        "standard get query",
			format:      PushFormatStandard,
			method:      http.MethodGet,
			url:         "/push?title=NAS&desp=Backup+OK",
			contentType: "",
			body:        "",
			want:        Message{Title: "NAS", Content: "Backup OK"},
		},
		{
			name:        "standard form urlencoded",
			format:      PushFormatStandard,
			method:      http.MethodPost,
			url:         "/push",
			contentType: "application/x-www-form-urlencoded",
			body:        `title=NAS&message=Backup+OK`,
			want:        Message{Title: "NAS", Content: "Backup OK"},
		},
		{
			name:        "standard curl -d flat json without header",
			format:      PushFormatStandard,
			method:      http.MethodPost,
			url:         "/push",
			contentType: "application/x-www-form-urlencoded",
			body:        `{"title":"Curl","content":"Hello"}`,
			want:        Message{Title: "Curl", Content: "Hello"},
		},
		{
			name:        "standard plain text with query title",
			format:      PushFormatStandard,
			method:      http.MethodPost,
			url:         "/push?title=Log",
			contentType: "text/plain; charset=utf-8",
			body:        "line 1\nline 2",
			want:        Message{Title: "Log", Content: "line 1\nline 2"},
		},

		// --- feishu ---
		{
			name:        "feishu text ignores query title (native protocol)",
			format:      PushFormatFeishu,
			method:      http.MethodPost,
			url:         "/push?title=ShouldBeIgnored",
			contentType: "application/json",
			body:        `{"msg_type":"text","content":{"text":"任务执行完成"}}`,
			want:        Message{Title: "", Content: "任务执行完成"},
		},
		{
			name:        "feishu post rich text",
			format:      PushFormatFeishu,
			method:      http.MethodPost,
			url:         "/push",
			contentType: "application/json",
			body:        `{"msg_type":"post","content":{"post":{"zh_cn":{"title":"构建完成","content":[[{"tag":"text","text":"分支 main 成功，"},{"tag":"a","text":"日志","href":"https://ci.example.com/1"}],[{"tag":"at","user_name":"ling"},{"tag":"text","text":" 请查看"}]]}}}}`,
			want:        Message{Title: "构建完成", Content: "分支 main 成功，日志 (https://ci.example.com/1)\n@ling 请查看"},
		},
		{
			name:        "feishu interactive card",
			format:      PushFormatFeishu,
			method:      http.MethodPost,
			url:         "/push",
			contentType: "application/json",
			body:        `{"msg_type":"interactive","card":{"header":{"title":{"tag":"plain_text","content":"磁盘告警"}},"elements":[{"tag":"markdown","content":"根分区 92%"},{"tag":"div","text":{"tag":"lark_md","content":"请及时清理"}}]}}`,
			want:        Message{Title: "磁盘告警", Content: "根分区 92%\n请及时清理"},
		},
		{
			name:        "feishu rejects GET with 405",
			format:      PushFormatFeishu,
			method:      http.MethodGet,
			url:         "/push?content=hi",
			contentType: "",
			body:        "",
			wantStatus:  http.StatusMethodNotAllowed,
		},
		{
			name:        "feishu rejects missing msg_type",
			format:      PushFormatFeishu,
			method:      http.MethodPost,
			url:         "/push",
			contentType: "application/json",
			body:        `{"title":"hi","content":"world"}`,
			wantStatus:  http.StatusBadRequest,
		},

		// --- dingtalk ---
		{
			name:        "dingtalk text ignores query title",
			format:      PushFormatDingTalk,
			method:      http.MethodPost,
			url:         "/push?title=Ignored",
			contentType: "application/json",
			body:        `{"msgtype":"text","text":{"content":"备份已完成"}}`,
			want:        Message{Title: "", Content: "备份已完成"},
		},
		{
			name:        "dingtalk markdown",
			format:      PushFormatDingTalk,
			method:      http.MethodPost,
			url:         "/push",
			contentType: "application/json",
			body:        `{"msgtype":"markdown","markdown":{"title":"告警","text":"#### CPU 过高\n当前 98%"}}`,
			want:        Message{Title: "告警", Content: "#### CPU 过高\n当前 98%"},
		},
		{
			name:        "dingtalk link",
			format:      PushFormatDingTalk,
			method:      http.MethodPost,
			url:         "/push",
			contentType: "application/json",
			body:        `{"msgtype":"link","link":{"title":"日报","text":"点击查看","messageUrl":"https://example.com/report"}}`,
			want:        Message{Title: "日报", Content: "点击查看\nhttps://example.com/report"},
		},
		{
			name:        "dingtalk actionCard",
			format:      PushFormatDingTalk,
			method:      http.MethodPost,
			url:         "/push",
			contentType: "application/json",
			body:        `{"msgtype":"actionCard","actionCard":{"title":"发布审批","text":"v2.0 待发布","singleURL":"https://example.com/approve"}}`,
			want:        Message{Title: "发布审批", Content: "v2.0 待发布\nhttps://example.com/approve"},
		},
		{
			name:        "dingtalk feedCard",
			format:      PushFormatDingTalk,
			method:      http.MethodPost,
			url:         "/push",
			contentType: "application/json",
			body:        `{"msgtype":"feedCard","feedCard":{"links":[{"title":"条目1","messageURL":"https://a.test"},{"title":"条目2","messageURL":"https://b.test"}]}}`,
			want:        Message{Title: "", Content: "条目1\nhttps://a.test\n\n条目2\nhttps://b.test"},
		},

		// --- wecom ---
		{
			name:        "wecom text",
			format:      PushFormatWeCom,
			method:      http.MethodPost,
			url:         "/push?title=Ignored",
			contentType: "application/json",
			body:        `{"msgtype":"text","text":{"content":"服务已恢复"}}`,
			want:        Message{Title: "", Content: "服务已恢复"},
		},
		{
			name:        "wecom markdown",
			format:      PushFormatWeCom,
			method:      http.MethodPost,
			url:         "/push",
			contentType: "application/json",
			body:        `{"msgtype":"markdown","markdown":{"content":"**磁盘恢复**"}}`,
			want:        Message{Title: "", Content: "**磁盘恢复**"},
		},
		{
			name:        "wecom markdown_v2",
			format:      PushFormatWeCom,
			method:      http.MethodPost,
			url:         "/push",
			contentType: "application/json",
			body:        `{"msgtype":"markdown_v2","markdown_v2":{"content":"v2 内容"}}`,
			want:        Message{Title: "", Content: "v2 内容"},
		},
		{
			name:        "wecom news",
			format:      PushFormatWeCom,
			method:      http.MethodPost,
			url:         "/push",
			contentType: "application/json",
			body:        `{"msgtype":"news","news":{"articles":[{"title":"更新公告","description":"修复若干问题","url":"https://example.com"}]}}`,
			want:        Message{Title: "更新公告", Content: "修复若干问题\nhttps://example.com"},
		},

		// --- discord ---
		{
			name:        "discord single embed ignores query title",
			format:      PushFormatDiscord,
			method:      http.MethodPost,
			url:         "/push?title=Ignored",
			contentType: "application/json",
			body:        `{"content":"","embeds":[{"title":"部署成功","description":"v1.2.0 已上线","fields":[{"name":"环境","value":"prod"}]}]}`,
			want:        Message{Title: "部署成功", Content: "v1.2.0 已上线\n环境: prod"},
		},
		{
			name:        "discord content plus embed",
			format:      PushFormatDiscord,
			method:      http.MethodPost,
			url:         "/push",
			contentType: "application/json",
			body:        `{"content":"紧急告警","embeds":[{"title":"磁盘","description":"95%"}]}`,
			want:        Message{Title: "磁盘", Content: "紧急告警\n\n95%"},
		},

		// --- slack ---
		{
			name:        "slack json text and attachments",
			format:      PushFormatSlack,
			method:      http.MethodPost,
			url:         "/push?title=Ignored",
			contentType: "application/json",
			body:        `{"attachments":[{"title":"Deploy","text":"v1.2.0 succeeded","fields":[{"title":"Host","value":"web-1"}]}]}`,
			want:        Message{Title: "Deploy", Content: "v1.2.0 succeeded\nHost: web-1"},
		},
		{
			name:        "slack form payload parameter",
			format:      PushFormatSlack,
			method:      http.MethodPost,
			url:         "/push",
			contentType: "application/x-www-form-urlencoded",
			body:        "payload=" + url.QueryEscape(`{"text":"hello via form payload"}`),
			want:        Message{Title: "", Content: "hello via form payload"},
		},
		{
			name:        "slack blocks",
			format:      PushFormatSlack,
			method:      http.MethodPost,
			url:         "/push",
			contentType: "application/json",
			body:        `{"blocks":[{"type":"header","text":{"type":"plain_text","text":"告警"}},{"type":"section","text":{"type":"mrkdwn","text":"节点离线"}}]}`,
			want:        Message{Title: "告警", Content: "节点离线"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			adapter, ok := getPushFormatAdapter(tc.format)
			if !ok {
				t.Fatalf("adapter not found: %s", tc.format)
			}
			req := httptest.NewRequest(tc.method, tc.url, strings.NewReader(tc.body))
			if tc.contentType != "" {
				req.Header.Set("Content-Type", tc.contentType)
			}
			rec := httptest.NewRecorder()
			got, err := adapter.parse(rec, req, 1<<20)
			if tc.wantStatus != 0 {
				var appErr *httpx.AppError
				if !errors.As(err, &appErr) || appErr.Status != tc.wantStatus {
					t.Fatalf("expected HTTP status %d, got err=%v", tc.wantStatus, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestStandardPushAdapter_EdgeCases(t *testing.T) {
	adapter, _ := getPushFormatAdapter(PushFormatStandard)

	t.Run("empty chunked body preserves query params", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/push?title=Hi&message=World", io.NopCloser(strings.NewReader("")))
		req.ContentLength = -1
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()

		got, err := adapter.parse(rec, req, 1<<20)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Title != "Hi" || got.Content != "World" {
			t.Fatalf("unexpected message: %+v", got)
		}
	})

	t.Run("multipart form-data", func(t *testing.T) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("title", "Multipart")
		_ = mw.WriteField("message", "Hello")
		_ = mw.Close()

		req := httptest.NewRequest(http.MethodPost, "/push", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rec := httptest.NewRecorder()

		got, err := adapter.parse(rec, req, 1<<20)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Title != "Multipart" || got.Content != "Hello" {
			t.Fatalf("unexpected message: %+v", got)
		}
	})

	t.Run("oversized body returns 413", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/push", strings.NewReader(`{"content":"`+strings.Repeat("a", 128)+`"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()

		_, err := adapter.parse(rec, req, 32)
		var appErr *httpx.AppError
		if !errors.As(err, &appErr) || appErr.Status != http.StatusRequestEntityTooLarge {
			t.Fatalf("expected 413 PayloadTooLarge, got %v", err)
		}
	})
}
