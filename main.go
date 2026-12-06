package main

// 抖音直播弹幕 / 礼物 / 人流：极简 Go 版。
// 只做一件事——连上直播间，把消息打印到控制台。

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

const version = "0.1.0"

func main() {
	room := flag.String("room", "", "直播间号或链接，例如 60829777 或 https://live.douyin.com/60829777")
	cookie := flag.String("cookie", os.Getenv("DOUYIN_COOKIE"), "登录 Cookie（可选；礼物消息只有登录态才下发）")
	ver := flag.Bool("version", false, "打印版本")
	flag.Parse()

	if *ver {
		fmt.Println("douyin-cap", version)
		return
	}
	if *room == "" {
		fmt.Println("用法: douyin-cap -room <直播间号> [-cookie \"ttwid=...; sessionid=...\"]")
		flag.PrintDefaults()
		os.Exit(2)
	}

	sess, err := newSession(strings.TrimSpace(*cookie))
	if err != nil {
		fmt.Println("初始化 HTTP 会话失败:", err)
		os.Exit(1)
	}

	info, err := sess.resolveRoom(*room)
	if err != nil {
		fmt.Println("解析直播间失败:", err)
		os.Exit(1)
	}
	fmt.Printf("房间 %s → %s\n", firstNonEmpty(info.WebRID, info.RoomID), info.RoomID)
	if info.Title != "" {
		fmt.Printf("标题 %s", info.Title)
		if info.Nickname != "" {
			fmt.Printf("  主播 %s", info.Nickname)
		}
		fmt.Println()
	}
	if info.Status != 0 && info.Status != 2 {
		fmt.Println("注意：房间当前未开播，连接后可能收不到消息")
	}

	userID := randomUserID()
	for {
		if err := run(sess, info, userID); err != nil {
			fmt.Printf("%s 连接断开: %v（3 秒后重连）\n", ts(), err)
			time.Sleep(3 * time.Second)
			if latest, e := sess.resolveRoom(*room); e == nil {
				info = latest // 下播后重开往往换了内部房间号
			}
		}
	}
}

func run(sess *session, info *roomInfo, userID string) error {
	wsURL, err := buildWSS(info.RoomID, userID)
	if err != nil {
		return err
	}
	client, err := dialLive(wsURL, sess.cookieHeader())
	if err != nil {
		return err
	}
	defer client.close()

	done := make(chan struct{})
	defer close(done)
	go func() {
		ticker := time.NewTicker(8 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				client.send([]byte(":\x02hb"), websocket.TextMessage)
			}
		}
	}()

	fmt.Printf("%s 已连上弹幕流\n", ts())
	return client.readLoop(func(frame pbFrame, resp pbResponse) {
		if resp.needAck {
			client.send(encodeAck(frame.logID, resp.internalExt), websocket.BinaryMessage)
		}
		for _, msg := range resp.messages {
			printMessage(msg)
		}
	})
}

// ---------- 打印 ----------

var (
	lastOnlineAt time.Time
	likeTotal    uint64
)

func ts() string { return time.Now().Format("15:04:05") }

func printMessage(m pbMessage) {
	switch m.method {
	case "WebcastChatMessage":
		user, content := decodeChat(m.payload)
		if strings.TrimSpace(content) == "" {
			return
		}
		fmt.Printf("%s 弹幕 %s: %s\n", ts(), userName(user), content)

	case "WebcastGiftMessage":
		g := decodeGift(m.payload)
		money := float64(g.Diamond*g.Count) / 10
		price := "免费"
		if money > 0 {
			price = fmt.Sprintf("¥%.2f", money)
		}
		fmt.Printf("%s 礼物 %s 送出 %s ×%d (%s)\n", ts(), userName(g.User), giftName(g), g.Count, price)

	case "WebcastMemberMessage":
		user, _ := decodeMember(m.payload)
		fmt.Printf("%s 进场 %s\n", ts(), userName(user))

	case "WebcastSocialMessage":
		user := decodeSocial(m.payload)
		fmt.Printf("%s 关注 %s\n", ts(), userName(user))

	case "WebcastFansclubMessage":
		user, content := decodeFansclub(m.payload)
		fmt.Printf("%s 粉丝团 %s %s\n", ts(), userName(user), content)

	case "WebcastLikeMessage":
		_, _, total := decodeLike(m.payload)
		if total > 0 {
			likeTotal = total
		}

	case "WebcastRoomUserSeqMessage":
		online, totalUser := decodeUserSeq(m.payload)
		printOnline(online, totalUser)

	case "WebcastRoomStatsMessage":
		printOnline(decodeRoomStats(m.payload), 0)

	case "WebcastControlMessage":
		if decodeControl(m.payload) == 3 {
			fmt.Printf("%s 主播已下播\n", ts())
		}
	}
}

// printOnline 限制到最多 5 秒一行，避免人数刷新刷屏。
func printOnline(online, totalUser uint64) {
	if online == 0 {
		return
	}
	now := time.Now()
	if now.Sub(lastOnlineAt) < 5*time.Second {
		return
	}
	lastOnlineAt = now
	line := fmt.Sprintf("%s 在线 %d", ts(), online)
	if totalUser > 0 {
		line += fmt.Sprintf(" · 累计观众 %d", totalUser)
	}
	if likeTotal > 0 {
		line += fmt.Sprintf(" · 点赞 %d", likeTotal)
	}
	fmt.Println(line)
}

func userName(u pbUser) string {
	if strings.TrimSpace(u.NickName) == "" {
		return "匿名观众"
	}
	return u.NickName
}

func giftName(g pbGift) string {
	if strings.TrimSpace(g.GiftName) == "" {
		return "礼物"
	}
	return g.GiftName
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
