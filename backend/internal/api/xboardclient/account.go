package xboardclient

import (
	"cmp"
	"fmt"
	"math"
	"time"

	"github.com/gin-gonic/gin"

	"goboard/internal/api/session"
	"goboard/internal/auth"
	"goboard/internal/httpx"
	"goboard/internal/node"
	"goboard/internal/online"
	"goboard/internal/service"
	"goboard/internal/store/db"
)

// flag 是 Xboard 的开关，值为 0 或 1。
func flag(v bool) int {
	if v {
		return 1
	}
	return 0
}

func (h *Handler) guestConfig(*gin.Context, input) (any, error) {
	s := h.Settings.Get()
	var suffixes any = 0
	if s.Safe.EmailSuffixWhitelistEnabled {
		suffixes = s.Safe.EmailSuffixWhitelist
	}
	return gin.H{
		"tos_url": httpx.OrNull(s.Site.TosURL), "is_email_verify": flag(s.Safe.EmailVerificationEnabled), "is_invite_force": flag(s.Invite.InviteRequired),
		"email_whitelist_suffix": suffixes, "is_captcha": flag(s.Safe.CaptchaEnabled), "is_recaptcha": flag(s.Safe.CaptchaEnabled),
		"captcha_type": captchaType(s.Safe.CaptchaType), "recaptcha_site_key": httpx.OrNull(s.Safe.RecaptchaSiteKey),
		"recaptcha_v3_site_key": httpx.OrNull(s.Safe.RecaptchaV3SiteKey), "recaptcha_v3_score_threshold": s.Safe.RecaptchaV3MinScore,
		"turnstile_site_key": httpx.OrNull(s.Safe.TurnstileSiteKey),
		"app_description":    httpx.OrNull(s.Site.Description), "app_url": httpx.OrNull(s.Site.SiteURL), "logo": httpx.OrNull(s.Site.LogoURL),
	}, nil
}

func captchaType(t service.CaptchaType) string {
	switch t {
	case service.CaptchaRecaptcha, service.CaptchaTurnstile:
		return string(t)
	case service.CaptchaRecaptchaV3:
		return "recaptcha-v3"
	default:
		panic("未知人机验证类型：" + string(t))
	}
}

func (h *Handler) userConfig(*gin.Context, input) (any, error) {
	s := h.Settings.Get()
	return gin.H{
		// 客户端只会发送订阅地址来绑定，而机器人只接受网页生成的绑定码
		"is_telegram": 0, "telegram_discuss_link": httpx.OrNull(s.Telegram.DiscussLink), "stripe_pk": nil,
		"withdraw_methods": append([]string{}, s.Invite.WithdrawMethods...), "withdraw_close": flag(!s.Invite.WithdrawEnabled),
		"currency": s.Site.Currency, "currency_symbol": s.Site.CurrencySymbol,
		"commission_distribution_enable": flag(s.Invite.DistributionEnabled), "commission_distribution_l1": s.Invite.DistributionRateL1,
		"commission_distribution_l2": s.Invite.DistributionRateL2, "commission_distribution_l3": s.Invite.DistributionRateL3,
	}, nil
}

func (h *Handler) appVersion(c *gin.Context, in input) (any, error) {
	if _, err := h.Subscriptions.ByToken(c.Request.Context(), in["token"], c.ClientIP()); err != nil {
		return nil, err
	}
	app := h.Settings.Get().App
	return gin.H{
		"windows_version": httpx.OrNull(app.WindowsVersion), "windows_download_url": httpx.OrNull(app.WindowsDownloadURL),
		"macos_version": httpx.OrNull(app.MacOSVersion), "macos_download_url": httpx.OrNull(app.MacOSDownloadURL),
		"android_version": httpx.OrNull(app.AndroidVersion), "android_download_url": httpx.OrNull(app.AndroidDownloadURL),
	}, nil
}

// admitGuest 在 App 没有完成人机验证时拒绝请求。
func (h *Handler) admitGuest(in input) error {
	return h.Settings.Get().Safe.RequireCaptcha(in.captcha())
}

func (h *Handler) sendEmailCode(c *gin.Context, in input) (any, error) {
	if err := h.admitGuest(in); err != nil {
		return nil, err
	}
	return nil, h.Accounts.SendAnyCode(c.Request.Context(), in["email"], in.captcha(), clientOf(c))
}

