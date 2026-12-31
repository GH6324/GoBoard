// Package sogaclient 提供 soga 客户端使用的 soga-client-v1 接口。业务规则与用户端相同，只转换请求和响应的格式。
package sogaclient

import (
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"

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
}

// Register 注册路由。不需要登录的接口注册在 r 上，其余都挂在 private 上。
func (h *Handler) Register(r *gin.RouterGroup) {
	r.GET("/config", handler(h.config).gin)
	r.GET("/plans", handler(h.listPlans).gin)
	r.GET("/plan", handler(h.getPlan).gin)
	r.GET("/app/version", handler(h.appVersion).gin)
	r.POST("/auth/email_code", handler(h.sendEmailCode).gin)
	r.POST("/auth/register", handler(h.register).gin)
	r.POST("/auth/login", handler(h.login).gin)
	r.POST("/auth/reset_password", handler(h.resetPassword).gin)

	private := r.Group("", func(c *gin.Context) {
		if err := h.sessions().Authenticate(c); err != nil {
			abort(c, err)
		}
	})
	private.POST("/auth/logout", handler(h.logout).gin)
	private.GET("/me", handler(h.me).gin)
	private.POST("/me/update", handler(h.updateMe).gin)
	private.GET("/me/stat", handler(h.stat).gin)
	private.POST("/me/change_password", handler(h.changePassword).gin)
	private.POST("/me/web_login_url", handler(h.webLoginURL).gin)
	private.GET("/me/sessions", handler(h.listSessions).gin)
	private.POST("/me/session/remove", handler(h.removeSession).gin)
	private.POST("/me/telegram/unbind", handler(h.unbindTelegram).gin)
	private.GET("/subscription", handler(h.subscription).gin)
	private.POST("/subscription/reset", handler(h.resetSubscription).gin)
	private.GET("/traffic_logs", handler(h.trafficLogs).gin)
	private.GET("/servers", handler(h.servers).gin)
	private.POST("/coupon/check", handler(h.checkCoupon).gin)
	private.POST("/order/create", handler(h.createOrder).gin)
	private.GET("/orders", handler(h.listOrders).gin)
	private.GET("/order", handler(h.getOrder).gin)
	private.POST("/order/cancel", handler(h.cancelOrder).gin)
	private.GET("/payment_methods", handler(h.listPaymentMethods).gin)
	private.POST("/order/checkout", handler(h.checkout).gin)
	private.POST("/gift_card/check", handler(h.checkGiftCard).gin)
	private.POST("/gift_card/redeem", handler(h.redeemGiftCard).gin)
	private.GET("/gift_card/history", handler(h.listGiftHistory).gin)
	private.GET("/invite", handler(h.invite).gin)
	private.POST("/invite/create", handler(h.createInviteCode).gin)
	private.GET("/invite/commissions", handler(h.listCommissions).gin)
	private.POST("/invite/transfer", handler(h.transferCommission).gin)
	private.POST("/invite/withdraw", handler(h.withdraw).gin)
	private.GET("/notices", handler(h.listNotices).gin)
	private.GET("/knowledge", handler(h.listKnowledge).gin)
	private.GET("/knowledge/article", handler(h.getArticle).gin)
	private.GET("/tickets", handler(h.listTickets).gin)
	private.GET("/ticket", handler(h.getTicket).gin)
	private.POST("/ticket/create", handler(h.createTicket).gin)
	private.POST("/ticket/reply", handler(h.replyTicket).gin)
	private.POST("/ticket/close", handler(h.closeTicket).gin)
}

func (h *Handler) sessions() *session.Handler {
	return &session.Handler{Audience: auth.AudienceUser, Accounts: h.Accounts}
}

// handler 返回响应中的 data，nil 表示没有数据。
type handler func(c *gin.Context) (any, error)

// page 是分页结果，处理函数返回它时响应中带有 pagination。
type page struct {
	items any
	total int64
	httpx.Page
}

func (h handler) gin(c *gin.Context) {
	var data any
	err := httpx.ReadBody(c)
	if err == nil {
		data, err = h(c)
	}
	if err != nil {
		abort(c, err)
		return
	}
	out := gin.H{"success": true}
	if p, ok := data.(page); ok {
		out["data"] = p.items
		out["pagination"] = gin.H{"page": p.Offset/p.Limit + 1, "page_size": p.Limit, "total": p.total}
	} else if data != nil {
		out["data"] = data
	}
	c.JSON(http.StatusOK, out)
}

// codeSignedOut 使客户端清除登录状态，HTTP 状态 401 的作用相同。
const codeSignedOut = 1001

// abort 终止请求并返回错误。业务错误的 HTTP 状态是 200，由客户端直接显示说明：
// 客户端对 401、403、404 有固定的处理，会把密码错误等当作登录失效。
func abort(c *gin.Context, err error) {
	e, message := httpx.Describe(c, err)
	status, body := http.StatusOK, gin.H{"message": message}
	switch {
	case e == httpx.ErrUnauthorized:
		status, body["code"] = http.StatusUnauthorized, codeSignedOut
	case e.Status == http.StatusTooManyRequests, e.Status == http.StatusInternalServerError, e.Status == http.StatusServiceUnavailable:
		status = e.Status
	}
	c.AbortWithStatusJSON(status, gin.H{"success": false, "error": body})
}

// bind 解析 JSON 请求体。与用户端不同，忽略不认识的字段，使新版本的客户端仍能使用。
func bind[T any](c *gin.Context) (T, error) {
	var v T
	if err := json.NewDecoder(c.Request.Body).Decode(&v); err != nil {
		return v, httpx.ErrBadRequest
	}
	return v, nil
}
