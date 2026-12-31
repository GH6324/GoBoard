// Package xboardclient 提供与 Xboard 相同的用户接口，供为 Xboard 开发的客户端使用。业务规则与用户端相同，只转换请求和响应的格式。
package xboardclient

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"goboard/internal/api/client"
	"goboard/internal/api/session"
	"goboard/internal/auth"
	"goboard/internal/httpx"
	"goboard/internal/online"
	"goboard/internal/service"
)

type Handler struct {
	Accounts      *service.Accounts
	Orders        *service.Orders
	Payments      *service.Payments
	Settings      *service.SettingsStore
	Stats         *service.Stats
	Subscriptions *service.Subscriptions
	Tracker       *online.Tracker
	Notices       *service.Notices
	Knowledge     *service.Knowledge
	Tickets       *service.Tickets
	Invites       *service.Invites
	Commissions   *service.Commissions
	Withdrawals   *service.Withdrawals
	GiftCards     *service.GiftCards
	Subscribe     *client.Handler
}

// Register 注册路由。不需要登录的接口注册在 r 上，其余都挂在 private 上。
func (h *Handler) Register(r *gin.RouterGroup) {
	r = r.Group("", prepare)
	r.OPTIONS("/*path", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	r.GET("/guest/comm/config", handler(h.guestConfig).gin)
	r.GET("/guest/plan/fetch", handler(h.listPublicPlans).gin)
	r.POST("/passport/auth/register", handler(h.register).gin)
	r.POST("/passport/auth/login", handler(h.login).gin)
	r.POST("/passport/auth/forget", handler(h.resetPassword).gin)
	r.POST("/passport/auth/loginWithMailLink", handler(h.sendLoginLink).gin)
	r.POST("/passport/comm/sendEmailVerify", handler(h.sendEmailCode).gin)
	r.POST("/passport/comm/pv", handler(h.visitInvite).gin)
	// 凭订阅令牌识别用户
	r.GET("/client/subscribe", h.Subscribe.Legacy)
	r.GET("/client/app/getVersion", handler(h.appVersion).gin)

	private := r.Group("", func(c *gin.Context) {
		if err := h.sessions().Authenticate(c); err != nil {
			abort(c, err)
		}
	})
	user := private.Group("/user")
	user.GET("/checkLogin", handler(func(*gin.Context, input) (any, error) { return gin.H{"is_login": true}, nil }).gin)
	user.GET("/info", handler(h.info).gin)
	user.POST("/update", handler(h.update).gin)
	user.GET("/getStat", handler(h.stat).gin)
	user.POST("/changePassword", handler(h.changePassword).gin)
	user.POST("/getQuickLoginUrl", handler(h.quickLoginURL).gin)
	user.GET("/getActiveSession", handler(h.listSessions).gin)
	user.POST("/removeActiveSession", handler(h.removeSession).gin)
	user.GET("/getSubscribe", handler(h.subscription).gin)
	user.GET("/resetSecurity", handler(h.resetSubscription).gin)
	user.GET("/stat/getTrafficLog", handler(h.trafficLogs).gin)
	user.GET("/server/fetch", handler(h.listServers).gin)
	user.GET("/comm/config", handler(h.userConfig).gin)
	user.GET("/plan/fetch", handler(h.listPlans).gin)
	user.POST("/coupon/check", handler(h.checkCoupon).gin)
	user.POST("/order/save", handler(h.createOrder).gin)
	user.GET("/order/fetch", handler(h.listOrders).gin)
	user.GET("/order/detail", handler(h.getOrder).gin)
	user.GET("/order/check", handler(h.getOrderStatus).gin)
	user.POST("/order/cancel", handler(h.cancelOrder).gin)
	user.GET("/order/getPaymentMethod", handler(h.listPaymentMethods).gin)
	user.POST("/order/checkout", handler(h.checkout).gin)
	user.POST("/gift-card/check", handler(h.checkGiftCard).gin)
	user.POST("/gift-card/redeem", handler(h.redeemGiftCard).gin)
	user.GET("/gift-card/history", handler(h.listGiftHistory).gin)
	user.GET("/invite/fetch", handler(h.invite).gin)
	user.GET("/invite/save", handler(h.createInviteCode).gin)
	user.GET("/invite/details", handler(h.listCommissions).gin)
	user.POST("/transfer", handler(h.transferCommission).gin)
	user.POST("/ticket/withdraw", handler(h.withdraw).gin)
	user.GET("/notice/fetch", handler(h.listNotices).gin)
	user.GET("/knowledge/fetch", handler(h.knowledge).gin)
	user.GET("/ticket/fetch", handler(h.tickets).gin)
	user.POST("/ticket/save", handler(h.createTicket).gin)
	user.POST("/ticket/reply", handler(h.replyTicket).gin)
	user.POST("/ticket/close", handler(h.closeTicket).gin)
}

// prepare 允许网页技术开发的客户端跨域访问，它们凭 Authorization 而不是 Cookie 登录。Xboard 的客户端用 Content-Language 说明语言。
func prepare(c *gin.Context) {
	c.Header("Access-Control-Allow-Origin", "*")
	c.Header("Access-Control-Allow-Methods", "GET, POST")
	c.Header("Access-Control-Allow-Headers", "*, Authorization")
	if lang := c.GetHeader("Content-Language"); lang != "" {
		c.Request.Header.Set("Accept-Language", lang)
	}
}

func (h *Handler) sessions() *session.Handler {
	return &session.Handler{Audience: auth.AudienceUser, Accounts: h.Accounts}
}

func clientOf(c *gin.Context) service.Client {
	client := session.ClientOf(c)
	client.App = true
	return client
}

// handler 返回响应中的 data，nil 表示操作成功而没有数据。
type handler func(c *gin.Context, in input) (any, error)

// raw 是不使用统一格式的完整响应。
type raw gin.H

func (h handler) gin(c *gin.Context) {
	var data any
	in, err := readInput(c)
	if err == nil {
		data, err = h(c, in)
	}
	if err != nil {
		abort(c, err)
		return
	}
	if r, ok := data.(raw); ok {
		c.JSON(http.StatusOK, r)
		return
	}
	if data == nil {
		data = true
	}
	c.JSON(http.StatusOK, gin.H{"status": "success", "message": "操作成功", "data": data, "error": nil})
}

// abort 终止请求并返回错误。与 Xboard 一样，登录失效的状态是 403，其他业务错误是 400：客户端把 401 和 403 当作登录失效。
func abort(c *gin.Context, err error) {
	e, message := httpx.Describe(c, err)
	status := http.StatusBadRequest
	switch {
	case e == httpx.ErrUnauthorized:
		status = http.StatusForbidden
	case e.Status == http.StatusTooManyRequests, e.Status == http.StatusInternalServerError, e.Status == http.StatusServiceUnavailable:
		status = e.Status
	}
	c.AbortWithStatusJSON(status, gin.H{"status": "fail", "message": message, "data": nil, "error": nil})
}

// input 是请求的参数。与 Xboard 一样，不区分网址参数、表单和 JSON，数字和布尔值也可以是字符串。
type input map[string]string

func readInput(c *gin.Context) (input, error) {
	if err := httpx.ReadBody(c); err != nil {
		return nil, err
	}
	in := input{}
	if c.ContentType() == gin.MIMEJSON {
		if err := in.readJSON(c); err != nil {
			return nil, err
		}
	} else if err := c.Request.ParseMultipartForm(c.Request.ContentLength); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		return nil, httpx.ErrBadRequest
	}
	for name, values := range c.Request.PostForm {
		in[name] = values[0]
	}
	for name, values := range c.Request.URL.Query() {
		if _, ok := in[name]; !ok {
			in[name] = values[0]
		}
	}
	for name, v := range in {
		in[name] = strings.ToValidUTF8(v, "")
	}
	return in, nil
}

