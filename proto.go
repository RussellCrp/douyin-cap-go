package main

import (
	"strconv"
	"strings"
)

// 极简 protobuf 解析：只用到 varint / length-delimited 两种 wire type，
// 所以不引入 protoc 和生成代码，直接按字段号手工读需要的几项。

type pbReader struct {
	b []byte
	i int
}

func (r *pbReader) done() bool { return r.i >= len(r.b) }

func (r *pbReader) varint() uint64 {
	var x uint64
	var s uint
	for r.i < len(r.b) {
		c := r.b[r.i]
		r.i++
		if c < 0x80 {
			return x | uint64(c)<<s
		}
		x |= uint64(c&0x7f) << s
		s += 7
	}
	return x
}

func (r *pbReader) bytes() []byte {
	n := int(r.varint())
	if n < 0 || r.i+n > len(r.b) {
		r.i = len(r.b)
		return nil
	}
	out := r.b[r.i : r.i+n]
	r.i += n
	return out
}

func (r *pbReader) skip(wire int) {
	switch wire {
	case 0:
		r.varint()
	case 1:
		r.i += 8
	case 5:
		r.i += 4
	default:
		r.i = len(r.b)
	}
}

// next 读出下一个字段号与 wire type；length-delimited 需要再调用 bytes()。
func (r *pbReader) next() (field int, wire int, ok bool) {
	if r.done() {
		return 0, 0, false
	}
	tag := r.varint()
	return int(tag >> 3), int(tag & 7), true
}

// readFields 遍历消息，把字段号交给回调；回调返回 false 表示跳过该字段。
func readFields(b []byte, fn func(field, wire int, r *pbReader) bool) {
	r := &pbReader{b: b}
	for {
		field, wire, ok := r.next()
		if !ok {
			return
		}
		if fn(field, wire, r) {
			continue
		}
		if wire == 2 {
			r.bytes()
		} else {
			r.skip(wire)
		}
	}
}

func str(b []byte) string { return string(b) }

// ---------- 具体消息 ----------

type pbFrame struct {
	logID       uint64
	payloadType string
	payload     []byte
}

func decodePushFrame(b []byte) pbFrame {
	var f pbFrame
	readFields(b, func(field, wire int, r *pbReader) bool {
		switch field {
		case 2:
			f.logID = r.varint()
			return true
		case 7:
			f.payloadType = str(r.bytes())
			return true
		case 8:
			f.payload = r.bytes()
			return true
		}
		return false
	})
	return f
}

type pbMessage struct {
	method  string
	payload []byte
}

type pbResponse struct {
	messages    []pbMessage
	needAck     bool
	internalExt string
}

func decodeResponse(b []byte) pbResponse {
	var resp pbResponse
	readFields(b, func(field, wire int, r *pbReader) bool {
		switch field {
		case 1: // repeated Message messagesList
			mb := r.bytes()
			var m pbMessage
			readFields(mb, func(f int, w int, rr *pbReader) bool {
				switch f {
				case 1:
					m.method = str(rr.bytes())
					return true
				case 2:
					m.payload = rr.bytes()
					return true
				}
				return false
			})
			if m.method != "" {
				resp.messages = append(resp.messages, m)
			}
			return true
		case 5:
			resp.internalExt = str(r.bytes())
			return true
		case 9:
			resp.needAck = r.varint() != 0
			return true
		}
		return false
	})
	return resp
}

// encodeAck 生成一个只有 logId + payloadType 的 PushFrame（与网页端一致）。
func encodeAck(logID uint64, payloadType string) []byte {
	out := make([]byte, 0, 32)
	out = appendVarint(out, uint64(2)<<3|0) // field 2, varint
	out = appendVarint(out, logID)
	if payloadType != "" {
		out = appendVarint(out, uint64(7)<<3|2) // field 7, bytes
		out = appendVarint(out, uint64(len(payloadType)))
		out = append(out, payloadType...)
	}
	return out
}

func appendVarint(b []byte, v uint64) []byte {
	for v >= 0x80 {
		b = append(b, byte(v)|0x80)
		v >>= 7
	}
	return append(b, byte(v))
}

// ---------- 业务消息 ----------

type pbUser struct {
	ID       uint64
	NickName string
	Level    int64
}

func decodeUser(b []byte) pbUser {
	var u pbUser
	readFields(b, func(field, wire int, r *pbReader) bool {
		switch field {
		case 1:
			u.ID = r.varint()
			return true
		case 3:
			u.NickName = str(r.bytes())
			return true
		case 6:
			u.Level = int64(r.varint())
			return true
		}
		return false
	})
	return u
}