func (h *Handler) sendLoginLink(c *gin.Context, in input) (any, error) {
	if err := h.admitGuest(in); err != nil {
		return nil, err
	}
	return nil, h.Accounts.SendLoginLink(c.Request.Context(), in["email"], in.redirect(), in.captcha(), clientOf(c))
}

func (h *Handler) register(c *gin.Context, in input) (any, error) {
	if err := h.admitGuest(in); err != nil {
		return nil, err
	}
	s, err := h.Accounts.Register(c.Request.Context(), service.RegisterInput{
		Email: in["email"], Password: in["password"], EmailCode: in["email_code"], InviteCode: in["invite_code"], CaptchaToken: in.captcha(),
	}, clientOf(c))
	return h.authData(c, s, err)
}

func (h *Handler) login(c *gin.Context, in input) (any, error) {
	s, err := h.Accounts.Login(c.Request.Context(), auth.AudienceUser, in["email"], in["password"], clientOf(c))
	return h.authData(c, s, err)
}

func (h *Handler) authData(c *gin.Context, s *service.Session, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	claims, err := h.Accounts.Claims(auth.AudienceUser, s.Token)
	if err != nil {
		return nil, err
	}
	u, err := h.Accounts.Verify(c.Request.Context(), auth.AudienceUser, claims, c.ClientIP())
	if err != nil {
		return nil, err
	}
	// 用户端的令牌不能管理面板，因此不告知账号是不是管理员
	return gin.H{"token": u.SubscribeToken, "auth_data": "Bearer " + s.Token, "is_admin": false}, nil
}

func (h *Handler) resetPassword(c *gin.Context, in input) (any, error) {
	return nil, h.Accounts.ResetPassword(c.Request.Context(), service.ResetPasswordInput{
		Email: in["email"], EmailCode: in["email_code"], Password: in["password"],
	}, clientOf(c))
}

func (h *Handler) visitInvite(c *gin.Context, in input) (any, error) {
	return nil, h.Invites.Visit(c.Request.Context(), in["invite_code"], c.ClientIP())
}

// expiredAt 返回到期时间，长期有效时为 null，没有套餐时为 0。
func expiredAt(u *db.User) *int64 {
	if u.PlanID == nil {
		return new(int64)
	}
	return httpx.Unix(u.ExpiredAt)
}

func (h *Handler) info(c *gin.Context, _ input) (any, error) {
	u := session.Current(c)
	return gin.H{
		"email": u.Email, "uuid": u.Uuid, "avatar_url": nil, "transfer_enable": u.TrafficLimit, "plan_id": u.PlanID, "expired_at": expiredAt(u),
		"balance": u.Balance, "commission_balance": u.CommissionBalance, "discount": u.Discount, "commission_rate": u.CommissionRate,
		"banned": false, "remind_expire": u.RemindExpire, "remind_traffic": u.RemindTraffic, "telegram_id": u.TelegramID,
		"created_at": u.CreatedAt.Unix(), "last_login_at": httpx.Unix(u.LastLoginAt),
	}, nil
}

func (h *Handler) update(c *gin.Context, in input) (any, error) {
	u := session.Current(c)
	expire, err := in.bool("remind_expire", u.RemindExpire)
	if err != nil {
		return nil, err
	}
	traffic, err := in.bool("remind_traffic", u.RemindTraffic)
	if err != nil {
		return nil, err
	}
	return nil, h.Accounts.SetReminders(c.Request.Context(), u.ID, expire, traffic)
}

func (h *Handler) stat(c *gin.Context, _ input) (any, error) {
	s, err := h.Accounts.Summary(c.Request.Context(), session.Current(c).ID)
	if err != nil {
		return nil, err
	}
	return []int64{s.PendingOrders, s.OpenTickets, s.Invitees}, nil
}

func (h *Handler) changePassword(c *gin.Context, in input) (any, error) {
	return nil, h.Accounts.ChangePasswordAndSignOut(c.Request.Context(), session.Current(c), in["old_password"], in["new_password"], clientOf(c))
}

func (h *Handler) quickLoginURL(c *gin.Context, in input) (any, error) {
	url, _, err := h.Accounts.QuickLoginURL(c.Request.Context(), session.ActorOf(c), in.redirect())
	return url, err
}