// readJSON 读取请求体，可以为空。忽略 null 以及用不到的数组和对象。
func (in input) readJSON(c *gin.Context) error {
	if c.Request.ContentLength == 0 {
		return nil
	}
	var values map[string]any
	dec := json.NewDecoder(c.Request.Body)
	dec.UseNumber()
	if err := dec.Decode(&values); err != nil {
		return httpx.ErrBadRequest
	}
	for name, v := range values {
		switch v := v.(type) {
		case string, bool:
			in[name] = fmt.Sprint(v)
		case json.Number:
			// 有的客户端用浮点数计算金额，整数会写成 1000.0
			n := v.String()
			if whole, zeros, ok := strings.Cut(n, "."); ok && strings.Trim(zeros, "0") == "" {
				n = whole
			}
			in[name] = n
		}
	}
	return nil
}

// int 读取整数，没有时返回 fallback。
func (in input) int(name string, fallback int64) (int64, error) {
	if in[name] == "" {
		return fallback, nil
	}
	n, err := strconv.ParseInt(in[name], 10, 64)
	if err != nil {
		return 0, httpx.ErrBadRequest
	}
	return n, nil
}

// bool 读取布尔值，没有时返回 fallback。
func (in input) bool(name string, fallback bool) (bool, error) {
	if in[name] == "" {
		return fallback, nil
	}
	v, err := strconv.ParseBool(in[name])
	if err != nil {
		return false, httpx.ErrBadRequest
	}
	return v, nil
}

// page 读取分页参数，每页 limit 条，最多 maxRows 条。
func (in input) page(name string, limit int64) (httpx.Page, error) {
	page, err := in.int(name, 1)
	if err != nil {
		return httpx.Page{}, err
	}
	limit = min(limit, maxRows)
	return httpx.PageOf(page, limit)
}

// captcha 是客户端提交的人机验证令牌，参数名因服务商而异。
func (in input) captcha() string {
	return cmp.Or(in["turnstile_token"], in["recaptcha_v3_token"], in["recaptcha_data"])
}

// redirects 是 Xboard 的页面对应的用户端页面，没有列出的打开首页。
var redirects = map[string]string{
	"plan": "/plans", "order": "/orders", "node": "/servers", "profile": "/account", "invite": "/invites", "ticket": "/tickets",
	"knowledge": "/knowledge", "traffic": "/traffic",
}

// redirect 返回登录后打开的页面，Xboard 的格式如 plan 和 /#/order/订单号。
func (in input) redirect() string {
	name, rest, nested := strings.Cut(strings.TrimLeft(in["redirect"], "/#"), "/")
	path := redirects[name]
	if path != "" && nested {
		path += "/" + rest
	}
	return path
}