func decodeChat(b []byte) (pbUser, string) {
	var user pbUser
	var content string
	readFields(b, func(field, wire int, r *pbReader) bool {
		switch field {
		case 2:
			user = decodeUser(r.bytes())
			return true
		case 3:
			content = str(r.bytes())
			return true
		}
		return false
	})
	return user, content
}

type pbGift struct {
	User     pbUser
	GiftName string
	Diamond  uint64
	Count    uint64
	Combo    uint64
	Repeat   bool
	Free     bool
}

func decodeGift(b []byte) pbGift {
	var g pbGift
	readFields(b, func(field, wire int, r *pbReader) bool {
		switch field {
		case 5: // repeatCount
			g.Count = r.varint()
			return true
		case 6: // comboCount
			g.Combo = r.varint()
			return true
		case 7: // user
			g.User = decodeUser(r.bytes())
			return true
		case 9: // repeatEnd
			g.Repeat = r.varint() != 0
			return true
		case 15: // gift
			gb := r.bytes()
			readFields(gb, func(f int, w int, rr *pbReader) bool {
				switch f {
				case 12:
					g.Diamond = rr.varint()
					return true
				case 16:
					g.GiftName = str(rr.bytes())
					return true
				}
				return false
			})
			return true
		case 29: // totalCount
			g.Count = r.varint()
			return true
		}
		return false
	})
	if g.Count == 0 {
		g.Count = 1
	}
	g.Free = g.Diamond == 0
	return g
}

func decodeMember(b []byte) (pbUser, uint64) {
	var user pbUser
	var count uint64
	readFields(b, func(field, wire int, r *pbReader) bool {
		switch field {
		case 2:
			user = decodeUser(r.bytes())
			return true
		case 3:
			count = r.varint()
			return true
		}
		return false
	})
	return user, count
}

func decodeLike(b []byte) (pbUser, uint64, uint64) {
	var user pbUser
	var count, total uint64
	readFields(b, func(field, wire int, r *pbReader) bool {
		switch field {
		case 2:
			count = r.varint()
			return true
		case 3:
			total = r.varint()
			return true
		case 5:
			user = decodeUser(r.bytes())
			return true
		}
		return false
	})
	return user, count, total
}

func decodeSocial(b []byte) pbUser {
	var user pbUser
	readFields(b, func(field, wire int, r *pbReader) bool {
		if field == 2 {
			user = decodeUser(r.bytes())
			return true
		}
		return false
	})
	return user
}

func decodeFansclub(b []byte) (pbUser, string) {
	var user pbUser
	var content string
	readFields(b, func(field, wire int, r *pbReader) bool {
		switch field {
		case 3:
			content = str(r.bytes())
			return true
		case 4:
			user = decodeUser(r.bytes())
			return true
		}
		return false
	})
	return user, content
}

func decodeUserSeq(b []byte) (online, totalUser uint64) {
	readFields(b, func(field, wire int, r *pbReader) bool {
		switch field {
		case 3:
			online = r.varint()
			return true
		case 7:
			totalUser = r.varint()
			return true
		}
		return false
	})
	return
}

func decodeRoomStats(b []byte) uint64 {
	var online uint64
	readFields(b, func(field, wire int, r *pbReader) bool {
		switch field {
		case 5:
			if wire == 2 {
				// displayValue 是字符串，可能带 "1.2万"
				online = parseCount(str(r.bytes()))
				return true
			}
			online = r.varint()
			return true
		case 9:
			if online == 0 {
				online = r.varint()
			}
			return true
		}
		return false
	})
	return online
}

func decodeControl(b []byte) int64 {
	var status int64
	readFields(b, func(field, wire int, r *pbReader) bool {
		if field == 2 {
			status = int64(r.varint())
			return true
		}
		return false
	})
	return status
}

// parseCount 把 "3652"、"1.2万"、"9.6万" 这类展示值转成数字。
func parseCount(s string) uint64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	mult := 1.0
	switch {
	case strings.HasSuffix(s, "亿"):
		mult, s = 1e8, strings.TrimSuffix(s, "亿")
	case strings.HasSuffix(s, "万"):
		mult, s = 1e4, strings.TrimSuffix(s, "万")
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || f < 0 {
		return 0
	}
	return uint64(f * mult)
}
