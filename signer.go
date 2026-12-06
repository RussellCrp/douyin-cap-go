package main

// 抖音 wss 握手签名。
//
// 签名算法在抖音前端的混淆 SDK 里（vendor/douyin-danma/webmssdk.js），
// 无法用 Go 手写复刻，这里用纯 Go 的 JS 引擎 goja 直接运行它：
//   MD5(握手参数) -> X-Ms-Stub -> get_sign(stub) -> signature
// 这样编译出来仍是单个可执行文件，不依赖 Node。

import (
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	_ "embed"
	"encoding/hex"
	"fmt"
	"hash"
	"math/big"
	"net/url"
	"strings"
	"sync"

	"github.com/dop251/goja"
)

//go:embed webmssdk.js
var webmssdkJS string

const (
	sdkVersion  = "1.0.15"
	versionCode = 180800
)

// 让混淆代码以为自己跑在浏览器里；另外补齐它用到的 Node 模块（crypto/Buffer）。
const jsPrelude = `
var window = globalThis;
var navigator = { userAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/134.0.0.0 Safari/537.36", platform: "Win32", language: "zh-CN" };
var document = { cookie: "", createElement: function () { return { style: {}, getContext: function () { return null; }, appendChild: function () {} }; }, addEventListener: function () {}, documentElement: {} };
var localStorage = { getItem: function () { return null; }, setItem: function () {}, removeItem: function () {} };
var location = { href: "https://live.douyin.com/", protocol: "https:", host: "live.douyin.com" };
function Buffer(arg) { return new Uint8Array(arg); }
Buffer.from = function (v) {
  if (typeof v === "string") { var a = new Uint8Array(v.length); for (var i = 0; i < v.length; i++) a[i] = v.charCodeAt(i) & 0xff; return a; }
  return new Uint8Array(v);
};
Buffer.isBuffer = function (v) { return v instanceof Uint8Array; };
`

var (
	signOnce sync.Once
	signVM   *goja.Runtime
	signFn   goja.Callable
	signErr  error
)

// setupSigner 只初始化一次：加载 SDK，取出全局 get_sign。
func setupSigner() {
	src := webmssdkJS
	src = strings.Replace(src, `import { createHash } from "crypto";`, "", 1)
	src = strings.Replace(src, `import { Buffer } from "buffer";`, "", 1)
	src = strings.Replace(src, "export function get_sign", "function get_sign", 1)

	vm := goja.New()
	signVM = vm
	vm.Set("createHash", func(call goja.FunctionCall) goja.Value {
		name := call.Argument(0).String()
		var h hash.Hash
		switch name {
		case "md5":
			h = md5.New()
		case "sha1":
			h = sha1.New()
		case "sha256":
			h = sha256.New()
		case "sha512":
			h = sha512.New()
		default:
			panic(vm.NewTypeError("unsupported hash: " + name))
		}
		obj := vm.NewObject()
		obj.Set("update", func(call goja.FunctionCall) goja.Value {
			h.Write(toBytes(vm, call.Argument(0)))
			return obj
		})
		obj.Set("digest", func(call goja.FunctionCall) goja.Value {
			sum := h.Sum(nil)
			if call.Argument(0).String() == "hex" {
				return vm.ToValue(hex.EncodeToString(sum))
			}
			return vm.ToValue(sum)
		})
		return obj
	})

	if _, err := vm.RunString(jsPrelude + src); err != nil {
		signErr = fmt.Errorf("加载签名 SDK 失败: %w", err)
		return
	}
	fn, ok := goja.AssertFunction(vm.Get("get_sign"))
	if !ok {
		signErr = fmt.Errorf("签名 SDK 里没有 get_sign")
		return
	}
	signFn = fn
}

func toBytes(vm *goja.Runtime, v goja.Value) []byte {
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return nil
	}
	switch e := v.Export().(type) {
	case string:
		return []byte(e)
	case []byte:
		return e
	}
	if o, ok := v.(*goja.Object); ok {
		if ln := o.Get("length"); ln != nil && !goja.IsUndefined(ln) {
			n := int(ln.ToInteger())
			out := make([]byte, n)
			for i := 0; i < n; i++ {
				out[i] = byte(o.Get(fmt.Sprint(i)).ToInteger())
			}
			return out
		}
	}
	return []byte(v.String())
}

// signature 把 X-Ms-Stub 换成 wss 需要的 signature。
func signature(stub string) (string, error) {
	signOnce.Do(setupSigner)
	if signErr != nil {
		return "", signErr
	}
	out, err := signFn(goja.Undefined(), signVM.ToValue(stub))
	if err != nil {
		return "", fmt.Errorf("调用 get_sign 失败: %w", err)
	}
	return out.String(), nil
}

// randomUserID 生成网页端同款 19 位 user_unique_id。
func randomUserID() string {
	lo := new(big.Int).SetUint64(7300000000000000000)
	span := new(big.Int).Sub(new(big.Int).SetUint64(7999999999999999999), lo)
	n, err := rand.Int(rand.Reader, span)
	if err != nil {
		return "7715676305643424521"
	}
	return new(big.Int).Add(lo, n).String()
}

// buildWSS 拼出带签名的弹幕地址（compress=gzip，所以 payload 是 gzip 的）。
func buildWSS(roomID, userID string) (string, error) {
	sigParams := []string{
		"live_id=1",
		"aid=6383",
		fmt.Sprintf("version_code=%d", versionCode),
		"webcast_sdk_version=" + sdkVersion,
		"room_id=" + roomID,
		"sub_room_id=",
		"sub_channel_id=",
		"did_rule=3",
		"user_unique_id=" + userID,
		"device_platform=web",
		"device_type=",
		"ac=",
		"identity=audience",
	}
	sum := md5.Sum([]byte(strings.Join(sigParams, ",")))
	sig, err := signature(hex.EncodeToString(sum[:]))
	if err != nil {
		return "", err
	}

	q := url.Values{}
	q.Set("app_name", "douyin_web")
	q.Set("room_id", roomID)
	q.Set("compress", "gzip")
	q.Set("version_code", fmt.Sprint(versionCode))
	q.Set("webcast_sdk_version", sdkVersion)
	q.Set("update_version_code", sdkVersion)
	q.Set("live_id", "1")
	q.Set("did_rule", "3")
	q.Set("user_unique_id", userID)
	q.Set("identity", "audience")
	q.Set("signature", sig)
	q.Set("device_platform", "web")
	q.Set("cookie_enabled", "true")
	q.Set("screen_width", "1920")
	q.Set("screen_height", "1080")
	q.Set("browser_language", "zh-CN")
	q.Set("browser_platform", "Win32")
	q.Set("browser_name", "Mozilla")
	q.Set("browser_version", "5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/134.0.0.0 Safari/537.36")
	q.Set("browser_online", "true")
	q.Set("tz_name", "Etc/GMT-8")
	q.Set("host", "https://live.douyin.com")
	q.Set("aid", "6383")
	q.Set("endpoint", "live_pc")
	q.Set("support_wrds", "1")
	q.Set("im_path", "/webcast/im/fetch/")
	q.Set("need_persist_msg_count", "15")
	q.Set("heartbeatDuration", "0")

	return "wss://webcast100-ws-web-hl.douyin.com/webcast/im/push/v2/?" + q.Encode(), nil
}
