package sogaclient

import (
	"cmp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"goboard/internal/api/session"
	"goboard/internal/auth"
	"goboard/internal/httpx"
	"goboard/internal/service"
)

func (h *Handler) config(*gin.Context) (any, error) {
	s := h.Settings.Get()
	suffixes := []string{}
	if s.Safe.EmailSuffixWhitelistEnabled {
		suffixes = s.Safe.EmailSuffixWhitelist
	}
	return gin.H{
		"site_name": s.Site.Name, "site_url": httpx.OrNull(s.Site.SiteURL), "tos_url": httpx.OrNull(s.Site.TosURL),
		"currency": s.Site.Currency, "currency_symbol": s.Site.CurrencySymbol,
		"register": gin.H{
			"enabled": s.Site.RegistrationEnabled, "email_verify": s.Safe.EmailVerificationEnabled,
			"invite_required": s.Invite.InviteRequired, "email_whitelist": suffixes,
		},
		// 客户端只会发送订阅地址来绑定，而机器人只接受网页生成的绑定码
		"telegram": gin.H{"enabled": false, "bot_username": "", "discuss_url": httpx.OrNull(s.Telegram.DiscussLink)},
		"commission": gin.H{
			"withdraw_enabled": s.Invite.WithdrawEnabled, "withdraw_methods": append([]string{}, s.Invite.WithdrawMethods...),
			"withdraw_minimum": s.Invite.WithdrawMin, "distribution_enabled": s.Invite.DistributionEnabled,
			"distribution_rates": []int32{s.Invite.DistributionRateL1, s.Invite.DistributionRateL2, s.Invite.DistributionRateL3},
		},
		"features": gin.H{
			"deposit": false, "gift_card": true, "gift_card_preview": true, "telegram_unbind": true, "new_period": false, "sessions": true,
		},
	}, nil
}

func (h *Handler) appVersion(*gin.Context) (any, error) {
	release := func(version, url string) any {
		if version == "" || url == "" {
			return nil
		}
		return gin.H{"version": version, "download_url": url}
	}
	app := h.Settings.Get().App
	return gin.H{
		"windows": release(app.WindowsVersion, app.WindowsDownloadURL), "macos": release(app.MacOSVersion, app.MacOSDownloadURL),
		"android": release(app.AndroidVersion, app.AndroidDownloadURL),
	}, nil
}

func clientOf(c *gin.Context) service.Client {
	client := session.ClientOf(c)
	client.App = true
	return client
}

func (h *Handler) sendEmailCode(c *gin.Context) (any, error) {
	in, err := bind[struct {
		Email string              `json:"email"`
		Scene service.CodePurpose `json:"scene"`
	}](c)
	if err != nil {
		return nil, err
	}
	if err := h.Settings.Get().Safe.RequireCaptcha(""); err != nil {
		return nil, err
	}
	return nil, h.Accounts.SendCode(c.Request.Context(), in.Scene, in.Email, "", clientOf(c))
}

func newSession(s *service.Session, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	// 用户端的令牌不能管理面板，因此不告知账号是不是管理员
	return gin.H{"access_token": s.Token, "expires_at": s.ExpiresAt.Unix(), "is_admin": false}, nil
}

func (h *Handler) register(c *gin.Context) (any, error) {
	in, err := bind[service.RegisterInput](c)
	if err != nil {
		return nil, err
	}
	if err := h.Settings.Get().Safe.RequireCaptcha(""); err != nil {
		return nil, err
	}
	return newSession(h.Accounts.Register(c.Request.Context(), in, clientOf(c)))
}

func (h *Handler) login(c *gin.Context) (any, error) {
	in, err := bind[struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}](c)
	if err != nil {
		return nil, err
	}
	return newSession(h.Accounts.Login(c.Request.Context(), auth.AudienceUser, in.Email, in.Password, clientOf(c)))
}

func (h *Handler) resetPassword(c *gin.Context) (any, error) {
	in, err := bind[service.ResetPasswordInput](c)
	if err != nil {
		return nil, err
	}
	return nil, h.Accounts.ResetPassword(c.Request.Context(), in, clientOf(c))
}

func (h *Handler) logout(c *gin.Context) (any, error) { return h.sessions().Logout(c) }

func (h *Handler) me(c *gin.Context) (any, error) {
	u := session.Current(c)
	return gin.H{
		"email": u.Email, "avatar_url": nil, "balance": u.Balance, "commission_balance": u.CommissionBalance,
		"discount": u.Discount, "commission_rate": u.CommissionRate, "remind_expire": u.RemindExpire, "remind_traffic": u.RemindTraffic,
		"telegram_id": u.TelegramID, "created_at": u.CreatedAt.Unix(), "last_login_at": httpx.Unix(u.LastLoginAt),
	}, nil
}

func (h *Handler) updateMe(c *gin.Context) (any, error) {
	in, err := bind[struct {
		Expire  *bool `json:"remind_expire"`
		Traffic *bool `json:"remind_traffic"`
	}](c)
	if err != nil {
		return nil, err
	}
	u := session.Current(c)
	expire, traffic := u.RemindExpire, u.RemindTraffic
	if in.Expire != nil {
		expire = *in.Expire
	}
	if in.Traffic != nil {
		traffic = *in.Traffic
	}
	return nil, h.Accounts.SetReminders(c.Request.Context(), u.ID, expire, traffic)
}

