package subscribe

import (
	"cmp"
	"encoding/base64"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"

	"goboard/internal/node"
)

// SogaClient 返回 soga-client-v1 的节点列表，略过它不支持的节点。
func (r *Request) SogaClient() []map[string]any {
	out := make([]map[string]any, 0, len(r.Servers))
	for i := range r.Servers {
		s := &r.Servers[i]
		server, ok, err := (endpoint{user: r.User, server: s}).sogaClient()
		if err != nil {
			slog.Error("节点无法写入订阅", "server", s.ID, "format", "soga-client", "err", err)
		}
		if err != nil || !ok {
			continue
		}
		server["id"], server["name"] = s.ID, cmp.Or(printable(r.displayName(s)), "节点")
		out = append(out, server)
	}
	return out
}

// SogaClientRouter 是 soga-client-v1 的分流规则：中国的网站和 IP 直连，其余使用节点。
func SogaClientRouter() map[string]any {
	return map[string]any{
		"domain_resolve": true,
		"rules": []map[string]any{
			{"target": "direct", "domain_suffix": []string{"cn"}, "geosite": []string{"cn"}},
			{"target": "direct", "geoip": []string{"cn"}},
		},
	}
}

// orNull 把零值写成 null。
func orNull[T any](v T) any {
	if reflect.ValueOf(v).IsZero() {
		return nil
	}
	return v
}

// sogaClient 返回 false 表示 soga-client 不支持该节点。
func (e endpoint) sogaClient() (map[string]any, bool, error) {
	c, client, uuid := e.server.Config, e.server.Client, e.user.Uuid
	kind := string(e.server.Protocol)
	var settings map[string]any
	switch p := e.server.Protocol; p {
	case node.VMess:
		settings = map[string]any{"uuid": uuid}
	case node.VLess:
		if c.Flow != "" && c.StreamType != node.StreamTCP {
			return nil, false, nil
		}
		settings = map[string]any{"uuid": uuid, "flow": orNull(c.Flow), "encryption": orNull(client.Encryption)}
	case node.Trojan:
		settings = map[string]any{"password": uuid}
	case node.Shadowsocks:
		if c.Cipher == "aes-192-gcm" {
			return nil, false, nil
		}
		settings = map[string]any{"method": c.Cipher, "password": e.shadowsocksPassword(), "obfs": nil}
		switch c.Obfs {
		case node.ObfsPlain:
		case node.ObfsHTTP:
			settings["obfs"] = map[string]any{"mode": "http", "host": c.Host}
		case node.ObfsTLS:
			settings["obfs"] = map[string]any{"mode": "tls", "host": c.Host}
		default:
			return nil, false, fmt.Errorf("未知混淆方式：%s", c.Obfs)
		}
	case node.Hysteria:
		kind = "hysteria2"
		settings = map[string]any{
			"password": uuid, "obfs_password": orNull(c.ObfsPassword), "ports": orNull(client.Ports), "hop_interval": orNull(client.HopInterval),
			"up_mbps": orNull(client.UpMbps), "down_mbps": orNull(client.DownMbps),
		}
	case node.AnyTLS:
		settings = map[string]any{
			"password": uuid, "idle_session_check_interval": nil, "idle_session_timeout": nil, "min_idle_session": nil,
		}
	case node.Mieru:
		settings = map[string]any{
			"username": e.username(), "password": uuid, "network": strings.ToLower(c.Transport), "ports": orNull(client.Ports),
		}
	case node.Socks:
		settings = map[string]any{"username": e.username(), "password": uuid}
	default:
		return nil, false, fmt.Errorf("未知节点协议：%s", p)
	}
	transport, ok := e.sogaClientTransport()
	if !ok {
		return nil, false, nil
	}
	tls, err := e.sogaClientTLS()
	return map[string]any{
		"type": kind, "address": e.server.Host, "port": e.port(),
		"settings": settings, "transport": transport, "tls": tls,
	}, true, err
}