func (h *Handler) listSessions(c *gin.Context, _ input) (any, error) {
	rows, err := h.Accounts.Sessions(c.Request.Context(), auth.AudienceUser, session.Current(c).ID)
	if err != nil {
		return nil, err
	}
	out := make([]gin.H, len(rows))
	for i, r := range rows {
		out[i] = gin.H{"id": r.ID, "name": "", "ip": r.Ip, "ua": r.UserAgent, "created_at": r.CreatedAt, "last_used_at": r.LastSeenAt}
		if r.ID == session.CurrentID(c) {
			// 客户端用它识别当前设备
			out[i]["auth_data"] = c.GetHeader("Authorization")
		}
	}
	return out, nil
}

func (h *Handler) removeSession(c *gin.Context, in input) (any, error) {
	id, err := httpx.ParseID(in["session_id"])
	if err != nil {
		return nil, err
	}
	return nil, h.Accounts.RevokeSession(c.Request.Context(), auth.AudienceUser, session.Current(c).ID, id)
}

// subscribeURL 是完整的订阅地址，没有设置网址时只有路径。
func (h *Handler) subscribeURL(token string) string {
	s := h.Settings.Get()
	return cmp.Or(s.SubscribeURL(token), s.SubscribePath(token))
}

func (h *Handler) subscription(c *gin.Context, _ input) (any, error) {
	u := session.Current(c)
	out := gin.H{
		"plan_id": u.PlanID, "token": u.SubscribeToken, "email": u.Email, "uuid": u.Uuid, "expired_at": expiredAt(u), "u": u.Upload, "d": u.Download,
		"transfer_enable": u.TrafficLimit, "device_limit": u.DeviceLimit, "speed_limit": u.SpeedLimit, "next_reset_at": httpx.Unix(u.NextResetAt),
		"reset_day": nil, "alive_ip": h.Tracker.Devices(u.ID), "subscribe_url": h.subscribeURL(u.SubscribeToken), "plan": nil,
	}
	if u.NextResetAt != nil {
		out["reset_day"] = max(0, int(math.Ceil(time.Until(*u.NextResetAt).Hours()/24)))
	}
	if u.PlanID != nil {
		offer, err := h.Orders.Offer(c.Request.Context(), u, *u.PlanID)
		if err != nil {
			return nil, err
		}
		out["plan"] = h.newOffer(c, offer)
	}
	return out, nil
}

func (h *Handler) resetSubscription(c *gin.Context, _ input) (any, error) {
	token, err := h.Accounts.ResetSubscription(c.Request.Context(), session.ActorOf(c), session.Current(c).ID, true)
	if err != nil {
		return nil, err
	}
	return h.subscribeURL(token), nil
}

// trafficLogs 返回本月的流量，日期最近的在前，每天按倍率各一条。Xboard 的流量是乘以倍率之后的。
func (h *Handler) trafficLogs(c *gin.Context, _ input) (any, error) {
	rows, err := h.Stats.User(c.Request.Context(), session.Current(c).ID, time.Now().Day())
	if err != nil {
		return nil, err
	}
	out := make([]gin.H, len(rows))
	for i, r := range rows {
		y, m, d := r.Date.Date()
		out[len(rows)-1-i] = gin.H{
			"record_at": time.Date(y, m, d, 0, 0, 0, 0, time.Local).Unix(), "u": r.Upload * int64(r.RatePercent) / 100, "d": r.Download * int64(r.RatePercent) / 100,
			"server_rate": float64(r.RatePercent) / 100, "user_id": session.Current(c).ID,
		}
	}
	return out, nil
}

// listServers 返回节点的名称和状态，用户不可用时为空。连接参数在订阅中。
func (h *Handler) listServers(c *gin.Context, _ input) (any, error) {
	u, now := session.Current(c), time.Now()
	out := []gin.H{}
	if service.StatusOf(u, now) != service.StatusActive {
		return out, nil
	}
	rows, err := h.Subscriptions.Servers(c.Request.Context(), u)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		s := &rows[i]
		state := h.Tracker.Server(service.ServiceID(s))
		isOnline := flag(state.State != online.Offline)
		var version any
		if s.Protocol == node.Hysteria {
			version = 2
		}
		out = append(out, gin.H{
			"id": s.ID, "type": s.Protocol, "version": version, "name": s.Name, "rate": float64(s.RateRanges.At(now, s.RatePercent)) / 100,
			"tags": append([]string{}, s.Tags...), "is_online": isOnline, "last_check_at": httpx.Unix(state.LastSeen),
			"cache_key": fmt.Sprintf("%s-%d-%d-%d", s.Protocol, s.ID, s.UpdatedAt.Unix(), isOnline),
		})
	}
	return out, nil
}
