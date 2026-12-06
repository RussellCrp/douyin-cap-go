package main

import (
	"bytes"
	"compress/gzip"
	"testing"
)

// ---------- 测试用的极简 protobuf 编码 ----------

func encVarint(field int, v uint64) []byte {
	out := appendVarint(nil, uint64(field)<<3|0)
	return appendVarint(out, v)
}

func encBytes(field int, b []byte) []byte {
	out := appendVarint(nil, uint64(field)<<3|2)
	out = appendVarint(out, uint64(len(b)))
	return append(out, b...)
}

func encString(field int, s string) []byte { return encBytes(field, []byte(s)) }

func cat(parts ...[]byte) []byte {
	var out []byte
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func frame(msgs ...pbMessage) []byte {
	var resp []byte
	for _, m := range msgs {
		body := cat(encString(1, m.method), encBytes(2, m.payload))
		resp = append(resp, encBytes(1, body)...)
	}
	resp = append(resp, encVarint(9, 1)...) // needAck
	resp = append(resp, encString(5, "ext-1")...)

	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	zw.Write(resp)
	zw.Close()

	return cat(
		encVarint(2, 42),         // logId
		encString(7, "msg"),      // payloadType
		encBytes(8, buf.Bytes()), // payload
	)
}

// ---------- 测试 ----------

func TestDecodeChat(t *testing.T) {
	user := cat(encVarint(1, 12345), encString(3, "张三"), encVarint(6, 7))
	chat := cat(encBytes(2, user), encString(3, "你好"))
	data := frame(pbMessage{method: "WebcastChatMessage", payload: chat})

	f := decodePushFrame(data)
	if f.logID != 42 || f.payloadType != "msg" {
		t.Fatalf("帧头解析错误: %+v", f)
	}
	plain, err := gunzip(f.payload)
	if err != nil {
		t.Fatalf("解压失败: %v", err)
	}
	resp := decodeResponse(plain)
	if !resp.needAck || resp.internalExt != "ext-1" || len(resp.messages) != 1 {
		t.Fatalf("Response 解析错误: %+v", resp)
	}
	u, content := decodeChat(resp.messages[0].payload)
	if u.ID != 12345 || u.NickName != "张三" || u.Level != 7 || content != "你好" {
		t.Fatalf("弹幕解析错误: %+v %q", u, content)
	}
}

func TestDecodeGift(t *testing.T) {
	user := cat(encVarint(1, 9), encString(3, "大哥"))
	gift := cat(encVarint(5, 5655), encVarint(12, 10), encString(16, "玫瑰"))
	msg := cat(
		encBytes(7, user),  // user
		encBytes(15, gift), // gift
		encVarint(29, 3),   // totalCount
		encVarint(6, 3),    // comboCount
		encVarint(9, 1),    // repeatEnd
	)

	f := decodePushFrame(frame(pbMessage{method: "WebcastGiftMessage", payload: msg}))
	if f.logID != 42 || len(f.payload) == 0 {
		t.Fatalf("帧解析错误: %+v", f)
	}
	plain, _ := gunzip(f.payload)
	resp := decodeResponse(plain)
	if len(resp.messages) != 1 {
		t.Fatalf("消息数错误: %d", len(resp.messages))
	}
	g := decodeGift(resp.messages[0].payload)
	if g.User.NickName != "大哥" || g.GiftName != "玫瑰" || g.Diamond != 10 || g.Count != 3 || !g.Repeat || g.Free {
		t.Fatalf("礼物解析错误: %+v", g)
	}
}

func TestDecodeTraffic(t *testing.T) {
	seq := cat(encVarint(3, 3705), encVarint(7, 96444))
	online, totalUser := decodeUserSeq(seq)
	if online != 3705 || totalUser != 96444 {
		t.Fatalf("人流解析错误: %d %d", online, totalUser)
	}

	// room_view_stats 的 display_value 可能是数字或 "1.2万" 这样的字符串
	if got := parseCount("1.2万"); got != 12000 {
		t.Fatalf("parseCount(1.2万) = %d", got)
	}
	if got := parseCount("5866"); got != 5866 {
		t.Fatalf("parseCount(5866) = %d", got)
	}
	if got := parseCount("3652"); got != 3652 {
		t.Fatalf("parseCount(3652) = %d", got)
	}
}

func TestEncodeAck(t *testing.T) {
	ack := encodeAck(42, "ext-1")
	var logID uint64
	var ext string
	readFields(ack, func(field, wire int, r *pbReader) bool {
		switch field {
		case 2:
			logID = r.varint()
			return true
		case 7:
			ext = str(r.bytes())
			return true
		}
		return false
	})
	if logID != 42 || ext != "ext-1" {
		t.Fatalf("ack 编码错误: logID=%d ext=%q", logID, ext)
	}
}

func TestParseInput(t *testing.T) {
	cases := []struct {
		in       string
		value    string
		internal bool
	}{
		{"60829777", "60829777", false},
		{"https://live.douyin.com/60829777?from=share", "60829777", false},
		{"7715676305643424521", "7715676305643424521", true},
		{"房间号 60829777 速来", "60829777", false},
	}
	for _, c := range cases {
		v, internal, err := parseInput(c.in)
		if err != nil || v != c.value || internal != c.internal {
			t.Fatalf("parseInput(%q) = %q,%v,%v", c.in, v, internal, err)
		}
	}
	if _, _, err := parseInput("没有数字"); err == nil {
		t.Fatal("应该报错")
	}
}
