package service

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"goboard/internal/auth"
	"goboard/internal/billing"
	"goboard/internal/httpx"
	"goboard/internal/pay"
	"goboard/internal/store/db"
)

// 本文件是各种 App 接口共用的操作：它们的请求和响应由已有的规范决定，没有网页中的确认步骤。

// RequireCaptcha 在开启人机验证而 App 没有提交令牌时返回错误，多数 App 没有办法完成验证。
func (s *SafeSettings) RequireCaptcha(token string) error {
	if s.CaptchaEnabled && token == "" {
		return httpx.New(http.StatusForbidden, "captcha_required", "本站开启了人机验证，请在网站上注册或找回密码")
	}
	return nil
}

// UserSummary 是 App 首页显示的数量。
type UserSummary struct {
	PendingOrders, OpenTickets, Invitees int64
}

func (a *Accounts) Summary(ctx context.Context, userID int64) (out UserSummary, err error) {
	if out.PendingOrders, err = a.store.CountUserOrders(ctx, db.CountUserOrdersParams{UserID: &userID, Status: billing.OrderPending}); err != nil {
		return out, err
	}
	if out.OpenTickets, err = a.store.CountOpenTickets(ctx, userID); err != nil {
		return out, err
	}
	out.Invitees, err = a.store.CountInvitees(ctx, &userID)
	return out, err
}

// ChangePasswordAndSignOut 修改用户端的密码，包括当前设备在内都要重新登录。
func (a *Accounts) ChangePasswordAndSignOut(ctx context.Context, user *db.User, current, next string, client Client) error {
	s, err := a.ChangePassword(ctx, auth.AudienceUser, user, current, next, true, client)
	if err != nil {
		return err
	}
	// 响应中没有位置返回新的令牌，注销它以免留在设备列表中。密码已经修改，注销失败不影响结果
	if claims, err := a.Claims(auth.AudienceUser, s.Token); err == nil {
		_ = a.Logout(ctx, auth.AudienceUser, user.ID, claims.SessionID)
	}
	return nil
}

// QuickLoginURL 与 QuickLogin 相同，返回完整的网址。
func (a *Accounts) QuickLoginURL(ctx context.Context, actor Actor, redirect string) (string, time.Time, error) {
	site := a.settings.Get().Site.SiteURL
	if site == "" {
		return "", time.Time{}, httpx.Conflict("本站没有设置网址，请直接打开网站登录")
	}
	path, expiresAt, err := a.QuickLogin(ctx, actor, redirect)
	return site + path, expiresAt, err
}

// Purchasable 判断能否购买套餐的周期，名额已满时视为可以，由调用方显示为售罄。
func (p *PlanOffer) Purchasable(period billing.Period) bool {
	if _, ok := p.Prices[period]; !ok {
		return false
	}
	if period == billing.ResetTraffic {
		return p.Resettable
	}
	return p.Availability == PlanAvailable || p.Availability == PlanSoldOut
}

// CreateAtCurrentPrice 按当前价格下单。App 不提交确认过的金额，应付金额大于 0 时，用户在订单页看到实际金额后再付款；
// 应付为 0 的订单会立即开通，App 没有幂等键，一分钟内重复提交时返回已有的订单，避免重复扣除余额。
func (o *Orders) CreateAtCurrentPrice(ctx context.Context, userID int64, ip string, req OrderRequest) (orderNo string, err error) {
	recent, err := o.store.ListUserOrders(ctx, db.ListUserOrdersParams{UserID: &userID, Limit: 1})
	if err != nil {
		return "", err
	}
	for _, last := range recent {
		if last.PlanID == req.PlanID && last.Period == req.Period && last.TotalAmount == 0 && (last.Status == billing.OrderProcessing || last.Status == billing.OrderCompleted) &&
			last.PaidAt != nil && time.Since(*last.PaidAt) < time.Minute {
			return last.OrderNo, nil
		}
	}
	quote, err := o.Preview(ctx, userID, ip, req)
	if err != nil {
		return "", err
	}
	return o.Create(ctx, userID, ip, NewOrder{OrderRequest: req, Expected: quote.Expected(), IdempotencyKey: rand.Text()})
}