// sogaClientTransport 返回传输层，nil 表示直接使用 TCP。soga-client 不支持该传输方式时返回 false。
func (e endpoint) sogaClientTransport() (any, bool) {
	c := e.server.Config
	switch c.StreamType {
	case node.StreamTCP, "": // 没有传输方式的协议为空
		return nil, true
	case node.StreamHTTP, node.StreamH2:
		return nil, false
	case node.StreamWS:
		return map[string]any{"type": "ws", "path": c.Path, "host": e.host()}, true
	case node.StreamGRPC:
		return map[string]any{"type": "grpc", "service_name": c.ServiceName}, true
	case node.StreamXHTTP:
		// soga-client 的 XHTTP 固定使用 HTTP/2
		if alpn := e.server.Client.ALPN; len(alpn) > 0 && !slices.Contains(alpn, "h2") {
			return nil, false
		}
		return sogaClientXHTTP(c.XHTTPSettings)
	default:
		panic("未知传输方式：" + c.StreamType)
	}
}

func sogaClientXHTTP(x *node.XHTTPSettings) (any, bool) {
	var e node.XHTTPExtra
	if x.Extra != nil {
		e = *x.Extra
	}
	limits := func(r node.Range) any {
		from, to, ok := r.Bounds()
		if !ok {
			return nil
		}
		return map[string]any{"from": from, "to": to}
	}
	out := map[string]any{
		"type": "xhttp", "path": x.Path, "host": orNull(x.Host), "mode": x.Mode, "headers": orNull(e.Headers), "no_grpc_header": e.NoGRPCHeader,
		"x_padding_bytes": limits(e.XPaddingBytes), "sc_max_each_post_bytes": limits(e.ScMaxEachPostBytes),
		"sc_min_posts_interval_ms": limits(e.ScMinPostsIntervalMs), "uplink_http_method": orNull(e.UplinkHTTPMethod), "download": nil,
	}
	// 去掉已经写入的、只用于节点的、不影响连接的，以及等于默认值的参数，还有剩余时 soga-client 无法表达
	e.Headers, e.NoGRPCHeader, e.XPaddingBytes, e.ScMaxEachPostBytes, e.ScMinPostsIntervalMs, e.UplinkHTTPMethod = nil, false, "", "", "", ""
	e.ScMaxBufferedPosts, e.ScStreamUpServerSecs, e.NoSSEHeader, e.ServerMaxHeaderBytes, e.Xmux = 0, "", false, 0, nil
	if e.SessionPlacement == "" || e.SessionPlacement == "path" {
		e.SessionPlacement, e.SessionKey = "", ""
	}
	if e.SeqPlacement == "" || e.SeqPlacement == "path" {
		e.SeqPlacement, e.SeqKey = "", ""
	}
	// auto 时节点也读取请求体
	if slices.Contains([]string{"", "auto", "body"}, e.UplinkDataPlacement) {
		e.UplinkDataPlacement, e.UplinkDataKey, e.UplinkChunkSize = "", "", ""
	}
	if !e.XPaddingObfsMode {
		e.XPaddingKey, e.XPaddingHeader, e.XPaddingPlacement = "", "", ""
	}
	// 没有开启混淆时，节点仍按 xPaddingMethod 检查填充的长度
	if e.XPaddingMethod == "repeat-x" {
		e.XPaddingMethod = ""
	}
	return out, reflect.ValueOf(e).IsZero()
}

// sogaClientTLS 返回 TLS 参数，nil 表示不使用。
func (e endpoint) sogaClientTLS() (any, error) {
	c, client := e.server.Config, e.server.Client
	reality := c.TLSType == node.TLSReality
	if !reality && !c.UsesTLS(e.server.Protocol) {
		return nil, nil
	}
	out := map[string]any{
		"server_name": client.ServerName(c), "insecure": client.AllowInsecure, "alpn": append([]string{}, client.ALPN...), "ech": nil, "reality": nil,
	}
	if reality {
		key, shortID, err := e.reality()
		out["reality"] = map[string]any{"public_key": key, "short_id": shortID, "spider_x": nil}
		return out, err
	}
	// soga-client 的 Hysteria 2 不支持 ECH，不使用时仍能连接
	if e.server.Protocol == node.Hysteria {
		return out, nil
	}
	ech, err := c.ECHConfigList()
	if ech != nil {
		out["ech"] = map[string]any{"config": base64.StdEncoding.EncodeToString(ech)}
	}
	return out, err
}