func (h *Handler) stat(c *gin.Context) (any, error) {
	s, err := h.Accounts.Summary(c.Request.Context(), session.Current(c).ID)
	if err != nil {
		return nil, err
	}
	return gin.H{"pending_orders": s.PendingOrders, "open_tickets": s.OpenTickets, "invited_users": s.Invitees}, nil
}

func (h *Handler) changePassword(c *gin.Context) (any, error) {
	in, err := bind[struct {
		Old string `json:"old_password"`
		New string `json:"new_password"`
	}](c)
	if err != nil {
		return nil, err
	}
	return nil, h.Accounts.ChangePasswordAndSignOut(c.Request.Context(), session.Current(c), in.Old, in.New, clientOf(c))
}

func (h *Handler) webLoginURL(c *gin.Context) (any, error) {
	in, err := bind[struct {
		Redirect string `json:"redirect"`
	}](c)
	if err != nil {
		return nil, err
	}
	if in.Redirect != "" && !strings.HasPrefix(in.Redirect, "/") {
		in.Redirect = "/" + in.Redirect
	}
	url, expiresAt, err := h.Accounts.QuickLoginURL(c.Request.Context(), session.ActorOf(c), in.Redirect)
	if err != nil {
		return nil, err
	}
	return gin.H{"url": url, "expires_at": expiresAt.Unix()}, nil
}

func (h *Handler) listSessions(c *gin.Context) (any, error) {
	rows, err := h.Accounts.Sessions(c.Request.Context(), auth.AudienceUser, session.Current(c).ID)
	if err != nil {
		return nil, err
	}
	out := make([]gin.H, len(rows))
	for i, r := range rows {
		out[i] = gin.H{
			"id": strconv.FormatInt(r.ID, 10), "ip": httpx.OrNull(r.Ip), "user_agent": httpx.OrNull(r.UserAgent),
			"login_at": r.CreatedAt.Unix(), "last_used_at": r.LastSeenAt.Unix(), "is_current": r.ID == session.CurrentID(c),
		}
	}
	return out, nil
}

func (h *Handler) removeSession(c *gin.Context) (any, error) {
	in, err := bind[struct {
		ID string `json:"id"`
	}](c)
	if err != nil {
		return nil, err
	}
	id, err := httpx.ParseID(in.ID)
	if err != nil {
		return nil, err
	}
	return nil, h.Accounts.RevokeSession(c.Request.Context(), auth.AudienceUser, session.Current(c).ID, id)
}

func (h *Handler) unbindTelegram(c *gin.Context) (any, error) {
	return nil, h.Accounts.UnbindTelegram(c.Request.Context(), session.Current(c).ID)
}

// subscribeURL 是完整的订阅地址，没有设置网址时只有路径。
func (h *Handler) subscribeURL(token string) string {
	s := h.Settings.Get()
	return cmp.Or(s.SubscribeURL(token), s.SubscribePath(token))
}

func (h *Handler) subscription(c *gin.Context) (any, error) {
	u := session.Current(c)
	name, err := h.Accounts.PlanName(c.Request.Context(), u)
	if err != nil {
		return nil, err
	}
	var plan any
	if u.PlanID != nil {
		plan = gin.H{"id": *u.PlanID, "name": name}
	}
	status := service.StatusOf(u, time.Now())
	return gin.H{
		"plan": plan, "upload": u.Upload, "download": u.Download, "transfer_enable": u.TrafficLimit,
		"expired_at": httpx.Unix(u.ExpiredAt), "is_expired": status == service.StatusNone || status == service.StatusExpired,
		"next_reset_at": httpx.Unix(u.NextResetAt), "device_limit": u.DeviceLimit, "speed_limit": u.SpeedLimit,
		"alive_ip": h.Tracker.Devices(u.ID), "subscribe_url": h.subscribeURL(u.SubscribeToken), "can_new_period": false,
	}, nil
}

func (h *Handler) resetSubscription(c *gin.Context) (any, error) {
	token, err := h.Accounts.ResetSubscription(c.Request.Context(), session.ActorOf(c), session.Current(c).ID, true)
	if err != nil {
		return nil, err
	}
	return gin.H{"subscribe_url": h.subscribeURL(token)}, nil
}

// trafficLogs 返回本月的流量，日期最近的在前，每天按倍率各一条。
func (h *Handler) trafficLogs(c *gin.Context) (any, error) {
	rows, err := h.Stats.User(c.Request.Context(), session.Current(c).ID, time.Now().Day())
	if err != nil {
		return nil, err
	}
	out := make([]gin.H, len(rows))
	for i, r := range rows {
		y, m, d := r.Date.Date()
		out[len(rows)-1-i] = gin.H{
			"record_at": time.Date(y, m, d, 0, 0, 0, 0, time.Local).Unix(),
			"upload":    r.Upload, "download": r.Download, "rate": float64(r.RatePercent) / 100,
		}
	}
	return out, nil
}