// UsableCoupon 返回优惠券，它至少能用于套餐的一个可以购买的周期，否则返回错误。
func (o *Orders) UsableCoupon(ctx context.Context, user *db.User, ip string, planID int64, code string) (*db.Coupon, error) {
	offer, err := o.Offer(ctx, user, planID)
	if err != nil {
		return nil, err
	}
	var quote *Quote
	err = o.guardCoupon(user.ID, ip, OrderRequest{CouponCode: code}, func() error {
		err := error(errInvalidCoupon)
		for period := range offer.Prices {
			if !offer.Purchasable(period) {
				continue
			}
			err = o.store.TxReadCommitted(ctx, func(_ *sql.Tx, q *db.Queries) error {
				locked, err := LockUserForPlan(ctx, q, user.ID, planID)
				if err != nil {
					return notFound(err)
				}
				quote, err = o.quote(ctx, q, locked, OrderRequest{PlanID: planID, Period: period, CouponCode: code})
				return err
			})
			if !errors.Is(err, errInvalidCoupon) {
				return err
			}
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return quote.Coupon(), nil
}

// CheckoutAtCurrentPrice 按当前的手续费发起支付，订单不需要付款时返回 nil。
func (p *Payments) CheckoutAtCurrentPrice(ctx context.Context, userID int64, orderNo string, paymentID int64) (*pay.Checkout, error) {
	order, err := p.orders.ByNo(ctx, userID, orderNo)
	if err != nil {
		return nil, err
	}
	switch order.Status {
	case billing.OrderProcessing, billing.OrderCompleted, billing.OrderSurplused:
		return nil, nil
	case billing.OrderPending, billing.OrderCancelled:
	default:
		panic("未知订单状态：" + string(order.Status))
	}
	offers, err := p.Offers(ctx, userID, orderNo)
	if err != nil {
		return nil, err
	}
	req := CheckoutRequest{PaymentID: paymentID}
	if i := slices.IndexFunc(offers, func(o *PaymentOffer) bool { return o.ID == paymentID }); i >= 0 {
		req.Payable = offers[i].Payable
	}
	return p.Checkout(ctx, userID, orderNo, req)
}

// Describe 返回礼品卡的说明，随机奖励的内容在兑换后才能确定，附上提示。
func (o *GiftOffer) Describe(lang httpx.Language) string {
	if len(o.Pool) == 0 {
		return o.Template.Description
	}
	return strings.TrimSpace(o.Template.Description + "\n" + lang.Text("兑换后随机获得一项奖励"))
}

var planVariable = regexp.MustCompile(`\{\{\s*(transfer|speed|devices|reset_method)\s*\}\}`)

// DescribePlan 返回套餐描述，并填入其中的变量，与网页相同。
func (s *Settings) DescribePlan(p *db.Plan, lang httpx.Language) string {
	limit := func(v *int32) string {
		if v == nil {
			return lang.Text("不限")
		}
		return strconv.Itoa(int(*v))
	}
	return planVariable.ReplaceAllStringFunc(p.Description, func(match string) string {
		switch name := planVariable.FindStringSubmatch(match)[1]; name {
		case "transfer":
			return strconv.FormatFloat(float64(p.TrafficLimit)/(1<<30), 'f', -1, 64)
		case "speed":
			return limit(p.SpeedLimit)
		case "devices":
			return limit(p.DeviceLimit)
		case "reset_method":
			return s.ResolveReset(ResetMethod(p.ResetMethod)).describe(lang)
		default:
			panic("未知套餐变量：" + name)
		}
	})
}

func (m ResetMethod) describe(lang httpx.Language) string {
	switch m {
	case ResetNever:
		return lang.Text("不重置")
	case ResetMonthlyFirst:
		return lang.Text("每月 1 日")
	case ResetMonthlyAnniversary:
		return lang.Text("每月到期日")
	case ResetYearlyFirst:
		return lang.Text("每年 1 月 1 日")
	case ResetYearlyAnniversary:
		return lang.Text("每年到期日")
	case ResetSystem:
		panic("重置方式没有解析为实际方式")
	default:
		panic("未知流量重置方式：" + string(m))
	}
}

// UserOrdersWithPlans 返回用户的订单，以及订单中的套餐，键为套餐 ID。
func (o *Orders) UserOrdersWithPlans(ctx context.Context, userID int64, status billing.OrderStatus, page httpx.Page) ([]db.Order, map[int64]*db.Plan, error) {
	orders, _, err := o.UserOrders(ctx, userID, status, page)
	if err != nil {
		return nil, nil, err
	}
	plans := map[int64]*db.Plan{}
	for i := range orders {
		id := orders[i].PlanID
		if plans[id] != nil {
			continue
		}
		plan, err := o.store.PlanByID(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		plans[id] = &plan
	}
	return orders, plans, nil
}

// SendAnyCode 用于不说明验证码用途的 App：符合注册条件且没有注册的邮箱用于注册，其他用于找回密码。
// 用于找回密码时，没有注册的邮箱同样返回成功，因此不透露不符合注册条件的邮箱是否已注册。
func (a *Accounts) SendAnyCode(ctx context.Context, email, captchaToken string, client Client) error {
	normalized, err := normalizeEmail(email)
	if err != nil {
		return err
	}
	settings, purpose := a.settings.Get(), CodeResetPassword
	if settings.Site.RegistrationEnabled && settings.Safe.checkEmail(normalized) == nil {
		if _, err := a.store.UserByEmail(ctx, normalized); errors.Is(err, sql.ErrNoRows) {
			purpose = CodeRegister
		} else if err != nil {
			return err
		}
	}
	return a.SendCode(ctx, purpose, email, captchaToken, client)
}
