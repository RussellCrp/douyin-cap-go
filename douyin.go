package main

// 抖音直播间解析 + 弹幕长连接。

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const userAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/134.0.0.0 Safari/537.36"

type roomInfo struct {
	RoomID   string // 内部 id（id_str），wss 用这个
	WebRID   string // live.douyin.com/ 后面的短号
	Title    string
	Nickname string
	Status   int
	Online   uint64
}

type session struct {
	client *http.Client
}

func newSession(userCookie string) (*session, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	s := &session{client: &http.Client{Jar: jar, Timeout: 20 * time.Second}}
	if userCookie != "" {
		u, _ := url.Parse("https://live.douyin.com/")
		var cookies []*http.Cookie
		for _, part := range strings.Split(userCookie, ";") {
			kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
			if len(kv) == 2 && kv[0] != "" {
				cookies = append(cookies, &http.Cookie{Name: kv[0], Value: kv[1]})
			}
		}
		jar.SetCookies(u, cookies)
	}
	return s, nil
}

func (s *session) cookieHeader() string {
	u, _ := url.Parse("https://live.douyin.com/")
	var parts []string
	for _, c := range s.client.Jar.Cookies(u) {
		parts = append(parts, c.Name+"="+c.Value)
	}
	return strings.Join(parts, "; ")
}

// parseInput 接受纯数字、live.douyin.com 链接、或内部 room_id。
func parseInput(input string) (value string, internal bool, err error) {
	s := strings.TrimSpace(input)
	if m := regexp.MustCompile(`live\.douyin\.com/([A-Za-z0-9_-]+)`).FindStringSubmatch(s); m != nil {
		s = m[1]
	} else if m := regexp.MustCompile(`(\d{5,25})`).FindStringSubmatch(s); m != nil {
		s = m[1]
	}
	if !regexp.MustCompile(`^\d{5,25}$`).MatchString(s) {
		return "", false, fmt.Errorf("无法识别直播间号：%q", input)
	}
	return s, len(s) >= 15, nil
}

// resolveRoom 用 enter 接口把短号换成内部 room_id，并拿到标题/状态/在线数。
func (s *session) resolveRoom(input string) (*roomInfo, error) {
	webRID, internal, err := parseInput(input)
	if err != nil {
		return nil, err
	}
	if internal {
		return &roomInfo{RoomID: webRID, WebRID: webRID}, nil
	}

	// 先访问首页拿 ttwid 等匿名 cookie
	if _, err := s.client.Get("https://live.douyin.com/"); err != nil {
		return nil, fmt.Errorf("访问抖音首页失败: %w", err)
	}

	u, _ := url.Parse("https://live.douyin.com/webcast/room/web/enter/")
	q := u.Query()
	for k, v := range map[string]string{
		"aid": "6383", "app_name": "douyin_web", "live_id": "1", "device_platform": "web",
		"language": "zh-CN", "enter_from": "web_live", "cookie_enabled": "true",
		"screen_width": "1920", "screen_height": "1080", "browser_language": "zh-CN",
		"browser_platform": "Win32", "browser_name": "Chrome", "browser_version": "134.0.0.0",
		"web_rid": webRID,
	} {
		q.Set(k, v)
	}
	u.RawQuery = q.Encode()

	req, _ := http.NewRequest("GET", u.String(), nil)
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Referer", "https://live.douyin.com/"+webRID)

	res, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("解析直播间失败: %w", err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)

	var parsed struct {
		StatusCode int `json:"status_code"`
		Data       struct {
			Data []struct {
				IDStr   string `json:"id_str"`
				Title   string `json:"title"`
				Status  int    `json:"status"`
				Owner   struct{ Nickname string }
				Viewers struct {
					// 有时是数字 2，有时是字符串 "2"，用 any 兼容
					DisplayValue any `json:"display_value"`
				} `json:"room_view_stats"`
			} `json:"data"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("解析抖音返回失败（HTTP %d，%d 字节）: %w", res.StatusCode, len(body), err)
	}
	if len(parsed.Data.Data) == 0 {
		return nil, fmt.Errorf("没有解析到房间（status_code=%d），可能未开播或房间号不对", parsed.StatusCode)
	}
	r := parsed.Data.Data[0]
	return &roomInfo{
		RoomID:   r.IDStr,
		WebRID:   webRID,
		Title:    r.Title,
		Nickname: r.Owner.Nickname,
		Status:   r.Status,
		Online:   parseCount(fmt.Sprint(r.Viewers.DisplayValue)),
	}, nil
}

// ---------- 长连接 ----------

type liveClient struct {
	conn *websocket.Conn
	mu   sync.Mutex
}

func dialLive(wsURL, cookie string) (*liveClient, error) {
	d := websocket.Dialer{HandshakeTimeout: 15 * time.Second}
	header := http.Header{}
	header.Set("User-Agent", userAgent)
	header.Set("Origin", "https://live.douyin.com")
	header.Set("Referer", "https://live.douyin.com/")
	if cookie != "" {
		header.Set("Cookie", cookie)
	}

	conn, resp, err := d.Dial(wsURL, header)
	if err != nil {
		if resp != nil {
			return nil, fmt.Errorf("wss 握手失败: %w (HTTP %d)", err, resp.StatusCode)
		}
		return nil, fmt.Errorf("wss 握手失败: %w", err)
	}
	return &liveClient{conn: conn}, nil
}

func (c *liveClient) send(data []byte, messageType int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_ = c.conn.WriteMessage(messageType, data)
}

func (c *liveClient) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.conn.Close()
}

// readLoop 一直读帧，直到连接出错。
func (c *liveClient) readLoop(onFrame func(pbFrame, pbResponse)) error {
	for {
		_ = c.conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		_, data, err := c.conn.ReadMessage()
		if err != nil {
			return err
		}
		frame := decodePushFrame(data)
		if len(frame.payload) == 0 {
			continue
		}
		plain, err := gunzip(frame.payload)
		if err != nil {
			continue // 控制帧偶尔不是 gzip，忽略
		}
		onFrame(frame, decodeResponse(plain))
	}
}

func gunzip(b []byte) ([]byte, error) {
	r, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(r)
}
